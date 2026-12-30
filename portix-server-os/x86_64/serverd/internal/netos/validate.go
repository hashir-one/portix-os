package netos

import (
	"net"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	safeIFaceRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,14}$`)
	safeDomainRe = regexp.MustCompile(`^[a-z0-9.-]{1,253}$`)
	safeLeaseRe  = regexp.MustCompile(`^[1-9][0-9]{0,5}[smhd]?$`)
)

// IsSafeIFace validates a Linux network interface name (IFNAMSIZ <= 15, no leading '-', no '.'/'..').
func IsSafeIFace(name string) bool {
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return false
	}
	return safeIFaceRe.MatchString(name)
}

// IsSafeDomain validates a lowercase DNS hostname/domain with RFC label limits and no shell chars.
func IsSafeDomain(domain string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" || len(d) > 253 || strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") || strings.Contains(d, "..") {
		return false
	}
	if !safeDomainRe.MatchString(d) {
		return false
	}
	for _, lbl := range strings.Split(d, ".") {
		if len(lbl) == 0 || len(lbl) > 63 || strings.HasPrefix(lbl, "-") || strings.HasSuffix(lbl, "-") {
			return false
		}
	}
	return true
}

// IsSafeLease validates a dnsmasq DHCP lease duration like "12h", "3600s", or "1d" (non-zero).
func IsSafeLease(lease string) bool {
	s := strings.TrimSpace(lease)
	if s == "infinite" {
		return true
	}
	return safeLeaseRe.MatchString(s)
}

// ParseSafePortList validates a comma-separated list of ports or start-end ranges (1..65535, start<=end).
func ParseSafePortList(raw string) (string, bool) {
	clean := strings.ReplaceAll(strings.TrimSpace(raw), " ", "")
	if clean == "" {
		return "", false
	}
	parts := strings.Split(clean, ",")
	if len(parts) > 32 {
		return "", false
	}
	norm := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return "", false
		}
		if strings.Contains(p, "-") {
			bounds := strings.Split(p, "-")
			if len(bounds) != 2 || bounds[0] == "" || bounds[1] == "" {
				return "", false
			}
			a, err1 := strconv.Atoi(bounds[0])
			b, err2 := strconv.Atoi(bounds[1])
			if err1 != nil || err2 != nil || a < 1 || a > 65535 || b < 1 || b > 65535 || a > b {
				return "", false
			}
			norm = append(norm, strconv.Itoa(a)+"-"+strconv.Itoa(b))
		} else {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return "", false
			}
			norm = append(norm, strconv.Itoa(n))
		}
	}
	return strings.Join(norm, ", "), true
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

// isValidNonZeroMAC validates a unicast, non-zero, non-broadcast 6-byte Ethernet MAC.
func isValidNonZeroMAC(s string) (net.HardwareAddr, bool) {
	hw, err := net.ParseMAC(strings.TrimSpace(s))
	if err != nil || len(hw) != 6 {
		return nil, false
	}
	allZero, allFF := true, true
	for _, by := range hw {
		if by != 0 {
			allZero = false
		}
		if by != 0xff {
			allFF = false
		}
	}
	// Reject zero, broadcast, and multicast (I/G bit hw[0]&1 != 0)
	if allZero || allFF || (hw[0]&0x01) != 0 {
		return nil, false
	}
	return hw, true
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
