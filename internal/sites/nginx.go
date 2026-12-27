package sites

import (
	"fmt"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/validate"
)

// SiteNginxOptions describes a structured Nginx server block preset.
type SiteNginxOptions struct {
	Domain       string
	DocRoot      string
	PHPVersion   string
	ListenPort   int
	Preset       string // default | laravel | wordpress | spa | proxy | redirect
	ProxyPort    int
	RedirectURL  string
	RedirectCode int
}

// NormalizePreset canonicalizes site presets and rejects unknown values.
func NormalizePreset(preset string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(preset))
	if p == "" {
		return "default", nil
	}
	switch p {
	case "default", "laravel", "wordpress", "spa", "proxy", "redirect":
		return p, nil
	default:
		return "", fmt.Errorf("unsupported site preset %q", preset)
	}
}

// EffectiveNginxRoot returns the filesystem root served by Nginx (e.g. <docRoot>/public for Laravel).
func EffectiveNginxRoot(docRoot, preset string) string {
	docRoot = strings.TrimRight(docRoot, "/")
	if strings.ToLower(strings.TrimSpace(preset)) == "laravel" && !strings.HasSuffix(docRoot, "/public") {
		return docRoot + "/public"
	}
	return docRoot
}

// GenerateNginxSite renders an Nginx server block for any supported Portix site preset.
func GenerateNginxSite(opts SiteNginxOptions) (string, error) {
	preset, err := NormalizePreset(opts.Preset)
	if err != nil {
		return "", err
	}
	if err := validate.NginxSafe(opts.Domain); err != nil {
		return "", fmt.Errorf("unsafe domain for nginx config: %w", err)
	}

	if preset == "proxy" {
		if err := validate.PortNumber(opts.ProxyPort); err != nil {
			return "", fmt.Errorf("invalid proxy target port: %w", err)
		}
		return GenerateNginxProxy(opts.Domain, opts.ProxyPort, opts.ListenPort)
	}

	if preset == "redirect" {
		url := strings.TrimSpace(opts.RedirectURL)
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return "", fmt.Errorf("redirect URL must start with http:// or https://")
		}
		if err := validate.NginxSafe(url); err != nil {
			return "", fmt.Errorf("unsafe redirect URL: %w", err)
		}
		code := opts.RedirectCode
		if code != 301 && code != 302 {
			code = 301
		}
		conf := fmt.Sprintf("# Portix managed - %s (redirect %d)\n\n", opts.Domain, code)
		conf += "server {\n"
		conf += fmt.Sprintf("    listen %d;\n", opts.ListenPort)
		conf += fmt.Sprintf("    server_name %s;\n", opts.Domain)
		conf += fmt.Sprintf("    return %d %s$request_uri;\n", code, strings.TrimRight(url, "/"))
		conf += "}\n"
		return normalizeLF(conf), nil
	}

	if err := validate.NginxSafe(opts.DocRoot); err != nil {
		return "", fmt.Errorf("unsafe document root for nginx config: %w", err)
	}
	servedRoot := EffectiveNginxRoot(opts.DocRoot, preset)

	conf := fmt.Sprintf("# Portix managed - %s (preset: %s)\n\n", opts.Domain, preset)
	conf += "server {\n"
	conf += fmt.Sprintf("    listen %d;\n", opts.ListenPort)
	conf += fmt.Sprintf("    server_name %s;\n", opts.Domain)
	conf += fmt.Sprintf("    root %s;\n", servedRoot)
	if preset == "spa" {
		conf += "    index index.html index.htm;\n\n"
	} else {
		conf += "    index index.php index.html index.htm;\n\n"
	}
	conf += fmt.Sprintf("    access_log /var/log/nginx/%s-access.log;\n", opts.Domain)
	conf += fmt.Sprintf("    error_log  /var/log/nginx/%s-error.log;\n\n", opts.Domain)
	conf += "    add_header X-Frame-Options \"SAMEORIGIN\" always;\n"
	conf += "    add_header X-Content-Type-Options \"nosniff\" always;\n"
	conf += "    add_header X-XSS-Protection \"1; mode=block\" always;\n"
	conf += "    client_max_body_size 100M;\n\n"

	switch preset {
	case "spa":
		conf += "    location / {\n"
		conf += "        try_files $uri $uri/ /index.html;\n"
		conf += "    }\n\n"
	case "wordpress":
		conf += "    location / {\n"
		conf += "        try_files $uri $uri/ /index.php?$args;\n"
		conf += "    }\n\n"
		conf += "    location = /wp-config.php { deny all; }\n"
		conf += "    location ~* /(?:uploads|files)/.*\\.php$ { deny all; }\n\n"
	case "laravel":
		conf += "    charset utf-8;\n\n"
		conf += "    location / {\n"
		conf += "        try_files $uri $uri/ /index.php?$query_string;\n"
		conf += "    }\n\n"
		conf += "    location = /robots.txt { access_log off; log_not_found off; }\n"
		conf += "    error_page 404 /index.php;\n\n"
	default:
		conf += "    location / {\n"
		conf += "        try_files $uri $uri/ /index.php?$query_string;\n"
		conf += "    }\n\n"
	}

	if preset != "spa" {
		if err := validate.PHPVersion(opts.PHPVersion); err != nil {
			return "", fmt.Errorf("invalid PHP version: %w", err)
		}
		phpSocket := fmt.Sprintf("/var/run/php/php%s-fpm.sock", opts.PHPVersion)
		conf += "    location ~ \\.php$ {\n"
		conf += fmt.Sprintf("        fastcgi_pass unix:%s;\n", phpSocket)
		conf += "        fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;\n"
		conf += "        include fastcgi_params;\n"
		conf += "        fastcgi_index index.php;\n"
		conf += "        fastcgi_read_timeout 300;\n"
		conf += "    }\n\n"
	}

	conf += "    location = /favicon.ico {\n"
	conf += "        log_not_found off;\n"
	conf += "        access_log off;\n"
	conf += "        return 204;\n"
	conf += "    }\n\n"
	conf += "    location ~ /\\.(?!well-known) {\n"
	conf += "        deny all;\n"
	conf += "    }\n\n"
	conf += "    location ~* \\.(jpg|jpeg|png|gif|ico|css|js|woff2?|ttf|svg)$ {\n"
	conf += "        expires 30d;\n"
	conf += "        add_header Cache-Control \"public, immutable\";\n"
	conf += "    }\n"
	conf += "}\n"
	return normalizeLF(conf), nil
}

