package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
)

const (
	VMStateMissingAssets = "missing_assets"
	VMStateStopped       = "stopped"
	VMStateStarting      = "starting"
	VMStateReady         = "ready"
	VMStateStopping      = "stopping"
	VMStatePausedThermal = "paused_thermal"
	VMStateError         = "error"

	vmDataDiskSizeBytes = int64(8) << 30 // 8 GiB sparse raw ext4 disk
	vmDockerAPIAddr     = "http://127.0.0.1:2375"
)

var requiredVMFiles = []string{
	"vmlinuz-virt",
	"initramfs-docker.cpio.gz",
	"alpine-rootfs.sqfs",
}

// VMStatus is returned by GET /api/docker/vm/status.
type VMStatus struct {
	State          string `json:"state"`
	QEMUPresent    bool   `json:"qemu_present"`
	BundlePresent  bool   `json:"bundle_present"`
	BundleBytes    int64  `json:"bundle_bytes"`
	DataDiskBytes  int64  `json:"data_disk_bytes"`
	VMDir          string `json:"vm_dir"`
	RamMB          int    `json:"ram_mb"`
	CPUs           int    `json:"cpus"`
	AutoStart      bool   `json:"autostart"`
	ThermalPaused  bool   `json:"thermal_paused"`
	LastError      string `json:"last_error,omitempty"`
	LogTail        string `json:"log_tail,omitempty"`
	Downloading    bool   `json:"downloading"`
	DownloadStatus string `json:"download_status,omitempty"`
	UptimeSec      int64  `json:"uptime_sec,omitempty"`
}

// VMManifest describes downloadable VM bundle assets and SHA-256 checksums.
type VMManifest struct {
	AlpineVersion string `json:"alpine_version"`
	KernelVersion string `json:"kernel_version"`
	Arch          string `json:"arch"`
	Files         map[string]struct {
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	} `json:"files"`
}

// VMManager supervises the embedded ARM64 QEMU + Alpine Docker VM process.
type VMManager struct {
	mu             sync.Mutex
	cfg            *config.Config
	state          string
	lastError      string
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	qmp            *QMPClient
	startedAt      time.Time
	downloading    bool
	downloadStatus string
	stopMonitorCh  chan struct{}
	activeFwd      map[int]int // hostPort -> guestPort
}

var (
	globalVMMgr   *VMManager
	globalVMMgrMu sync.RWMutex
)

// InitVMManager initializes the global Docker VM manager for Android mode.
func InitVMManager(cfg *config.Config) *VMManager {
	globalVMMgrMu.Lock()
	defer globalVMMgrMu.Unlock()
	if globalVMMgr != nil {
		return globalVMMgr
	}
	vmDir := cfg.DockerVMDir
	if vmDir == "" {
		vmDir = filepath.Join(cfg.DataDir, "docker-vm")
	}
	_ = os.MkdirAll(vmDir, 0700)
	_ = os.MkdirAll(cfg.LogDir, 0755)

	mgr := &VMManager{
		cfg:           cfg,
		state:         VMStateStopped,
		qmp:           NewQMPClient(filepath.Join(vmDir, "qmp.sock")),
		stopMonitorCh: make(chan struct{}),
		activeFwd:     make(map[int]int),
	}
	if _, ok := mgr.bundleInfo(); !ok {
		mgr.state = VMStateMissingAssets
	}
	globalVMMgr = mgr
	go mgr.thermalWatchLoop()
	return mgr
}

// GetVMManager returns the active VMManager (nil on Linux).
func GetVMManager() *VMManager {
	globalVMMgrMu.RLock()
	defer globalVMMgrMu.RUnlock()
	return globalVMMgr
}

// ShutdownVMManager cleanly stops the QEMU VM if running.
func ShutdownVMManager() {
	mgr := GetVMManager()
	if mgr == nil {
		return
	}
	mgr.mu.Lock()
	ch := mgr.stopMonitorCh
	mgr.stopMonitorCh = nil
	mgr.mu.Unlock()
	if ch != nil {
		close(ch)
	}
	_ = mgr.Stop()
}

