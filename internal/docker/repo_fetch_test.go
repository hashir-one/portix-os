package docker

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildTarballCandidates(t *testing.T) {
	cands, host, owner, repo, err := buildTarballCandidates("https://github.com/octocat/hello-world.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	if host != "github.com" || owner != "octocat" || repo != "hello-world" {
		t.Fatalf("unexpected parsed fields: %s %s %s", host, owner, repo)
	}
	if len(cands) == 0 || !strings.Contains(cands[0].url, "codeload.github.com/octocat/hello-world/tar.gz/refs/heads/main") {
		t.Fatalf("unexpected github tarball url: %+v", cands)
	}

	gl, glHost, _, _, err := buildTarballCandidates("https://gitlab.com/group/sub/myapp.git", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if glHost != "gitlab.com" || len(gl) == 0 || !strings.Contains(gl[0].url, "/-/archive/dev/myapp-dev.tar.gz") {
		t.Fatalf("unexpected gitlab tarball url: %+v", gl)
	}

	cb, _, _, _, err := buildTarballCandidates("https://codeberg.org/me/site", "master")
	if err != nil {
		t.Fatal(err)
	}
	if len(cb) == 0 || !strings.Contains(cb[0].url, "/archive/master.tar.gz") {
		t.Fatalf("unexpected codeberg tarball url: %+v", cb)
	}
}

func makeTestTarGz(t *testing.T, entries map[string]string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for name, content := range entries {
		hdr := &tar.Header{Name: name, Mode: 0644, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestExtractTarGzStripped(t *testing.T) {
	buf := makeTestTarGz(t, map[string]string{
		"myrepo-main/Dockerfile":   "FROM alpine\n",
		"myrepo-main/src/index.js": "console.log('ok')\n",
	})
	dest := t.TempDir()
	files, _, err := extractTarGzStripped(buf, dest, nil)
	if err != nil {
		t.Fatalf("extract failed: %v", err)
	}
	if files != 2 {
		t.Fatalf("expected 2 files, got %d", files)
	}
	b, err := os.ReadFile(filepath.Join(dest, "Dockerfile"))
	if err != nil || string(b) != "FROM alpine\n" {
		t.Fatalf("Dockerfile missing/corrupt: %v %q", err, string(b))
	}
	if _, err := os.Stat(filepath.Join(dest, "src", "index.js")); err != nil {
		t.Fatalf("nested file missing: %v", err)
	}
}

func TestExtractTarGzBlocksZipSlip(t *testing.T) {
	buf := makeTestTarGz(t, map[string]string{
		"repo-main/../../evil.txt": "pwned",
	})
	dest := t.TempDir()
	if _, _, err := extractTarGzStripped(buf, dest, nil); err == nil {
		// Note: path.Clean("/repo-main/../../evil.txt") neutralizes traversal cleanly to "evil.txt" inside dest;
		// ensure nothing ever escaped dest!
		if _, escErr := os.Stat(filepath.Join(filepath.Dir(dest), "evil.txt")); escErr == nil {
			t.Fatalf("zip-slip escaped destination directory!")
		}
	}
}
