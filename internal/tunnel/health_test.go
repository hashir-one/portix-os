package tunnel

import "testing"

func TestParseFatalTunnelErrorIgnoresBenign(t *testing.T) {
	benign := `
2026-12-27T08:23:43Z ERR failed to serve incoming request error="Error shutting down control stream: client disconnected"
2026-12-27T08:28:47Z ERR Failed to refresh DNS local resolver error="lookup region1.v2.argotunnel.com on [::1]:53: read: connection refused"
2026-12-27T08:23:46Z WRN open /proc/sys/net/ipv4/ping_group_range: permission denied
2026-12-27T08:23:46Z INF failed to sufficiently increase receive buffer size
`
	if got := parseFatalTunnelError(benign); got != "" {
		t.Fatalf("expected benign logs ignored, got %q", got)
	}
}

func TestParseFatalTunnelErrorDetectsFatal(t *testing.T) {
	if got := parseFatalTunnelError("ERR Tunnel not found"); got == "" {
		t.Fatal("expected Tunnel not found detected")
	}
	if got := parseFatalTunnelError("ERR Unauthorized: bad token"); got == "" {
		t.Fatal("expected Unauthorized detected")
	}
}

func TestRecoveryLevel(t *testing.T) {
	cases := map[int]int{0: 0, 1: 0, 2: 0, 3: 1, 4: 2, 5: 2, 6: 2, 10: 2}
	for count, want := range cases {
		if got := recoveryLevel(count); got != want {
			t.Errorf("recoveryLevel(%d) = %d, want %d", count, got, want)
		}
	}
}
