package ipv6

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
)

func TestParseProcIfInet6PrefersStableGlobal(t *testing.T) {
	sample := strings.Join([]string{
		"fe80000000000000aec33afffef35dba 0b 40 20 80 wlan0",
		"fc000000000000000000000000000001 0b 40 00 80 wlan0",
		"240940f3100dd9d11111222233334444 0b 40 00 01 wlan0", // temporary
		"240940f3100dd9d1aec33afffef35dba 0b 40 00 80 wlan0", // stable permanent
		"240940f3100dd9d10000000000000002 0f 40 00 80 rndis0",
		"240940f3100dd9d10000000000000003 0b 40 00 40 wlan0", // tentative
	}, "\n")

	cands := parseProcIfInet6(sample)
	if len(cands) != 2 {
		t.Fatalf("expected 2 global non-tentative candidates on wlan0, got %d: %#v", len(cands), cands)
	}
	if cands[0].ip != "2409:40f3:100d:d9d1:aec3:3aff:fef3:5dba" || cands[0].temporary {
		t.Fatalf("expected stable permanent address first, got %#v", cands[0])
	}
	if cands[0].prefix != "2409:40f3:100d:d9d1::/64" {
		t.Fatalf("unexpected prefix: %s", cands[0].prefix)
	}
}

func TestParseIPv6CIDRListFiltersInvalidAndIPv4(t *testing.T) {
	raw := "# comment\n173.245.48.0/20\n2400:cb00::/32\nnot-a-cidr\n2606:4700::/32\n2400:cb00::/32\n"
	got := ParseIPv6CIDRList(raw)
	if len(got) != 2 || got[0] != "2400:cb00::/32" || got[1] != "2606:4700::/32" {
		t.Fatalf("unexpected CIDRs: %#v", got)
	}
}

func TestRenderNginxEdgeConfigSecurityAndRoutes(t *testing.T) {
	hosts := []HostnameStatus{
		{Domain: "app.hashir.one", Port: 8082, Eligible: true, IPv6Direct: true},
		{Domain: "panel.hashir.one", Port: 8443, Eligible: false, IPv6Direct: true}, // must be ignored!
		{Domain: "off.hashir.one", Port: 8083, Eligible: true, IPv6Direct: false},
	}
	conf, err := RenderNginxEdgeConfig(hosts, []string{"2400:cb00::/32"}, "/etc/portix/c.pem", "/etc/portix/k.pem", true, true)
	if err != nil {
		t.Fatalf("RenderNginxEdgeConfig failed: %v", err)
	}
	if !strings.Contains(conf, "return 444;") || !strings.Contains(conf, "set_real_ip_from 2400:cb00::/32;") {
		t.Fatalf("missing default_server 444 or real_ip config:\n%s", conf)
	}
	if !strings.Contains(conf, "server_name app.hashir.one;") || !strings.Contains(conf, "proxy_pass http://127.0.0.1:8082;") {
		t.Fatalf("missing opted-in app route:\n%s", conf)
	}
	if strings.Contains(conf, "panel.hashir.one") || strings.Contains(conf, "off.hashir.one") {
		t.Fatalf("unexpected panel or disabled route leaked into edge config:\n%s", conf)
	}
}

func TestRenderNginxEdgeConfigSkipsExistingDefault80(t *testing.T) {
	tmp := t.TempDir()
	defConf := filepath.Join(tmp, "default.conf")
	_ = os.WriteFile(defConf, []byte("server {\n    listen 80 default_server;\n    listen [::]:80 default_server;\n}\n"), 0644)

	has80, has443 := detectExistingIPv6Defaults([]string{tmp}, filepath.Join(tmp, "portix-ipv6-edge.conf"))
	if !has80 || has443 {
		t.Fatalf("expected has80=true has443=false, got %v %v", has80, has443)
	}
	hosts := []HostnameStatus{{Domain: "wp.hashir.one", Port: 8081, Eligible: true, IPv6Direct: true}}
	conf, err := RenderNginxEdgeConfig(hosts, []string{"2400:cb00::/32"}, "/etc/portix/c.pem", "/etc/portix/k.pem", !has80, !has443)
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	if strings.Contains(conf, "listen [::]:80 default_server;") {
		t.Fatalf("must not emit duplicate [::]:80 default_server:\n%s", conf)
	}
	if !strings.Contains(conf, "listen [::]:443 ssl default_server;") || !strings.Contains(conf, "server_name wp.hashir.one;") {
		t.Fatalf("expected [::]:443 default_server and wp.hashir.one block:\n%s", conf)
	}
}

