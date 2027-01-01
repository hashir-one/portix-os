package docker

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func newMockDockerClient(t *testing.T, handler http.HandlerFunc) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	orig := srv.Client().Transport
	c := &Client{httpc: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req2 := req.Clone(req.Context())
		req2.URL.Scheme = "http"
		req2.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(req2)
	})}}
	return c, srv
}

func TestCreateContainerStartFailureCleansUp(t *testing.T) {
	var deleted atomic.Bool
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/v1.43/containers/create"):
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "deadbeef12345678"})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"port already allocated"}`))
		case r.Method == "DELETE" && strings.Contains(r.URL.Path, "deadbeef12345678"):
			deleted.Store(true)
			if strings.Contains(r.URL.RawQuery, "v=true") {
				t.Errorf("unexpected v=true on RemoveContainer default: %s", r.URL.RawQuery)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	_, err := c.CreateContainer(CreateContainerRequest{Name: "bad", Image: "nginx:alpine"})
	if err == nil || !strings.Contains(err.Error(), "start failed (500)") {
		t.Fatalf("expected start failure error, got %v", err)
	}
	if !deleted.Load() {
		t.Fatalf("expected dead created container to be removed after failed start")
	}
}

func TestCreateContainerVolumeBindsAndReadOnly(t *testing.T) {
	var gotBinds []string
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/v1.43/containers/create"):
			var body struct {
				HostConfig struct {
					Binds []string `json:"Binds"`
				} `json:"HostConfig"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotBinds = body.HostConfig.Binds
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "1122334455667788"})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		}
	})

	_, err := c.CreateContainer(CreateContainerRequest{
		Name:  "npm",
		Image: "jc21/nginx-proxy-manager:latest",
		VolumeMounts: []VolumeMount{
			{HostPath: "/var/lib/portix/apps/npm/data", ContainerPath: "/data"},
			{HostPath: "/var/lib/portix/apps/npm/cfg", ContainerPath: "/etc/cfg", ReadOnly: true},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(gotBinds) != 2 || gotBinds[0] != "/var/lib/portix/apps/npm/data:/data" || gotBinds[1] != "/var/lib/portix/apps/npm/cfg:/etc/cfg:ro" {
		t.Fatalf("unexpected binds: %#v", gotBinds)
	}
}

func TestCreateContainerSetsHostGatewayExtraHost(t *testing.T) {
	var gotExtraHosts []string
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/v1.43/containers/create"):
			var body struct {
				HostConfig struct {
					ExtraHosts []string `json:"ExtraHosts"`
				} `json:"HostConfig"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotExtraHosts = body.HostConfig.ExtraHosts
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "aabbccddeeff0011"})
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		}
	})

	_, err := c.CreateContainer(CreateContainerRequest{Name: "wp", Image: "wordpress:php8.3-apache"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(gotExtraHosts) != 1 || gotExtraHosts[0] != "host.docker.internal:host-gateway" {
		t.Fatalf("expected host.docker.internal:host-gateway, got %#v", gotExtraHosts)
	}
}

func TestPullImageStreamProgressAndError(t *testing.T) {
	var lines []string
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"a1","status":"Pulling fs layer"}` + "\n"))
		_, _ = w.Write([]byte(`{"id":"a1","status":"Downloading","progress":"1MB/2MB"}` + "\n"))
		_, _ = w.Write([]byte(`{"id":"a1","status":"Pull complete"}` + "\n"))
	})
	if err := c.PullImageStream(context.Background(), "nginx:alpine", func(s string) { lines = append(lines, s) }); err != nil {
		t.Fatalf("PullImageStream failed: %v", err)
	}
	if len(lines) < 3 {
		t.Fatalf("expected progress lines, got %#v", lines)
	}

	cErr, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"Pulling"}` + "\n" + `{"error":"no space left on device"}` + "\n"))
	})
	err := cErr.PullImageStream(context.Background(), "jc21/nginx-proxy-manager:latest", nil)
	if err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Fatalf("expected stream error, got %v", err)
	}
}

func TestBuildImageRespectsDockerIgnoreAndRejectsTraversal(t *testing.T) {
	ctxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM alpine\n"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, ".dockerignore"), []byte("# ignore junk\nnode_modules\n*.log\n!keep.log\n"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, "app.go"), []byte("package main\n"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, "debug.log"), []byte("noise\n"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, "keep.log"), []byte("keep\n"), 0644)
	_ = os.MkdirAll(filepath.Join(ctxDir, "node_modules", "pkg"), 0755)
	_ = os.WriteFile(filepath.Join(ctxDir, "node_modules", "pkg", "index.js"), []byte("x"), 0644)

	seen := map[string]bool{}
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/json") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Id":"sha256:abc"}`))
			return
		}
		if r.URL.Query().Get("rm") != "1" || r.URL.Query().Get("forcerm") != "1" {
			t.Errorf("expected rm=1 and forcerm=1 on /build, got %q", r.URL.RawQuery)
		}
		tr := tar.NewReader(r.Body)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("tar read: %v", err)
				break
			}
			seen[hdr.Name] = true
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"stream":"ok\n"}` + "\n"))
	})

	if _, err := c.BuildImageWithOptionsStreamContext(context.Background(), ctxDir, "tp-test:1", BuildOptions{}, nil); err != nil {
		t.Fatalf("build failed: %v", err)
	}
	if !seen["Dockerfile"] || !seen["app.go"] || !seen["keep.log"] {
		t.Fatalf("missing expected files in tar: %#v", seen)
	}
	if seen["debug.log"] || seen["node_modules/pkg/index.js"] {
		t.Fatalf(".dockerignore failed to exclude files: %#v", seen)
	}

	if _, err := c.BuildImageWithOptionsStreamContext(context.Background(), ctxDir, "tp-test:2", BuildOptions{DockerfilePath: "../evil/Dockerfile"}, nil); err == nil {
		t.Fatalf("expected Dockerfile path traversal to be rejected")
	}
}

func TestDockerIgnoreIsRootAnchoredLikeDocker(t *testing.T) {
	ctxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM alpine\n"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, ".dockerignore"), []byte(
		".env\n.env.*\n!.env.example\ndata/\ndist/\nandroid/\n!data/seed.json\n**/cache/\n",
	), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, ".env"), []byte("SECRET=1\n"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, ".env.prod"), []byte("SECRET=2\n"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, ".env.example"), []byte("EXAMPLE=1\n"), 0644)
	_ = os.MkdirAll(filepath.Join(ctxDir, "dist"), 0755)
	_ = os.WriteFile(filepath.Join(ctxDir, "dist", "root.bin"), []byte("skip"), 0644)
	_ = os.MkdirAll(filepath.Join(ctxDir, "internal", "music", "web", "dist", "assets"), 0755)
	_ = os.WriteFile(filepath.Join(ctxDir, "internal", "music", "web", "dist", "index.html"), []byte("<html></html>"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, "internal", "music", "web", "dist", "assets", "app.js"), []byte("console.log(1)"), 0644)
	_ = os.MkdirAll(filepath.Join(ctxDir, "android"), 0755)
	_ = os.WriteFile(filepath.Join(ctxDir, "android", "build.gradle"), []byte("skip"), 0644)
	_ = os.MkdirAll(filepath.Join(ctxDir, "data"), 0755)
	_ = os.WriteFile(filepath.Join(ctxDir, "data", "private.db"), []byte("skip"), 0644)
	_ = os.WriteFile(filepath.Join(ctxDir, "data", "seed.json"), []byte("{}"), 0644)
	_ = os.MkdirAll(filepath.Join(ctxDir, "internal", "cache"), 0755)
	_ = os.WriteFile(filepath.Join(ctxDir, "internal", "cache", "tmp.dat"), []byte("skip"), 0644)

	seen := map[string]bool{}
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/json") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Id":"sha256:abc"}`))
			return
		}
		if r.URL.Query().Get("rm") != "1" || r.URL.Query().Get("forcerm") != "1" {
			t.Errorf("expected rm=1 and forcerm=1 on /build, got %q", r.URL.RawQuery)
		}
		tr := tar.NewReader(r.Body)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("tar read: %v", err)
				break
			}
			seen[hdr.Name] = true
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"stream":"ok\n"}` + "\n"))
	})

	if _, err := c.BuildImageWithOptionsStreamContext(context.Background(), ctxDir, "tp-aurora:1", BuildOptions{}, nil); err != nil {
		t.Fatalf("build failed: %v", err)
	}
	for _, want := range []string{
		"Dockerfile",
		".env.example",
		"internal/music/web/dist/index.html",
		"internal/music/web/dist/assets/app.js",
		"data/seed.json",
	} {
		if !seen[want] {
			t.Fatalf("expected %q in build context, got keys: %#v", want, seen)
		}
	}
	for _, forbid := range []string{
		".env",
		".env.prod",
		"dist/root.bin",
		"android/build.gradle",
		"data/private.db",
		"internal/cache/tmp.dat",
	} {
		if seen[forbid] {
			t.Fatalf("expected %q to be excluded by .dockerignore, got keys: %#v", forbid, seen)
		}
	}
}

func TestBuildImageExit137IncludesOOMHint(t *testing.T) {
	ctxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM alpine\n"), 0644)
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"error":"The command '/bin/sh -c go build' returned a non-zero code: 137"}` + "\n"))
	})
	_, err := c.BuildImageWithOptionsStreamContext(context.Background(), ctxDir, "tp-oom:1", BuildOptions{}, nil)
	if err == nil || !strings.Contains(err.Error(), "137") || !strings.Contains(err.Error(), "SIGKILL") {
		t.Fatalf("expected actionable SIGKILL/OOM hint for exit 137, got %v", err)
	}
}

