package netos

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	safeTzRe      = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9_+/.-]{0,63}$`)
	wholeDiskRe   = regexp.MustCompile(`^/dev/(sd[a-z]+|vd[a-z]+|xvd[a-z]+|nvme[0-9]+n[0-9]+|mmcblk[0-9]+)$`)
	safeHostRe    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,30}[A-Za-z0-9])?$`)
	safeKeymapRe  = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]{1,8})?$`)
	ErrInstallBusy = errors.New("installation already running")
)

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

func validateInstallReq(req InstallReq, demo bool) (disk, scheme, hostname, tz, keymap, profile, lid, gwMode string, err error) {
	disk = strings.TrimSpace(req.Disk)
	if !wholeDiskRe.MatchString(disk) {
		return "", "", "", "", "", "", "", "", fmt.Errorf("select a valid whole target disk (not a partition)")
	}
	scheme = strings.ToLower(orDefault(req.Scheme, "mbr"))
	if scheme != "mbr" && scheme != "gpt" {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid partition scheme (must be mbr or gpt)")
	}
	hostname = orDefault(req.Hostname, "portix-server")
	if !safeHostRe.MatchString(hostname) {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid hostname (use letters, digits, and inner hyphens, max 32 chars)")
	}
	if strings.ContainsAny(req.Password, "\r\n\x00") {
		return "", "", "", "", "", "", "", "", fmt.Errorf("password must not contain newline or null characters")
	}
	tz = orDefault(req.Timezone, "Asia/Kolkata")
	if !safeTzRe.MatchString(tz) || strings.Contains(tz, "..") {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid timezone")
	}
	keymap = strings.ToLower(orDefault(req.Keymap, "us"))
	if !safeKeymapRe.MatchString(keymap) {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid keymap")
	}
	profile = strings.ToLower(orDefault(req.Profile, "full"))
	if profile != "full" && profile != "minimal" {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid install profile")
	}
	lid = strings.ToLower(orDefault(req.Lid, "server"))
	if lid != "server" && lid != "ignore" && lid != "suspend" {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid lid policy")
	}
	gwMode = strings.ToLower(orDefault(req.GWMode, "host"))
	if gwMode != "host" && gwMode != "single-nic-gw" && gwMode != "dual-nic-gw" {
		return "", "", "", "", "", "", "", "", fmt.Errorf("invalid gateway mode")
	}
	if !demo {
		info, serr := os.Stat(filepath.Join("/usr/share/zoneinfo", tz))
		if serr != nil || info.IsDir() {
			return "", "", "", "", "", "", "", "", fmt.Errorf("timezone not found: %s", tz)
		}
		if tOut, terr := exec.Command("lsblk", "-dn", "-o", "TYPE", disk).Output(); terr != nil || strings.TrimSpace(string(tOut)) != "disk" {
			return "", "", "", "", "", "", "", "", fmt.Errorf("target %s is not a valid whole block disk", disk)
		}
		for _, d := range ListDisks(false) {
			if d.Path == disk && d.IsBoot {
				return "", "", "", "", "", "", "", "", fmt.Errorf("refusing to erase active boot disk %s", disk)
			}
		}
	}
	return disk, scheme, hostname, tz, keymap, profile, lid, gwMode, nil
}

func (ir *InstallerRunner) Start(req InstallReq) error {
	disk, scheme, hostname, tz, keymap, profile, lid, gwMode, err := validateInstallReq(req, ir.demo)
	if err != nil {
		return err
	}
	ir.mu.Lock()
	if ir.st.Running {
		ir.mu.Unlock()
		return ErrInstallBusy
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
			"--disk", disk,
			"--scheme", scheme,
			"--hostname", hostname,
			"--tz", tz,
			"--keymap", keymap,
			"--profile", profile,
			"--lid", lid,
			"--gw-mode", gwMode,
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
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/local/bin/portix-install", args...)
		cmd.WaitDelay = 3 * time.Second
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
			defer pr.Close()
			// Use bufio.Reader with bounded line truncation so >1 MiB lines NEVER deadlock io.Pipe!
			const maxLine = 64 * 1024
			rd := bufio.NewReaderSize(pr, 32*1024)
			var buf []byte
			for {
				frag, isPrefix, rerr := rd.ReadLine()
				if len(frag) > 0 {
					if len(buf) < maxLine {
						rem := maxLine - len(buf)
						if len(frag) > rem {
							buf = append(buf, frag[:rem]...)
						} else {
							buf = append(buf, frag...)
						}
					}
					if !isPrefix {
						ir.mu.Lock()
						ir.ingestLineLocked(string(buf))
						ir.mu.Unlock()
						buf = buf[:0]
					}
				}
				if rerr != nil {
					if len(buf) > 0 {
						ir.mu.Lock()
						ir.ingestLineLocked(string(buf))
						ir.mu.Unlock()
					}
					return
				}
			}
		}()
		waitErr := cmd.Wait()
		_ = pw.Close()
		<-doneRead
		ir.mu.Lock()
		ir.st.Running = false
		ir.st.Done = true
		if waitErr != nil && ir.st.Error == "" {
			ir.st.Error = waitErr.Error()
			ir.st.Logs = append(ir.st.Logs, "[ERR] "+waitErr.Error())
			if len(ir.st.Logs) > 400 {
				ir.st.Logs = ir.st.Logs[len(ir.st.Logs)-400:]
			}
		}
		if ir.st.Error == "" {
			ir.st.Pct = 100
			ir.st.Stage = "Installation complete — ready to reboot!"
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
	if json.Unmarshal([]byte(cleaned), &p) == nil && (p.Stage != "" || p.Error != "" || p.Line != "") {
		pct := p.Pct
		if pct > 100 {
			pct = 100
		}
		if pct > ir.st.Pct {
			ir.st.Pct = pct
		}
		if p.Phase != "" {
			ir.st.Phase = p.Phase
		}
		if p.Stage != "" {
			ir.st.Stage = p.Stage
		}
		if p.Error != "" {
			ir.st.Error = p.Error
			if strings.TrimSpace(p.Line) == "" {
				ir.st.Logs = append(ir.st.Logs, "[ERR] "+p.Error)
			}
		}
		if strings.TrimSpace(p.Line) != "" {
			if pct < 0 {
				pct = 0
			}
			ir.st.Logs = append(ir.st.Logs, fmt.Sprintf("[%3d%%] %s", pct, p.Line))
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
