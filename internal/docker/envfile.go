package docker

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// VolumeMount describes a persistent host bind mount attached to a container.
type VolumeMount struct {
	HostPath      string `json:"host_path"`
	ContainerPath string `json:"container_path"`
	ReadOnly      bool   `json:"read_only,omitempty"`
}

var blockedHostMountPrefixes = []string{
	"/boot",
	"/efs",
	"/proc",
	"/sys",
	"/dev",
	"/root/.ssh",
	"/etc/shadow",
	"/etc/passwd",
	"/etc/portix",
	"/var/run/docker.sock",
}

// ValidateVolumeMounts verifies host and container paths are safe, absolute, and unique.
func ValidateVolumeMounts(mounts []VolumeMount) error {
	seenContainer := map[string]bool{}
	for i, m := range mounts {
		hp := strings.TrimSpace(m.HostPath)
		cp := strings.TrimSpace(m.ContainerPath)
		if hp == "" || cp == "" {
			return fmt.Errorf("volume #%d requires both host_path and container_path", i+1)
		}
		if strings.ContainsAny(hp+cp, "\x00\r\n:") {
			return fmt.Errorf("volume #%d contains invalid characters (':', newline, or NUL)", i+1)
		}
		if !strings.HasPrefix(hp, "/") || !strings.HasPrefix(cp, "/") {
			return fmt.Errorf("volume #%d paths must be absolute (start with '/')", i+1)
		}
		hpClean := path.Clean(hp)
		cpClean := path.Clean(cp)
		if hpClean == "/" || hpClean == "/etc" {
			return fmt.Errorf("volume #%d host path %q is blocked for security", i+1, hp)
		}
		if cpClean == "/" {
			return fmt.Errorf("volume #%d container path cannot be '/'", i+1)
		}
		for _, seg := range strings.Split(hp, "/") {
			if seg == ".." {
				return fmt.Errorf("volume #%d host path %q must not contain '..'", i+1, hp)
			}
		}
		for _, seg := range strings.Split(cp, "/") {
			if seg == ".." {
				return fmt.Errorf("volume #%d container path %q must not contain '..'", i+1, cp)
			}
		}
		for _, prefix := range blockedHostMountPrefixes {
			if hpClean == prefix || strings.HasPrefix(hpClean, prefix+"/") {
				return fmt.Errorf("volume #%d host path %q is blocked for security", i+1, hp)
			}
		}
		if seenContainer[cpClean] {
			return fmt.Errorf("duplicate container volume mount path %q", cpClean)
		}
		seenContainer[cpClean] = true
	}
	return nil
}

// DefaultVolumesForImage returns sensible persistent volume presets for known stateful images.
func DefaultVolumesForImage(appsDir, appName, image string) []VolumeMount {
	low := strings.ToLower(strings.TrimSpace(image))
	if strings.Contains(low, "nginx-proxy-manager") {
		base := path.Join(filepath.ToSlash(appsDir), appName)
		return []VolumeMount{
			{HostPath: path.Join(base, "data"), ContainerPath: "/data"},
			{HostPath: path.Join(base, "letsencrypt"), ContainerPath: "/etc/letsencrypt"},
		}
	}
	return nil
}

// ValidateImageRef checks basic safety of a Docker image reference string.
func ValidateImageRef(image string) error {
	ref := strings.TrimSpace(image)
	if ref == "" {
		return fmt.Errorf("docker image is required")
	}
	if len(ref) > 255 {
		return fmt.Errorf("docker image reference is too long")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("docker image reference must not start with '-'")
	}
	for _, ch := range ref {
		if ch <= 0x20 || ch == 0x7f {
			return fmt.Errorf("docker image reference must not contain whitespace or control characters")
		}
	}
	return nil
}

// ValidateRestartPolicy checks that a container restart policy is allowlisted.
func ValidateRestartPolicy(policy string) error {
	switch strings.TrimSpace(policy) {
	case "", "no", "always", "unless-stopped", "on-failure":
		return nil
	default:
		return fmt.Errorf("invalid restart_policy %q (use unless-stopped, always, on-failure, or no)", policy)
	}
}

// EnvVar represents a single environment variable or build arg.
type EnvVar struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var secretKeyTokens = []string{
	"SECRET", "PASSWORD", "PASSWD", "PASS", "TOKEN", "API_KEY", "APIKEY",
	"PRIVATE", "CLIENT_SECRET", "AUTH", "DATABASE_URL", "REDIS_URL", "MONGO_URI",
}

// IsLikelySecret guesses whether a key should default to masked display in the UI.
func IsLikelySecret(key string) bool {
	up := strings.ToUpper(key)
	for _, tok := range secretKeyTokens {
		if strings.Contains(up, tok) {
			return true
		}
	}
	return false
}

