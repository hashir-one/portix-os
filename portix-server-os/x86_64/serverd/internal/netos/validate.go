package netos

import (
	"net"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var safeLeaseRe = regexp.MustCompile(`^[0-9]{1,6}[smhd]?$`)

// IsSafeIFace validates a Linux network interface name (no newlines, quotes, or shell chars).
func IsSafeIFace(name string) bool {
	return safeIFaceRe.MatchString(name)
}

// IsSafeDomain validates a lowercase DNS hostname/domain with no spaces, wildcards, or shell characters.
func IsSafeDomain(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" || len(d) > 128 || strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") || strings.Contains(d, "..") {
		return false
	}
	return safeDomainRe.MatchString(d)
}

// IsSafeLease validates a dnsmasq DHCP lease duration like "12h", "3600s", or "1d".
func IsSafeLease(lease string) bool {
	return safeLeaseRe.MatchString(strings.TrimSpace(lease))
}

// SanitizeSSID strips control characters (including CR/LF) and clamps to IEEE 802.11 32-byte limit.
func SanitizeSSID(ssid string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(ssid) {
		if unicode.IsControl(r) {
			continue
		}
		if b.Len()+len(string(r)) > 32 {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func isValidNonZeroMAC(s string) (net.HardwareAddr, bool) {
	hw, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil || len(hw) != 6 {
		return nil, false
	}
	allZero := true
	for _, by := range hw {
		if by != 0 {
			allZero = false
			break
		}
	}
	return hw, !allZero
}

func parseVLANID(spec string) (int, bool) {
	if !strings.HasPrefix(spec, "vlan:") {
		return 0, false
	}
	raw := strings.TrimPrefix(spec, "vlan:")
	id, err := strconv.Atoi(raw)
	if err != nil || id < 1 || id > 4094 {
		return 0, false
	}
	return id, true
}

func subnetFromCIDR(cidr, fallbackIP string) string {
	if cidr != "" {
		if ip, ipn, err := net.ParseCIDR(strings.TrimSpace(cidr)); err == nil && ip.To4() != nil {
			return ipn.String()
		}
	}
	if ip := net.ParseIP(strings.TrimSpace(fallbackIP)).To4(); ip != nil {
		return ip.Mask(net.CIDRMask(24, 32)).String() + "/24"
	}
	return ""
}
