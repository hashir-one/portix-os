package handlers

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/svc"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/validate"
	"github.com/gin-gonic/gin"
)

// SSHKeyInfo describes one authorized public key entry without exposing private data.
type SSHKeyInfo struct {
	Index       int    `json:"index"`
	KeyType     string `json:"key_type"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
	Preview     string `json:"preview"`
}

// SSHHandler manages SSH over Cloudflare Tunnel, authorized_keys, PasswordAuthentication, and fail2ban.
type SSHHandler struct {
	tunnelMgr       *tunnel.Manager
	authKeysPath    string
	sshdConfigPath  string
	authLogPaths    []string
	validateSSHD    func() error
	reloadSSHD      func() error
	fail2banStatus  func() (bool, []string)
	fail2banUnban   func(ip string) error
	isServiceActive func(name string) bool
}

// NewSSHHandler creates an SSHHandler with production Linux paths.
func NewSSHHandler(tunnelMgr *tunnel.Manager) *SSHHandler {
	return &SSHHandler{
		tunnelMgr:      tunnelMgr,
		authKeysPath:   "/root/.ssh/authorized_keys",
		sshdConfigPath: "/etc/ssh/sshd_config",
		authLogPaths:   []string{"/var/log/messages", "/var/log/auth.log", "/var/log/secure"},
		validateSSHD: func() error {
			out, err := exec.Command("sshd", "-t").CombinedOutput()
			if err != nil {
				return fmt.Errorf("sshd config validation failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		},
		reloadSSHD: func() error {
			if err := svc.Default().Reload("sshd"); err == nil {
				return nil
			}
			if err := svc.Default().Restart("sshd"); err == nil {
				return nil
			}
			if err := svc.Default().Reload("ssh"); err == nil {
				return nil
			}
			return svc.Default().Restart("ssh")
		},
		fail2banStatus: queryFail2banSSHStatus,
		fail2banUnban: func(ip string) error {
			out, err := exec.Command("fail2ban-client", "set", "sshd", "unbanip", ip).CombinedOutput()
			if err != nil {
				return fmt.Errorf("fail2ban unban failed: %s", strings.TrimSpace(string(out)))
			}
			return nil
		},
		isServiceActive: func(name string) bool {
			ok, _ := svc.Default().IsActive(name)
			return ok
		},
	}
}

func requireLinuxMode(c *gin.Context) bool {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "SSH Tunnel management is only available in Linux/PortixOS mode (use Android Lab for device access)")
		return false
	}
	return true
}

func setSetting(key, value string) error {
	_, err := database.DB().Exec(
		"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value,
	)
	return err
}

func getSetting(key string) string {
	var val string
	_ = database.DB().QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&val)
	return val
}

func (h *SSHHandler) readSSHTunnelState() (enabled bool, domain, target string) {
	domain = getCurrentSSHDomain()
	enabledStr := getSetting("ssh_enabled")
	if domain != "" && database.DB() != nil {
		_ = database.DB().QueryRow(
			"SELECT target FROM tunnel_ingress_rules WHERE LOWER(domain) = ? LIMIT 1",
			strings.ToLower(domain),
		).Scan(&target)
	}
	if target == "" {
		target = "ssh://127.0.0.1:22"
	}
	if enabledStr == "" {
		enabled = domain != ""
	} else {
		enabled = enabledStr == "true" && domain != ""
	}
	return enabled, domain, target
}

func parseSSHKeyLine(line string, idx int) (SSHKeyInfo, string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return SSHKeyInfo{}, "", false
	}
	fields := strings.Fields(trimmed)
	if len(fields) < 2 {
		return SSHKeyInfo{}, "", false
	}
	keyType := fields[0]
	body := fields[1]
	comment := ""
	if len(fields) >= 3 {
		comment = strings.Join(fields[2:], " ")
	}
	fp := "SHA256:unknown"
	if raw, err := base64.StdEncoding.DecodeString(body); err == nil {
		sum := sha256.Sum256(raw)
		fp = "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	}
	preview := body
	if len(preview) > 20 {
		preview = preview[:10] + "…" + preview[len(preview)-8:]
	}
	canonical := keyType + " " + body
	return SSHKeyInfo{
		Index:       idx,
		KeyType:     keyType,
		Fingerprint: fp,
		Comment:     comment,
		Preview:     keyType + " " + preview,
	}, canonical, true
}

func (h *SSHHandler) readAuthorizedKeys() ([]SSHKeyInfo, []string, []string, error) {
	data, err := os.ReadFile(h.authKeysPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []SSHKeyInfo{}, []string{}, []string{}, nil
		}
		return nil, nil, nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	keys := []SSHKeyInfo{}
	rawLines := []string{}
	canonicals := []string{}
	for _, ln := range lines {
		info, canonical, ok := parseSSHKeyLine(ln, len(keys))
		if !ok {
			continue
		}
		keys = append(keys, info)
		rawLines = append(rawLines, strings.TrimSpace(ln))
		canonicals = append(canonicals, canonical)
	}
	return keys, rawLines, canonicals, nil
}

func (h *SSHHandler) writeAuthorizedKeys(lines []string) error {
	if err := os.MkdirAll(filepath.Dir(h.authKeysPath), 0700); err != nil {
		return err
	}
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	tmp := h.authKeysPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, h.authKeysPath)
}

var passwordAuthLineRe = regexp.MustCompile(`(?i)^\s*#?\s*PasswordAuthentication\s+(yes|no)\b.*$`)

func (h *SSHHandler) readPasswordAuth() bool {
	data, err := os.ReadFile(h.sshdConfigPath)
	if err != nil {
		return true
	}
	for _, ln := range strings.Split(string(data), "\n") {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		fields := strings.Fields(trim)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "PasswordAuthentication") {
			return strings.EqualFold(fields[1], "yes")
		}
	}
	return true // OpenSSH default
}