// ParseEnvFile parses standard .env content (comments, export prefix, single/double quotes, multiline double-quoted values).
func ParseEnvFile(raw string) ([]EnvVar, []string) {
	var warnings []string
	order := []string{}
	byKey := map[string]EnvVar{}

	// Normalize CRLF -> LF
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")

	for i := 0; i < len(lines); i++ {
		lineNum := i + 1
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			warnings = append(warnings, fmt.Sprintf("Line %d skipped (missing '=')", lineNum))
			continue
		}
		key := strings.TrimSpace(line[:eq])
		if !envKeyRe.MatchString(key) {
			warnings = append(warnings, fmt.Sprintf("Line %d skipped (invalid key %q)", lineNum, key))
			continue
		}
		valPart := strings.TrimLeft(line[eq+1:], " \t")
		var val string

		if strings.HasPrefix(valPart, "\"") {
			rest := valPart[1:]
			// Support multiline double-quoted values
			var buf strings.Builder
			closed := false
			for {
				escaped := false
				for j := 0; j < len(rest); j++ {
					ch := rest[j]
					if escaped {
						switch ch {
						case 'n':
							buf.WriteByte('\n')
						case 'r':
							buf.WriteByte('\r')
						case 't':
							buf.WriteByte('\t')
						case '"', '\\':
							buf.WriteByte(ch)
						default:
							buf.WriteByte('\\')
							buf.WriteByte(ch)
						}
						escaped = false
						continue
					}
					if ch == '\\' {
						escaped = true
						continue
					}
					if ch == '"' {
						closed = true
						break
					}
					buf.WriteByte(ch)
				}
				if closed || i+1 >= len(lines) {
					break
				}
				buf.WriteByte('\n')
				i++
				rest = lines[i]
			}
			val = buf.String()
			if !closed {
				warnings = append(warnings, fmt.Sprintf("Line %d (%s): unterminated double quote", lineNum, key))
			}
		} else if strings.HasPrefix(valPart, "'") {
			rest := valPart[1:]
			end := strings.IndexByte(rest, '\'')
			if end >= 0 {
				val = rest[:end]
			} else {
				val = rest
				warnings = append(warnings, fmt.Sprintf("Line %d (%s): unterminated single quote", lineNum, key))
			}
		} else {
			// Strip inline comment only when preceded by whitespace
			val = valPart
			for j := 0; j < len(val); j++ {
				if val[j] == '#' && j > 0 && (val[j-1] == ' ' || val[j-1] == '\t') {
					val = val[:j]
					break
				}
			}
			val = strings.TrimSpace(val)
		}

		if _, exists := byKey[key]; exists {
			warnings = append(warnings, fmt.Sprintf("Line %d: duplicate key %q (overwrote previous value)", lineNum, key))
		} else {
			order = append(order, key)
		}
		byKey[key] = EnvVar{
			Key:    key,
			Value:  val,
			Secret: IsLikelySecret(key),
		}
	}

	out := make([]EnvVar, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k])
	}
	return out, warnings
}

// FormatEnvFile formats structured env vars back into a clean downloadable .env file.
func FormatEnvFile(vars []EnvVar) string {
	var b strings.Builder
	for _, v := range vars {
		k := strings.TrimSpace(v.Key)
		if k == "" {
			continue
		}
		if strings.ContainsAny(v.Value, " \t\n\r#\"'") {
			escaped := strings.ReplaceAll(v.Value, "\\", "\\\\")
			escaped = strings.ReplaceAll(escaped, "\"", "\\\"")
			escaped = strings.ReplaceAll(escaped, "\n", "\\n")
			escaped = strings.ReplaceAll(escaped, "\r", "\\r")
			fmt.Fprintf(&b, "%s=\"%s\"\n", k, escaped)
		} else {
			fmt.Fprintf(&b, "%s=%s\n", k, v.Value)
		}
	}
	return b.String()
}

// EnvVarsToDockerSlice converts structured EnvVar entries into Docker's KEY=VALUE format.
func EnvVarsToDockerSlice(vars []EnvVar) []string {
	out := make([]string, 0, len(vars))
	for _, v := range vars {
		k := strings.TrimSpace(v.Key)
		if k != "" && envKeyRe.MatchString(k) {
			out = append(out, k+"="+v.Value)
		}
	}
	return out
}

// EnvVarsToMap converts build args into map[string]string.
func EnvVarsToMap(vars []EnvVar) map[string]string {
	out := make(map[string]string, len(vars))
	for _, v := range vars {
		k := strings.TrimSpace(v.Key)
		if k != "" && envKeyRe.MatchString(k) {
			out[k] = v.Value
		}
	}
	return out
}
