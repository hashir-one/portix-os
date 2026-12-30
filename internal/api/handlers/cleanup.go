package handlers

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/gin-gonic/gin"
)

// CleanupCategory describes one safe, previewable disk reclamation category.
type CleanupCategory struct {
	ID             string   `json:"id"`
	Label          string   `json:"label"`
	Description    string   `json:"description"`
	Bytes          int64    `json:"bytes"`
	ItemCount      int      `json:"item_count"`
	Items          []string `json:"items,omitempty"`
	Warning        string   `json:"warning,omitempty"`
	DefaultChecked bool     `json:"default_checked"`
}

// CleanupResult reports the outcome for a single cleaned category.
type CleanupResult struct {
	Category   string `json:"category"`
	FreedBytes int64  `json:"freed_bytes"`
	Message    string `json:"message"`
	Error      string `json:"error,omitempty"`
}

// CleanupHandler scans and safely reclaims disk space across Docker and OS caches.
type CleanupHandler struct {
	diskPath             string
	logDirs              []string
	pkgCacheDirs         []string
	tmpDirs              []string
	backupDir            string
	dockerVFSDir         string
	fuseOverlayDir       string
	containerdContentDir string
	keepBackups          int
	backupMaxAge         time.Duration
	tmpMaxAge            time.Duration
	activeLogMin         int64
	nowFn                func() time.Time
	dockerEnabled        bool
}

// NewCleanupHandler creates a CleanupHandler configured for the current runtime mode.
func NewCleanupHandler() *CleanupHandler {
	cfg := config.Get()
	if cfg.Mode == config.ModeAndroid {
		return &CleanupHandler{
			diskPath:      cfg.DataDir,
			logDirs:       []string{cfg.LogDir},
			pkgCacheDirs:  []string{},
			tmpDirs:       []string{filepath.Join(cfg.DataDir, "tmp")},
			backupDir:     filepath.Join(cfg.DataDir, "backups"),
			dockerVFSDir:  "",
			keepBackups:   2,
			backupMaxAge:  7 * 24 * time.Hour,
			tmpMaxAge:     24 * time.Hour,
			activeLogMin:  1 << 20,
			nowFn:         time.Now,
			dockerEnabled: cfg.EffectiveDockerHost() != "",
		}
	}
	return &CleanupHandler{
		diskPath:             "/",
		logDirs:              []string{"/var/log/portix", "/var/log/nginx", "/var/log/php83", "/var/log/php8.3", "/var/log/mariadb", "/var/log/mysql"},
		pkgCacheDirs:         []string{"/var/cache/apk", "/var/cache/apt/archives"},
		tmpDirs:              []string{"/tmp"},
		backupDir:            "/var/backups/portixos",
		dockerVFSDir:         "/var/lib/docker/vfs",
		fuseOverlayDir:       "/var/lib/containerd-fuse-overlayfs",
		containerdContentDir: "/var/lib/containerd/io.containerd.content.v1.content",
		keepBackups:          2,
		backupMaxAge:         7 * 24 * time.Hour,
		tmpMaxAge:            24 * time.Hour,
		activeLogMin:         1 << 20,
		nowFn:                time.Now,
		dockerEnabled:        true,
	}
}

func (h *CleanupHandler) isRotatedLog(name string) bool {
	low := strings.ToLower(name)
	for _, suf := range []string{".gz", ".bz2", ".xz", ".old", ".1", ".2", ".3", ".4", ".5", ".6", ".7"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

func (h *CleanupHandler) isSkippedTmp(name string) bool {
	low := strings.ToLower(name)
	if strings.HasPrefix(low, "systemd-") || strings.HasPrefix(low, "ssh-") || strings.HasPrefix(low, ".x") || strings.HasPrefix(low, "portix-lock") {
		return true
	}
	return strings.HasSuffix(low, ".pid") || strings.HasSuffix(low, ".sock")
}

func (h *CleanupHandler) scanLogs() (cat CleanupCategory, deletePaths, truncPaths []string) {
	cat = CleanupCategory{
		ID:          "logs",
		Label:       "Rotated & Large Logs",
		Description: "Deletes rotated archives (*.gz, *.1, *.old) and truncates active *.log files over 1 MB.",
	}
	seen := map[string]bool{}
	for _, dir := range h.logDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			full := filepath.Join(dir, e.Name())
			if seen[full] {
				continue
			}
			info, err := os.Lstat(full)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			seen[full] = true
			if h.isRotatedLog(e.Name()) {
				deletePaths = append(deletePaths, full)
				cat.Bytes += info.Size()
				cat.ItemCount++
				if len(cat.Items) < 8 {
					cat.Items = append(cat.Items, full)
				}
			} else if strings.HasSuffix(strings.ToLower(e.Name()), ".log") && info.Size() >= h.activeLogMin {
				truncPaths = append(truncPaths, full)
				cat.Bytes += info.Size()
				cat.ItemCount++
				if len(cat.Items) < 8 {
					cat.Items = append(cat.Items, full+" (truncate)")
				}
			}
		}
	}
	return cat, deletePaths, truncPaths
}

