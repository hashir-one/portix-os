package tunnel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const cloudflareAPI = "https://api.cloudflare.com/client/v4"

// APIError classifies Cloudflare API failures so callers can distinguish
// genuinely missing/deleted tunnels (404) or invalid tokens (401/403) from
// transient offline, DNS, timeout, or 5xx/429 conditions.
type APIError struct {
	StatusCode int
	Codes      []int
	Message    string
	Network    bool
	Err        error
}

func (e *APIError) Error() string { return e.Message }

func (e *APIError) Unwrap() error { return e.Err }

func (e *APIError) IsNotFound() bool {
	if e.StatusCode == http.StatusNotFound {
		return true
	}
	for _, code := range e.Codes {
		if code == 1003 || code == 1012 || code == 7003 {
			return true
		}
	}
	low := strings.ToLower(e.Message)
	return strings.Contains(low, "not found") || strings.Contains(low, "could not find")
}

func (e *APIError) IsAuthError() bool {
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
		return true
	}
	for _, code := range e.Codes {
		if code == 6003 || code == 9103 || code == 9109 || code == 10000 {
			return true
		}
	}
	return false
}

func (e *APIError) IsNetworkError() bool { return e.Network }

// IsNotFoundError reports whether err indicates a resource is genuinely absent in Cloudflare.
func IsNotFoundError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsNotFound()
}

// IsAuthError reports whether err indicates invalid/unauthorized Cloudflare credentials.
func IsAuthError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsAuthError()
}

// IsNetworkError reports whether err was caused by offline/DNS/timeout transport failure.
func IsNetworkError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.IsNetworkError()
}

// CloudflareClient handles all Cloudflare API interactions
type CloudflareClient struct {
	apiToken  string
	accountID string
	zoneID    string
	zoneName  string
	baseURL   string
	client    *http.Client
}

// SetBaseURLForTest overrides the Cloudflare API endpoint for integration tests.
func (c *CloudflareClient) SetBaseURLForTest(url string) {
	c.baseURL = url
}

// NewCloudflareClient creates a new Cloudflare API client
func NewCloudflareClient(apiToken, accountID, zoneID, zoneName string) *CloudflareClient {
	return &CloudflareClient{
		apiToken:  apiToken,
		accountID: accountID,
		zoneID:    zoneID,
		zoneName:  zoneName,
		baseURL:   cloudflareAPI,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// --- API Request Helpers ---

type cfResponse struct {
	Success  bool              `json:"success"`
	Errors   []cfError         `json:"errors"`
	Messages json.RawMessage   `json:"messages"`
	Result   json.RawMessage   `json:"result"`
}

type cfError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *CloudflareClient) doRequest(method, path string, body interface{}) (*cfResponse, error) {
	return c.doRequestWithTimeout(method, path, body, 30*time.Second)
}

func (c *CloudflareClient) doRequestWithTimeout(method, path string, body interface{}, timeout time.Duration) (*cfResponse, error) {
	var reqBody io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reqBody = bytes.NewReader(data)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	base := c.baseURL
	if base == "" {
		base = cloudflareAPI
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, reqBody)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+c.apiToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, &APIError{
			Message: fmt.Sprintf("cloudflare API request failed: %v", err),
			Network: true,
			Err:     err,
		}
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, &APIError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("failed to read Cloudflare response: %v", err),
			Network:    true,
			Err:        err,
		}
	}

	var cfResp cfResponse
	if err := json.Unmarshal(rawBody, &cfResp); err != nil {
		return nil, &APIError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("cloudflare API returned HTTP %d (non-JSON response)", resp.StatusCode),
			Err:        err,
		}
	}

	if !cfResp.Success || resp.StatusCode >= 400 {
		if len(cfResp.Errors) > 0 {
			var errMsgs []string
			var codes []int
			for _, e := range cfResp.Errors {
				errMsgs = append(errMsgs, fmt.Sprintf("%s (code %d)", e.Message, e.Code))
				codes = append(codes, e.Code)
			}
			return nil, &APIError{
				StatusCode: resp.StatusCode,
				Codes:      codes,
				Message:    fmt.Sprintf("cloudflare API errors (HTTP %d): %s", resp.StatusCode, strings.Join(errMsgs, "; ")),
			}
		}
		return nil, &APIError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("cloudflare API returned unsuccessful response (HTTP %d)", resp.StatusCode),
		}
	}

	return &cfResp, nil
}

