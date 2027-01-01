package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMultiAPWPAConfUpsertPromoteRemove(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "wpa_supplicant.conf")

	// Start with existing single-AP config (like v1.1.10 J5 Prime)
	orig := "ctrl_interface=/run/wpa_supplicant\nupdate_config=1\n\nnetwork={\n\tssid=\"iQOO Neo9 Pro\"\n\tpsk=\"secret123\"\n}\n"
	if err := os.WriteFile(path, []byte(orig), 0600); err != nil {
		t.Fatal(err)
	}

	// Add a backup home router without promoting (Save Only)
	if err := UpsertSavedWifi(path, "HomeFiber_5G", "homepass", false, false); err != nil {
		t.Fatal(err)
	}
	list := LoadSavedWifis(path)
	if len(list) != 2 || list[0].SSID != "iQOO Neo9 Pro" || list[1].SSID != "HomeFiber_5G" {
		t.Fatalf("expected 2 APs in order, got %#v", list)
	}
	if list[0].Priority <= list[1].Priority {
		t.Fatalf("expected primary priority > backup priority: %#v", list)
	}

	// Add an open hidden backup AP and move to top
	if err := UpsertSavedWifi(path, "OfficeBackup", "", true, true); err != nil {
		t.Fatal(err)
	}
	list = LoadSavedWifis(path)
	if len(list) != 3 || list[0].SSID != "OfficeBackup" || list[0].KeyMgmt != "NONE" || !list[0].ScanSSID {
		t.Fatalf("unexpected open hidden AP at top: %#v", list)
	}

	// Promote HomeFiber_5G to #1
	if err := PromoteSavedWifi(path, "HomeFiber_5G"); err != nil {
		t.Fatal(err)
	}
	list = LoadSavedWifis(path)
	if list[0].SSID != "HomeFiber_5G" {
		t.Fatalf("expected HomeFiber_5G promoted, got %#v", list)
	}

	// Forget one AP — remaining 2 stay intact!
	rem, err := RemoveSavedWifi(path, "OfficeBackup")
	if err != nil || len(rem) != 2 {
		t.Fatalf("expected 2 remaining APs after remove, got %#v (err=%v)", rem, err)
	}
	if !IsSavedWifi(rem, "iQOO Neo9 Pro") || !IsSavedWifi(rem, "HomeFiber_5G") {
		t.Fatalf("lost backup AP on remove: %#v", rem)
	}
}

func TestParseWPAConfPreservesHexPSK(t *testing.T) {
	hexPSK := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	raw := "ctrl_interface=/run/wpa_supplicant\nnetwork={\n\tssid=\"Lab\"\n\tpsk=" + hexPSK + "\n\tpriority=50\n}\n"
	list := ParseWPAConf(raw)
	if len(list) != 1 || !list[0].PSKRaw || list[0].PSK != hexPSK {
		t.Fatalf("expected raw hex PSK preserved, got %#v", list)
	}
	out := FormatWPAConf(list)
	list2 := ParseWPAConf(out)
	if len(list2) != 1 || !list2[0].PSKRaw || list2[0].PSK != hexPSK {
		t.Fatalf("round-trip failed: %#v\n%s", list2, out)
	}
}
