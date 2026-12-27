package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestCleanupScanAndRunPreservesActiveAndLatestBackups(t *testing.T) {
	gin.SetMode(gin.TestMode)
	base := t.TempDir()
	logDir := filepath.Join(base, "logs")
	pkgDir := filepath.Join(base, "apk")
	tmpDir := filepath.Join(base, "tmp")
	bakDir := filepath.Join(base, "backups")
	for _, d := range []string{logDir, pkgDir, tmpDir, bakDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()
	oldTime := now.Add(-10 * 24 * time.Hour)
	staleTmpTime := now.Add(-48 * time.Hour)

	writeFile := func(p string, content []byte, mtime time.Time) {
		if err := os.WriteFile(p, content, 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	// Logs: small active kept, rotated deleted, >1MB active truncated.
	writeFile(filepath.Join(logDir, "small.log"), []byte("keep"), now)
	writeFile(filepath.Join(logDir, "app.log.1.gz"), bytes.Repeat([]byte("z"), 4096), oldTime)
	writeFile(filepath.Join(logDir, "big.log"), bytes.Repeat([]byte("a"), 2048), now)

	// Pkg cache.
	writeFile(filepath.Join(pkgDir, "pkg.apk"), bytes.Repeat([]byte("p"), 1024), oldTime)

	// Tmp: stale removed, fresh kept, .pid kept.
	writeFile(filepath.Join(tmpDir, "stale.tmp"), bytes.Repeat([]byte("t"), 512), staleTmpTime)
	writeFile(filepath.Join(tmpDir, "fresh.tmp"), []byte("keep"), now)
	writeFile(filepath.Join(tmpDir, "daemon.pid"), []byte("123"), staleTmpTime)

	// Backups: 3 old backups -> newest 2 preserved, oldest 1 deleted.
	writeFile(filepath.Join(bakDir, "b1.tar.gz"), []byte("oldest"), now.Add(-30*24*time.Hour))
	writeFile(filepath.Join(bakDir, "b2.tar.gz"), []byte("mid"), now.Add(-20*24*time.Hour))
	writeFile(filepath.Join(bakDir, "b3.tar.gz"), []byte("newest"), now.Add(-10*24*time.Hour))

	h := &CleanupHandler{
		diskPath:      base,
		logDirs:       []string{logDir},
		pkgCacheDirs:  []string{pkgDir},
		tmpDirs:       []string{tmpDir},
		backupDir:     bakDir,
		keepBackups:   2,
		backupMaxAge:  7 * 24 * time.Hour,
		tmpMaxAge:     24 * time.Hour,
		activeLogMin:  1024,
		nowFn:         func() time.Time { return now },
		dockerEnabled: false,
	}

	r := gin.New()
	r.POST("/api/cleanup/run", h.Run)

	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/cleanup/run", bytes.NewBufferString(`{"categories":["logs","pkg_cache","tmp_files","old_backups"]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	assertExists := func(p string) {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected %s to be preserved, got %v", p, err)
		}
	}
	assertGone := func(p string) {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expected %s to be deleted, err=%v", p, err)
		}
	}

	assertExists(filepath.Join(logDir, "small.log"))
	assertGone(filepath.Join(logDir, "app.log.1.gz"))
	if info, err := os.Stat(filepath.Join(logDir, "big.log")); err != nil || info.Size() != 0 {
		t.Errorf("expected big.log truncated to 0, got info=%v err=%v", info, err)
	}
	assertGone(filepath.Join(pkgDir, "pkg.apk"))
	assertGone(filepath.Join(tmpDir, "stale.tmp"))
	assertExists(filepath.Join(tmpDir, "fresh.tmp"))
	assertExists(filepath.Join(tmpDir, "daemon.pid"))
	assertGone(filepath.Join(bakDir, "b1.tar.gz"))
	assertExists(filepath.Join(bakDir, "b2.tar.gz"))
	assertExists(filepath.Join(bakDir, "b3.tar.gz"))
}
