package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/api"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

func TestStoreQuotasAndRevisions(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	d := store.Device{
		MAC: "44:12:99:ab:10:22", Name: "TV", IP: "192.168.1.105",
		DLMbps: 15, ULMbps: 5, DailyQuotaMB: 100, QuotaAction: "throttle_1m",
	}
	if err := st.UpsertDevice(d); err != nil {
		t.Fatal(err)
	}
	if err := st.AddQuotaBytes(d.MAC, 85*1024*1024, 0, now); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetDevice(d.MAC)
	if got.QuotaState != "warn" {
		t.Fatalf("expected warn at 85%%, got %s", got.QuotaState)
	}
	_ = st.AddQuotaBytes(d.MAC, 20*1024*1024, 0, now)
	got, _ = st.GetDevice(d.MAC)
	if got.QuotaState != "throttled" {
		t.Fatalf("expected throttled at 105%%, got %s", got.QuotaState)
	}
	dl, ul, prio := netos.EffectiveRate(got, 90, 50, now)
	if dl != 1 || ul != 1 || prio != 4 {
		t.Fatalf("expected throttled 1/1 prio 4, got %d/%d prio %d", dl, ul, prio)
	}
	revID, _ := st.SaveRevision("before edit")
	cfg, _ := st.GetConfig()
	cfg.Mode = "dual-nic-gw"
	_ = st.SaveConfig(cfg)
	if err := st.RestoreRevision(revID); err != nil {
		t.Fatal(err)
	}
	restored, _ := st.GetConfig()
	if restored.Mode != "host" {
		t.Fatalf("expected rollback to host, got %s", restored.Mode)
	}
}

func TestNftIsolationAndAntiLockout(t *testing.T) {
	b := store.ConfigBundle{
		Config: store.Config{
			Mode: "dual-nic-gw", WANIFace: "eth1", LANIFace: "eth0",
			AdminMAC: "aa:bb:cc:12:34:56", SYNFloodGuard: true, BogonFilter: true,
		},
		Devices: []store.Device{
			{MAC: "24:6f:28:88:aa:10", IP: "192.168.1.198", Blocked: true},
		},
		VLANs: []store.VLAN{
			{ID: 20, Parent: "eth0", Isolated: true, Enabled: true},
		},
		PortForwards: []store.PortForward{
			{Name: "WG", Proto: "udp", ExtPort: 51820, IntIP: "192.168.1.2", IntPort: 51820, Enabled: true},
		},
	}
	out := netos.RenderNftRuleset(b, time.Now())
	for _, must := range []string{
		"table inet portix_netos",
		"docker0",
		"admin_antilockout",
		"blk_24:6f:28:88:aa:10",
		"vlan_20_iso",
		"dnat ip to 192.168.1.2:51820",
		"portix_dual_nat",
	} {
		if !strings.Contains(out, must) {
			t.Fatalf("missing %q in nft ruleset:\n%s", must, out)
		}
	}
	if strings.Contains(out, `{ "docker0", "br-*" }`) {
		t.Fatalf("wildcard inside anonymous nft set breaks Debian 12 nftables:\n%s", out)
	}
}

func TestTCShaperAndDnsmasq(t *testing.T) {
	cfg := store.Config{Mode: "single-nic-gw", LANIFace: "eth0", LANIP: "192.168.1.2", DHCPStart: "192.168.1.100", DHCPEnd: "192.168.1.220", GlobalDLMbps: 90, GlobalULMbps: 50, SQMEnabled: true, DNSAdblock: true}
	devs := []store.Device{{MAC: "44:12:99:ab:10:22", Name: "Living Room TV", IP: "192.168.1.105", StaticIP: true, DLMbps: 15, ULMbps: 5}}
	cmds := netos.PlanTrafficShaping(cfg, devs, time.Now())
	if len(cmds) < 12 {
		t.Fatalf("expected full HTB+IFB+fq_codel plan, got %d cmds", len(cmds))
	}
	dm := netos.RenderDnsmasqConfig(store.ConfigBundle{
		Config:   cfg,
		Devices:  devs,
		DNSRules: []store.DNSRule{{Domain: "ads.example.com", Action: "block", Enabled: true}},
	})
	for _, must := range []string{"dhcp-option=option:router,192.168.1.2", "dhcp-host=44:12:99:ab:10:22,192.168.1.105,living-room-tv", "address=/ads.example.com/0.0.0.0"} {
		if !strings.Contains(dm, must) {
			t.Fatalf("missing %q in dnsmasq config:\n%s", must, dm)
		}
	}
}

func TestParseNMCliMultiWifi(t *testing.T) {
	raw := "HomeFiber-2.4G:802-11-wireless:yes:100:yes\nPhoneHotspot:802-11-wireless:yes:50:no\nWired:802-3-ethernet:yes:0:no\n"
	list := netos.ParseNMCliSaved(raw)
	if len(list) != 2 || list[0].SSID != "HomeFiber-2.4G" || list[0].Priority != 100 || !list[0].Active {
		t.Fatalf("unexpected saved list: %+v", list)
	}
	scan := "*:HomeFiber-2.4G:84:WPA2\n :PhoneHotspot:66:WPA2\n"
	nets := netos.ParseNMCliScan(scan, map[string]bool{"HomeFiber-2.4G": true, "PhoneHotspot": true})
	if len(nets) != 2 || !nets[0].InUse || !nets[1].Saved {
		t.Fatalf("unexpected scan list: %+v", nets)
	}
}

