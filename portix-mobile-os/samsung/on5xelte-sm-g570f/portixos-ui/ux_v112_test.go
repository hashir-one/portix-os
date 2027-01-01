package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEvaluateBootHealthTruthful(t *testing.T) {
	// 1. Fully online + tunnel ready -> emerald Online · <panelDom>
	ch, txt, col, ok := evaluateBootHealth("10.0.0.5", "", "172.16.42.1", "portix.hashir.one", true, true, true, true, true, true, true)
	if !ok || ch != [5]int{2, 2, 2, 2, 2} || txt != "Online · portix.hashir.one" || col != bootEmerald {
		t.Fatalf("online case mismatch: ok=%v ch=%v txt=%q col=%v", ok, ch, txt, col)
	}

	// 2. Wi-Fi connected, NO internet -> NEVER green Online!
	ch, txt, col, ok = evaluateBootHealth("10.0.0.5", "", "172.16.42.1", "portix.hashir.one", false, true, true, true, true, false, true)
	if ok || ch[0] != 1 || ch[3] != 1 || strings.Contains(txt, "Online") || col != ColAmber {
		t.Fatalf("offline wifi case lied: ok=%v ch=%v txt=%q col=%v", ok, ch, txt, col)
	}

	// 3. No Wi-Fi, USB rescue only
	ch, txt, col, ok = evaluateBootHealth("", "", "172.16.42.1", "portix.hashir.one", false, true, true, true, false, false, true)
	if ok || ch[0] != 1 || ch[3] != 0 || !strings.Contains(txt, "USB") || col != ColAmber {
		t.Fatalf("usb-only case mismatch: ok=%v ch=%v txt=%q col=%v", ok, ch, txt, col)
	}

	// 4. Completely disconnected
	ch, txt, col, ok = evaluateBootHealth("", "", "", "portix.hashir.one", false, true, true, true, false, false, true)
	if ok || ch[0] != 0 || !strings.Contains(txt, "No network") || col != ColRose {
		t.Fatalf("no-network case mismatch: ok=%v ch=%v txt=%q col=%v", ok, ch, txt, col)
	}

	// 5. Internet OK but tunnel /ready != 200
	ch, txt, col, ok = evaluateBootHealth("10.0.0.5", "", "", "portix.hashir.one", true, true, true, true, true, false, true)
	if ok || ch[3] != 1 || !strings.Contains(txt, "Tunnel offline") || col != ColAmber {
		t.Fatalf("tunnel-down case mismatch: ok=%v ch=%v txt=%q col=%v", ok, ch, txt, col)
	}
}

func TestIsVersionNewerAndRelativeTime(t *testing.T) {
	if !isVersionNewer("v1.1.12", "v1.1.11") || !isVersionNewer("v1.2.0", "v1.1.99") {
		t.Fatalf("expected newer versions to return true")
	}
	if isVersionNewer("v1.1.11", "v1.1.11") || isVersionNewer("v1.1.10", "v1.1.11") || isVersionNewer("", "v1.1.11") {
		t.Fatalf("expected equal/older/empty versions to return false")
	}

	now := time.Date(2027, 1, 1, 18, 30, 0, 0, time.UTC)
	if got := formatRelativeTime(now.Add(-20*time.Second).Format(time.RFC3339), now); got != "Just now" {
		t.Fatalf("got %q want Just now", got)
	}
	if got := formatRelativeTime(now.Add(-4*time.Minute).Format(time.RFC3339), now); got != "4m ago" {
		t.Fatalf("got %q want 4m ago", got)
	}
	if got := formatRelativeTime(now.Add(-3*time.Hour).Format(time.RFC3339), now); got != "3h ago" {
		t.Fatalf("got %q want 3h ago", got)
	}
	if got := formatRelativeTime("", now); got != "Not checked yet" {
		t.Fatalf("got %q want Not checked yet", got)
	}
}

func TestReadAndConsumePostUpdateMarker(t *testing.T) {
	p := filepath.Join(t.TempDir(), "post-update")
	if err := os.WriteFile(p, []byte("PREV=v1.1.11\nNEW=v1.1.12\nCODENAME=Nova\n"), 0644); err != nil {
		t.Fatal(err)
	}
	info, ok := readAndConsumePostUpdateFile(p)
	if !ok || info.PrevVersion != "v1.1.11" || info.NewVersion != "v1.1.12" || info.Codename != "Nova" {
		t.Fatalf("unexpected marker info: ok=%v info=%#v", ok, info)
	}
	// Second read must return false (plays exactly once!)
	if _, ok2 := readAndConsumePostUpdateFile(p); ok2 {
		t.Fatalf("marker was not deleted after first read")
	}
}

func TestUpdatesProgressNoDuplicateSize(t *testing.T) {
	prog := OTAProgress{
		Phase:      "downloading",
		DLBytes:    5500000,
		TotalBytes: 18500000,
		Detail:     "Downloading v1.1.12: 5.5 MB / 18.5 MB (29%)",
	}
	got := formatDownloadSubline(prog, "fallback")
	if strings.Count(got, "MB / ") != 1 {
		t.Fatalf("expected single MB readout, got %q", got)
	}
}
