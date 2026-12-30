package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net"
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
	srv := api.NewServer(st, netos.NewMonitor(false, "1.0.0-alpha.6-beta"), netos.NewInstallerRunner(false), auth, false, "")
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
	srv := api.NewServer(st, netos.NewMonitor(false, "1.0.0-alpha.6-beta"), netos.NewInstallerRunner(false), auth, false, "")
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

func TestSingleNicHairpinNatAndGuestIsolation(t *testing.T) {
	b := store.ConfigBundle{
		Config: store.Config{
			Mode: "single-nic-gw", WANIFace: "ens33", LANIFace: "ens33",
			LANIP: "192.168.1.2", LANCIDR: "192.168.1.2/24", UpstreamGW: "192.168.1.1",
		},
		GuestConfig: store.GuestConfig{
			Enabled: true, Iface: "wlan0", SubnetCIDR: "192.168.77.1/24", GatewayIP: "192.168.77.1",
		},
		GuestAllowed: []store.GuestSession{
			{MAC: "de:ad:be:ef:77:01", IP: "192.168.77.120", Status: "active"},
			{MAC: "00:00:00:00:00:00", IP: "", Status: "active"}, // malformed IP must be skipped safely!
		},
	}
	out := netos.RenderNftRuleset(b, time.Now())
	for _, must := range []string{
		"portix_hairpin_nat",
		"192.168.1.0/24",
		"guest_allowed",
		"de:ad:be:ef:77:01 . 192.168.77.120",
		"guest_input",
		"guest_forward",
		"tcp dport { 53, 8088 } accept",
		"drop",
	} {
		if !strings.Contains(out, must) {
			t.Fatalf("missing %q in single-nic + guest nft ruleset:\n%s", must, out)
		}
	}
	if strings.Contains(out, "00:00:00:00:00:00") {
		t.Fatalf("guest session with empty IP leaked into nft set:\n%s", out)
	}
}

func TestSingleNicShaperSplit(t *testing.T) {
	cfg := store.Config{
		Mode: "single-nic-gw", LANIFace: "ens33", LANIP: "192.168.1.2",
		LANCIDR: "192.168.1.2/24", UpstreamGW: "192.168.1.1",
		GlobalDLMbps: 100, GlobalULMbps: 40, SQMEnabled: true,
	}
	devs := []store.Device{{MAC: "aa:bb:cc:dd:ee:01", Name: "Phone", IP: "192.168.1.120", DLMbps: 20, ULMbps: 5}}
	cmds := netos.PlanTrafficShaping(cfg, devs, time.Now())
	joined := make([]string, 0, len(cmds))
	for _, c := range cmds {
		joined = append(joined, strings.Join(c, " "))
	}
	all := strings.Join(joined, "\n")
	for _, must := range []string{
		"classid 1:2 htb rate 1000mbit",
		"default 2",
		"192.168.1.0/24",
		"192.168.1.1/32",
		"192.168.1.2/32",
		"ifb0",
	} {
		if !strings.Contains(all, must) {
			t.Fatalf("missing %q in single-nic tc plan:\n%s", must, all)
		}
	}
}

