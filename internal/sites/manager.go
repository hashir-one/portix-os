package sites

import (
	"fmt"
	"html"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/filemanager"
	"github.com/Muhammedhashirm009/portix/internal/portmanager"
	"github.com/Muhammedhashirm009/portix/internal/svc"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/validate"
)

// Site represents a hosted website.
type Site struct {
	ID              int       `json:"id"`
	Name            string    `json:"name"`
	Domain          string    `json:"domain"`
	DocumentRoot    string    `json:"document_root"`
	PHPVersion      string    `json:"php_version"`
	Port            int       `json:"port"`
	NginxConfigPath string    `json:"nginx_config_path"`
	DNSRecordID     string    `json:"dns_record_id"`
	Status          string    `json:"status"`
	Preset          string    `json:"preset"`
	ProxyPort       int       `json:"proxy_port"`
	RedirectURL     string    `json:"redirect_url"`
	RedirectCode    int       `json:"redirect_code"`
	LogSourceID     string    `json:"log_source_id"`
	TunnelWarning   string    `json:"tunnel_warning,omitempty"`
	IPv6Direct      bool      `json:"ipv6_direct"`
	IPv6Warning     string    `json:"ipv6_warning,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// IPv6DomainHook toggles Direct IPv6 routing for a site domain (nil disables integration).
type IPv6DomainHook func(domain string, enable bool) error

// CreateOptions holds optional preset/proxy/redirect parameters when creating a site.
type CreateOptions struct {
	Preset       string
	ProxyPort    int
	RedirectURL  string
	RedirectCode int
}

// Manager handles site lifecycle operations.
type Manager struct {
	tunnelMgr *tunnel.Manager
	ipv6Hook  IPv6DomainHook
	sitesRoot string // e.g., /var/www
	nginxConf string // e.g., /etc/nginx/sites-enabled
}

// SetIPv6Hook registers the Direct IPv6 manager hook used when deleting opted-in sites.
func (m *Manager) SetIPv6Hook(hook IPv6DomainHook) {
	m.ipv6Hook = hook
}

// NewManager creates a new site manager.
func NewManager(tunnelMgr *tunnel.Manager) *Manager {
	sitesRoot := "/var/www"
	if config.Get().Mode == config.ModeAndroid {
		sitesRoot = filepath.Join(config.Get().AppsDir, "sites")
	}
	return &Manager{
		tunnelMgr: tunnelMgr,
		sitesRoot: sitesRoot,
		nginxConf: "/etc/nginx/sites-enabled",
	}
}

func siteLogSourceID(domain string) string {
	return "site_" + strings.ReplaceAll(strings.ReplaceAll(domain, ".", "_"), "-", "_")
}

// CreateSite provisions a default PHP (Linux) or static/SPA (Android) site.
func (m *Manager) CreateSite(name, domain, phpVersion string) (*Site, error) {
	return m.CreateSiteWithOptions(name, domain, phpVersion, CreateOptions{Preset: "default"})
}

// CreateSiteWithOptions provisions a site with rewrite preset, reverse proxy, or redirect settings.
func (m *Manager) CreateSiteWithOptions(name, domain, phpVersion string, opts CreateOptions) (*Site, error) {
	if err := validate.SiteName(name); err != nil {
		return nil, fmt.Errorf("invalid site name: %w", err)
	}
	if err := validate.Domain(domain); err != nil {
		return nil, fmt.Errorf("invalid domain: %w", err)
	}
	preset, err := NormalizePreset(opts.Preset)
	if err != nil {
		return nil, err
	}
	if preset == "redirect" && opts.RedirectCode != 301 && opts.RedirectCode != 302 {
		opts.RedirectCode = 301
	}
	if phpVersion == "" && preset != "spa" && preset != "proxy" && preset != "redirect" {
		avail := GetAvailablePHPVersions()
		phpVersion = avail[len(avail)-1]
	}
	if preset != "spa" && preset != "proxy" && preset != "redirect" {
		if err := validate.PHPVersion(phpVersion); err != nil {
			return nil, fmt.Errorf("invalid PHP version: %w", err)
		}
	}

	log.Printf("[sites] ═══ Creating site: %s (%s, preset=%s) ═══", name, domain, preset)

	var count int
	database.DB().QueryRow("SELECT COUNT(*) FROM sites WHERE domain = ?", domain).Scan(&count)
	if count > 0 {
		return nil, fmt.Errorf("domain %s already exists", domain)
	}

	pm := portmanager.Get()
	port, err := pm.Allocate("site", 0, name)
	if err != nil {
		return nil, fmt.Errorf("port allocation failed: %w", err)
	}
	portReleased := false

	docRoot := filepath.Join(m.sitesRoot, name)
	if err := os.MkdirAll(docRoot, 0755); err != nil {
		pm.Release(port)
		portReleased = true
		return nil, fmt.Errorf("cannot create doc root: %w", err)
	}

	rollback := true
	defer func() {
		if rollback {
			os.RemoveAll(docRoot)
			if !portReleased {
				pm.Release(port)
				portReleased = true
			}
		}
	}()

	sanitizedName := html.EscapeString(name)
	sanitizedDomain := html.EscapeString(domain)
	confPath := filepath.Join(m.nginxConf, name+".conf")
	if config.Get().Mode == config.ModeAndroid {
		phpVersion = "static"
		preset = "spa"
		confPath = ""
		indexContent := fmt.Sprintf("<!DOCTYPE html>\n<html lang=\"en\">\n<head><meta charset=\"UTF-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>%s</title><style>body{font-family:system-ui,sans-serif;background:#0b1120;color:#e2e8f0;display:grid;place-items:center;min-height:100vh;margin:0}main{background:#111827;padding:2rem 2.5rem;border-radius:16px;text-align:center;border:1px solid #1e293b}h1{margin:0 0 .5rem;color:#38bdf8}p{color:#94a3b8;margin:.35rem 0}</style></head>\n<body><main><h1>%s</h1><p>Hosted on Portix Android (%s)</p><p>Edit files in File Manager → %s</p></main></body>\n</html>", sanitizedName, sanitizedName, sanitizedDomain, html.EscapeString(docRoot))
		if err := os.WriteFile(filepath.Join(docRoot, "index.html"), []byte(indexContent), 0644); err != nil {
			return nil, fmt.Errorf("cannot write index.html: %w", err)
		}
		if err := StartStaticSite(port, docRoot, domain); err != nil {
			return nil, fmt.Errorf("cannot start static server: %w", err)
		}
	} else {
		switch preset {
		case "laravel":
			pubDir := filepath.Join(docRoot, "public")
			if err := os.MkdirAll(pubDir, 0755); err != nil {
				return nil, fmt.Errorf("cannot create public dir: %w", err)
			}
			indexContent := fmt.Sprintf("<!DOCTYPE html>\n<html><head><title>%s</title></head><body><h1>%s (Laravel Ready)</h1><p>Upload your Laravel project into <code>%s</code> — Nginx serves <code>public/</code>.</p><p>PHP: <?php echo phpversion(); ?></p></body></html>", sanitizedName, sanitizedName, html.EscapeString(docRoot))
			_ = os.WriteFile(filepath.Join(pubDir, "index.php"), []byte(indexContent), 0644)
		case "spa":
			phpVersion = "static"
			indexContent := fmt.Sprintf("<!DOCTYPE html>\n<html><head><meta charset=\"UTF-8\"><title>%s</title></head><body><h1>%s</h1><p>SPA mode ready (%s)</p></body></html>", sanitizedName, sanitizedName, sanitizedDomain)
			_ = os.WriteFile(filepath.Join(docRoot, "index.html"), []byte(indexContent), 0644)
		case "proxy":
			phpVersion = "proxy"
		case "redirect":
			phpVersion = "redirect"
		default:
			indexContent := fmt.Sprintf("<!DOCTYPE html>\n<html>\n<head><title>%s</title></head>\n<body>\n<h1>Welcome to %s</h1>\n<p>Domain: %s</p>\n<p>PHP Version: <?php echo phpversion(); ?></p>\n<p>Managed by Portix</p>\n</body>\n</html>", sanitizedName, sanitizedName, sanitizedDomain)
			_ = os.WriteFile(filepath.Join(docRoot, "index.php"), []byte(indexContent), 0644)
		}

		vhostContent, err := GenerateNginxSite(SiteNginxOptions{
			Domain:       domain,
			DocRoot:      docRoot,
			PHPVersion:   phpVersion,
			ListenPort:   port,
			Preset:       preset,
			ProxyPort:    opts.ProxyPort,
			RedirectURL:  opts.RedirectURL,
			RedirectCode: opts.RedirectCode,
		})
		if err != nil {
			return nil, fmt.Errorf("cannot generate nginx config: %w", err)
		}
		if err := os.WriteFile(confPath, []byte(vhostContent), 0644); err != nil {
			return nil, fmt.Errorf("cannot write nginx config: %w", err)
		}
	}

	defer func() {
		if rollback && confPath != "" {
			os.Remove(confPath)
		}
	}()

	if config.Get().Mode != config.ModeAndroid {
		if err := ReloadNginx(); err != nil {
			return nil, err
		}
		exec.Command("chown", "-R", "www-data:www-data", docRoot).Run()
	}

	result, err := database.DB().Exec(
		`INSERT INTO sites (name, domain, document_root, php_version, port, nginx_config_path, status, preset, proxy_port, redirect_url, redirect_code, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, ?, ?)`,
		name, domain, docRoot, phpVersion, port, confPath, preset, opts.ProxyPort, opts.RedirectURL, opts.RedirectCode, time.Now(),
	)
	if err != nil {
		return nil, fmt.Errorf("database error: %w", err)
	}
	siteID, _ := result.LastInsertId()
	pm.UpdateAppID(port, int(siteID))

	defer func() {
		if rollback {
			database.DB().Exec("DELETE FROM sites WHERE id = ?", siteID)
		}
	}()

	var tunnelWarning string
	if tunnelErr := m.addTunnelIngress(domain, port, int(siteID)); tunnelErr != nil {
		log.Printf("[sites]   ⚠ Tunnel ingress failed: %v", tunnelErr)
		tunnelWarning = tunnelErr.Error()
	}

	rollback = false
	return &Site{
		ID:              int(siteID),
		Name:            name,
		Domain:          domain,
		DocumentRoot:    docRoot,
		PHPVersion:      phpVersion,
		Port:            port,
		NginxConfigPath: confPath,
		Status:          "active",
		Preset:          preset,
		ProxyPort:       opts.ProxyPort,
		RedirectURL:     opts.RedirectURL,
		RedirectCode:    opts.RedirectCode,
		LogSourceID:     siteLogSourceID(domain),
		TunnelWarning:   tunnelWarning,
		CreatedAt:       time.Now(),
	}, nil
}

func (m *Manager) addTunnelIngress(domain string, port int, siteID int) error {
	if m.tunnelMgr == nil {
		mgr, err := m.loadTunnelManager()
		if err != nil {
			return fmt.Errorf("no tunnel manager available: %w", err)
		}
		m.tunnelMgr = mgr
	}
	return m.tunnelMgr.AddIngressRule(domain, port, "site", siteID)
}

func (m *Manager) loadTunnelManager() (*tunnel.Manager, error) {
	var apiToken, accountID, zoneID, zoneName, appsTunnelID string
	err := database.DB().QueryRow(
		"SELECT api_token, account_id, zone_id, zone_name, COALESCE(tunnel_apps_id,'') FROM cloudflare_config WHERE id = 1",
	).Scan(&apiToken, &accountID, &zoneID, &zoneName, &appsTunnelID)
	if err != nil || apiToken == "" {
		return nil, fmt.Errorf("cloudflare not configured")
	}
	cf := tunnel.NewCloudflareClient(apiToken, accountID, zoneID, zoneName)
	return tunnel.NewManager(cf, config.Get().DataDir, appsTunnelID, ""), nil
}

// ListSites returns all sites from the database.
func (m *Manager) ListSites() ([]Site, error) {
	rows, err := database.DB().Query(
		`SELECT s.id, s.name, s.domain, s.document_root, s.php_version, s.port, s.nginx_config_path,
		 COALESCE(s.dns_record_id,''), s.status, COALESCE(s.preset,'default'), COALESCE(s.proxy_port,0),
		 COALESCE(s.redirect_url,''), COALESCE(s.redirect_code,301), COALESCE(tir.ipv6_direct,0), s.created_at
		 FROM sites s
		 LEFT JOIN tunnel_ingress_rules tir ON LOWER(tir.domain) = LOWER(s.domain)
		 ORDER BY s.id DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sites []Site
	for rows.Next() {
		var s Site
		var ipv6Int int
		if err := rows.Scan(&s.ID, &s.Name, &s.Domain, &s.DocumentRoot, &s.PHPVersion, &s.Port, &s.NginxConfigPath, &s.DNSRecordID, &s.Status, &s.Preset, &s.ProxyPort, &s.RedirectURL, &s.RedirectCode, &ipv6Int, &s.CreatedAt); err != nil {
			continue
		}
		s.IPv6Direct = ipv6Int != 0
		s.LogSourceID = siteLogSourceID(s.Domain)
		sites = append(sites, s)
	}
	return sites, nil
}

