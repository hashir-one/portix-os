package netos

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var safeTargetRe = regexp.MustCompile(`^(\[[0-9a-fA-F:]+\]|[a-zA-Z0-9][a-zA-Z0-9.:_-]{0,252})$`)

// RunDiag executes an allowlisted network diagnostic command safely (zero shell/arg injection, bounded timeout).
func RunDiag(tool, target string, demo bool) (string, error) {
	target = strings.TrimSpace(target)
	if !safeTargetRe.MatchString(target) {
		return "", fmt.Errorf("invalid host or IP target")
	}
	if demo {
		return fmt.Sprintf("[demo] %s %s\nReply from %s: time=14.2 ms TTL=58 (0%% loss)\nAvg RTT: 14.2 ms • Path healthy.", tool, target, target), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	switch tool {
	case "ping":
		clean := strings.Trim(target, "[]")
		out, err := exec.CommandContext(ctx, "ping", "-c", "4", "-W", "2", "--", clean).CombinedOutput()
		return string(out), err
	case "mtr":
		clean := strings.Trim(target, "[]")
		out, err := exec.CommandContext(ctx, "mtr", "--no-dns", "--report", "--report-cycles", "4", "--", clean).CombinedOutput()
		return string(out), err
	case "dns":
		clean := strings.Trim(target, "[]")
		out, err := exec.CommandContext(ctx, "dig", "+short", "+time=3", "+tries=1", "--", clean).CombinedOutput()
		return string(out), err
	case "port":
		dialTarget := target
		if ip := net.ParseIP(strings.Trim(target, "[]")); ip != nil {
			dialTarget = net.JoinHostPort(ip.String(), "443")
		} else if _, _, err := net.SplitHostPort(target); err != nil {
			dialTarget = net.JoinHostPort(strings.Trim(target, "[]"), "443")
		}
		conn, err := net.DialTimeout("tcp", dialTarget, 3*time.Second)
		if err != nil {
			return fmt.Sprintf("TCP %s: CLOSED / FILTERED (%v)", dialTarget, err), nil
		}
		_ = conn.Close()
		return fmt.Sprintf("TCP %s: OPEN", dialTarget), nil
	default:
		return "", fmt.Errorf("unknown diagnostic tool")
	}
}

// TailJournal reads systemd journal lines for a given unit (or system) with bounded timeout.
func TailJournal(unit string, demo bool) []string {
	if demo {
		return []string{
			"22:45:12 toshiba-a505 portixosd[412]: nftables atomic ruleset verified (table inet portix_netos)",
			"22:45:18 toshiba-a505 NetworkManager[308]: wlan0: RTL8191SE standby failover armed (PhoneHotspot prio 50)",
			"22:45:24 toshiba-a505 portixosd[412]: tc HTB/fq_codel applied on eth0 + ifb0 (global 90/50 Mbps)",
			"22:45:39 toshiba-a505 dockerd[602]: Docker bridge docker0 isolated from PORTIX_FWD",
			"22:46:01 toshiba-a505 acpid[288]: Lid-close Server Mode active (backlight=0%)",
		}
	}
	args := []string{"-n", "80", "--no-pager", "-o", "short"}
	if unit != "" && unit != "system" && safeNameRe.MatchString(unit) && !strings.HasPrefix(unit, "-") {
		args = append(args, "-u", unit)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "journalctl", args...).Output()
	if err != nil {
		return []string{"journalctl unavailable: " + err.Error()}
	}
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return []string{}
	}
	return strings.Split(trimmed, "\n")
}
