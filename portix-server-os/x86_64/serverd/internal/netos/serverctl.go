package netos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	baseManagedServices = []string{
		"portixosd", "portix-panel-tunnel", "portix-apps-tunnel",
		"NetworkManager", "docker", "nginx", "mariadb",
		"ssh", "fail2ban", "avahi-daemon", "chrony", "acpid",
	}
	safeNameRe = regexp.MustCompile(`^[a-zA-Z0-9._@-]{1,64}$`)
)

func detectPHPFPMService() string {
	for _, v := range []string{"8.4", "8.3", "8.2", "8.1"} {
		unit := "php" + v + "-fpm"
		if _, err := os.Stat("/lib/systemd/system/" + unit + ".service"); err == nil {
			return unit
		}
		if _, err := os.Stat("/etc/systemd/system/" + unit + ".service"); err == nil {
			return unit
		}
	}
	return "php8.2-fpm"
}

func currentManagedServices() []string {
	php := detectPHPFPMService()
	out := make([]string, 0, len(baseManagedServices)+1)
	for _, s := range baseManagedServices {
		out = append(out, s)
		if s == "nginx" {
			out = append(out, php)
		}
	}
	return out
}

type ServiceStatus struct {
	Name        string `json:"name"`
	Active      bool   `json:"active"`
	Enabled     bool   `json:"enabled"`
	Description string `json:"description"`
}

type ContainerItem struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	Status string `json:"status"`
	State  string `json:"state"`
	Ports  string `json:"ports"`
}

type SiteItem struct {
	Domain     string `json:"domain"`
	Root       string `json:"root"`
	PHPVersion string `json:"php_version"`
	Enabled    bool   `json:"enabled"`
}

type DBItem struct {
	Name   string `json:"name"`
	Engine string `json:"engine"`
	Status string `json:"status,omitempty"`
}

type DiskInfo struct {
	Path      string  `json:"path"`
	Model     string  `json:"model"`
	SizeGB    float64 `json:"size_gb"`
	Transport string  `json:"transport"`
	Smart     string  `json:"smart"`
	IsBoot    bool    `json:"is_boot"`
}

func ListServices(demo bool) []ServiceStatus {
	if demo {
		return DemoServices()
	}
	phpSvc := detectPHPFPMService()
	desc := map[string]string{
		"portixosd":           "Unified Server, Firewall & NetOS Daemon",
		"portix-panel-tunnel": "Cloudflare Tunnel (Admin Console)",
		"portix-apps-tunnel":  "Cloudflare Tunnel (Hosted Apps)",
		"NetworkManager":      "Multi-Wi-Fi Failover & Link Manager",
		"docker":              "overlay2 Container Runtime",
		"nginx":               "HTTP/HTTPS Reverse Proxy & Sites",
		phpSvc:                "PHP FastCGI (Laravel Ready)",
		"mariadb":             "Relational Database Engine",
		"ssh":                 "OpenSSH Remote Shell",
		"fail2ban":            "SSH Intrusion Prevention",
		"avahi-daemon":        "mDNS Discovery (portix.local)",
		"chrony":              "NTP & RTC Clock Sync",
		"acpid":               "Laptop Lid-Close Protection",
	}
	svcs := currentManagedServices()
	args := append([]string{"show", "--property=Id,ActiveState,UnitFileState", "--"}, svcs...)
	out := make([]ServiceStatus, 0, len(svcs))
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err == nil {
		activeMap := map[string]bool{}
		enabledMap := map[string]bool{}
		for _, block := range strings.Split(string(raw), "\n\n") {
			var id, act, en string
			for _, ln := range strings.Split(block, "\n") {
				if k, v, ok := strings.Cut(ln, "="); ok {
					switch k {
					case "Id":
						id = strings.TrimSuffix(strings.TrimSpace(v), ".service")
					case "ActiveState":
						act = strings.TrimSpace(v)
					case "UnitFileState":
						en = strings.TrimSpace(v)
					}
				}
			}
			if id != "" {
				activeMap[id] = act == "active"
				enabledMap[id] = en == "enabled" || en == "enabled-runtime" || en == "static"
			}
		}
		for _, s := range svcs {
			out = append(out, ServiceStatus{Name: s, Active: activeMap[s], Enabled: enabledMap[s], Description: desc[s]})
		}
		return out
	}
	for _, s := range svcs {
		out = append(out, ServiceStatus{Name: s, Active: false, Enabled: false, Description: desc[s]})
	}
	return out
}

