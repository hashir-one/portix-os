package androidlab

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var pkgNameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z0-9_]+)+$`)

// ADBClient wraps strictly loopback-only ADB operations (127.0.0.1:5555) for the remote test lab.
// Uses the external `adb` binary if installed on PATH; otherwise uses Portix's built-in pure-Go ADB TCP client.
type ADBClient struct {
	Addr   string
	KeyDir string
}

// NewADBClient enforces a loopback-only target so Portix never proxies arbitrary network ADB hosts.
func NewADBClient(addr string) *ADBClient {
	return NewADBClientWithKeys(addr, "")
}

// NewADBClientWithKeys sets the directory used to persist Portix's 2048-bit ADB RSA keypair.
func NewADBClientWithKeys(addr, keyDir string) *ADBClient {
	if strings.TrimSpace(addr) == "" {
		addr = "127.0.0.1:5555"
	}
	if strings.TrimSpace(keyDir) == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			keyDir = filepath.Join(home, ".android")
		} else {
			keyDir = filepath.Join(os.TempDir(), "portix-adb")
		}
	}
	return &ADBClient{Addr: addr, KeyDir: keyDir}
}

func (a *ADBClient) validateLoopback() error {
	host, _, err := net.SplitHostPort(a.Addr)
	if err != nil {
		return fmt.Errorf("invalid ADB address %q: %w", a.Addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("refusing non-loopback ADB address %q (security policy)", a.Addr)
	}
	return nil
}

// PortOpen reports whether loopback ADB TCP (127.0.0.1:5555) is accepting connections.
func (a *ADBClient) PortOpen() bool {
	if err := a.validateLoopback(); err != nil {
		return false
	}
	conn, err := net.DialTimeout("tcp", a.Addr, 1*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// BinaryPresent reports whether an external adb CLI binary is available on PATH.
func (a *ADBClient) BinaryPresent() bool {
	_, err := exec.LookPath("adb")
	return err == nil
}

// State probes loopback ADB without popping an authorization prompt on the phone screen.
// Returns: "connected", "unauthorized", or "offline".
func (a *ADBClient) State() string {
	if err := a.validateLoopback(); err != nil {
		return "offline"
	}
	if !a.PortOpen() {
		return "offline"
	}
	if a.BinaryPresent() {
		return "connected"
	}
	c, err := dialNativeADB(a.Addr, a.KeyDir, false, 0)
	if err == nil {
		_ = c.Close()
		return "connected"
	}
	if errors.Is(err, ErrADBUnauthorized) {
		return "unauthorized"
	}
	return "offline"
}

func (a *ADBClient) Available() bool {
	return a.State() == "connected"
}

// Authorize connects interactively and sends Portix's RSA public key so HarmonyOS/Android displays
// the "Allow USB debugging?" prompt once on the phone screen.
func (a *ADBClient) Authorize() error {
	if err := a.validateLoopback(); err != nil {
		return err
	}
	if a.BinaryPresent() {
		return a.connectCLI()
	}
	c, err := dialNativeADB(a.Addr, a.KeyDir, true, 30*time.Second)
	if err != nil {
		return err
	}
	_ = c.Close()
	return nil
}

func (a *ADBClient) dialNative() (*nativeADBConn, error) {
	if err := a.validateLoopback(); err != nil {
		return nil, err
	}
	return dialNativeADB(a.Addr, a.KeyDir, true, 20*time.Second)
}

func (a *ADBClient) connectCLI() error {
	if err := a.validateLoopback(); err != nil {
		return err
	}
	out, err := exec.Command("adb", "connect", a.Addr).CombinedOutput()
	if err != nil {
		return fmt.Errorf("adb connect failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func (a *ADBClient) ListUserApps() ([]string, error) {
	var out []byte
	var err error
	if a.BinaryPresent() {
		if err := a.connectCLI(); err != nil {
			return nil, err
		}
		out, err = exec.Command("adb", "-s", a.Addr, "shell", "pm", "list", "packages", "-3").Output()
	} else {
		c, derr := a.dialNative()
		if derr != nil {
			return nil, derr
		}
		defer c.Close()
		out, err = c.execService("shell:pm list packages -3", 15*time.Second)
	}
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package:") {
			pkgs = append(pkgs, strings.TrimPrefix(line, "package:"))
		}
	}
	sort.Strings(pkgs)
	return pkgs, nil
}

func (a *ADBClient) InstallAPK(apkPath string) (string, error) {
	if a.BinaryPresent() {
		if err := a.connectCLI(); err != nil {
			return "", err
		}
		out, err := exec.Command("adb", "-s", a.Addr, "install", "-r", apkPath).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	c, err := a.dialNative()
	if err != nil {
		return "", err
	}
	defer c.Close()
	const remoteTmp = "/data/local/tmp/portix-upload.apk"
	if err := c.pushFile(apkPath, remoteTmp, 0644, 5*time.Minute); err != nil {
		return "", err
	}
	defer func() {
		_, _ = c.execService("shell:rm -f "+remoteTmp, 10*time.Second)
	}()
	out, err := c.execService("shell:pm install -r "+remoteTmp, 3*time.Minute)
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, err
	}
	if !strings.Contains(strings.ToLower(text), "success") {
		return text, fmt.Errorf("pm install failed: %s", text)
	}
	return text, nil
}

func (a *ADBClient) LaunchApp(pkg string) error {
	if !pkgNameRe.MatchString(pkg) {
		return fmt.Errorf("invalid package name %q", pkg)
	}
	if a.BinaryPresent() {
		if err := a.connectCLI(); err != nil {
			return err
		}
		out, err := exec.Command("adb", "-s", a.Addr, "shell", "monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1").CombinedOutput()
		if err != nil {
			return fmt.Errorf("launch failed: %s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	c, err := a.dialNative()
	if err != nil {
		return err
	}
	defer c.Close()
	out, err := c.execService("shell:monkey -p "+pkg+" -c android.intent.category.LAUNCHER 1", 15*time.Second)
	if err != nil {
		return fmt.Errorf("launch failed: %s (%v)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (a *ADBClient) StopApp(pkg string) error {
	if !pkgNameRe.MatchString(pkg) {
		return fmt.Errorf("invalid package name %q", pkg)
	}
	if a.BinaryPresent() {
		if err := a.connectCLI(); err != nil {
			return err
		}
		out, err := exec.Command("adb", "-s", a.Addr, "shell", "am", "force-stop", pkg).CombinedOutput()
		if err != nil {
			return fmt.Errorf("stop failed: %s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	c, err := a.dialNative()
	if err != nil {
		return err
	}
	defer c.Close()
	out, err := c.execService("shell:am force-stop "+pkg, 15*time.Second)
	if err != nil {
		return fmt.Errorf("stop failed: %s (%v)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (a *ADBClient) UninstallApp(pkg string) error {
	if !pkgNameRe.MatchString(pkg) {
		return fmt.Errorf("invalid package name %q", pkg)
	}
	if a.BinaryPresent() {
		if err := a.connectCLI(); err != nil {
			return err
		}
		out, err := exec.Command("adb", "-s", a.Addr, "uninstall", pkg).CombinedOutput()
		if err != nil {
			return fmt.Errorf("uninstall failed: %s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	c, err := a.dialNative()
	if err != nil {
		return err
	}
	defer c.Close()
	out, err := c.execService("shell:pm uninstall "+pkg, 30*time.Second)
	text := strings.TrimSpace(string(out))
	if err != nil || !strings.Contains(strings.ToLower(text), "success") {
		return fmt.Errorf("uninstall failed: %s", text)
	}
	return nil
}

func (a *ADBClient) ScreenshotPNG() ([]byte, error) {
	if a.BinaryPresent() {
		if err := a.connectCLI(); err != nil {
			return nil, err
		}
		return exec.Command("adb", "-s", a.Addr, "exec-out", "screencap", "-p").Output()
	}
	c, err := a.dialNative()
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.execService("exec:screencap -p", 20*time.Second)
}
