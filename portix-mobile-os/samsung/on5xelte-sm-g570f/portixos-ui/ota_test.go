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
	sample := `{"version":"v1.0.3","latest":"v1.1.0","available":true,"channel":"stable","repo":"hashir-one/portix-os","notes":"Bug fixes","size_bytes":19265308,"checked_at":"2026-12-30T16:00:00Z","has_rollback":true,"rollback_version":"v1.0.2","sig_pinned":true}`
	var st OTAStatus
	if err := json.Unmarshal([]byte(sample), &st); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if st.Version != "v1.0.3" || !st.Available || !st.HasRollback || !st.SigPinned || st.RollbackVersion != "v1.0.2" || st.SizeBytes != 19265308 {
		t.Fatalf("unexpected decoded status: %+v", st)
	}
}

func TestParseOTAProgressAndHelpers(t *testing.T) {
	raw := "PHASE=downloading\nPCT=42\nDL_BYTES=8100000\nTOTAL_BYTES=19265308\nDETAIL=Downloading v1.1.2: 7.7 MB / 18.4 MB (42%)\n"
	p := parseOTAProgress(raw)
	if !p.Active || p.Phase != "downloading" || p.Percent != 42 || p.DLBytes != 8100000 || p.TotalBytes != 19265308 {
		t.Fatalf("unexpected progress: %+v", p)
	}
	if pDone := parseOTAProgress("PHASE=done\nPCT=150\n"); pDone.Active || pDone.Percent != 100 {
		t.Fatalf("expected inactive clamped 100%%, got %+v", pDone)
	}
	if got := formatOTASize(19265308); got != "18.4 MB" {
		t.Fatalf("expected 18.4 MB, got %q", got)
	}
	if got := formatOTASize(0); got != "—" {
		t.Fatalf("expected em-dash, got %q", got)
	}
	lines := trimOTALogLines("2026-12-30T22:55:12+05:30 Signature verified\n2026-12-30T22:55:15+05:30 SHA-256 verified\n2026-12-30T22:55:18+05:30 Done\n", 2)
	if len(lines) != 2 || lines[0] != "22:55:15 SHA-256 verified" || lines[1] != "22:55:18 Done" {
		t.Fatalf("unexpected trimmed log lines: %#v", lines)
	}
}
