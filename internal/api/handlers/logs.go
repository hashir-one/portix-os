package handlers

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/gin-gonic/gin"
)

// LogSource defines one allowlisted log file shown in the Web Logs Center.
type LogSource struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Path   string `json:"path"`
	Filter string `json:"-"`
	Size   int64  `json:"size"`
}

// LogLine represents a classified log line for clean UI filtering.
type LogLine struct {
	Text  string `json:"text"`
	Level string `json:"level"` // error | warn | ok | info
}

// LogsHandler serves bounded EOF tails of allowlisted server log files.
type LogsHandler struct {
	sourcesFn func() []LogSource
	maxBytes  int64
}

// NewLogsHandler returns a LogsHandler for the current mode.
func NewLogsHandler() *LogsHandler {
	return &LogsHandler{
		maxBytes: 64 * 1024,
		sourcesFn: func() []LogSource {
			cfg := config.Get()
			if cfg.Mode == config.ModeAndroid {
				base := cfg.LogDir
				return []LogSource{
					{ID: "panel", Label: "Panel", Path: filepath.Join(base, "portix.log")},
					{ID: "panel_tunnel", Label: "Panel Tunnel", Path: filepath.Join(base, "portix-panel-tunnel.log")},
					{ID: "apps_tunnel", Label: "Apps Tunnel", Path: filepath.Join(base, "portix-apps-tunnel.log")},
				}
			}
			list := []LogSource{
				{ID: "panel", Label: "Panel", Path: "/var/log/portix/portix.log"},
				{ID: "apps_tunnel", Label: "Apps Tunnel", Path: "/var/log/portix/portix-apps-tunnel.log"},
				{ID: "panel_tunnel", Label: "Panel Tunnel", Path: "/var/log/portix/portix-panel-tunnel.log"},
				{ID: "nginx", Label: "Nginx Error", Path: "/var/log/nginx/error.log"},
				{ID: "php_fpm", Label: "PHP-FPM 8.3", Path: "/var/log/php83/error.log"},
				{ID: "ssh", Label: "SSH", Path: "/var/log/messages", Filter: "sshd"},
				{ID: "fail2ban", Label: "fail2ban", Path: "/var/log/fail2ban.log"},
				{ID: "thermal", Label: "Power & Thermal", Path: "/var/log/portix/thermal.log"},
				{ID: "boot", Label: "Boot", Path: "/var/log/portixos-boot.log"},
				{ID: "shutdown", Label: "Shutdown", Path: "/var/log/portixos-shutdown.log"},
				{ID: "backups", Label: "Backups", Path: "/var/log/portixos-backup.log"},
				{ID: "cron", Label: "Cron Jobs", Path: "/var/log/portix/cron.log"},
				{ID: "ui", Label: "Mobile UI", Path: "/var/log/portixos-ui.log"},
			}
			// Append per-site nginx error logs dynamically
			if matches, err := filepath.Glob("/var/log/nginx/*-error.log"); err == nil {
				sort.Strings(matches)
				for _, m := range matches {
					base := strings.TrimSuffix(filepath.Base(m), "-error.log")
					safeID := "site_" + strings.ReplaceAll(strings.ReplaceAll(base, ".", "_"), "-", "_")
					list = append(list, LogSource{ID: safeID, Label: "Site: " + base, Path: m})
				}
			}
			return list
		},
	}
}

func classifyLogLevel(raw string) string {
	low := strings.ToLower(raw)
	if strings.Contains(low, " err ") || strings.Contains(low, "[emerg]") || strings.Contains(low, "[crit]") ||
		strings.Contains(low, "[error]") || strings.Contains(low, "panic:") || strings.Contains(low, "fatal:") ||
		strings.Contains(low, "backup warn") {
		if strings.Contains(low, "backup warn") {
			return "warn"
		}
		return "error"
	}
	if strings.Contains(low, " wrn ") || strings.Contains(low, "[warn]") || strings.Contains(low, "warn ") ||
		strings.Contains(low, "warning:") || strings.Contains(low, "timeout") || strings.Contains(low, "refused") {
		return "warn"
	}
	if strings.Contains(low, " inf ") || strings.Contains(low, "hard_fail=false") {
		if strings.Contains(low, "registered") || strings.Contains(low, "healthy") || strings.Contains(low, "ready") {
			return "ok"
		}
		return "info"
	}
	san := strings.ReplaceAll(low, "hard_fail=false", "")
	if strings.Contains(san, "error") || strings.Contains(san, "failed") || strings.Contains(san, "crash") {
		return "error"
	}
	if strings.Contains(san, "warn") {
		return "warn"
	}
	if strings.Contains(san, "backup ok") || strings.Contains(san, "registered") || strings.Contains(san, "accepted") || strings.Contains(san, "started") {
		return "ok"
	}
	return "info"
}

