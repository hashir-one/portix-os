package main

import (
	"context"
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
	guestListen := flag.String("guest-listen", ":8088", "Isolated Guest Captive Portal HTTP listen address")
	dbPath := flag.String("db", "/var/lib/portix-server/portix.db", "SQLite WAL database path")
	kioskTokenFile := flag.String("kiosk-token-file", "/run/portixos-kiosk.token", "Loopback kiosk token file")
	staticDir := flag.String("static-dir", "", "Optional override directory serving compiled UI bundle")
	demo := flag.Bool("demo", false, "Run with realistic sample data (for UI/QA preview)")
	showVer := flag.Bool("version", false, "Print version and codename")
	flag.Parse()

	ver := os.Getenv("PORTIX_VERSION")
	if ver == "" {
		ver = "2.0.0"
	}
	if *showVer {
		fmt.Printf("PortixOS Server %s (%s)\n", ver, netos.ReleaseCodename)
		return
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
	}

	mon := netos.NewMonitor(*demo, ver)
	inst := netos.NewInstallerRunner(*demo)
	auth := api.NewAuthWithKeyDir(st, *kioskTokenFile, *dbPath, *demo)
	applier := netos.NewPolicyApplier()
	watchdog := netos.NewWANWatchdog(*demo)
	tracker := netos.NewCounterTracker()
	srv := api.NewServer(st, mon, inst, auth, *demo, *staticDir)
	srv.SetEngines(applier, watchdog)

	if *demo {
		_, _ = st.CreateGuestSession(store.GuestSession{
			Name: "Rahul", Reason: "Visiting — laptop study", MAC: "aa:11:22:33:44:55", IP: "192.168.77.101",
			Status: "pending", DLMbps: 5, ULMbps: 2, QuotaMB: 1024,
		})
		_, _ = st.CreateGuestSession(store.GuestSession{
			Name: "Amina", Reason: "Guest phone Wi-Fi", MAC: "bb:11:22:33:44:66", IP: "192.168.77.102",
			Status: "active", DLMbps: 5, ULMbps: 2, QuotaMB: 1024, UsedBytes: 182 * 1024 * 1024,
			ExpiresAt: time.Now().Add(95 * time.Minute).Unix(),
		})
	} else {
		// Apply initial policy ONCE using PolicyApplier (no blind 30s restarts!)
		if b, err := st.ExportBundle(); err == nil {
			if _, err := applier.ApplyDiff(b, false, true); err != nil {
				log.Printf("portixosd: boot policy apply warning: %v", err)
			}
		}
	}

	// Smart 15s sync loop: live DHCP leases, nft quota deltas, guest expiry, adblock auto-resume, WAN watchdog & battery UPS alerts.
	// Calls PolicyApplier.ApplyFromStore(..., false) inside lock so dnsmasq/tc NEVER restart unless config/state actually changed!
	stop := make(chan struct{})
	if !*demo {
		go func() {
			t := time.NewTicker(15 * time.Second)
			defer t.Stop()
			acInit := false
			wasAC := true
			wasPaused := netos.IsAdblockPaused()
			lastDay := time.Now().Format("2006-01-02")
			notify := func(ac store.AlertsConfig, key, title, body string) {
				go func() { _ = netos.SendAlertWebhook(ac, key, title, body, false) }()
			}
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					cfg, err := st.GetConfig()
					if err != nil {
						continue
					}
					leasesChanged, newDevs := netos.SyncDnsmasqLeases(st, "", false)
					ac, _ := st.GetAlertsConfig()
					for _, nd := range newDevs {
						notify(ac, "new_device", "New Device Joined", fmt.Sprintf("%s (%s · %s)", nd.Name, nd.IP, nd.MAC))
					}
					crossed, warned := tracker.SampleDetailed(st, false)
					for _, wd := range warned {
						notify(ac, "quota", "Quota Warning (80%)", fmt.Sprintf("%s reached 80%% of data quota", wd.Name))
					}
					for _, cd := range crossed {
						notify(ac, "quota", "Quota Limit Reached", fmt.Sprintf("%s -> %s", cd.Name, cd.QuotaState))
					}
					expired := st.ExpireGuests(time.Now().Unix())
					wentDown, recovered, wdSt := watchdog.ProbeWithIFace(cfg.WANIFace, cfg.UpstreamGW, cfg.AutoFailover)
					if wdSt.InternetOK {
						mon.SetLatency(wdSt.InternetMs)
					} else {
						mon.SetLatency(0)
					}
					if wentDown {
						notify(ac, "isp", "WAN Outage", wdSt.Summary())
					} else if recovered {
						notify(ac, "isp", "WAN Restored", wdSt.Summary())
					}
					hm := mon.SampleHost(cfg.WANIFace)
					if !acInit {
						wasAC = hm.ACOnline
						acInit = true
					} else if wasAC && !hm.ACOnline && hm.BatteryPct > 0 {
						notify(ac, "battery", "Power Outage (UPS Battery)", fmt.Sprintf("Switched to battery (%d%%)", hm.BatteryPct))
					}
					wasAC = hm.ACOnline

					pausedNow := netos.IsAdblockPaused()
					adblockResumed := wasPaused && !pausedNow
					wasPaused = pausedNow

					curDay := time.Now().Format("2006-01-02")
					dayRolled := curDay != lastDay
					lastDay = curDay

					if leasesChanged || len(crossed) > 0 || expired > 0 || adblockResumed || dayRolled {
						_, _ = applier.ApplyFromStore(st.ExportBundle, false, false)
					}
				}
			}
		}()
	}

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	guestSrv := &http.Server{
		Addr:              *guestListen,
		Handler:           srv.GuestPortalHandler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		close(stop)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		_ = guestSrv.Shutdown(ctx)
	}()

	go func() {
		if err := guestSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("portixosd guest portal (%s): %v", *guestListen, err)
		}
	}()

	fmt.Printf("PortixOS Server %s (%s) listening on %s (guest=%s, demo=%v)\n", ver, netos.ReleaseCodename, *listen, *guestListen, *demo)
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
