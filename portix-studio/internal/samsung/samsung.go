package samsung

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/hashir-one/portix-os/portix-studio/internal/adb"
	"github.com/hashir-one/portix-os/portix-studio/internal/registry"
	"github.com/hashir-one/portix-os/portix-studio/internal/release"
)

// Official MIT-licensed Heimdall 1.4.0 Windows portable release metadata (verified via winget).
const (
	HeimdallWinURL    = "https://bitbucket.org/benjamin_dobell/heimdall/downloads/heimdall-suite-1.4.0-win32.zip"
	HeimdallWinSHA256 = "5a117709470ca5b54b53142fee0b29708ab84174eee226fe90b1184a5787173a"
	DefaultSamsungVID = "04e8"
	DefaultOdinPID    = "685d"
)

// DownloadModeStatus describes a Samsung phone connected in Download Mode (Odin/Loke).
type DownloadModeStatus struct {
	Found         bool   `json:"found"`
	InstanceID    string `json:"instance_id,omitempty"`
	FriendlyName  string `json:"friendly_name,omitempty"`
	DriverService string `json:"driver_service,omitempty"` // WinUSB | dg_ssudbus | ssudmdm | ...
	DriverKind    string `json:"driver_kind"`              // none | winusb | samsung | other
	HeimdallReady bool   `json:"heimdall_ready"`
	HeimdallPath  string `json:"heimdall_path,omitempty"`
	Notes         string `json:"notes,omitempty"`
}

// ClassifyDriverService maps Windows PnP driver service names to high-level categories.
func ClassifyDriverService(service string) string {
	s := strings.ToLower(strings.TrimSpace(service))
	switch {
	case s == "":
		return "none"
	case strings.Contains(s, "winusb") || strings.Contains(s, "libusb"):
		return "winusb"
	case strings.Contains(s, "ssud") || strings.Contains(s, "samsung"):
		return "samsung"
	default:
		return "other"
	}
}

// ValidateBootImageMagic ensures a downloaded TWRP/boot image actually begins with "ANDROID!"
// rather than an HTML error page or truncated blob.
func ValidateBootImageMagic(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 8)
	if _, err := io.ReadFull(f, buf); err != nil {
		return fmt.Errorf("image too small or unreadable: %w", err)
	}
	if !bytes.Equal(buf, []byte("ANDROID!")) {
		return fmt.Errorf("invalid Android boot/recovery image header (got %q; expected ANDROID!)", string(buf))
	}
	return nil
}

// PackTWRPTar wraps a verified recovery.img into an Odin3-compatible `.tar` archive.
func PackTWRPTar(imgPath, tarPath string) error {
	if err := ValidateBootImageMagic(imgPath); err != nil {
		return err
	}
	data, err := os.ReadFile(imgPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(tarPath), 0755); err != nil {
		return err
	}
	out, err := os.Create(tarPath)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(out)
	hdr := &tar.Header{
		Name: "recovery.img",
		Mode: 0644,
		Size: int64(len(data)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		_ = tw.Close()
		_ = out.Close()
		return err
	}
	if _, err := tw.Write(data); err != nil {
		_ = tw.Close()
		_ = out.Close()
		return err
	}
	if err := tw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// FindHeimdall searches PATH and PortixStudio's local cache for heimdall(.exe).
func FindHeimdall() string {
	exeName := "heimdall"
	if runtime.GOOS == "windows" {
		exeName = "heimdall.exe"
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	base := filepath.Join(registry.DataDir(), "heimdall")
	var found string
	_ = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(d.Name(), exeName) {
			found = p
			return io.EOF
		}
		return nil
	})
	return found
}

// DownloadHeimdall downloads & SHA-256 verifies the official MIT Heimdall 1.4.0 Windows suite.
func DownloadHeimdall(logFn func(string)) (string, error) {
	if runtime.GOOS != "windows" {
		return "", errors.New("automatic Heimdall download is Windows-only; install heimdall-flash via your package manager")
	}
	dstDir := filepath.Join(registry.DataDir(), "heimdall")
	zipPath := filepath.Join(dstDir, "heimdall-suite.zip")
	if logFn != nil {
		logFn("Downloading official Heimdall 1.4.0 (MIT) portable suite...")
	}
	if _, err := release.DownloadAndVerify(HeimdallWinURL, "", zipPath, HeimdallWinSHA256, nil); err != nil {
		return "", err
	}
	defer os.Remove(zipPath)
	if err := adb.ExtractZipSafe(zipPath, dstDir); err != nil {
		return "", err
	}
	exe := FindHeimdall()
	if exe == "" {
		return "", errors.New("Heimdall extracted but heimdall.exe was not found")
	}
	if logFn != nil {
		logFn("Heimdall ready at " + exe)
	}
	return exe, nil
}

// DownloadTWRP fetches the official TWRP image declared in the DeviceProfile,
// validates its SHA-256 checksum and `ANDROID!` header, and caches it locally.
func DownloadTWRP(profile registry.DeviceProfile, logFn func(string), progress func(done, total int64)) (string, error) {
	if profile.TWRP == nil || profile.TWRP.URL == "" {
		return "", fmt.Errorf("no TWRP metadata configured for %s", profile.ID)
	}
	dst := filepath.Join(registry.DataDir(), "twrp", filepath.Base(profile.TWRP.Filename))
	if st, err := os.Stat(dst); err == nil && !st.IsDir() {
		if _, ok, verr := release.VerifyFileSHA256(dst, profile.TWRP.SHA256); verr == nil && ok {
			if ValidateBootImageMagic(dst) == nil {
				if logFn != nil {
					logFn("Using cached verified TWRP: " + dst)
				}
				return dst, nil
			}
		}
	}
	if logFn != nil {
		logFn("Downloading official TWRP: " + profile.TWRP.Filename)
	}
	if _, err := release.DownloadAndVerify(profile.TWRP.URL, profile.TWRP.Referer, dst, profile.TWRP.SHA256, progress); err != nil {
		return "", err
	}
	if err := ValidateBootImageMagic(dst); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	if logFn != nil {
		logFn("TWRP verified (SHA-256 + ANDROID! header OK).")
	}
	return dst, nil
}

// ParsePITForPartition inspects `heimdall print-pit` text output for a partition name (e.g. RECOVERY).
func ParsePITForPartition(pitOutput, partitionName string) (found bool, flashFilename string) {
	target := strings.ToUpper(strings.TrimSpace(partitionName))
	if target == "" {
		target = "RECOVERY"
	}
	var inBlock bool
	for _, raw := range strings.Split(pitOutput, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "Partition Name:") {
			name := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "Partition Name:")))
			if name == target {
				found = true
				inBlock = true
			} else if inBlock {
				return found, flashFilename
			}
		} else if inBlock && strings.HasPrefix(line, "Flash Filename:") {
			flashFilename = strings.TrimSpace(strings.TrimPrefix(line, "Flash Filename:"))
		}
	}
	return found, flashFilename
}

