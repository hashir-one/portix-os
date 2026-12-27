package handlers

import (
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
	"github.com/gin-gonic/gin"
)

// FirewallRule represents a custom rule persisted by the Portix panel.
type FirewallRule struct {
	ID        int    `json:"id"`
	Action    string `json:"action"`   // ACCEPT | DROP
	Protocol  string `json:"protocol"` // tcp | udp
	Port      int    `json:"port"`
	Source    string `json:"source"`
	Iface     string `json:"iface"`
	Comment   string `json:"comment"`
	CreatedAt string `json:"created_at"`
}

// ChainRule represents one parsed rule line from iptables-legacy -S PORTIX_INPUT.
type ChainRule struct {
	LineNum   int    `json:"line_num"`
	Spec      string `json:"spec"`
	Protected bool   `json:"protected"`
}

// Fail2banJailInfo summarizes one fail2ban jail and its currently banned IPs.
type Fail2banJailInfo struct {
	Name   string   `json:"name"`
	Banned []string `json:"banned"`
	Total  int      `json:"total"`
}

// FirewallHandler manages custom PORTIX_INPUT rules safely without touching Docker chains.
type FirewallHandler struct {
	customConfPath string
	iptBin         string
	runCmd         func(name string, args ...string) (string, error)
}

var (
	fwJailRe       = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)
	fwAllowedIface = map[string]bool{"": true, "wlan0": true, "rndis0": true, "usb0": true, "lo": true}
)

// NewFirewallHandler returns a FirewallHandler targeting iptables-legacy on PortixOS.
func NewFirewallHandler() *FirewallHandler {
	ipt := "iptables-legacy"
	if _, err := exec.LookPath("iptables-legacy"); err != nil {
		ipt = "iptables"
	}
	return &FirewallHandler{
		customConfPath: "/etc/portix/firewall-custom.conf",
		iptBin:         ipt,
		runCmd: func(name string, args ...string) (string, error) {
			out, err := exec.Command(name, args...).CombinedOutput()
			return strings.TrimSpace(string(out)), err
		},
	}
}

func requireFirewallLinux(c *gin.Context) bool {
	if config.Get().Mode == config.ModeAndroid {
		httputil.Error(c, http.StatusBadRequest, "Firewall management is only available in Linux/PortixOS mode")
		return false
	}
	return true
}

func validateFirewallRule(r *FirewallRule) error {
	r.Action = strings.ToUpper(strings.TrimSpace(r.Action))
	if r.Action == "" {
		r.Action = "ACCEPT"
	}
	if r.Action != "ACCEPT" && r.Action != "DROP" {
		return fmt.Errorf("action must be ACCEPT or DROP")
	}
	r.Protocol = strings.ToLower(strings.TrimSpace(r.Protocol))
	if r.Protocol == "" {
		r.Protocol = "tcp"
	}
	if r.Protocol != "tcp" && r.Protocol != "udp" {
		return fmt.Errorf("protocol must be tcp or udp")
	}
	if r.Port < 1 || r.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	r.Source = strings.TrimSpace(r.Source)
	if r.Source != "" {
		if strings.Contains(r.Source, "/") {
			if _, _, err := net.ParseCIDR(r.Source); err != nil {
				return fmt.Errorf("invalid CIDR source: %s", r.Source)
			}
		} else {
			ip := net.ParseIP(r.Source)
			if ip == nil || ip.To4() == nil {
				return fmt.Errorf("source must be a valid IPv4 address or CIDR")
			}
		}
	}
	r.Iface = strings.TrimSpace(r.Iface)
	if !fwAllowedIface[r.Iface] {
		return fmt.Errorf("interface %q is not allowed", r.Iface)
	}
	r.Comment = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(r.Comment, "\n", " "), "\r", " "))
	if len(r.Comment) > 80 {
		r.Comment = r.Comment[:80]
	}
	// Prevent accidental total SSH/panel lockout when dropping traffic from any source.
	if r.Action == "DROP" && r.Source == "" && (r.Port == 22 || r.Port == 8443) {
		return fmt.Errorf("refusing to DROP port %d from all sources (lockout guard)", r.Port)
	}
	return nil
}

func buildIPTablesArgs(r FirewallRule) []string {
	var args []string
	if r.Source != "" {
		args = append(args, "-s", r.Source)
	}
	if r.Iface != "" {
		args = append(args, "-i", r.Iface)
	}
	args = append(args, "-p", r.Protocol, "--dport", strconv.Itoa(r.Port), "-j", r.Action)
	return args
}

