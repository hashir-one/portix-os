package svc

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ServiceSpec describes a supervised child process for non-systemd environments (Android / proot).
type ServiceSpec struct {
	Name    string
	Command string
	Args    []string
	Env     []string
	WorkDir string
	LogFile string
}

// ServiceManager abstracts systemd (Linux VPS) vs direct process supervision (Android).
type ServiceManager interface {
	Mode() string
	Register(spec ServiceSpec)
	Start(name string) error
	Stop(name string) error
	Restart(name string) error
	Reload(name string) error
	IsActive(name string) (bool, string)
	IsEnabled(name string) bool
	TailLogs(name string, lines int) (string, error)
	Shutdown()
}

var (
	defaultMu  sync.RWMutex
	defaultMgr ServiceManager = &SystemdManager{}
)

// SetDefault configures the process-wide ServiceManager.
func SetDefault(m ServiceManager) {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if m != nil {
		defaultMgr = m
	}
}

// Default returns the active ServiceManager.
func Default() ServiceManager {
	defaultMu.RLock()
	defer defaultMu.RUnlock()
	return defaultMgr
}

// SystemdManager delegates service lifecycle to systemctl / journalctl (Linux VPS mode).
type SystemdManager struct{}

func (s *SystemdManager) Mode() string { return "systemd" }

func (s *SystemdManager) Register(_ ServiceSpec) {}

func (s *SystemdManager) Start(name string) error {
	return runSystemctl("start", name)
}

func (s *SystemdManager) Stop(name string) error {
	return runSystemctl("stop", name)
}

func (s *SystemdManager) Restart(name string) error {
	return runSystemctl("restart", name)
}

func (s *SystemdManager) Reload(name string) error {
	return runSystemctl("reload", name)
}

func (s *SystemdManager) IsActive(name string) (bool, string) {
	out, err := exec.Command("systemctl", "is-active", name).Output()
	st := strings.TrimSpace(string(out))
	if st == "" && err != nil {
		return false, "inactive"
	}
	return err == nil && st == "active", st
}

func (s *SystemdManager) IsEnabled(name string) bool {
	out, _ := exec.Command("systemctl", "is-enabled", name).Output()
	return strings.TrimSpace(string(out)) == "enabled"
}

func (s *SystemdManager) TailLogs(name string, lines int) (string, error) {
	if lines <= 0 {
		lines = 20
	}
	out, err := exec.Command("journalctl", "-u", name, "-n", strconv.Itoa(lines), "--no-pager", "--output=cat").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (s *SystemdManager) Shutdown() {}

func runSystemctl(action, name string) error {
	out, err := exec.Command("systemctl", action, name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s %s failed: %s", action, name, strings.TrimSpace(string(out)))
	}
	return nil
}

// managedProc tracks one supervised process.
type managedProc struct {
	spec       ServiceSpec
	cmd        *exec.Cmd
	running    bool
	wantRun    bool
	stopping   bool
	startedAt  time.Time
	restarts   int
	lastErr    string
	logFile    *os.File
	cancelWait chan struct{}
}

// ProcessSupervisor manages long-running child processes directly without systemd.
type ProcessSupervisor struct {
	mu     sync.Mutex
	logDir string
	pidDir string
	procs  map[string]*managedProc
	closed bool
}

// NewProcessSupervisor creates a supervisor storing PID files and logs under logDir/pidDir.
func NewProcessSupervisor(logDir, pidDir string) *ProcessSupervisor {
	_ = os.MkdirAll(logDir, 0755)
	_ = os.MkdirAll(pidDir, 0755)
	return &ProcessSupervisor{
		logDir: logDir,
		pidDir: pidDir,
		procs:  make(map[string]*managedProc),
	}
}

func (p *ProcessSupervisor) Mode() string { return "supervisor" }

func (p *ProcessSupervisor) Register(spec ServiceSpec) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if spec.LogFile == "" {
		spec.LogFile = filepath.Join(p.logDir, spec.Name+".log")
	}

	if existing, ok := p.procs[spec.Name]; ok {
		existing.spec = spec
		return
	}
	p.procs[spec.Name] = &managedProc{spec: spec}
}

func (p *ProcessSupervisor) Start(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return fmt.Errorf("supervisor is shutting down")
	}
	mp, ok := p.procs[name]
	if !ok {
		return fmt.Errorf("service %q is not registered", name)
	}
	mp.wantRun = true
	if mp.running {
		return nil
	}
	return p.spawnLocked(mp)
}

