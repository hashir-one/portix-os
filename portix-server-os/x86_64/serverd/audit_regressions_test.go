package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/api"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

func TestAuditDnsmasqVLANAndSafeSearchAndAllow(t *testing.T) {
	dm := netos.RenderDnsmasqConfig(store.ConfigBundle{
		Config: store.Config{
			Mode: "single-nic-gw", LANIFace: "eth0", LANIP: "192.168.1.2",
			LANCIDR: "192.168.1.2/24", DHCPStart: "192.168.1.100", DHCPEnd: "192.168.1.220",
			DNSUpstream: []string{"1.1.1.1"}, SafeSearch: true, DNSAdblock: true,
		},
		VLANs: []store.VLAN{
			{ID: 20, Parent: "eth0", CIDR: "192.168.20.1/24", DHCPStart: "192.168.20.100", DHCPEnd: "192.168.20.220", Enabled: true},
		},
		DNSRules: []store.DNSRule{
			{Domain: "ads.bad.example", Action: "block", Enabled: true},
			{Domain: "ok.good.example", Action: "allow", Enabled: true},
		},
	})
	for _, must := range []string{
		"dhcp-range=set:vlan20,192.168.20.100,192.168.20.220",
		"dhcp-option=tag:vlan20,option:router,192.168.20.1",
		"host-record=www.google.com,216.239.38.120",
		"address=/ads.bad.example/#",
		"server=/ok.good.example/1.1.1.1",
	} {
		if !strings.Contains(dm, must) {
			t.Fatalf("missing %q in dnsmasq config:\n%s", must, dm)
		}
	}
	for _, forbidden := range []string{
		"dhcp-range=interface:",
		"dhcp-option=interface:",
		"address=/google.com/216.239.38.120",
	} {
		if strings.Contains(dm, forbidden) {
			t.Fatalf("regression %q leaked into dnsmasq config:\n%s", forbidden, dm)
		}
	}
}

func TestAuditNftSelectorsVLANIsolationQuarantineAndDocker(t *testing.T) {
	b := store.ConfigBundle{
		Config: store.Config{
			Mode: "single-nic-gw", WANIFace: "eth0", LANIFace: "eth0",
			LANIP: "192.168.1.2", LANCIDR: "192.168.1.2/24",
			AdminMAC: "aa:bb:cc:12:34:56", QuarantineUnknown: true,
		},
		Devices: []store.Device{
			{MAC: "02:22:33:44:55:66", IP: "192.168.1.50", Trusted: true},
		},
		VLANs: []store.VLAN{
			{ID: 20, Parent: "eth0", CIDR: "192.168.20.1/24", Isolated: true, Enabled: true},
		},
		ACLRules: []store.ACLRule{
			{Num: 200, Chain: "FWD", Action: "ALLOW", Proto: "tcp", Src: "rfc1918", Dst: "any", DstPort: "443", Enabled: true},
			{Num: 210, Chain: "INPUT", Action: "ALLOW", Proto: "tcp", Src: "admin", Dst: "self", DstPort: "22", Enabled: true},
		},
	}
	out := netos.RenderNftRuleset(b, time.Now())
	for _, must := range []string{
		"ip saddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16 }",
		"ether saddr aa:bb:cc:12:34:56",
		`iifname "eth0.20" oifname "eth0" ip daddr 192.168.1.0/24 counter drop`,
		"@trusted_macs",
		"02:22:33:44:55:66",
	} {
		if !strings.Contains(out, must) {
			t.Fatalf("missing %q in nft ruleset:\n%s", must, out)
		}
	}

	// Verify dual-nic-gw Docker forward rule restricts WAN ingress
	b2 := b
	b2.Config.Mode = "dual-nic-gw"
	b2.Config.WANIFace = "eth1"
	out2 := netos.RenderNftRuleset(b2, time.Now())
	if !strings.Contains(out2, `iifname != "eth1" oifname "docker0" accept`) {
		t.Fatalf("expected Docker forward accept restricted off WAN in dual-nic-gw:\n%s", out2)
	}
}

