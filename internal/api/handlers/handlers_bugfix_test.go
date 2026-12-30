package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/dbmanager"
	"github.com/gin-gonic/gin"
)

func TestSettingsValidationAndUpdate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmp := t.TempDir()
	cfg := config.Get()
	origDataDir := cfg.DataDir
	origExpiry := cfg.SessionExpiry
	origDirect := cfg.AllowDirectAccess
	t.Cleanup(func() {
		c := config.Get()
		c.DataDir = origDataDir
		c.SessionExpiry = origExpiry
		c.AllowDirectAccess = origDirect
	})
	cfg.DataDir = tmp
	cfg.SessionExpiry = 24
	cfg.AllowDirectAccess = false

	h := NewSettingsHandler()
	r := gin.New()
	r.GET("/api/settings", h.Get)
	r.PUT("/api/settings", h.Update)

	// Invalid expiry -> 400
	wBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest("PUT", "/api/settings", bytes.NewBufferString(`{"session_expiry":9999}`))
	reqBad.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid expiry, got %d %s", wBad.Code, wBad.Body.String())
	}

	// Valid update -> 200
	wOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest("PUT", "/api/settings", bytes.NewBufferString(`{"session_expiry":48,"allow_direct_access":true}`))
	reqOK.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid settings, got %d %s", wOK.Code, wOK.Body.String())
	}
	if config.Get().SessionExpiry != 48 || !config.Get().AllowDirectAccess {
		t.Fatalf("settings did not persist in memory: %+v", config.Get())
	}
}

func TestDatabaseHandlerGuardsMySQLInSQLiteMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmp := t.TempDir()
	h := &DatabaseHandler{
		mgr:       dbmanager.NewManager(),
		sqliteMgr: dbmanager.NewSQLiteManager(tmp),
	}
	if !h.useSQLite() {
		t.Skip("host has MySQL running, skipping SQLite guard test")
	}

	r := gin.New()
	r.POST("/api/databases/users", h.CreateUser)
	r.DELETE("/api/databases/users/:user", h.DropUser)
	r.POST("/api/databases/phpmyadmin/tunnel", h.SetupPhpMyAdminTunnel)

	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/databases/users", `{"user":"a","password":"b"}`},
		{"DELETE", "/api/databases/users/a", ``},
		{"POST", "/api/databases/phpmyadmin/tunnel", `{"domain":"pma.example.com"}`},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: expected 400 in SQLite mode, got %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	_ = filepath.Join(tmp, "dbs")
}