func setPasswordAuthContent(raw string, enabled bool) string {
	val := "no"
	if enabled {
		val = "yes"
	}
	desired := "PasswordAuthentication " + val
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	replaced := false
	for i, ln := range lines {
		if passwordAuthLineRe.MatchString(ln) {
			if !replaced {
				lines[i] = desired
				replaced = true
			} else if !strings.HasPrefix(strings.TrimSpace(ln), "#") {
				lines[i] = "# " + strings.TrimSpace(ln)
			}
		}
	}
	if !replaced {
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines[len(lines)-1] = desired
			lines = append(lines, "")
		} else {
			lines = append(lines, desired, "")
		}
	}
	return strings.Join(lines, "\n")
}

func queryFail2banSSHStatus() (bool, []string) {
	out, err := exec.Command("fail2ban-client", "status", "sshd").CombinedOutput()
	if err != nil {
		return false, []string{}
	}
	banned := []string{}
	for _, ln := range strings.Split(string(out), "\n") {
		if idx := strings.Index(ln, "Banned IP list:"); idx >= 0 {
			rest := strings.TrimSpace(ln[idx+len("Banned IP list:"):])
			if rest != "" {
				banned = append(banned, strings.Fields(rest)...)
			}
		}
	}
	return true, banned
}

func (h *SSHHandler) readRecentAuthLogs(maxLines int) []string {
	for _, p := range h.authLogPaths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		all := strings.Split(string(data), "\n")
		matched := []string{}
		for i := len(all) - 1; i >= 0 && len(matched) < maxLines; i-- {
			ln := strings.TrimSpace(all[i])
			if ln == "" {
				continue
			}
			low := strings.ToLower(ln)
			if strings.Contains(low, "sshd") || strings.Contains(low, "dropbear") {
				matched = append(matched, ln)
			}
		}
		// Reverse back to chronological order
		for i, j := 0, len(matched)-1; i < j; i, j = i+1, j-1 {
			matched[i], matched[j] = matched[j], matched[i]
		}
		return matched
	}
	return []string{}
}

func buildSSHSnippets(domain string) (cfgSnippet, cmd, winCmd string) {
	if domain == "" {
		return "", "", ""
	}
	cfgSnippet = fmt.Sprintf(
		"Host portixos\n    HostName %s\n    User root\n    ProxyCommand cloudflared access ssh --hostname %%h",
		domain,
	)
	cmd = fmt.Sprintf(`ssh -o ProxyCommand="cloudflared access ssh --hostname %%h" root@%s`, domain)
	winCmd = fmt.Sprintf(`ssh -o ProxyCommand="cloudflared.exe access ssh --hostname %%h" root@%s`, domain)
	return cfgSnippet, cmd, winCmd
}

