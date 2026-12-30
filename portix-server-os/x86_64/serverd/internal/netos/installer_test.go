package netos

import (
	"strings"
	"testing"
)

func TestInstallerIngestSanitizesControlBytes(t *testing.T) {
	ir := NewInstallerRunner(false)
	cases := []string{
		"{\"pct\":33,\"phase\":\"format\",\"stage\":\"Formatting /dev/sda3 as ext4 (PORTIX_ROOT)...\",\"line\":\"\t32768, 98304, 163840\"}",
		"{\"pct\":33,\"phase\":\"format\",\"stage\":\"Formatting /dev/sda3 as ext4 (PORTIX_ROOT)...\",\"line\":\"Writing superblocks and filesystem accounting information: 0/156\b\b\b\b\b     \b\b\b\b\bdone\"}",
		"{\"pct\":38,\"phase\":\"extract\",\"stage\":\"Copied 120 / ~1900 MB\",\"line\":\"\"}",
	}
	ir.mu.Lock()
	for _, raw := range cases {
		ir.ingestLineLocked(raw)
	}
	ir.mu.Unlock()
	st := ir.Status()
	if st.Pct != 38 {
		t.Fatalf("expected pct=38, got %d", st.Pct)
	}
	if st.Phase != "extract" {
		t.Fatalf("expected phase=extract, got %q", st.Phase)
	}
	if st.Stage != "Copied 120 / ~1900 MB" {
		t.Fatalf("unexpected stage: %q", st.Stage)
	}
	if len(st.Logs) != 2 {
		t.Fatalf("expected 2 log lines (empty extract line skipped), got %d: %v", len(st.Logs), st.Logs)
	}
	for _, l := range st.Logs {
		if strings.Contains(l, "\"pct\":") {
			t.Fatalf("raw JSON leaked into installer logs: %q", l)
		}
		for i := 0; i < len(l); i++ {
			if l[i] < 0x20 || l[i] == 0x7f {
				t.Fatalf("control byte 0x%02x survived in log: %q", l[i], l)
			}
		}
	}
}

func TestInstallerValidationAndPctClamp(t *testing.T) {
	ir := NewInstallerRunner(false)
	ir.mu.Lock()
	ir.ingestLineLocked(`{"pct":150,"phase":"extract","stage":"Copying","line":"ok"}`)
	ir.ingestLineLocked(`{"pct":0,"phase":"error","stage":"","error":"disk disappeared","line":"[ERROR] disk disappeared"}`)
	ir.mu.Unlock()
	st := ir.Status()
	if st.Phase != "error" || st.Error != "disk disappeared" || st.Pct != 100 {
		t.Fatalf("unexpected error state: %+v", st)
	}
	ir.mu.Lock()
	ir.st.Error = ""
	ir.ingestLineLocked(`{"pct":250,"phase":"extract","stage":"Too high","line":""}`)
	ir.mu.Unlock()
	if got := ir.Status().Pct; got != 100 {
		t.Fatalf("expected pct clamped to 100, got %d", got)
	}

	// Reject partition target & password newline injection
	if err := ir.Start(InstallReq{Disk: "/dev/sda1", Scheme: "mbr", Hostname: "ok"}); err == nil {
		t.Fatal("partition path must be rejected")
	}
	if err := ir.Start(InstallReq{Disk: "/dev/sda", Scheme: "mbr", Hostname: "ok", Password: "pass\nroot:pwn"}); err == nil {
		t.Fatal("newline in installer password must be rejected")
	}
	if err := ir.Start(InstallReq{Disk: "/dev/sda", Scheme: "btrfs", Hostname: "ok"}); err == nil {
		t.Fatal("invalid partition scheme must be rejected")
	}
}