func (m *VMManager) vmDir() string {
	if m.cfg.DockerVMDir != "" {
		return m.cfg.DockerVMDir
	}
	return filepath.Join(m.cfg.DataDir, "docker-vm")
}

func (m *VMManager) serialLogPath() string {
	return filepath.Join(m.cfg.LogDir, "docker-vm.log")
}

func (m *VMManager) thermalSentinelPath() string {
	return filepath.Join(m.vmDir(), "thermal_pause")
}

func (m *VMManager) qemuPresent() bool {
	if m.cfg.QEMUBin == "" {
		return false
	}
	info, err := os.Stat(m.cfg.QEMUBin)
	return err == nil && !info.IsDir()
}

func (m *VMManager) bundleInfo() (int64, bool) {
	dir := m.vmDir()
	var total int64
	for _, name := range requiredVMFiles {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.IsDir() || info.Size() == 0 {
			return total, false
		}
		total += info.Size()
	}
	return total, true
}

func (m *VMManager) isThermalPaused() bool {
	_, err := os.Stat(m.thermalSentinelPath())
	return err == nil
}

// IsReady returns true when the embedded VM is running and dockerd answered /_ping.
func (m *VMManager) IsReady() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state == VMStateReady
}

// Status returns a snapshot of the VM state (and auto-promotes late dockerd readiness to ready).
func (m *VMManager) Status() VMStatus {
	// If dockerd came up after the initial readiness wait while QEMU is still alive, promote cleanly.
	m.mu.Lock()
	shouldReprobe := m.cmd != nil && m.state == VMStateError && strings.Contains(m.lastError, "Timed out waiting for dockerd")
	probeCmd := m.cmd
	m.mu.Unlock()
	if shouldReprobe {
		httpc := &http.Client{Timeout: 1 * time.Second}
		if resp, err := httpc.Get(vmDockerAPIAddr + "/_ping"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				m.mu.Lock()
				if m.cmd == probeCmd && m.state == VMStateError {
					m.state = VMStateReady
					m.lastError = ""
					go m.ReconcilePortForwards()
					log.Printf("[docker-vm] Late dockerd readiness detected — promoted to ready")
				}
				m.mu.Unlock()
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	bundleBytes, bundleOK := m.bundleInfo()
	var dataBytes int64
	if info, err := os.Stat(filepath.Join(m.vmDir(), "docker-data.img")); err == nil {
		dataBytes = info.Size()
	}
	thermal := m.isThermalPaused()
	state := m.state
	if state == VMStateStopped && !bundleOK {
		state = VMStateMissingAssets
	} else if state == VMStateMissingAssets && bundleOK {
		state = VMStateStopped
		m.state = VMStateStopped
	}
	if thermal && state == VMStateStopped {
		state = VMStatePausedThermal
	}

	var uptime int64
	if (m.state == VMStateStarting || m.state == VMStateReady) && !m.startedAt.IsZero() {
		uptime = int64(time.Since(m.startedAt).Seconds())
	}

	return VMStatus{
		State:          state,
		QEMUPresent:    m.qemuPresent(),
		BundlePresent:  bundleOK,
		BundleBytes:    bundleBytes,
		DataDiskBytes:  dataBytes,
		VMDir:          m.vmDir(),
		RamMB:          m.cfg.DockerVMRamMB,
		CPUs:           m.cfg.DockerVMCPUs,
		AutoStart:      m.cfg.DockerVMAutoStart,
		ThermalPaused:  thermal,
		LastError:      m.lastError,
		LogTail:        tailFile(m.serialLogPath(), 60),
		Downloading:    m.downloading,
		DownloadStatus: m.downloadStatus,
		UptimeSec:      uptime,
	}
}

// Start spawns libqemu-system-aarch64.so with the Alpine Docker VM bundle.
func (m *VMManager) Start() error {
	m.mu.Lock()
	if m.state == VMStateStarting || m.state == VMStateReady {
		m.mu.Unlock()
		return nil
	}
	if m.state == VMStateStopping || m.cmd != nil {
		m.mu.Unlock()
		return fmt.Errorf("Docker VM is still stopping — wait a few seconds and try again")
	}
	if m.isThermalPaused() {
		m.state = VMStatePausedThermal
		m.lastError = "Thermal Guard paused Docker VM (battery >= 45°C). Wait for device to cool down."
		err := fmt.Errorf("%s", m.lastError)
		m.mu.Unlock()
		return err
	}
	if !m.qemuPresent() {
		m.state = VMStateError
		m.lastError = "QEMU binary missing (libqemu-system-aarch64.so not packaged in APK)"
		err := fmt.Errorf("%s", m.lastError)
		m.mu.Unlock()
		return err
	}
	if _, ok := m.bundleInfo(); !ok {
		m.state = VMStateMissingAssets
		m.lastError = "Alpine Docker VM bundle missing in " + m.vmDir()
		err := fmt.Errorf("%s", m.lastError)
		m.mu.Unlock()
		return err
	}

	dir := m.vmDir()
	_ = os.MkdirAll(dir, 0700)
	_ = os.MkdirAll(m.cfg.LogDir, 0755)

	dataDisk := filepath.Join(dir, "docker-data.img")
	if _, err := os.Stat(dataDisk); os.IsNotExist(err) {
		f, err := os.OpenFile(dataDisk, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			m.mu.Unlock()
			return fmt.Errorf("create sparse disk: %w", err)
		}
		if err := f.Truncate(vmDataDiskSizeBytes); err != nil {
			_ = f.Close()
			m.mu.Unlock()
			return fmt.Errorf("truncate sparse disk: %w", err)
		}
		_ = f.Close()
	}

	// Clean up any orphaned QEMU left over from an earlier process restart before removing qmp.sock.
	pidFile := filepath.Join(dir, "qemu.pid")
	if b, err := os.ReadFile(pidFile); err == nil {
		if oldPID, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && oldPID > 0 {
			if cmdline, cerr := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", oldPID)); cerr == nil && strings.Contains(string(cmdline), "qemu") {
				if p, ferr := os.FindProcess(oldPID); ferr == nil {
					log.Printf("[docker-vm] Cleaning up orphaned QEMU pid=%d", oldPID)
					_ = p.Signal(syscall.SIGTERM)
					for i := 0; i < 10; i++ {
						time.Sleep(500 * time.Millisecond)
						if _, err := os.Stat(fmt.Sprintf("/proc/%d", oldPID)); os.IsNotExist(err) {
							break
						}
					}
					if _, err := os.Stat(fmt.Sprintf("/proc/%d", oldPID)); err == nil {
						_ = p.Kill()
						time.Sleep(500 * time.Millisecond)
					}
				}
			}
		}
		_ = os.Remove(pidFile)
	}

	qmpSock := filepath.Join(dir, "qmp.sock")
	_ = os.Remove(qmpSock)

	ramMB := m.cfg.DockerVMRamMB
	if ramMB < 512 || ramMB > 4096 {
		ramMB = config.DefaultDockerVMRam
	}
	cpus := m.cfg.DockerVMCPUs
	if cpus < 1 || cpus > 6 {
		cpus = config.DefaultDockerVMCPUs
	}

	args := []string{
		"-machine", "virt",
		"-accel", func() string {
			if cpus > 1 {
				return "tcg,thread=multi,tb-size=256"
			}
			return "tcg,tb-size=256"
		}(),
		"-cpu", "cortex-a53",
		"-smp", fmt.Sprintf("%d", cpus),
		"-m", fmt.Sprintf("%d", ramMB),
		"-kernel", filepath.Join(dir, "vmlinuz-virt"),
		"-initrd", filepath.Join(dir, "initramfs-docker.cpio.gz"),
		"-append", "console=ttyAMA0 quiet panic=1",
		"-nographic",
		"-monitor", "none",
		"-drive", fmt.Sprintf("if=none,id=data,file=%s,format=raw,cache=writeback", dataDisk),
		"-device", "virtio-blk-device,drive=data",
		"-drive", fmt.Sprintf("if=none,id=rootfs,file=%s,format=raw,readonly=on", filepath.Join(dir, "alpine-rootfs.sqfs")),
		"-device", "virtio-blk-device,drive=rootfs",
		"-netdev", "user,id=net0,hostfwd=tcp:127.0.0.1:2375-:2375",
		"-device", "virtio-net-device,netdev=net0",
		"-qmp", fmt.Sprintf("unix:%s,server,nowait", qmpSock),
	}

	logFile, err := os.OpenFile(m.serialLogPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("open vm log: %w", err)
	}
	_, _ = fmt.Fprintf(logFile, "\n[portix-vm-mgr] Starting QEMU (%d MB RAM, %d vCPUs)...\n", ramMB, cpus)

	cmd := exec.Command(m.cfg.QEMUBin, args...)
	cmd.Dir = dir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = logFile.Close()
		m.mu.Unlock()
		return fmt.Errorf("stdin pipe: %w", err)
	}
	nativeDir := filepath.Dir(m.cfg.QEMUBin)
	cmd.Env = append(os.Environ(),
		"LD_LIBRARY_PATH="+nativeDir,
		"HOME="+dir,
	)

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = logFile.Close()
		m.state = VMStateError
		m.lastError = "Failed to spawn QEMU: " + err.Error()
		m.mu.Unlock()
		return fmt.Errorf("%s", m.lastError)
	}

	m.cmd = cmd
	m.stdin = stdin
	m.qmp = NewQMPClient(qmpSock)
	m.state = VMStateStarting
	m.lastError = ""
	m.startedAt = time.Now()
	m.activeFwd = make(map[int]int)
	if cmd.Process != nil {
		_ = os.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0600)
	}
	m.mu.Unlock()

	go m.waitForExit(cmd, logFile)
	go m.waitForDockerReady(cmd)
	log.Printf("[docker-vm] QEMU started (pid=%d, %dMB, %d vCPUs)", cmd.Process.Pid, ramMB, cpus)
	return nil
}