func TestLeaseSyncAndCounterReset(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.UpsertDevice(store.Device{
		MAC: "aa:11:22:33:44:55", Name: "Hashir Phone", IP: "192.168.1.110",
		StaticIP: true, DLMbps: 25, ULMbps: 10, DailyQuotaMB: 100, QuotaAction: "throttle_1m",
	})
	leaseFile := filepath.Join(t.TempDir(), "dnsmasq.leases")
	raw := "1700000000 aa:11:22:33:44:55 192.168.1.111 iphone-hashir *\n1700000000 bb:cc:dd:ee:ff:01 192.168.1.150 living-tv *\n"
	if err := os.WriteFile(leaseFile, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	changed, added := netos.SyncDnsmasqLeases(st, leaseFile, false)
	if !changed || len(added) != 1 || added[0].MAC != "bb:cc:dd:ee:ff:01" {
		t.Fatalf("unexpected lease sync result: changed=%v added=%+v", changed, added)
	}
	phone, _ := st.GetDevice("aa:11:22:33:44:55")
	if phone.Name != "Hashir Phone" || phone.DLMbps != 25 || phone.IP != "192.168.1.111" {
		t.Fatalf("lease sync overwrote custom metadata or missed IP update: %+v", phone)
	}
	// Reset-safe counter accounting
	nftJSON := []byte(`{"nftables":[{"rule":{"comment":"rx_aa1122334455","expr":[{"counter":{"bytes":60000000}}]}},{"rule":{"comment":"tx_aa1122334455","expr":[{"counter":{"bytes":10000000}}]}}]}`)
	snap1 := netos.ParseNftAcctJSON(nftJSON)
	ct := netos.NewCounterTracker()
	now := time.Now()
	ct.ApplyDeltas(st, snap1, now)
	// Counter drops to 50MB after nft reload -> must ADD 50MB, not ignore or go negative!
	snap2 := map[string][2]int64{"aa:11:22:33:44:55": {50 * 1024 * 1024, 0}}
	crossed := ct.ApplyDeltas(st, snap2, now)
	if len(crossed) != 1 {
		t.Fatalf("expected quota crossing alert after reset-safe delta, got %+v", crossed)
	}
	phone, _ = st.GetDevice("aa:11:22:33:44:55")
	if phone.QuotaState != "throttled" || phone.DailyUsedMB < 100 {
		t.Fatalf("expected throttled >=100MB, got %+v", phone)
	}
}

func TestPolicyApplierSkipsUnchanged(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	netos.SeedDemoStore(st)
	b, _ := st.ExportBundle()
	pa := netos.NewPolicyApplier()
	first, err := pa.ApplyDiff(b, true, false)
	if err != nil || len(first) < 3 {
		t.Fatalf("expected initial apply of nft/tc/dnsmasq, got %v err=%v", first, err)
	}
	second, err := pa.ApplyDiff(b, true, false)
	if err != nil || len(second) != 0 {
		t.Fatalf("expected unchanged bundle to skip all subsystems, got %v err=%v", second, err)
	}
	b.DNSRules = append(b.DNSRules, store.DNSRule{Domain: "track.example.com", Action: "block", Enabled: true})
	third, err := pa.ApplyDiff(b, true, false)
	if err != nil || len(third) != 1 || third[0] != "dnsmasq-sighup" {
		t.Fatalf("expected DNS-only change to trigger only dnsmasq-sighup, got %v err=%v", third, err)
	}
}

func TestDHCPDiscoverAndOffer(t *testing.T) {
	mac := net.HardwareAddr{0xaa, 0xbb, 0xcc, 0x11, 0x22, 0x33}
	disc := netos.EncodeDHCPDiscover(mac, 0x12345678)
	if len(disc) < 245 || disc[0] != 1 || disc[240] != 53 || disc[242] != 1 {
		t.Fatalf("invalid DHCPDISCOVER frame: len=%d", len(disc))
	}
	offer := make([]byte, 300)
	offer[0] = 2 // BOOTREPLY
	binary.BigEndian.PutUint32(offer[4:8], 0x12345678)
	copy(offer[236:240], []byte{99, 130, 83, 99})
	copy(offer[240:], []byte{53, 1, 2, 54, 4, 192, 168, 1, 1, 255})
	srvIP, ok := netos.ParseDHCPOffer(offer, 0x12345678)
	if !ok || srvIP != "192.168.1.1" {
		t.Fatalf("expected DHCPOFFER 192.168.1.1, got ok=%v ip=%q", ok, srvIP)
	}
	if _, ok := netos.ParseDHCPOffer(offer, 0x99999999); ok {
		t.Fatal("mismatched XID must be rejected")
	}
}

func TestFirstRunWifiGate(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	auth := api.NewAuth(st, "nonexistent", false)
	srv := api.NewServer(st, netos.NewMonitor(false, "1.0.0-alpha.6-beta"), netos.NewInstallerRunner(false), auth, false, "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	// Admin does NOT exist yet, httptest hits 127.0.0.1 loopback -> allowed for first-run wizard!
	r, err := http.Get(ts.URL + "/api/wifi")
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("expected loopback first-run GET /api/wifi 200, got %v %v", err, r)
	}
	_ = r.Body.Close()
	// Once admin password is set, /api/wifi MUST require auth (401)!
	if err := auth.SetupAdmin("admin", "secret123"); err != nil {
		t.Fatal(err)
	}
	r2, err := http.Get(ts.URL + "/api/wifi")
	if err != nil || r2.StatusCode != 401 {
		t.Fatalf("expected GET /api/wifi 401 after admin setup, got %v %v", err, r2)
	}
	_ = r2.Body.Close()
}

func TestIWListAPAndWoLAndAppBlocksAndConntrack(t *testing.T) {
	iwRaw := "Supported interface modes:\n * managed\n * AP\n * monitor\nvalid interface combinations:\n * #{ managed } <= 1, #{ AP } <= 1\n"
	apOK, concOK := netos.ParseIWListAP(iwRaw)
	if !apOK || !concOK {
		t.Fatalf("expected AP+concurrent true, got ap=%v conc=%v", apOK, concOK)
	}
	apOnly, concNo := netos.ParseIWListAP("Supported interface modes:\n * managed\n * AP\n")
	if !apOnly || concNo {
		t.Fatalf("expected AP-only, got ap=%v conc=%v", apOnly, concNo)
	}
	pkt, err := netos.BuildWoLMagicPacket("aa:bb:cc:dd:ee:ff")
	if err != nil || len(pkt) != 102 || pkt[0] != 0xff || pkt[5] != 0xff || pkt[6] != 0xaa || pkt[101] != 0xff {
		t.Fatalf("invalid WoL magic packet: len=%d err=%v", len(pkt), err)
	}
	if _, err := netos.BuildWoLMagicPacket("not-a-mac"); err == nil {
		t.Fatal("expected error for invalid WoL MAC")
	}
	doms := netos.ExpandAppBlockDomains([]string{"youtube", "gaming", "youtube"})
	if len(doms) < 8 || doms[0] != "epicgames.com" {
		t.Fatalf("unexpected expanded app block domains: %v", doms)
	}
	ctRaw := "ipv4 2 tcp 6 431999 ESTABLISHED src=192.168.1.120 dst=142.250.193.78 sport=51234 dport=443 packets=12 bytes=4096 src=142.250.193.78 dst=192.168.1.120 sport=443 dport=51234 packets=8 bytes=8192 [ASSURED]\n"
	flows := netos.ParseConntrackLines(ctRaw, "192.168.1.120")
	if len(flows) != 1 || flows[0].Proto != "tcp" || flows[0].DPort != 443 || flows[0].Bytes != 12288 {
		t.Fatalf("unexpected parsed conntrack flows: %+v", flows)
	}
}

func TestGuestPortalIsolation(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	srv := api.NewServer(st, netos.NewMonitor(true, "1.0.0-alpha.6-beta"), netos.NewInstallerRunner(true), api.NewAuth(st, "", true), true, "")
	ts := httptest.NewServer(srv.GuestPortalHandler())
	defer ts.Close()

	// Admin API routes MUST NOT exist on :8088 GuestPortalHandler
	for _, p := range []string{"/api/overview", "/api/devices", "/api/netctl/mode", "/api/tunnels"} {
		r, err := http.Get(ts.URL + p)
		if err != nil || r.StatusCode != 404 {
			t.Fatalf("admin route %s leaked onto guest portal: err=%v resp=%v", p, err, r)
		}
		_ = r.Body.Close()
	}
	// Guest portal HTML & captive probe redirect work cleanly
	resp, err := http.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET guest portal / failed: %v %v", err, resp)
	}
	_ = resp.Body.Close()
	reqBody := []byte(`{"name":"Test Guest","reason":"Quick browsing"}`)
	pr, err := http.Post(ts.URL+"/api/guest/request", "application/json", bytes.NewReader(reqBody))
	if err != nil || pr.StatusCode != 200 {
		t.Fatalf("POST /api/guest/request failed: %v %v", err, pr)
	}
	var out map[string]any
	_ = json.NewDecoder(pr.Body).Decode(&out)
	_ = pr.Body.Close()
	if out["status"] != "active" {
		t.Fatalf("expected default instant approval mode to yield active, got %+v", out)
	}
	if _, ok := out["id"].(float64); !ok {
		t.Fatalf("expected guest session id, got %+v", out)
	}
	// Switching to manual approval MUST put new guest requests into pending queue
	gc := store.DefaultGuestConfig()
	gc.ApprovalMode = "manual"
	_ = st.SaveGuestConfig(gc)
	pr2, err := http.Post(ts.URL+"/api/guest/request", "application/json", bytes.NewReader([]byte(`{"name":"Manual Guest","reason":"Meeting"}`)))
	if err != nil || pr2.StatusCode != 200 {
		t.Fatalf("POST manual /api/guest/request failed: %v %v", err, pr2)
	}
	var out2 map[string]any
	_ = json.NewDecoder(pr2.Body).Decode(&out2)
	_ = pr2.Body.Close()
	if out2["status"] != "pending" {
		t.Fatalf("expected manual approval mode to yield pending, got %+v", out2)
	}
}
