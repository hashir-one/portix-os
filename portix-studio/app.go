package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	wailsrt "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/hashir-one/portix-os/portix-studio/internal/adb"
	"github.com/hashir-one/portix-os/portix-studio/internal/backup"
	"github.com/hashir-one/portix-os/portix-studio/internal/registry"
	"github.com/hashir-one/portix-os/portix-studio/internal/release"
	"github.com/hashir-one/portix-os/portix-studio/internal/samsung"
	"github.com/hashir-one/portix-os/portix-studio/internal/usb"
)

// StudioVersion is the current Portix Studio build version.
const StudioVersion = "1.1.1"

// Settings stores user preferences under %LOCALAPPDATA%\PortixStudio\settings.json.
type Settings struct {
	CatalogURL       string `json:"catalog_url"`
	VerifySHA256     bool   `json:"verify_sha256"`
	AutoCheckUpdates bool   `json:"auto_check_updates"`
	CacheDir         string `json:"cache_dir"`
	BackupDir        string `json:"backup_dir"`
}

// App is the Wails-bound backend controller for Portix Studio.
type App struct {
	ctx      context.Context
	mu       sync.Mutex
	busy     bool
	logs     []string
	settings Settings
	devices  []registry.DeviceProfile
	catSrc   string
}

// NewApp constructs the controller with safe defaults.
func NewApp() *App {
	a := &App{
		logs: []string{"Portix Studio v" + StudioVersion + " initialized (standard user privileges)."},
	}
	a.settings = a.loadSettings()
	devs, src, _ := registry.LoadAll("")
	a.devices = devs
	a.catSrc = src
	return a
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.emitLog(fmt.Sprintf("Loaded %d device profiles (%s).", len(a.devices), a.catSrc))
	if a.settings.AutoCheckUpdates {
		go func() {
			if _, err := a.SyncCatalog(); err == nil && a.ctx != nil {
				wailsrt.EventsEmit(a.ctx, "catalog:updated", true)
			}
		}()
	}
}

func (a *App) emitLog(msg string) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	a.mu.Lock()
	a.logs = append(a.logs, line)
	if len(a.logs) > 500 {
		a.logs = a.logs[len(a.logs)-500:]
	}
	ctx := a.ctx
	a.mu.Unlock()
	if ctx != nil {
		wailsrt.EventsEmit(ctx, "studio:log", line)
	}
}

func (a *App) emitProgress(channel string, pct int, stage string, mbps float64) {
	if a.ctx != nil {
		wailsrt.EventsEmit(a.ctx, channel, map[string]any{
			"pct":   pct,
			"stage": stage,
			"mbps":  mbps,
		})
	}
}

func (a *App) tryLockBusy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return false
	}
	a.busy = true
	return true
}

func (a *App) unlockBusy() {
	a.mu.Lock()
	a.busy = false
	a.mu.Unlock()
}

func (a *App) settingsPath() string {
	return filepath.Join(registry.DataDir(), "settings.json")
}

func (a *App) loadSettings() Settings {
	def := Settings{
		CatalogURL:       registry.DefaultCatalogURL,
		VerifySHA256:     true,
		AutoCheckUpdates: true,
		CacheDir:         release.CacheRoot(),
		BackupDir:        backup.RootDir(),
	}
	raw, err := os.ReadFile(a.settingsPath())
	if err != nil {
		return def
	}
	_ = json.Unmarshal(raw, &def)
	if strings.TrimSpace(def.CatalogURL) == "" {
		def.CatalogURL = registry.DefaultCatalogURL
	}
	def.CacheDir = release.CacheRoot()
	def.BackupDir = backup.RootDir()
	return def
}

// GetSettings returns current Studio settings.
func (a *App) GetSettings() Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings
}