// --- Zone Operations ---

// Zone represents a Cloudflare zone
type Zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ListZones returns all zones in the account
func (c *CloudflareClient) ListZones() ([]Zone, error) {
	resp, err := c.doRequest("GET", "/zones?per_page=50", nil)
	if err != nil {
		return nil, err
	}

	var zones []Zone
	if err := json.Unmarshal(resp.Result, &zones); err != nil {
		return nil, err
	}
	return zones, nil
}

// --- DNS Operations ---

// DNSRecord represents a Cloudflare DNS record
type DNSRecord struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied bool   `json:"proxied"`
}

// CreateDNSRecord creates or updates a CNAME record pointing to the tunnel.
// It refuses to silently overwrite non-CNAME records (A/AAAA/TXT/MX) or foreign CNAMEs.
func (c *CloudflareClient) CreateDNSRecord(subdomain, tunnelID string) (*DNSRecord, error) {
	tunnelTarget := fmt.Sprintf("%s.cfargotunnel.com", tunnelID)

	records, err := c.ListDNSRecordsByName(subdomain)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect existing DNS records for %s: %w", subdomain, err)
	}
	if len(records) > 0 {
		for _, rec := range records {
			if rec.Type != "CNAME" {
				return nil, fmt.Errorf("DNS conflict: %s already has a %s record (%s)", subdomain, rec.Type, rec.Content)
			}
			// If it already points to our tunnel target, return it directly
			if strings.EqualFold(strings.TrimSuffix(rec.Content, "."), tunnelTarget) {
				return &rec, nil
			}
			// If it points to a different cfargotunnel.com tunnel (Portix repair/migration), update it
			if strings.HasSuffix(strings.ToLower(rec.Content), ".cfargotunnel.com") {
				update := DNSRecord{
					Type:    "CNAME",
					Name:    subdomain,
					Content: tunnelTarget,
					TTL:     1,
					Proxied: true,
				}
				resp, uerr := c.doRequest("PUT", fmt.Sprintf("/zones/%s/dns_records/%s", c.zoneID, rec.ID), update)
				if uerr != nil {
					return nil, fmt.Errorf("failed to update existing DNS record: %w", uerr)
				}
				var updated DNSRecord
				if uerr := json.Unmarshal(resp.Result, &updated); uerr != nil {
					return nil, uerr
				}
				return &updated, nil
			}
			return nil, fmt.Errorf("DNS conflict: %s already points to external target %s", subdomain, rec.Content)
		}
	}

	// No existing record — create new one
	record := DNSRecord{
		Type:    "CNAME",
		Name:    subdomain,
		Content: tunnelTarget,
		TTL:     1, // Auto
		Proxied: true,
	}

	resp, err := c.doRequest("POST", fmt.Sprintf("/zones/%s/dns_records", c.zoneID), record)
	if err != nil {
		return nil, err
	}

	var created DNSRecord
	if err := json.Unmarshal(resp.Result, &created); err != nil {
		return nil, err
	}
	return &created, nil
}

// DeleteDNSRecord removes a DNS record by ID
func (c *CloudflareClient) DeleteDNSRecord(recordID string) error {
	_, err := c.doRequest("DELETE", fmt.Sprintf("/zones/%s/dns_records/%s", c.zoneID, recordID), nil)
	return err
}

