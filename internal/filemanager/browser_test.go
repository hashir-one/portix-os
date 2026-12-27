package filemanager

import (
	"path/filepath"
	"testing"
)

func TestAndroidAllowedRootSandbox(t *testing.T) {
	root := t.TempDir()
	SetAllowedRoot(root)
	defer SetAllowedRoot("")

	got, err := sanitizePath("/")
	if err != nil {
		t.Fatalf("expected / rewritten to allowedRoot, got err: %v", err)
	}
	want := filepath.Clean(root)
	if resolved, rerr := filepath.EvalSymlinks(want); rerr == nil {
		want = resolved
	}
	if got != want {
		t.Fatalf("expected %s, got %s", want, got)
	}

	if _, err := sanitizePath("/etc/passwd"); err == nil {
		t.Fatal("expected path outside allowedRoot to be rejected")
	}
}