func TestConfigureTransactionalNginxFailNeverMutatesDNS(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "panel.db")
	if err := database.Init(dbPath); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer database.Close()

	_, _ = database.DB().Exec(`UPDATE cloudflare_config SET api_token='tok', account_id='acc', zone_id='zone', zone_name='hashir.one', tunnel_apps_id='tun123', panel_domain='panel.hashir.one' WHERE id=1`)
	_, _ = database.DB().Exec(`INSERT INTO tunnel_ingress_rules (domain, target, app_type, enabled) VALUES ('wp.hashir.one','http://127.0.0.1:8081','docker',1)`)

	dnsMutated := false
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" || r.Method == "PUT" || r.Method == "DELETE" {
			dnsMutated = true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": []tunnel.DNSRecord{}})
	}))
	defer cfSrv.Close()

	mgr := NewManager(nil)
	mgr.enabledFlagPath = filepath.Join(tmp, "enabled")
	mgr.probeFlagPath = filepath.Join(tmp, "probe.active")
	mgr.cfCIDRsPath = filepath.Join(tmp, "cf-ips-v6.conf")
	mgr.edgeConfPath = filepath.Join(tmp, "edge.conf")
	mgr.originCertPath = filepath.Join(tmp, "origin.crt")
	mgr.originKeyPath = filepath.Join(tmp, "origin.key")
	mgr.selfCertPath = filepath.Join(tmp, "self.crt")
	mgr.selfKeyPath = filepath.Join(tmp, "self.key")
	mgr.nginxScanDirs = []string{tmp}
	mgr.statusFilePath = filepath.Join(tmp, "network-status.json")
	mgr.ipcSocketPath = ""
	mgr.state = StateReadyUnblocked
	mgr.detectIPv6Func = func() (string, string, string) { return "wlan0", "2409:40f3:147b:8bb6::1", "2409:40f3:147b:8bb6::/64" }
	mgr.fetchCFCIDRs = func() ([]string, error) { return []string{"2400:cb00::/32"}, nil }
	mgr.runCmd = func(name string, args ...string) (string, error) {
		if name == "nginx" && len(args) > 0 && args[0] == "-t" {
			return "nginx: [emerg] duplicate default server", fmt.Errorf("exit 1")
		}
		return "ok", nil
	}
	mgr.cfClientFunc = func() (*tunnel.CloudflareClient, string, string, string) {
		c := tunnel.NewCloudflareClient("tok", "acc", "zone", "hashir.one")
		c.SetBaseURLForTest(cfSrv.URL)
		return c, "hashir.one", "tun123", "panel.hashir.one"
	}

	if _, err := mgr.Configure(true, []string{"wp.hashir.one"}); err == nil {
		t.Fatalf("expected Configure to fail when nginx -t fails")
	}
	if dnsMutated {
		t.Fatalf("Configure mutated Cloudflare DNS even though nginx -t failed!")
	}
	if mgr.isEnabled() {
		t.Fatalf("ipv6_direct_enabled must stay false after nginx -t rollback")
	}
}

