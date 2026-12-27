package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/gin-gonic/gin"
)

func TestSSHKeysAndLockoutGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldMode := config.Get().Mode
	config.Get().Mode = config.ModeLinux
	t.Cleanup(func() { config.Get().Mode = oldMode })

	dir := t.TempDir()
	authKeys := filepath.Join(dir, "authorized_keys")
	sshdCfg := filepath.Join(dir, "sshd_config")
	if err := os.WriteFile(sshdCfg, []byte("#PasswordAuthentication yes\nPort 22\n"), 0644); err != nil {
		t.Fatal(err)
	}

	reloaded := false
	h := &SSHHandler{
		authKeysPath:    authKeys,
		sshdConfigPath:  sshdCfg,
		validateSSHD:    func() error { return nil },
		reloadSSHD:      func() error { reloaded = true; return nil },
		fail2banStatus:  func() (bool, []string) { return true, []string{} },
		fail2banUnban:   func(_ string) error { return nil },
		isServiceActive: func(_ string) bool { return true },
	}

	r := gin.New()
	r.POST("/api/ssh/keys", h.AddKey)
	r.DELETE("/api/ssh/keys/:index", h.DeleteKey)
	r.PUT("/api/ssh/auth", h.UpdateAuth)

	// 1. Refuse disabling password auth with 0 keys (lockout guard).
	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/ssh/auth", bytes.NewBufferString(`{"password_auth":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 lockout guard with 0 keys, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Reject newline injection key.
	goodKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExampleValidKeyPayloadBytes1234567890 dev@pc"
	badBody, _ := json.Marshal(map[string]string{"public_key": goodKey + "\nssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIInjectedKeyPayloadBytes1234567890 evil"})
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/ssh/keys", bytes.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for newline key injection, got %d", w.Code)
	}

	// 3. Add valid key.
	okBody, _ := json.Marshal(map[string]string{"public_key": goodKey})
	w = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/api/ssh/keys", bytes.NewReader(okBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 for valid key, got %d: %s", w.Code, w.Body.String())
	}

	// 4. Disable password auth succeeds now that 1 key exists.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("PUT", "/api/ssh/auth", bytes.NewBufferString(`{"password_auth":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !reloaded {
		t.Fatalf("expected 200 & reload, got %d reloaded=%v body=%s", w.Code, reloaded, w.Body.String())
	}
	cfgBytes, _ := os.ReadFile(sshdCfg)
	if !strings.Contains(string(cfgBytes), "\nPasswordAuthentication no\n") && !strings.HasPrefix(string(cfgBytes), "PasswordAuthentication no\n") {
		t.Fatalf("expected PasswordAuthentication no in sshd_config, got:\n%s", string(cfgBytes))
	}

	// 5. Refuse deleting the last key while password auth is disabled.
	w = httptest.NewRecorder()
	req = httptest.NewRequest("DELETE", "/api/ssh/keys/0", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting last key with password auth off, got %d: %s", w.Code, w.Body.String())
	}
}
