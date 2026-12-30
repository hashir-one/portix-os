package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

const (
	portixosReleaseFile = "/etc/portixos-release"
	otaStateFile        = "/etc/portix/ota-state"
	otaScriptBin        = "/usr/local/bin/portixos-ota"
)

type OTAStatus struct {
	Version         string `json:"version"`
	Latest          string `json:"latest"`
	Available       bool   `json:"available"`
	Channel         string `json:"channel"`
	Repo            string `json:"repo"`
	Notes           string `json:"notes"`
	CheckedAt       string `json:"checked_at"`
	HasRollback     bool   `json:"has_rollback"`
	RollbackVersion string `json:"rollback_version"`
	SigPinned       bool   `json:"sig_pinned"`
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