func (h *CleanupHandler) scanPkgCache() (cat CleanupCategory, deletePaths []string) {
	cat = CleanupCategory{
		ID:          "pkg_cache",
		Label:       "Package Manager Cache",
		Description: "Removes cached APK / APT archive downloads in /var/cache/apk and /var/cache/apt/archives.",
	}
	for _, dir := range h.pkgCacheDirs {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if strings.EqualFold(d.Name(), "lock") {
				return nil
			}
			info, err := d.Info()
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			deletePaths = append(deletePaths, p)
			cat.Bytes += info.Size()
			cat.ItemCount++
			if len(cat.Items) < 8 {
				cat.Items = append(cat.Items, p)
			}
			return nil
		})
	}
	return cat, deletePaths
}

func (h *CleanupHandler) scanTmpFiles() (cat CleanupCategory, deletePaths []string) {
	cat = CleanupCategory{
		ID:          "tmp_files",
		Label:       "Stale Temporary Files",
		Description: "Removes regular files older than 24 hours in temporary folders (skips sockets, PIDs, and SSH files).",
	}
	cutoff := h.nowFn().Add(-h.tmpMaxAge)
	for _, dir := range h.tmpDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || h.isSkippedTmp(e.Name()) {
				continue
			}
			full := filepath.Join(dir, e.Name())
			info, err := os.Lstat(full)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if info.ModTime().Before(cutoff) {
				deletePaths = append(deletePaths, full)
				cat.Bytes += info.Size()
				cat.ItemCount++
				if len(cat.Items) < 8 {
					cat.Items = append(cat.Items, full)
				}
			}
		}
	}
	return cat, deletePaths
}

type agedFile struct {
	path    string
	size    int64
	modTime time.Time
}

func (h *CleanupHandler) scanOldBackups() (cat CleanupCategory, deletePaths []string) {
	keep := h.keepBackups
	if keep < 2 {
		keep = 2
	}
	cat = CleanupCategory{
		ID:          "old_backups",
		Label:       "Old Backups (> 7 days)",
		Description: fmt.Sprintf("Removes backups older than 7 days while always preserving the latest %d backups.", keep),
	}
	entries, err := os.ReadDir(h.backupDir)
	if err != nil {
		return cat, nil
	}
	files := []agedFile{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		full := filepath.Join(h.backupDir, e.Name())
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		files = append(files, agedFile{path: full, size: info.Size(), modTime: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})
	if len(files) <= keep {
		return cat, nil
	}
	cutoff := h.nowFn().Add(-h.backupMaxAge)
	for _, f := range files[keep:] {
		if f.modTime.Before(cutoff) {
			deletePaths = append(deletePaths, f.path)
			cat.Bytes += f.size
			cat.ItemCount++
			if len(cat.Items) < 8 {
				cat.Items = append(cat.Items, filepath.Base(f.path))
			}
		}
	}
	return cat, deletePaths
}

type dockerDFRow struct {
	Type        string `json:"Type"`
	TotalCount  string `json:"TotalCount"`
	Active      string `json:"Active"`
	Size        string `json:"Size"`
	Reclaimable string `json:"Reclaimable"`
}

func parseDockerBytes(raw string) int64 {
	// Strip parenthetical percentage e.g. "456.2MB (82%)"
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "("); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if s == "" || s == "0B" {
		return 0
	}
	units := []struct {
		suffix string
		mult   float64
	}{
		{"GiB", 1024 * 1024 * 1024}, {"GB", 1e9},
		{"MiB", 1024 * 1024}, {"MB", 1e6},
		{"KiB", 1024}, {"kB", 1e3}, {"KB", 1e3},
		{"B", 1},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			numStr := strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			if v, err := strconv.ParseFloat(numStr, 64); err == nil {
				return int64(v * u.mult)
			}
		}
	}
	return 0
}

