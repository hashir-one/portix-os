package main

import (
	"encoding/json"
	"testing"
)

func TestParseReleaseVersion(t *testing.T) {
	raw := `NAME="PortixOS"
VERSION="v1.1.0"
VARIANT="mobile-on5xelte"
`
	if got := parseReleaseVersion(raw); got != "v1.1.0" {
		t.Fatalf("got %q want v1.1.0", got)
	}
	if got := parseReleaseVersion("NAME=\"PortixOS\"\n"); got != "v1.0.3" {
		t.Fatalf("expected fallback v1.0.3, got %q", got)
	}
}

func TestParseOTAState(t *testing.T) {
	raw := `
CURRENT=v1.0.3
LATEST=v1.1.0
AVAILABLE=1
NOTES=Added SD storage and OTA updater
CHANNEL=stable
`
	st := parseOTAState(raw)
	if st["CURRENT"] != "v1.0.3" || st["LATEST"] != "v1.1.0" || st["AVAILABLE"] != "1" || st["CHANNEL"] != "stable" {
		t.Fatalf("unexpected state map: %+v", st)
	}
	if st["NOTES"] != "Added SD storage and OTA updater" {
		t.Fatalf("unexpected notes: %q", st["NOTES"])
	}
}

func TestOTAStatusJSONDecode(t *testing.T) {
	sample := `{"version":"v1.0.3","latest":"v1.1.0","available":true,"channel":"stable","repo":"hashir-one/portix-os","notes":"Bug fixes","checked_at":"2026-12-30T16:00:00Z","has_rollback":true,"rollback_version":"v1.0.2","sig_pinned":true}`
	var st OTAStatus
	if err := json.Unmarshal([]byte(sample), &st); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if st.Version != "v1.0.3" || !st.Available || !st.HasRollback || !st.SigPinned || st.RollbackVersion != "v1.0.2" {
		t.Fatalf("unexpected decoded status: %+v", st)
	}
}
