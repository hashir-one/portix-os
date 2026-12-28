package filemanager

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxArchiveBytes   = 1024 * 1024 * 1024 // 1 GB cap to protect phone storage
	maxArchiveEntries = 50000              // handles Laravel vendor/, WordPress, etc.
)

// CreateZip compresses one or more files/directories into destZip using pure Go archive/zip.
func CreateZip(sources []string, destZip string) (string, int64, error) {
	if len(sources) == 0 {
		return "", 0, fmt.Errorf("at least one source path is required")
	}
	if !strings.HasSuffix(strings.ToLower(destZip), ".zip") {
		destZip += ".zip"
	}
	destZip, err := sanitizePath(destZip)
	if err != nil {
		return "", 0, err
	}
	if isRestricted(destZip) {
		return "", 0, fmt.Errorf("destination path is restricted")
	}
	if err := os.MkdirAll(filepath.Dir(destZip), 0755); err != nil {
		return "", 0, err
	}

	tmpPath := destZip + ".tmp"
	outFile, err := os.Create(tmpPath)
	if err != nil {
		return "", 0, err
	}
	zw := zip.NewWriter(outFile)
	var totalBytes int64
	entries := 0
	cleanup := func(retErr error) (string, int64, error) {
		_ = zw.Close()
		_ = outFile.Close()
		_ = os.Remove(tmpPath)
		return "", 0, retErr
	}

	for _, rawSrc := range sources {
		src, err := sanitizePath(rawSrc)
		if err != nil {
			return cleanup(err)
		}
		if isRestricted(src) {
			return cleanup(fmt.Errorf("source path is restricted: %s", rawSrc))
		}
		info, err := os.Lstat(src)
		if err != nil {
			return cleanup(fmt.Errorf("cannot access %s: %w", rawSrc, err))
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		baseDir := filepath.Dir(src)
		err = filepath.Walk(src, func(p string, fi os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if p == destZip || p == tmpPath {
				return nil
			}
			if fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
				return nil
			}
			entries++
			if entries > maxArchiveEntries {
				return fmt.Errorf("archive exceeds max entry limit (%d files)", maxArchiveEntries)
			}
			totalBytes += fi.Size()
			if totalBytes > maxArchiveBytes {
				return fmt.Errorf("archive exceeds max size (1 GB)")
			}
			rel, err := filepath.Rel(baseDir, p)
			if err != nil {
				return err
			}
			return addFileToZip(zw, p, rel)
		})
		if err != nil {
			return cleanup(err)
		}
	}

	if err := zw.Close(); err != nil {
		_ = outFile.Close()
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	if err := outFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	if err := os.Rename(tmpPath, destZip); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, err
	}
	st, err := os.Stat(destZip)
	if err != nil {
		return destZip, 0, nil
	}
	return destZip, st.Size(), nil
}

// ExtractZip extracts a zip archive into destDir with zip-slip, symlink, and zip-bomb protection.
func ExtractZip(zipPath, destDir string) (int, int64, error) {
	zipPath, err := sanitizePath(zipPath)
	if err != nil {
		return 0, 0, err
	}
	if destDir == "" {
		destDir = filepath.Dir(zipPath)
	}
	destDir, err = sanitizePath(destDir)
	if err != nil {
		return 0, 0, err
	}
	if isRestricted(zipPath) || isRestricted(destDir) {
		return 0, 0, fmt.Errorf("access to path is restricted")
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return 0, 0, err
	}

	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid zip archive: %w", err)
	}
	defer r.Close()

	if len(r.File) > maxArchiveEntries {
		return 0, 0, fmt.Errorf("zip contains too many entries (max %d)", maxArchiveEntries)
	}

	cleanDest := filepath.Clean(destDir)
	prefix := cleanDest + string(os.PathSeparator)
	var totalBytes int64
	extractedFiles := 0

	for _, zf := range r.File {
		// Reject symlinks for safety.
		if zf.Mode()&os.ModeSymlink != 0 {
			continue
		}
		name := strings.ReplaceAll(zf.Name, "\\", "/")
		if strings.HasPrefix(name, "/") || strings.Contains(name, "\x00") {
			return extractedFiles, totalBytes, fmt.Errorf("unsafe zip entry path: %s", zf.Name)
		}
		target := filepath.Clean(filepath.Join(cleanDest, filepath.FromSlash(name)))
		if target != cleanDest && !strings.HasPrefix(target, prefix) {
			return extractedFiles, totalBytes, fmt.Errorf("unsafe zip entry path (zip-slip blocked): %s", zf.Name)
		}
		if zf.FileInfo().IsDir() {
			if err := ensureWebDir(target, 0755); err != nil {
				return extractedFiles, totalBytes, err
			}
			continue
		}
		if err := ensureWebDir(filepath.Dir(target), 0755); err != nil {
			return extractedFiles, totalBytes, err
		}
		rc, err := zf.Open()
		if err != nil {
			return extractedFiles, totalBytes, err
		}
		remaining := maxArchiveBytes - totalBytes
		if remaining < 0 {
			_ = rc.Close()
			return extractedFiles, totalBytes, fmt.Errorf("extracted content exceeds 1 GB limit")
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
		if err != nil {
			_ = rc.Close()
			return extractedFiles, totalBytes, err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return extractedFiles, totalBytes, copyErr
		}
		if closeErr != nil {
			return extractedFiles, totalBytes, closeErr
		}
		totalBytes += n
		if totalBytes > maxArchiveBytes {
			_ = os.Remove(target)
			return extractedFiles, totalBytes, fmt.Errorf("extracted content exceeds 1 GB limit")
		}
		ensureWebOwnership(target)
		extractedFiles++
	}
	// Auto-fix Laravel writable dirs at extract root and 1 nested level (e.g. public_html/storage)
	EnsureLaravelWritable(cleanDest)
	if entries, err := os.ReadDir(cleanDest); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				EnsureLaravelWritable(filepath.Join(cleanDest, e.Name()))
			}
		}
	}
	return extractedFiles, totalBytes, nil
}