func parsePortixInputChain(raw string) ([]ChainRule, int) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []ChainRule
	dropPos := 0
	idx := 0
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if !strings.HasPrefix(ln, "-A PORTIX_INPUT ") {
			continue
		}
		idx++
		spec := strings.TrimPrefix(ln, "-A PORTIX_INPUT ")
		protected := spec == "-i lo -j ACCEPT" ||
			spec == "-i rndis0 -j ACCEPT" ||
			spec == "-i usb0 -j ACCEPT" ||
			spec == "-i docker0 -j ACCEPT" ||
			spec == "-i br-+ -j ACCEPT" ||
			spec == "-j DROP" ||
			strings.Contains(spec, "ctstate RELATED,ESTABLISHED") ||
			strings.Contains(spec, "ctstate ESTABLISHED,RELATED") ||
			strings.Contains(spec, "--sport 67 --dport 68")
		if spec == "-j DROP" {
			dropPos = idx
		}
		out = append(out, ChainRule{LineNum: idx, Spec: spec, Protected: protected})
	}
	if out == nil {
		out = []ChainRule{}
	}
	return out, dropPos
}

func formatCustomConf(rules []FirewallRule) string {
	var b strings.Builder
	b.WriteString("# Portix managed custom PORTIX_INPUT rules (replayed before final DROP)\n")
	b.WriteString("# Format: ACTION PROTOCOL PORT SOURCE_OR_DASH IFACE_OR_DASH\n")
	for _, r := range rules {
		src := r.Source
		if src == "" {
			src = "-"
		}
		iface := r.Iface
		if iface == "" {
			iface = "-"
		}
		fmt.Fprintf(&b, "%s %s %d %s %s\n", r.Action, r.Protocol, r.Port, src, iface)
	}
	return b.String()
}

func (h *FirewallHandler) listCustomRules() ([]FirewallRule, error) {
	rows, err := database.DB().Query(
		"SELECT id, action, protocol, port, COALESCE(source,''), COALESCE(iface,''), COALESCE(comment,''), COALESCE(created_at,'') FROM firewall_rules ORDER BY id ASC",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []FirewallRule
	for rows.Next() {
		var r FirewallRule
		if err := rows.Scan(&r.ID, &r.Action, &r.Protocol, &r.Port, &r.Source, &r.Iface, &r.Comment, &r.CreatedAt); err == nil {
			list = append(list, r)
		}
	}
	if list == nil {
		list = []FirewallRule{}
	}
	return list, nil
}

func (h *FirewallHandler) syncCustomConf() error {
	rules, err := h.listCustomRules()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(h.customConfPath), 0755); err != nil {
		return err
	}
	tmp := h.customConfPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(formatCustomConf(rules)), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, h.customConfPath)
}

func (h *FirewallHandler) queryFail2banJails() (bool, []Fail2banJailInfo) {
	out, err := h.runCmd("fail2ban-client", "status")
	if err != nil {
		return false, []Fail2banJailInfo{}
	}
	var names []string
	for _, ln := range strings.Split(out, "\n") {
		if idx := strings.Index(ln, "Jail list:"); idx >= 0 {
			raw := strings.TrimSpace(ln[idx+len("Jail list:"):])
			for _, p := range strings.Split(raw, ",") {
				name := strings.TrimSpace(p)
				if name != "" && fwJailRe.MatchString(name) {
					names = append(names, name)
				}
			}
		}
	}
	var jails []Fail2banJailInfo
	for _, name := range names {
		jOut, err := h.runCmd("fail2ban-client", "status", name)
		banned := []string{}
		if err == nil {
			for _, ln := range strings.Split(jOut, "\n") {
				if idx := strings.Index(ln, "Banned IP list:"); idx >= 0 {
					rest := strings.TrimSpace(ln[idx+len("Banned IP list:"):])
					if rest != "" {
						banned = append(banned, strings.Fields(rest)...)
					}
				}
			}
		}
		jails = append(jails, Fail2banJailInfo{Name: name, Banned: banned, Total: len(banned)})
	}
	if jails == nil {
		jails = []Fail2banJailInfo{}
	}
	return true, jails
}

// Status handles GET /api/firewall/status
func (h *FirewallHandler) Status(c *gin.Context) {
	if !requireFirewallLinux(c) {
		return
	}
	raw, err := h.runCmd(h.iptBin, "-S", "PORTIX_INPUT")
	chainReady := err == nil
	chainRules, dropPos := []ChainRule{}, 0
	if chainReady {
		chainRules, dropPos = parsePortixInputChain(raw)
	}
	custom, err := h.listCustomRules()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	f2bActive, jails := h.queryFail2banJails()
	totalBanned := 0
	for _, j := range jails {
		totalBanned += j.Total
	}
	httputil.Success(c, gin.H{
		"iptables_bin":    h.iptBin,
		"chain_ready":     chainReady,
		"drop_position":   dropPos,
		"chain_rules":     chainRules,
		"custom_rules":    custom,
		"fail2ban_active": f2bActive,
		"fail2ban_jails":  jails,
		"total_banned":    totalBanned,
	})
}

