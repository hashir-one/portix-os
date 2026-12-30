package netos

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"time"
)

func activeNMConnection(iface string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nmcli", "-t", "-f", "UUID,DEVICE", "connection", "show", "--active").Output()
	if err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			p := splitEscapedColon(strings.TrimSpace(ln))
			if len(p) >= 2 && p[1] == iface && p[0] != "" {
				return p[0]
			}
		}
	}
	out, err = exec.CommandContext(ctx, "nmcli", "-t", "-f", "UUID,TYPE,DEVICE,NAME", "connection", "show").Output()
	if err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			p := splitEscapedColon(strings.TrimSpace(ln))
			if len(p) >= 3 && p[2] == iface && p[0] != "" {
				return p[0]
			}
			if len(p) >= 1 && p[0] != "" && p[2] == "" {
				cctx, ccancel := context.WithTimeout(context.Background(), 2*time.Second)
				devOut, derr := exec.CommandContext(cctx, "nmcli", "-g", "connection.interface-name", "connection", "show", "--", p[0]).Output()
				ccancel()
				if derr == nil && strings.TrimSpace(string(devOut)) == iface {
					return p[0]
				}
			}
		}
	}
	return ""
}

func snapshotNMIPv4(con string) (method, addr, gw, dns string, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nmcli", "-g", "ipv4.method,ipv4.addresses,ipv4.gateway,ipv4.dns", "connection", "show", "--", con).Output()
	if err != nil {
		return "", "", "", "", false
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for len(lines) < 4 {
		lines = append(lines, "")
	}
	return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1]), strings.TrimSpace(lines[2]), strings.TrimSpace(lines[3]), true
}

// PersistStaticIPviaNM configures manual IPv4 in NetworkManager and rolls back the profile if activation fails.
func PersistStaticIPviaNM(iface, cidr, gw string, dns []string, demo bool) error {
	if demo || !IsSafeIFace(iface) || cidr == "" {
		return nil
	}
	if ip, _, err := net.ParseCIDR(cidr); err != nil || ip.To4() == nil {
		return fmt.Errorf("invalid static IPv4 CIDR %q", cidr)
	}
	con := activeNMConnection(iface)
	if con == "" {
		_ = exec.Command("ip", "addr", "flush", "dev", iface).Run()
		if out, err := exec.Command("ip", "addr", "replace", cidr, "dev", iface).CombinedOutput(); err != nil {
			return fmt.Errorf("ip addr replace failed: %s", strings.TrimSpace(string(out)))
		}
		if gwIP := net.ParseIP(gw).To4(); gwIP != nil {
			if out, err := exec.Command("ip", "route", "replace", "default", "via", gwIP.String(), "dev", iface).CombinedOutput(); err != nil {
				return fmt.Errorf("ip route replace failed: %s", strings.TrimSpace(string(out)))
			}
		}
		return nil
	}
	prevMethod, prevAddr, prevGW, prevDNS, hadSnap := snapshotNMIPv4(con)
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
	mctx, mcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer mcancel()
	if out, err := exec.CommandContext(mctx, "nmcli", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("nmcli modify failed: %s", strings.TrimSpace(string(out)))
	}
	uctx, ucancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer ucancel()
	if out, err := exec.CommandContext(uctx, "nmcli", "connection", "up", "--", con).CombinedOutput(); err != nil {
		if hadSnap {
			rctx, rcancel := context.WithTimeout(context.Background(), 6*time.Second)
			_ = exec.CommandContext(rctx, "nmcli", "connection", "modify", "--", con, "ipv4.method", prevMethod, "ipv4.addresses", prevAddr, "ipv4.gateway", prevGW, "ipv4.dns", prevDNS).Run()
			rcancel()
		}
		return fmt.Errorf("nmcli up failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// RestoreDHCPviaNM returns an interface to automatic DHCP cleanly when reverting to Host Only mode.
func RestoreDHCPviaNM(iface string, demo bool) error {
	if demo || !IsSafeIFace(iface) {
		return nil
	}
	con := activeNMConnection(iface)
	if con == "" {
		return nil
	}
	prevMethod, prevAddr, prevGW, prevDNS, hadSnap := snapshotNMIPv4(con)
	args := []string{"connection", "modify", "--", con, "ipv4.method", "auto", "ipv4.addresses", "", "ipv4.gateway", "", "ipv4.dns", ""}
	mctx, mcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer mcancel()
	if out, err := exec.CommandContext(mctx, "nmcli", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("nmcli dhcp modify failed: %s", strings.TrimSpace(string(out)))
	}
	uctx, ucancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer ucancel()
	if out, err := exec.CommandContext(uctx, "nmcli", "connection", "up", "--", con).CombinedOutput(); err != nil {
		// Keep auto-DHCP persisted only if it succeeded; otherwise report cleanly without locking the host out.
		if hadSnap && prevMethod == "manual" {
			_ = exec.Command("ip", "addr", "replace", prevAddr, "dev", iface).Run()
			_ = prevGW
			_ = prevDNS
		}
		return fmt.Errorf("nmcli dhcp up failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