func (m *VMManager) waitForExit(cmd *exec.Cmd, logFile *os.File) {
	err := cmd.Wait()
	_ = logFile.Close()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != cmd {
		return
	}
	m.cmd = nil
	_ = os.Remove(filepath.Join(m.vmDir(), "qemu.pid"))
	if m.stdin != nil {
		_ = m.stdin.Close()
		m.stdin = nil
	}
	m.activeFwd = make(map[int]int)
	if m.state == VMStateStopping || m.state == VMStatePausedThermal {
		if m.state == VMStateStopping {
			m.state = VMStateStopped
		}
		log.Printf("[docker-vm] QEMU exited cleanly")
		return
	}
	m.state = VMStateStopped
	if err != nil {
		m.state = VMStateError
		m.lastError = "QEMU exited: " + err.Error()
		log.Printf("[docker-vm] %s", m.lastError)
	}
}

func (m *VMManager) waitForDockerReady(cmd *exec.Cmd) {
	httpc := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(300 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		if m.cmd != cmd || m.state != VMStateStarting {
			m.mu.Unlock()
			return
		}
		m.mu.Unlock()

		resp, err := httpc.Get(vmDockerAPIAddr + "/_ping")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				m.mu.Lock()
				if m.cmd == cmd && m.state == VMStateStarting {
					m.state = VMStateReady
					m.lastError = ""
				}
				m.mu.Unlock()
				log.Printf("[docker-vm] dockerd is READY on %s", vmDockerAPIAddr)
				m.ReconcilePortForwards()
				return
			}
		}
		time.Sleep(2 * time.Second)
	}
	m.mu.Lock()
	if m.cmd == cmd && m.state == VMStateStarting {
		m.state = VMStateError
		m.lastError = "Timed out waiting for dockerd readiness (300s). Check boot log."
		log.Printf("[docker-vm] %s", m.lastError)
	}
	m.mu.Unlock()
}

