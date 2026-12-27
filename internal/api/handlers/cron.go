package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/gin-gonic/gin"
)

const (
	cronBeginMarker = "# BEGIN PORTIX CRON"
	cronEndMarker   = "# END PORTIX CRON"
)

var cronFieldRe = regexp.MustCompile(`^[0-9*/,\-]+$`)

// CronJob represents a managed scheduled task in Portix.
type CronJob struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	JobType    string `json:"job_type"`
	Schedule   string `json:"schedule"`
	Command    string `json:"command"`
	Enabled    bool   `json:"enabled"`
	LastRun    string `json:"last_run"`
	LastStatus string `json:"last_status"`
	CreatedAt  string `json:"created_at"`
}

// CronHistoryEntry records one execution result.
type CronHistoryEntry struct {
	ID         int64  `json:"id"`
	JobID      int64  `json:"job_id"`
	Status     string `json:"status"`
	Output     string `json:"output"`
	DurationMs int64  `json:"duration_ms"`
	RanAt      string `json:"ran_at"`
}

// CronHandler manages structured BusyBox/Linux cron jobs.
type CronHandler struct {
	mu          sync.Mutex
	crontabPath string
	dbFn        func() *sql.DB
}

// NewCronHandler returns a CronHandler configured for the host.
func NewCronHandler() *CronHandler {
	return &CronHandler{
		crontabPath: "/etc/crontabs/root",
		dbFn:        database.DB,
	}
}

func validateCronExpr(expr string) error {
	expr = strings.TrimSpace(expr)
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return fmt.Errorf("cron schedule must have 5 fields (min hour dom mon dow)")
	}
	for _, f := range fields {
		if !cronFieldRe.MatchString(f) {
			return fmt.Errorf("invalid cron token: %q", f)
		}
	}
	return nil
}

func validateCronJob(jobType, cmd string) error {
	switch jobType {
	case "shell":
		if strings.TrimSpace(cmd) == "" {
			return fmt.Errorf("shell command is required")
		}
		if strings.ContainsAny(cmd, "\r\n") {
			return fmt.Errorf("shell command must be a single line")
		}
	case "http_get":
		c := strings.TrimSpace(cmd)
		if !strings.HasPrefix(c, "http://") && !strings.HasPrefix(c, "https://") {
			return fmt.Errorf("http_get target must start with http:// or https://")
		}
		if strings.ContainsAny(c, " \t\r\n'\"`;|&$()\\<>") {
			return fmt.Errorf("invalid characters in URL")
		}
	case "backup_db", "backup_full", "log_trim", "drop_caches":
		return nil
	default:
		return fmt.Errorf("unsupported job_type %q", jobType)
	}
	return nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func buildCronCommand(jobType, raw string) string {
	switch jobType {
	case "http_get":
		return "curl -fsSL --max-time 30 " + shellSingleQuote(strings.TrimSpace(raw))
	case "backup_db":
		return "/usr/local/bin/portixos-backup --label cron"
	case "backup_full":
		return "/usr/local/bin/portixos-backup --with-sites --label cron"
	case "log_trim":
		return "sh -c 'for f in /var/log/portix/*.log /var/log/nginx/*.log; do [ -f \"$f\" ] && [ $(wc -c < \"$f\") -gt 2097152 ] && tail -n 500 \"$f\" > \"$f.tmp\" && mv \"$f.tmp\" \"$f\"; done; echo logs trimmed'"
	case "drop_caches":
		return "sh -c 'sync; echo 3 > /proc/sys/vm/drop_caches && echo caches dropped'"
	default:
		return strings.TrimSpace(raw)
	}
}

// mergeCrontabBlock replaces or appends the Portix-managed cron block while keeping all system lines intact.
func mergeCrontabBlock(existing string, jobs []CronJob) string {
	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	var kept []string
	inBlock := false
	for _, ln := range strings.Split(norm, "\n") {
		trim := strings.TrimSpace(ln)
		if trim == cronBeginMarker {
			inBlock = true
			continue
		}
		if trim == cronEndMarker {
			inBlock = false
			continue
		}
		if !inBlock {
			kept = append(kept, ln)
		}
	}
	// Trim trailing blank lines before appending block
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}

	var block []string
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		cmd := buildCronCommand(j.JobType, j.Command)
		safeName := strings.ReplaceAll(strings.ReplaceAll(j.Name, "\n", " "), "\r", " ")
		block = append(block, fmt.Sprintf("# [portix:%d] %s", j.ID, safeName))
		block = append(block, fmt.Sprintf("%s\t%s >> /var/log/portix/cron.log 2>&1", strings.TrimSpace(j.Schedule), cmd))
	}

	var out strings.Builder
	if len(kept) > 0 {
		out.WriteString(strings.Join(kept, "\n"))
		out.WriteString("\n")
	}
	if len(block) > 0 {
		out.WriteString("\n" + cronBeginMarker + "\n")
		out.WriteString(strings.Join(block, "\n"))
		out.WriteString("\n" + cronEndMarker + "\n")
	}
	return out.String()
}