func TestInjectLowRAMRunEnvStreamsPatchedDockerfile(t *testing.T) {
	origDF := strings.Join([]string{
		"FROM golang:1.26-alpine AS builder",
		"COPY go.mod go.sum ./",
		"RUN go mod download",
		"COPY . .",
		"RUN LDFLAGS=\"-s -w\"; \\",
		"    go build -o /out/app ./cmd/bot",
		"RUN [\"go\", \"build\", \"./ignored\"]",
		"RUN npm run build",
		"FROM gcr.io/distroless/static-debian12:nonroot",
		"COPY --from=builder /out/app /app/app",
	}, "\n") + "\n"

	patched, n := injectLowRAMRunEnv([]byte(origDF))
	if n != 2 {
		t.Fatalf("expected 2 compile RUN rewrites, got %d:\n%s", n, string(patched))
	}
	ps := string(patched)
	if !strings.Contains(ps, "RUN go mod download\n") {
		t.Fatalf("download cache layer should stay untouched:\n%s", ps)
	}
	if !strings.Contains(ps, "RUN export GOGC=50 GOMAXPROCS=2 GOMEMLIMIT=1400MiB") {
		t.Fatalf("missing injected env prefix:\n%s", ps)
	}
	if !strings.Contains(ps, "RUN [\"go\", \"build\", \"./ignored\"]") {
		t.Fatalf("exec-form RUN must not be modified:\n%s", ps)
	}

	ctxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte(origDF), 0644)
	var gotDF string
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/json") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Id":"sha256:ok"}`))
			return
		}
		tr := tar.NewReader(r.Body)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("tar read: %v", err)
				break
			}
			if hdr.Name == "Dockerfile" {
				b, _ := io.ReadAll(tr)
				gotDF = string(b)
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"stream":"ok\n"}` + "\n"))
	})
	if _, err := c.BuildImageWithOptionsStreamContext(context.Background(), ctxDir, "tp-lowram:1", BuildOptions{LowRAM: true}, nil); err != nil {
		t.Fatalf("build failed: %v", err)
	}
	if !strings.Contains(gotDF, "GOGC=50") {
		t.Fatalf("streamed Dockerfile missing LowRAM env: %s", gotDF)
	}
	diskDF, _ := os.ReadFile(filepath.Join(ctxDir, "Dockerfile"))
	if strings.Contains(string(diskDF), "GOGC=50") {
		t.Fatalf("disk Dockerfile must never be mutated!")
	}
}