func TestSaveAndRemoveOriginCertMetadata(t *testing.T) {
	tmp := t.TempDir()
	crt := filepath.Join(tmp, "self.crt")
	key := filepath.Join(tmp, "self.key")
	if err := generateSelfSignedCert(crt, key); err != nil {
		t.Fatalf("gen cert: %v", err)
	}
	cBytes, _ := os.ReadFile(crt)
	kBytes, _ := os.ReadFile(key)

	mgr := NewManager(nil)
	mgr.originCertPath = filepath.Join(tmp, "origin.crt")
	mgr.originKeyPath = filepath.Join(tmp, "origin.key")
	mgr.selfCertPath = crt
	mgr.selfKeyPath = key
	mgr.statusFilePath = filepath.Join(tmp, "status.json")
	mgr.ipcSocketPath = ""

	if err := mgr.SaveOriginCert(string(cBytes), string(kBytes)); err != nil {
		t.Fatalf("SaveOriginCert failed: %v", err)
	}
	ci := mgr.readCertInfo()
	if !ci.Installed || ci.SelfSigned || ci.ExpiresAt == "" || ci.Expired {
		t.Fatalf("unexpected CertInfo after install: %#v", ci)
	}
	if err := mgr.RemoveOriginCert(); err != nil {
		t.Fatalf("RemoveOriginCert failed: %v", err)
	}
	ci2 := mgr.readCertInfo()
	if ci2.Installed || !ci2.SelfSigned {
		t.Fatalf("expected fallback to self-signed after remove: %#v", ci2)
	}
}

