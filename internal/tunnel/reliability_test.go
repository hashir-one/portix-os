package tunnel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/svc"
)

type fakeSvc struct {
	mu       sync.Mutex
	mode     string
	active   map[string]bool
	enabled  map[string]bool
	logs     map[string]string
	restarts map[string]int
}

func newFakeSvc(mode string) *fakeSvc {
	return &fakeSvc{
		mode:     mode,
		active:   map[string]bool{},
		enabled:  map[string]bool{},
		logs:     map[string]string{},
		restarts: map[string]int{},
	}
}

func (f *fakeSvc) Mode() string                  { return f.mode }
func (f *fakeSvc) Register(_ svc.ServiceSpec)    {}
func (f *fakeSvc) Start(name string) error       { f.mu.Lock(); f.active[name] = true; f.mu.Unlock(); return nil }
func (f *fakeSvc) Stop(name string) error        { f.mu.Lock(); f.active[name] = false; f.mu.Unlock(); return nil }
func (f *fakeSvc) Reload(name string) error      { return f.Restart(name) }
func (f *fakeSvc) Shutdown()                     {}
func (f *fakeSvc) IsEnabled(name string) bool    { f.mu.Lock(); defer f.mu.Unlock(); return f.enabled[name] }
func (f *fakeSvc) Restart(name string) error {
	f.mu.Lock()
	f.restarts[name]++
	f.active[name] = true
	f.mu.Unlock()
	return nil
}
func (f *fakeSvc) IsActive(name string) (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.active[name] {
		return true, "active"
	}
	return false, "inactive"
}
func (f *fakeSvc) TailLogs(name string, _ int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.logs[name], nil
}

func TestParseFatalTunnelErrorIgnoresStalePreRestartErrors(t *testing.T) {
	logs := `
2026-12-28T06:06:51Z ERR Register tunnel error error="Unauthorized: Invalid tunnel secret"
2026-12-28T06:07:15Z INF Starting tunnel tunnelID=57807806-0c05-49db-aa59-0753b01138b3
2026-12-28T06:07:16Z INF precheck complete hard_fail=false
2026-12-28T06:07:17Z INF Registered tunnel connection connIndex=0
`
	if got := parseFatalTunnelError(logs); got != "" {
		t.Fatalf("expected stale Unauthorized before latest Starting tunnel to be ignored, got %q", got)
	}

	fatalAfterStart := `
2026-12-28T06:07:15Z INF Starting tunnel tunnelID=bad
2026-12-28T06:07:16Z ERR Register tunnel error error="Unauthorized: Invalid tunnel secret"
`
	if got := parseFatalTunnelError(fatalAfterStart); !strings.Contains(got, "Unauthorized") {
		t.Fatalf("expected current-run Unauthorized detected, got %q", got)
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "portix-apps.yml")
	content := []byte("tunnel: abc\n")
	if err := writeFileAtomic(target, content, 0600); err != nil {
		t.Fatalf("writeFileAtomic failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("got %q, want %q", got, content)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("expected no temp leftovers, got %d files", len(entries))
	}
}

func TestCreateDNSRecordAbortsOnLookupError(t *testing.T) {
	var postCount int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			atomic.AddInt32(&postCount, 1)
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":500,"message":"upstream boom"}]}`))
	}))
	defer srv.Close()

	cf := NewCloudflareClient("tok", "acc", "zone1", "example.com")
	cf.baseURL = srv.URL

	if _, err := cf.CreateDNSRecord("app.example.com", "tid-1"); err == nil {
		t.Fatal("expected error when DNS lookup fails")
	}
	if atomic.LoadInt32(&postCount) != 0 {
		t.Fatalf("expected zero POST attempts after lookup failure, got %d", postCount)
	}
}

func TestCFAPIErrorClassification(t *testing.T) {
	notFound := &APIError{StatusCode: 404, Message: "cloudflare API errors (HTTP 404): Tunnel not found (code 1003)"}
	if !IsNotFoundError(notFound) || IsAuthError(notFound) || IsNetworkError(notFound) {
		t.Fatalf("wrong classification for 404: %+v", notFound)
	}
	authErr := &APIError{StatusCode: 401, Message: "invalid token"}
	if !IsAuthError(authErr) || IsNotFoundError(authErr) {
		t.Fatalf("wrong classification for 401: %+v", authErr)
	}
	netErr := &APIError{Network: true, Message: "dial tcp: i/o timeout"}
	if !IsNetworkError(netErr) || IsNotFoundError(netErr) || IsAuthError(netErr) {
		t.Fatalf("wrong classification for network error: %+v", netErr)
	}
}