func dirSizeBytes(path string) int64 {
	if path == "" {
		return 0
	}
	if _, err := os.Stat(path); err != nil {
		return 0
	}
	if out, err := exec.Command("du", "-sk", path).Output(); err == nil {
		fields := strings.Fields(string(out))
		if len(fields) > 0 {
			if kb, perr := strconv.ParseInt(fields[0], 10, 64); perr == nil {
				return kb * 1024
			}
		}
	}
	var total int64
	count := 0
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		count++
		if count > 40000 {
			return fs.SkipAll
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func (h *CleanupHandler) detectDockerDriver() string {
	if !h.dockerEnabled {
		return ""
	}
	out, err := exec.Command("docker", "info", "--format", "{{.Driver}}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (h *CleanupHandler) scanDocker() (dangling, unused CleanupCategory, unusedIDs []string, driver string, vfsBytes int64) {
	dangling = CleanupCategory{
		ID:          "docker_dangling",
		Label:       "Docker Dangling Layers & Stopped Containers",
		Description: "Prunes exited containers, dangling <none> images, and unused build cache (never touches volumes).",
	}
	unused = CleanupCategory{
		ID:          "docker_unused_images",
		Label:       "Unused Tagged Docker Images",
		Description: "Removes tagged Docker images not referenced by any container (opt-in; they must be re-pulled if needed).",
		Warning:     "Includes tagged images with 0 containers (review the list below before running).",
	}
	if !h.dockerEnabled {
		return dangling, unused, nil, "", 0
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return dangling, unused, nil, "", 0
	}

	driver = h.detectDockerDriver()
	if driver == "vfs" && h.dockerVFSDir != "" {
		vfsBytes = dirSizeBytes(h.dockerVFSDir)
	} else if driver == "fuse-overlayfs" {
		// Measure snapshotter and content store directly; NEVER recurse into /var/lib/containerd/tmpmounts.
		vfsBytes = dirSizeBytes(h.fuseOverlayDir) + dirSizeBytes(h.containerdContentDir)
	}

	if out, err := exec.Command("docker", "system", "df", "--format", "{{json .}}").Output(); err == nil {
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if ln == "" {
				continue
			}
			var row dockerDFRow
			if json.Unmarshal([]byte(ln), &row) != nil {
				continue
			}
			switch row.Type {
			case "Containers":
				tot, _ := strconv.Atoi(row.TotalCount)
				act, _ := strconv.Atoi(row.Active)
				if tot > act {
					dangling.ItemCount += tot - act
					dangling.Bytes += parseDockerBytes(row.Reclaimable)
					dangling.Items = append(dangling.Items, fmt.Sprintf("%d stopped container(s) (%s)", tot-act, row.Reclaimable))
				}
			case "Build Cache":
				b := parseDockerBytes(row.Reclaimable)
				if b > 0 {
					dangling.Bytes += b
					dangling.ItemCount++
					dangling.Items = append(dangling.Items, fmt.Sprintf("Build cache (%s)", row.Reclaimable))
				}
			}
		}
	}

	// Count dangling <none> images explicitly.
	if out, err := exec.Command("docker", "image", "ls", "-f", "dangling=true", "--format", "{{json .}}").Output(); err == nil {
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if ln == "" {
				continue
			}
			var row struct {
				ID   string `json:"ID"`
				Size string `json:"Size"`
			}
			if json.Unmarshal([]byte(ln), &row) == nil {
				dangling.ItemCount++
				dangling.Bytes += parseDockerBytes(row.Size)
				if len(dangling.Items) < 8 {
					dangling.Items = append(dangling.Items, "<none> "+row.ID+" ("+row.Size+")")
				}
			}
		}
	}
	if driver == "vfs" && vfsBytes > 0 {
		dangling.Warning = fmt.Sprintf("Docker is using the vfs storage driver (%.1f GB on disk in /var/lib/docker/vfs). Pruning orphaned layers frees much more than standard overlay2.", float64(vfsBytes)/(1024*1024*1024))
		if dangling.Bytes == 0 && dangling.ItemCount > 0 {
			dangling.Bytes = vfsBytes
		}
	} else if driver == "fuse-overlayfs" && vfsBytes > 0 {
		dangling.Warning = fmt.Sprintf("Docker is using fuse-overlayfs (%.1f GB across snapshotter + content store).", float64(vfsBytes)/(1024*1024*1024))
	}

	// Find unused tagged images not referenced by any container.
	usedRefs := map[string]bool{}
	if out, err := exec.Command("docker", "ps", "-a", "--format", "{{.Image}}").Output(); err == nil {
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if ln != "" {
				usedRefs[ln] = true
			}
		}
	}
	if out, err := exec.Command("docker", "image", "ls", "--format", "{{json .}}").Output(); err == nil {
		for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if ln == "" {
				continue
			}
			var row struct {
				ID         string `json:"ID"`
				Repository string `json:"Repository"`
				Tag        string `json:"Tag"`
				Size       string `json:"Size"`
			}
			if json.Unmarshal([]byte(ln), &row) != nil {
				continue
			}
			if row.Repository == "<none>" || row.Tag == "<none>" {
				continue
			}
			ref := row.Repository + ":" + row.Tag
			if usedRefs[ref] || usedRefs[row.Repository] || usedRefs[row.ID] {
				continue
			}
			unusedIDs = append(unusedIDs, ref)
			unused.ItemCount++
			unused.Bytes += parseDockerBytes(row.Size)
			if len(unused.Items) < 12 {
				unused.Items = append(unused.Items, ref+" ("+row.Size+")")
			}
		}
	}
	return dangling, unused, unusedIDs, driver, vfsBytes
}

