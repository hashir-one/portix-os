package netos

import (
	"fmt"
	"net"
	"os/exec"
	"strings"
)

func activeNMConnection(iface string) string {
	out, err := exec.Command("nmcli", "-t", "-f", "UUID,DEVICE", "connection", "show", "--active").Output()
	if err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			p := splitEscapedColon(strings.TrimSpace(ln))
			if len(p) >= 2 && p[1] == iface && p[0] != "" {
				return p[0]
			}
		}
	}
	out, err = exec.Command("nmcli", "-t", "-f", "UUID,TYPE,DEVICE", "connection", "show").Output()
	if err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			p := splitEscapedColon(strings.TrimSpace(ln))
			if len(p) >= 3 && p[2] == iface && p[0] != "" {
				return p[0]
			}
		}
	}
	return ""
}

// PersistStaticIPviaNM configures manual IPv4 in NetworkManager so the server NEVER loses its static IP
// when the upstream modem's DHCP is turned off or NM restarts.
func PersistStaticIPviaNM(iface, cidr, gw string, dns []string, demo bool) error {
	if demo || !safeIFaceRe.MatchString(iface) || cidr == "" {
		return nil
	}
	if ip, _, err := net.ParseCIDR(cidr); err != nil || ip.To4() == nil {
		return fmt.Errorf("invalid static IPv4 CIDR %q", cidr)
	}
	con := activeNMConnection(iface)
	if con == "" {
		// Fallback ephemeral address if interface isn't managed by NM yet
		_ = exec.Command("ip", "addr", "replace", cidr, "dev", iface).Run()
		if gwIP := net.ParseIP(gw).To4(); gwIP != nil {
			_ = exec.Command("ip", "route", "replace", "default", "via", gwIP.String(), "dev", iface).Run()
		}
		return nil
	}
	args := []string{"connection", "modify", "--", con, "ipv4.method", "manual", "ipv4.addresses", cidr}
	if gwIP := net.ParseIP(gw).To4(); gwIP != nil {
		args = append(args, "ipv4.gateway", gwIP.String())
		var validDNS []string
		for _, d := range dns {
			if ip := net.ParseIP(strings.TrimSpace(d)).To4(); ip != nil {
				validDNS = append(validDNS, ip.String())
			}
		}
		if len(validDNS) == 0 {
			validDNS = []string{"1.1.1.1", "8.8.8.8"}
		}
		args = append(args, "ipv4.dns", strings.Join(validDNS, " "))
	} else {
		args = append(args, "ipv4.gateway", "", "ipv4.dns", "")
	}
	if out, err := exec.Command("nmcli", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("nmcli modify failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("nmcli", "connection", "up", "--", con).CombinedOutput(); err != nil {
		return fmt.Errorf("nmcli up failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// RestoreDHCPviaNM returns an interface to automatic DHCP cleanly when reverting to Host Only mode.
func RestoreDHCPviaNM(iface string, demo bool) error {
	if demo || !safeIFaceRe.MatchString(iface) {
		return nil
	}
	con := activeNMConnection(iface)
	if con == "" {
		return nil
	}
	args := []string{"connection", "modify", "--", con, "ipv4.method", "auto", "ipv4.addresses", "", "ipv4.gateway", "", "ipv4.dns", ""}
	if out, err := exec.Command("nmcli", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("nmcli dhcp modify failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("nmcli", "connection", "up", "--", con).CombinedOutput(); err != nil {
		return fmt.Errorf("nmcli dhcp up failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