func readFileTail(path string, maxBytes int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	truncated := false
	if st.Size() > maxBytes {
		if _, err := f.Seek(st.Size()-maxBytes, io.SeekStart); err == nil {
			truncated = true
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", st.Size(), err
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	if truncated {
		if idx := strings.IndexByte(s, '\n'); idx >= 0 {
			s = s[idx+1:]
		}
	}
	return s, st.Size(), nil
}

// Sources returns the allowlisted log sources and their file sizes.
func (h *LogsHandler) Sources(c *gin.Context) {
	list := h.sourcesFn()
	for i := range list {
		if st, err := os.Stat(list[i].Path); err == nil {
			list[i].Size = st.Size()
		}
	}
	httputil.Success(c, gin.H{"sources": list})
}

func (h *LogsHandler) findSource(id string) (LogSource, bool) {
	for _, s := range h.sourcesFn() {
		if s.ID == id {
			return s, true
		}
	}
	return LogSource{}, false
}

// Read returns filtered tail lines for an allowlisted log source.
func (h *LogsHandler) Read(c *gin.Context) {
	src, ok := h.findSource(c.Param("source"))
	if !ok {
		httputil.Error(c, http.StatusNotFound, "unknown log source")
		return
	}
	limit := 200
	if n, err := strconv.Atoi(c.Query("lines")); err == nil && n >= 10 && n <= 1000 {
		limit = n
	}
	query := strings.ToLower(strings.TrimSpace(c.Query("q")))
	levelFilter := strings.ToLower(strings.TrimSpace(c.Query("level")))

	limitBytes := h.maxBytes
	if src.Filter != "" {
		limitBytes = 256 * 1024
	}
	raw, sz, err := readFileTail(src.Path, limitBytes)
	if err != nil {
		httputil.Success(c, gin.H{"source": src.ID, "label": src.Label, "size": 0, "lines": []LogLine{}, "counts": gin.H{"error": 0, "warn": 0}})
		return
	}

	rawLines := strings.Split(raw, "\n")
	var matched []LogLine
	errCount, warnCount := 0, 0
	for i := len(rawLines) - 1; i >= 0 && len(matched) < limit; i-- {
		ln := strings.TrimSpace(rawLines[i])
		if ln == "" {
			continue
		}
		if src.Filter != "" && !strings.Contains(strings.ToLower(ln), src.Filter) {
			continue
		}
		lvl := classifyLogLevel(ln)
		if lvl == "error" {
			errCount++
		} else if lvl == "warn" {
			warnCount++
		}
		if levelFilter != "" && levelFilter != "all" && lvl != levelFilter {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(ln), query) {
			continue
		}
		matched = append(matched, LogLine{Text: ln, Level: lvl})
	}
	// Restore chronological order (oldest -> newest)
	for i, j := 0, len(matched)-1; i < j; i, j = i+1, j-1 {
		matched[i], matched[j] = matched[j], matched[i]
	}
	if matched == nil {
		matched = []LogLine{}
	}
	httputil.Success(c, gin.H{
		"source": src.ID,
		"label":  src.Label,
		"path":   src.Path,
		"size":   sz,
		"lines":  matched,
		"counts": gin.H{"error": errCount, "warn": warnCount},
	})
}

// Clear safely truncates an allowlisted log file (never deletes/unlinks active fd).
func (h *LogsHandler) Clear(c *gin.Context) {
	src, ok := h.findSource(c.Param("source"))
	if !ok {
		httputil.Error(c, http.StatusNotFound, "unknown log source")
		return
	}
	if src.Filter != "" {
		httputil.Error(c, http.StatusBadRequest, "filtered system logs cannot be cleared individually")
		return
	}
	if err := os.Truncate(src.Path, 0); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"cleared": src.ID})
}