// Scan handles GET /api/cleanup/scan
func (h *CleanupHandler) Scan(c *gin.Context) {
	total, used, free, _ := getDiskUsage(h.diskPath)
	dangling, unused, _, driver, vfsBytes := h.scanDocker()
	logsCat, _, _ := h.scanLogs()
	pkgCat, _ := h.scanPkgCache()
	tmpCat, _ := h.scanTmpFiles()
	bakCat, _ := h.scanOldBackups()

	categories := []CleanupCategory{dangling, unused, logsCat, pkgCat, tmpCat, bakCat}
	var totalReclaimable int64
	for _, cat := range categories {
		totalReclaimable += cat.Bytes
	}

	httputil.Success(c, gin.H{
		"disk_total":        total,
		"disk_used":         used,
		"disk_free":         free,
		"docker_driver":     driver,
		"docker_vfs_bytes":  vfsBytes,
		"total_reclaimable": totalReclaimable,
		"categories":        categories,
	})
}

func removeFileList(paths []string) (int64, int) {
	var freed int64
	removed := 0
	for _, p := range paths {
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
			sz := info.Size()
			if err := os.Remove(p); err == nil {
				freed += sz
				removed++
			}
		}
	}
	return freed, removed
}

func truncateFileList(paths []string) (int64, int) {
	var freed int64
	count := 0
	for _, p := range paths {
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
			sz := info.Size()
			if err := os.Truncate(p, 0); err == nil {
				freed += sz
				count++
			}
		}
	}
	return freed, count
}

func (h *CleanupHandler) dockerStorageBytes() int64 {
	driver := h.detectDockerDriver()
	if driver == "fuse-overlayfs" {
		return dirSizeBytes(h.fuseOverlayDir) + dirSizeBytes(h.containerdContentDir)
	}
	return dirSizeBytes(h.dockerVFSDir)
}

