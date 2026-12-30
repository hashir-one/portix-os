//go:build !linux

package netos

import (
	"net"
	"syscall"
)

func bindPacketConnToDevice(_ syscall.RawConn, _ string) error {
	return nil
}

func listenDHCPPacketConn(_ string) (net.PacketConn, error) {
	return net.ListenPacket("udp4", "0.0.0.0:68")
}