func TestProbeConfigureAndAutoRevertFlow(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "panel.db")
	if err := database.Init(dbPath); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer database.Close()

	_, _ = database.DB().Exec(`UPDATE cloudflare_config SET api_token='tok', account_id='acc', zone_id='zone', zone_name='hashir.one', tunnel_apps_id='tun123', panel_domain='panel.hashir.one' WHERE id=1`)
	_, _ = database.DB().Exec(`INSERT INTO tunnel_ingress_rules (domain, target, app_type, enabled) VALUES ('site1.hashir.one','http://127.0.0.1:8082','site',1)`)

	// Mock Cloudflare DNS API
	records := map[string]tunnel.DNSRecord{
		"site1.hashir.one": {ID: "rec-cname", Type: "CNAME", Name: "site1.hashir.one", Content: "tun123.cfargotunnel.com", Proxied: true},
	}
	var lastNonce string
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/dns_records"):
			name := r.URL.Query().Get("name")
			var out []tunnel.DNSRecord
			if rec, ok := records[name]; ok {
				out = append(out, rec)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": out})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/dns_records"):
			var rec tunnel.DNSRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = "rec-" + rec.Name
			records[rec.Name] = rec
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": rec})
		case r.Method == "PUT":
			var rec tunnel.DNSRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = filepath.Base(r.URL.Path)
			records[rec.Name] = rec
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": rec})
		case r.Method == "DELETE":
			id := filepath.Base(r.URL.Path)
			for k, v := range records {
				if v.ID == id {
					delete(records, k)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": map[string]string{"id": id}})
		}
	}))
	defer cfSrv.Close()

	mgr := NewManager(nil)
	mgr.enabledFlagPath = filepath.Join(tmp, "enabled")
	mgr.probeFlagPath = filepath.Join(tmp, "probe.active")
	mgr.cfCIDRsPath = filepath.Join(tmp, "cf-ips-v6.conf")
	mgr.edgeConfPath = filepath.Join(tmp, "edge.conf")
	mgr.probeConfPath = filepath.Join(tmp, "probe.conf")
	mgr.originCertPath = filepath.Join(tmp, "origin.crt")
	mgr.originKeyPath = filepath.Join(tmp, "origin.key")
	mgr.selfCertPath = filepath.Join(tmp, "self.crt")
	mgr.selfKeyPath = filepath.Join(tmp, "self.key")
	mgr.statusFilePath = filepath.Join(tmp, "network-status.json")
	mgr.ipcSocketPath = ""
	mgr.firewallBin = filepath.Join(tmp, "fw-missing")

	curIPv6 := "2409:40f3:100d:d9d1:aec3:3aff:fef3:5dba"
	mgr.detectIPv6Func = func() (string, string, string) {
		if curIPv6 == "" {
			return "", "", ""
		}
		return "wlan0", curIPv6, "2409:40f3:100d:d9d1::/64"
	}
	mgr.outboundV6Func = func() bool { return curIPv6 != "" }
	mgr.fetchCFCIDRs = func() ([]string, error) { return []string{"2400:cb00::/32"}, nil }
	mgr.runCmd = func(string, ...string) (string, error) { return "ok", nil }
	mgr.cfClientFunc = func() (*tunnel.CloudflareClient, string, string, string) {
		c := tunnel.NewCloudflareClient("tok", "acc", "zone", "hashir.one")
		c.SetBaseURLForTest(cfSrv.URL)
		return c, "hashir.one", "tun123", "panel.hashir.one"
	}
	mgr.probeHTTPFunc = func(fqdn string) (string, int64, error) {
		b, err := os.ReadFile(mgr.probeConfPath)
		if err != nil {
			return "", 5, err
		}
		for _, ln := range strings.Split(string(b), "\n") {
			if strings.Contains(ln, "return 200 \"") {
				lastNonce = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(ln), `return 200 "`), `";`)
			}
		}
		return lastNonce, 180, nil
	}

	// 1. Probe succeeds & cleans up probe record/conf
	st, err := mgr.ProbeInbound()
	if err != nil || st.State != StateReadyUnblocked {
		t.Fatalf("expected ready_unblocked, got state=%s err=%v (%s)", st.State, err, st.LastError)
	}
	if _, exists := records["portix-v6probe.hashir.one"]; exists {
		t.Fatalf("probe DNS record was not cleaned up!")
	}
	if _, err := os.Stat(mgr.probeConfPath); !os.IsNotExist(err) {
		t.Fatalf("probe nginx conf was not removed!")
	}

	// 2. Enable Direct IPv6 on site1.hashir.one
	st, err = mgr.Configure(true, []string{"site1.hashir.one"})
	if err != nil || st.State != StateActive || !st.Enabled {
		t.Fatalf("Configure failed: state=%s enabled=%v err=%v", st.State, st.Enabled, err)
	}
	if got := records["site1.hashir.one"]; got.Type != "AAAA" || got.Content != curIPv6 || !got.Proxied {
		t.Fatalf("expected proxied AAAA on site1, got %#v", got)
	}

	// 3. Prefix rotation updates AAAA automatically
	curIPv6 = "2409:40f3:9999:8888:aec3:3aff:fef3:5dba"
	mgr.watcherTick()
	if got := records["site1.hashir.one"]; got.Type != "AAAA" || got.Content != curIPv6 {
		t.Fatalf("expected rotated AAAA %s, got %#v", curIPv6, got)
	}

	// 4. Losing IPv6 for 6 ticks auto-reverts to tunnel CNAME and closes edge conf
	curIPv6 = ""
	for i := 0; i < 6; i++ {
		mgr.watcherTick()
	}
	if got := records["site1.hashir.one"]; got.Type != "CNAME" || got.Content != "tun123.cfargotunnel.com" {
		t.Fatalf("expected auto-revert to tunnel CNAME, got %#v", got)
	}
	if _, err := os.Stat(mgr.edgeConfPath); !os.IsNotExist(err) {
		t.Fatalf("edge nginx conf should be removed after auto-revert!")
	}
}

