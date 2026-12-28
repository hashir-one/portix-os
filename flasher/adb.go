package main

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// DeviceInfo describes the connected phone state across ADB, TWRP, and live PortixOS USB RNDIS.
type DeviceInfo struct {
	Found       bool   `json:"found"`
	Serial      string `json:"serial,omitempty"`
	State       string `json:"state"` // none | unauthorized | offline | android | recovery | sideload | portixos
	Model       string `json:"model,omitempty"`
	Device      string `json:"device,omitempty"`
	Bootloader  string `json:"bootloader,omitempty"`
	Supported   bool   `json:"supported"`
	BatteryPct  int    `json:"battery_pct"`
	DataMounted bool   `json:"data_mounted"`
	DataFreeMB  int64  `json:"data_free_mb"`
	PortixURL   string `json:"portix_url,omitempty"`
	Notes       string `json:"notes,omitempty"`
}

type rawADBDevice struct {
	Serial string
	State  string
	Model  string
	Device string
}

// ParseADBDevices parses `adb devices -l` output.
func ParseADBDevices(output string) []rawADBDevice {
	var devs []rawADBDevice
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		d := rawADBDevice{Serial: fields[0], State: fields[1]}
		for _, tok := range fields[2:] {
			if strings.HasPrefix(tok, "model:") {
				d.Model = strings.TrimPrefix(tok, "model:")
			} else if strings.HasPrefix(tok, "device:") {
				d.Device = strings.TrimPrefix(tok, "device:")
			}
		}
		devs = append(devs, d)
	}
	return devs
}

// IsSupportedSMG570F strictly allows only Samsung Galaxy J5 Prime (SM-G570F / on5xelte).
func IsSupportedSMG570F(device, model, bootloader string) bool {
	combo := strings.ToLower(device + " " + model + " " + bootloader)
	if strings.TrimSpace(combo) == "" {
		return false
	}
	return strings.Contains(combo, "on5x") || strings.Contains(combo, "g570")
}