func TestDemoAPIEndpoints(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	netos.SeedDemoStore(st)
	srv := api.NewServer(st, netos.NewMonitor(true, "1.0.0-test"), netos.NewInstallerRunner(true), api.NewAuth(st, "", true), true, "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/api/overview")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/overview failed: %v %v", err, resp)
	}
	var ov map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&ov)
	_ = resp.Body.Close()
	if ov["host"] == nil || ov["clients"] == nil {
		t.Fatalf("missing host/clients in overview payload")
	}

	body, _ := json.Marshal(map[string]any{"mode": "dual-nic-gw", "wan_iface": "ens33", "lan_iface": "wlan0", "auto_revert": true})
	req, _ := http.NewRequest("POST", ts.URL+"/api/netctl/mode", bytes.NewReader(body))
	r2, err := http.DefaultClient.Do(req)
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("POST /api/netctl/mode failed: %v %v", err, r2)
	}
}

func TestPublicStatusAndAuthGate(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	auth := api.NewAuth(st, "nonexistent", false)
	srv := api.NewServer(st, netos.NewMonitor(false, "1.0.0-alpha.6"), netos.NewInstallerRunner(false), auth, false, "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Public status MUST return 200 without auth and leak zero secrets/clients/MACs
	resp, err := http.Get(ts.URL + "/api/status/public")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/status/public failed: %v %v", err, resp)
	}
	var pub map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&pub)
	_ = resp.Body.Close()
	for _, forbidden := range []string{"clients", "acl_rules", "token", "password", "admin_mac"} {
		if _, exists := pub[forbidden]; exists {
			t.Fatalf("forbidden field %q leaked in /api/status/public", forbidden)
		}
	}
	if pub["health"] == nil || pub["hostname"] == nil {
		t.Fatalf("expected health & hostname in /api/status/public: %v", pub)
	}

	// 2. Mutating & sensitive endpoints MUST reject unauthenticated requests with 401
	for _, ep := range []struct{ method, path string }{
		{"GET", "/api/overview"},
		{"GET", "/api/netctl/nics"},
		{"POST", "/api/netctl/mode"},
		{"GET", "/api/devices"},
	} {
		req, _ := http.NewRequest(ep.method, ts.URL+ep.path, bytes.NewReader([]byte(`{}`)))
		r, err := http.DefaultClient.Do(req)
		if err != nil || r.StatusCode != 401 {
			t.Fatalf("expected 401 for %s %s, got %v %v", ep.method, ep.path, err, r)
		}
		_ = r.Body.Close()
	}
}

func TestModeSwitcherValidationAndNICFilter(t *testing.T) {
	if err := netos.ValidateModeConfig(store.Config{Mode: "dual-nic-gw", WANIFace: "ens33", LANIFace: "ens33"}, true); err == nil {
		t.Fatal("expected error when dual-nic-gw uses same interface for WAN and LAN")
	}
	if err := netos.ValidateModeConfig(store.Config{Mode: "single-nic-gw", WANIFace: "nonexistent99", LANIFace: "nonexistent99"}, false); err == nil {
		t.Fatal("expected error for nonexistent interface on real system")
	}
	if err := netos.ValidateModeConfig(store.Config{Mode: "single-nic-gw", WANIFace: "ens33", LANIFace: "ens33", LANCIDR: "192.168.1.2/24", DHCPStart: "10.0.0.5", DHCPEnd: "10.0.0.9"}, true); err == nil {
		t.Fatal("expected error when DHCP range lies outside LAN subnet")
	}
	if err := netos.ValidateModeConfig(store.Config{Mode: "dual-nic-gw", WANIFace: "ens33", LANIFace: "wlan0", LANCIDR: "192.168.50.1/24", DHCPStart: "192.168.50.100", DHCPEnd: "192.168.50.220"}, true); err != nil {
		t.Fatalf("unexpected error for valid dual-nic-gw config: %v", err)
	}
	nics := netos.DetectPhysicalNICs("ens33", "wlan0", false)
	for _, n := range nics {
		if n.Name == "lo" || strings.HasPrefix(n.Name, "docker") || strings.HasPrefix(n.Name, "ifb") {
			t.Fatalf("virtual interface leaked into DetectPhysicalNICs: %s", n.Name)
		}
	}
}

func TestEmptyNonDemoOverviewHasNoNullSlices(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	auth := api.NewAuth(st, "", false)
	srv := api.NewServer(st, netos.NewMonitor(false, "1.0.0-alpha.6"), netos.NewInstallerRunner(false), auth, false, "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Create admin and sign in via cookie to hit real non-demo /api/overview
	if err := auth.SetupAdmin("admin", "secret123"); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "secret123"})
	lr, err := http.Post(ts.URL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil || lr.StatusCode != 200 {
		t.Fatalf("login failed: %v %v", err, lr)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/overview", nil)
	for _, ck := range lr.Cookies() {
		req.AddCookie(ck)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/overview failed: %v %v", err, resp)
	}
	defer resp.Body.Close()
	var ov map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&ov); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"clients", "interfaces", "audit", "series"} {
		if _, ok := ov[k].([]any); !ok {
			t.Fatalf("expected %q to be JSON array, got %T (%v)", k, ov[k], ov[k])
		}
	}
	if ov["tunnels"] == nil || ov["health"] == nil {
		t.Fatalf("expected tunnels and health in /api/overview, got nil")
	}
}

func TestHealthAndTunnelOverview(t *testing.T) {
	svcs := netos.DemoServices()
	h := netos.ComputeHealthSummary(svcs)
	if h.Healthy != h.Total || h.Total < 10 {
		t.Fatalf("unexpected demo health summary: %+v", h)
	}
	tuns := netos.GetTunnelOverview(true)
	if len(tuns.Tunnels) != 2 || !tuns.Tunnels[0].Ready {
		t.Fatalf("unexpected demo tunnels: %+v", tuns)
	}
}