func TestAuditShaperPriorityAndHTBBudget(t *testing.T) {
	cfg := store.Config{
		Mode: "single-nic-gw", LANIFace: "eth0", LANIP: "192.168.1.2",
		LANCIDR: "192.168.1.2/24", UpstreamGW: "192.168.1.1",
		GlobalDLMbps: 2, GlobalULMbps: 2, SQMEnabled: true,
	}
	var devs []store.Device
	for i := 0; i < 16; i++ {
		devs = append(devs, store.Device{
			MAC: "aa:bb:cc:00:00:" + string([]byte{'0' + byte(i/10), '0' + byte(i%10)}),
			IP:  "192.168.1." + string([]byte{'1', '0' + byte(i/10), '0' + byte(i%10)}),
			DLMbps: 10, ULMbps: 10,
		})
	}
	cmds := netos.PlanTrafficShaping(cfg, devs, time.Now())
	var lines []string
	for _, c := range cmds {
		lines = append(lines, strings.Join(c, " "))
	}
	all := strings.Join(lines, "\n")
	if !strings.Contains(all, "prio 1") || !strings.Contains(all, "prio 5") || !strings.Contains(all, "prio 10") {
		t.Fatalf("expected prio 1 (bypass), prio 5 (device), prio 10 (catch-all) in shaper plan:\n%s", all)
	}
	// Confirm server->LAN bypass appears with prio 1 (before device prio 5)
	idxBypass := strings.Index(all, "match ip src 192.168.1.2/32")
	idxPrio1 := strings.Index(all, "prio 1 u32 match ip src 192.168.1.2/32")
	if idxBypass >= 0 && idxPrio1 < 0 {
		t.Fatalf("server->LAN bypass must use prio 1:\n%s", all)
	}
	// Admin device must never be throttled down to 1/1 even when over quota (explicit cap stays intact)
	adminDev := store.Device{IsAdmin: true, QuotaState: "throttled", DLMbps: 5, ULMbps: 2}
	dl, ul, _ := netos.EffectiveRate(adminDev, 100, 50, time.Now())
	if dl != 5 || ul != 2 {
		t.Fatalf("admin device should stay exempt from quota throttle (keep 5/2), got %d/%d", dl, ul)
	}
}

func TestAuditValidateHelpersAndPorts(t *testing.T) {
	for _, badIF := range []string{"", ".", "..", "-eth0", "abcdefghijklmnop", "eth0\nbad"} {
		if netos.IsSafeIFace(badIF) {
			t.Fatalf("expected invalid iface %q to be rejected", badIF)
		}
	}
	if !netos.IsSafeIFace("eth0.20") {
		t.Fatal("valid VLAN iface eth0.20 rejected")
	}
	for _, badPort := range []string{"99999", "0", "80--90", "9000-8000", "abc"} {
		if _, ok := netos.ParseSafePortList(badPort); ok {
			t.Fatalf("expected invalid port list %q to be rejected", badPort)
		}
	}
	if norm, ok := netos.ParseSafePortList("22, 8443, 8000-8100"); !ok || norm != "22, 8443, 8000-8100" {
		t.Fatalf("unexpected normalized port list: %q ok=%v", norm, ok)
	}
	longLabel := strings.Repeat("a", 64) + ".com"
	for _, badDom := range []string{longLabel, "-bad.com", "bad-.com"} {
		if netos.IsSafeDomain(badDom) {
			t.Fatalf("expected unsafe domain %q rejected", badDom)
		}
	}
}