func (h *CronHandler) syncCrontab() error {
	if config.Get().Mode == config.ModeAndroid {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	jobs, err := h.queryJobs()
	if err != nil {
		return err
	}
	origBytes, _ := os.ReadFile(h.crontabPath)
	merged := mergeCrontabBlock(string(origBytes), jobs)

	if err := os.MkdirAll(filepath.Dir(h.crontabPath), 0755); err != nil {
		return err
	}
	tmp := h.crontabPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(merged), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, h.crontabPath)
}

func (h *CronHandler) queryJobs() ([]CronJob, error) {
	rows, err := h.dbFn().Query(`
		SELECT id, name, job_type, schedule, command, enabled,
		       COALESCE(CAST(last_run AS TEXT), ''), COALESCE(last_status, ''),
		       COALESCE(CAST(created_at AS TEXT), '')
		FROM cron_jobs ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	jobs := []CronJob{}
	for rows.Next() {
		var j CronJob
		var en int
		if err := rows.Scan(&j.ID, &j.Name, &j.JobType, &j.Schedule, &j.Command, &en, &j.LastRun, &j.LastStatus, &j.CreatedAt); err != nil {
			continue
		}
		j.Enabled = en != 0
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// List returns all managed cron jobs.
func (h *CronHandler) List(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Success(c, gin.H{"jobs": []CronJob{}, "supported": false})
		return
	}
	jobs, err := h.queryJobs()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"jobs": jobs, "supported": true})
}

// Create adds a cron job and syncs /etc/crontabs/root.
func (h *CronHandler) Create(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Cron jobs are only available in Linux/PortixOS mode")
		return
	}
	var req struct {
		Name     string `json:"name"`
		JobType  string `json:"job_type"`
		Schedule string `json:"schedule"`
		Command  string `json:"command"`
		Enabled  *bool  `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Schedule = strings.TrimSpace(req.Schedule)
	if req.Name == "" {
		httputil.Error(c, http.StatusBadRequest, "job name is required")
		return
	}
	if req.JobType == "" {
		req.JobType = "shell"
	}
	if err := validateCronExpr(req.Schedule); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateCronJob(req.JobType, req.Command); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	en := 1
	if req.Enabled != nil && !*req.Enabled {
		en = 0
	}
	res, err := h.dbFn().Exec(
		`INSERT INTO cron_jobs (name, job_type, schedule, command, enabled) VALUES (?, ?, ?, ?, ?)`,
		req.Name, req.JobType, req.Schedule, strings.TrimSpace(req.Command), en,
	)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	id, _ := res.LastInsertId()
	if err := h.syncCrontab(); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "saved to DB but crontab sync failed: "+err.Error())
		return
	}
	httputil.Created(c, gin.H{"id": id})
}

