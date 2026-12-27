package validate

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	siteNameRe       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
	domainRe         = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
	subdomainLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	usernameRe       = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)
	phpVersionRe     = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	containerNameRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	fileNameRe       = regexp.MustCompile(`^[^/\\\x00]+$`)
	sshKeyPrefixRe   = regexp.MustCompile(`^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp256|ecdsa-sha2-nistp384|ecdsa-sha2-nistp521)\s+[A-Za-z0-9+/=]{16,}(\s+[^\r\n]*)?$`)
)

func SiteName(name string) error {
	if name == "" {
		return fmt.Errorf("site name is required")
	}
	if !siteNameRe.MatchString(name) {
		return fmt.Errorf("site name must be alphanumeric (dots, hyphens, underscores allowed), 1-63 chars")
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("site name must not contain '..'")
	}
	return nil
}

func Domain(domain string) error {
	if domain == "" {
		return fmt.Errorf("domain is required")
	}
	if !domainRe.MatchString(domain) {
		return fmt.Errorf("invalid domain format")
	}
	if strings.Contains(domain, "..") {
		return fmt.Errorf("domain must not contain '..'")
	}
	// Reject nginx config injection characters
	for _, ch := range []string{";", "{", "}", "`", "\n", "\r"} {
		if strings.Contains(domain, ch) {
			return fmt.Errorf("domain contains invalid character")
		}
	}
	return nil
}

// SubdomainLabel validates a single or dot-separated subdomain prefix (e.g. "blog" or "api.v2").
func SubdomainLabel(sub string) error {
	sub = strings.ToLower(strings.TrimSpace(sub))
	if sub == "" {
		return fmt.Errorf("subdomain is required")
	}
	if len(sub) > 190 {
		return fmt.Errorf("subdomain is too long")
	}
	if strings.Contains(sub, "..") || strings.HasPrefix(sub, ".") || strings.HasSuffix(sub, ".") {
		return fmt.Errorf("invalid subdomain dots")
	}
	for _, part := range strings.Split(sub, ".") {
		if !subdomainLabelRe.MatchString(part) {
			return fmt.Errorf("invalid label %q (use lowercase letters, digits, hyphens; 1-63 chars)", part)
		}
		if part == "localhost" {
			return fmt.Errorf("label 'localhost' is reserved")
		}
	}
	return nil
}

// NormalizeAndCheckZone accepts either a bare subdomain prefix ("blog"), "@" (when allowApex),
// or a full hostname inside zoneName ("blog.example.com"), returning the normalized FQDN.
func NormalizeAndCheckZone(input, zoneName string, allowApex bool) (string, error) {
	raw := strings.ToLower(strings.TrimSpace(input))
	zone := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(zoneName), "."))
	raw = strings.TrimSuffix(raw, ".")
	if raw == "" {
		return "", fmt.Errorf("domain or subdomain is required")
	}
	if zone == "" {
		if err := Domain(raw); err != nil {
			return "", err
		}
		return raw, nil
	}
	if raw == "@" || raw == zone {
		if !allowApex {
			return "", fmt.Errorf("please enter a subdomain prefix before .%s (apex domain is not allowed here)", zone)
		}
		return zone, nil
	}
	suffix := "." + zone
	if strings.HasSuffix(raw, suffix) {
		prefix := strings.TrimSuffix(raw, suffix)
		if err := SubdomainLabel(prefix); err != nil {
			return "", err
		}
		return prefix + suffix, nil
	}
	if strings.Contains(raw, ".") {
		return "", fmt.Errorf("domain %q is outside your connected Cloudflare zone (%s)", raw, zone)
	}
	if err := SubdomainLabel(raw); err != nil {
		return "", err
	}
	return raw + suffix, nil
}

// SSHPublicKey validates a single-line OpenSSH public key (no command/option/newline injection).
func SSHPublicKey(key string) error {
	k := strings.TrimSpace(key)
	if k == "" {
		return fmt.Errorf("public key is required")
	}
	if strings.ContainsAny(k, "\r\n") {
		return fmt.Errorf("public key must be a single line")
	}
	if len(k) > 4096 {
		return fmt.Errorf("public key is too long")
	}
	if !sshKeyPrefixRe.MatchString(k) {
		return fmt.Errorf("unsupported or malformed SSH public key (expected ssh-ed25519, ssh-rsa, or ecdsa-sha2-*)")
	}
	return nil
}

func Username(username string) error {
	if username == "" {
		return fmt.Errorf("username is required")
	}
	if !usernameRe.MatchString(username) {
		return fmt.Errorf("username must be 3-32 alphanumeric characters or underscores")
	}
	return nil
}

func Password(password string) error {
	if len(password) < 8 {
		return fmt.Errorf("password must be at least 8 characters")
	}
	if len(password) > 128 {
		return fmt.Errorf("password must be at most 128 characters")
	}
	return nil
}

func PHPVersion(version string) error {
	if !phpVersionRe.MatchString(version) {
		return fmt.Errorf("PHP version must be in format X.Y (e.g., 8.2)")
	}
	return nil
}

func PortNumber(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	return nil
}

func ContainerName(name string) error {
	if name == "" {
		return fmt.Errorf("container name is required")
	}
	if !containerNameRe.MatchString(name) {
		return fmt.Errorf("container name must be alphanumeric (dots, hyphens, underscores allowed)")
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("container name must not contain '..'")
	}
	return nil
}

func RepoURL(rawURL string) error {
	if rawURL == "" {
		return fmt.Errorf("repository URL is required")
	}
	// Allow git@ SSH URLs
	if strings.HasPrefix(rawURL, "git@") {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid repository URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("repository URL must use http, https, or git@ protocol")
	}
	if u.Host == "" {
		return fmt.Errorf("repository URL must have a host")
	}
	return nil
}

func FileName(name string) error {
	if name == "" {
		return fmt.Errorf("filename is required")
	}
	if !fileNameRe.MatchString(name) {
		return fmt.Errorf("filename must not contain path separators or null bytes")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("filename must not be '.' or '..'")
	}
	if strings.Contains(name, "..") {
		return fmt.Errorf("filename must not contain '..'")
	}
	return nil
}

// NginxSafe validates a string is safe for use in nginx config interpolation.
func NginxSafe(s string) error {
	for _, ch := range []string{";", "{", "}", "`", "'", "\"", "\n", "\r", "$"} {
		if strings.Contains(s, ch) {
			return fmt.Errorf("value contains characters unsafe for nginx config: %q", ch)
		}
	}
	return nil
}

// DBName validates a database or user name.
func DBName(name string) error {
	if name == "" {
		return fmt.Errorf("name cannot be empty")
	}
	if len(name) > 64 {
		return fmt.Errorf("name too long (max 64 characters)")
	}
	matched, _ := regexp.MatchString(`^[a-zA-Z0-9_-]+$`, name)
	if !matched {
		return fmt.Errorf("name must contain only alphanumeric characters, underscores, or hyphens")
	}
	return nil
}
