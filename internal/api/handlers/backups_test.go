package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/gin-gonic/gin"
)

func TestBackupsValidationAndInspect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldMode := config.Get().Mode
	config.Get().Mode = config.ModeLinux
	t.Cleanup(func() { config.Get().Mode = oldMode })

	if !isValidBackupName("20261228-020000") {
		t.Fatal("expected valid backup name")
	}
	for _, bad := range []string{"../etc", "20261228-020000/..", "latest", "foo;bar"} {
		if isValidBackupName(bad) {
			t.Fatalf("should reject backup name %q", bad)
		}
	}

	root := t.TempDir()
	bdir := filepath.Join(root, "20261228-020000")
	if err := os.MkdirAll(bdir, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(bdir, "panel.db"), []byte("sqlite"), 0600)
	_ = os.WriteFile(filepath.Join(bdir, "configs.tar.gz"), []byte("cfg"), 0600)

	item := inspectBackupDir(bdir, "20261228-020000")
	if !item.HasSQLite || !item.HasConfig || item.HasDB {
		t.Fatalf("unexpected flags: %+v", item)
	}
	if item.Warning == "" {
		t.Fatal("expected warning when mariadb dump missing")
	}

	h := &BackupsHandler{backupDir: root}
	r := gin.New()
	r.GET("/api/backups", h.List)
	r.DELETE("/api/backups/:name", h.Delete)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/backups", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 list, got %d", w.Code)
	}

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/backups/not-valid", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid name, got %d", w.Code)
	}
}
