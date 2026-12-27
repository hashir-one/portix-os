package docker

import (
	"strings"
	"testing"
)

func TestParseAndFormatEnvFile(t *testing.T) {
	raw := `
# Database settings
export DB_HOST=localhost
PORT = 3000 # inline comment
API_KEY="abc\"def\n123"
SINGLE='raw # not comment'
BADLINE
DB_HOST=postgres
`
	vars, warnings := ParseEnvFile(raw)
	if len(warnings) < 2 {
		t.Fatalf("expected warnings for BADLINE and duplicate DB_HOST, got %v", warnings)
	}
	m := EnvVarsToMap(vars)
	if m["DB_HOST"] != "postgres" {
		t.Fatalf("expected duplicate DB_HOST to overwrite -> postgres, got %q", m["DB_HOST"])
	}
	if m["PORT"] != "3000" {
		t.Fatalf("expected PORT=3000, got %q", m["PORT"])
	}
	if m["API_KEY"] != "abc\"def\n123" {
		t.Fatalf("unexpected API_KEY: %q", m["API_KEY"])
	}
	if m["SINGLE"] != "raw # not comment" {
		t.Fatalf("unexpected SINGLE: %q", m["SINGLE"])
	}
	foundSecret := false
	for _, v := range vars {
		if v.Key == "API_KEY" && v.Secret {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatalf("expected API_KEY to be auto-flagged as Secret")
	}

	formatted := FormatEnvFile(vars)
	if !strings.Contains(formatted, `API_KEY="abc\"def\n123"`) {
		t.Fatalf("unexpected formatted env:\n%s", formatted)
	}
}