func TestBuildImageThrottlesInterleavedDownloadLogs(t *testing.T) {
	ctxDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM python:2.7\n"), 0644)
	var lines []string
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/json") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Id":"sha256:ok"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(
			`{"id":"layerA","status":"Downloading","progress":"1MB/10MB"}` + "\n" +
				`{"id":"layerB","status":"Downloading","progress":"1MB/10MB"}` + "\n" +
				`{"id":"layerA","status":"Downloading","progress":"2MB/10MB"}` + "\n" +
				`{"id":"layerB","status":"Downloading","progress":"2MB/10MB"}` + "\n" +
				`{"id":"layerA","status":"Download complete"}` + "\n",
		))
	})
	if _, err := c.BuildImageWithOptionsStreamContext(context.Background(), ctxDir, "tp-throttle:1", BuildOptions{}, func(s string) {
		lines = append(lines, s)
	}); err != nil {
		t.Fatalf("build failed: %v", err)
	}
	if len(lines) != 3 {
		t.Fatalf("expected 3 throttled lines (layerA, layerB, layerA complete), got %d: %#v", len(lines), lines)
	}
}

func TestRemoveImageForceAndPruneEndpoints(t *testing.T) {
	var gotPath, gotMethod string
	c, _ := newMockDockerClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.RequestURI()
		w.WriteHeader(http.StatusOK)
		switch {
		case r.Method == "DELETE":
			_, _ = w.Write([]byte(`[]`))
		case strings.HasPrefix(r.URL.Path, "/v1.43/images/prune"):
			_, _ = w.Write([]byte(`{"ImagesDeleted":[{"Deleted":"sha256:1"},{"Deleted":"sha256:2"}],"SpaceReclaimed":104857600}`))
		case strings.HasPrefix(r.URL.Path, "/v1.43/containers/prune"):
			_, _ = w.Write([]byte(`{"ContainersDeleted":["c1","c2"],"SpaceReclaimed":52428800}`))
		}
	})

	if err := c.RemoveImageForce("python:2.7", true); err != nil {
		t.Fatalf("RemoveImageForce failed: %v", err)
	}
	if gotMethod != "DELETE" || gotPath != "/v1.43/images/python:2.7?force=true" {
		t.Fatalf("unexpected delete request: %s %s", gotMethod, gotPath)
	}
	if err := c.RemoveImageForce("jc21/nginx-proxy-manager:latest", false); err != nil {
		t.Fatalf("RemoveImageForce slash ref failed: %v", err)
	}
	if gotMethod != "DELETE" || gotPath != "/v1.43/images/jc21%2Fnginx-proxy-manager:latest" {
		t.Fatalf("unexpected slash delete request: %s %s", gotMethod, gotPath)
	}
	delImgs, freedImgs, err := c.PruneImages(true)
	if err != nil || delImgs != 2 || freedImgs != 104857600 || !strings.Contains(gotPath, "filters=") {
		t.Fatalf("unexpected PruneImages result: del=%d freed=%d err=%v path=%s", delImgs, freedImgs, err, gotPath)
	}
	delCts, freedCts, err := c.PruneContainers()
	if err != nil || delCts != 2 || freedCts != 52428800 {
		t.Fatalf("unexpected PruneContainers result: del=%d freed=%d err=%v", delCts, freedCts, err)
	}
}