// AddRule handles POST /api/firewall/rules
func (h *FirewallHandler) AddRule(c *gin.Context) {
	if !requireFirewallLinux(c) {
		return
	}
	var req FirewallRule
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "invalid firewall rule payload")
		return
	}
	if err := validateFirewallRule(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	var dup int
	_ = database.DB().QueryRow(
		"SELECT COUNT(*) FROM firewall_rules WHERE action=? AND protocol=? AND port=? AND COALESCE(source,'')=? AND COALESCE(iface,'')=?",
		req.Action, req.Protocol, req.Port, req.Source, req.Iface,
	).Scan(&dup)
	if dup > 0 {
		httputil.Error(c, http.StatusConflict, "an identical firewall rule already exists")
		return
	}

	raw, err := h.runCmd(h.iptBin, "-S", "PORTIX_INPUT")
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, "PORTIX_INPUT chain unavailable: "+err.Error())
		return
	}
	_, dropPos := parsePortixInputChain(raw)

	spec := buildIPTablesArgs(req)
	var cmdArgs []string
	if dropPos > 0 {
		cmdArgs = append([]string{"-I", "PORTIX_INPUT", strconv.Itoa(dropPos)}, spec...)
	} else {
		cmdArgs = append([]string{"-A", "PORTIX_INPUT"}, spec...)
	}
	if out, err := h.runCmd(h.iptBin, cmdArgs...); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "iptables failed: "+out+" "+err.Error())
		return
	}

	res, err := database.DB().Exec(
		"INSERT INTO firewall_rules (action, protocol, port, source, iface, comment) VALUES (?, ?, ?, ?, ?, ?)",
		req.Action, req.Protocol, req.Port, req.Source, req.Iface, req.Comment,
	)
	if err != nil {
		// Roll back live iptables entry if DB insert failed.
		_, _ = h.runCmd(h.iptBin, append([]string{"-D", "PORTIX_INPUT"}, spec...)...)
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	id, _ := res.LastInsertId()
	req.ID = int(id)
	_ = h.syncCustomConf()
	httputil.Created(c, req)
}

// DeleteRule handles DELETE /api/firewall/rules/:id
func (h *FirewallHandler) DeleteRule(c *gin.Context) {
	if !requireFirewallLinux(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		httputil.Error(c, http.StatusBadRequest, "invalid rule ID")
		return
	}
	var r FirewallRule
	err = database.DB().QueryRow(
		"SELECT id, action, protocol, port, COALESCE(source,''), COALESCE(iface,''), COALESCE(comment,'') FROM firewall_rules WHERE id = ?",
		id,
	).Scan(&r.ID, &r.Action, &r.Protocol, &r.Port, &r.Source, &r.Iface, &r.Comment)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, "firewall rule not found")
		return
	}
	spec := append([]string{"-D", "PORTIX_INPUT"}, buildIPTablesArgs(r)...)
	_, _ = h.runCmd(h.iptBin, spec...) // Ignore "Bad rule" if already cleared externally
	if _, err := database.DB().Exec("DELETE FROM firewall_rules WHERE id = ?", id); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	_ = h.syncCustomConf()
	httputil.Success(c, gin.H{"deleted": id})
}

func (h *FirewallHandler) fail2banAction(c *gin.Context, action string) {
	if !requireFirewallLinux(c) {
		return
	}
	var req struct {
		Jail string `json:"jail"`
		IP   string `json:"ip"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		httputil.Error(c, http.StatusBadRequest, "jail and ip are required")
		return
	}
	jail := strings.TrimSpace(req.Jail)
	if jail == "" {
		jail = "sshd"
	}
	if !fwJailRe.MatchString(jail) {
		httputil.Error(c, http.StatusBadRequest, "invalid fail2ban jail name")
		return
	}
	parsed := net.ParseIP(strings.TrimSpace(req.IP))
	if parsed == nil {
		httputil.Error(c, http.StatusBadRequest, "invalid IP address")
		return
	}
	if out, err := h.runCmd("fail2ban-client", "set", jail, action, parsed.String()); err != nil {
		httputil.Error(c, http.StatusInternalServerError, "fail2ban "+action+" failed: "+out)
		return
	}
	httputil.Success(c, gin.H{"jail": jail, "ip": parsed.String(), "action": action})
}

// BanIP handles POST /api/firewall/fail2ban/ban
func (h *FirewallHandler) BanIP(c *gin.Context) {
	h.fail2banAction(c, "banip")
}

// UnbanIP handles POST /api/firewall/fail2ban/unban
func (h *FirewallHandler) UnbanIP(c *gin.Context) {
	h.fail2banAction(c, "unbanip")
}
