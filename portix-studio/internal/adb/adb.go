package adb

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

	"github.com/hashir-one/portix-os/portix-studio/internal/registry"
	"github.com/hashir-one/portix-os/portix-studio/internal/release"
)

// DeviceInfo describes connected phone state across ADB, TWRP, and live PortixOS USB RNDIS.
type DeviceInfo struct {
	Found            bool   `json:"found"`
	Serial           string `json:"serial,omitempty"`
	State            string `json:"state"` // none | unauthorized | offline | android | recovery | sideload | portixos
	Model            string `json:"model,omitempty"`
	Device           string `json:"device,omitempty"`
	Bootloader       string `json:"bootloader,omitempty"`
	AndroidVersion   string `json:"android_version,omitempty"`
	OEMUnlockAllowed string `json:"oem_unlock_allowed,omitempty"` // "1" | "0" | ""
	Supported        bool   `json:"supported"`
	BatteryPct       int    `json:"battery_pct"`
	DataMounted      bool   `json:"data_mounted"`
	DataEncrypted    bool   `json:"data_encrypted"`
	DataFreeMB       int64  `json:"data_free_mb"`
	PortixURL        string `json:"portix_url,omitempty"`
	Notes            string `json:"notes,omitempty"`
}

// RawADBDevice represents one line of `adb devices -l`.
type RawADBDevice struct {
	Serial string
	State  string
	Model  string
	Device string
}

// ParseADBDevices parses `adb devices -l` output.
func ParseADBDevices(output string) []RawADBDevice {
	var devs []RawADBDevice
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		d := RawADBDevice{Serial: fields[0], State: fields[1]}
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

// ParseDataMountState classifies TWRP `/proc/mounts` + `mount /data` error text.
func ParseDataMountState(mountsOut, mountErr string) (mounted bool, encrypted bool) {
	if strings.Contains(mountsOut, " /data ") {
		return true, false
	}
	low := strings.ToLower(mountErr)
	if strings.Contains(low, "invalid argument") ||
		strings.Contains(low, "bad superblock") ||
		strings.Contains(low, "wrong fs type") ||
		strings.Contains(low, "encrypt") ||
		strings.Contains(low, "failed") {
		return false, true
	}
	return false, false
}

// FindADB locates adb on PATH, inside PortixStudio cache, or legacy portix-flasher cache.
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
		filepath.Join(registry.DataDir(), "platform-tools", exeName),
	}
	if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
		candidates = append(candidates,
			filepath.Join(lad, "portix-flasher", "platform-tools", exeName),
			filepath.Join(lad, "Android", "Sdk", "platform-tools", exeName),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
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
	cacheDir := registry.DataDir()
	zipPath := filepath.Join(cacheDir, "platform-tools.zip")
	if logFn != nil {
		logFn("Downloading official Google platform-tools (ADB)...")
	}
	if _, err := release.DownloadAndVerify(url, "", zipPath, "", nil); err != nil {
		return "", err
	}
	defer os.Remove(zipPath)
	if logFn != nil {
		logFn("Extracting platform-tools...")
	}
	if err := ExtractZipSafe(zipPath, cacheDir); err != nil {
		return "", err
	}
	adbPath := FindADB()
	if adbPath == "" {
		return "", fmt.Errorf("platform-tools extracted but adb binary not found")
	}
	if logFn != nil {
		logFn("ADB ready at " + adbPath)
	}
	return adbPath, nil
}

