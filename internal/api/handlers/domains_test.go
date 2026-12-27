package handlers

import (
	"path/filepath"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
)

type fakeDNS struct {
	records map[string][]tunnel.DNSRecord
}

func (f fakeDNS) ListDNSRecordsByName(name string) ([]tunnel.DNSRecord, error) {
	return f.records[name], nil
}

func setupTestDB(t *testing.T) {
	t.Helper()
	if err := database.Init(filepath.Join(t.TempDir(), "test.db")); err != nil {
		t.Fatalf("database.Init failed: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
}

func TestCheckDomainAvailability(t *testing.T) {
	setupTestDB(t)
	_, err := database.DB().Exec(`UPDATE cloudflare_config SET api_token='tok', zone_id='zid', zone_name='hashir.one', panel_domain='portix.hashir.one' WHERE id=1`)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = database.DB().Exec(`INSERT INTO settings (key, value) VALUES ('ssh_domain', 'ssh.hashir.one')`)
	_, _ = database.DB().Exec(`INSERT INTO sites (name, domain, document_root, port) VALUES ('blog', 'blog.hashir.one', '/var/www/blog', 8081)`)
	_, _ = database.DB().Exec(`INSERT INTO docker_apps (name, image, domain) VALUES ('api', 'nginx', 'api.hashir.one')`)
	_, _ = database.DB().Exec(`INSERT INTO tunnel_ingress_rules (domain, target, app_type) VALUES ('pma.hashir.one', 'http://localhost:8082', 'custom')`)

	cf := fakeDNS{records: map[string][]tunnel.DNSRecord{
		"mail.hashir.one": {{Type: "MX", Name: "mail.hashir.one", Content: "mx.provider.net"}},
		"web.hashir.one":  {{Type: "A", Name: "web.hashir.one", Content: "1.2.3.4"}},
	}}

	cases := []struct {
		name      string
		input     string
		exclude   string
		wantStat  string
		wantAvail bool
	}{
		{"free subdomain", "fresh", "", "free", true},
		{"outside zone", "foo.other.com", "", "outside_zone", false},
		{"panel conflict", "portix", "", "taken_local", false},
		{"ssh conflict", "ssh", "", "taken_local", false},
		{"site conflict", "blog.hashir.one", "", "taken_local", false},
		{"docker conflict", "api", "", "taken_local", false},
		{"ingress conflict", "pma", "", "taken_local", false},
		{"dns MX conflict", "mail", "", "taken_dns", false},
		{"dns A conflict", "web", "", "taken_dns", false},
		{"self owned excluded", "ssh", "ssh.hashir.one", "owned_by_tunnel", true},
		{"invalid label", "-bad", "", "invalid", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := CheckDomainAvailability(cf, "hashir.one", tc.input, tc.exclude, false)
			if res.Status != tc.wantStat || res.Available != tc.wantAvail {
				t.Fatalf("input=%q got status=%q avail=%v (reason=%q), want status=%q avail=%v",
					tc.input, res.Status, res.Available, res.Reason, tc.wantStat, tc.wantAvail)
			}
		})
	}
}
