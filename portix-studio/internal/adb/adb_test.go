package adb

import "testing"

func TestParseADBDevices(t *testing.T) {
	raw := "List of devices attached\n" +
		"* daemon started successfully\n" +
		"4200918ab45c\trecovery usb:1-2 product:on5xeltedd model:SM_G570F device:on5xelte\n" +
		"xyz123\tunauthorized\n"
	devs := ParseADBDevices(raw)
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(devs))
	}
	if devs[0].Serial != "4200918ab45c" || devs[0].State != "recovery" || devs[0].Device != "on5xelte" {
		t.Fatalf("unexpected device[0]: %+v", devs[0])
	}
	if devs[1].State != "unauthorized" {
		t.Fatalf("unexpected device[1]: %+v", devs[1])
	}
}

func TestParseDataMountState(t *testing.T) {
	if m, enc := ParseDataMountState("/dev/block/mmcblk0p24 /data ext4 rw 0 0", ""); !m || enc {
		t.Fatal("expected mounted & unencrypted")
	}
	if m, enc := ParseDataMountState("", "mount: mounting /dev/block/mmcblk0p24 on /data failed: Invalid argument"); m || !enc {
		t.Fatal("expected encrypted flag when mount fails with Invalid argument")
	}
}