// SaveSettings persists catalog URL & verification preferences.
func (a *App) SaveSettings(s Settings) error {
	if !strings.HasPrefix(s.CatalogURL, "https://") && !strings.HasPrefix(s.CatalogURL, "http://127.0.0.1") {
		return fmt.Errorf("catalog URL must use https://")
	}
	s.CacheDir = release.CacheRoot()
	s.BackupDir = backup.RootDir()
	if err := os.MkdirAll(filepath.Dir(a.settingsPath()), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(a.settingsPath(), data, 0644); err != nil {
		return err
	}
	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
	a.emitLog("Settings saved.")
	return nil
}

// GetOverview returns initial state for the UI shell.
func (a *App) GetOverview() map[string]any {
	a.mu.Lock()
	logs := append([]string(nil), a.logs...)
	busy := a.busy
	a.mu.Unlock()
	return map[string]any{
		"version":       StudioVersion,
		"os":            runtime.GOOS,
		"adb_path":      adb.FindADB(),
		"heimdall_path": samsung.FindHeimdall(),
		"diskwriter":    usb.FindDiskWriter(),
		"catalog_src":   a.catSrc,
		"busy":          busy,
		"logs":          logs,
		"settings":      a.GetSettings(),
	}
}

// ListDevices returns all registered devices (embedded/remote + custom).
func (a *App) ListDevices() []registry.DeviceProfile {
	devs, src, _ := registry.LoadAll("")
	a.mu.Lock()
	a.devices = devs
	a.catSrc = src
	a.mu.Unlock()
	return devs
}

// SyncCatalog fetches the latest devices.json from GitHub and merges custom devices.
func (a *App) SyncCatalog() ([]registry.DeviceProfile, error) {
	cat, err := registry.SyncRemote(a.GetSettings().CatalogURL)
	if err != nil {
		a.emitLog("Catalog sync failed: " + err.Error())
		return a.ListDevices(), err
	}
	custom, _ := registry.LoadCustomDevices("")
	merged := registry.MergeCatalogs(cat, custom)
	a.mu.Lock()
	a.devices = merged
	a.catSrc = "remote"
	a.mu.Unlock()
	a.emitLog(fmt.Sprintf("Synced remote catalog (%d profiles).", len(merged)))
	return merged, nil
}

// AddCustomDevice validates & saves a user-supplied device profile.
func (a *App) AddCustomDevice(p registry.DeviceProfile) ([]registry.DeviceProfile, error) {
	p.ID = strings.TrimSpace(strings.ToLower(p.ID))
	p.Custom = true
	if p.Status == "" {
		p.Status = "custom"
	}
	if err := registry.ValidateProfile(p); err != nil {
		return nil, err
	}
	existing, _ := registry.LoadCustomDevices("")
	updated := make([]registry.DeviceProfile, 0, len(existing)+1)
	replaced := false
	for _, e := range existing {
		if e.ID == p.ID {
			updated = append(updated, p)
			replaced = true
		} else {
			updated = append(updated, e)
		}
	}
	if !replaced {
		updated = append(updated, p)
	}
	if err := registry.SaveCustomDevices("", updated); err != nil {
		return nil, err
	}
	a.emitLog("Saved custom device profile: " + p.Name)
	return a.ListDevices(), nil
}

// DeleteCustomDevice removes a custom device profile by ID.
func (a *App) DeleteCustomDevice(id string) ([]registry.DeviceProfile, error) {
	existing, _ := registry.LoadCustomDevices("")
	out := make([]registry.DeviceProfile, 0, len(existing))
	for _, e := range existing {
		if !strings.EqualFold(e.ID, id) {
			out = append(out, e)
		}
	}
	if err := registry.SaveCustomDevices("", out); err != nil {
		return nil, err
	}
	a.emitLog("Removed custom device: " + id)
	return a.ListDevices(), nil
}

func (a *App) getProfile(id string) (registry.DeviceProfile, error) {
	devs := a.ListDevices()
	if id == "" {
		id = "on5xelte"
	}
	if p, ok := registry.FindByID(devs, id); ok {
		return *p, nil
	}
	return registry.DeviceProfile{}, fmt.Errorf("device profile %q not found", id)
}

// ProbeMobile inspects ADB, TWRP, and live PortixOS USB RNDIS state.
func (a *App) ProbeMobile(deviceID string) adb.DeviceInfo {
	prof, err := a.getProfile(deviceID)
	if err != nil {
		return adb.DeviceInfo{State: "none", Notes: err.Error()}
	}
	return adb.ProbeDevice(adb.FindADB(), prof)
}

// ProbeDownloadMode checks Windows PnP for Samsung Download Mode (04e8:685d).
func (a *App) ProbeDownloadMode(deviceID string) samsung.DownloadModeStatus {
	vid, pid := samsung.DefaultSamsungVID, samsung.DefaultOdinPID
	if prof, err := a.getProfile(deviceID); err == nil && prof.TWRP != nil {
		if prof.TWRP.DownloadModeVID != "" {
			vid = prof.TWRP.DownloadModeVID
		}
		if prof.TWRP.DownloadModePID != "" {
			pid = prof.TWRP.DownloadModePID
		}
	}
	return samsung.ProbeDownloadMode(vid, pid)
}

// InstallADB downloads official Google platform-tools.
func (a *App) InstallADB() (string, error) {
	if !a.tryLockBusy() {
		return "", fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()
	return adb.DownloadPlatformTools(a.emitLog)
}

// InstallHeimdall downloads & SHA-256 verifies official MIT Heimdall 1.4.0.
func (a *App) InstallHeimdall() (string, error) {
	if !a.tryLockBusy() {
		return "", fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()
	return samsung.DownloadHeimdall(a.emitLog)
}

// CheckPIT runs read-only `heimdall print-pit --no-reboot` to verify cable & RECOVERY slot.
func (a *App) CheckPIT(deviceID string) (map[string]any, error) {
	prof, err := a.getProfile(deviceID)
	if err != nil {
		return nil, err
	}
	part := "RECOVERY"
	if prof.TWRP != nil && prof.TWRP.RecoveryPartition != "" {
		part = prof.TWRP.RecoveryPartition
	}
	hPath := samsung.FindHeimdall()
	out, found, err := samsung.RunPITCheck(hPath, part)
	if err != nil {
		a.emitLog("PIT check failed: " + err.Error())
		return map[string]any{"ok": false, "found": false, "output": out}, err
	}
	a.emitLog(fmt.Sprintf("PIT check passed: %s partition found=%v", part, found))
	return map[string]any{"ok": found, "found": found, "partition": part, "output": out}, nil
}

// FlashTWRPHeimdall downloads verified official TWRP (or uses localImg) and flashes with --no-reboot.
func (a *App) FlashTWRPHeimdall(deviceID, localImg string) error {
	if !a.tryLockBusy() {
		return fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()

	prof, err := a.getProfile(deviceID)
	if err != nil {
		return err
	}
	hPath := samsung.FindHeimdall()
	if hPath == "" {
		return fmt.Errorf("Heimdall not installed yet — click Install Heimdall first")
	}
	imgPath := strings.TrimSpace(localImg)
	if imgPath == "" {
		a.emitProgress("mobile:progress", 20, "Downloading verified official TWRP...", 0)
		imgPath, err = samsung.DownloadTWRP(prof, a.emitLog, func(done, total int64) {
			if total > 0 {
				a.emitProgress("mobile:progress", 20+int((done*35)/total), fmt.Sprintf("Downloading TWRP (%d/%d MB)...", done>>20, total>>20), 0)
			}
		})
		if err != nil {
			return err
		}
	} else {
		if err := samsung.ValidateBootImageMagic(imgPath); err != nil {
			return err
		}
	}
	part := "RECOVERY"
	if prof.TWRP != nil && prof.TWRP.RecoveryPartition != "" {
		part = prof.TWRP.RecoveryPartition
	}
	a.emitProgress("mobile:progress", 70, "Flashing TWRP (--no-reboot)...", 0)
	if _, err := samsung.FlashRecoveryNoReboot(hPath, part, imgPath); err != nil {
		a.emitLog("Heimdall flash error: " + err.Error())
		return err
	}
	a.emitProgress("mobile:progress", 100, "TWRP flashed (--no-reboot)! Intercept boot into Recovery NOW.", 0)
	a.emitLog("SUCCESS: TWRP flashed with --no-reboot. Hold Vol Down+Home+Power -> black -> Vol Up+Home+Power immediately!")
	return nil
}

// ExportTWRPTar packs verified official TWRP into an Odin3-compatible `.tar` file.
func (a *App) ExportTWRPTar(deviceID string) (string, error) {
	if !a.tryLockBusy() {
		return "", fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()
	prof, err := a.getProfile(deviceID)
	if err != nil {
		return "", err
	}
	imgPath, err := samsung.DownloadTWRP(prof, a.emitLog, nil)
	if err != nil {
		return "", err
	}
	tarPath := filepath.Join(registry.DataDir(), "twrp", prof.ID+"-twrp.tar")
	if err := samsung.PackTWRPTar(imgPath, tarPath); err != nil {
		return "", err
	}
	a.emitLog("Exported Odin3 .tar package: " + tarPath)
	return tarPath, nil
}

// RebootToRecovery reboots ADB-connected phone into TWRP recovery.
func (a *App) RebootToRecovery(deviceID string) error {
	prof, err := a.getProfile(deviceID)
	if err != nil {
		return err
	}
	adbPath := adb.FindADB()
	dev := adb.ProbeDevice(adbPath, prof)
	if !dev.Found || dev.Serial == "" {
		return fmt.Errorf("no ADB device connected")
	}
	a.emitLog("Rebooting " + dev.Serial + " to recovery...")
	return adb.RebootToRecovery(adbPath, dev.Serial)
}

// BackupMobile dumps EFS, BOOT, and RECOVERY to %LOCALAPPDATA%\PortixStudio\backups.
func (a *App) BackupMobile(deviceID string) (string, error) {
	if !a.tryLockBusy() {
		return "", fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()
	prof, err := a.getProfile(deviceID)
	if err != nil {
		return "", err
	}
	adbPath := adb.FindADB()
	dev := adb.ProbeDevice(adbPath, prof)
	if !dev.Found || dev.State != "recovery" {
		return "", fmt.Errorf("connect phone in TWRP recovery first")
	}
	outDir := filepath.Join(backup.RootDir(), fmt.Sprintf("%s-%s", dev.Serial, time.Now().Format("20060102-150405")))
	a.emitProgress("mobile:progress", 35, "Backing up EFS, BOOT, RECOVERY...", 0)
	if err := adb.BackupPartitions(adbPath, dev.Serial, outDir, prof, a.emitLog); err != nil {
		return "", err
	}
	a.emitProgress("mobile:progress", 100, "Backup saved cleanly!", 0)
	return outDir, nil
}

// FlashMobile downloads/verifies the latest release (or localZip) and flashes via TWRP.
func (a *App) FlashMobile(deviceID, localZip string, autoReboot bool) error {
	if !a.tryLockBusy() {
		return fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()
	prof, err := a.getProfile(deviceID)
	if err != nil {
		return err
	}
	adbPath := adb.FindADB()
	dev := adb.ProbeDevice(adbPath, prof)
	if !dev.Found || dev.State != "recovery" {
		return fmt.Errorf("connect phone in TWRP recovery first")
	}
	if !dev.Supported {
		return fmt.Errorf("BLOCKED unsupported device (%s / %s)", dev.Device, dev.Model)
	}

	zipPath := strings.TrimSpace(localZip)
	expectedSHA := ""
	if zipPath == "" {
		rels, err := release.FetchReleases(prof.Repo)
		if err != nil {
			return err
		}
		best := release.SelectLatestForProfile(rels, prof.TagPrefixes, prof.AssetGlob, "")
		if best == nil || best.MatchedAsset == nil {
			return fmt.Errorf("no matching release asset found for %s", prof.Name)
		}
		if best.SumsAsset != nil {
			if sums, serr := release.FetchSHA256Sums(best.SumsAsset.BrowserDownloadURL); serr == nil {
				expectedSHA = sums[best.MatchedAsset.Name]
			}
		}
		zipPath = release.AssetCachePath(prof.Repo, best.TagName, best.MatchedAsset.Name)
		if st, serr := os.Stat(zipPath); serr == nil && !st.IsDir() {
			if _, ok, verr := release.VerifyFileSHA256(zipPath, expectedSHA); verr == nil && ok {
				a.emitLog("Using verified cached ZIP: " + zipPath)
			} else {
				_ = os.Remove(zipPath)
			}
		}
		if _, serr := os.Stat(zipPath); serr != nil {
			a.emitLog("Downloading " + best.MatchedAsset.Name + "...")
			if _, err := release.DownloadAndVerify(best.MatchedAsset.BrowserDownloadURL, "", zipPath, expectedSHA, func(done, total int64) {
				if total > 0 {
					a.emitProgress("mobile:progress", 5+int((done*30)/total), fmt.Sprintf("Downloading (%d / %d MB)...", done>>20, total>>20), 0)
				}
			}); err != nil {
				return err
			}
		}
	}

	return adb.PushAndFlash(adbPath, dev.Serial, zipPath, expectedSHA, prof, autoReboot, a.emitLog, func(pct int, stage string) {
		a.emitProgress("mobile:progress", pct, stage, 0)
	})
}

// ListReleases fetches recent releases for repo (default hashir-one/portix-os).
func (a *App) ListReleases(repo string) ([]release.ReleaseInfo, error) {
	return release.FetchReleases(repo)
}

// ListProfileReleases returns all releases matching a device profile's tag prefixes and asset globs.
func (a *App) ListProfileReleases(deviceID string) ([]release.ReleaseInfo, error) {
	if deviceID == "" {
		deviceID = "pc-x86_64"
	}
	prof, err := a.getProfile(deviceID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prof.Repo) == "" {
		return nil, fmt.Errorf("device profile %q has no release repository", deviceID)
	}
	all, err := release.FetchReleases(prof.Repo)
	if err != nil {
		return nil, err
	}
	return release.FilterForProfile(all, prof.TagPrefixes, prof.AssetGlob, prof.PortableAssetGlob), nil
}

// EnsureReleaseAsset returns a SHA-256 verified cached path, downloading only if missing or invalid.
func (a *App) EnsureReleaseAsset(repo, tag, assetName, downloadURL, sumsURL, progressChannel string) (string, error) {
	if !a.tryLockBusy() {
		return "", fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()
	if strings.TrimSpace(progressChannel) == "" {
		progressChannel = "release:progress"
	}
	expectedSHA := ""
	if sumsURL != "" {
		if sums, err := release.FetchSHA256Sums(sumsURL); err == nil {
			expectedSHA = sums[assetName]
		}
	}
	dest := release.AssetCachePath(repo, tag, assetName)
	if st, err := os.Stat(dest); err == nil && !st.IsDir() {
		if a.GetSettings().VerifySHA256 && expectedSHA != "" {
			a.emitProgress(progressChannel, 10, "Verifying cached "+assetName+"…", 0)
			if got, ok, verr := release.VerifyFileSHA256(dest, expectedSHA); verr == nil && ok {
				a.emitLog(fmt.Sprintf("Using verified cached %s (sha256: %s…)", assetName, got[:12]))
				a.emitProgress(progressChannel, 100, "Cached & verified: "+assetName, 0)
				return dest, nil
			}
			a.emitLog("Cached " + assetName + " failed SHA-256 — re-downloading…")
			_ = os.Remove(dest)
		} else {
			a.emitLog("Using cached " + assetName)
			a.emitProgress(progressChannel, 100, "Cached: "+assetName, 0)
			return dest, nil
		}
	}
	a.emitLog("Downloading " + assetName + " (" + tag + ")…")
	got, err := release.DownloadAndVerify(downloadURL, "", dest, expectedSHA, func(done, total int64) {
		if total > 0 {
			a.emitProgress(progressChannel, int((done*100)/total), fmt.Sprintf("Downloading %s (%d/%d MB)", assetName, done>>20, total>>20), 0)
		}
	})
	if err != nil {
		return "", err
	}
	a.emitLog(fmt.Sprintf("Verified %s (sha256: %s…)", assetName, got[:12]))
	a.emitProgress(progressChannel, 100, "Verified: "+assetName, 0)
	return dest, nil
}

// DownloadReleaseAsset downloads & SHA-256 verifies one asset into local cache.
func (a *App) DownloadReleaseAsset(repo, tag, assetName, downloadURL, sumsURL string) (string, error) {
	if !a.tryLockBusy() {
		return "", fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()
	expectedSHA := ""
	if sumsURL != "" {
		if sums, err := release.FetchSHA256Sums(sumsURL); err == nil {
			expectedSHA = sums[assetName]
		}
	}
	dest := release.AssetCachePath(repo, tag, assetName)
	a.emitLog("Downloading " + assetName + "...")
	got, err := release.DownloadAndVerify(downloadURL, "", dest, expectedSHA, func(done, total int64) {
		if total > 0 {
			a.emitProgress("release:progress", int((done*100)/total), fmt.Sprintf("%s (%d/%d MB)", assetName, done>>20, total>>20), 0)
		}
	})
	if err != nil {
		return "", err
	}
	a.emitLog(fmt.Sprintf("Verified %s (sha256: %s…)", assetName, got[:12]))
	return dest, nil
}

// ListUSBDisks enumerates physical drives read-only with strict safety flags.
func (a *App) ListUSBDisks() ([]usb.DiskInfo, error) {
	return usb.ListDisks()
}

// InspectImage inspects MBR/GPT/isohybrid/El Torito/Windows ISO headers.
func (a *App) InspectImage(path string) (usb.ImageInspection, error) {
	return usb.InspectImage(path)
}

// StartUSBBurn launches the isolated elevated portix-diskwriter.exe helper via UAC.
func (a *App) StartUSBBurn(req usb.BurnRequest) error {
	if !a.tryLockBusy() {
		return fmt.Errorf("another operation is running")
	}
	defer a.unlockBusy()

	// Pre-validate unprivileged before even showing UAC prompt!
	disks, err := usb.ListDisks()
	if err != nil {
		return err
	}
	var target *usb.DiskInfo
	for i := range disks {
		if disks[i].Number == req.DiskNumber {
			target = &disks[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("Disk %d not found — rescan drives", req.DiskNumber)
	}
	if err := usb.ValidateTargetDisk(*target, 0, req.ExpectedUniqueID, req.ExpectedSize); err != nil {
		return err
	}
	if _, err := os.Stat(req.ImagePath); err != nil {
		return fmt.Errorf("image file missing: %w", err)
	}
	a.emitLog(fmt.Sprintf("Launching elevated portix-diskwriter.exe for Disk %d (%s)...", target.Number, target.FriendlyName))
	err = usb.LaunchElevatedBurn(req, "", func(p usb.BurnProgress) {
		if p.Error == "" {
			a.emitProgress("usb:progress", p.Pct, p.Stage, p.MBps)
		}
		if p.Log != "" {
			a.emitLog("[usb] " + p.Log)
		}
		if p.Error != "" {
			a.emitLog("[usb] ERROR: " + p.Error)
		}
	})
	if err != nil {
		return err
	}
	a.emitLog("SUCCESS: USB write pipeline completed cleanly.")
	return nil
}

// ListBackups lists saved partition backup snapshots.
func (a *App) ListBackups() []backup.Snapshot {
	return backup.ListSnapshots()
}

// PickLocalFile opens a native Windows file picker dialog.
func (a *App) PickLocalFile(title, pattern string) (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("UI not ready")
	}
	if pattern == "" {
		pattern = "*.*"
	}
	return wailsrt.OpenFileDialog(a.ctx, wailsrt.OpenDialogOptions{
		Title: title,
		Filters: []wailsrt.FileFilter{
			{DisplayName: pattern, Pattern: pattern},
			{DisplayName: "All Files", Pattern: "*.*"},
		},
	})
}

// OpenPath opens a folder or URL via the OS shell.
func (a *App) OpenPath(target string) error {
	if strings.TrimSpace(target) == "" {
		return nil
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		if a.ctx != nil {
			wailsrt.BrowserOpenURL(a.ctx, target)
			return nil
		}
	}
	if runtime.GOOS == "windows" {
		_ = os.MkdirAll(target, 0755)
		return exec.Command("explorer.exe", target).Start()
	}
	return exec.Command("xdg-open", target).Start()
}

// RunCLI executes a read-only headless probe for automation and diagnostics.
func (a *App) RunCLI() error {
	fmt.Printf("=== Portix Studio v%s (CLI) ===\n", StudioVersion)
	fmt.Printf("Devices loaded (%s): %d\n", a.catSrc, len(a.devices))
	for _, d := range a.devices {
		fmt.Printf("  - %-12s %-28s [%s / %s]\n", d.ID, d.Name, d.Category, d.Status)
	}
	prof, _ := a.getProfile("on5xelte")
	mob := adb.ProbeDevice(adb.FindADB(), prof)
	fmt.Printf("Mobile: state=%s model=%s supported=%v url=%s\n", mob.State, mob.Model, mob.Supported, mob.PortixURL)
	if runtime.GOOS == "windows" {
		dl := samsung.ProbeDownloadMode("04e8", "685d")
		fmt.Printf("Download Mode: found=%v driver=%s (%s) heimdall=%v\n", dl.Found, dl.DriverService, dl.DriverKind, dl.HeimdallReady)
		disks, err := usb.ListDisks()
		if err != nil {
			fmt.Printf("Disk probe error: %v\n", err)
		} else {
			fmt.Printf("Disks (%d):\n", len(disks))
			for _, d := range disks {
				status := "ALLOWED"
				if !d.Allowed {
					status = "BLOCKED: " + d.BlockReason
				}
				fmt.Printf("  - Disk %d: %-28s bus=%-6s %3d GB  [%s]\n", d.Number, d.FriendlyName, d.BusType, d.SizeBytes>>30, status)
			}
		}
	}
	return nil
}
