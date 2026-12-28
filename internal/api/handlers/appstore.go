package handlers

import (
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/sites"
	"github.com/gin-gonic/gin"
)

var (
	apkNameRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,63}$`)
	apkQueryRe = regexp.MustCompile(`^[a-zA-Z0-9._+-]{2,48}$`)
)

// Protected packages that must never be uninstalled from the App Store UI.
var protectedPackages = map[string]bool{
	"alpine-base": true, "alpine-baselayout": true, "alpine-keys": true,
	"apk-tools": true, "busybox": true, "musl": true, "openrc": true,
	"openssh": true, "openssh-server": true, "nginx": true,
	"mariadb": true, "mariadb-client": true, "mariadb-server-utils": true,
	"ca-certificates": true, "iptables-legacy": true, "fail2ban": true,
	"portix": true, "docker": true, "chrony": true,
}

// StoreItem describes a curated package or runtime in the Portix App Store.
type StoreItem struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Category      string   `json:"category"` // php, php-ext, db, runtime, tool
	Description   string   `json:"description"`
	Packages      []string `json:"packages"`
	Service       string   `json:"service,omitempty"`
	PHPVersion    string   `json:"php_version,omitempty"`
	ExtSuffix     string   `json:"ext_suffix,omitempty"` // if set, resolved against selected php_version
	RamNote       string   `json:"ram_note,omitempty"`
	Warning       string   `json:"warning,omitempty"`
	Protected     bool     `json:"protected,omitempty"`
	Installed     bool     `json:"installed"`
	ServiceStatus string   `json:"service_status,omitempty"`
	Version       string   `json:"version,omitempty"`
}

// AppStoreHandler serves the aaPanel-style Alpine package & PHP extension store.
type AppStoreHandler struct {
	mu sync.Mutex
}

// NewAppStoreHandler creates a new AppStoreHandler.
func NewAppStoreHandler() *AppStoreHandler {
	return &AppStoreHandler{}
}

func curatedCatalog() []StoreItem {
	return []StoreItem{
		// PHP Runtimes
		{ID: "php-8.2", Name: "PHP 8.2 + FPM", Category: "php", Description: "Legacy Laravel 9/10 & WordPress compatibility runtime (ondemand pool)", Packages: []string{"php82", "php82-fpm"}, Service: "php-fpm82", PHPVersion: "8.2", RamNote: "~25 MB idle"},
		{ID: "php-8.3", Name: "PHP 8.3 + FPM", Category: "php", Description: "Default recommended runtime for Laravel 11/12, WordPress & modern PHP", Packages: []string{"php83", "php83-fpm"}, Service: "php-fpm83", PHPVersion: "8.3", RamNote: "~25 MB idle", Protected: true},
		{ID: "php-8.4", Name: "PHP 8.4 + FPM", Category: "php", Description: "Latest PHP 8.4 release with property hooks & performance upgrades", Packages: []string{"php84", "php84-fpm"}, Service: "php-fpm84", PHPVersion: "8.4", RamNote: "~25 MB idle"},

		// PHP Extensions (resolved dynamically to phpXX-<ext_suffix>)
		{ID: "ext-gd", Name: "GD Graphics", Category: "php-ext", ExtSuffix: "gd", Description: "Resize, crop & generate thumbnails (JPEG/PNG/WebP)"},
		{ID: "ext-intl", Name: "Intl (i18n)", Category: "php-ext", ExtSuffix: "intl", Description: "Locale formatting, currencies & Laravel/Filament requirement"},
		{ID: "ext-zip", Name: "Zip Archive", Category: "php-ext", ExtSuffix: "zip", Description: "Read/write .zip archives (required by Composer & WordPress)"},
		{ID: "ext-bcmath", Name: "BCMath", Category: "php-ext", ExtSuffix: "bcmath", Description: "Arbitrary-precision math (ecommerce & billing apps)"},
		{ID: "ext-exif", Name: "EXIF Metadata", Category: "php-ext", ExtSuffix: "exif", Description: "Read camera & orientation metadata from uploaded images"},
		{ID: "ext-soap", Name: "SOAP Client", Category: "php-ext", ExtSuffix: "soap", Description: "SOAP XML APIs & legacy payment/shipping gateways"},
		{ID: "ext-sodium", Name: "Libsodium", Category: "php-ext", ExtSuffix: "sodium", Description: "Modern authenticated encryption & password hashing"},
		{ID: "ext-gmp", Name: "GMP Math", Category: "php-ext", ExtSuffix: "gmp", Description: "Large-integer crypto math (WebPush / JWT libs)"},
		{ID: "ext-ldap", Name: "LDAP Auth", Category: "php-ext", ExtSuffix: "ldap", Description: "Directory authentication for enterprise apps"},
		{ID: "ext-imap", Name: "IMAP Mail", Category: "php-ext", ExtSuffix: "imap", Description: "Fetch & parse mailboxes directly in PHP"},
		{ID: "ext-opcache", Name: "OPcache", Category: "php-ext", ExtSuffix: "opcache", Description: "Bytecode caching for 2–4× faster Laravel & WordPress response"},
		{ID: "ext-redis", Name: "Redis (PECL)", Category: "php-ext", ExtSuffix: "pecl-redis", Description: "Fast Redis cache, sessions & queue driver for PHP"},
		{ID: "ext-imagick", Name: "ImageMagick (PECL)", Category: "php-ext", ExtSuffix: "pecl-imagick", Description: "Advanced image/PDF processing extension"},
		{ID: "ext-apcu", Name: "APCu Cache", Category: "php-ext", ExtSuffix: "pecl-apcu", Description: "In-memory key/value cache inside PHP-FPM"},
		{ID: "ext-memcached", Name: "Memcached (PECL)", Category: "php-ext", ExtSuffix: "pecl-memcached", Description: "Client extension for Memcached memory caching"},
		{ID: "ext-mongodb", Name: "MongoDB (PECL)", Category: "php-ext", ExtSuffix: "pecl-mongodb", Description: "MongoDB driver for PHP apps"},
		{ID: "ext-yaml", Name: "YAML (PECL)", Category: "php-ext", ExtSuffix: "pecl-yaml", Description: "Fast native YAML parser & emitter"},
		{ID: "ext-xdebug", Name: "Xdebug", Category: "php-ext", ExtSuffix: "pecl-xdebug", Description: "Debugging & profiling (keep off in production)", Warning: "Adds CPU overhead when enabled."},

		// Databases & Caching
		{ID: "redis", Name: "Redis Server", Category: "db", Description: "In-memory cache, sessions & Laravel queue broker", Packages: []string{"redis"}, Service: "redis", RamNote: "~10–40 MB"},
		{ID: "memcached", Name: "Memcached", Category: "db", Description: "Lightweight distributed memory object caching daemon", Packages: []string{"memcached"}, Service: "memcached", RamNote: "~8–32 MB"},
		{ID: "sqlite", Name: "SQLite3 CLI", Category: "db", Description: "Command-line SQLite inspector & backup helper", Packages: []string{"sqlite"}, RamNote: "CLI only"},
		{ID: "postgresql17", Name: "PostgreSQL 17", Category: "db", Description: "Full relational database engine alongside MariaDB", Packages: []string{"postgresql17"}, Service: "postgresql", RamNote: "~80–180 MB", Warning: "Heavy on 1.8 GB RAM devices — enable only if needed."},

		// Runtimes & Dev Tools
		{ID: "nodejs", Name: "Node.js 22 + npm", Category: "runtime", Description: "Build Vite/Next/React assets or run JS workers", Packages: []string{"nodejs", "npm"}, RamNote: "~40–150 MB when running"},
		{ID: "python3", Name: "Python 3 + pip", Category: "runtime", Description: "Run scripts, FastAPI/Flask workers & automation", Packages: []string{"python3", "py3-pip"}, RamNote: "~20 MB per worker"},
		{ID: "git", Name: "Git CLI", Category: "runtime", Description: "Clone repos, pull deploys & run Composer VCS packages", Packages: []string{"git"}},
		{ID: "composer", Name: "Composer", Category: "runtime", Description: "PHP dependency manager for Laravel & packages", Packages: []string{"composer"}, Protected: false},
		{ID: "go", Name: "Go Compiler", Category: "runtime", Description: "Compile Go binaries natively on ARM64", Packages: []string{"go"}, RamNote: "~400 MB disk", Warning: "Large download (~400 MB on disk)."},

		// Media & Ops Utilities
		{ID: "ffmpeg", Name: "FFmpeg", Category: "tool", Description: "Convert, trim & compress video/audio uploads", Packages: []string{"ffmpeg"}, RamNote: "CLI tool"},
		{ID: "imagemagick", Name: "ImageMagick CLI", Category: "tool", Description: "Batch convert & resize images via shell", Packages: []string{"imagemagick"}},
		{ID: "certbot", Name: "Certbot", Category: "tool", Description: "Let's Encrypt SSL tool for direct non-tunnel domains", Packages: []string{"certbot"}},
		{ID: "htop", Name: "htop", Category: "tool", Description: "Interactive CPU, RAM & process monitor in Terminal", Packages: []string{"htop"}},
		{ID: "ncdu", Name: "ncdu", Category: "tool", Description: "Fast terminal disk usage analyzer", Packages: []string{"ncdu"}},
		{ID: "rsync", Name: "rsync", Category: "tool", Description: "Fast incremental file sync & remote backups", Packages: []string{"rsync"}},
		{ID: "jq", Name: "jq", Category: "tool", Description: "Slice & inspect JSON responses from the shell", Packages: []string{"jq"}},
		{ID: "p7zip", Name: "7-Zip & unzip", Category: "tool", Description: "Extract .7z, .zip & large archives from Terminal", Packages: []string{"7zip", "unzip"}},
		{ID: "nano", Name: "nano", Category: "tool", Description: "Friendly terminal text editor", Packages: []string{"nano"}},
		{ID: "tmux", Name: "tmux", Category: "tool", Description: "Persistent detachable terminal sessions", Packages: []string{"tmux"}},
	}
}

func isValidPackageName(p string) bool {
	return apkNameRe.MatchString(p)
}

func isProtectedPackage(p string) bool {
	return protectedPackages[strings.ToLower(p)]
}

func listInstalledAPK() map[string]string {
	out, err := exec.Command("apk", "info", "-v").Output()
	res := make(map[string]string)
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Alpine format: <name>-<ver>-r<rel>
		idx := findVersionSplit(line)
		if idx > 0 {
			res[line[:idx]] = line[idx+1:]
		} else {
			res[line] = "installed"
		}
	}
	return res
}

// findVersionSplit locates the dash separating package name from version (first "-\d").
func findVersionSplit(pkgVer string) int {
	for i := 0; i < len(pkgVer)-1; i++ {
		if pkgVer[i] == '-' && pkgVer[i+1] >= '0' && pkgVer[i+1] <= '9' {
			return i
		}
	}
	return -1
}

func openrcStatus(svcName string) string {
	if svcName == "" {
		return ""
	}
	if _, err := exec.LookPath("rc-service"); err != nil {
		return ""
	}
	out, err := exec.Command("rc-service", svcName, "status").CombinedOutput()
	s := strings.ToLower(string(out))
	if strings.Contains(s, "started") {
		return "started"
	}
	if strings.Contains(s, "stopped") || err != nil {
		return "stopped"
	}
	return "unknown"
}

func resolveItemPackages(item StoreItem, phpVer string) []string {
	if item.ExtSuffix == "" {
		return item.Packages
	}
	v := strings.ReplaceAll(phpVer, ".", "")
	if v == "" {
		v = "83"
	}
	return []string{"php" + v + "-" + item.ExtSuffix}
}

func findCatalogItem(id string) (StoreItem, bool) {
	for _, it := range curatedCatalog() {
		if it.ID == id {
			return it, true
		}
	}
	return StoreItem{}, false
}

// Catalog handles GET /api/store/catalog?php=8.3.
func (h *AppStoreHandler) Catalog(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "App Store requires Linux/PortixOS mode (apk)")
		return
	}
	phpVer := c.DefaultQuery("php", "8.3")
	if phpVer != "8.2" && phpVer != "8.3" && phpVer != "8.4" {
		phpVer = "8.3"
	}
	installed := listInstalledAPK()
	items := curatedCatalog()
	for i := range items {
		pkgs := resolveItemPackages(items[i], phpVer)
		items[i].Packages = pkgs
		allIn := len(pkgs) > 0
		for _, p := range pkgs {
			ver, ok := installed[p]
			if !ok {
				allIn = false
				break
			}
			if items[i].Version == "" {
				items[i].Version = ver
			}
		}
		items[i].Installed = allIn
		if items[i].Installed && items[i].Service != "" {
			items[i].ServiceStatus = openrcStatus(items[i].Service)
		}
	}
	diskTotal, diskUsed, diskFree, _ := getDiskUsage("/")
	httputil.Success(c, gin.H{
		"items":              items,
		"php_version":        phpVer,
		"installed_php":      sites.GetInstalledPHP(),
		"installed_count":    len(installed),
		"disk_total":         diskTotal,
		"disk_used":          diskUsed,
		"disk_free":          diskFree,
	})
}

// Search handles GET /api/store/search?q=<term>.
func (h *AppStoreHandler) Search(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "App Store requires Linux/PortixOS mode")
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if !apkQueryRe.MatchString(q) {
		httputil.Error(c, http.StatusBadRequest, "Enter 2–48 letters, numbers, or . _ + -")
		return
	}
	installed := listInstalledAPK()
	out, err := exec.Command("apk", "search", "-v", "*"+q+"*").CombinedOutput()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "apk search failed: "+strings.TrimSpace(string(out)))
		return
	}
	type pkgRow struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
		Installed   bool   `json:"installed"`
		Protected   bool   `json:"protected"`
	}
	var results []pkgRow
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, " - ", 2)
		pkgVer := parts[0]
		desc := ""
		if len(parts) == 2 {
			desc = parts[1]
		}
		idx := findVersionSplit(pkgVer)
		name, ver := pkgVer, ""
		if idx > 0 {
			name = pkgVer[:idx]
			ver = pkgVer[idx+1:]
		}
		if !isValidPackageName(name) {
			continue
		}
		_, isIn := installed[name]
		results = append(results, pkgRow{
			Name:        name,
			Version:     ver,
			Description: desc,
			Installed:   isIn,
			Protected:   isProtectedPackage(name),
		})
		if len(results) >= 60 {
			break
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Name == q {
			return true
		}
		if results[j].Name == q {
			return false
		}
		return results[i].Name < results[j].Name
	})
	httputil.Success(c, gin.H{"query": q, "results": results})
}

// UpdateIndex handles POST /api/store/update-index (`apk update`).
func (h *AppStoreHandler) UpdateIndex(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "App Store requires Linux/PortixOS mode")
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out, err := exec.Command("apk", "update").CombinedOutput()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "apk update failed: "+strings.TrimSpace(string(out)))
		return
	}
	httputil.Success(c, gin.H{"output": strings.TrimSpace(string(out))})
}

// Install handles POST /api/store/install.
func (h *AppStoreHandler) Install(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "App Store requires Linux/PortixOS mode")
		return
	}
	var req struct {
		ID         string   `json:"id"`
		Packages   []string `json:"packages"`
		PHPVersion string   `json:"php_version"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid request body")
		return
	}
	// Safety check: keep at least 150 MB free on /
	if _, _, free, err := getDiskUsage("/"); err == nil && free > 0 && free < 150*1024*1024 {
		httputil.Error(c, http.StatusInsufficientStorage, "Less than 150 MB free disk — clean space in Settings before installing.")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if req.ID != "" {
		item, ok := findCatalogItem(req.ID)
		if !ok {
			httputil.Error(c, http.StatusNotFound, "unknown store item: "+req.ID)
			return
		}
		// Full PHP runtime install uses dedicated configurator (extensions + FPM socket + OpenRC)
		if item.Category == "php" && item.PHPVersion != "" {
			out, err := sites.InstallPHPWithLog(item.PHPVersion)
			if err != nil {
				httputil.Error(c, http.StatusInternalServerError, err.Error()+"\n"+out)
				return
			}
			httputil.Success(c, gin.H{"id": item.ID, "installed": true, "output": out})
			return
		}
		phpVer := req.PHPVersion
		if phpVer == "" {
			phpVer = "8.3"
		}
		pkgs := resolveItemPackages(item, phpVer)
		out, err := runApkAdd(pkgs)
		if err != nil {
			httputil.Error(c, http.StatusInternalServerError, fmt.Sprintf("install failed: %v\n%s", err, out))
			return
		}
		if item.Service != "" {
			_, _ = exec.Command("rc-update", "add", item.Service, "default").CombinedOutput()
			if rcOut, rcErr := exec.Command("rc-service", item.Service, "start").CombinedOutput(); rcErr == nil {
				out += "\n" + string(rcOut)
			} else {
				out += "\n[warn] service start: " + string(rcOut)
			}
		}
		if item.Category == "php-ext" {
			svcName := "php-fpm" + strings.ReplaceAll(phpVer, ".", "")
			if rcOut, rcErr := exec.Command("rc-service", svcName, "reload").CombinedOutput(); rcErr == nil {
				out += "\n" + string(rcOut)
			} else {
				out2, _ := exec.Command("rc-service", svcName, "restart").CombinedOutput()
				out += "\n" + string(out2)
			}
		}
		httputil.Success(c, gin.H{"id": item.ID, "packages": pkgs, "installed": true, "output": strings.TrimSpace(out)})
		return
	}

	if len(req.Packages) == 0 || len(req.Packages) > 10 {
		httputil.Error(c, http.StatusBadRequest, "provide 1–10 package names")
		return
	}
	for _, p := range req.Packages {
		if !isValidPackageName(p) {
			httputil.Error(c, http.StatusBadRequest, "invalid package name: "+p)
			return
		}
	}
	out, err := runApkAdd(req.Packages)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, fmt.Sprintf("install failed: %v\n%s", err, out))
		return
	}
	httputil.Success(c, gin.H{"packages": req.Packages, "installed": true, "output": strings.TrimSpace(out)})
}