func (p *ProcessSupervisor) spawnLocked(mp *managedProc) error {
	if mp.spec.Command == "" {
		return fmt.Errorf("service %q has empty command", mp.spec.Name)
	}
	_ = os.MkdirAll(filepath.Dir(mp.spec.LogFile), 0755)
	lf, err := os.OpenFile(mp.spec.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("open log %s: %w", mp.spec.LogFile, err)
	}

	cmd := exec.Command(mp.spec.Command, mp.spec.Args...)
	if mp.spec.WorkDir != "" {
		cmd.Dir = mp.spec.WorkDir
	}
	cmd.Env = append(os.Environ(), mp.spec.Env...)
	cmd.Stdout = lf
	cmd.Stderr = lf

	if err := cmd.Start(); err != nil {
		lf.Close()
		mp.lastErr = err.Error()
		return fmt.Errorf("start %s: %w", mp.spec.Name, err)
	}

	mp.cmd = cmd
	mp.logFile = lf
	mp.running = true
	mp.stopping = false
	mp.startedAt = time.Now()
	mp.lastErr = ""
	mp.cancelWait = make(chan struct{})

	pidPath := filepath.Join(p.pidDir, mp.spec.Name+".pid")
	_ = os.WriteFile(pidPath, []byte(strconv.Itoa(cmd.Process.Pid)), 0600)

	log.Printf("[svc] started %s (pid=%d, cmd=%s)", mp.spec.Name, cmd.Process.Pid, mp.spec.Command)

	go p.watch(mp, cmd, lf, mp.cancelWait)
	return nil
}

func (p *ProcessSupervisor) watch(mp *managedProc, cmd *exec.Cmd, lf *os.File, cancelCh chan struct{}) {
	err := cmd.Wait()
	_ = lf.Close()

	p.mu.Lock()
	// Ignore stale waiter if replaced
	if mp.cmd != cmd {
		p.mu.Unlock()
		return
	}
	mp.running = false
	mp.cmd = nil
	mp.logFile = nil
	wasStopping := mp.stopping
	wantRun := mp.wantRun && !p.closed
	if err != nil && !wasStopping {
		mp.lastErr = err.Error()
		log.Printf("[svc] %s exited with error: %v", mp.spec.Name, err)
	} else {
		log.Printf("[svc] %s exited", mp.spec.Name)
	}
	_ = os.Remove(filepath.Join(p.pidDir, mp.spec.Name+".pid"))

	if !wantRun || wasStopping {
		p.mu.Unlock()
		return
	}

	// Reset backoff if it stayed healthy for > 60s
	if time.Since(mp.startedAt) > 60*time.Second {
		mp.restarts = 0
	}
	mp.restarts++
	delay := time.Duration(1<<minInt(mp.restarts-1, 5)) * time.Second
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	name := mp.spec.Name
	p.mu.Unlock()

	log.Printf("[svc] scheduling restart of %s in %s (attempt %d)", name, delay, mp.restarts)
	select {
	case <-time.After(delay):
	case <-cancelCh:
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed && mp.wantRun && !mp.running {
		if rerr := p.spawnLocked(mp); rerr != nil {
			log.Printf("[svc] restart failed for %s: %v", name, rerr)
		}
	}
}

func (p *ProcessSupervisor) Stop(name string) error {
	p.mu.Lock()
	mp, ok := p.procs[name]
	if !ok {
		p.mu.Unlock()
		return fmt.Errorf("service %q is not registered", name)
	}
	mp.wantRun = false
	mp.stopping = true
	if mp.cancelWait != nil {
		select {
		case <-mp.cancelWait:
		default:
			close(mp.cancelWait)
		}
	}
	cmd := mp.cmd
	p.mu.Unlock()

	if cmd == nil || cmd.Process == nil {
		return nil
	}

	_ = cmd.Process.Signal(syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		stillRunning := mp.running && mp.cmd == cmd
		p.mu.Unlock()
		if !stillRunning {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	return nil
}

func (p *ProcessSupervisor) Restart(name string) error {
	_ = p.Stop(name)
	time.Sleep(150 * time.Millisecond)
	return p.Start(name)
}

func (p *ProcessSupervisor) Reload(name string) error {
	return p.Restart(name)
}

func (p *ProcessSupervisor) IsActive(name string) (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	mp, ok := p.procs[name]
	if !ok {
		return false, "not-registered"
	}
	if mp.running {
		return true, "active"
	}
	if mp.lastErr != "" {
		return false, "failed"
	}
	return false, "inactive"
}

func (p *ProcessSupervisor) IsEnabled(name string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	mp, ok := p.procs[name]
	return ok && mp.wantRun
}

func (p *ProcessSupervisor) TailLogs(name string, lines int) (string, error) {
	if lines <= 0 {
		lines = 20
	}
	p.mu.Lock()
	logPath := filepath.Join(p.logDir, name+".log")
	if mp, ok := p.procs[name]; ok && mp.spec.LogFile != "" {
		logPath = mp.spec.LogFile
	}
	p.mu.Unlock()

	f, err := os.Open(logPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var all []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		all = append(all, sc.Text())
	}
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n"), sc.Err()
}

func (p *ProcessSupervisor) Shutdown() {
	p.mu.Lock()
	p.closed = true
	names := make([]string, 0, len(p.procs))
	for name := range p.procs {
		names = append(names, name)
	}
	p.mu.Unlock()

	for _, name := range names {
		_ = p.Stop(name)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