func TestProbeNXDOMAINReportsOutboundNotBlocked(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "panel.db")
	if err := database.Init(dbPath); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer database.Close()

	_, _ = database.DB().Exec(`UPDATE cloudflare_config SET api_token='tok', account_id='acc', zone_id='zone', zone_name='hashir.one', tunnel_apps_id='tun123', panel_domain='panel.hashir.one' WHERE id=1`)
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": []tunnel.DNSRecord{}})
		case r.Method == "POST":
			var rec tunnel.DNSRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = "rec-probe"
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": rec})
		case r.Method == "DELETE":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": map[string]string{"id": "rec-probe"}})
		}
	}))
	defer cfSrv.Close()

	mgr := NewManager(nil)
	mgr.enabledFlagPath = filepath.Join(tmp, "enabled")
	mgr.probeFlagPath = filepath.Join(tmp, "probe.active")
	mgr.cfCIDRsPath = filepath.Join(tmp, "cf-ips-v6.conf")
	mgr.edgeConfPath = filepath.Join(tmp, "edge.conf")
	mgr.probeConfPath = filepath.Join(tmp, "probe.conf")
	mgr.originCertPath = filepath.Join(tmp, "origin.crt")
	mgr.originKeyPath = filepath.Join(tmp, "origin.key")
	mgr.selfCertPath = filepath.Join(tmp, "self.crt")
	mgr.selfKeyPath = filepath.Join(tmp, "self.key")
	mgr.statusFilePath = filepath.Join(tmp, "network-status.json")
	mgr.ipcSocketPath = ""
	mgr.firewallBin = filepath.Join(tmp, "fw-missing")
	mgr.detectIPv6Func = func() (string, string, string) { return "wlan0", "2409:40f3:147b:8bb6::1", "2409:40f3:147b:8bb6::/64" }
	mgr.outboundV6Func = func() bool { return true }
	mgr.fetchCFCIDRs = func() ([]string, error) { return []string{"2400:cb00::/32"}, nil }
	mgr.runCmd = func(string, ...string) (string, error) { return "ok", nil }
	mgr.cfClientFunc = func() (*tunnel.CloudflareClient, string, string, string) {
		c := tunnel.NewCloudflareClient("tok", "acc", "zone", "hashir.one")
		c.SetBaseURLForTest(cfSrv.URL)
		return c, "hashir.one", "tun123", "panel.hashir.one"
	}
	mgr.probeHTTPFunc = func(string) (string, int64, error) {
		return "", 10, fmt.Errorf("dial tcp4: lookup portix-v6probe.hashir.one: no such host")
	}

	st, _ := mgr.ProbeInbound()
	if st.State != StateOutboundOnly {
		t.Fatalf("expected outbound_only on NXDOMAIN delay, got %s (%s)", st.State, st.LastError)
	}
	if b, err := os.ReadFile(mgr.statusFilePath); err != nil || !strings.Contains(string(b), `"outbound_only"`) {
		t.Fatalf("expected status file written with outbound_only, err=%v body=%s", err, string(b))
	}
}

