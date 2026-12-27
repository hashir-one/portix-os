package handlers

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/gin-gonic/gin"
)

var backupNameRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)

// BackupItem describes one stored backup directory.
type BackupItem struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	CreatedAt string `json:"created_at"`
	Bytes     int64  `json:"bytes"`
	HasSQLite bool   `json:"has_sqlite"`
	HasDB     bool   `json:"has_mariadb"`
	HasConfig bool   `json:"has_configs"`
	HasSites  bool   `json:"has_sites"`
	Warning   string `json:"warning,omitempty"`
}

// BackupsHandler manages PortixOS local backup snapshots, downloads, and safe restores.
type BackupsHandler struct {
	backupDir string
	scriptBin string
}

// NewBackupsHandler constructs a BackupsHandler for the current mode.
func NewBackupsHandler() *BackupsHandler {
	cfg := config.Get()
	if cfg.Mode == config.ModeAndroid {
		return &BackupsHandler{backupDir: filepath.Join(cfg.DataDir, "backups")}
	}
	return &BackupsHandler{
		backupDir: "/var/backups/portixos",
		scriptBin: "/usr/local/bin/portixos-backup",
	}
}

func isValidBackupName(name string) bool {
	return backupNameRe.MatchString(name)
}

func inspectBackupDir(dir, name string) BackupItem {
	item := BackupItem{Name: name, Label: "auto"}
	entries, _ := os.ReadDir(dir)
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		switch e.Name() {
		case "panel.db":
			item.HasSQLite = info.Size() > 0
		case "mariadb-all.sql.gz":
			item.HasDB = info.Size() > 0
		case "configs.tar.gz":
			item.HasConfig = info.Size() > 0
		case "sites.tar.gz":
			item.HasSites = info.Size() > 0
		}
	}
	item.Bytes = total
	if info, err := os.Stat(dir); err == nil {
		item.CreatedAt = info.ModTime().Format(time.RFC3339)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "manifest.json")); err == nil {
		var m struct {
			Label     string `json:"label"`
			CreatedAt string `json:"created_at"`
			Warning   string `json:"warning"`
		}
		if json.Unmarshal(b, &m) == nil {
			if m.Label != "" {
				item.Label = m.Label
			}
			if m.CreatedAt != "" {
				item.CreatedAt = m.CreatedAt
			}
			item.Warning = m.Warning
		}
	}
	if item.Warning == "" && !item.HasDB && config.Get().Mode != config.ModeAndroid {
		item.Warning = "MariaDB dump missing in this snapshot"
	}
	return item
}

// List returns all backup snapshots newest first.
func (h *BackupsHandler) List(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Success(c, gin.H{"backups": []BackupItem{}, "supported": false})
		return
	}
	entries, err := os.ReadDir(h.backupDir)
	if err != nil {
		httputil.Success(c, gin.H{"backups": []BackupItem{}, "supported": true})
		return
	}
	items := []BackupItem{}
	for _, e := range entries {
		if !e.IsDir() || !isValidBackupName(e.Name()) {
			continue
		}
		items = append(items, inspectBackupDir(filepath.Join(h.backupDir, e.Name()), e.Name()))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name > items[j].Name })
	httputil.Success(c, gin.H{"backups": items, "supported": true, "dir": h.backupDir})
}

// Create runs portixos-backup synchronously and returns the new snapshot metadata.
func (h *BackupsHandler) Create(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "System backups are only available in Linux/PortixOS mode")
		return
	}
	var req struct {
		WithSites bool `json:"with_sites"`
	}
	_ = c.ShouldBindJSON(&req)
	args := []string{"--label", "manual"}
	if req.WithSites {
		args = append(args, "--with-sites")
	}
	out, err := exec.Command(h.scriptBin, args...).CombinedOutput()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, strings.TrimSpace(string(out))+": "+err.Error())
		return
	}
	createdDir := strings.TrimSpace(string(out))
	lines := strings.Split(createdDir, "\n")
	dir := strings.TrimSpace(lines[len(lines)-1])
	name := filepath.Base(dir)
	if !isValidBackupName(name) {
		httputil.Success(c, gin.H{"message": "backup created", "output": createdDir})
		return
	}
	httputil.Created(c, inspectBackupDir(dir, name))
}