// FindADB locates adb on PATH or inside the flasher's local platform-tools directory.
func FindADB() string {
	exeName := "adb"
	if runtime.GOOS == "windows" {
		exeName = "adb.exe"
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	candidates := []string{
		filepath.Join("platform-tools", exeName),
		filepath.Join(flasherCacheDir(), "platform-tools", exeName),
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func flasherCacheDir() string {
	if runtime.GOOS == "windows" {
		if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
			return filepath.Join(lad, "portix-flasher")
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".cache", "portix-flasher")
	}
	return filepath.Join(os.TempDir(), "portix-flasher")
}

// DownloadPlatformTools fetches official Google Android platform-tools (adb) with zip-slip protection.
func DownloadPlatformTools(logFn func(string)) (string, error) {
	var url string
	switch runtime.GOOS {
	case "windows":
		url = "https://dl.google.com/android/repository/platform-tools-latest-windows.zip"
	case "darwin":
		url = "https://dl.google.com/android/repository/platform-tools-latest-darwin.zip"
	default:
		url = "https://dl.google.com/android/repository/platform-tools-latest-linux.zip"
	}
	cacheDir := flasherCacheDir()
	zipPath := filepath.Join(cacheDir, "platform-tools.zip")
	logFn("Downloading official Google platform-tools (ADB)...")
	if _, err := DownloadAndVerify(url, zipPath, "", nil); err != nil {
		return "", err
	}
	defer os.Remove(zipPath)

	logFn("Extracting platform-tools...")
	if err := extractZipSafe(zipPath, cacheDir); err != nil {
		return "", err
	}
	adb := FindADB()
	if adb == "" {
		return "", fmt.Errorf("platform-tools extracted but adb binary not found")
	}
	logFn("ADB ready at " + adb)
	return adb, nil
}

// extractZipSafe extracts zipPath into dst with strict zip-slip containment checks.
func extractZipSafe(zipPath, dst string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	cleanDst := filepath.Clean(dst) + string(os.PathSeparator)
	for _, f := range zr.File {
		target := filepath.Join(dst, filepath.Clean(f.Name))
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), cleanDst) && filepath.Clean(target) != filepath.Clean(dst) {
			return fmt.Errorf("unsafe zip path rejected: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		perm := f.Mode()
		if perm == 0 {
			perm = 0644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, 200<<20))
		_ = rc.Close()
		_ = out.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

func runADB(adb string, args ...string) (string, error) {
	cmd := exec.Command(adb, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// ProbeDevice inspects ADB devices and USB RNDIS (172.16.42.1:8443).
func ProbeDevice(adb string) DeviceInfo {
	// Check live PortixOS over USB RNDIS first (fast 1.5s check)
	if isPortixUSBAlive() {
		return DeviceInfo{
			Found:     true,
			State:     "portixos",
			Model:     "SM-G570F (PortixOS)",
			Device:    "on5xelte",
			Supported: true,
			PortixURL: "http://172.16.42.1:8443",
			Notes:     "PortixOS is already running over USB RNDIS (172.16.42.1).",
		}
	}
	if adb == "" {
		return DeviceInfo{Found: false, State: "none", Notes: "ADB not installed yet — click Download ADB or plug in a booted PortixOS phone."}
	}
	out, err := runADB(adb, "devices", "-l")
	if err != nil {
		return DeviceInfo{Found: false, State: "none", Notes: "ADB error: " + err.Error()}
	}
	devs := ParseADBDevices(out)
	if len(devs) == 0 {
		return DeviceInfo{Found: false, State: "none", Notes: "No ADB device detected."}
	}
	d := devs[0]
	info := DeviceInfo{
		Found:  true,
		Serial: d.Serial,
		Model:  d.Model,
		Device: d.Device,
	}
	switch d.State {
	case "unauthorized":
		info.State = "unauthorized"
		info.Notes = "Allow USB debugging on your phone screen, then refresh."
		return info
	case "offline":
		info.State = "offline"
		info.Notes = "Reconnect the USB cable or restart ADB."
		return info
	case "sideload":
		info.State = "sideload"
		info.Notes = "Device is in ADB Sideload mode — exit Sideload to use full TWRP backup & install."
		return info
	case "recovery":
		info.State = "recovery"
	default:
		info.State = "android"
	}

	info.Device, _ = runADB(adb, "-s", d.Serial, "shell", "getprop ro.product.device")
	info.Model, _ = runADB(adb, "-s", d.Serial, "shell", "getprop ro.product.model")
	info.Bootloader, _ = runADB(adb, "-s", d.Serial, "shell", "getprop ro.bootloader")
	info.Supported = IsSupportedSMG570F(info.Device, info.Model, info.Bootloader)

	batStr, _ := runADB(adb, "-s", d.Serial, "shell", "cat /sys/class/power_supply/battery/capacity 2>/dev/null || echo -1")
	if v, err := strconv.Atoi(strings.TrimSpace(batStr)); err == nil {
		info.BatteryPct = v
	}

	if info.State == "recovery" {
		mounts, _ := runADB(adb, "-s", d.Serial, "shell", "grep ' /data ' /proc/mounts 2>/dev/null || true")
		info.DataMounted = strings.Contains(mounts, " /data ")
		if !info.DataMounted {
			_, _ = runADB(adb, "-s", d.Serial, "shell", "mount /data 2>/dev/null || true")
			mounts, _ = runADB(adb, "-s", d.Serial, "shell", "grep ' /data ' /proc/mounts 2>/dev/null || true")
			info.DataMounted = strings.Contains(mounts, " /data ")
		}
		if info.DataMounted {
			dfOut, _ := runADB(adb, "-s", d.Serial, "shell", "df -k /data 2>/dev/null | tail -n1")
			fields := strings.Fields(dfOut)
			if len(fields) >= 4 {
				if kb, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
					info.DataFreeMB = kb / 1024
				}
			}
		} else {
			info.Notes = "/data could not be mounted (likely encrypted). In TWRP run Wipe → Format Data → yes, then refresh."
		}
	}
	if !info.Supported {
		info.Notes = fmt.Sprintf("Unsupported device (%s / %s). PortixOS only supports SM-G570F (on5xelte).", info.Device, info.Model)
	}
	return info
}

func isPortixUSBAlive() bool {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get("http://172.16.42.1:8443/login")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// BackupPartitions dumps EFS, BOOT, and RECOVERY from TWRP to outDir with SHA256SUMS.txt.
func BackupPartitions(adb, serial, outDir string, logFn func(string)) error {
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return err
	}
	parts := []struct {
		name string
		dev  string
	}{
		{"efs.img", "/dev/block/mmcblk0p3"},
		{"boot.img", "/dev/block/mmcblk0p10"},
		{"recovery.img", "/dev/block/mmcblk0p11"},
	}
	var sumLines []string
	for _, p := range parts {
		remote := "/tmp/portix-bk-" + p.name
		local := filepath.Join(outDir, p.name)
		logFn(fmt.Sprintf("Backing up %s (%s)...", p.name, p.dev))
		if out, err := runADB(adb, "-s", serial, "shell", fmt.Sprintf("dd if=%s of=%s bs=1048576 2>&1 && sync", p.dev, remote)); err != nil {
			return fmt.Errorf("backup %s failed: %s (%w)", p.name, out, err)
		}
		if out, err := runADB(adb, "-s", serial, "pull", remote, local); err != nil {
			_, _ = runADB(adb, "-s", serial, "shell", "rm -f "+remote)
			return fmt.Errorf("pull %s failed: %s (%w)", p.name, out, err)
		}
		_, _ = runADB(adb, "-s", serial, "shell", "rm -f "+remote)
		got, _, err := VerifyFileSHA256(local, "")
		if err != nil {
			return err
		}
		sumLines = append(sumLines, fmt.Sprintf("%s  %s", got, p.name))
		logFn(fmt.Sprintf("Saved %s (sha256: %s…)", local, got[:12]))
	}
	return os.WriteFile(filepath.Join(outDir, "SHA256SUMS.txt"), []byte(strings.Join(sumLines, "\n")+"\n"), 0644)
}

// PushAndFlash verifies checksums locally & on-device before invoking `twrp install`.
func PushAndFlash(adb, serial, zipPath, expectedSHA string, autoReboot bool, logFn func(string), pctFn func(int, string)) error {
	info := ProbeDevice(adb)
	if !info.Found || info.State != "recovery" {
		return fmt.Errorf("phone must be connected in TWRP recovery mode")
	}
	if !info.Supported {
		return fmt.Errorf("refusing to flash unsupported device (%s / %s)", info.Device, info.Model)
	}
	if info.BatteryPct > 0 && info.BatteryPct < 30 {
		return fmt.Errorf("battery too low (%d%%) — charge to at least 50%% before flashing", info.BatteryPct)
	}
	if info.DataMounted && info.DataFreeMB > 0 && info.DataFreeMB < 1024 {
		return fmt.Errorf("insufficient free space on /data (%d MB; need >= 1024 MB)", info.DataFreeMB)
	}

	pctFn(40, "Verifying ZIP checksum on PC...")
	localSHA, ok, err := VerifyFileSHA256(zipPath, expectedSHA)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("local ZIP SHA-256 mismatch (expected %s, got %s)", expectedSHA, localSHA)
	}
	logFn("Local SHA-256 OK: " + localSHA)

	pctFn(55, "Pushing PortixOS ZIP to phone (/tmp/portixos.zip)...")
	logFn("Pushing ZIP to /tmp/portixos.zip (this may take 20-45s)...")
	if out, err := runADB(adb, "-s", serial, "push", zipPath, "/tmp/portixos.zip"); err != nil {
		return fmt.Errorf("adb push failed: %s (%w)", out, err)
	}
	logFn("Push complete.")

	pctFn(70, "Verifying ZIP checksum on phone...")
	remOut, err := runADB(adb, "-s", serial, "shell", "sha256sum /tmp/portixos.zip | awk '{print $1}'")
	if err != nil || strings.TrimSpace(remOut) == "" {
		logFn("WARNING: sha256sum unavailable on device; proceeding with verified push.")
	} else {
		remSHA := strings.TrimSpace(strings.ToLower(remOut))
		if remSHA != strings.ToLower(localSHA) {
			_, _ = runADB(adb, "-s", serial, "shell", "rm -f /tmp/portixos.zip")
			return fmt.Errorf("on-device SHA-256 mismatch (PC=%s, phone=%s) — bad USB cable?", localSHA, remSHA)
		}
		logFn("On-device SHA-256 verified OK.")
	}

	pctFn(80, "Flashing PortixOS via TWRP...")
	cmd := exec.Command(adb, "-s", serial, "shell", "twrp install /tmp/portixos.zip")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		ln := sc.Text()
		if strings.TrimSpace(ln) != "" {
			logFn("[TWRP] " + ln)
		}
	}
	if err := cmd.Wait(); err != nil {
		_, _ = runADB(adb, "-s", serial, "shell", "rm -f /tmp/portixos.zip")
		return fmt.Errorf("twrp install failed: %w", err)
	}
	_, _ = runADB(adb, "-s", serial, "shell", "rm -f /tmp/portixos.zip")

	if autoReboot {
		pctFn(92, "Rebooting phone into PortixOS...")
		logFn("Rebooting to System and polling http://172.16.42.1:8443/login...")
		_, _ = runADB(adb, "-s", serial, "reboot")
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			if isPortixUSBAlive() {
				pctFn(100, "PortixOS is online at http://172.16.42.1:8443 !")
				logFn("SUCCESS: PortixOS web panel responded on USB RNDIS (172.16.42.1:8443).")
				return nil
			}
			time.Sleep(2 * time.Second)
		}
		pctFn(100, "Flash complete! Waiting for USB RNDIS or Wi-Fi setup.")
		logFn("Flash succeeded. Check the phone screen to finish Wi-Fi setup (USB RNDIS may take a moment).")
	} else {
		pctFn(100, "Flash complete! Tap Reboot -> System in TWRP.")
	}
	return nil
}
