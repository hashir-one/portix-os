package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/gin-gonic/gin"
)

func TestSetupCheckMiddlewareReturns503JSONForAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	orig := config.Get().JWTSecret
	config.Get().JWTSecret = ""
	defer func() { config.Get().JWTSecret = orig }()

	r := gin.New()
	r.Use(SetupCheckMiddleware())
	r.GET("/api/dashboard/stats", func(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) })
	r.GET("/dashboard", func(c *gin.Context) { c.String(200, "ok") })

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/dashboard/stats", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "setup required") {
		t.Fatalf("expected 503 JSON for /api/*, got %d %s", w.Code, w.Body.String())
	}

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/dashboard", nil)
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusFound || w2.Header().Get("Location") != "/setup" {
		t.Fatalf("expected 302 /setup for page, got %d loc=%s", w2.Code, w2.Header().Get("Location"))
	}
}

func TestRateLimitUsesCFConnectingIPFromLoopback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	_ = r.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	r.Use(RateLimitMiddleware())
	r.POST("/api/auth/login", func(c *gin.Context) { c.Status(http.StatusUnauthorized) })

	for i := 0; i < 10; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/auth/login", nil)
		req.RemoteAddr = "127.0.0.1:45678"
		req.Header.Set("CF-Connecting-IP", "203.0.113.10")
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i, w.Code)
		}
	}

	// 11th attempt from same CF IP blocked
	wBlocked := httptest.NewRecorder()
	reqBlocked := httptest.NewRequest("POST", "/api/auth/login", nil)
	reqBlocked.RemoteAddr = "127.0.0.1:45678"
	reqBlocked.Header.Set("CF-Connecting-IP", "203.0.113.10")
	r.ServeHTTP(wBlocked, reqBlocked)
	if wBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for blocked IP, got %d", wBlocked.Code)
	}

	// Different CF IP still allowed
	wOther := httptest.NewRecorder()
	reqOther := httptest.NewRequest("POST", "/api/auth/login", nil)
	reqOther.RemoteAddr = "127.0.0.1:45678"
	reqOther.Header.Set("CF-Connecting-IP", "203.0.113.99")
	r.ServeHTTP(wOther, reqOther)
	if wOther.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for different IP, got %d", wOther.Code)
	}
}