func TestSetDomainDirectAddRemoveAndRevertLast(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "panel.db")
	if err := database.Init(dbPath); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer database.Close()

	_, _ = database.DB().Exec(`UPDATE cloudflare_config SET api_token='tok', account_id='acc', zone_id='zone', zone_name='hashir.one', tunnel_apps_id='tun123', panel_domain='panel.hashir.one' WHERE id=1`)
	_, _ = database.DB().Exec(`INSERT INTO tunnel_ingress_rules (domain, target, app_type, enabled) VALUES ('a.hashir.one','http://127.0.0.1:8081','site',1), ('b.hashir.one','http://127.0.0.1:8082','site',1)`)

	records := map[string]tunnel.DNSRecord{
		"a.hashir.one": {ID: "rec-a", Type: "CNAME", Name: "a.hashir.one", Content: "tun123.cfargotunnel.com", Proxied: true},
		"b.hashir.one": {ID: "rec-b", Type: "CNAME", Name: "b.hashir.one", Content: "tun123.cfargotunnel.com", Proxied: true},
	}
	cfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/dns_records"):
			name := r.URL.Query().Get("name")
			var out []tunnel.DNSRecord
			if rec, ok := records[name]; ok {
				out = append(out, rec)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": out})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/dns_records"):
			var rec tunnel.DNSRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = "rec-" + rec.Name
			records[rec.Name] = rec
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": rec})
		case r.Method == "PUT":
			var rec tunnel.DNSRecord
			_ = json.NewDecoder(r.Body).Decode(&rec)
			rec.ID = filepath.Base(r.URL.Path)
			records[rec.Name] = rec
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": rec})
		case r.Method == "DELETE":
			id := filepath.Base(r.URL.Path)
			for k, v := range records {
				if v.ID == id {
					delete(records, k)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true, "result": map[string]string{"id": id}})
		}
	}))
	defer cfSrv.Close()

	mgr := NewManager(nil)
	mgr.enabledFlagPath = filepath.Join(tmp, "enabled")
	mgr.probeFlagPath = filepath.Join(tmp, "probe.active")
	mgr.cfCIDRsPath = filepath.Join(tmp, "cf-ips-v6.conf")
	mgr.edgeConfPath = filepath.Join(tmp, "edge.conf")
	mgr.probeConfPath = filepath.Join(tmp, "probe.conf")
	mgr.originCertPath = filepath.Join(tmp, "origin.crt")
	mgr.originKeyPath = filepath.Join(tmp, "origin.key")
	mgr.selfCertPath = filepath.Join(tmp, "self.crt")
	mgr.selfKeyPath = filepath.Join(tmp, "self.key")
	mgr.statusFilePath = filepath.Join(tmp, "network-status.json")
	mgr.ipcSocketPath = ""
	mgr.firewallBin = filepath.Join(tmp, "fw-missing")
	mgr.state = StateReadyUnblocked
	mgr.detectIPv6Func = func() (string, string, string) { return "wlan0", "2409:40f3:147b:8bb6::1", "2409:40f3:147b:8bb6::/64" }
	mgr.outboundV6Func = func() bool { return true }
	mgr.fetchCFCIDRs = func() ([]string, error) { return []string{"2400:cb00::/32"}, nil }
	mgr.runCmd = func(string, ...string) (string, error) { return "ok", nil }
	mgr.cfClientFunc = func() (*tunnel.CloudflareClient, string, string, string) {
		c := tunnel.NewCloudflareClient("tok", "acc", "zone", "hashir.one")
		c.SetBaseURLForTest(cfSrv.URL)
		return c, "hashir.one", "tun123", "panel.hashir.one"
	}

	// Enable site a, then add site b alongside a.
	if _, err := mgr.SetDomainDirect("a.hashir.one", true); err != nil {
		t.Fatalf("enable a: %v", err)
	}
	if _, err := mgr.SetDomainDirect("b.hashir.one", true); err != nil {
		t.Fatalf("enable b: %v", err)
	}
	if records["a.hashir.one"].Type != "AAAA" || records["b.hashir.one"].Type != "AAAA" {
		t.Fatalf("expected both AAAA, got a=%s b=%s", records["a.hashir.one"].Type, records["b.hashir.one"].Type)
	}

	// Disable site a -> b must stay active!
	if _, err := mgr.SetDomainDirect("a.hashir.one", false); err != nil {
		t.Fatalf("disable a: %v", err)
	}
	if records["a.hashir.one"].Type != "CNAME" || records["b.hashir.one"].Type != "AAAA" {
		t.Fatalf("expected a=CNAME b=AAAA, got a=%s b=%s", records["a.hashir.one"].Type, records["b.hashir.one"].Type)
	}

	// Disable last site b -> auto-revert all & remove enabled flag.
	st, err := mgr.SetDomainDirect("b.hashir.one", false)
	if err != nil {
		t.Fatalf("disable b: %v", err)
	}
	if st.Enabled || records["b.hashir.one"].Type != "CNAME" {
		t.Fatalf("expected revert after disabling last domain, enabled=%v b=%s", st.Enabled, records["b.hashir.one"].Type)
	}
}