// Download streams a backup snapshot directory as a single .tar.gz archive.
func (h *BackupsHandler) Download(c *gin.Context) {
	name := c.Param("name")
	if !isValidBackupName(name) {
		httputil.Error(c, http.StatusBadRequest, "invalid backup name")
		return
	}
	dir := filepath.Join(h.backupDir, name)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		httputil.Error(c, http.StatusNotFound, "backup not found")
		return
	}
	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="portixos-backup-%s.tar.gz"`, name))
	gw := gzip.NewWriter(c.Writer)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		fp := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		hdr := &tar.Header{
			Name:    name + "/" + e.Name(),
			Mode:    0600,
			Size:    info.Size(),
			ModTime: info.ModTime(),
		}
		if tw.WriteHeader(hdr) != nil {
			return
		}
		f, err := os.Open(fp)
		if err != nil {
			continue
		}
		_, _ = io.Copy(tw, f)
		_ = f.Close()
	}
}

// Restore restores selected components after creating a pre-restore safety snapshot.
func (h *BackupsHandler) Restore(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Restore is only available in Linux/PortixOS mode")
		return
	}
	name := c.Param("name")
	if !isValidBackupName(name) {
		httputil.Error(c, http.StatusBadRequest, "invalid backup name")
		return
	}
	dir := filepath.Join(h.backupDir, name)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		httputil.Error(c, http.StatusNotFound, "backup not found")
		return
	}
	var req struct {
		RestoreDB     bool `json:"restore_mariadb"`
		RestoreSites  bool `json:"restore_sites"`
		RestoreConfig bool `json:"restore_configs"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if !req.RestoreDB && !req.RestoreSites && !req.RestoreConfig {
		httputil.Error(c, http.StatusBadRequest, "select at least one component to restore")
		return
	}

	// Safety pre-restore backup
	_, _ = exec.Command(h.scriptBin, "--label", "pre-restore").CombinedOutput()
	var results []string

	if req.RestoreDB {
		sqlGz := filepath.Join(dir, "mariadb-all.sql.gz")
		if _, err := os.Stat(sqlGz); err != nil {
			httputil.Error(c, http.StatusBadRequest, "mariadb-all.sql.gz not present in this snapshot")
			return
		}
		cmd := exec.Command("sh", "-c", "gzip -dc \"$1\" | mariadb --user=root", "--", sqlGz)
		if out, err := cmd.CombinedOutput(); err != nil {
			httputil.Error(c, http.StatusInternalServerError, "MariaDB restore failed: "+strings.TrimSpace(string(out)))
			return
		}
		results = append(results, "MariaDB databases restored")
	}
	if req.RestoreConfig {
		cfgTar := filepath.Join(dir, "configs.tar.gz")
		if _, err := os.Stat(cfgTar); err == nil {
			if out, err := exec.Command("tar", "-xzf", cfgTar, "-C", "/").CombinedOutput(); err != nil {
				httputil.Error(c, http.StatusInternalServerError, "Config restore failed: "+strings.TrimSpace(string(out)))
				return
			}
			results = append(results, "Configs restored (reload nginx/tunnels to apply)")
		}
	}
	if req.RestoreSites {
		sitesTar := filepath.Join(dir, "sites.tar.gz")
		if _, err := os.Stat(sitesTar); err == nil {
			if out, err := exec.Command("tar", "-xzf", sitesTar, "-C", "/var").CombinedOutput(); err != nil {
				httputil.Error(c, http.StatusInternalServerError, "Sites restore failed: "+strings.TrimSpace(string(out)))
				return
			}
			results = append(results, "/var/www restored")
		}
	}
	httputil.Success(c, gin.H{"restored": results})
}

// Delete removes a backup directory safely after strict name validation.
func (h *BackupsHandler) Delete(c *gin.Context) {
	name := c.Param("name")
	if !isValidBackupName(name) {
		httputil.Error(c, http.StatusBadRequest, "invalid backup name")
		return
	}
	dir := filepath.Join(h.backupDir, name)
	if !strings.HasPrefix(filepath.Clean(dir), filepath.Clean(h.backupDir)+string(os.PathSeparator)) {
		httputil.Error(c, http.StatusBadRequest, "invalid backup path")
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"deleted": name})
}