// UpsertAAAARecord creates or updates a Cloudflare AAAA record for direct IPv6 hosting.
// It refuses to silently overwrite unrelated A/TXT/MX or non-tunnel CNAME records.
func (c *CloudflareClient) UpsertAAAARecord(fqdn, ipv6 string, proxied bool, allowReplaceTunnelCNAME bool) (*DNSRecord, error) {
	fqdn = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fqdn), "."))
	ip := net.ParseIP(strings.TrimSpace(ipv6))
	if ip == nil || ip.To4() != nil {
		return nil, fmt.Errorf("invalid IPv6 address: %q", ipv6)
	}
	canonIP := ip.String()

	records, err := c.ListDNSRecordsByName(fqdn)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect existing DNS records for %s: %w", fqdn, err)
	}
	for _, rec := range records {
		switch rec.Type {
		case "AAAA":
			if rec.Content == canonIP && rec.Proxied == proxied {
				return &rec, nil
			}
			update := DNSRecord{Type: "AAAA", Name: fqdn, Content: canonIP, TTL: 1, Proxied: proxied}
			resp, uerr := c.doRequest("PUT", fmt.Sprintf("/zones/%s/dns_records/%s", c.zoneID, rec.ID), update)
			if uerr != nil {
				return nil, fmt.Errorf("failed to update AAAA record for %s: %w", fqdn, uerr)
			}
			var updated DNSRecord
			if uerr := json.Unmarshal(resp.Result, &updated); uerr != nil {
				return nil, uerr
			}
			return &updated, nil
		case "CNAME":
			if allowReplaceTunnelCNAME && strings.HasSuffix(strings.ToLower(rec.Content), ".cfargotunnel.com") {
				// Replace tunnel CNAME cleanly with proxied AAAA (delete + create because CF API forbids changing type across CNAME->AAAA via PUT in some zones).
				if derr := c.DeleteDNSRecord(rec.ID); derr != nil {
					return nil, fmt.Errorf("failed to replace tunnel CNAME for %s: %w", fqdn, derr)
				}
				continue
			}
			return nil, fmt.Errorf("DNS conflict: %s already has a CNAME record (%s)", fqdn, rec.Content)
		default:
			return nil, fmt.Errorf("DNS conflict: %s already has a %s record (%s)", fqdn, rec.Type, rec.Content)
		}
	}

	record := DNSRecord{Type: "AAAA", Name: fqdn, Content: canonIP, TTL: 1, Proxied: proxied}
	resp, err := c.doRequest("POST", fmt.Sprintf("/zones/%s/dns_records", c.zoneID), record)
	if err != nil {
		return nil, err
	}
	var created DNSRecord
	if err := json.Unmarshal(resp.Result, &created); err != nil {
		return nil, err
	}
	return &created, nil
}

// RevertToTunnelCNAME safely switches a Portix-managed AAAA record back to <tunnelID>.cfargotunnel.com.
func (c *CloudflareClient) RevertToTunnelCNAME(fqdn, tunnelID, expectedIPv6 string) (*DNSRecord, error) {
	fqdn = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fqdn), "."))
	tunnelTarget := fmt.Sprintf("%s.cfargotunnel.com", strings.TrimSpace(tunnelID))
	if tunnelID == "" {
		return nil, fmt.Errorf("tunnel ID is required to revert %s", fqdn)
	}
	exp := strings.TrimSpace(expectedIPv6)
	if ip := net.ParseIP(exp); ip != nil {
		exp = ip.String()
	}

	records, err := c.ListDNSRecordsByName(fqdn)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect existing DNS records for %s: %w", fqdn, err)
	}
	for _, rec := range records {
		if rec.Type == "CNAME" && strings.EqualFold(strings.TrimSuffix(rec.Content, "."), tunnelTarget) {
			return &rec, nil
		}
		if rec.Type == "AAAA" {
			cur := rec.Content
			if ip := net.ParseIP(cur); ip != nil {
				cur = ip.String()
			}
			if exp != "" && cur != exp {
				return nil, fmt.Errorf("refusing to overwrite foreign AAAA record on %s (%s != %s)", fqdn, cur, exp)
			}
			if derr := c.DeleteDNSRecord(rec.ID); derr != nil {
				return nil, fmt.Errorf("failed to remove AAAA record for %s: %w", fqdn, derr)
			}
			continue
		}
		if rec.Type == "CNAME" && strings.HasSuffix(strings.ToLower(rec.Content), ".cfargotunnel.com") {
			continue
		}
		return nil, fmt.Errorf("DNS conflict: %s already has a %s record (%s)", fqdn, rec.Type, rec.Content)
	}
	return c.CreateDNSRecord(fqdn, tunnelID)
}