// GetStatus handles GET /api/ssh/status
func (h *SSHHandler) GetStatus(c *gin.Context) {
	if !requireLinuxMode(c) {
		return
	}
	enabled, domain, target := h.readSSHTunnelState()
	keys, _, _, _ := h.readAuthorizedKeys()
	passwordAuth := h.readPasswordAuth()
	f2bActive, banned := h.fail2banStatus()
	sshdActive := h.isServiceActive("sshd") || h.isServiceActive("ssh")
	tunnelActive := h.isServiceActive("portix-apps-tunnel")
	cfgSnippet, sshCmd, winCmd := buildSSHSnippets(domain)
	zoneRow := loadCloudflareZoneRow()

	httputil.Success(c, gin.H{
		"enabled":            enabled,
		"domain":             domain,
		"target":             target,
		"zone_name":          zoneRow.ZoneName,
		"tunnel_active":      tunnelActive,
		"sshd_active":        sshdActive,
		"password_auth":      passwordAuth,
		"key_count":          len(keys),
		"keys":               keys,
		"fail2ban_active":    f2bActive,
		"fail2ban_banned":    banned,
		"ssh_config_snippet": cfgSnippet,
		"ssh_cmd":            sshCmd,
		"ssh_cmd_windows":    winCmd,
		"recent_auth_logs":   h.readRecentAuthLogs(25),
	})
}

// UpdateTunnel handles PUT /api/ssh/tunnel
func (h *SSHHandler) UpdateTunnel(c *gin.Context) {
	if !requireLinuxMode(c) {
		return
	}
	var req struct {
		Enabled   bool   `json:"enabled"`
		Subdomain string `json:"subdomain"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if h.tunnelMgr == nil {
		httputil.Error(c, http.StatusServiceUnavailable, "tunnel manager not available")
		return
	}

	_, currentDomain, _ := h.readSSHTunnelState()

	if !req.Enabled {
		if currentDomain != "" {
			if err := h.tunnelMgr.RemoveIngressRule(currentDomain); err != nil {
				httputil.Error(c, http.StatusInternalServerError, "failed to remove SSH tunnel rule: "+err.Error())
				return
			}
		}
		_ = setSetting("ssh_enabled", "false")
		_ = setSetting("ssh_domain", "")
		httputil.Success(c, gin.H{
			"enabled": false,
			"domain":  "",
			"message": "SSH Cloudflare Tunnel disabled",
		})
		return
	}

	fqdn, err := EnforceDomainAvailability(nil, req.Subdomain, currentDomain, false)
	if err != nil {
		var dce *DomainCheckError
		if errors.As(err, &dce) {
			c.JSON(dce.StatusCode, gin.H{"success": false, "error": dce.Error(), "check": dce.Result})
			return
		}
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	if err := h.tunnelMgr.AddRawIngressRule(fqdn, "ssh://127.0.0.1:22", "custom", 0); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to configure SSH tunnel: "+err.Error())
		return
	}

	// Only remove the old rule after the new rule succeeds so the user is never dropped mid-rename.
	if currentDomain != "" && !strings.EqualFold(currentDomain, fqdn) {
		_ = h.tunnelMgr.RemoveIngressRule(currentDomain)
	}

	_ = setSetting("ssh_enabled", "true")
	_ = setSetting("ssh_domain", fqdn)

	cfgSnippet, sshCmd, winCmd := buildSSHSnippets(fqdn)
	httputil.Success(c, gin.H{
		"enabled":            true,
		"domain":             fqdn,
		"target":             "ssh://127.0.0.1:22",
		"ssh_config_snippet": cfgSnippet,
		"ssh_cmd":            sshCmd,
		"ssh_cmd_windows":    winCmd,
		"message":            fmt.Sprintf("SSH tunnel active on %s", fqdn),
	})
}

// ListKeys handles GET /api/ssh/keys
func (h *SSHHandler) ListKeys(c *gin.Context) {
	if !requireLinuxMode(c) {
		return
	}
	keys, _, _, err := h.readAuthorizedKeys()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to read authorized_keys: "+err.Error())
		return
	}
	httputil.Success(c, keys)
}

// AddKey handles POST /api/ssh/keys
func (h *SSHHandler) AddKey(c *gin.Context) {
	if !requireLinuxMode(c) {
		return
	}
	var req struct {
		PublicKey string `json:"public_key"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "public_key is required")
		return
	}
	trimmed := strings.TrimSpace(req.PublicKey)
	if err := validate.SSHPublicKey(trimmed); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	_, rawLines, canonicals, err := h.readAuthorizedKeys()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	info, canonical, ok := parseSSHKeyLine(trimmed, len(rawLines))
	if !ok {
		httputil.Error(c, http.StatusBadRequest, "malformed SSH public key")
		return
	}
	for _, existing := range canonicals {
		if existing == canonical {
			httputil.Error(c, http.StatusConflict, "this SSH key is already authorized")
			return
		}
	}
	rawLines = append(rawLines, trimmed)
	if err := h.writeAuthorizedKeys(rawLines); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to save authorized_keys: "+err.Error())
		return
	}
	httputil.Created(c, info)
}

