package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const (
	portixosReleaseFile = "/etc/portixos-release"
	otaStateFile        = "/etc/portix/ota-state"
	otaProgressFile     = "/run/portixos-ota-progress"
	otaLogFile          = "/var/log/portix/ota.log"
	otaScriptBin        = "/usr/local/bin/portixos-ota"
)

type OTAStatus struct {
	Version         string `json:"version"`
	Latest          string `json:"latest"`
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

func parseReleaseVersion(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "VERSION=") {
			continue
		}
		v := strings.TrimSpace(strings.TrimPrefix(line, "VERSION="))
		v = strings.Trim(v, "\"'")
		if v != "" {
			return v
		}
	}
	return "v1.0.3"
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

// ReadFastOTAInfo reads installed OS version and cached OTA state with zero subprocess forks.
func ReadFastOTAInfo() (version string, available bool, latest string) {
	version = "v1.1.0"
	if b, err := os.ReadFile(portixosReleaseFile); err == nil {
		version = parseReleaseVersion(string(b))
	}
	latest = version
	if b, err := os.ReadFile(otaStateFile); err == nil {
		st := parseOTAState(string(b))
		if st["AVAILABLE"] == "1" {
			available = true
		}
		if st["LATEST"] != "" {
			latest = st["LATEST"]
		}
	}
	return version, available, latest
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

// runOTADetached runs portixos-ota in its own session so restarting portixos-ui mid-update cannot abort it.
func runOTADetached(args ...string) error {
	cmd := exec.Command(otaScriptBin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("%s", msg)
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
