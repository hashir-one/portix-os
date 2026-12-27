package androidlab

import "testing"

func TestValidateLoopback(t *testing.T) {
	if err := NewADBClient("127.0.0.1:5555").validateLoopback(); err != nil {
		t.Fatalf("expected loopback allowed: %v", err)
	}
	if err := NewADBClient("[::1]:5555").validateLoopback(); err != nil {
		t.Fatalf("expected ipv6 loopback allowed: %v", err)
	}
	for _, bad := range []string{"0.0.0.0:5555", "192.168.1.5:5555", "10.0.0.2:5555", "evil.com:5555"} {
		if err := NewADBClient(bad).validateLoopback(); err == nil {
			t.Fatalf("expected non-loopback %q rejected", bad)
		}
	}
}

func TestThermalWarnings(t *testing.T) {
	tel := &Telemetry{Source: "companion-apk", BatteryTempC: 43.2, Manufacturer: "HONOR", IgnoringBatteryOpts: false, WakeLockHeld: false}
	enrichWarnings(tel)
	if !tel.ThermalWarning || tel.ThermalCritical {
		t.Fatalf("expected warning only, got warn=%v crit=%v", tel.ThermalWarning, tel.ThermalCritical)
	}
	if len(tel.KeepAliveRecommendations) < 3 {
		t.Fatalf("expected keep-alive recs, got %v", tel.KeepAliveRecommendations)
	}
}
