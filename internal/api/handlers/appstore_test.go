package handlers

import (
	"testing"
)

func TestAppStoreValidationAndCatalog(t *testing.T) {
	if !isValidPackageName("php83-pecl-redis") || !isValidPackageName("postgresql17") || !isValidPackageName("py3-pip") {
		t.Fatal("expected valid alpine package names to pass")
	}
	for _, bad := range []string{"", "; rm -rf /", "-rf", "nginx|id", "../etc/passwd", "pkg name"} {
		if isValidPackageName(bad) {
			t.Fatalf("expected invalid package name %q to be rejected", bad)
		}
	}
	if !isProtectedPackage("nginx") || !isProtectedPackage("openssh") || isProtectedPackage("htop") {
		t.Fatal("protected package check failed")
	}
	if idx := findVersionSplit("php83-pecl-redis-6.2.0-r0"); idx != len("php83-pecl-redis") {
		t.Fatalf("unexpected version split index: %d", idx)
	}
	it, ok := findCatalogItem("ext-gd")
	if !ok {
		t.Fatal("ext-gd missing from catalog")
	}
	pkgs := resolveItemPackages(it, "8.4")
	if len(pkgs) != 1 || pkgs[0] != "php84-gd" {
		t.Fatalf("expected php84-gd, got %v", pkgs)
	}
}