// Update modifies an existing cron job.
func (h *CronHandler) Update(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Cron jobs are only available in Linux/PortixOS mode")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid job id")
		return
	}
	var req struct {
		Name     *string `json:"name"`
		JobType  *string `json:"job_type"`
		Schedule *string `json:"schedule"`
		Command  *string `json:"command"`
		Enabled  *bool   `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid request body")
		return
	}
	var cur CronJob
	var en int
	if err := h.dbFn().QueryRow(`SELECT id, name, job_type, schedule, command, enabled FROM cron_jobs WHERE id = ?`, id).
		Scan(&cur.ID, &cur.Name, &cur.JobType, &cur.Schedule, &cur.Command, &en); err != nil {
		httputil.Error(c, http.StatusNotFound, "cron job not found")
		return
	}
	cur.Enabled = en != 0
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		cur.Name = strings.TrimSpace(*req.Name)
	}
	if req.JobType != nil {
		cur.JobType = strings.TrimSpace(*req.JobType)
	}
	if req.Schedule != nil {
		cur.Schedule = strings.TrimSpace(*req.Schedule)
	}
	if req.Command != nil {
		cur.Command = strings.TrimSpace(*req.Command)
	}
	if req.Enabled != nil {
		cur.Enabled = *req.Enabled
	}
	if err := validateCronExpr(cur.Schedule); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateCronJob(cur.JobType, cur.Command); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	enVal := 0
	if cur.Enabled {
		enVal = 1
	}
	if _, err := h.dbFn().Exec(
		`UPDATE cron_jobs SET name=?, job_type=?, schedule=?, command=?, enabled=?, updated_at=CURRENT_TIMESTAMP WHERE id=?`,
		cur.Name, cur.JobType, cur.Schedule, cur.Command, enVal, id,
	); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if err := h.syncCrontab(); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "crontab sync failed: "+err.Error())
		return
	}
	httputil.Success(c, cur)
}

// Delete removes a cron job and updates /etc/crontabs/root.
func (h *CronHandler) Delete(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Cron jobs are only available in Linux/PortixOS mode")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid job id")
		return
	}
	if _, err := h.dbFn().Exec(`DELETE FROM cron_jobs WHERE id = ?`, id); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if err := h.syncCrontab(); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "crontab sync failed: "+err.Error())
		return
	}
	httputil.Success(c, gin.H{"deleted": id})
}

// RunNow executes a cron job immediately (60s timeout) and records output in cron_history.
func (h *CronHandler) RunNow(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Cron jobs are only available in Linux/PortixOS mode")
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid job id")
		return
	}
	var jobType, cmdRaw string
	if err := h.dbFn().QueryRow(`SELECT job_type, command FROM cron_jobs WHERE id = ?`, id).Scan(&jobType, &cmdRaw); err != nil {
		httputil.Error(c, http.StatusNotFound, "cron job not found")
		return
	}
	cmdStr := buildCronCommand(jobType, cmdRaw)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdStr)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	runErr := cmd.Run()
	dur := time.Since(start).Milliseconds()

	out := buf.String()
	if len(out) > 16384 {
		out = out[:16384] + "\n...(truncated)"
	}
	status := "ok"
	if runErr != nil {
		status = "failed"
		if out == "" {
			out = runErr.Error()
		} else {
			out += "\n[exit error: " + runErr.Error() + "]"
		}
	}
	_, _ = h.dbFn().Exec(`INSERT INTO cron_history (job_id, status, output, duration_ms) VALUES (?, ?, ?, ?)`, id, status, out, dur)
	_, _ = h.dbFn().Exec(`UPDATE cron_jobs SET last_run = CURRENT_TIMESTAMP, last_status = ? WHERE id = ?`, status, id)
	httputil.Success(c, gin.H{"status": status, "output": out, "duration_ms": dur})
}

// Logs returns the last 20 execution entries for a cron job.
func (h *CronHandler) Logs(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid job id")
		return
	}
	rows, err := h.dbFn().Query(`SELECT id, job_id, status, output, duration_ms, COALESCE(CAST(ran_at AS TEXT), '') FROM cron_history WHERE job_id = ? ORDER BY id DESC LIMIT 20`, id)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	hist := []CronHistoryEntry{}
	for rows.Next() {
		var e CronHistoryEntry
		if rows.Scan(&e.ID, &e.JobID, &e.Status, &e.Output, &e.DurationMs, &e.RanAt) == nil {
			hist = append(hist, e)
		}
	}
	httputil.Success(c, gin.H{"history": hist})
}
