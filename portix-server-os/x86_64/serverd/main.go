package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/api"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

func main() {
	listen := flag.String("listen", ":8443", "HTTP listen address")
	dbPath := flag.String("db", "/var/lib/portix-server/portix.db", "SQLite WAL database path")
	kioskTokenFile := flag.String("kiosk-token-file", "/run/portixos-kiosk.token", "Loopback kiosk token file")
	staticDir := flag.String("static-dir", "", "Optional override directory serving compiled UI bundle")
	demo := flag.Bool("demo", false, "Run with realistic sample data (for UI/QA preview)")
	flag.Parse()

	ver := os.Getenv("PORTIX_VERSION")
	if ver == "" {
		ver = "1.0.0-alpha.6"
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("portixosd: failed opening db %s: %v", *dbPath, err)
	}
	defer st.Close()

	if *demo {
		netos.SeedDemoStore(st)
	} else {
		// Auto-replace stale default "eth0" with real detected NIC (e.g. ens33 / enp3s0)
		netos.AutoFixConfigNICs(st, false)
		// Import pending seed Wi-Fi profiles written by portix-early.sh on first boot
		importSeedWifi(st)
		// Apply committed policy cleanly on boot
		if b, err := st.ExportBundle(); err == nil {
			if err := netos.ApplyFullBundle(b, false); err != nil {
				log.Printf("portixosd: boot policy apply warning: %v", err)
			}
		}
	}

	mon := netos.NewMonitor(*demo, ver)
	inst := netos.NewInstallerRunner(*demo)
	auth := api.NewAuth(st, *kioskTokenFile, *demo)
	srv := api.NewServer(st, mon, inst, auth, *demo, *staticDir)

	// Background quota & schedule ticker (30s)
	stop := make(chan struct{})
	if !*demo {
		go func() {
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					if b, err := st.ExportBundle(); err == nil {
						_ = netos.ApplyFullBundle(b, false)
					}
				}
			}
		}()
	}

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		close(stop)
		_ = httpSrv.Close()
	}()

	fmt.Printf("PortixOS Server (portixosd %s) listening on %s (demo=%v)\n", ver, *listen, *demo)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("portixosd: %v", err)
	}
}

func importSeedWifi(st *store.Store) {
	const path = "/etc/portix/.seed-wifi.tsv"
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		f := strings.Split(ln, "\t")
		if len(f) < 3 || strings.TrimSpace(f[0]) == "" {
			continue
		}
		prio := 50
		_, _ = fmt.Sscanf(f[2], "%d", &prio)
		if err := netos.WifiSaveAndConnect(f[0], f[1], prio, false, true, false); err == nil {
			_ = st.AddAudit("WIFI", fmt.Sprintf("Imported seed Wi-Fi %s (priority %d)", f[0], prio))
		}
	}
	_ = os.Remove(path)
}
