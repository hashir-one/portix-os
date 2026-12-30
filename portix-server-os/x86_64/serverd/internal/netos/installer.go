package netos

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var safeTzRe = regexp.MustCompile(`^[A-Za-z0-9_+/.-]{1,64}$`)

type InstallReq struct {
	Disk     string `json:"disk"`
	Scheme   string `json:"scheme"`
	Hostname string `json:"hostname"`
	Password string `json:"password"`
	Timezone string `json:"timezone"`
	Keymap   string `json:"keymap"`
	Profile  string `json:"profile"`
	Lid      string `json:"lid"`
	GWMode   string `json:"gw_mode"`
}

type InstallStatus struct {
	Running bool     `json:"running"`
	Done    bool     `json:"done"`
	Pct     int      `json:"pct"`
	Phase   string   `json:"phase"`
	Stage   string   `json:"stage"`
	Error   string   `json:"error"`
	Logs    []string `json:"logs"`
}

type InstallerRunner struct {
	mu   sync.Mutex
	st   InstallStatus
	demo bool
}

func NewInstallerRunner(demo bool) *InstallerRunner {
	return &InstallerRunner{demo: demo}
}

func (ir *InstallerRunner) Status() InstallStatus {
	ir.mu.Lock()
	defer ir.mu.Unlock()
	cp := ir.st
	cp.Logs = append([]string(nil), ir.st.Logs...)
	return cp
}

func (ir *InstallerRunner) Start(req InstallReq) error {
	ir.mu.Lock()
	if ir.st.Running {
		ir.mu.Unlock()
		return fmt.Errorf("installation already running")
	}
	if req.Disk == "" || !strings.HasPrefix(req.Disk, "/dev/") || strings.Contains(req.Disk, "..") {
		ir.mu.Unlock()
		return fmt.Errorf("select a valid target disk")
	}
	tz := orDefault(req.Timezone, "Asia/Kolkata")
	if !safeTzRe.MatchString(tz) || strings.Contains(tz, "..") {
		ir.mu.Unlock()
		return fmt.Errorf("invalid timezone")
	}
	if !ir.demo {
		if _, err := os.Stat(filepath.Join("/usr/share/zoneinfo", tz)); err != nil {
			ir.mu.Unlock()
			return fmt.Errorf("timezone not found: %s", tz)
		}
	}
	ir.st = InstallStatus{Running: true, Pct: 2, Stage: "Launching Debian 12 installer backend..."}
	ir.mu.Unlock()

	if ir.demo {
		ir.mu.Lock()
		ir.st = InstallStatus{Running: false, Done: true, Pct: 100, Stage: "Demo installation complete!", Logs: []string{"[  8%] Unmounting target...", "[ 38%] Extracting Debian 12 PortixOS Server...", "[ 86%] Installing dual GRUB2 (MBR + UEFI)...", "[100%] Done!"}}
		ir.mu.Unlock()
		return nil
	}

	go func() {
		args := []string{
			"--disk", req.Disk,
			"--scheme", orDefault(req.Scheme, "mbr"),
			"--hostname", orDefault(req.Hostname, "portix-server"),
			"--tz", tz,
			"--keymap", orDefault(req.Keymap, "us"),
			"--profile", orDefault(req.Profile, "full"),
			"--lid", orDefault(req.Lid, "server"),
			"--gw-mode", orDefault(req.GWMode, "host"),
		}
		if req.Password != "" {
			f, err := os.CreateTemp("", "portix-pw-*")
			if err != nil {
				ir.fail("failed creating temporary password file: " + err.Error())
				return
			}
			_ = f.Chmod(0600)
			if _, werr := f.WriteString(req.Password); werr != nil {
				_ = f.Close()
				_ = os.Remove(f.Name())
				ir.fail("failed writing temporary password file: " + werr.Error())
				return
			}
			_ = f.Close()
			defer os.Remove(f.Name())
			args = append(args, "--password-file", f.Name())
		}
		cmd := exec.Command("/usr/local/bin/portix-install", args...)
		pr, pw := io.Pipe()
		cmd.Stdout = pw
		cmd.Stderr = pw
		if err := cmd.Start(); err != nil {
			_ = pw.Close()
			_ = pr.Close()
			ir.fail(err.Error())
			return
		}
		doneRead := make(chan struct{})
		go func() {
			defer close(doneRead)
			sc := bufio.NewScanner(pr)
			sc.Buffer(make([]byte, 64*1024), 1<<20)
			for sc.Scan() {
				raw := sc.Text()
				ir.mu.Lock()
				ir.ingestLineLocked(raw)
				ir.mu.Unlock()
			}
		}()
		err := cmd.Wait()
		_ = pw.Close()
		<-doneRead
		_ = pr.Close()
		ir.mu.Lock()
		ir.st.Running = false
		ir.st.Done = true
		if err != nil && ir.st.Error == "" {
			ir.st.Error = err.Error()
		}
		if ir.st.Error == "" {
			ir.st.Pct = 100
		}
		ir.mu.Unlock()
	}()
	return nil
}

func (ir *InstallerRunner) fail(msg string) {
	ir.mu.Lock()
	defer ir.mu.Unlock()
	ir.st.Running = false
	ir.st.Done = true
	ir.st.Error = msg
	ir.st.Logs = append(ir.st.Logs, "[ERR] "+msg)
}

func sanitizeJSONLine(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '\t' {
			b.WriteByte(' ')
			continue
		}
		if c < 0x20 || c == 0x7f {
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func (ir *InstallerRunner) ingestLineLocked(raw string) {
	cleaned := sanitizeJSONLine(raw)
	var p struct {
		Pct   int    `json:"pct"`
		Phase string `json:"phase"`
		Stage string `json:"stage"`
		Line  string `json:"line"`
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(cleaned), &p) == nil && p.Stage != "" {
		if p.Pct > ir.st.Pct {
			ir.st.Pct = p.Pct
		}
		if p.Phase != "" {
			ir.st.Phase = p.Phase
		}
		ir.st.Stage = p.Stage
		if p.Error != "" {
			ir.st.Error = p.Error
		}
		if strings.TrimSpace(p.Line) != "" {
			ir.st.Logs = append(ir.st.Logs, fmt.Sprintf("[%3d%%] %s", p.Pct, p.Line))
		}
	} else if strings.TrimSpace(cleaned) != "" {
		ir.st.Logs = append(ir.st.Logs, cleaned)
	}
	if len(ir.st.Logs) > 400 {
		ir.st.Logs = ir.st.Logs[len(ir.st.Logs)-400:]
	}
}

func orDefault(v, d string) string {
	if strings.TrimSpace(v) == "" {
		return d
	}
	return strings.TrimSpace(v)
}
