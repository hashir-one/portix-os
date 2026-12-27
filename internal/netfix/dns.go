package netfix

import (
	"context"
	"log"
	"net"
	"os"
	"time"
)

var fallbackDNSServers = []string{"1.1.1.1:53", "8.8.8.8:53"}

// EnsureAndroidTLSAndDNS configures Go's default DNS resolver and TLS cert path
// when running a static linux/arm64 binary directly on Android (outside proot).
func EnsureAndroidTLSAndDNS() {
	// Android keeps trusted root CAs under /system/etc/security/cacerts
	if os.Getenv("SSL_CERT_DIR") == "" && os.Getenv("SSL_CERT_FILE") == "" {
		if st, err := os.Stat("/system/etc/security/cacerts"); err == nil && st.IsDir() {
			_ = os.Setenv("SSL_CERT_DIR", "/system/etc/security/cacerts")
			log.Println("[netfix] SSL_CERT_DIR set to /system/etc/security/cacerts")
		}
	}

	// If /etc/resolv.conf is missing or empty, fall back to pure-Go DNS lookups
	if info, err := os.Stat("/etc/resolv.conf"); err != nil || info.Size() == 0 {
		net.DefaultResolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				d := net.Dialer{Timeout: 5 * time.Second}
				var lastErr error
				for _, srv := range fallbackDNSServers {
					conn, err := d.DialContext(ctx, "udp", srv)
					if err == nil {
						return conn, nil
					}
					lastErr = err
				}
				return nil, lastErr
			},
		}
		log.Println("[netfix] /etc/resolv.conf missing — using pure-Go DNS fallback (1.1.1.1 / 8.8.8.8)")
	}
}

// ChildEnv returns extra environment variables so child binaries like cloudflared
// find Android's CA certificates cleanly.
func ChildEnv() []string {
	var extra []string
	if dir := os.Getenv("SSL_CERT_DIR"); dir != "" {
		extra = append(extra, "SSL_CERT_DIR="+dir)
	} else if st, err := os.Stat("/system/etc/security/cacerts"); err == nil && st.IsDir() {
		extra = append(extra, "SSL_CERT_DIR=/system/etc/security/cacerts")
	}
	return extra
}
