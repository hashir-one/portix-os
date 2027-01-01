package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	portixosReleaseFile      = "/etc/portixos-release"
	otaStateFile             = "/etc/portix/ota-state"
	otaProgressFile          = "/run/portixos-ota-progress"
	otaPostUpdateFile        = "/run/portixos-post-update"
	otaLogFile               = "/var/log/portix/ota.log"
	otaScriptBin             = "/usr/local/bin/portixos-ota"
	defaultOSVersionFallback = "unknown"
)

type PostUpdateInfo struct {
	PrevVersion string
	NewVersion  string
	Codename    string
}

func parseVersionTuple(v string) (int, int, int) {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < len(parts) && i < 3; i++ {
		out[i], _ = strconv.Atoi(parts[i])
	}
	return out[0], out[1], out[2]
}

// isVersionNewer mirrors portixos-ota.sh's ver_gt semantic check.
func isVersionNewer(latest, current string) bool {
	if strings.TrimSpace(latest) == "" || strings.TrimSpace(current) == "" || current == defaultOSVersionFallback {
		return false
	}
	a1, a2, a3 := parseVersionTuple(latest)
	b1, b2, b3 := parseVersionTuple(current)
	if a1 != b1 {
		return a1 > b1
	}
	if a2 != b2 {
		return a2 > b2
	}
	return a3 > b3
}

// formatRelativeTime turns an ISO-8601 timestamp into concise UI text ("Just now", "4m ago", "2h ago", "Jan 1 18:10").
func formatRelativeTime(iso string, now time.Time) string {
	iso = strings.TrimSpace(iso)
	if iso == "" {
		return "Not checked yet"
	}
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		if len(iso) > 19 {
			return iso[:19]
		}
		return iso
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "Just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return t.In(now.Location()).Format("Jan 2 15:04")
	}
}

func readAndConsumePostUpdateFile(path string) (PostUpdateInfo, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return PostUpdateInfo{}, false
	}
	_ = os.Remove(path)
	kv := parseOTAState(string(b))
	info := PostUpdateInfo{
		PrevVersion: kv["PREV"],
		NewVersion:  kv["NEW"],
		Codename:    kv["CODENAME"],
	}
	if info.NewVersion == "" {
		return PostUpdateInfo{}, false
	}
	return info, true
}

func ReadAndConsumePostUpdateMarker() (PostUpdateInfo, bool) {
	return readAndConsumePostUpdateFile(otaPostUpdateFile)
}

func checkTunnelReadyHTTP(url string) bool {
	c := http.Client{Timeout: 900 * time.Millisecond}
	resp, err := c.Get(url)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func formatDownloadSubline(prog OTAProgress, fallback string) string {
	det := strings.TrimSpace(prog.Detail)
	if prog.Phase == "downloading" && prog.TotalBytes > 0 {
		if det != "" && strings.Contains(det, "MB") {
			return det
		}
		return formatOTASize(prog.DLBytes) + " / " + formatOTASize(prog.TotalBytes)
	}
	return firstNonEmpty(det, fallback)
}

type ReleaseInfo struct {
	Version    string
	Codename   string
	PrettyName string
}

type OTAStatus struct {
	Version         string `json:"version"`
	Codename        string `json:"codename"`
	PrettyName      string `json:"pretty_name"`
	Latest          string `json:"latest"`
	LatestCodename  string `json:"latest_codename"`
	Available       bool   `json:"available"`
	Channel         string `json:"channel"`
	Repo            string `json:"repo"`
	Notes           string `json:"notes"`
	SizeBytes       int64  `json:"size_bytes"`
	CheckedAt       string `json:"checked_at"`
	HasRollback     bool   `json:"has_rollback"`
	RollbackVersion string `json:"rollback_version"`
	SigPinned       bool   `json:"sig_pinned"`
}

type OTAProgress struct {
	Phase      string
	Percent    int
	DLBytes    int64
	TotalBytes int64
	Detail     string
	Active     bool
}

func formatOTASize(bytes int64) string {
	if bytes <= 0 {
		return "—"
	}
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.0f KB", float64(bytes)/1024.0)
	}
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1024.0*1024.0))
}

func parseOTAProgress(raw string) OTAProgress {
	kv := parseOTAState(raw)
	pct, _ := strconv.Atoi(kv["PCT"])
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	dl, _ := strconv.ParseInt(kv["DL_BYTES"], 10, 64)
	tot, _ := strconv.ParseInt(kv["TOTAL_BYTES"], 10, 64)
	ph := strings.ToLower(strings.TrimSpace(kv["PHASE"]))
	active := false
	switch ph {
	case "checking", "verifying", "downloading", "verifying_sha", "extracting", "installing", "migrating", "restarting", "rolling_back":
		active = true
	}
	return OTAProgress{
		Phase:      ph,
		Percent:    pct,
		DLBytes:    dl,
		TotalBytes: tot,
		Detail:     kv["DETAIL"],
		Active:     active,
	}
}

func trimOTALogLines(raw string, maxLines int) []string {
	if maxLines <= 0 {
		return nil
	}
	rawLines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var cleaned []string
	for _, ln := range rawLines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		// Shorten ISO timestamp prefix (e.g. "2026-12-30T22:55:12+05:30 msg" -> "22:55:12 msg")
		if len(ln) > 20 && ln[4] == '-' && ln[7] == '-' && ln[10] == 'T' {
			if sp := strings.IndexByte(ln, ' '); sp > 18 {
				ln = ln[11:19] + ln[sp:]
			}
		}
		cleaned = append(cleaned, ln)
	}
	if len(cleaned) > maxLines {
		cleaned = cleaned[len(cleaned)-maxLines:]
	}
	return cleaned
}