// ExtractZipSafe extracts zipPath into dst with strict zip-slip containment checks.
func ExtractZipSafe(zipPath, dst string) error {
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
		_, copyErr := io.Copy(out, io.LimitReader(rc, 250<<20))
		_ = rc.Close()
		_ = out.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

// Run executes adb with hidden console flags handled by OS-specific helper.
func Run(adbPath string, args ...string) (string, error) {
	cmd := exec.Command(adbPath, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// IsPortixUSBAlive probes the live PortixOS rescue web panel over USB RNDIS.
func IsPortixUSBAlive(rescueURL string) bool {
	if rescueURL == "" {
		rescueURL = "http://172.16.42.1:8443"
	}
	client := &http.Client{Timeout: 1200 * time.Millisecond}
	resp, err := client.Get(strings.TrimRight(rescueURL, "/") + "/login")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// ProbeDevice inspects ADB devices and USB RNDIS against the selected DeviceProfile.
func ProbeDevice(adbPath string, profile registry.DeviceProfile) DeviceInfo {
	rescueURL := profile.RescueURL
	if rescueURL == "" {
		rescueURL = "http://172.16.42.1:8443"
	}
	if IsPortixUSBAlive(rescueURL) {
		return DeviceInfo{
			Found:     true,
			State:     "portixos",
			Model:     profile.Name + " (PortixOS)",
			Device:    profile.ID,
			Supported: true,
			PortixURL: rescueURL,
			Notes:     "PortixOS is online over USB RNDIS (" + rescueURL + ").",
		}
	}
	if adbPath == "" {
		return DeviceInfo{Found: false, State: "none", Notes: "ADB not installed yet — click Download ADB."}
	}
	out, err := Run(adbPath, "devices", "-l")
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
		info.Notes = "Reconnect USB cable or switch to a USB 2.0 port."
		return info
	case "sideload":
		info.State = "sideload"
		info.Notes = "Device is in ADB Sideload mode — exit Sideload for full TWRP backup & install."
		return info
	case "recovery":
		info.State = "recovery"
	default:
		info.State = "android"
	}

	info.Device, _ = Run(adbPath, "-s", d.Serial, "shell", "getprop ro.product.device")
	info.Model, _ = Run(adbPath, "-s", d.Serial, "shell", "getprop ro.product.model")
	info.Bootloader, _ = Run(adbPath, "-s", d.Serial, "shell", "getprop ro.bootloader")
	info.AndroidVersion, _ = Run(adbPath, "-s", d.Serial, "shell", "getprop ro.build.version.release")
	info.OEMUnlockAllowed, _ = Run(adbPath, "-s", d.Serial, "shell", "getprop sys.oem_unlock_allowed")
	info.Supported = profile.MatchesHardware(info.Device, info.Model, info.Bootloader)

	batStr, _ := Run(adbPath, "-s", d.Serial, "shell", "cat /sys/class/power_supply/battery/capacity 2>/dev/null || echo -1")
	if v, err := strconv.Atoi(strings.TrimSpace(batStr)); err == nil {
		info.BatteryPct = v
	}

	if info.State == "recovery" {
		mounts, _ := Run(adbPath, "-s", d.Serial, "shell", "grep ' /data ' /proc/mounts 2>/dev/null || true")
		var mountErr string
		if !strings.Contains(mounts, " /data ") {
			mountErr, _ = Run(adbPath, "-s", d.Serial, "shell", "mount /data 2>&1 || true")
			mounts, _ = Run(adbPath, "-s", d.Serial, "shell", "grep ' /data ' /proc/mounts 2>/dev/null || true")
		}
		info.DataMounted, info.DataEncrypted = ParseDataMountState(mounts, mountErr)
		if info.DataMounted {
			dfOut, _ := Run(adbPath, "-s", d.Serial, "shell", "df -k /data 2>/dev/null | tail -n1")
			fields := strings.Fields(dfOut)
			if len(fields) >= 4 {
				if kb, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
					info.DataFreeMB = kb / 1024
				}
			}
		} else if info.DataEncrypted {
			info.Notes = "/data is encrypted (normal on clean stock Oreo). After EFS backup, tap Wipe → Format Data → yes in TWRP."
		} else {
			info.Notes = "/data could not be mounted yet. Check TWRP Mount screen."
		}
	}

	if !info.Supported {
		info.Notes = fmt.Sprintf("BLOCKED: Unsupported device (%s / %s). Expected %s.", info.Device, info.Model, profile.Name)
	}
	return info
}

// RebootToRecovery reboots an ADB-connected phone to recovery mode.
func RebootToRecovery(adbPath, serial string) error {
	_, err := Run(adbPath, "-s", serial, "reboot", "recovery")
	return err
}

// BackupPartitions dumps EFS, BOOT, and RECOVERY from TWRP into outDir with SHA256SUMS.txt.
func BackupPartitions(adbPath, serial, outDir string, profile registry.DeviceProfile, logFn func(string)) error {
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return err
	}
	efsDev := profile.Partitions.EFS
	if efsDev == "" {
		efsDev = "/dev/block/mmcblk0p3"
	}
	bootDev := profile.Partitions.Boot
	if bootDev == "" {
		bootDev = "/dev/block/mmcblk0p10"
	}
	recDev := profile.Partitions.Recovery
	if recDev == "" {
		recDev = "/dev/block/mmcblk0p11"
	}
	parts := []struct {
		name string
		dev  string
	}{
		{"efs.img", efsDev},
		{"boot.img", bootDev},
		{"recovery.img", recDev},
	}
	var sumLines []string
	for _, p := range parts {
		remote := "/tmp/portix-bk-" + p.name
		local := filepath.Join(outDir, p.name)
		if logFn != nil {
			logFn(fmt.Sprintf("Backing up %s (%s)...", p.name, p.dev))
		}
		if out, err := Run(adbPath, "-s", serial, "shell", fmt.Sprintf("dd if=%s of=%s bs=1048576 2>&1 && sync", p.dev, remote)); err != nil {
			return fmt.Errorf("backup %s failed: %s (%w)", p.name, out, err)
		}
		if out, err := Run(adbPath, "-s", serial, "pull", remote, local); err != nil {
			_, _ = Run(adbPath, "-s", serial, "shell", "rm -f "+remote)
			return fmt.Errorf("pull %s failed: %s (%w)", p.name, out, err)
		}
		_, _ = Run(adbPath, "-s", serial, "shell", "rm -f "+remote)
		got, _, err := release.VerifyFileSHA256(local, "")
		if err != nil {
			return err
		}
		sumLines = append(sumLines, fmt.Sprintf("%s  %s", got, p.name))
		if logFn != nil {
			logFn(fmt.Sprintf("Saved %s (sha256: %s…)", p.name, got[:12]))
		}
	}
	return os.WriteFile(filepath.Join(outDir, "SHA256SUMS.txt"), []byte(strings.Join(sumLines, "\n")+"\n"), 0644)
}

// PushAndFlash runs safety checks, double SHA-256 verification, and `twrp install`.
func PushAndFlash(adbPath, serial, zipPath, expectedSHA string, profile registry.DeviceProfile, autoReboot bool, logFn func(string), pctFn func(int, string)) error {
	info := ProbeDevice(adbPath, profile)
	if !info.Found || info.State != "recovery" {
		return fmt.Errorf("phone must be connected in TWRP recovery mode")
	}
	if !info.Supported {
		return fmt.Errorf("refusing to flash unsupported device (%s / %s)", info.Device, info.Model)
	}
	minBat := profile.MinBatteryPct
	if minBat == 0 {
		minBat = 30
	}
	if info.BatteryPct > 0 && info.BatteryPct < 30 {
		return fmt.Errorf("battery too low (%d%%) — charge to at least %d%% before flashing", info.BatteryPct, minBat)
	}
	minData := profile.MinDataMB
	if minData == 0 {
		minData = 1024
	}
	if info.DataMounted && info.DataFreeMB > 0 && info.DataFreeMB < minData {
		return fmt.Errorf("insufficient free space on /data (%d MB; need >= %d MB)", info.DataFreeMB, minData)
	}

	pctFn(38, "Verifying ZIP checksum on PC...")
	localSHA, ok, err := release.VerifyFileSHA256(zipPath, expectedSHA)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("local ZIP SHA-256 mismatch (expected %s, got %s)", expectedSHA, localSHA)
	}
	if logFn != nil {
		logFn("PC SHA-256 verified: " + localSHA)
	}

	pctFn(52, "Pushing PortixOS ZIP to /tmp/portixos.zip...")
	if out, err := Run(adbPath, "-s", serial, "push", zipPath, "/tmp/portixos.zip"); err != nil {
		return fmt.Errorf("adb push failed: %s (%w)", out, err)
	}

	pctFn(68, "Verifying SHA-256 inside TWRP recovery...")
	remOut, err := Run(adbPath, "-s", serial, "shell", "sha256sum /tmp/portixos.zip | awk '{print $1}'")
	if err == nil && strings.TrimSpace(remOut) != "" {
		remSHA := strings.TrimSpace(strings.ToLower(remOut))
		if remSHA != strings.ToLower(localSHA) {
			_, _ = Run(adbPath, "-s", serial, "shell", "rm -f /tmp/portixos.zip")
			return fmt.Errorf("on-device SHA-256 mismatch (PC=%s, phone=%s) — bad USB cable?", localSHA, remSHA)
		}
		if logFn != nil {
			logFn("On-device SHA-256 verified OK.")
		}
	}

	pctFn(78, "Installing PortixOS via TWRP...")
	cmd := exec.Command(adbPath, "-s", serial, "shell", "twrp install /tmp/portixos.zip")
	hideWindow(cmd)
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
		if strings.TrimSpace(ln) != "" && logFn != nil {
			logFn("[TWRP] " + ln)
		}
	}
	if err := cmd.Wait(); err != nil {
		_, _ = Run(adbPath, "-s", serial, "shell", "rm -f /tmp/portixos.zip")
		return fmt.Errorf("twrp install failed: %w", err)
	}
	_, _ = Run(adbPath, "-s", serial, "shell", "rm -f /tmp/portixos.zip")

	if autoReboot {
		pctFn(92, "Rebooting into PortixOS...")
		_, _ = Run(adbPath, "-s", serial, "reboot")
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			if IsPortixUSBAlive(profile.RescueURL) {
				pctFn(100, "PortixOS is online at "+profile.RescueURL)
				if logFn != nil {
					logFn("SUCCESS: PortixOS responded on USB RNDIS (" + profile.RescueURL + ").")
				}
				return nil
			}
			time.Sleep(2 * time.Second)
		}
		pctFn(100, "Flash complete! Check phone screen to finish setup.")
	} else {
		pctFn(100, "Flash complete! Tap Reboot → System in TWRP.")
	}
	return nil
}