func ControlService(name, action string, demo bool) error {
	if !safeNameRe.MatchString(name) {
		return fmt.Errorf("invalid service name")
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("invalid action")
	}
	if name == "portixosd" && action == "stop" {
		return fmt.Errorf("stopping portixosd would lock out this console; use restart instead")
	}
	allowed := false
	for _, m := range currentManagedServices() {
		if m == name {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("service not allowlisted")
	}
	if demo {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "systemctl", action, name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func ListContainers(demo bool) []ContainerItem {
	if demo {
		return DemoContainers()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "ps", "-a", "--format", "{{json .}}").Output()
	if err != nil {
		return []ContainerItem{}
	}
	res := []ContainerItem{}
	for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if ln == "" {
			continue
		}
		var raw struct {
			ID     string `json:"ID"`
			Names  string `json:"Names"`
			Image  string `json:"Image"`
			Status string `json:"Status"`
			State  string `json:"State"`
			Ports  string `json:"Ports"`
		}
		if json.Unmarshal([]byte(ln), &raw) == nil {
			res = append(res, ContainerItem{ID: raw.ID, Name: raw.Names, Image: raw.Image, Status: raw.Status, State: raw.State, Ports: raw.Ports})
		}
	}
	return res
}

func DockerAction(id, action string, demo bool) error {
	if !safeNameRe.MatchString(id) || strings.HasPrefix(id, "-") {
		return fmt.Errorf("invalid container id")
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("invalid action")
	}
	if demo {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", action, "--", id).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

var (
	nginxRootRe       = regexp.MustCompile(`^\s*root\s+([^;\s]+)\s*;`)
	nginxServerNameRe = regexp.MustCompile(`^\s*server_name\s+([^;]+);`)
	nginxPHPRe        = regexp.MustCompile(`php([0-9]+\.[0-9]+)-fpm\.sock`)
	nginxGenericPHPRe = regexp.MustCompile(`php-fpm\.sock|127\.0\.0\.1:9000`)
)

func parseNginxSite(path, fallbackDomain string) (SiteItem, bool) {
	item := SiteItem{Domain: fallbackDomain, Root: "/var/www/" + fallbackDomain, PHPVersion: "Static", Enabled: true}
	raw, err := os.ReadFile(path)
	if err != nil {
		return item, false
	}
	depth := 0
	foundRoot := false
	for _, rawLn := range strings.Split(string(raw), "\n") {
		if idx := strings.IndexByte(rawLn, '#'); idx >= 0 {
			rawLn = rawLn[:idx]
		}
		ln := strings.TrimSpace(rawLn)
		if ln == "" {
			continue
		}
		// Top-level server{} block is depth == 1 (avoid matching nested location /.well-known root directives!)
		if depth == 1 && !foundRoot {
			if m := nginxRootRe.FindStringSubmatch(ln); len(m) == 2 {
				item.Root = m[1]
				foundRoot = true
			}
		}
		if depth == 1 && item.Domain == fallbackDomain {
			if m := nginxServerNameRe.FindStringSubmatch(ln); len(m) == 2 {
				names := strings.Fields(m[1])
				if len(names) > 0 && names[0] != "_" {
					item.Domain = names[0]
				}
			}
		}
		if item.PHPVersion == "Static" {
			if m := nginxPHPRe.FindStringSubmatch(ln); len(m) == 2 {
				item.PHPVersion = m[1]
			} else if nginxGenericPHPRe.MatchString(ln) {
				item.PHPVersion = "FPM"
			}
		}
		depth += strings.Count(ln, "{") - strings.Count(ln, "}")
		if depth < 0 {
			depth = 0
		}
	}
	return item, true
}

func ListSites(demo bool) []SiteItem {
	if demo {
		return []SiteItem{
			{Domain: "app.hashir.one", Root: "/var/www/app.hashir.one/public", PHPVersion: "8.2", Enabled: true},
			{Domain: "docs.hashir.one", Root: "/var/www/docs.hashir.one", PHPVersion: "Static", Enabled: true},
		}
	}
	const dir = "/etc/nginx/sites-enabled"
	ents, err := os.ReadDir(dir)
	if err != nil {
		return []SiteItem{}
	}
	out := []SiteItem{}
	for _, e := range ents {
		name := e.Name()
		if name == "default" || e.IsDir() {
			continue
		}
		dom := strings.TrimSuffix(name, ".conf")
		if item, ok := parseNginxSite(filepath.Join(dir, name), dom); ok {
			out = append(out, item)
		}
	}
	return out
}

func ListDatabases(demo bool) []DBItem {
	if demo {
		return []DBItem{
			{Name: "portix_apps", Engine: "MariaDB"},
			{Name: "laravel_prod", Engine: "MariaDB"},
			{Name: "portix.db", Engine: "SQLite WAL"},
		}
	}
	out := []DBItem{{Name: "portix.db", Engine: "SQLite WAL"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := "mariadb"
	if _, err := exec.LookPath(bin); err != nil {
		bin = "mysql"
	}
	b, err := exec.CommandContext(ctx, bin, "--batch", "--skip-column-names", "-e", "SHOW DATABASES;").Output()
	if err != nil {
		out = append(out, DBItem{Name: "(MariaDB unavailable)", Engine: "MariaDB", Status: err.Error()})
		return out
	}
	for _, ln := range strings.Split(string(b), "\n") {
		db := strings.TrimSpace(ln)
		if db == "" || db == "information_schema" || db == "performance_schema" || db == "mysql" || db == "sys" {
			continue
		}
		out = append(out, DBItem{Name: db, Engine: "MariaDB"})
	}
	return out
}

func matchesBootDisk(devPath, mountSrc string) bool {
	if mountSrc == "" {
		return false
	}
	if mountSrc == devPath {
		return true
	}
	if strings.HasPrefix(mountSrc, devPath) {
		rest := strings.TrimPrefix(mountSrc, devPath)
		if len(rest) > 0 && ((rest[0] >= '0' && rest[0] <= '9') || (rest[0] == 'p' && len(rest) > 1 && rest[1] >= '0' && rest[1] <= '9')) {
			return true
		}
	}
	return false
}

func ListDisks(demo bool) []DiskInfo {
	if demo {
		return DemoDisks()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsblk", "-J", "-b", "-d", "-o", "NAME,PATH,MODEL,SIZE,TRAN").Output()
	if err != nil {
		return []DiskInfo{}
	}
	var bootSources []string
	for _, mp := range []string{"/run/live/medium", "/lib/live/mount/medium", "/usr/lib/live/mount/medium", "/boot", "/"} {
		mctx, mcancel := context.WithTimeout(context.Background(), 2*time.Second)
		bs, _ := exec.CommandContext(mctx, "findmnt", "-n", "-o", "SOURCE", mp).Output()
		mcancel()
		s := strings.TrimSpace(string(bs))
		if s == "" || !strings.HasPrefix(s, "/dev/") {
			continue
		}
		bootSources = append(bootSources, s)
		if pk, perr := exec.Command("lsblk", "-no", "PKNAME", s).Output(); perr == nil {
			for _, pkn := range strings.Fields(string(pk)) {
				bootSources = append(bootSources, "/dev/"+pkn)
			}
		}
	}
	var parsed struct {
		BlockDevices []struct {
			Name  string `json:"name"`
			Path  string `json:"path"`
			Model string `json:"model"`
			Size  int64  `json:"size"`
			Tran  string `json:"tran"`
		} `json:"blockdevices"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return []DiskInfo{}
	}
	res := []DiskInfo{}
	for _, d := range parsed.BlockDevices {
		skip := false
		for _, pfx := range []string{"loop", "zram", "sr", "ram", "fd", "nbd"} {
			if strings.HasPrefix(d.Name, pfx) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		p := d.Path
		if p == "" {
			p = "/dev/" + d.Name
		}
		isBoot := false
		for _, bs := range bootSources {
			if matchesBootDisk(p, bs) {
				isBoot = true
				break
			}
		}
		sm := "N/A"
		if isBoot {
			sm = "BOOT"
		} else {
			sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
			so, serr := exec.CommandContext(sctx, "smartctl", "-H", "-j", p).Output()
			scancel()
			// smartctl uses exit-code bitmasks (e.g. bit 3 = 8 for DISK FAILING) while still printing valid JSON!
			fatal := false
			if serr != nil {
				var ee *exec.ExitError
				if errors.As(serr, &ee) && (ee.ExitCode() == 1 || ee.ExitCode() == 2) {
					fatal = true
				}
			}
			if !fatal && len(so) > 0 {
				var j struct {
					SmartStatus *struct {
						Passed bool `json:"passed"`
					} `json:"smart_status"`
				}
				if json.Unmarshal(so, &j) == nil && j.SmartStatus != nil {
					if j.SmartStatus.Passed {
						sm = "PASSED"
					} else {
						sm = "FAIL"
					}
				}
			}
		}
		res = append(res, DiskInfo{
			Path: p, Model: strings.TrimSpace(d.Model), SizeGB: float64(d.Size) / float64(1<<30),
			Transport: strings.ToUpper(d.Tran), Smart: sm, IsBoot: isBoot,
		})
	}
	return res
}

func applyCPUGovernor(mode string) bool {
	want := []string{"schedutil", "ondemand", "powersave"}
	epp := "balance_performance"
	switch mode {
	case "eco":
		want = []string{"powersave", "conservative", "ondemand"}
		epp = "power"
	case "turbo":
		want = []string{"performance", "schedutil"}
		epp = "performance"
	}
	applied := false
	govDirs, _ := filepath.Glob("/sys/devices/system/cpu/cpu*/cpufreq")
	for _, d := range govDirs {
		if availRaw, err := os.ReadFile(filepath.Join(d, "scaling_available_governors")); err == nil {
			avail := strings.Fields(string(availRaw))
			for _, g := range want {
				for _, a := range avail {
					if a == g {
						if os.WriteFile(filepath.Join(d, "scaling_governor"), []byte(g), 0644) == nil {
							applied = true
						}
						goto wroteGov
					}
				}
			}
		}
	wroteGov:
		if eppRaw, err := os.ReadFile(filepath.Join(d, "energy_performance_available_preferences")); err == nil {
			for _, a := range strings.Fields(string(eppRaw)) {
				if a == epp {
					if os.WriteFile(filepath.Join(d, "energy_performance_preference"), []byte(epp), 0644) == nil {
						applied = true
					}
					break
				}
			}
		}
	}
	return applied
}

func updateEtcHosts(newHost string) error {
	raw, err := os.ReadFile("/etc/hosts")
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	updatedV4, updatedV6 := false, false
	for i, ln := range lines {
		f := strings.Fields(ln)
		if len(f) == 0 {
			continue
		}
		if f[0] == "127.0.0.1" && !updatedV4 {
			lines[i] = fmt.Sprintf("127.0.0.1   localhost %s portix.local", newHost)
			updatedV4 = true
		} else if f[0] == "::1" && !updatedV6 {
			lines[i] = fmt.Sprintf("::1         localhost %s", newHost)
			updatedV6 = true
		}
	}
	if !updatedV4 {
		lines = append(lines, fmt.Sprintf("127.0.0.1   localhost %s portix.local", newHost))
	}
	return os.WriteFile("/etc/hosts", []byte(strings.Join(lines, "\n")), 0644)
}

func triggerSystemPower(action string) error {
	if action != "reboot" && action != "poweroff" {
		return fmt.Errorf("invalid power action %q", action)
	}
	unit := fmt.Sprintf("portix-power-%s-%d", action, time.Now().UnixNano())
	script := fmt.Sprintf("sleep 0.3; sync; exec systemctl --no-block %s", action)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "systemd-run", "--no-block", "--unit="+unit, "/bin/sh", "-c", script).Run(); err == nil {
		return nil
	}
	// Fallback when systemd-run is unavailable (still non-blocking so HTTP 200 flushes).
	cmd := exec.Command("systemctl", "--no-block", action)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func ApplyPowerSetting(key, val string, demo bool) error {
	if demo {
		return nil
	}
	_ = os.MkdirAll("/etc/portix", 0755)
	switch key {
	case "lid":
		if val != "server" && val != "ignore" && val != "suspend" {
			return fmt.Errorf("invalid lid policy")
		}
		if err := os.WriteFile("/etc/portix/lid-policy", []byte(val+"\n"), 0644); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := exec.CommandContext(ctx, "/usr/local/bin/portix-lid").Run(); err != nil {
			return fmt.Errorf("apply lid policy: %w", err)
		}
	case "power":
		if val != "eco" && val != "balanced" && val != "turbo" {
			return fmt.Errorf("invalid power mode")
		}
		if err := os.WriteFile("/etc/portix/power-mode", []byte(val+"\n"), 0644); err != nil {
			return err
		}
		_ = applyCPUGovernor(val)
	case "brightness":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid brightness")
		}
		n = max(10, min(100, n))
		if err := os.WriteFile("/etc/portix/screen-brightness", []byte(fmt.Sprintf("%d\n", n)), 0644); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = exec.CommandContext(ctx, "/usr/local/bin/portix-lid").Run()
	case "hostname":
		clean := strings.TrimSpace(val)
		if !safeHostRe.MatchString(clean) {
			return fmt.Errorf("invalid hostname (letters, digits, inner hyphens only; 1-32 chars)")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "hostnamectl", "set-hostname", "--", clean).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		if err := os.WriteFile("/etc/hostname", []byte(clean+"\n"), 0644); err != nil {
			return err
		}
		if err := updateEtcHosts(clean); err != nil {
			return err
		}
	case "reboot":
		return triggerSystemPower("reboot")
	case "poweroff":
		return triggerSystemPower("poweroff")
	default:
		return fmt.Errorf("unknown setting")
	}
	return nil
}
