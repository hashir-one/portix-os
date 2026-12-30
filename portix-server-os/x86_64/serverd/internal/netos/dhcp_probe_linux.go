//go:build linux

package netos

import (
	"context"
	"net"
	"syscall"
)

func bindPacketConnToDevice(raw syscall.RawConn, iface string) error {
	var bindErr error
	err := raw.Control(func(fd uintptr) {
		bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, iface)
	})
	if err != nil {
		return err
	}
	return bindErr
}

func listenDHCPPacketConn(iface string) (net.PacketConn, error) {
	lc := net.ListenConfig{
		Control: func(_, _ string, rc syscall.RawConn) error {
			var optErr error
			_ = rc.Control(func(fd uintptr) {
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
				optErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, iface)
			})
			return optErr
		},
	}
	return lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:68")
}
