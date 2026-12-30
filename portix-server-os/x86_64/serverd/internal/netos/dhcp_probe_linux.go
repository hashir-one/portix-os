//go:build linux

package netos

import (
	"context"
	"net"
	"syscall"
)

func listenDHCPPacketConn(iface string) (net.PacketConn, error) {
	lc := net.ListenConfig{
		Control: func(_, _ string, rc syscall.RawConn) error {
			var optErr error
			ctrlErr := rc.Control(func(fd uintptr) {
				if err := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); err != nil {
					optErr = err
					return
				}
				if err := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1); err != nil {
					optErr = err
					return
				}
				optErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, iface)
			})
			if ctrlErr != nil {
				return ctrlErr
			}
			return optErr
		},
	}
	return lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:68")
}