// ListDNSRecordsByName finds all DNS records matching name across every record type (A, AAAA, CNAME, TXT, MX, etc.).
func (c *CloudflareClient) ListDNSRecordsByName(name string) ([]DNSRecord, error) {
	if c.zoneID == "" {
		return nil, fmt.Errorf("cloudflare zone ID not configured")
	}
	resp, err := c.doRequest("GET", fmt.Sprintf("/zones/%s/dns_records?name=%s", c.zoneID, url.QueryEscape(name)), nil)
	if err != nil {
		return nil, err
	}
	var records []DNSRecord
	if err := json.Unmarshal(resp.Result, &records); err != nil {
		return nil, err
	}
	return records, nil
}

// GetDNSRecordByName finds a CNAME DNS record by name
func (c *CloudflareClient) GetDNSRecordByName(name string) (*DNSRecord, error) {
	resp, err := c.doRequest("GET", fmt.Sprintf("/zones/%s/dns_records?name=%s&type=CNAME", c.zoneID, url.QueryEscape(name)), nil)
	if err != nil {
		return nil, err
	}

	var records []DNSRecord
	if err := json.Unmarshal(resp.Result, &records); err != nil {
		return nil, err
	}

	if len(records) == 0 {
		return nil, fmt.Errorf("DNS record not found: %s", name)
	}
	return &records[0], nil
}

// --- Tunnel Operations ---

// Tunnel represents a Cloudflare tunnel
type Tunnel struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// CreateTunnel creates a new Cloudflare tunnel
func (c *CloudflareClient) CreateTunnel(name string) (*Tunnel, string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, "", fmt.Errorf("failed to generate tunnel secret: %w", err)
	}
	secretB64 := base64.StdEncoding.EncodeToString(secret)

	body := map[string]interface{}{
		"name":          name,
		"tunnel_secret": secretB64,
		"config_src":    "local",
	}

	resp, err := c.doRequest("POST", fmt.Sprintf("/accounts/%s/cfd_tunnel", c.accountID), body)
	if err != nil {
		return nil, "", err
	}

	var tunnel Tunnel
	if err := json.Unmarshal(resp.Result, &tunnel); err != nil {
		return nil, "", err
	}

	return &tunnel, secretB64, nil
}

// DeleteTunnel deletes a Cloudflare tunnel
func (c *CloudflareClient) DeleteTunnel(tunnelID string) error {
	_, err := c.doRequest("DELETE", fmt.Sprintf("/accounts/%s/cfd_tunnel/%s", c.accountID, tunnelID), nil)
	return err
}

// GetTunnel retrieves tunnel information
func (c *CloudflareClient) GetTunnel(tunnelID string) (*Tunnel, error) {
	return c.getTunnelWithTimeout(tunnelID, 30*time.Second)
}

// GetTunnelFast retrieves tunnel info with a short timeout suitable for UI status polling.
func (c *CloudflareClient) GetTunnelFast(tunnelID string) (*Tunnel, error) {
	return c.getTunnelWithTimeout(tunnelID, 5*time.Second)
}

func (c *CloudflareClient) getTunnelWithTimeout(tunnelID string, timeout time.Duration) (*Tunnel, error) {
	resp, err := c.doRequestWithTimeout("GET", fmt.Sprintf("/accounts/%s/cfd_tunnel/%s", c.accountID, tunnelID), nil, timeout)
	if err != nil {
		return nil, err
	}

	var tunnel Tunnel
	if err := json.Unmarshal(resp.Result, &tunnel); err != nil {
		return nil, err
	}
	return &tunnel, nil
}

// ListTunnels returns all tunnels for the account
func (c *CloudflareClient) ListTunnels() ([]Tunnel, error) {
	resp, err := c.doRequest("GET", fmt.Sprintf("/accounts/%s/cfd_tunnel?is_deleted=false", c.accountID), nil)
	if err != nil {
		return nil, err
	}

	var tunnels []Tunnel
	if err := json.Unmarshal(resp.Result, &tunnels); err != nil {
		return nil, err
	}
	return tunnels, nil
}

// VerifyToken checks if the API token is valid
func (c *CloudflareClient) VerifyToken() error {
	_, err := c.doRequest("GET", "/user/tokens/verify", nil)
	return err
}