func TestAuditLeaseSyncTombstoneAndDuplicateIP(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.UpsertDevice(store.Device{MAC: "aa:00:00:00:00:01", Name: "Old", IP: "192.168.1.50"})
	_ = st.UpsertDevice(store.Device{MAC: "aa:00:00:00:00:02", Name: "Del", IP: "192.168.1.60"})
	_ = st.AddQuotaBytes("aa:00:00:00:00:02", 1024, 1024, time.Now())
	if err := st.DeleteDevice("aa:00:00:00:00:02"); err != nil {
		t.Fatal(err)
	}

	leaseFile := filepath.Join(t.TempDir(), "dnsmasq.leases")
	raw := strings.Join([]string{
		"9999999999 aa:00:00:00:00:03 192.168.1.50 new-owner *",
		"9999999999 aa:00:00:00:00:02 192.168.1.60 deleted-box *",
	}, "\n") + "\n"
	if err := os.WriteFile(leaseFile, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	netos.SyncDnsmasqLeases(st, leaseFile, false)

	oldDev, _ := st.GetDevice("aa:00:00:00:00:01")
	if oldDev.IP != "" {
		t.Fatalf("stale duplicate IP should be cleared from old owner, got %q", oldDev.IP)
	}
	if _, err := st.GetDevice("aa:00:00:00:00:02"); err == nil {
		t.Fatal("deleted device must not be resurrected by lease sync")
	}
}

func TestAuditAPIValidationAuthPauseAlertsAndGuest(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	auth := api.NewAuth(st, "", false)
	if err := auth.SetupAdmin("bad|user", "secretpass"); err == nil {
		t.Fatal("username with | must be rejected")
	}
	if err := auth.SetupAdmin("admin", strings.Repeat("a", 73)); err == nil {
		t.Fatal(">72 byte password must be rejected")
	}
	if err := auth.SetupAdmin("admin", "secretpass"); err != nil {
		t.Fatal(err)
	}
	if err := auth.SetupAdmin("admin", "override123"); err == nil {
		t.Fatal("second SetupAdmin call must fail (CreateAdminUserOnce)")
	}

	srv := api.NewServer(st, netos.NewMonitor(false, "1.0.0-alpha.7"), netos.NewInstallerRunner(false), auth, false, "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Origin: null must be blocked with 403
	reqNull, _ := http.NewRequest("POST", ts.URL+"/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"secretpass"}`))
	reqNull.Header.Set("Origin", "null")
	rNull, err := http.DefaultClient.Do(reqNull)
	if err != nil || rNull.StatusCode != 403 {
		t.Fatalf("Origin: null MUST return 403, got err=%v resp=%v", err, rNull)
	}
	_ = rNull.Body.Close()

	// Public status wifi_connected MUST be boolean
	rPub, _ := http.Get(ts.URL + "/api/status/public")
	var pub map[string]any
	_ = json.NewDecoder(rPub.Body).Decode(&pub)
	_ = rPub.Body.Close()
	if _, ok := pub["wifi_connected"].(bool); !ok {
		t.Fatalf("expected boolean wifi_connected, got %T (%v)", pub["wifi_connected"], pub["wifi_connected"])
	}

	// Sign in cleanly
	lr, _ := http.Post(ts.URL+"/api/auth/login", "application/json", bytes.NewBufferString(`{"username":"admin","password":"secretpass"}`))
	ck := lr.Cookies()[0]
	_ = lr.Body.Close()

	call := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, bytes.NewBufferString(body))
		req.AddCookie(ck)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// ACL validation rejects bad action/proto/ports/src
	for _, bad := range []string{
		`{"num":200,"chain":"FWD","action":"NUKE","proto":"tcp","src":"any","dst":"any"}`,
		`{"num":200,"chain":"INPUT","action":"DROP","proto":"tcp","src":"any","dst":"vlan:20"}`,
		`{"num":200,"chain":"FWD","action":"DROP","proto":"tcp","src":"any","dst":"any","dst_port":"99999"}`,
		`{"num":200,"chain":"FWD","action":"DROP","proto":"icmp","src":"any","dst":"any","dst_port":"80"}`,
	} {
		r := call("POST", "/api/acl", bad)
		if r.StatusCode != 400 {
			t.Fatalf("expected 400 for ACL %s, got %d", bad, r.StatusCode)
		}
		_ = r.Body.Close()
	}

	// Pause clears Blocked=false & rejects malformed JSON
	_ = st.UpsertDevice(store.Device{MAC: "12:34:56:78:9a:bc", Name: "Pad", IP: "192.168.1.70", Blocked: true})
	rBadPause := call("POST", "/api/devices/12:34:56:78:9a:bc/pause", `{broken`)
	if rBadPause.StatusCode != 400 {
		t.Fatalf("malformed pause JSON must return 400, got %d", rBadPause.StatusCode)
	}
	_ = rBadPause.Body.Close()
	rPause := call("POST", "/api/devices/12:34:56:78:9a:bc/pause", `{"minutes":60}`)
	if rPause.StatusCode != 200 {
		t.Fatalf("expected pause 200, got %d", rPause.StatusCode)
	}
	_ = rPause.Body.Close()
	dev, _ := st.GetDevice("12:34:56:78:9a:bc")
	if dev.Blocked || dev.PauseUntil <= time.Now().Unix() {
		t.Fatalf("pause must clear Blocked and set PauseUntil, got %+v", dev)
	}

	// Telegram token validation
	rBadTg := call("PUT", "/api/alerts", `{"enabled":true,"telegram_token":"bad/token?x=1","telegram_chat_id":"123"}`)
	if rBadTg.StatusCode != 400 {
		t.Fatalf("invalid telegram token must return 400, got %d", rBadTg.StatusCode)
	}
	_ = rBadTg.Body.Close()

	// RestoreRevision with missing GuestConfig must disable GuestConfig
	revID, _ := st.SaveRevision("no-guest-snapshot")
	gc := store.DefaultGuestConfig()
	gc.Enabled = true
	gc.SSID = "ActiveGuest"
	_ = st.SaveGuestConfig(gc)
	if err := st.RestoreRevision(revID); err != nil {
		t.Fatal(err)
	}
	gcAfter, _ := st.GetGuestConfig()
	if gcAfter.Enabled {
		t.Fatalf("expected RestoreRevision to disable GuestConfig when disabled/missing in snapshot, got %+v", gcAfter)
	}

	// Non-demo guest portal returns 403 when disabled
	gts := httptest.NewServer(srv.GuestPortalHandler())
	defer gts.Close()
	rG, _ := http.Post(gts.URL+"/api/guest/request", "application/json", bytes.NewBufferString(`{"name":"Bob","reason":"WiFi"}`))
	if rG.StatusCode != 403 {
		t.Fatalf("disabled non-demo guest portal must return 403, got %d", rG.StatusCode)
	}
	_ = rG.Body.Close()

	// Repeated failed logins hit rate limit 429
	hit429 := false
	for i := 0; i < 20; i++ {
		rL, _ := http.Post(ts.URL+"/api/auth/login", "application/json", bytes.NewBufferString(`{"username":"admin","password":"wrong"}`))
		code := rL.StatusCode
		_ = rL.Body.Close()
		if code == 429 {
			hit429 = true
			break
		}
	}
	if !hit429 {
		t.Fatal("expected login rate limit 429 after repeated failed attempts")
	}
}

func TestAuditAlertsAndSSRF(t *testing.T) {
	if netos.IsAllowedDiscordWebhook("https://discord.com:8443/api/webhooks/123/abc") {
		t.Fatal("non-standard Discord webhook port must be rejected")
	}
	if netos.IsValidTelegramToken("123:bad token") {
		t.Fatal("invalid Telegram token must be rejected")
	}
	if !netos.IsValidTelegramToken("123456789:ABCDEF_ghij-1234567890") {
		t.Fatal("valid Telegram token rejected")
	}
	if !netos.IsValidTelegramChatID("-1001234567890") {
		t.Fatal("valid negative Telegram chat ID rejected")
	}
}

func TestAuditPowerRebootGuardAndWSLiveShutdown(t *testing.T) {
	// 1) Power helper safety checks
	if err := netos.ApplyPowerSetting("reboot", "now", true); err != nil {
		t.Fatalf("demo reboot should succeed cleanly: %v", err)
	}
	if err := netos.ApplyPowerSetting("poweroff", "now", true); err != nil {
		t.Fatalf("demo poweroff should succeed cleanly: %v", err)
	}
	if err := netos.ApplyPowerSetting("bogus-key", "x", false); err == nil {
		t.Fatal("unknown power setting must return an error")
	}

	// 2) Non-live non-demo server must refuse /api/installer/reboot with 403
	stLive, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer stLive.Close()
	authLive := api.NewAuth(stLive, "", false)
	srvLive := api.NewServer(stLive, netos.NewMonitor(false, "1.0.0-alpha.7"), netos.NewInstallerRunner(false), authLive, false, "")
	tsLive := httptest.NewServer(srvLive.Handler())
	defer tsLive.Close()
	rForbid, err := http.Post(tsLive.URL+"/api/installer/reboot", "application/json", bytes.NewBufferString(`{}`))
	if err != nil || rForbid.StatusCode != 403 {
		t.Fatalf("expected 403 on non-live /api/installer/reboot, got err=%v resp=%v", err, rForbid)
	}
	_ = rForbid.Body.Close()

	// 3) CSRF Origin: null rejected even on demo /api/installer/reboot; demo reboot returns 200
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	auth := api.NewAuth(st, "", true)
	inst := netos.NewInstallerRunner(true)
	srv := api.NewServer(st, netos.NewMonitor(true, "1.0.0-alpha.7"), inst, auth, true, "")
	shutCtx, shutCancel := context.WithCancel(context.Background())
	defer shutCancel()
	srv.SetShutdownContext(shutCtx)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	reqCSRF, _ := http.NewRequest("POST", ts.URL+"/api/installer/reboot", bytes.NewBufferString(`{}`))
	reqCSRF.Header.Set("Origin", "null")
	rCSRF, err := http.DefaultClient.Do(reqCSRF)
	if err != nil || rCSRF.StatusCode != 403 {
		t.Fatalf("expected 403 for Origin: null on installer reboot, got err=%v resp=%v", err, rCSRF)
	}
	_ = rCSRF.Body.Close()

	rOK, err := http.Post(ts.URL+"/api/installer/reboot", "application/json", bytes.NewBufferString(`{}`))
	if err != nil || rOK.StatusCode != 200 {
		t.Fatalf("expected 200 on demo /api/installer/reboot, got err=%v resp=%v", err, rOK)
	}
	_ = rOK.Body.Close()

	// 4) /ws/live MUST terminate immediately (<500ms) when shutdownCtx is cancelled!
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/live"
	hdr := http.Header{}
	hdr.Set("Origin", ts.URL)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("failed dialing /ws/live: %v", err)
	}
	defer conn.Close()
	t0 := time.Now()
	shutCancel()
	_ = conn.SetReadDeadline(time.Now().Add(800 * time.Millisecond))
	if _, _, rerr := conn.ReadMessage(); rerr == nil {
		t.Fatal("expected /ws/live to close after shutdownCtx cancellation")
	}
	if elapsed := time.Since(t0); elapsed > 600*time.Millisecond {
		t.Fatalf("/ws/live teardown took too long (%v); expected <600ms", elapsed)
	}
}
