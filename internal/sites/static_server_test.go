package sites

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticHandlerServingAndSecurity(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>hello-portix</h1>"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "app.js"), []byte("console.log(1);"), 0644)
	h := newStaticHandler(dir)

	// Root serves index.html
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hello-portix") {
		t.Fatalf("unexpected root response: %d %s", rec.Code, rec.Body.String())
	}

	// SPA route falls back to index.html
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/dashboard/settings", nil))
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), "hello-portix") {
		t.Fatalf("expected SPA fallback 200, got %d", rec2.Code)
	}

	// Missing asset returns 404
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/missing.css", nil))
	if rec3.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing asset, got %d", rec3.Code)
	}

	// Traversal attempt is blocked
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, httptest.NewRequest(http.MethodGet, "/../../etc/passwd", nil))
	if rec4.Code == http.StatusOK && strings.Contains(rec4.Body.String(), "root:") {
		t.Fatal("path traversal leaked file contents")
	}
}
