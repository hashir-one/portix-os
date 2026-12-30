package netos

import (
	"context"
	"encoding/json"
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
	managedServices = []string{
		"portixosd", "portix-panel-tunnel", "portix-apps-tunnel",
		"NetworkManager", "docker", "nginx", "php8.2-fpm", "mariadb",
		"ssh", "fail2ban", "avahi-daemon", "chrony", "acpid",
	}
	safeNameRe = regexp.MustCompile(`^[a-zA-Z0-9._@-]{1,64}$`)
)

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
	desc := map[string]string{
		"portixosd":           "Unified Server, Firewall & NetOS Daemon",
		"portix-panel-tunnel": "Cloudflare Tunnel (Admin Console)",
		"portix-apps-tunnel":  "Cloudflare Tunnel (Hosted Apps)",
		"NetworkManager":      "Multi-Wi-Fi Failover & Link Manager",
		"docker":              "overlay2 Container Runtime",
		"nginx":               "HTTP/HTTPS Reverse Proxy & Sites",
		"php8.2-fpm":          "PHP 8.2 FastCGI (Laravel Ready)",
		"mariadb":             "Relational Database Engine",
		"ssh":                 "OpenSSH Remote Shell",
		"fail2ban":            "SSH Intrusion Prevention",
		"avahi-daemon":        "mDNS Discovery (portix.local)",
		"chrony":              "NTP & RTC Clock Sync",
		"acpid":               "Laptop Lid-Close Protection",
	}
	out := make([]ServiceStatus, 0, len(managedServices))
	for _, s := range managedServices {
		act := exec.Command("systemctl", "is-active", "--quiet", s).Run() == nil
		en := exec.Command("systemctl", "is-enabled", "--quiet", s).Run() == nil
		out = append(out, ServiceStatus{Name: s, Active: act, Enabled: en, Description: desc[s]})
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
	allowed := false
	for _, m := range managedServices {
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
	out, err := exec.Command("systemctl", action, name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func ListContainers(demo bool) []ContainerItem {
	if demo {
		return DemoContainers()
	}
	out, err := exec.Command("docker", "ps", "-a", "--format", "{{json .}}").Output()
	if err != nil {
		return nil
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
	out, err := exec.Command("docker", action, "--", id).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

var (
	nginxRootRe = regexp.MustCompile(`(?m)^\s*root\s+([^;\s]+)\s*;`)
	nginxPHPRe  = regexp.MustCompile(`php([0-9]+\.[0-9]+)-fpm\.sock`)
)

func parseNginxSite(path, fallbackDomain string) SiteItem {
	item := SiteItem{Domain: fallbackDomain, Root: "/var/www/" + fallbackDomain, PHPVersion: "Static", Enabled: true}
	raw, err := os.ReadFile(path)
	if err != nil {
		return item
	}
	s := string(raw)
	if m := nginxRootRe.FindStringSubmatch(s); len(m) == 2 {
		item.Root = m[1]
	}
	if m := nginxPHPRe.FindStringSubmatch(s); len(m) == 2 {
		item.PHPVersion = m[1]
	}
	return item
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
		return nil
	}
	out := []SiteItem{}
	for _, e := range ents {
		name := e.Name()
		if name == "default" {
			continue
		}
		dom := strings.TrimSuffix(name, ".conf")
		out = append(out, parseNginxSite(filepath.Join(dir, name), dom))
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
	b, err := exec.CommandContext(ctx, "mysql", "--batch", "--skip-column-names", "-e", "SHOW DATABASES;").Output()
	if err == nil {
		for _, ln := range strings.Split(string(b), "\n") {
			db := strings.TrimSpace(ln)
			if db == "" || db == "information_schema" || db == "performance_schema" || db == "mysql" || db == "sys" {
				continue
			}
			out = append(out, DBItem{Name: db, Engine: "MariaDB"})
		}
	}
	return out
}

func ListDisks(demo bool) []DiskInfo {
	if demo {
		return DemoDisks()
	}
	out, err := exec.Command("lsblk", "-J", "-b", "-d", "-o", "NAME,PATH,MODEL,SIZE,TRAN").Output()
	if err != nil {
		return nil
	}
	bootSrc, _ := exec.Command("findmnt", "-n", "-o", "SOURCE", "/run/live/medium").Output()
	if len(strings.TrimSpace(string(bootSrc))) == 0 {
		bootSrc, _ = exec.Command("findmnt", "-n", "-o", "SOURCE", "/lib/live/mount/medium").Output()
	}
	if len(strings.TrimSpace(string(bootSrc))) == 0 {
		bootSrc, _ = exec.Command("findmnt", "-n", "-o", "SOURCE", "/").Output()
	}
	bs := strings.TrimSpace(string(bootSrc))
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
		return nil
	}
	res := []DiskInfo{}
	for _, d := range parsed.BlockDevices {
		if strings.HasPrefix(d.Name, "loop") || strings.HasPrefix(d.Name, "zram") || strings.HasPrefix(d.Name, "sr") {
			continue
		}
		p := d.Path
		if p == "" {
			p = "/dev/" + d.Name
		}
		isBoot := false
		if bs != "" && bs == p {
			isBoot = true
		} else if bs != "" && strings.HasPrefix(bs, p) {
			rest := strings.TrimPrefix(bs, p)
			// Only match real partition suffix (/dev/sda1, /dev/nvme0n1p2), NOT /dev/sdaa!
			if len(rest) > 0 && ((rest[0] >= '0' && rest[0] <= '9') || (rest[0] == 'p' && len(rest) > 1 && rest[1] >= '0' && rest[1] <= '9')) {
				isBoot = true
			}
		}
		sm := "N/A"
		if isBoot {
			sm = "BOOT"
		} else if so, serr := exec.Command("smartctl", "-H", "-j", p).Output(); serr == nil {
			var j struct {
				SmartStatus struct {
					Passed bool `json:"passed"`
				} `json:"smart_status"`
			}
			if json.Unmarshal(so, &j) == nil {
				if j.SmartStatus.Passed {
					sm = "PASSED"
				} else {
					sm = "FAIL"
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

func applyCPUGovernor(mode string) {
	want := []string{"schedutil", "ondemand", "powersave"}
	switch mode {
	case "eco":
		want = []string{"powersave", "conservative", "ondemand"}
	case "turbo":
		want = []string{"performance", "schedutil"}
	}
	govDirs, _ := filepath.Glob("/sys/devices/system/cpu/cpu*/cpufreq")
	for _, d := range govDirs {
		availRaw, err := os.ReadFile(filepath.Join(d, "scaling_available_governors"))
		if err != nil {
			continue
		}
		avail := strings.Fields(string(availRaw))
		for _, g := range want {
			found := false
			for _, a := range avail {
				if a == g {
					found = true
					break
				}
			}
			if found {
				_ = os.WriteFile(filepath.Join(d, "scaling_governor"), []byte(g), 0644)
				break
			}
		}
	}
}

func updateEtcHosts(newHost string) {
	raw, err := os.ReadFile("/etc/hosts")
	if err != nil {
		return
	}
	lines := strings.Split(string(raw), "\n")
	updatedV4, updatedV6 := false, false
	for i, ln := range lines {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "127.0.0.1") && !updatedV4 {
			lines[i] = fmt.Sprintf("127.0.0.1   localhost %s portix.local", newHost)
			updatedV4 = true
		} else if strings.HasPrefix(trim, "::1") && !updatedV6 {
			lines[i] = fmt.Sprintf("::1         localhost %s", newHost)
			updatedV6 = true
		}
	}
	if !updatedV4 {
		lines = append(lines, fmt.Sprintf("127.0.0.1   localhost %s portix.local", newHost))
	}
	_ = os.WriteFile("/etc/hosts", []byte(strings.Join(lines, "\n")), 0644)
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
		if err := exec.Command("/usr/local/bin/portix-lid").Run(); err != nil {
			return fmt.Errorf("apply lid policy: %w", err)
		}
	case "power":
		if val != "eco" && val != "balanced" && val != "turbo" {
			return fmt.Errorf("invalid power mode")
		}
		if err := os.WriteFile("/etc/portix/power-mode", []byte(val+"\n"), 0644); err != nil {
			return err
		}
		applyCPUGovernor(val)
	case "brightness":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid brightness")
		}
		n = max(10, min(100, n))
		if err := os.WriteFile("/etc/portix/screen-brightness", []byte(fmt.Sprintf("%d\n", n)), 0644); err != nil {
			return err
		}
		_ = exec.Command("/usr/local/bin/portix-lid").Run()
	case "hostname":
		clean := regexp.MustCompile(`[^A-Za-z0-9-]`).ReplaceAllString(val, "")
		if len(clean) == 0 || len(clean) > 32 {
			return fmt.Errorf("invalid hostname")
		}
		if err := os.WriteFile("/etc/hostname", []byte(clean+"\n"), 0644); err != nil {
			return err
		}
		updateEtcHosts(clean)
		if out, err := exec.Command("hostnamectl", "set-hostname", clean).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
	case "reboot":
		return exec.Command("systemctl", "reboot").Start()
	case "poweroff":
		return exec.Command("systemctl", "poweroff").Start()
	default:
		return fmt.Errorf("unknown setting")
	}
	return nil
}
