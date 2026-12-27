package sites

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/database"
)

type runningStaticSite struct {
	srv     *http.Server
	docRoot string
	domain  string
}

var (
	staticMu      sync.Mutex
	staticServers = make(map[int]*runningStaticSite)
)

// StartStaticSite serves docRoot over HTTP strictly on 127.0.0.1:<port> with SPA fallback.
func StartStaticSite(port int, docRoot, domain string) error {
	staticMu.Lock()
	if old, ok := staticServers[port]; ok {
		delete(staticServers, port)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = old.srv.Shutdown(ctx)
		cancel()
	}
	staticMu.Unlock()

	cleanRoot := filepath.Clean(docRoot)
	if err := os.MkdirAll(cleanRoot, 0755); err != nil {
		return fmt.Errorf("create docRoot: %w", err)
	}

	handler := newStaticHandler(cleanRoot)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	staticMu.Lock()
	staticServers[port] = &runningStaticSite{srv: srv, docRoot: cleanRoot, domain: domain}
	staticMu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("[sites] static server %s (%s) stopped: %v", domain, addr, err)
		}
	}()
	log.Printf("[sites] static server listening on %s for %s (%s)", addr, domain, cleanRoot)
	return nil
}

// StopStaticSite gracefully shuts down the static HTTP server bound to port.
func StopStaticSite(port int) {
	staticMu.Lock()
	entry, ok := staticServers[port]
	if ok {
		delete(staticServers, port)
	}
	staticMu.Unlock()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = entry.srv.Shutdown(ctx)
	log.Printf("[sites] stopped static server on :%d (%s)", port, entry.domain)
}

// ShutdownStaticSites stops all running in-process static site servers.
func ShutdownStaticSites() {
	staticMu.Lock()
	ports := make([]int, 0, len(staticServers))
	for p := range staticServers {
		ports = append(ports, p)
	}
	staticMu.Unlock()
	for _, p := range ports {
		StopStaticSite(p)
	}
}

// StartAllStaticSitesFromDB restarts every active static site recorded in SQLite.
func StartAllStaticSitesFromDB() {
	rows, err := database.DB().Query("SELECT port, document_root, domain FROM sites WHERE status = 'active'")
	if err != nil {
		log.Printf("[sites] failed to query active sites: %v", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var port int
		var docRoot, domain string
		if err := rows.Scan(&port, &docRoot, &domain); err != nil {
			continue
		}
		if err := StartStaticSite(port, docRoot, domain); err != nil {
			log.Printf("[sites] failed to restart static site %s on :%d: %v", domain, port, err)
		}
	}
}

func newStaticHandler(root string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		reqPath := filepath.Clean("/" + r.URL.Path)
		target := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(reqPath, "/")))

		// Prevent path traversal outside root.
		if target != root && !strings.HasPrefix(target, root+string(filepath.Separator)) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}

		info, err := os.Stat(target)
		if err == nil && !info.IsDir() {
			http.ServeFile(w, r, target)
			return
		}
		if err == nil && info.IsDir() {
			idx := filepath.Join(target, "index.html")
			if st, ierr := os.Stat(idx); ierr == nil && !st.IsDir() {
				http.ServeFile(w, r, idx)
				return
			}
			http.NotFound(w, r)
			return
		}

		// SPA fallback only for extensionless routes.
		if filepath.Ext(reqPath) == "" {
			idx := filepath.Join(root, "index.html")
			if st, ierr := os.Stat(idx); ierr == nil && !st.IsDir() {
				http.ServeFile(w, r, idx)
				return
			}
		}
		http.NotFound(w, r)
	})
}
