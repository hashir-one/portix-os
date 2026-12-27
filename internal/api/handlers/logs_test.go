package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestLogsClassificationAndFiltering(t *testing.T) {
	if lvl := classifyLogLevel(`2026-12-27T20:28:26Z INF precheck complete hard_fail=false`); lvl != "info" {
		t.Fatalf("hard_fail=false must be info, got %s", lvl)
	}
	if lvl := classifyLogLevel(`2026-12-27T20:28:28Z WRN Unable to establish connection. error="control stream error"`); lvl != "warn" {
		t.Fatalf("WRN line must be warn, got %s", lvl)
	}
	if lvl := classifyLogLevel(`2026/12/28 01:55:31 [crit] connect() failed`); lvl != "error" {
		t.Fatalf("[crit] line must be error, got %s", lvl)
	}

	dir := t.TempDir()
	fp := filepath.Join(dir, "app.log")
	content := strings.Join([]string{
		"2026-12-28 INF precheck complete hard_fail=false",
		"2026-12-28 WRN retrying conn error=\"temp\"",
		"2026-12-28 ERR boom fatal failure",
		"2026-12-28 INF Registered tunnel connection connIndex=0",
	}, "\n") + "\n"
	if err := os.WriteFile(fp, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	h := &LogsHandler{
		maxBytes:  64 * 1024,
		sourcesFn: func() []LogSource { return []LogSource{{ID: "test", Label: "Test", Path: fp}} },
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/logs/:source", h.Read)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/logs/unknown", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown source, got %d", w.Code)
	}

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/api/logs/test?level=error", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "boom") || strings.Contains(w.Body.String(), "hard_fail=false") {
		t.Fatalf("unexpected filtered response: code=%d body=%s", w.Code, w.Body.String())
	}
}
