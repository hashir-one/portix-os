package main

import (
	"encoding/json"
	"testing"
)

func TestParseReleaseVersion(t *testing.T) {
	raw := `NAME="PortixOS"
EDITION="Mobile"
SERIES="1.1"
CODENAME="Nova"
VERSION="v1.1.3"
PRETTY_NAME="PortixOS Mobile 1.1 \"Nova\" (v1.1.3)"
VARIANT="mobile-on5xelte"
`
	ri := parseReleaseInfo(raw)
	if ri.Version != "v1.1.3" || ri.Codename != "Nova" || ri.PrettyName != `PortixOS Mobile 1.1 "Nova" (v1.1.3)` {
		t.Fatalf("unexpected release info: %+v", ri)
	}
	if got := parseReleaseVersion(raw); got != "v1.1.3" {
		t.Fatalf("got %q want v1.1.3", got)
	}
	if got := parseReleaseVersion("NAME=\"PortixOS\"\n"); got != defaultOSVersionFallback {
		t.Fatalf("expected fallback %q, got %q", defaultOSVersionFallback, got)
	}
	if got := formatVersionWithCodename("v1.1.3", "Nova"); got != `v1.1.3 "Nova"` {
		t.Fatalf("unexpected formatted label: %q", got)
	}
	if got := formatVersionWithCodename("v1.1.2", ""); got != "v1.1.2" {
		t.Fatalf("unexpected codename-less label: %q", got)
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
	sample := `{"version":"v1.1.2","codename":"","pretty_name":"","latest":"v1.1.3","latest_codename":"Nova","available":true,"channel":"stable","repo":"hashir-one/portix-os","notes":"Celestial codenames","size_bytes":19265308,"checked_at":"2026-12-30T16:00:00Z","has_rollback":true,"rollback_version":"v1.1.1","sig_pinned":true}`
	var st OTAStatus
	if err := json.Unmarshal([]byte(sample), &st); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if st.Version != "v1.1.2" || st.LatestCodename != "Nova" || !st.Available || !st.HasRollback || !st.SigPinned || st.RollbackVersion != "v1.1.1" || st.SizeBytes != 19265308 {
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