func TestValidateVolumeMountsAndDefaults(t *testing.T) {
	defs := DefaultVolumesForImage("/var/lib/portix/apps", "nginx-po", "jc21/nginx-proxy-manager:latest")
	if len(defs) != 2 || defs[0].ContainerPath != "/data" || defs[1].ContainerPath != "/etc/letsencrypt" {
		t.Fatalf("unexpected NPM default volumes: %#v", defs)
	}
	if err := ValidateVolumeMounts(defs); err != nil {
		t.Fatalf("valid defaults failed validation: %v", err)
	}
	for _, bad := range [][]VolumeMount{
		{{HostPath: "/etc/shadow", ContainerPath: "/x"}},
		{{HostPath: "/efs", ContainerPath: "/x"}},
		{{HostPath: "/etc/portix/panel.db", ContainerPath: "/db"}},
		{{HostPath: "/var/lib/portix/apps/a/../b", ContainerPath: "/data"}},
		{{HostPath: "/var/lib/portix/apps/a", ContainerPath: "/"}},
		{{HostPath: "/var/lib/portix/apps/a", ContainerPath: "/data"}, {HostPath: "/var/lib/portix/apps/b", ContainerPath: "/data"}},
		{{HostPath: "/var/lib/portix/apps/a:ro", ContainerPath: "/data"}},
	} {
		if err := ValidateVolumeMounts(bad); err == nil {
			t.Errorf("expected bad volume mount %#v to be rejected", bad)
		}
	}
	if err := ValidateImageRef("nginx:alpine"); err != nil {
		t.Errorf("expected valid image ref, got %v", err)
	}
	if err := ValidateImageRef("-bad ref"); err == nil {
		t.Errorf("expected invalid image ref to fail")
	}
	if err := ValidateRestartPolicy("unless-stopped"); err != nil {
		t.Errorf("expected valid restart policy, got %v", err)
	}
	if err := ValidateRestartPolicy("invalid-policy"); err == nil {
		t.Errorf("expected invalid restart policy to fail")
	}
}
