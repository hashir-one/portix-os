package usb

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ulikunitz/xz"
)

type multiCloser struct {
	io.Reader
	closers []io.Closer
}

func (m *multiCloser) Close() error {
	var first error
	for i := len(m.closers) - 1; i >= 0; i-- {
		if err := m.closers[i].Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// OpenImageStream transparently decompresses .gz or .xz images and returns an io.ReadCloser.
// totalHint is the compressed/raw file size (used for progress estimation).
func OpenImageStream(imagePath string) (io.ReadCloser, int64, error) {
	f, err := os.Open(imagePath)
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	low := strings.ToLower(filepath.Base(imagePath))
	switch {
	case strings.HasSuffix(low, ".gz"):
		gr, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, 0, err
		}
		return &multiCloser{Reader: gr, closers: []io.Closer{gr, f}}, st.Size(), nil
	case strings.HasSuffix(low, ".xz"):
		xr, err := xz.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, 0, err
		}
		return &multiCloser{Reader: xr, closers: []io.Closer{f}}, st.Size(), nil
	default:
		return f, st.Size(), nil
	}
}

// WriteStreamAligned writes src to dst in sector-aligned chunks, applying optional Legacy BIOS MBR flags
// on sector 0, and returns exact written imageBytes and the SHA-256 hex digest of the written image bytes.
func WriteStreamAligned(src io.Reader, dst io.Writer, chunkSize int, sectorSize int, enforceLegacyMBR bool, oldBIOSQuirk bool, progress func(written int64)) (imageBytes int64, shaHex string, err error) {
	if chunkSize <= 0 {
		chunkSize = 4 << 20
	}
	if sectorSize <= 0 {
		sectorSize = 512
	}
	// Align chunkSize down to sectorSize.
	chunkSize = (chunkSize / sectorSize) * sectorSize
	if chunkSize < sectorSize {
		chunkSize = sectorSize
	}

	buf := make([]byte, chunkSize)
	h := sha256.New()
	firstChunk := true

	for {
		n, rerr := io.ReadFull(src, buf)
		if rerr == io.EOF {
			break
		}
		if rerr != nil && rerr != io.ErrUnexpectedEOF {
			return imageBytes, "", rerr
		}
		if n == 0 {
			break
		}
		raw := buf[:n]
		if firstChunk && enforceLegacyMBR && n >= 512 {
			if patched, changed, perr := EnsureLegacyBIOSFlags(raw, oldBIOSQuirk); perr == nil && changed {
				copy(raw, patched)
			}
		}
		firstChunk = false
		_, _ = h.Write(raw)
		imageBytes += int64(n)

		// Pad final block with zeros to sectorSize for FILE_FLAG_NO_BUFFERING raw disk writes.
		writeBuf := raw
		if rem := n % sectorSize; rem != 0 {
			pad := sectorSize - rem
			writeBuf = buf[:n+pad]
			for i := n; i < n+pad; i++ {
				writeBuf[i] = 0
			}
		}
		if _, werr := dst.Write(writeBuf); werr != nil {
			return imageBytes, "", fmt.Errorf("write error at offset %d: %w", imageBytes-int64(n), werr)
		}
		if progress != nil {
			progress(imageBytes)
		}
		if rerr == io.ErrUnexpectedEOF {
			break
		}
	}
	return imageBytes, hex.EncodeToString(h.Sum(nil)), nil
}

// HashReadBack reads exactly imageBytes from r and verifies against expectedSHA.
func HashReadBack(r io.Reader, imageBytes int64, expectedSHA string, chunkSize int, progress func(done int64)) (string, bool, error) {
	if chunkSize <= 0 {
		chunkSize = 4 << 20
	}
	buf := make([]byte, chunkSize)
	h := sha256.New()
	var done int64
	for done < imageBytes {
		rem := imageBytes - done
		toRead := int64(len(buf))
		if rem < toRead {
			// Still keep read aligned up to 512 when possible; caller caps or buffers cleanly.
			toRead = rem
		}
		n, err := io.ReadFull(r, buf[:toRead])
		if n > 0 {
			_, _ = h.Write(buf[:n])
			done += int64(n)
			if progress != nil {
				progress(done)
			}
		}
		if err != nil {
			return "", false, fmt.Errorf("read-back error at offset %d: %w", done, err)
		}
	}
	got := hex.EncodeToString(h.Sum(nil))
	return got, strings.EqualFold(got, strings.TrimSpace(expectedSHA)), nil
}
