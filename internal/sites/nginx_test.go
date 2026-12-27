package sites

import (
	"strings"
	"testing"
)

func TestGenerateNginxSitePresets(t *testing.T) {
	laravel, err := GenerateNginxSite(SiteNginxOptions{
		Domain: "app.example.com", DocRoot: "/var/www/myapp", PHPVersion: "8.3", ListenPort: 8081, Preset: "laravel",
	})
	if err != nil {
		t.Fatalf("laravel err: %v", err)
	}
	if !strings.Contains(laravel, "root /var/www/myapp/public;") || !strings.Contains(laravel, "return 204;") || !strings.Contains(laravel, "php8.3-fpm.sock") {
		t.Fatalf("unexpected laravel config:\n%s", laravel)
	}

	wp, err := GenerateNginxSite(SiteNginxOptions{
		Domain: "wp.example.com", DocRoot: "/var/www/wp", PHPVersion: "8.3", ListenPort: 8082, Preset: "wordpress",
	})
	if err != nil || !strings.Contains(wp, "wp-config.php") || !strings.Contains(wp, "/index.php?$args") {
		t.Fatalf("unexpected wp config err=%v:\n%s", err, wp)
	}

	spa, err := GenerateNginxSite(SiteNginxOptions{
		Domain: "spa.example.com", DocRoot: "/var/www/spa", ListenPort: 8083, Preset: "spa",
	})
	if err != nil || !strings.Contains(spa, "/index.html;") || strings.Contains(spa, "fastcgi_pass") {
		t.Fatalf("unexpected spa config err=%v:\n%s", err, spa)
	}

	proxy, err := GenerateNginxSite(SiteNginxOptions{
		Domain: "api.example.com", ListenPort: 8084, Preset: "proxy", ProxyPort: 3000,
	})
	if err != nil || !strings.Contains(proxy, "proxy_pass http://127.0.0.1:3000;") {
		t.Fatalf("unexpected proxy config err=%v:\n%s", err, proxy)
	}

	redir, err := GenerateNginxSite(SiteNginxOptions{
		Domain: "old.example.com", ListenPort: 8085, Preset: "redirect", RedirectURL: "https://new.example.com", RedirectCode: 302,
	})
	if err != nil || !strings.Contains(redir, "return 302 https://new.example.com$request_uri;") {
		t.Fatalf("unexpected redirect config err=%v:\n%s", err, redir)
	}

	if _, err := GenerateNginxSite(SiteNginxOptions{
		Domain: "bad.example.com", ListenPort: 8086, Preset: "redirect", RedirectURL: "javascript:alert(1)",
	}); err == nil {
		t.Fatal("expected unsafe redirect URL rejection")
	}
	if _, err := GenerateNginxSite(SiteNginxOptions{
		Domain: "x; evil", DocRoot: "/var/www/x", PHPVersion: "8.3", ListenPort: 8087, Preset: "default",
	}); err == nil {
		t.Fatal("expected nginx injection rejection")
	}
}
