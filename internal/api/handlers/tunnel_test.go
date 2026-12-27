package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/gin-gonic/gin"
)

func TestUpdateCloudflareConfigPreservesTokenWhenBlankOrMasked(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setupTestDB(t)

	const secret = "real-cloudflare-token-1234567890"
	if _, err := database.DB().Exec(
		`UPDATE cloudflare_config SET api_token=?, account_id='acc1', zone_id='z1', zone_name='hashir.one', panel_domain='portix.hashir.one' WHERE id=1`,
		secret,
	); err != nil {
		t.Fatal(err)
	}

	h := NewTunnelHandler(config.Get(), nil)
	r := gin.New()
	r.PUT("/api/tunnels/cloudflare", h.UpdateCloudflareConfig)

	for _, body := range []string{
		`{"api_token":"","account_id":"acc1","zone_id":"z1","zone_name":"hashir.one","panel_domain":"portix.hashir.one"}`,
		`{"api_token":"real****7890","account_id":"acc1","zone_id":"z1","zone_name":"hashir.one","panel_domain":"panel.hashir.one"}`,
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", "/api/tunnels/cloudflare", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var stored string
		if err := database.DB().QueryRow("SELECT api_token FROM cloudflare_config WHERE id=1").Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if stored != secret {
			t.Fatalf("token overwritten! got %q, want %q", stored, secret)
		}
	}

	// Reject foreign panel_domain outside zone_name.
	w := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/api/tunnels/cloudflare", bytes.NewBufferString(
		`{"api_token":"","account_id":"acc1","zone_id":"z1","zone_name":"hashir.one","panel_domain":"panel.evil.com"}`,
	))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for foreign panel_domain, got %d: %s", w.Code, w.Body.String())
	}
}
