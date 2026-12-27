package filemanager

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateAndExtractZipAndZipSlip(t *testing.T) {
	dir := t.TempDir()
	SetAllowedRoot(dir)
	defer SetAllowedRoot("")

	srcDir := filepath.Join(dir, "app")
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "hello.txt"), []byte("hello world"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub", "data.txt"), []byte("nested"), 0644); err != nil {
		t.Fatal(err)
	}

	zipOut := filepath.Join(dir, "bundle.zip")
	finalPath, size, err := CreateZip([]string{srcDir}, zipOut)
	if err != nil {
		t.Fatalf("CreateZip failed: %v", err)
	}
	if filepath.Base(finalPath) != "bundle.zip" || size == 0 {
		t.Fatalf("unexpected zip output path=%s size=%d", finalPath, size)
	}

	extractDir := filepath.Join(dir, "out")
	count, total, err := ExtractZip(zipOut, extractDir)
	if err != nil {
		t.Fatalf("ExtractZip failed: %v", err)
	}
	if count != 2 || total != int64(len("hello world")+len("nested")) {
		t.Fatalf("unexpected extract count=%d total=%d", count, total)
	}
	got, err := os.ReadFile(filepath.Join(extractDir, "app", "sub", "data.txt"))
	if err != nil || string(got) != "nested" {
		t.Fatalf("extracted mismatch: %q err=%v", string(got), err)
	}

	// Verify zip-slip attack is rejected cleanly.
	evilZip := filepath.Join(dir, "evil.zip")
	f, err := os.Create(evilZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("../escape.txt")
	_, _ = io.WriteString(w, "pwned")
	_ = zw.Close()
	_ = f.Close()

	_, _, err = ExtractZip(evilZip, extractDir)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "unsafe") {
		t.Fatalf("expected zip-slip error, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "escape.txt")); !os.IsNotExist(statErr) {
		t.Fatal(fmt.Sprintf("zip-slip wrote outside dest: %v", statErr))
	}
}
