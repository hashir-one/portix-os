package sites

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
)

func TestListGetSiteIPv6DirectAndDeleteHook(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Get()
	prevMode := cfg.Mode
	cfg.Mode = config.ModeLinux
	t.Cleanup(func() { cfg.Mode = prevMode })

	if err := database.Init(filepath.Join(tmp, "panel.db")); err != nil {
		t.Fatalf("db init: %v", err)
	}
	defer database.Close()

	_, err := database.DB().Exec(
		`INSERT INTO sites (name, domain, document_root, php_version, port, nginx_config_path, status, preset, proxy_port, redirect_url, redirect_code, created_at)
		 VALUES ('blog', 'blog.example.com', ?, '8.3', 8089, '', 'active', 'default', 0, '', 301, ?)`,
		filepath.Join(tmp, "blog"), time.Now(),
	)
	if err != nil {
		t.Fatalf("insert site: %v", err)
	}
	_, err = database.DB().Exec(
		`INSERT INTO tunnel_ingress_rules (domain, target, app_type, enabled, ipv6_direct)
		 VALUES ('BLOG.example.com', 'http://127.0.0.1:8089', 'site', 1, 1)`,
	)
	if err != nil {
		t.Fatalf("insert ingress: %v", err)
	}

	mgr := NewManager(nil)
	var hookedDomain string
	var hookedEnable bool
	mgr.SetIPv6Hook(func(domain string, enable bool) error {
		hookedDomain = domain
		hookedEnable = enable
		return nil
	})

	list, err := mgr.ListSites()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSites: len=%d err=%v", len(list), err)
	}
	if !list[0].IPv6Direct {
		t.Fatalf("expected IPv6Direct=true from case-insensitive LEFT JOIN, got false")
	}

	got, err := mgr.GetSite(list[0].ID)
	if err != nil || !got.IPv6Direct {
		t.Fatalf("GetSite: got=%+v err=%v", got, err)
	}

	_ = mgr.DeleteSite(list[0].ID, false)
	if hookedDomain != "blog.example.com" || hookedEnable {
		t.Fatalf("expected delete hook (blog.example.com, false), got (%q, %v)", hookedDomain, hookedEnable)
	}
}