// GetSite returns a single site by ID.
func (m *Manager) GetSite(id int) (*Site, error) {
	var s Site
	var ipv6Int int
	err := database.DB().QueryRow(
		`SELECT s.id, s.name, s.domain, s.document_root, s.php_version, s.port, s.nginx_config_path,
		 COALESCE(s.dns_record_id,''), s.status, COALESCE(s.preset,'default'), COALESCE(s.proxy_port,0),
		 COALESCE(s.redirect_url,''), COALESCE(s.redirect_code,301), COALESCE(tir.ipv6_direct,0), s.created_at
		 FROM sites s
		 LEFT JOIN tunnel_ingress_rules tir ON LOWER(tir.domain) = LOWER(s.domain)
		 WHERE s.id = ?`, id,
	).Scan(&s.ID, &s.Name, &s.Domain, &s.DocumentRoot, &s.PHPVersion, &s.Port, &s.NginxConfigPath, &s.DNSRecordID, &s.Status, &s.Preset, &s.ProxyPort, &s.RedirectURL, &s.RedirectCode, &ipv6Int, &s.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("site not found")
	}
	s.IPv6Direct = ipv6Int != 0
	s.LogSourceID = siteLogSourceID(s.Domain)
	return &s, nil
}

// GetNginxConfig reads a site's current Nginx server block.
func (m *Manager) GetNginxConfig(id int) (*Site, string, error) {
	site, err := m.GetSite(id)
	if err != nil {
		return nil, "", err
	}
	if site.NginxConfigPath == "" {
		return site, "", fmt.Errorf("nginx config is not available for this site")
	}
	b, err := os.ReadFile(site.NginxConfigPath)
	if err != nil {
		return site, "", err
	}
	return site, string(b), nil
}

