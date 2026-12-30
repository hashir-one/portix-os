package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/docker"
	"github.com/Muhammedhashirm009/portix/internal/portmanager"
	"github.com/gin-gonic/gin"
)

func initTestDB(t *testing.T) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	if err := database.Init(dbPath); err != nil {
		t.Fatalf("database.Init: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
}

func TestDockerAppsUniqueUpsertAndStaleRecovery(t *testing.T) {
	initTestDB(t)

	if err := upsertDockerAppRow("old111", "nginx-po", "docker.hashir.one", 81, 81, "jc21/nginx-proxy-manager:latest", "running", nil); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	if err := upsertDockerAppRow("new222", "nginx-po", "docker.hashir.one", 8081, 81, "jc21/nginx-proxy-manager:latest", "running", []docker.VolumeMount{{HostPath: "/var/lib/portix/apps/nginx-po/data", ContainerPath: "/data"}}); err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	var count, mapped int
	var cid string
	if err := database.DB().QueryRow("SELECT COUNT(*), MAX(mapped_port), MAX(container_id) FROM docker_apps WHERE name = 'nginx-po'").Scan(&count, &mapped, &cid); err != nil {
		t.Fatal(err)
	}
	if count != 1 || mapped != 8081 || cid != "new222" {
		t.Fatalf("expected 1 deduplicated row 8081/new222, got count=%d mapped=%d cid=%s", count, mapped, cid)
	}

	// Simulate orphaned deploying row after restart.
	_, _ = database.DB().Exec(`INSERT INTO deploy_apps (name, status) VALUES ('stuck-app', 'deploying')`)
	_, _ = database.DB().Exec(`INSERT INTO deploy_history (id, app_name, status, started_at, complete) VALUES ('d-1', 'stuck-app', 'building', 100, 0)`)
	recoverStaleDeploys()

	var appStatus, histStatus string
	var complete int
	_ = database.DB().QueryRow("SELECT status FROM deploy_apps WHERE name='stuck-app'").Scan(&appStatus)
	_ = database.DB().QueryRow("SELECT status, complete FROM deploy_history WHERE id='d-1'").Scan(&histStatus, &complete)
	if appStatus != "failed" || histStatus != "failed" || complete != 1 {
		t.Fatalf("stale recovery failed: app=%s hist=%s complete=%d", appStatus, histStatus, complete)
	}
}

func TestPortConflictAndPrivilegedPortRejected(t *testing.T) {
	initTestDB(t)
	pm := portmanager.Init(8080, 9000)

	for _, bad := range []int{22, 80, 81, 443, 3306, 8080, 8443} {
		if err := pm.CheckHostPortConflict(bad, "app-a", false); err == nil {
			t.Errorf("expected reserved/privileged port %d to be rejected", bad)
		}
	}
	_, _ = database.DB().Exec(`INSERT INTO deploy_apps (name, host_port, internal_port, status) VALUES ('app-a', 8091, 80, 'running')`)
	if err := pm.CheckHostPortConflict(8091, "app-b", false); err == nil {
		t.Errorf("expected conflict with app-a port 8091")
	}
	if err := pm.CheckHostPortConflict(8091, "app-a", false); err != nil {
		t.Errorf("expected same app to keep its own port 8091, got %v", err)
	}
}

func TestDeployAppConcurrentLockAndCancel(t *testing.T) {
	initTestDB(t)
	gin.SetMode(gin.TestMode)

	origMode := config.Get().Mode
	origHost := config.Get().DockerHost
	config.Get().Mode = config.ModeLinux
	config.Get().DockerHost = "tcp://127.0.0.1:1"
	t.Cleanup(func() {
		config.Get().Mode = origMode
		config.Get().DockerHost = origHost
	})

	activeDeploysMu.Lock()
	activeAppDeploys["locktest"] = "deploy-locktest-1"
	ctx, cancel := context.WithCancel(context.Background())
	activeDeployCancels["deploy-locktest-1"] = cancel
	activeDeploysMu.Unlock()
	t.Cleanup(func() {
		activeDeploysMu.Lock()
		delete(activeAppDeploys, "locktest")
		delete(activeDeployCancels, "deploy-locktest-1")
		activeDeploysMu.Unlock()
	})

	h := NewDockerHandler(nil)
	app := &DeployApp{Name: "locktest", SourceType: "image", ImageTag: "nginx:alpine", HostPort: 8092, InternalPort: 80}
	if _, err := h.launchDeployJob(app, "redeploy", false, false); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected concurrent lock error, got %v", err)
	}

	r := gin.New()
	r.POST("/api/docker/deploy/:id/cancel", h.CancelDeploy)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/api/docker/deploy/deploy-locktest-1/cancel", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on cancel, got %d %s", w.Code, w.Body.String())
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatalf("expected cancel context to fire")
	}
}

