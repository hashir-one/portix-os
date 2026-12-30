package netos

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net"
	"time"
)

var dhcpMagicCookie = []byte{99, 130, 83, 99}

// EncodeDHCPDiscover builds a minimal read-only RFC 2131 DHCPDISCOVER broadcast frame.
func EncodeDHCPDiscover(mac net.HardwareAddr, xid uint32) []byte {
	pkt := make([]byte, 300)
	pkt[0] = 1 // BOOTREQUEST
	pkt[1] = 1 // Ethernet
	pkt[2] = 6 // MAC length
	binary.BigEndian.PutUint32(pkt[4:8], xid)
	binary.BigEndian.PutUint16(pkt[10:12], 0x8000) // broadcast reply flag
	copy(pkt[28:34], mac)
	copy(pkt[236:240], dhcpMagicCookie)
	i := 240
	pkt[i], pkt[i+1], pkt[i+2] = 53, 1, 1
	i += 3
	pkt[i], pkt[i+1], pkt[i+2], pkt[i+3], pkt[i+4] = 55, 3, 1, 3, 6
	i += 5
	pkt[i] = 255
	return pkt
}

// ParseDHCPOffer checks if pkt is a DHCPOFFER matching xid and extracts Option 54 Server Identifier IP.
func ParseDHCPOffer(pkt []byte, wantXID uint32) (serverIP string, ok bool) {
	if len(pkt) < 244 || pkt[0] != 2 || pkt[1] != 1 || pkt[2] != 6 {
		return "", false
	}
	if binary.BigEndian.Uint32(pkt[4:8]) != wantXID {
		return "", false
	}
	for i := 0; i < 4; i++ {
		if pkt[236+i] != dhcpMagicCookie[i] {
			return "", false
		}
	}
	isOffer := false
	pos := 240
	for pos < len(pkt) {
		opt := pkt[pos]
		if opt == 255 {
			break
		}
		if opt == 0 {
			pos++
			continue
		}
		if pos+1 >= len(pkt) {
			break
		}
		olen := int(pkt[pos+1])
		if pos+2+olen > len(pkt) {
			break
		}
		val := pkt[pos+2 : pos+2+olen]
		if opt == 53 && olen == 1 && val[0] == 2 {
			isOffer = true
		}
		if opt == 54 && olen == 4 {
			serverIP = net.IPv4(val[0], val[1], val[2], val[3]).String()
		}
		pos += 2 + olen
	}
	if !isOffer {
		return "", false
	}
	if serverIP == "" {
		serverIP = net.IPv4(pkt[20], pkt[21], pkt[22], pkt[23]).String()
	}
	return serverIP, true
}

func probeDHCPBroadcast(iface string) DHCPProbeResult {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return DHCPProbeResult{IFace: iface, ProbeUnavailable: true, Detail: fmt.Sprintf("Interface %s not found.", iface)}
	}
	mac := ifc.HardwareAddr
	if len(mac) < 6 {
		mac = net.HardwareAddr{0x02, 0x50, 0x4f, 0x52, 0x54, 0x01}
	}
	var xidBuf [4]byte
	if _, rerr := rand.Read(xidBuf[:]); rerr != nil {
		return DHCPProbeResult{IFace: iface, ProbeUnavailable: true, Detail: "RNG error during DHCP probe."}
	}
	xid := binary.BigEndian.Uint32(xidBuf[:])
	pkt := EncodeDHCPDiscover(mac, xid)

	pc, err := listenDHCPPacketConn(iface)
	if err != nil {
		return DHCPProbeResult{
			IFace:            iface,
			Conflict:         false,
			ProbeUnavailable: true,
			Detail:           fmt.Sprintf("Probe unavailable on %s (UDP :68 busy: %v) — manually verify modem DHCP is OFF before enabling Single-NIC GW.", iface, err),
		}
	}
	defer pc.Close()
	deadline := time.Now().Add(2500 * time.Millisecond)
	_ = pc.SetDeadline(deadline)

	dst := &net.UDPAddr{IP: net.IPv4bcast, Port: 67}
	if _, err := pc.WriteTo(pkt, dst); err != nil {
		return DHCPProbeResult{
			IFace:            iface,
			Conflict:         false,
			ProbeUnavailable: true,
			Detail:           fmt.Sprintf("DHCP probe send failed on %s: %v", iface, err),
		}
	}
	localIPs := map[string]bool{}
	if addrs, aerr := ifc.Addrs(); aerr == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				localIPs[ipn.IP.To4().String()] = true
			}
		}
	}
	buf := make([]byte, 1500)
	for time.Now().Before(deadline) {
		n, addr, rerr := pc.ReadFrom(buf)
		if rerr != nil {
			if ne, ok := rerr.(net.Error); ok && ne.Timeout() {
				break
			}
			continue
		}
		if srvIP, ok := ParseDHCPOffer(buf[:n], xid); ok {
			if srvIP == "" || srvIP == "0.0.0.0" {
				if ua, ok2 := addr.(*net.UDPAddr); ok2 {
					srvIP = ua.IP.String()
				}
			}
			// Ignore PortixOS's own local dnsmasq if already running in gateway mode.
			if localIPs[srvIP] {
				continue
			}
			return DHCPProbeResult{
				IFace:    iface,
				Conflict: true,
				ServerIP: srvIP,
				Detail:   fmt.Sprintf("Conflict! Active DHCP server %s answered on %s — disable DHCP in your fiber modem before enabling Single-NIC GW.", srvIP, iface),
			}
		}
	}
	return DHCPProbeResult{
		IFace:    iface,
		Conflict: false,
		Detail:   fmt.Sprintf("No competing DHCP server answered on %s (2.5s broadcast scan).", iface),
	}
}
