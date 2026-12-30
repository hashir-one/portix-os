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
	binary.BigEndian.PutUint16(pkt[10:12], 0x8000) // broadcast reply flag so we catch it without owning IP
	copy(pkt[28:34], mac)
	copy(pkt[236:240], dhcpMagicCookie)
	i := 240
	// Option 53: DHCP Message Type = DISCOVER (1)
	pkt[i], pkt[i+1], pkt[i+2] = 53, 1, 1
	i += 3
	// Option 55: Parameter Request List (subnet, router, dns)
	pkt[i], pkt[i+1], pkt[i+2], pkt[i+3], pkt[i+4] = 55, 3, 1, 3, 6
	i += 5
	// Option 255: End
	pkt[i] = 255
	return pkt
}

// ParseDHCPOffer checks if pkt is a DHCPOFFER matching xid and extracts Option 54 Server Identifier IP.
func ParseDHCPOffer(pkt []byte, wantXID uint32) (serverIP string, ok bool) {
	if len(pkt) < 244 || pkt[0] != 2 { // BOOTREPLY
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
		if opt == 53 && olen == 1 && val[0] == 2 { // DHCPOFFER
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

// probeDHCPBroadcast performs a real read-only UDP DHCPDISCOVER probe with a 2.5s timeout.
func probeDHCPBroadcast(iface string) DHCPProbeResult {
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return DHCPProbeResult{IFace: iface, Detail: fmt.Sprintf("Interface %s not found.", iface)}
	}
	mac := ifc.HardwareAddr
	if len(mac) < 6 {
		mac = net.HardwareAddr{0x02, 0x50, 0x4f, 0x52, 0x54, 0x01}
	}
	var xidBuf [4]byte
	_, _ = rand.Read(xidBuf[:])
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
	_ = pc.SetDeadline(time.Now().Add(2500 * time.Millisecond))

	dst := &net.UDPAddr{IP: net.IPv4bcast, Port: 67}
	if _, err := pc.WriteTo(pkt, dst); err != nil {
		return DHCPProbeResult{IFace: iface, Detail: fmt.Sprintf("DHCP probe send failed on %s: %v", iface, err)}
	}
	buf := make([]byte, 1500)
	for {
		n, addr, rerr := pc.ReadFrom(buf)
		if rerr != nil {
			break
		}
		if srvIP, ok := ParseDHCPOffer(buf[:n], xid); ok {
			if srvIP == "" || srvIP == "0.0.0.0" {
				if ua, ok2 := addr.(*net.UDPAddr); ok2 {
					srvIP = ua.IP.String()
				}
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
