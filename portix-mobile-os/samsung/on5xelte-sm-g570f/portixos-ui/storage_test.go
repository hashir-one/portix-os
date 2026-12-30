package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseStorageConf(t *testing.T) {
	raw := `
# comment line
DATA_ENABLED=1
DATA_UUID=1234-ABCD-5678
DATA_LABEL=MY_SD_DATA
DATA_FSTYPE=ext4
DATA_MOUNT=/mnt/portix-data
TARGET_DOCKER=sd
TARGET_SITES=sd
TARGET_BACKUPS=sd
TARGET_MYSQL=internal
TARGET_APPS=sd
`
	cfg := parseStorageConf(raw)
	if !cfg.Enabled {
		t.Fatalf("expected Enabled=true")
	}
	if cfg.UUID != "1234-ABCD-5678" || cfg.Label != "MY_SD_DATA" || cfg.FSType != "ext4" || cfg.Mount != "/mnt/portix-data" {
		t.Fatalf("unexpected header fields: %+v", cfg)
	}
	want := map[string]string{
		"docker": "sd", "sites": "sd", "backups": "sd", "mysql": "internal", "apps": "sd",
	}
	for k, v := range want {
		if cfg.Targets[k] != v {
			t.Fatalf("target %s: got %q want %q", k, cfg.Targets[k], v)
		}
	}
}

func TestParseStorageConfRejectsInvalidValues(t *testing.T) {
	raw := `
DATA_ENABLED=yes
DATA_FSTYPE=ntfs
DATA_MOUNT=relative/path
TARGET_DOCKER=usb
`
	cfg := parseStorageConf(raw)
	if cfg.Enabled {
		t.Fatalf("expected invalid DATA_ENABLED to stay false")
	}
	if cfg.FSType != "ext4" {
		t.Fatalf("expected invalid fstype fallback ext4, got %q", cfg.FSType)
	}
	if cfg.Mount != "/mnt/portix-data" {
		t.Fatalf("expected invalid mount fallback /mnt/portix-data, got %q", cfg.Mount)
	}
	if cfg.Targets["docker"] != "internal" {
		t.Fatalf("expected invalid target fallback internal, got %q", cfg.Targets["docker"])
	}
}

func TestParseStorageState(t *testing.T) {
	code, uuid, fs, mp := parseStorageState("OK|abc-123|ext4|/mnt/portix-data\n")
	if code != "OK" || uuid != "abc-123" || fs != "ext4" || mp != "/mnt/portix-data" {
		t.Fatalf("unexpected state parse: %q %q %q %q", code, uuid, fs, mp)
	}
	code2, _, _, _ := parseStorageState("")
	if code2 != "INTERNAL_ONLY" {
		t.Fatalf("expected INTERNAL_ONLY for empty state, got %q", code2)
	}
}

func TestParseProcMounts(t *testing.T) {
	sample := "/dev/mmcblk0p24 / ext4 rw,noatime 0 0\n/dev/mmcblk1p1 /mnt/portix-data ext4 rw,noatime,errors=remount-ro 0 0\n"
	m := parseProcMounts(sample)
	me, ok := m["/mnt/portix-data"]
	if !ok {
		t.Fatalf("expected /mnt/portix-data in parsed mounts")
	}
	if me.Device != "/dev/mmcblk1p1" || me.FSType != "ext4" {
		t.Fatalf("unexpected mount entry: %+v", me)
	}
}

func TestDetectExternalBlockSDExcludesInternalEMMC(t *testing.T) {
	dir := t.TempDir()
	// Internal eMMC mmcblk0 must be ignored
	emmc := filepath.Join(dir, "mmcblk0")
	_ = os.MkdirAll(emmc, 0755)
	_ = os.WriteFile(filepath.Join(emmc, "size"), []byte("30777344\n"), 0644)

	// Boot partitions must be ignored
	boot := filepath.Join(dir, "mmcblk0boot0")
	_ = os.MkdirAll(boot, 0755)
	_ = os.WriteFile(filepath.Join(boot, "size"), []byte("8192\n"), 0644)

	// External 32 GB SD card (mmcblk1)
	sd := filepath.Join(dir, "mmcblk1")
	_ = os.MkdirAll(sd, 0755)
	_ = os.WriteFile(filepath.Join(sd, "size"), []byte("62333952\n"), 0644)

	present, gb := detectExternalBlockSD(dir)
	if !present {
		t.Fatalf("expected mmcblk1 to be detected")
	}
	if gb < 29.0 || gb > 30.5 {
		t.Fatalf("expected ~29.7 GB SD size, got %.2f", gb)
	}

	// Removing mmcblk1 leaves only internal eMMC -> must report false
	_ = os.RemoveAll(sd)
	present2, gb2 := detectExternalBlockSD(dir)
	if present2 || gb2 != 0 {
		t.Fatalf("expected internal eMMC only to report false/0, got %v/%.2f", present2, gb2)
	}
}
