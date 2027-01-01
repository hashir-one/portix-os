package alerts

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func strPtr(s string) *string { return &s }
func intPtr(n int) *int       { return &n }
func boolPtr(b bool) *bool    { return &b }

func TestConfigEncryptValidateAndNoLeak(t *testing.T) {
	dir := t.TempDir()
	statusPath := filepath.Join(dir, "status.json")
	mgr, err := NewManager(dir, "test-jwt-secret-1234", statusPath, false)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	view, err := mgr.UpdateConfig(UpdateRequest{
		Enabled:      boolPtr(true),
		GmailAddress: strPtr("owner@gmail.com"),
		AppPassword:  strPtr("abcd efgh ijkl mnop"),
	})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if !view.HasAppPassword {
		t.Fatalf("expected HasAppPassword=true")
	}
	if view.RecipientEmail != "owner@gmail.com" {
		t.Fatalf("expected recipient default to sender, got %q", view.RecipientEmail)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "alerts.json"))
	if err != nil {
		t.Fatalf("read alerts.json: %v", err)
	}
	if strings.Contains(string(raw), "abcdefghijklmnop") {
		t.Fatalf("plaintext app password leaked into alerts.json")
	}

	// Ensure blank app_password keeps existing encrypted password.
	view2, err := mgr.UpdateConfig(UpdateRequest{LowBatPct: intPtr(25)})
	if err != nil {
		t.Fatalf("UpdateConfig keep pass: %v", err)
	}
	if !view2.HasAppPassword || view2.LowBatPct != 25 {
		t.Fatalf("unexpected view2: %+v", view2)
	}

	// Decrypt matches stripped whitespace password.
	pass, err := DecryptSecret(mgr.key, mgr.cfg.AppPasswordEnc)
	if err != nil || pass != "abcdefghijklmnop" {
		t.Fatalf("decrypt got %q err=%v", pass, err)
	}

	// Reject header injection / bad port / bad thresholds.
	if _, err := mgr.UpdateConfig(UpdateRequest{GmailAddress: strPtr("bad\r\n@gmail.com")}); err == nil {
		t.Fatalf("expected CRLF email rejection")
	}
	if _, err := mgr.UpdateConfig(UpdateRequest{SMTPPort: intPtr(25)}); err == nil {
		t.Fatalf("expected port 25 rejection")
	}
	if _, err := mgr.UpdateConfig(UpdateRequest{CritBatPct: intPtr(30), LowBatPct: intPtr(25)}); err == nil {
		t.Fatalf("expected crit >= low rejection")
	}
}

func TestBatteryHysteresisAndSlateMode(t *testing.T) {
	dir := t.TempDir()
	origNow, origSend := nowFunc, sendMailFunc
	defer func() {
		nowFunc = origNow
		sendMailFunc = origSend
	}()

	cur := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return cur }

	var mu sync.Mutex
	var sent []string
	sendMailFunc = func(cfg Config, pass, subj, body string) error {
		mu.Lock()
		sent = append(sent, subj)
		mu.Unlock()
		return nil
	}

	mgr, err := NewManager(dir, "secret", filepath.Join(dir, "status.json"), false)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	_, err = mgr.UpdateConfig(UpdateRequest{
		Enabled:      boolPtr(true),
		GmailAddress: strPtr("a@gmail.com"),
		AppPassword:  strPtr("xxxx yyyy zzzz wwww"),
		LowBatPct:    intPtr(20),
		CritBatPct:   intPtr(10),
		CooldownMin:  intPtr(30),
	})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}

	// Plugged / Battery Care slate hold at 15% must NOT alert.
	mgr.checkPower(PowerSample{OK: true, CapPct: 15, TempC: 31, Plugged: true, Slate: true})
	if len(sent) != 0 {
		t.Fatalf("expected 0 alerts while plugged/slate, got %v", sent)
	}

	// Unplugged at 19% triggers 1 low battery alert.
	mgr.checkPower(PowerSample{OK: true, CapPct: 19, TempC: 31, Plugged: false})
	if len(sent) != 1 || !strings.Contains(sent[0], "Low battery") {
		t.Fatalf("expected 1 low battery alert, got %v", sent)
	}

	// Still low 10 min later -> suppressed.
	cur = cur.Add(10 * time.Minute)
	mgr.checkPower(PowerSample{OK: true, CapPct: 18, TempC: 31, Plugged: false})
	if len(sent) != 1 {
		t.Fatalf("expected duplicate low battery suppressed, got %v", sent)
	}

	// Critical 9% triggers critical alert.
	mgr.checkPower(PowerSample{OK: true, CapPct: 9, TempC: 31, Plugged: false})
	if len(sent) != 2 || !strings.Contains(sent[1], "CRITICAL") {
		t.Fatalf("expected critical alert, got %v", sent)
	}

	// High temp 46°C triggers thermal alert.
	mgr.checkPower(PowerSample{OK: true, CapPct: 50, TempC: 46, Plugged: true})
	if len(sent) != 3 || !strings.Contains(sent[2], "High battery temp") {
		t.Fatalf("expected high temp alert, got %v", sent)
	}
}

