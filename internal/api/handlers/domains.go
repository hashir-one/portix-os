package handlers

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/httputil"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/validate"
	"github.com/gin-gonic/gin"
)

// DNSLookup abstracts Cloudflare DNS record lookups so handlers are unit-testable.
type DNSLookup interface {
	ListDNSRecordsByName(name string) ([]tunnel.DNSRecord, error)
}

// ExistingDNSInfo summarizes a conflicting DNS record returned to the UI.
type ExistingDNSInfo struct {
	Type    string `json:"type"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

// DomainCheckResult is the structured payload returned by GET /api/domains/check.
type DomainCheckResult struct {
	FQDN           string           `json:"fqdn"`
	ZoneName       string           `json:"zone_name"`
	Status         string           `json:"status"` // free | owned_by_tunnel | taken_local | taken_dns | outside_zone | invalid | cf_offline
	Available      bool             `json:"available"`
	Reason         string           `json:"reason"`
	ConflictSource string           `json:"conflict_source,omitempty"`
	ExistingRecord *ExistingDNSInfo `json:"existing_record,omitempty"`
}

// DomainCheckError wraps a DomainCheckResult with the appropriate HTTP status code.
type DomainCheckError struct {
	StatusCode int
	Result     DomainCheckResult
}

func (e *DomainCheckError) Error() string {
	return e.Result.Reason
}

type cfZoneRow struct {
	APIToken     string
	AccountID    string
	ZoneID       string
	ZoneName     string
	PanelDomain  string
	AppsTunnelID string
}

func loadCloudflareZoneRow() cfZoneRow {
	var row cfZoneRow
	if database.DB() == nil {
		return row
	}
	_ = database.DB().QueryRow(
		`SELECT COALESCE(api_token,''), COALESCE(account_id,''), COALESCE(zone_id,''),
		        COALESCE(zone_name,''), COALESCE(panel_domain,''), COALESCE(tunnel_apps_id,'')
		   FROM cloudflare_config WHERE id = 1`,
	).Scan(&row.APIToken, &row.AccountID, &row.ZoneID, &row.ZoneName, &row.PanelDomain, &row.AppsTunnelID)
	row.ZoneName = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(row.ZoneName), "."))
	row.PanelDomain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(row.PanelDomain), "."))
	return row
}

func loadConfiguredDNSClient(row cfZoneRow) DNSLookup {
	if row.APIToken == "" || row.ZoneID == "" {
		return nil
	}
	return tunnel.NewCloudflareClient(row.APIToken, row.AccountID, row.ZoneID, row.ZoneName)
}

func getCurrentSSHDomain() string {
	if database.DB() == nil {
		return ""
	}
	var dom string
	_ = database.DB().QueryRow("SELECT value FROM settings WHERE key = 'ssh_domain'").Scan(&dom)
	dom = strings.ToLower(strings.TrimSpace(dom))
	if dom != "" {
		return dom
	}
	_ = database.DB().QueryRow(
		"SELECT domain FROM tunnel_ingress_rules WHERE target LIKE 'ssh://%' ORDER BY id DESC LIMIT 1",
	).Scan(&dom)
	return strings.ToLower(strings.TrimSpace(dom))
}

func findLocalDomainConflict(fqdn, excludeDomain string) string {
	if database.DB() == nil {
		return ""
	}
	lower := strings.ToLower(strings.TrimSpace(fqdn))
	excl := strings.ToLower(strings.TrimSpace(excludeDomain))
	if lower == "" || (excl != "" && lower == excl) {
		return ""
	}

	var panelDomain string
	_ = database.DB().QueryRow("SELECT COALESCE(panel_domain,'') FROM cloudflare_config WHERE id = 1").Scan(&panelDomain)
	if strings.EqualFold(strings.TrimSpace(panelDomain), lower) {
		return "Panel domain"
	}

	if sshDom := getCurrentSSHDomain(); sshDom != "" && strings.EqualFold(sshDom, lower) {
		return "SSH tunnel"
	}

	var siteName string
	if err := database.DB().QueryRow("SELECT name FROM sites WHERE LOWER(domain) = ? LIMIT 1", lower).Scan(&siteName); err == nil && siteName != "" {
		return fmt.Sprintf("site %q", siteName)
	}

	var dockerName string
	if err := database.DB().QueryRow("SELECT name FROM docker_apps WHERE LOWER(domain) = ? LIMIT 1", lower).Scan(&dockerName); err == nil && dockerName != "" {
		return fmt.Sprintf("Docker container %q", dockerName)
	}

	var deployName string
	if err := database.DB().QueryRow("SELECT name FROM deploy_apps WHERE LOWER(tunnel_domain) = ? LIMIT 1", lower).Scan(&deployName); err == nil && deployName != "" {
		return fmt.Sprintf("deployed app %q", deployName)
	}

	var appType, target string
	if err := database.DB().QueryRow("SELECT app_type, target FROM tunnel_ingress_rules WHERE LOWER(domain) = ? LIMIT 1", lower).Scan(&appType, &target); err == nil && target != "" {
		return fmt.Sprintf("tunnel ingress rule (%s → %s)", appType, target)
	}

	return ""
}

// CheckDomainAvailability validates syntax/zone membership, scans all local SQLite tables,
// and checks every live Cloudflare DNS record type for fqdn.
func CheckDomainAvailability(cf DNSLookup, zoneName, input, excludeDomain string, allowApex bool) DomainCheckResult {
	zone := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(zoneName), "."))
	excl := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(excludeDomain), "."))

	fqdn, err := validate.NormalizeAndCheckZone(input, zone, allowApex)
	if err != nil {
		status := "invalid"
		if strings.Contains(err.Error(), "outside your connected Cloudflare zone") {
			status = "outside_zone"
		}
		return DomainCheckResult{
			FQDN:      strings.ToLower(strings.TrimSpace(input)),
			ZoneName:  zone,
			Status:    status,
			Available: false,
			Reason:    err.Error(),
		}
	}

	if excl != "" && strings.EqualFold(fqdn, excl) {
		return DomainCheckResult{
			FQDN:      fqdn,
			ZoneName:  zone,
			Status:    "owned_by_tunnel",
			Available: true,
			Reason:    "Currently assigned to this service",
		}
	}

	if conflict := findLocalDomainConflict(fqdn, excl); conflict != "" {
		return DomainCheckResult{
			FQDN:           fqdn,
			ZoneName:       zone,
			Status:         "taken_local",
			Available:      false,
			ConflictSource: conflict,
			Reason:         fmt.Sprintf("Already used by %s", conflict),
		}
	}

	if cf == nil {
		reason := fmt.Sprintf("%s is free locally (Cloudflare DNS not configured)", fqdn)
		if zone != "" {
			reason = fmt.Sprintf("%s is free locally (live DNS check unavailable)", fqdn)
		}
		return DomainCheckResult{
			FQDN:      fqdn,
			ZoneName:  zone,
			Status:    "cf_offline",
			Available: true,
			Reason:    reason,
		}
	}

	records, err := cf.ListDNSRecordsByName(fqdn)
	if err != nil {
		return DomainCheckResult{
			FQDN:      fqdn,
			ZoneName:  zone,
			Status:    "cf_offline",
			Available: true,
			Reason:    fmt.Sprintf("%s is free locally (Cloudflare DNS check failed: %v)", fqdn, err),
		}
	}
	if len(records) > 0 {
		rec := records[0]
		return DomainCheckResult{
			FQDN:      fqdn,
			ZoneName:  zone,
			Status:    "taken_dns",
			Available: false,
			Reason:    fmt.Sprintf("Existing %s record on Cloudflare (%s)", rec.Type, rec.Content),
			ExistingRecord: &ExistingDNSInfo{
				Type:    rec.Type,
				Content: rec.Content,
				Proxied: rec.Proxied,
			},
		}
	}

	label := "Available"
	if zone != "" {
		label = fmt.Sprintf("Available on %s", zone)
	}
	return DomainCheckResult{
		FQDN:      fqdn,
		ZoneName:  zone,
		Status:    "free",
		Available: true,
		Reason:    label,
	}
}

// EnforceDomainAvailability validates and reserves-checks a domain across zone rules,
// local SQLite tables, and Cloudflare DNS before a write operation proceeds.
func EnforceDomainAvailability(cf DNSLookup, input, excludeDomain string, allowApex bool) (string, error) {
	row := loadCloudflareZoneRow()
	if cf == nil {
		cf = loadConfiguredDNSClient(row)
	}
	res := CheckDomainAvailability(cf, row.ZoneName, input, excludeDomain, allowApex)
	if !res.Available {
		code := http.StatusConflict
		if res.Status == "invalid" || res.Status == "outside_zone" {
			code = http.StatusBadRequest
		}
		return "", &DomainCheckError{StatusCode: code, Result: res}
	}
	return res.FQDN, nil
}

// DomainHandler serves zone metadata and live subdomain availability checks.
type DomainHandler struct{}

func NewDomainHandler() *DomainHandler {
	return &DomainHandler{}
}

// GetZoneInfo handles GET /api/domains/zone
func (h *DomainHandler) GetZoneInfo(c *gin.Context) {
	row := loadCloudflareZoneRow()
	httputil.Success(c, gin.H{
		"configured":     row.APIToken != "" && row.ZoneName != "",
		"zone_name":      row.ZoneName,
		"zone_id":        row.ZoneID,
		"panel_domain":   row.PanelDomain,
		"ssh_domain":     getCurrentSSHDomain(),
		"apps_tunnel_id": row.AppsTunnelID,
	})
}

// CheckDomain handles GET /api/domains/check?subdomain=...&exclude_domain=...&allow_apex=...
func (h *DomainHandler) CheckDomain(c *gin.Context) {
	sub := c.Query("subdomain")
	if sub == "" {
		sub = c.Query("domain")
	}
	exclude := c.Query("exclude_domain")
	allowApex := c.Query("allow_apex") == "true" || c.Query("allow_apex") == "1"

	row := loadCloudflareZoneRow()
	cf := loadConfiguredDNSClient(row)
	res := CheckDomainAvailability(cf, row.ZoneName, sub, exclude, allowApex)
	httputil.Success(c, res)
}
