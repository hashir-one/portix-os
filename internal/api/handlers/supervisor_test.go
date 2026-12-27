package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/gin-gonic/gin"
)

func TestSupervisorCRUDAndScripts(t *testing.T) {
	dir := t.TempDir()
	if err := database.Init(filepath.Join(dir, "sup.db")); err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	prevMode := config.Get().Mode
	config.Get().Mode = config.ModeLinux
	defer func() { config.Get().Mode = prevMode }()

	running := map[string]bool{}
	h := &SupervisorHandler{
		initDir:   filepath.Join(dir, "init.d"),
		workerDir: filepath.Join(dir, "workers"),
		logDir:    filepath.Join(dir, "logs"),
		runCmd: func(name string, args ...string) (string, error) {
			if name == "rc-service" && len(args) == 2 {
				switch args[1] {
				case "start", "restart":
					running[args[0]] = true
					return "started", nil
				case "stop":
					running[args[0]] = false
					return "stopped", nil
				case "status":
					if running[args[0]] {
						return "* status: started", nil
					}
					return "* status: stopped", nil
				}
			}
			return "", nil
		},
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/sup", h.List)
	r.POST("/sup", h.Create)
	r.POST("/sup/:name/:action", h.Action)
	r.DELETE("/sup/:name", h.Delete)

	badReq := httptest.NewRequest(http.MethodPost, "/sup", bytes.NewBufferString(`{"name":"BAD NAME!","command":"echo 1"}`))
	badReq.Header.Set("Content-Type", "application/json")
	bw := httptest.NewRecorder()
	r.ServeHTTP(bw, badReq)
	if bw.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad slug, got %d", bw.Code)
	}

	goodBody := `{"name":"laravel-queue","preset":"laravel_queue","command":"php83 artisan queue:work --sleep=3","work_dir":"/var/www/app","run_user":"www-data","start_now":true}`
	req := httptest.NewRequest(http.MethodPost, "/sup", bytes.NewBufferString(goodBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /sup status=%d body=%s", w.Code, w.Body.String())
	}

	initBytes, err := os.ReadFile(filepath.Join(h.initDir, "portix-app-laravel-queue"))
	if err != nil || !strings.Contains(string(initBytes), `supervisor="supervise-daemon"`) || !strings.Contains(string(initBytes), `command_user="www-data"`) {
		t.Fatalf("unexpected init script: err=%v\n%s", err, string(initBytes))
	}
	launchBytes, err := os.ReadFile(filepath.Join(h.workerDir, "laravel-queue.sh"))
	if err != nil || !strings.Contains(string(launchBytes), "exec php83 artisan queue:work --sleep=3") {
		t.Fatalf("unexpected launcher: err=%v\n%s", err, string(launchBytes))
	}

	dr := httptest.NewRequest(http.MethodDelete, "/sup/laravel-queue", nil)
	dw := httptest.NewRecorder()
	r.ServeHTTP(dw, dr)
	if dw.Code != http.StatusOK {
		t.Fatalf("DELETE status=%d body=%s", dw.Code, dw.Body.String())
	}
	if _, err := os.Stat(filepath.Join(h.initDir, "portix-app-laravel-queue")); !os.IsNotExist(err) {
		t.Fatal("expected init script removed")
	}
}
