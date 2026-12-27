package validate

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	siteNameRe      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
	domainRe        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`)
	usernameRe      = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)
	phpVersionRe    = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	containerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	fileNameRe      = regexp.MustCompile(`^[^/\\\x00]+$`)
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
