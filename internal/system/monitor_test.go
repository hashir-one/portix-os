package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadPortixOSRelease(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "portixos-release")
	raw := `NAME="PortixOS"
EDITION="Mobile"
SERIES="1.1"
CODENAME="Nova"
VERSION="v1.1.3"
PRETTY_NAME="PortixOS Mobile 1.1 \"Nova\" (v1.1.3)"
VARIANT="mobile-on5xelte"
`
	if err := os.WriteFile(p, []byte(raw), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	pretty, code, ver, variant := readPortixOSRelease(p)
	if pretty != `PortixOS Mobile 1.1 "Nova" (v1.1.3)` || code != "Nova" || ver != "v1.1.3" || variant != "mobile-on5xelte" {
		t.Fatalf("unexpected release parse: pretty=%q code=%q ver=%q variant=%q", pretty, code, ver, variant)
	}
}
