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

// SendWakeOnLAN broadcasts a WoL magic packet on UDP port 9 (and 7 as fallback).
func SendWakeOnLAN(macStr string, demo bool) error {
	pkt, err := BuildWoLMagicPacket(macStr)
	if err != nil {
		return err
	}
	if demo {
		return nil
	}
	for _, port := range []int{9, 7} {
		conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4bcast, Port: port})
		if err != nil {
			return err
		}
		_, werr := conn.Write(pkt)
		_ = conn.Close()
		if werr != nil && port == 9 {
			return werr
		}
	}
	return nil
}