func TestTunnelGraceSuppressionAndOfflineRetry(t *testing.T) {
	dir := t.TempDir()
	origNow, origSend := nowFunc, sendMailFunc
	defer func() {
		nowFunc = origNow
		sendMailFunc = origSend
	}()

	cur := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return cur }

	failSMTP := true
	var mu sync.Mutex
	var sent []string
	sendMailFunc = func(cfg Config, pass, subj, body string) error {
		if failSMTP {
			return os.ErrDeadlineExceeded
		}
		mu.Lock()
		sent = append(sent, subj)
		mu.Unlock()
		return nil
	}

	mgr, err := NewManager(dir, "secret", filepath.Join(dir, "status.json"), false)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	_, err = mgr.UpdateConfig(UpdateRequest{
		Enabled:        boolPtr(true),
		GmailAddress:   strPtr("a@gmail.com"),
		AppPassword:    strPtr("abcd efgh ijkl mnop"),
		TunnelGraceSec: intPtr(120),
		NotifyRecovery: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}

	// Paused & clock_unsynced never alert.
	mgr.OnTunnelState("apps", "paused", "user paused")
	cur = cur.Add(5 * time.Minute)
	mgr.OnTunnelState("apps", "paused", "user paused")
	mgr.OnTunnelState("panel", "clock_unsynced", "year=2016")
	cur = cur.Add(5 * time.Minute)
	mgr.OnTunnelState("panel", "clock_unsynced", "year=2016")
	if st := mgr.GetStatus(); st.QueuedCount != 0 {
		t.Fatalf("paused/clock_unsynced should never queue alerts, got %d", st.QueuedCount)
	}

	// Recovering shorter than grace does not alert.
	mgr.OnTunnelState("apps", "recovering", "/ready!=200")
	cur = cur.Add(60 * time.Second)
	mgr.OnTunnelState("apps", "recovering", "/ready!=200")
	if st := mgr.GetStatus(); st.QueuedCount != 0 {
		t.Fatalf("below grace should not queue, got %d", st.QueuedCount)
	}

	// Past 120s grace queues tunnel_down; SMTP fails so stays queued!
	cur = cur.Add(70 * time.Second)
	mgr.OnTunnelState("apps", "recovering", "/ready!=200")
	time.Sleep(40 * time.Millisecond)
	if st := mgr.GetStatus(); st.QueuedCount != 1 {
		t.Fatalf("expected 1 queued alert while SMTP offline, got %d", st.QueuedCount)
	}

	// SMTP returns & tunnel recovers for 30s -> flushes both down + recovered!
	failSMTP = false
	mgr.OnTunnelState("apps", "connected", "")
	cur = cur.Add(35 * time.Second)
	mgr.OnTunnelState("apps", "connected", "")
	mgr.flushQueue()

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("expected 2 emails (down + recovered), got %d: %v", len(sent), sent)
	}
	if !strings.Contains(sent[0], "DOWN") || !strings.Contains(sent[1], "recovered") {
		t.Fatalf("unexpected email subjects: %v", sent)
	}
}