// DeleteKey handles DELETE /api/ssh/keys/:index
func (h *SSHHandler) DeleteKey(c *gin.Context) {
	if !requireLinuxMode(c) {
		return
	}
	idx, err := strconv.Atoi(c.Param("index"))
	if err != nil || idx < 0 {
		httputil.Error(c, http.StatusBadRequest, "invalid key index")
		return
	}
	_, rawLines, _, err := h.readAuthorizedKeys()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if idx >= len(rawLines) {
		httputil.Error(c, http.StatusNotFound, "SSH key not found")
		return
	}
	if len(rawLines) == 1 && !h.readPasswordAuth() {
		httputil.Error(c, http.StatusBadRequest, "Cannot delete the last SSH key while password login is disabled (lockout guard)")
		return
	}
	updated := append(append([]string{}, rawLines[:idx]...), rawLines[idx+1:]...)
	if err := h.writeAuthorizedKeys(updated); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to update authorized_keys: "+err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "SSH key removed", "remaining": len(updated)})
}

// UpdateAuth handles PUT /api/ssh/auth
func (h *SSHHandler) UpdateAuth(c *gin.Context) {
	if !requireLinuxMode(c) {
		return
	}
	var req struct {
		PasswordAuth *bool `json:"password_auth"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.PasswordAuth == nil {
		httputil.Error(c, http.StatusBadRequest, "password_auth boolean is required")
		return
	}
	keys, _, _, err := h.readAuthorizedKeys()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to inspect authorized_keys: "+err.Error())
		return
	}
	if !*req.PasswordAuth && len(keys) == 0 {
		httputil.Error(c, http.StatusBadRequest, "Add at least 1 SSH public key before disabling password login (lockout guard)")
		return
	}

	origBytes, err := os.ReadFile(h.sshdConfigPath)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to read sshd_config: "+err.Error())
		return
	}
	next := setPasswordAuthContent(string(origBytes), *req.PasswordAuth)
	if err := os.WriteFile(h.sshdConfigPath, []byte(next), 0644); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "failed to write sshd_config: "+err.Error())
		return
	}
	if err := h.validateSSHD(); err != nil {
		_ = os.WriteFile(h.sshdConfigPath, origBytes, 0644)
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if err := h.reloadSSHD(); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "sshd_config saved but reload failed: "+err.Error())
		return
	}
	httputil.Success(c, gin.H{"password_auth": *req.PasswordAuth, "message": "SSH authentication policy updated"})
}

// UnbanIP handles POST /api/ssh/fail2ban/unban
func (h *SSHHandler) UnbanIP(c *gin.Context) {
	if !requireLinuxMode(c) {
		return
	}
	var req struct {
		IP string `json:"ip"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "ip is required")
		return
	}
	parsed := net.ParseIP(strings.TrimSpace(req.IP))
	if parsed == nil {
		httputil.Error(c, http.StatusBadRequest, "invalid IP address")
		return
	}
	if err := h.fail2banUnban(parsed.String()); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	httputil.Success(c, gin.H{"message": "Unbanned " + parsed.String()})
}