func normalizeLF(conf string) string {
	conf = strings.ReplaceAll(conf, "\r\n", "\n")
	return strings.ReplaceAll(conf, "\r", "\n")
}

// GenerateNginxVhost creates a default Nginx server block config for a PHP site.
func GenerateNginxVhost(domain, docRoot, phpVersion string, port int) (string, error) {
	return GenerateNginxSite(SiteNginxOptions{
		Domain:     domain,
		DocRoot:    docRoot,
		PHPVersion: phpVersion,
		ListenPort: port,
		Preset:     "default",
	})
}

// GenerateNginxProxy creates an Nginx reverse proxy config (for containers, Node apps, etc.)
func GenerateNginxProxy(domain string, targetPort, listenPort int) (string, error) {
	if err := validate.NginxSafe(domain); err != nil {
		return "", fmt.Errorf("unsafe domain for nginx config: %w", err)
	}
	if err := validate.PortNumber(targetPort); err != nil {
		return "", fmt.Errorf("invalid target port: %w", err)
	}

	conf := fmt.Sprintf("# Portix managed - %s (proxy)\n\n", domain)
	conf += "server {\n"
	conf += fmt.Sprintf("    listen %d;\n", listenPort)
	conf += fmt.Sprintf("    server_name %s;\n", domain)
	conf += fmt.Sprintf("    access_log /var/log/nginx/%s-access.log;\n", domain)
	conf += fmt.Sprintf("    error_log  /var/log/nginx/%s-error.log;\n", domain)
	conf += "    client_max_body_size 100M;\n\n"
	conf += "    location / {\n"
	conf += fmt.Sprintf("        proxy_pass http://127.0.0.1:%d;\n", targetPort)
	conf += "        proxy_http_version 1.1;\n"
	conf += "        proxy_set_header Upgrade $http_upgrade;\n"
	conf += "        proxy_set_header Connection \"upgrade\";\n"
	conf += "        proxy_set_header Host $host;\n"
	conf += "        proxy_set_header X-Real-IP $remote_addr;\n"
	conf += "        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n"
	conf += "        proxy_set_header X-Forwarded-Proto $scheme;\n"
	conf += "        proxy_read_timeout 86400;\n"
	conf += "    }\n"
	conf += "}\n"

	return normalizeLF(conf), nil
}