func TestUpdateAppValidatesAndReleasesOldPort(t *testing.T) {
	initTestDB(t)
	gin.SetMode(gin.TestMode)

	origMode := config.Get().Mode
	config.Get().Mode = config.ModeLinux
	t.Cleanup(func() { config.Get().Mode = origMode })

	_, _ = database.DB().Exec(`INSERT INTO deploy_apps (name, source_type, image_tag, host_port, internal_port, status) VALUES ('svc1', 'image', 'nginx:alpine', 8093, 80, 'running')`)
	_ = portmanager.Get().ReserveSpecific(8093, "docker", 0)

	h := NewDockerHandler(nil)
	r := gin.New()
	r.PUT("/api/docker/apps/:name", h.UpdateApp)

	// Reject privileged port 81.
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, httptest.NewRequest("PUT", "/api/docker/apps/svc1", bytes.NewBufferString(`{"host_port":81}`)))
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for privileged port 81, got %d %s", wBad.Code, wBad.Body.String())
	}

	// Reject dockerfile path traversal.
	wTrav := httptest.NewRecorder()
	r.ServeHTTP(wTrav, httptest.NewRequest("PUT", "/api/docker/apps/svc1", bytes.NewBufferString(`{"dockerfile_path":"../../etc/passwd"}`)))
	if wTrav.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for traversal, got %d %s", wTrav.Code, wTrav.Body.String())
	}

	// Valid change releases old port 8093 and reserves 8094.
	payload, _ := json.Marshal(map[string]any{
		"host_port":      8094,
		"restart_policy": "always",
		"volumes":        []docker.VolumeMount{{HostPath: "/var/lib/portix/apps/svc1/data", ContainerPath: "/data"}},
	})
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, httptest.NewRequest("PUT", "/api/docker/apps/svc1", bytes.NewBuffer(payload)))
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid update, got %d %s", wOK.Code, wOK.Body.String())
	}
	var oldCnt, newCnt int
	_ = database.DB().QueryRow("SELECT COUNT(*) FROM ports WHERE port=8093").Scan(&oldCnt)
	_ = database.DB().QueryRow("SELECT COUNT(*) FROM ports WHERE port=8094").Scan(&newCnt)
	if oldCnt != 0 || newCnt != 1 {
		t.Fatalf("expected port 8093 released and 8094 reserved, got old=%d new=%d", oldCnt, newCnt)
	}
}

func TestWaitHTTPHealthcheckDetectsCrashedContainer(t *testing.T) {
	// Spin up a minimal mock Docker daemon reporting the container already exited with code 1.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Name":"/crasher","State":{"Running":false,"Status":"exited","ExitCode":1}}`))
		case strings.HasSuffix(r.URL.Path, "/logs"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("fatal: missing /etc/letsencrypt\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	origHost := config.Get().DockerHost
	origMode := config.Get().Mode
	config.Get().Mode = config.ModeLinux
	config.Get().DockerHost = "tcp://" + strings.TrimPrefix(srv.URL, "http://")
	t.Cleanup(func() {
		config.Get().DockerHost = origHost
		config.Get().Mode = origMode
	})

	client := docker.NewClient()
	healthy, crashed, exitCode, logs := waitHTTPHealthcheckWithState(context.Background(), client, "abc123", 1, "/", 5*time.Second, nil)
	if healthy || !crashed || exitCode != 1 || !strings.Contains(logs, "missing /etc/letsencrypt") {
		t.Fatalf("expected crash detection exit=1 with logs, got healthy=%v crashed=%v exit=%d logs=%q", healthy, crashed, exitCode, logs)
	}
}
