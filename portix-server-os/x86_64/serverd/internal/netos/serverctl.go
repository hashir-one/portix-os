package netos

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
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
	if !safeNameRe.MatchString(id) {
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
	out, err := exec.Command("docker", action, id).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func ListSites(demo bool) []SiteItem {
	if demo {
		return []SiteItem{
			{Domain: "app.hashir.one", Root: "/var/www/app.hashir.one/public", PHPVersion: "8.2", Enabled: true},
			{Domain: "docs.hashir.one", Root: "/var/www/docs.hashir.one", PHPVersion: "Static", Enabled: true},
		}
	}
	ents, err := os.ReadDir("/etc/nginx/sites-enabled")
	if err != nil {
		return nil
	}
	out := []SiteItem{}
	for _, e := range ents {
		name := e.Name()
		if name == "default" {
			continue
		}
		out = append(out, SiteItem{Domain: strings.TrimSuffix(name, ".conf"), Root: "/var/www/" + strings.TrimSuffix(name, ".conf"), PHPVersion: "8.2", Enabled: true})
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
	b, err := exec.Command("mysql", "-N", "-e", "SHOW DATABASES;").Output()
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
		isBoot := bs != "" && strings.HasPrefix(bs, p)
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
		_ = os.WriteFile("/etc/portix/lid-policy", []byte(val+"\n"), 0644)
		_ = exec.Command("/usr/local/bin/portix-lid").Run()
	case "power":
		if val != "eco" && val != "balanced" && val != "turbo" {
			return fmt.Errorf("invalid power mode")
		}
		_ = os.WriteFile("/etc/portix/power-mode", []byte(val+"\n"), 0644)
	case "brightness":
		n, err := strconv.Atoi(val)
		if err != nil {
			return fmt.Errorf("invalid brightness")
		}
		n = max(10, min(100, n))
		_ = os.WriteFile("/etc/portix/screen-brightness", []byte(fmt.Sprintf("%d\n", n)), 0644)
		_ = exec.Command("/usr/local/bin/portix-lid").Run()
	case "hostname":
		clean := regexp.MustCompile(`[^A-Za-z0-9-]`).ReplaceAllString(val, "")
		if len(clean) == 0 || len(clean) > 32 {
			return fmt.Errorf("invalid hostname")
		}
		_ = os.WriteFile("/etc/hostname", []byte(clean+"\n"), 0644)
		_ = exec.Command("hostnamectl", "set-hostname", clean).Run()
	case "reboot":
		_ = exec.Command("systemctl", "reboot").Start()
	case "poweroff":
		_ = exec.Command("systemctl", "poweroff").Start()
	default:
		return fmt.Errorf("unknown setting")
	}
	return nil
}