// Run handles POST /api/cleanup/run
func (h *CleanupHandler) Run(c *gin.Context) {
	var req struct {
		Categories []string `json:"categories"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Categories) == 0 {
		httputil.Error(c, http.StatusBadRequest, "select at least one cleanup category")
		return
	}

	_, _, freeBefore, _ := getDiskUsage(h.diskPath)
	results := []CleanupResult{}
	var sumReported int64

	for _, id := range req.Categories {
		switch id {
		case "docker_dangling":
			measureBefore := h.dockerStorageBytes()
			msgs := []string{}
			var errs []string
			for _, sub := range [][]string{
				{"container", "prune", "-f"},
				{"image", "prune", "-f"},
				{"builder", "prune", "-f"},
			} {
				out, err := exec.Command("docker", sub...).CombinedOutput()
				if err != nil {
					errs = append(errs, fmt.Sprintf("docker %s: %s", sub[0], strings.TrimSpace(string(out))))
				} else {
					msgs = append(msgs, fmt.Sprintf("%s pruned", sub[0]))
				}
			}
			measureAfter := h.dockerStorageBytes()
			freed := int64(0)
			if measureBefore > measureAfter {
				freed = measureBefore - measureAfter
			}
			sumReported += freed
			results = append(results, CleanupResult{
				Category:   id,
				FreedBytes: freed,
				Message:    strings.Join(msgs, ", "),
				Error:      strings.Join(errs, "; "),
			})

		case "docker_unused_images":
			_, _, unusedRefs, _, _ := h.scanDocker()
			measureBefore := h.dockerStorageBytes()
			if len(unusedRefs) == 0 {
				results = append(results, CleanupResult{Category: id, Message: "No unused tagged images found"})
				continue
			}
			var errs []string
			removed := 0
			for _, ref := range unusedRefs {
				if out, err := exec.Command("docker", "image", "rm", ref).CombinedOutput(); err != nil {
					errs = append(errs, ref+": "+strings.TrimSpace(string(out)))
				} else {
					removed++
				}
			}
			measureAfter := h.dockerStorageBytes()
			freed := int64(0)
			if measureBefore > measureAfter {
				freed = measureBefore - measureAfter
			}
			sumReported += freed
			results = append(results, CleanupResult{
				Category:   id,
				FreedBytes: freed,
				Message:    fmt.Sprintf("Removed %d unused image(s)", removed),
				Error:      strings.Join(errs, "; "),
			})

		case "logs":
			_, delPaths, truncPaths := h.scanLogs()
			f1, n1 := removeFileList(delPaths)
			f2, n2 := truncateFileList(truncPaths)
			freed := f1 + f2
			sumReported += freed
			results = append(results, CleanupResult{
				Category:   id,
				FreedBytes: freed,
				Message:    fmt.Sprintf("Deleted %d rotated log(s), truncated %d large log(s)", n1, n2),
			})

		case "pkg_cache":
			_, delPaths := h.scanPkgCache()
			freed, n := removeFileList(delPaths)
			sumReported += freed
			results = append(results, CleanupResult{
				Category:   id,
				FreedBytes: freed,
				Message:    fmt.Sprintf("Removed %d cached package file(s)", n),
			})

		case "tmp_files":
			_, delPaths := h.scanTmpFiles()
			freed, n := removeFileList(delPaths)
			sumReported += freed
			results = append(results, CleanupResult{
				Category:   id,
				FreedBytes: freed,
				Message:    fmt.Sprintf("Removed %d stale temporary file(s)", n),
			})

		case "old_backups":
			_, delPaths := h.scanOldBackups()
			freed, n := removeFileList(delPaths)
			sumReported += freed
			results = append(results, CleanupResult{
				Category:   id,
				FreedBytes: freed,
				Message:    fmt.Sprintf("Removed %d old backup(s) (latest %d preserved)", n, max(2, h.keepBackups)),
			})

		default:
			results = append(results, CleanupResult{
				Category: id,
				Error:    "unknown cleanup category",
			})
		}
	}

	_, _, freeAfter, _ := getDiskUsage(h.diskPath)
	actualFreed := sumReported
	if freeAfter > freeBefore && int64(freeAfter-freeBefore) > actualFreed {
		actualFreed = int64(freeAfter - freeBefore)
	}

	httputil.Success(c, gin.H{
		"freed_bytes": actualFreed,
		"disk_free":   freeAfter,
		"results":     results,
	})
}