// ProbeDownloadMode checks Windows PnP for VID_04E8&PID_685D and reports active driver class.
func ProbeDownloadMode(vid, pid string) DownloadModeStatus {
	if vid == "" {
		vid = DefaultSamsungVID
	}
	if pid == "" {
		pid = DefaultOdinPID
	}
	hPath := FindHeimdall()
	st := DownloadModeStatus{
		HeimdallReady: hPath != "",
		HeimdallPath:  hPath,
	}
	if runtime.GOOS != "windows" {
		st.DriverKind = "other"
		st.Notes = "PnP Download Mode detection is Windows-specific."
		return st
	}
	ps := fmt.Sprintf(
		`Get-PnpDevice -PresentOnly | Where-Object { $_.InstanceId -match 'VID_%s&PID_%s' } | ForEach-Object { $svc = (Get-PnpDeviceProperty -InstanceId $_.InstanceId -KeyName 'DEVPKEY_Device_Service' -ErrorAction SilentlyContinue).Data; [PSCustomObject]@{ InstanceId=$_.InstanceId; FriendlyName=$_.FriendlyName; Service=$svc } } | ConvertTo-Json -Compress`,
		strings.ToUpper(vid), strings.ToUpper(pid),
	)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	hideWin(cmd)
	out, err := cmd.Output()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		st.Notes = fmt.Sprintf("No Samsung device in Download Mode (%s:%s).", vid, pid)
		return st
	}
	raw := bytes.TrimSpace(out)
	type pnpItem struct {
		InstanceId   string `json:"InstanceId"`
		FriendlyName string `json:"FriendlyName"`
		Service      string `json:"Service"`
	}
	var item pnpItem
	if raw[0] == '[' {
		var list []pnpItem
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 {
			item = list[0]
		}
	} else {
		_ = json.Unmarshal(raw, &item)
	}
	if item.InstanceId == "" {
		st.Notes = fmt.Sprintf("No Samsung device in Download Mode (%s:%s).", vid, pid)
		return st
	}
	st.Found = true
	st.InstanceID = item.InstanceId
	st.FriendlyName = item.FriendlyName
	st.DriverService = item.Service
	st.DriverKind = ClassifyDriverService(item.Service)
	switch st.DriverKind {
	case "winusb":
		st.Notes = "Download Mode detected with WinUSB — ready for Heimdall PIT check & flash!"
	case "samsung":
		st.Notes = "Download Mode detected with Samsung USB driver — use Odin3 fallback OR swap to WinUSB with Zadig for Heimdall."
	default:
		st.Notes = fmt.Sprintf("Download Mode detected (driver: %s). Use Zadig → WinUSB for Heimdall, or Odin3 fallback.", item.Service)
	}
	return st
}

// RunPITCheck performs a read-only `heimdall print-pit` dry-run to validate cable & RECOVERY slot.
func RunPITCheck(heimdallPath, partitionName string) (string, bool, error) {
	if heimdallPath == "" {
		return "", false, errors.New("heimdall binary not found")
	}
	cmd := exec.Command(heimdallPath, "print-pit", "--no-reboot")
	hideWin(cmd)
	outBytes, err := cmd.CombinedOutput()
	out := string(outBytes)
	if err != nil {
		return out, false, fmt.Errorf("PIT check failed (try a USB 2.0 port or confirm WinUSB via Zadig): %w", err)
	}
	found, _ := ParsePITForPartition(out, partitionName)
	return out, found, nil
}

// FlashRecoveryNoReboot flashes recoveryImg strictly with --no-reboot so stock Android
// cannot overwrite TWRP before the user intercepts recovery boot.
func FlashRecoveryNoReboot(heimdallPath, partitionName, recoveryImg string) (string, error) {
	if heimdallPath == "" {
		return "", errors.New("heimdall binary not found")
	}
	if err := ValidateBootImageMagic(recoveryImg); err != nil {
		return "", err
	}
	if partitionName == "" {
		partitionName = "RECOVERY"
	}
	arg := "--" + strings.ToUpper(strings.TrimSpace(partitionName))
	cmd := exec.Command(heimdallPath, "flash", arg, recoveryImg, "--no-reboot")
	hideWin(cmd)
	outBytes, err := cmd.CombinedOutput()
	out := string(outBytes)
	if err != nil {
		return out, fmt.Errorf("heimdall flash failed: %w", err)
	}
	return out, nil
}