// Stop gracefully powers down the Alpine VM and flushes docker-data.img.
func (m *VMManager) Stop() error {
	return m.stopWithState(VMStateStopping)
}

func (m *VMManager) stopWithState(targetState string) error {
	m.mu.Lock()
	cmd := m.cmd
	stdin := m.stdin
	qmp := m.qmp
	if cmd == nil {
		if targetState == VMStatePausedThermal {
			m.state = VMStatePausedThermal
		} else {
			m.state = VMStateStopped
		}
		m.mu.Unlock()
		return nil
	}
	m.state = targetState
	m.mu.Unlock()

	log.Printf("[docker-vm] Stopping QEMU cleanly (target=%s)...", targetState)
	if stdin != nil {
		_, _ = io.WriteString(stdin, "PORTIX_POWEROFF\n")
	}
	if qmp != nil {
		_ = qmp.Powerdown()
	}

	// Wait up to 15s for guest clean shutdown
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		still := m.cmd == cmd
		m.mu.Unlock()
		if !still {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}

	if cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		time.Sleep(3 * time.Second)
		_ = cmd.Process.Kill()
		// Wait briefly for waitForExit to clear m.cmd so an immediate Start() cannot race port 2375.
		for i := 0; i < 10; i++ {
			m.mu.Lock()
			still := m.cmd == cmd
			m.mu.Unlock()
			if !still {
				break
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	return nil
}

func (m *VMManager) thermalWatchLoop() {
	for {
		m.mu.Lock()
		ch := m.stopMonitorCh
		m.mu.Unlock()
		if ch == nil {
			return
		}
		select {
		case <-ch:
			return
		case <-time.After(10 * time.Second):
			if m.isThermalPaused() {
				m.mu.Lock()
				running := m.cmd != nil
				m.mu.Unlock()
				if running {
					m.mu.Lock()
					m.lastError = "Paused automatically by Thermal Guard (battery >= 45°C)"
					m.mu.Unlock()
					_ = m.stopWithState(VMStatePausedThermal)
				}
			}
		}
	}
}

// AddHostFwd exposes guestPort on Android loopback hostPort via QMP.
func (m *VMManager) AddHostFwd(hostPort, guestPort int) error {
	m.mu.Lock()
	if m.cmd == nil || m.qmp == nil {
		m.mu.Unlock()
		return nil // non-VM remote host or VM stopped
	}
	qmp := m.qmp
	m.mu.Unlock()

	if err := qmp.AddHostFwd(hostPort, guestPort); err != nil {
		return err
	}
	m.mu.Lock()
	m.activeFwd[hostPort] = guestPort
	m.mu.Unlock()
	log.Printf("[docker-vm] Forwarded 127.0.0.1:%d -> guest:%d", hostPort, guestPort)
	return nil
}

// RemoveHostFwd closes a dynamic loopback forward rule via QMP.
func (m *VMManager) RemoveHostFwd(hostPort int) error {
	m.mu.Lock()
	qmp := m.qmp
	running := m.cmd != nil
	delete(m.activeFwd, hostPort)
	m.mu.Unlock()
	if !running || qmp == nil {
		return nil
	}
	if err := qmp.RemoveHostFwd(hostPort); err != nil {
		return err
	}
	log.Printf("[docker-vm] Removed forward 127.0.0.1:%d", hostPort)
	return nil
}

// ReconcilePortForwards re-applies QMP hostfwd rules for all running containers after VM boot.
func (m *VMManager) ReconcilePortForwards() {
	c := NewClient()
	containers, err := c.ListContainers(false)
	if err != nil {
		log.Printf("[docker-vm] ReconcilePortForwards list error: %v", err)
		return
	}
	m.mu.Lock()
	qmp := m.qmp
	m.mu.Unlock()
	for _, ct := range containers {
		for _, p := range ct.Ports {
			if p.PublicPort > 0 && (p.Type == "" || strings.EqualFold(p.Type, "tcp")) {
				if qmp != nil {
					if exists, herr := qmp.HasHostFwd(p.PublicPort); herr == nil && exists {
						m.mu.Lock()
						m.activeFwd[p.PublicPort] = p.PublicPort
						m.mu.Unlock()
						continue
					}
				}
				if err := m.AddHostFwd(p.PublicPort, p.PublicPort); err != nil {
					log.Printf("[docker-vm] Reconcile skip %s port %d: %v", ct.Name, p.PublicPort, err)
				}
			}
		}
	}
}

// StartBundleDownload downloads manifest.json + required VM images asynchronously with SHA-256 checks.
func (m *VMManager) StartBundleDownload(manifestURL string) error {
	manifestURL = strings.TrimSpace(manifestURL)
	if !strings.HasPrefix(manifestURL, "https://") && !strings.HasPrefix(manifestURL, "http://") {
		return fmt.Errorf("manifest URL must start with https:// or http://")
	}

	m.mu.Lock()
	if m.downloading {
		m.mu.Unlock()
		return fmt.Errorf("bundle download already in progress")
	}
	m.downloading = true
	m.downloadStatus = "Fetching manifest..."
	m.lastError = ""
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.downloading = false
			m.mu.Unlock()
		}()
		if err := m.downloadBundleSync(manifestURL); err != nil {
			m.mu.Lock()
			m.downloadStatus = "Failed: " + err.Error()
			m.lastError = err.Error()
			m.mu.Unlock()
			log.Printf("[docker-vm] Bundle download failed: %v", err)
			return
		}
		m.mu.Lock()
		m.downloadStatus = "Bundle ready"
		if m.state == VMStateMissingAssets {
			m.state = VMStateStopped
		}
		m.mu.Unlock()
	}()
	return nil
}