func runApkAdd(pkgs []string) (string, error) {
	args := append([]string{"add", "--no-cache"}, pkgs...)
	out, err := exec.Command("apk", args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// Uninstall handles POST /api/store/uninstall.
func (h *AppStoreHandler) Uninstall(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "App Store requires Linux/PortixOS mode")
		return
	}
	var req struct {
		ID         string   `json:"id"`
		Packages   []string `json:"packages"`
		PHPVersion string   `json:"php_version"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid request body")
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()

	var pkgs []string
	var item StoreItem
	if req.ID != "" {
		it, ok := findCatalogItem(req.ID)
		if !ok {
			httputil.Error(c, http.StatusNotFound, "unknown store item: "+req.ID)
			return
		}
		if it.Protected {
			httputil.Error(c, http.StatusBadRequest, it.Name+" is protected because the panel relies on it.")
			return
		}
		item = it
		phpVer := req.PHPVersion
		if phpVer == "" {
			phpVer = "8.3"
		}
		pkgs = resolveItemPackages(it, phpVer)
	} else {
		pkgs = req.Packages
	}
	if len(pkgs) == 0 || len(pkgs) > 10 {
		httputil.Error(c, http.StatusBadRequest, "provide 1–10 package names")
		return
	}
	for _, p := range pkgs {
		if !isValidPackageName(p) {
			httputil.Error(c, http.StatusBadRequest, "invalid package name: "+p)
			return
		}
		if isProtectedPackage(p) {
			httputil.Error(c, http.StatusBadRequest, "cannot uninstall protected system package: "+p)
			return
		}
	}
	if item.Service != "" {
		_, _ = exec.Command("rc-service", item.Service, "stop").CombinedOutput()
		_, _ = exec.Command("rc-update", "del", item.Service, "default").CombinedOutput()
	}
	args := append([]string{"del"}, pkgs...)
	out, err := exec.Command("apk", args...).CombinedOutput()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, fmt.Sprintf("uninstall failed: %v\n%s", err, string(out)))
		return
	}
	outStr := strings.TrimSpace(string(out))
	if item.Category == "php-ext" {
		phpVer := req.PHPVersion
		if phpVer == "" {
			phpVer = "8.3"
		}
		svcName := "php-fpm" + strings.ReplaceAll(phpVer, ".", "")
		_, _ = exec.Command("rc-service", svcName, "restart").CombinedOutput()
	}
	httputil.Success(c, gin.H{"packages": pkgs, "installed": false, "output": outStr})
}

// ServiceAction handles POST /api/store/service/:id/:action.
func (h *AppStoreHandler) ServiceAction(c *gin.Context) {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "App Store requires Linux/PortixOS mode")
		return
	}
	item, ok := findCatalogItem(c.Param("id"))
	if !ok || item.Service == "" {
		httputil.Error(c, http.StatusNotFound, "no manageable service for this item")
		return
	}
	action := c.Param("action")
	if action != "start" && action != "stop" && action != "restart" && action != "reload" {
		httputil.Error(c, http.StatusBadRequest, "invalid service action")
		return
	}
	out, err := exec.Command("rc-service", item.Service, action).CombinedOutput()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, strings.TrimSpace(string(out)))
		return
	}
	httputil.Success(c, gin.H{"service": item.Service, "status": openrcStatus(item.Service), "output": strings.TrimSpace(string(out))})
}
