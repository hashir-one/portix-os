package backup

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hashir-one/portix-os/portix-studio/internal/registry"
)

// Snapshot describes a saved mobile partition backup folder.
type Snapshot struct {
	Name       string   `json:"name"`
	Path       string   `json:"path"`
	CreatedAt  string   `json:"created_at"`
	TotalBytes int64    `json:"total_bytes"`
	Files      []string `json:"files"`
	HasSHA256  bool     `json:"has_sha256"`
}

// RootDir returns %LOCALAPPDATA%\PortixStudio\backups.
func RootDir() string {
	return filepath.Join(registry.DataDir(), "backups")
}

// ListSnapshots scans PortixStudio backups (plus any legacy portixos-backups folder in cwd).
func ListSnapshots() []Snapshot {
	roots := []string{RootDir(), "portixos-backups"}
	var out []Snapshot
	seen := make(map[string]bool)
	for _, r := range roots {
		entries, err := os.ReadDir(r)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			full := filepath.Join(r, e.Name())
			abs, err := filepath.Abs(full)
			if err == nil {
				if seen[abs] {
					continue
				}
				seen[abs] = true
				full = abs
			}
			info, _ := e.Info()
			mod := ""
			if info != nil {
				mod = info.ModTime().Format(time.RFC3339)
			}
			var files []string
			var total int64
			hasSHA := false
			sub, _ := os.ReadDir(full)
			for _, sf := range sub {
				if sf.IsDir() {
					continue
				}
				files = append(files, sf.Name())
				if strings.EqualFold(sf.Name(), "SHA256SUMS.txt") {
					hasSHA = true
				}
				if fi, err := sf.Info(); err == nil {
					total += fi.Size()
				}
			}
			out = append(out, Snapshot{
				Name:       e.Name(),
				Path:       full,
				CreatedAt:  mod,
				TotalBytes: total,
				Files:      files,
				HasSHA256:  hasSHA,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}