func TestCreateReplacementTunnelSafeOrder(t *testing.T) {
	t.Run("ListFailureNeverCreatesOrDeletes", func(t *testing.T) {
		var creates, deletes int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" {
				atomic.AddInt32(&creates, 1)
			}
			if r.Method == "DELETE" {
				atomic.AddInt32(&deletes, 1)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`<html>503</html>`))
		}))
		defer srv.Close()

		cf := NewCloudflareClient("tok", "acc", "z", "example.com")
		cf.baseURL = srv.URL
		mgr := NewManager(cf, t.TempDir(), "old-1", "")
		if _, _, _, err := mgr.createReplacementTunnel("portix-apps"); err == nil {
			t.Fatal("expected error when ListTunnels fails")
		}
		if creates != 0 || deletes != 0 {
			t.Fatalf("unexpected mutating calls: creates=%d deletes=%d", creates, deletes)
		}
	})

	t.Run("CreateFailureNeverDeletesOldTunnel", func(t *testing.T) {
		var deletes int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case "GET":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"result":  []map[string]any{{"id": "old-1", "name": "portix-apps", "status": "healthy"}},
				})
			case "POST":
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"rate limited"}]}`))
			case "DELETE":
				atomic.AddInt32(&deletes, 1)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
			}
		}))
		defer srv.Close()

		cf := NewCloudflareClient("tok", "acc", "z", "example.com")
		cf.baseURL = srv.URL
		mgr := NewManager(cf, t.TempDir(), "old-1", "")
		if _, _, _, err := mgr.createReplacementTunnel("portix-apps"); err == nil {
			t.Fatal("expected error when CreateTunnel fails")
		}
		if deletes != 0 {
			t.Fatalf("old tunnel must never be deleted when create fails, got deletes=%d", deletes)
		}
	})

	t.Run("CreateSuccessQueuesOldForLaterCleanup", func(t *testing.T) {
		var deletes int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case "GET":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"result":  []map[string]any{{"id": "old-1", "name": "portix-apps", "status": "healthy"}},
				})
			case "POST":
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body["name"] == "portix-apps" {
					t.Errorf("expected suffixed name while old-1 still exists, got %v", body["name"])
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"success": true,
					"result":  map[string]any{"id": "new-2", "name": body["name"], "status": "inactive"},
				})
			case "DELETE":
				atomic.AddInt32(&deletes, 1)
				_, _ = w.Write([]byte(`{"success":true,"result":{}}`))
			}
		}))
		defer srv.Close()

		cf := NewCloudflareClient("tok", "acc", "z", "example.com")
		cf.baseURL = srv.URL
		mgr := NewManager(cf, t.TempDir(), "old-1", "")
		tun, secret, oldIDs, err := mgr.createReplacementTunnel("portix-apps")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if tun.ID != "new-2" || secret == "" || len(oldIDs) != 1 || oldIDs[0] != "old-1" {
			t.Fatalf("unexpected return: tun=%+v oldIDs=%v", tun, oldIDs)
		}
		if deletes != 0 {
			t.Fatalf("expected old tunnel NOT deleted yet, got deletes=%d", deletes)
		}
	})
}

func TestWatchdogGuards(t *testing.T) {
	origMgr := svc.Default()
	origNet := internetProbeFunc
	origReady := readyProbeFunc
	origNow := nowFunc
	origChrony := chronyNudgeFunc
	defer func() {
		svc.SetDefault(origMgr)
		internetProbeFunc = origNet
		readyProbeFunc = origReady
		nowFunc = origNow
		chronyNudgeFunc = origChrony
	}()

	dir := t.TempDir()
	appsCfg := filepath.Join(dir, "portix-apps.yml")
	_ = os.WriteFile(appsCfg, []byte("tunnel: tid\n"), 0600)

	fs := newFakeSvc("systemd")
	fs.active["portix-apps-tunnel"] = true
	svc.SetDefault(fs)

	mgr := NewManager(nil, dir, "tid", "")
	wd := NewWatchdog(mgr)
	_ = SetTunnelPaused("portix-apps-tunnel", false)
	defer SetTunnelPaused("portix-apps-tunnel", false)

	// 1. Offline guard: never restarts or increments failCount
	readyProbeFunc = func(string) bool { return false }
	internetProbeFunc = func() bool { return false }
	nowFunc = func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) }
	for i := 0; i < 8; i++ {
		wd.checkTunnel("apps", "portix-apps-tunnel")
	}
	if st := wd.GetStatus(); st.AppsState != "offline" || st.AppsFailCount != 0 || fs.restarts["portix-apps-tunnel"] != 0 {
		t.Fatalf("offline guard failed: status=%+v restarts=%d", st, fs.restarts["portix-apps-tunnel"])
	}

	// 2. Clock skew guard (Jan 1 2016): nudges chrony, does not restart
	var nudged int32
	chronyNudgeFunc = func() { atomic.AddInt32(&nudged, 1) }
	internetProbeFunc = func() bool { return true }
	nowFunc = func() time.Time { return time.Date(2016, 1, 1, 0, 40, 0, 0, time.UTC) }
	wd.checkTunnel("apps", "portix-apps-tunnel")
	if st := wd.GetStatus(); st.AppsState != "clock_unsynced" || atomic.LoadInt32(&nudged) != 1 || fs.restarts["portix-apps-tunnel"] != 0 {
		t.Fatalf("clock skew guard failed: status=%+v nudged=%d restarts=%d", st, nudged, fs.restarts["portix-apps-tunnel"])
	}

	// 3. Paused guard: skips recovery completely
	nowFunc = func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) }
	_ = SetTunnelPaused("portix-apps-tunnel", true)
	for i := 0; i < 6; i++ {
		wd.checkTunnel("apps", "portix-apps-tunnel")
	}
	if st := wd.GetStatus(); !st.AppsPaused || st.AppsState != "paused" || fs.restarts["portix-apps-tunnel"] != 0 {
		t.Fatalf("paused guard failed: status=%+v restarts=%d", st, fs.restarts["portix-apps-tunnel"])
	}
	_ = SetTunnelPaused("portix-apps-tunnel", false)

	// 4. Fatal current-run auth error raises needs_repair without restarting/deleting
	fs.logs["portix-apps-tunnel"] = "INF Starting tunnel\nERR Unauthorized: Invalid tunnel secret\n"
	wd.checkTunnel("apps", "portix-apps-tunnel")
	if st := wd.GetStatus(); !st.AppsNeedsRepair || st.AppsState != "needs_repair" || fs.restarts["portix-apps-tunnel"] != 0 {
		t.Fatalf("needs_repair guard failed: status=%+v restarts=%d", st, fs.restarts["portix-apps-tunnel"])
	}
}

func TestGetTunnelStatusCachesAndDoesNotHoldLock(t *testing.T) {
	origMgr := svc.Default()
	defer svc.SetDefault(origMgr)

	fs := newFakeSvc("systemd")
	fs.active["portix-apps-tunnel"] = true
	svc.SetDefault(fs)

	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"result":  map[string]any{"id": "apps-1", "name": "portix-apps", "status": "healthy"},
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "portix-apps.yml"), []byte("tunnel: apps-1\n"), 0600)
	cf := NewCloudflareClient("tok", "acc", "z", "example.com")
	cf.baseURL = srv.URL

	mgr := NewManager(cf, dir, "apps-1", "")
	if _, err := mgr.GetTunnelStatus(); err != nil {
		t.Fatalf("GetTunnelStatus 1 failed: %v", err)
	}
	if _, err := mgr.GetTunnelStatus(); err != nil {
		t.Fatalf("GetTunnelStatus 2 failed: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("expected second status poll served from cache (1 CF hit), got %d", got)
	}
}

func TestRecoveryLevelNonDestructive(t *testing.T) {
	cases := map[int]int{0: 0, 1: 0, 2: 0, 3: 1, 4: 2, 5: 2, 6: 2, 100: 2}
	for count, want := range cases {
		if got := recoveryLevel(count); got != want {
			t.Errorf("recoveryLevel(%d) = %d, want %d", count, got, want)
		}
	}
}

func TestGetTunnelStatusDoesNotBlockWritersAndClassifiesErrors(t *testing.T) {
	origMgr := svc.Default()
	origReady := readyProbeFunc
	defer func() {
		svc.SetDefault(origMgr)
		readyProbeFunc = origReady
	}()

	fs := newFakeSvc("systemd")
	fs.active["portix-apps-tunnel"] = true
	svc.SetDefault(fs)

	readyProbeFunc = func(string) bool { return false }

	var mode atomic.Int32 // 0=slow-503, 1=404
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode.Load() == 0 {
			time.Sleep(250 * time.Millisecond)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":503,"message":"unavailable"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1003,"message":"Tunnel not found"}]}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "portix-apps.yml"), []byte("tunnel: apps-1\n"), 0600)
	cf := NewCloudflareClient("tok", "acc", "z", "example.com")
	cf.baseURL = srv.URL
	mgr := NewManager(cf, dir, "apps-1", "")

	done := make(chan *TunnelStatus, 1)
	go func() {
		st, _ := mgr.GetTunnelStatus()
		done <- st
	}()
	time.Sleep(40 * time.Millisecond)
	lockStart := time.Now()
	mgr.mu.Lock()
	mgr.mu.Unlock()
	if elapsed := time.Since(lockStart); elapsed > 100*time.Millisecond {
		t.Fatalf("m.mu.Lock() blocked for %v while GetTunnelStatus was calling CF API", elapsed)
	}
	st := <-done
	if st.AppsTunnel.NeedsRepair || strings.Contains(st.AppsTunnel.LastError, "not found") {
		t.Fatalf("503 API error must not trigger NeedsRepair or fake 'not found': %+v", st.AppsTunnel)
	}

	// Now test genuine 404
	mode.Store(1)
	mgr.InvalidateCache()
	st404, _ := mgr.GetTunnelStatus()
	if !st404.AppsTunnel.NeedsRepair || st404.AppsTunnel.State != "needs_repair" {
		t.Fatalf("expected 404 to trigger needs_repair, got %+v", st404.AppsTunnel)
	}
}

func TestWatchdogEscalatesAndBacksOffWithoutDeleting(t *testing.T) {
	origMgr := svc.Default()
	origNet := internetProbeFunc
	origReady := readyProbeFunc
	origNow := nowFunc
	defer func() {
		svc.SetDefault(origMgr)
		internetProbeFunc = origNet
		readyProbeFunc = origReady
		nowFunc = origNow
	}()

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "portix-apps.yml"), []byte("tunnel: tid\n"), 0600)
	fs := newFakeSvc("systemd")
	fs.active["portix-apps-tunnel"] = true
	svc.SetDefault(fs)

	readyProbeFunc = func(string) bool { return false }
	internetProbeFunc = func() bool { return true }
	cur := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return cur }

	mgr := NewManager(nil, dir, "tid", "")
	wd := NewWatchdog(mgr)
	_ = SetTunnelPaused("portix-apps-tunnel", false)
	defer SetTunnelPaused("portix-apps-tunnel", false)

	// Override wait behavior quickly via check: tick 1, 2 -> grace
	wd.checkTunnel("apps", "portix-apps-tunnel")
	wd.checkTunnel("apps", "portix-apps-tunnel")
	if fs.restarts["portix-apps-tunnel"] != 0 {
		t.Fatalf("expected 2-tick grace, got %d restarts", fs.restarts["portix-apps-tunnel"])
	}

	// Verify backoff progression helper
	if backoffDuration(0) != 2*time.Minute || backoffDuration(1) != 5*time.Minute || backoffDuration(2) != 15*time.Minute || backoffDuration(9) != 15*time.Minute {
		t.Fatalf("unexpected backoff schedule")
	}

	// Verify GetStatus returns cloned slice (no aliasing)
	wd.recordEvent("apps", 1, "test", true)
	snap := wd.GetStatus()
	snap.RecentRecoveries[0].Reason = "mutated"
	if wd.GetStatus().RecentRecoveries[0].Reason == "mutated" {
		t.Fatal("GetStatus leaked backing slice of recoveryLog")
	}
}

func TestCloudflaredRunArgsProtocol(t *testing.T) {
	t.Setenv("PORTIX_TUNNEL_PROTOCOL", "quic")
	argsQ := strings.Join(cloudflaredRunArgs("portix-apps-tunnel", "/etc/portix/portix-apps.yml"), " ")
	if !strings.Contains(argsQ, "--protocol quic") || !strings.Contains(argsQ, "--grace-period 5s") {
		t.Fatalf("unexpected quic args: %s", argsQ)
	}
	t.Setenv("PORTIX_TUNNEL_PROTOCOL", "auto")
	argsA := strings.Join(cloudflaredRunArgs("portix-apps-tunnel", "/etc/portix/portix-apps.yml"), " ")
	if strings.Contains(argsA, "--protocol") {
		t.Fatalf("expected auto to omit --protocol (QUIC primary + HTTP/2 fallback), got: %s", argsA)
	}
	t.Setenv("PORTIX_TUNNEL_PROTOCOL", "http2")
	argsH := strings.Join(cloudflaredRunArgs("portix-apps-tunnel", "/etc/portix/portix-apps.yml"), " ")
	if !strings.Contains(argsH, "--protocol http2") {
		t.Fatalf("expected http2 flag, got: %s", argsH)
	}
}

