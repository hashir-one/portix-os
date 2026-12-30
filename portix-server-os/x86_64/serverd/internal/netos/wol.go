package netos

import (
	"fmt"
	"net"
)

// BuildWoLMagicPacket encodes the IEEE 802.3 Wake-on-LAN magic packet (6x 0xFF + 16x MAC).
func BuildWoLMagicPacket(macStr string) ([]byte, error) {
	mac, err := net.ParseMAC(macStr)
	if err != nil || len(mac) != 6 {
		return nil, fmt.Errorf("invalid MAC address: %q", macStr)
	}
	pkt := make([]byte, 102)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xff
	}
	for i := 0; i < 16; i++ {
		copy(pkt[6+i*6:], mac)
	}
	return pkt, nil
}

func directedBroadcasts() []net.IP {
	seen := map[string]bool{}
	var out []net.IP
	add := func(ip net.IP) {
		k := ip.String()
		if !seen[k] {
			seen[k] = true
			out = append(out, ip)
		}
	}
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, ifc := range ifaces {
			if (ifc.Flags&net.FlagUp) == 0 || (ifc.Flags&net.FlagLoopback) != 0 || isVirtualNIC(ifc.Name) {
				continue
			}
			addrs, aerr := ifc.Addrs()
			if aerr != nil {
				continue
			}
			for _, a := range addrs {
				ipn, ok := a.(*net.IPNet)
				if !ok || ipn.IP.To4() == nil || ipn.IP.IsLinkLocalUnicast() {
					continue
				}
				ip4 := ipn.IP.To4()
				bcast := make(net.IP, 4)
				for i := 0; i < 4; i++ {
					bcast[i] = ip4[i] | ^ipn.Mask[i]
				}
				add(bcast)
			}
		}
	}
	add(net.IPv4bcast)
	return out
}

// SendWakeOnLAN sends a WoL magic packet via every active subnet broadcast (multi-NIC safe) plus 255.255.255.255.
func SendWakeOnLAN(macStr string, demo bool) error {
	pkt, err := BuildWoLMagicPacket(macStr)
	if err != nil {
		return err
	}
	if demo {
		return nil
	}
	bcasts := directedBroadcasts()
	sentOK := false
	var lastErr error
	for _, bcast := range bcasts {
		for _, port := range []int{9, 7} {
			conn, derr := net.DialUDP("udp4", nil, &net.UDPAddr{IP: bcast, Port: port})
			if derr != nil {
				lastErr = derr
				continue
			}
			_, werr := conn.Write(pkt)
			_ = conn.Close()
			if werr != nil {
				lastErr = werr
				continue
			}
			if port == 9 {
				sentOK = true
			}
		}
	}
	if !sentOK && lastErr != nil {
		return lastErr
	}
	return nil
}