// ReadOTAProgress reads the live atomic progress file written by portixos-ota (zero forks).
func ReadOTAProgress() OTAProgress {
	b, err := os.ReadFile(otaProgressFile)
	if err != nil {
		return OTAProgress{}
	}
	return parseOTAProgress(string(b))
}

// ReadOTALogTail reads the last N lines of /var/log/portix/ota.log without spawning subprocesses.
func ReadOTALogTail(maxLines int) []string {
	f, err := os.Open(otaLogFile)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	const maxRead = 8192
	var start int64
	if fi.Size() > maxRead {
		start = fi.Size() - maxRead
	}
	if _, err := f.Seek(start, 0); err != nil {
		return nil
	}
	buf := make([]byte, fi.Size()-start)
	n, _ := f.Read(buf)
	if n <= 0 {
		return nil
	}
	return trimOTALogLines(string(buf[:n]), maxLines)
}

func unquoteReleaseVal(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		v = v[1 : len(v)-1]
	}
	v = strings.ReplaceAll(v, `\"`, `"`)
	return strings.TrimSpace(v)
}

func parseReleaseInfo(raw string) ReleaseInfo {
	ri := ReleaseInfo{Version: defaultOSVersionFallback}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := unquoteReleaseVal(kv[1])
		if v == "" {
			continue
		}
		switch k {
		case "VERSION":
			ri.Version = v
		case "CODENAME":
			ri.Codename = v
		case "PRETTY_NAME":
			ri.PrettyName = v
		}
	}
	return ri
}

func parseReleaseVersion(raw string) string {
	return parseReleaseInfo(raw).Version
}

func ReadReleaseInfo() ReleaseInfo {
	b, err := os.ReadFile(portixosReleaseFile)
	if err != nil {
		return ReleaseInfo{Version: defaultOSVersionFallback}
	}
	return parseReleaseInfo(string(b))
}

func formatVersionWithCodename(ver, codename string) string {
	ver = strings.TrimSpace(ver)
	codename = strings.TrimSpace(codename)
	if ver == "" {
		ver = defaultOSVersionFallback
	}
	if codename != "" {
		return ver + ` "` + codename + `"`
	}
	return ver
}

func parseOTAState(raw string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		if k != "" {
			out[k] = v
		}
	}
	return out
}

// ReadFastOTAInfo reads installed OS version, codename, and cached OTA state with zero subprocess forks.
func ReadFastOTAInfo() (version, codename, prettyName string, available bool, latest, latestCodename string) {
	ri := ReadReleaseInfo()
	version = ri.Version
	codename = ri.Codename
	prettyName = ri.PrettyName
	latest = version
	latestCodename = codename
	if b, err := os.ReadFile(otaStateFile); err == nil {
		st := parseOTAState(string(b))
		if st["AVAILABLE"] == "1" {
			available = true
		}
		if st["LATEST"] != "" {
			latest = st["LATEST"]
			if st["LATEST_CODENAME"] != "" {
				latestCodename = st["LATEST_CODENAME"]
			} else if latest != version {
				latestCodename = ""
			}
		}
		if available && !isVersionNewer(latest, version) {
			available = false
		}
	}
	return version, codename, prettyName, available, latest, latestCodename
}

func ReadDetailedOTAStatus() (OTAStatus, error) {
	out, err := exec.Command(otaScriptBin, "status", "--json").Output()
	if err != nil {
		return OTAStatus{}, fmt.Errorf("ota status: %w", err)
	}
	var st OTAStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return OTAStatus{}, fmt.Errorf("ota status parse: %w", err)
	}
	return st, nil
}

func CheckOTAUpdates() (OTAStatus, error) {
	out, err := exec.Command(otaScriptBin, "check", "--json").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return OTAStatus{}, fmt.Errorf("%s", msg)
	}
	var st OTAStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return OTAStatus{}, fmt.Errorf("ota check parse: %w", err)
	}
	return st, nil
}

// runOTADetached runs portixos-ota in its own session with stdio detached so restarting portixos-ui mid-update cannot cause SIGPIPE.
func runOTADetached(args ...string) error {
	cmd := exec.Command(otaScriptBin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Run(); err != nil {
		logs := ReadOTALogTail(8)
		for i := len(logs) - 1; i >= 0; i-- {
			if strings.Contains(logs[i], "ERROR:") || strings.Contains(logs[i], "FAILED") {
				return fmt.Errorf("%s", logs[i])
			}
		}
		if len(logs) > 0 {
			return fmt.Errorf("%s", logs[len(logs)-1])
		}
		return err
	}
	return nil
}

func ApplyOTAUpdate() error {
	return runOTADetached("apply", "--yes")
}

func RollbackOTAUpdate() error {
	return runOTADetached("rollback")
}

func SetOTAChannel(ch string) error {
	if ch != "stable" && ch != "beta" {
		return fmt.Errorf("invalid channel: %s", ch)
	}
	out, err := exec.Command(otaScriptBin, "channel", ch).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
	}
	return nil
}
