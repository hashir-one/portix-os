package androidlab

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEncodeAndroidRSAPublicKeyFormat(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	out, err := encodeAndroidRSAPublicKey(&priv.PublicKey, "portix@android")
	if err != nil {
		t.Fatal(err)
	}
	if out[len(out)-1] != 0 {
		t.Fatalf("expected trailing NUL byte")
	}
	parts := strings.Split(string(out[:len(out)-1]), " ")
	if len(parts) != 2 || parts[1] != "portix@android" {
		t.Fatalf("unexpected label format: %q", string(out))
	}
	raw, err := base64.StdEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 524 {
		t.Fatalf("expected 524 bytes RSAPublicKey struct, got %d", len(raw))
	}
	if words := binary.LittleEndian.Uint32(raw[0:4]); words != 64 {
		t.Fatalf("expected 64 modulus words, got %d", words)
	}
	if exp := binary.LittleEndian.Uint32(raw[520:524]); exp != uint32(priv.E) {
		t.Fatalf("expected exponent %d, got %d", priv.E, exp)
	}
}

func startFakeADBD(t *testing.T, trustKey bool, gotPush *[]byte) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				pkt, err := readADBPacket(c)
				if err != nil || pkt.cmd != adbCmdCNXN {
					return
				}
				_ = writeADBPacket(c, adbCmdAUTH, adbAuthToken, 0, []byte("01234567890123456789"))
				pkt, err = readADBPacket(c)
				if err != nil || pkt.cmd != adbCmdAUTH || pkt.arg0 != adbAuthSignature {
					return
				}
				if !trustKey {
					// Request public key
					_ = writeADBPacket(c, adbCmdAUTH, adbAuthToken, 0, []byte("01234567890123456789"))
					pkt, err = readADBPacket(c)
					if err != nil || pkt.cmd != adbCmdAUTH || pkt.arg0 != adbAuthRSAPublicKey {
						return
					}
					// Simulate user tapping Allow after receiving pubkey
				}
				_ = writeADBPacket(c, adbCmdCNXN, adbProtoVersion, 64*1024, []byte("device::ro.product.name=test\x00"))
				for {
					p, err := readADBPacket(c)
					if err != nil {
						return
					}
					if p.cmd != adbCmdOPEN {
						continue
					}
					local := uint32(99)
					remote := p.arg0
					svc := strings.TrimRight(string(p.data), "\x00")
					_ = writeADBPacket(c, adbCmdOKAY, local, remote, nil)
					switch {
					case strings.HasPrefix(svc, "shell:pm list packages"):
						_ = writeADBPacket(c, adbCmdWRTE, local, remote, []byte("package:com.example.b\npackage:com.example.a\n"))
						_, _ = readADBPacket(c) // OKAY
						_ = writeADBPacket(c, adbCmdCLSE, local, remote, nil)
					case svc == "exec:screencap -p":
						_ = writeADBPacket(c, adbCmdWRTE, local, remote, []byte("\x89PNG\r\n\x1a\n"))
						_, _ = readADBPacket(c) // OKAY
						_ = writeADBPacket(c, adbCmdCLSE, local, remote, nil)
					case svc == "sync:":
						var stream bytes.Buffer
						for {
							sp, err := readADBPacket(c)
							if err != nil {
								return
							}
							if sp.cmd == adbCmdWRTE {
								stream.Write(sp.data)
								_ = writeADBPacket(c, adbCmdOKAY, local, remote, nil)
								if bytes.Contains(sp.data, []byte("DONE")) {
									break
								}
							}
						}
						if gotPush != nil {
							*gotPush = stream.Bytes()
						}
						_ = writeADBPacket(c, adbCmdWRTE, local, remote, []byte("OKAY\x00\x00\x00\x00"))
						_, _ = readADBPacket(c) // OKAY
						_ = writeADBPacket(c, adbCmdCLSE, local, remote, nil)
					default:
						_ = writeADBPacket(c, adbCmdWRTE, local, remote, []byte("Success\n"))
						_, _ = readADBPacket(c) // OKAY
						_ = writeADBPacket(c, adbCmdCLSE, local, remote, nil)
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestNativeADBUnauthorizedProbeDoesNotPrompt(t *testing.T) {
	addr, stop := startFakeADBD(t, false, nil)
	defer stop()
	keyDir := t.TempDir()

	_, err := dialNativeADB(addr, keyDir, false, 0)
	if !errors.Is(err, ErrADBUnauthorized) {
		t.Fatalf("expected ErrADBUnauthorized when prompt disabled, got %v", err)
	}
}

func TestNativeADBAuthorizeListScreenshotAndPush(t *testing.T) {
	var pushed []byte
	addr, stop := startFakeADBD(t, false, &pushed)
	defer stop()
	keyDir := t.TempDir()

	c, err := dialNativeADB(addr, keyDir, true, 5*time.Second)
	if err != nil {
		t.Fatalf("dialNativeADB authorize failed: %v", err)
	}
	defer c.Close()

	pkgsRaw, err := c.execService("shell:pm list packages -3", 5*time.Second)
	if err != nil || !strings.Contains(string(pkgsRaw), "com.example.a") {
		t.Fatalf("list packages failed: %q err=%v", string(pkgsRaw), err)
	}
	png, err := c.execService("exec:screencap -p", 5*time.Second)
	if err != nil || !bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("screenshot failed: %x err=%v", png, err)
	}
	apkPath := filepath.Join(t.TempDir(), "test.apk")
	if err := os.WriteFile(apkPath, []byte("PK\x03\x04dummy-apk-data"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := c.pushFile(apkPath, "/data/local/tmp/portix-upload.apk", 0644, 5*time.Second); err != nil {
		t.Fatalf("pushFile failed: %v", err)
	}
	if !bytes.Contains(pushed, []byte("dummy-apk-data")) {
		t.Fatalf("expected uploaded APK bytes in sync stream")
	}
}
