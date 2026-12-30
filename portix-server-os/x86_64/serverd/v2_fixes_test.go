package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/api"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

func TestV2GuestQuotaAccountingAndExpiry(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "portix.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer st.Close()

	id, err := st.CreateGuestSession(store.GuestSession{
		Name: "GuestA", Reason: "Test", MAC: "aa:bb:cc:dd:ee:01", IP: "192.168.77.110",
		Status: "active", DLMbps: 5, ULMbps: 2, QuotaMB: 10,
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("create guest: %v", err)
	}

	// RenderNftRuleset emits grx_<id>/gtx_<id> forward counters for active guest sessions.
	gc := store.DefaultGuestConfig()
	gc.Enabled = true
	gc.Iface = "wlan0"
	_ = st.SaveGuestConfig(gc)
	b, _ := st.ExportBundle()
	nft := netos.RenderNftRuleset(b, time.Now())
	if !strings.Contains(nft, "comment \"gtx_") || !strings.Contains(nft, "comment \"grx_") {
		t.Fatalf("expected guest acct counters in nft ruleset, got:\n%s", nft)
	}

	ct := netos.NewCounterTracker()
	makeSnap := func(rx, tx int64) []byte {
		raw, _ := json.Marshal(map[string]any{
			"nftables": []any{
				map[string]any{"rule": map[string]any{"comment": "grx_1", "expr": []any{map[string]any{"counter": map[string]any{"bytes": rx}}}}},
				map[string]any{"rule": map[string]any{"comment": "gtx_1", "expr": []any{map[string]any{"counter": map[string]any{"bytes": tx}}}}},
			},
		})
		return raw
	}
	// First sample seeds baseline (0 delta).
	ct.ApplyGuestDeltas(st, netos.ParseNftGuestAcctJSON(makeSnap(1000, 500)))
	g, _ := st.GetGuestByID(id)
	if g.UsedBytes != 0 {
		t.Fatalf("expected baseline seed UsedBytes=0, got %d", g.UsedBytes)
	}
	// Second sample crosses 10 MB quota.
	ct.ApplyGuestDeltas(st, netos.ParseNftGuestAcctJSON(makeSnap(1000+7*1048576, 500+4*1048576)))
	g, _ = st.GetGuestByID(id)
	if g.UsedBytes != 11*1048576 {
		t.Fatalf("expected UsedBytes=%d, got %d", 11*1048576, g.UsedBytes)
	}
	// Counter reset after nft reload still counts new bytes cleanly.
	ct.ApplyGuestDeltas(st, netos.ParseNftGuestAcctJSON(makeSnap(500, 250)))
	g, _ = st.GetGuestByID(id)
	if g.UsedBytes != 11*1048576+750 {
		t.Fatalf("expected reset-safe UsedBytes=%d, got %d", 11*1048576+750, g.UsedBytes)
	}
	// ExpireGuests must expire over-quota session with quota_limit reason.
	expired := st.ExpireGuests(time.Now().Unix())
	if expired != 1 {
		t.Fatalf("expected 1 quota-expired guest, got %d", expired)
	}
	g, _ = st.GetGuestByID(id)
	if g.Status != "expired" || g.EndReason != "quota_limit" {
		t.Fatalf("unexpected guest final state: status=%s reason=%s", g.Status, g.EndReason)
	}
}

func TestV2OnlineMACsRespectsExpiry(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	p := filepath.Join(dir, "dnsmasq.leases")
	content := "" +
		// Expired lease
		"1000 aa:bb:cc:00:00:01 192.168.1.10 oldbox *\n" +
		// Valid future lease
		strings.Join([]string{"9999999999", "aa:bb:cc:00:00:02", "192.168.1.11", "laptop", "*"}, " ") + "\n" +
		// Infinite lease (0)
		"0 aa:bb:cc:00:00:03 192.168.1.12 printer *\n"
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	online := netos.OnlineMACs(p, now)
	if online["aa:bb:cc:00:00:01"] {
		t.Fatalf("expired lease should not be marked online")
	}
	if !online["aa:bb:cc:00:00:02"] || !online["aa:bb:cc:00:00:03"] {
		t.Fatalf("valid & infinite leases must be online, got %+v", online)
	}
}

func TestV2ApplyDeltasDetailedWarnAndCrossed(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "portix.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.UpsertDevice(store.Device{
		MAC: "aa:bb:cc:11:22:33", Name: "TV", IP: "192.168.1.50",
		VLANID: 1, QoSTier: "normal", DailyQuotaMB: 100, QuotaAction: "throttle_1m",
	})
	ct := netos.NewCounterTracker()
	now := time.Now()
	// Seed
	c, w := ct.ApplyDeltasDetailed(st, map[string][2]int64{"aa:bb:cc:11:22:33": {0, 0}}, now)
	if len(c) != 0 || len(w) != 0 {
		t.Fatalf("seed should emit no transitions")
	}
	// 85 MB -> warn transition only
	c, w = ct.ApplyDeltasDetailed(st, map[string][2]int64{"aa:bb:cc:11:22:33": {85 * 1048576, 0}}, now)
	if len(c) != 0 || len(w) != 1 || w[0].QuotaState != "warn" {
		t.Fatalf("expected 1 warn transition, got crossed=%v warned=%v", c, w)
	}
	// 105 MB -> hard limit crossed
	c, w = ct.ApplyDeltasDetailed(st, map[string][2]int64{"aa:bb:cc:11:22:33": {105 * 1048576, 0}}, now)
	if len(c) != 1 || c[0].QuotaState != "throttled" || len(w) != 0 {
		t.Fatalf("expected 1 throttled transition, got crossed=%v warned=%v", c, w)
	}
}

