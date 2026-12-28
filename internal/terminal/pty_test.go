package terminal

import (
	"os"
	"strings"
	"testing"
)

func TestShellQuoteAndBuildRCScript(t *testing.T) {
	q := shellQuote("/var/www/bob's site")
	if q != `'/var/www/bob'"'"'s site'` {
		t.Fatalf("unexpected quoted string: %s", q)
	}

	rc := buildRCScript("/tmp/portix-term-123", "/usr/bin/php84", "/usr/bin/composer.phar", ShellOptions{
		WorkDir:    "/var/www/Lrae",
		PHPVersion: "8.4",
		SiteName:   "Lrae",
		Domain:     "laravel.hashir.one",
	}, "www-data")

	profIdx := strings.Index(rc, ". /etc/profile")
	pathIdx := strings.Index(rc, `export PATH='/tmp/portix-term-123':"$PATH"`)
	if profIdx < 0 || pathIdx < 0 || pathIdx < profIdx {
		t.Fatalf("expected PATH shim prepend AFTER /etc/profile; got:\n%s", rc)
	}
	if !strings.Contains(rc, "PORTIX_PHP_VERSION='8.4'") || !strings.Contains(rc, "cd '/var/www/Lrae'") {
		t.Fatalf("missing expected env/cd in rc script:\n%s", rc)
	}
	if !strings.Contains(rc, "laravel.hashir.one | php8.4") {
		t.Fatalf("missing site+php prompt in rc script:\n%s", rc)
	}
}

func TestCreateSiteShimAndCleanup(t *testing.T) {
	dir, rcFile, _, err := createSiteShim(ShellOptions{
		WorkDir:    t.TempDir(),
		PHPVersion: "8.4",
		SiteName:   "test",
		Domain:     "test.example.com",
	}, "www-data")
	if err != nil {
		t.Fatalf("createSiteShim failed: %v", err)
	}
	data, err := os.ReadFile(rcFile)
	if err != nil {
		t.Fatalf("rcFile missing: %v", err)
	}
	if !strings.Contains(string(data), "test.example.com") {
		t.Fatalf("rcFile missing domain: %s", string(data))
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected shim dir to be deleted")
	}
}
