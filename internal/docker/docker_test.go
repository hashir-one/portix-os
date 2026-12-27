package docker

import (
	"archive/tar"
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

func TestCreateContainerAutoPullsMissingImage(t *testing.T) {
	var createCalls int32
	var pulled atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/v1.43/containers/create"):
			n := atomic.AddInt32(&createCalls, 1)
			if n == 1 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"No such image: nginx:alpine"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"Id": "abcdef0123456789"})
		case r.Method == "POST" && r.URL.Path == "/v1.43/images/create":
			pulled.Store(true)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"Pull complete"}` + "\n"))
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/start"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := &Client{httpc: srv.Client()}
	// Rewrite client requests to hit httptest server cleanly via custom RoundTripper.
	orig := srv.Client().Transport
	c.httpc = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req2 := req.Clone(req.Context())
		req2.URL.Scheme = "http"
		req2.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(req2)
	})}

	id, err := c.CreateContainer(CreateContainerRequest{Name: "web", Image: "nginx:alpine"})
	if err != nil {
		t.Fatalf("CreateContainer failed: %v", err)
	}
	if !pulled.Load() {
		t.Fatalf("expected auto-pull on 404")
	}
	if id != "abcdef012345" {
		t.Fatalf("unexpected container id: %s", id)
	}
}

func TestBuildImageStreamsTar(t *testing.T) {
	ctxDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM alpine\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ctxDir, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ctxDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var gotDockerfile, gotGit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1.43/images/") && strings.HasSuffix(r.URL.Path, "/json") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Id":"sha256:12345"}`))
			return
		}
		if r.URL.Path != "/v1.43/build" {
			t.Errorf("unexpected path: %s", r.URL.Path)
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
				gotDockerfile = true
			}
			if strings.HasPrefix(hdr.Name, ".git") {
				gotGit = true
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"stream":"Successfully built 12345\n"}` + "\n"))
	}))
	defer srv.Close()

	orig := srv.Client().Transport
	c := &Client{httpc: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req2 := req.Clone(req.Context())
		req2.URL.Scheme = "http"
		req2.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(req2)
	})}}

	out, err := c.BuildImage(ctxDir, "tp-test:latest")
	if err != nil {
		t.Fatalf("BuildImage failed: %v", err)
	}
	if !gotDockerfile {
		t.Fatalf("expected Dockerfile in tar upload")
	}
	if gotGit {
		t.Fatalf("expected .git directory to be excluded from tar upload")
	}
	if !strings.Contains(out, "Successfully built") {
		t.Fatalf("unexpected build log: %q", out)
	}
}

func TestCreateContainerSkipsAutoPullForLocalTag(t *testing.T) {
	var pulled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.43/images/create" {
			pulled.Store(true)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such image: tp-aurora:123"}`))
	}))
	defer srv.Close()

	orig := srv.Client().Transport
	c := &Client{httpc: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req2 := req.Clone(req.Context())
		req2.URL.Scheme = "http"
		req2.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(req2)
	})}}

	_, err := c.CreateContainer(CreateContainerRequest{Name: "aurora", Image: "tp-aurora:123"})
	if err == nil || !strings.Contains(err.Error(), "local image") {
		t.Fatalf("expected local image error, got %v", err)
	}
	if pulled.Load() {
		t.Fatalf("must not auto-pull local tp-* build tag from Docker Hub")
	}
}

func TestBuildImageFailsWhenImageNotCreated(t *testing.T) {
	ctxDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM alpine\n"), 0644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/v1.43/build" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"Extracting"}` + "\n"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	orig := srv.Client().Transport
	c := &Client{httpc: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req2 := req.Clone(req.Context())
		req2.URL.Scheme = "http"
		req2.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(req2)
	})}}

	_, err := c.BuildImage(ctxDir, "tp-aurora:999")
	if err == nil || !strings.Contains(err.Error(), "without producing image") {
		t.Fatalf("expected missing image error, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