// SaveNginxConfig atomically replaces a site's Nginx config with mandatory `nginx -t` validation and auto-rollback.
func (m *Manager) SaveNginxConfig(id int, content string) error {
	site, err := m.GetSite(id)
	if err != nil {
		return err
	}
	if site.NginxConfigPath == "" {
		return fmt.Errorf("nginx config is not available for this site")
	}
	content = normalizeLF(content)
	if strings.TrimSpace(content) == "" {
		return fmt.Errorf("nginx config cannot be empty")
	}
	if len(content) > 64*1024 {
		return fmt.Errorf("nginx config exceeds 64 KB limit")
	}
	orig, err := os.ReadFile(site.NginxConfigPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(site.NginxConfigPath, []byte(content), 0644); err != nil {
		return err
	}
	if err := ReloadNginx(); err != nil {
		// Auto-rollback immediately so live Nginx stays healthy.
		_ = os.WriteFile(site.NginxConfigPath, orig, 0644)
		return err
	}
	return nil
}

// ApplySitePreset regenerates a site's Nginx config from a preset with `nginx -t` validation and auto-rollback.
func (m *Manager) ApplySitePreset(id int, phpVersion string, opts CreateOptions) (*Site, error) {
	site, err := m.GetSite(id)
	if err != nil {
		return nil, err
	}
	preset, err := NormalizePreset(opts.Preset)
	if err != nil {
		return nil, err
	}
	if phpVersion == "" {
		phpVersion = site.PHPVersion
	}
	if preset != "spa" && preset != "proxy" && preset != "redirect" && (phpVersion == "" || phpVersion == "static" || phpVersion == "proxy" || phpVersion == "redirect") {
		avail := GetAvailablePHPVersions()
		phpVersion = avail[len(avail)-1]
	}
	if preset == "laravel" {
		_ = os.MkdirAll(filepath.Join(site.DocumentRoot, "public"), 0755)
		filemanager.EnsureLaravelWritable(site.DocumentRoot)
	}
	if preset == "redirect" && opts.RedirectCode != 301 && opts.RedirectCode != 302 {
		opts.RedirectCode = 301
	}

	vhost, err := GenerateNginxSite(SiteNginxOptions{
		Domain:       site.Domain,
		DocRoot:      site.DocumentRoot,
		PHPVersion:   phpVersion,
		ListenPort:   site.Port,
		Preset:       preset,
		ProxyPort:    opts.ProxyPort,
		RedirectURL:  opts.RedirectURL,
		RedirectCode: opts.RedirectCode,
	})
	if err != nil {
		return nil, err
	}
	if err := m.SaveNginxConfig(id, vhost); err != nil {
		return nil, err
	}
	storePHP := phpVersion
	switch preset {
	case "spa":
		storePHP = "static"
	case "proxy":
		storePHP = "proxy"
	case "redirect":
		storePHP = "redirect"
	}
	if _, err := database.DB().Exec(
		"UPDATE sites SET preset=?, php_version=?, proxy_port=?, redirect_url=?, redirect_code=?, updated_at=? WHERE id=?",
		preset, storePHP, opts.ProxyPort, opts.RedirectURL, opts.RedirectCode, time.Now(), id,
	); err != nil {
		return nil, err
	}
	return m.GetSite(id)
}

// DeleteSite removes a site. When deleteFiles is false, the document root is preserved safely.
func (m *Manager) DeleteSite(id int, deleteFiles bool) error {
	site, err := m.GetSite(id)
	if err != nil {
		return err
	}
	if site.IPv6Direct && config.Get().Mode != config.ModeAndroid && m.ipv6Hook != nil {
		if err := m.ipv6Hook(site.Domain, false); err != nil {
			log.Printf("[sites] Warning: failed to revert Direct IPv6 for %s before delete: %v", site.Domain, err)
		}
	}
	if m.tunnelMgr != nil {
		m.tunnelMgr.RemoveIngressRule(site.Domain)
	} else {
		if mgr, err := m.loadTunnelManager(); err == nil {
			mgr.RemoveIngressRule(site.Domain)
		}
	}
	if config.Get().Mode == config.ModeAndroid {
		StopStaticSite(site.Port)
	} else if site.NginxConfigPath != "" {
		if err := os.Remove(site.NginxConfigPath); err != nil {
			log.Printf("[sites] Warning: failed to remove nginx config %s: %v", site.NginxConfigPath, err)
		}
	}
	portmanager.Get().Release(site.Port)
	if deleteFiles && site.DocumentRoot != "" {
		if err := os.RemoveAll(site.DocumentRoot); err != nil {
			log.Printf("[sites] Warning: failed to remove document root %s: %v", site.DocumentRoot, err)
		}
	} else {
		log.Printf("[sites] Preserving document root %s (delete_files=false)", site.DocumentRoot)
	}
	if _, err := database.DB().Exec("DELETE FROM sites WHERE id = ?", id); err != nil {
		log.Printf("[sites] Warning: failed to delete site %d from database: %v", id, err)
	}
	if config.Get().Mode != config.ModeAndroid {
		if err := ReloadNginx(); err != nil {
			log.Printf("[sites] Warning: nginx reload failed after deleting site %d: %v", id, err)
		}
	}
	return nil
}

// UpdatePHPVersion changes the PHP version for a site while preserving its preset.
func (m *Manager) UpdatePHPVersion(id int, newVersion string) error {
	site, err := m.GetSite(id)
	if err != nil {
		return err
	}
	if config.Get().Mode != config.ModeAndroid && newVersion != "static" && newVersion != "proxy" && newVersion != "redirect" {
		if !phpVerRe.MatchString(newVersion) {
			return fmt.Errorf("invalid PHP version %q", newVersion)
		}
		sock := fmt.Sprintf("/var/run/php/php%s-fpm.sock", newVersion)
		fi, lErr := os.Lstat(sock)
		if lErr != nil || fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("PHP %s FPM is not installed/running — install it from App Store first", newVersion)
		}
	}
	_, err = m.ApplySitePreset(id, newVersion, CreateOptions{
		Preset:       site.Preset,
		ProxyPort:    site.ProxyPort,
		RedirectURL:  site.RedirectURL,
		RedirectCode: site.RedirectCode,
	})
	return err
}