func (m *VMManager) downloadBundleSync(manifestURL string) error {
	httpc := &http.Client{Timeout: 20 * time.Minute}
	resp, err := httpc.Get(manifestURL)
	if err != nil {
		return fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("manifest HTTP %d", resp.StatusCode)
	}
	var manifest VMManifest
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return fmt.Errorf("decode manifest: %w", err)
	}
	baseURL := manifestURL
	if idx := strings.LastIndex(manifestURL, "/"); idx > 0 {
		baseURL = manifestURL[:idx+1]
	}

	dir := m.vmDir()
	_ = os.MkdirAll(dir, 0700)

	for _, name := range requiredVMFiles {
		meta, ok := manifest.Files[name]
		if !ok {
			return fmt.Errorf("manifest missing %s", name)
		}
		m.mu.Lock()
		m.downloadStatus = fmt.Sprintf("Downloading %s (%.1f MB)...", name, float64(meta.Size)/(1024*1024))
		m.mu.Unlock()

		tmpPath := filepath.Join(dir, name+".part")
		dstPath := filepath.Join(dir, name)
		if err := fetchAndVerify(httpc, baseURL+name, tmpPath, meta.SHA256); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			return err
		}
	}
	manifestBytes, _ := json.MarshalIndent(manifest, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "manifest.json"), manifestBytes, 0600)
	return nil
}

func fetchAndVerify(httpc *http.Client, fileURL, tmpPath, expectedSHA string) error {
	resp, err := httpc.Get(fileURL)
	if err != nil {
		return fmt.Errorf("download %s: %w", fileURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", fileURL, resp.StatusCode)
	}
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), resp.Body); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if expectedSHA != "" && !strings.EqualFold(got, expectedSHA) {
		return fmt.Errorf("checksum mismatch for %s: got %s want %s", filepath.Base(tmpPath), got, expectedSHA)
	}
	return nil
}

func tailFile(path string, maxLines int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
