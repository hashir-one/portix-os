package registry

import (
	"path/filepath"
	"testing"
)

func TestLoadEmbeddedAndMatchSMG570F(t *testing.T) {
	cat, err := LoadEmbedded()
	if err != nil {
		t.Fatalf("LoadEmbedded: %v", err)
	}
	if len(cat.Devices) < 3 {
		t.Fatalf("expected >= 3 devices, got %d", len(cat.Devices))
	}
	j5, ok := FindByID(cat.Devices, "on5xelte")
	if !ok {
		t.Fatal("on5xelte missing from embedded catalog")
	}
	if !j5.MatchesHardware("on5xelte", "SM-G570F", "G570FXXU3CTJ1") {
		t.Fatal("should match SM-G570F / on5xelte")
	}
	if j5.MatchesHardware("on5xelte", "SM-G570M", "G570MUBU1") {
		t.Fatal("must reject excluded variant SM-G570M")
	}
	if j5.MatchesHardware("j5lte", "SM-J500F", "J500FXXU1") {
		t.Fatal("must reject wrong model SM-J500F")
	}
	if j5.TWRP == nil || len(j5.TWRP.SHA256) != 64 {
		t.Fatal("expected verified 64-char TWRP SHA-256")
	}
}

func TestCustomDevicePersistenceAndValidation(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "custom.json")
	bad := DeviceProfile{ID: "../evil", Name: "Bad", Category: "mobile", FlashMethod: "twrp_adb"}
	if ValidateProfile(bad) == nil {
		t.Fatal("expected invalid id rejection")
	}
	good := DeviceProfile{
		ID:          "a50",
		Name:        "Galaxy A50",
		Category:    "mobile",
		Repo:        "hashir-one/portix-os",
		FlashMethod: "twrp_adb",
		Matchers:    []string{"a50"},
	}
	if err := ValidateProfile(good); err != nil {
		t.Fatalf("ValidateProfile: %v", err)
	}
	if err := SaveCustomDevices(tmp, []DeviceProfile{good}); err != nil {
		t.Fatalf("SaveCustomDevices: %v", err)
	}
	loaded, err := LoadCustomDevices(tmp)
	if err != nil || len(loaded) != 1 || loaded[0].ID != "a50" {
		t.Fatalf("LoadCustomDevices mismatch: %+v err=%v", loaded, err)
	}
	base, _ := LoadEmbedded()
	merged := MergeCatalogs(base, loaded)
	if _, ok := FindByID(merged, "a50"); !ok {
		t.Fatal("merged catalog missing custom device")
	}
}