// GetAvailablePHPVersions returns genuinely installed PHP versions (ignoring compatibility socket symlinks).
func GetAvailablePHPVersions() []string {
	versions := []string{}
	candidates := []string{"7.4", "8.0", "8.1", "8.2", "8.3", "8.4", "8.5"}
	for _, v := range candidates {
		short := strings.ReplaceAll(v, ".", "")
		found := false
		binPaths := []string{
			fmt.Sprintf("/usr/bin/php%s", v),
			fmt.Sprintf("/usr/bin/php%s", short),
			fmt.Sprintf("/usr/sbin/php-fpm%s", v),
			fmt.Sprintf("/usr/sbin/php-fpm%s", short),
		}
		for _, p := range binPaths {
			if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink == 0 {
				found = true
				break
			}
		}
		if !found {
			sock := fmt.Sprintf("/var/run/php/php%s-fpm.sock", v)
			if fi, err := os.Lstat(sock); err == nil && fi.Mode()&os.ModeSymlink == 0 {
				found = true
			}
		}
		if found {
			versions = append(versions, v)
		}
	}
	if len(versions) == 0 {
		versions = append(versions, "8.3")
	}
	return versions
}

// ReloadNginx tests and reloads nginx config.
func ReloadNginx() error {
	if out, err := exec.Command("nginx", "-t").CombinedOutput(); err != nil {
		return fmt.Errorf("nginx config test failed: %s", strings.TrimSpace(string(out)))
	}
	return svc.Default().Reload("nginx")
}