func TestV2ValidationAndReleaseCodename(t *testing.T) {
	if netos.ReleaseCodename != "Kestrel" {
		t.Fatalf("expected codename Kestrel for 1.0.0-alpha.7, got %s", netos.ReleaseCodename)
	}
	if netos.IsSafeDomain("bad domain.com") || netos.IsSafeDomain("*.example.com") || netos.IsSafeDomain(".bad") {
		t.Fatalf("unsafe domains must be rejected")
	}
	if !netos.IsSafeDomain("ads.example.com") {
		t.Fatalf("valid domain rejected")
	}
	if netos.IsAllowedDiscordWebhook("https://evil.example.com/api/webhooks/1/a") {
		t.Fatalf("non-discord webhook must be rejected")
	}
	if !netos.IsAllowedDiscordWebhook("https://discord.com/api/webhooks/123456/token") {
		t.Fatalf("valid discord webhook rejected")
	}

	// API save-time validation tests (DNS + Discord webhook + Mode invalid doesn't save revision)
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "portix.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	auth := api.NewAuthWithKeyDir(st, "", filepath.Join(dir, "portix.db"), false)
	_ = auth.SetupAdmin("admin", "secretpass")
	srv := api.NewServer(st, netos.NewMonitor(false, "2.0.0"), netos.NewInstallerRunner(false), auth, false, "")
	h := srv.Handler()

	// Login to get session cookie
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"secretpass"}`))
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected login 200, got %d (%s)", loginRec.Code, loginRec.Body.String())
	}
	ck := loginRec.Result().Cookies()
	if len(ck) == 0 {
		t.Fatalf("expected session cookie after login")
	}

	doPost := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		for _, c := range ck {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if r := doPost(http.MethodPost, "/api/dns", `{"domain":"bad domain","action":"block","enabled":true}`); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad DNS domain, got %d (%s)", r.Code, r.Body.String())
	}
	if r := doPost(http.MethodPut, "/api/alerts", `{"enabled":true,"discord_webhook":"https://evil.test/api/webhooks/1/x"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad Discord webhook, got %d (%s)", r.Code, r.Body.String())
	}
	revsBefore, _ := st.ListRevisions(false)
	if r := doPost(http.MethodPost, "/api/netctl/mode", `{"mode":"dual-nic-gw","wan_iface":"eth0","lan_iface":"eth0"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on identical dual-NIC ports, got %d", r.Code)
	}
	revsAfter, _ := st.ListRevisions(false)
	if len(revsAfter) != len(revsBefore) {
		t.Fatalf("failed mode validation must not pollute revisions (%d -> %d)", len(revsBefore), len(revsAfter))
	}
}
