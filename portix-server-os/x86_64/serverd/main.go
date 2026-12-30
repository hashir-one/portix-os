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
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/api"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/netos"
	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

func main() {
	listen := flag.String("listen", ":8443", "HTTP/HTTPS listen address")
	guestListen := flag.String("guest-listen", ":8088", "Isolated Guest Captive Portal HTTP listen address")
	tlsCert := flag.String("tls-cert", "", "Optional TLS certificate PEM path for HTTPS")
	tlsKey := flag.String("tls-key", "", "Optional TLS private key PEM path for HTTPS")
	dbPath := flag.String("db", "/var/lib/portix-server/portix.db", "SQLite WAL database path")
	kioskTokenFile := flag.String("kiosk-token-file", "/run/portixos-kiosk.token", "Loopback kiosk token file")
	staticDir := flag.String("static-dir", "", "Optional override directory serving compiled UI bundle")
	demo := flag.Bool("demo", false, "Run with realistic sample data (for UI/QA preview)")
	showVer := flag.Bool("version", false, "Print version and codename")
	flag.Parse()

	ver := os.Getenv("PORTIX_VERSION")
	if ver == "" {
		ver = "1.0.0-alpha.7"
	}
	if *showVer {
		fmt.Printf("PortixOS Server %s (%s)\n", ver, netos.ReleaseCodename)
		return
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("portixosd: failed opening db %s: %v", *dbPath, err)
	}
	exitCode := 0
	defer func() {
		_ = st.Close()
		if exitCode != 0 {
			os.Exit(exitCode)
		}
	}()

	if *demo {
		netos.SeedDemoStore(st)
	} else {
		netos.AutoFixConfigNICs(st, false)
		importSeedWifi(st)
	}

	mon := netos.NewMonitor(*demo, ver)
	inst := netos.NewInstallerRunner(*demo)
	auth := api.NewAuthWithKeyDir(st, *kioskTokenFile, *dbPath, *demo)
	applier := netos.NewPolicyApplier()
	watchdog := netos.NewWANWatchdog(*demo)
	tracker := netos.NewCounterTracker()
	shutdownCtx, shutdownCancel := context.WithCancel(context.Background())
	defer shutdownCancel()
	srv := api.NewServer(st, mon, inst, auth, *demo, *staticDir)
	srv.SetEngines(applier, watchdog)
	srv.SetShutdownContext(shutdownCtx)

	bootNeedsApply := false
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
		// Expire stale guests BEFORE applying initial policy on boot!
		_ = st.ExpireGuests(time.Now().Unix())
		// Consume one-shot initial-gw-mode written by portix-install.sh if present.
		if rawMode, err := os.ReadFile("/etc/portix/initial-gw-mode"); err == nil {
			m := strings.TrimSpace(string(rawMode))
			if m == "host" || m == "single-nic-gw" || m == "dual-nic-gw" {
				if cfg, cerr := st.GetConfig(); cerr == nil {
					prevMode := cfg.Mode
					cfg.Mode = m
					if m != "host" {
						nics := netos.DetectPhysicalNICs(cfg.WANIFace, cfg.LANIFace, false)
						if len(nics) > 0 {
							cfg.WANIFace = nics[0].Name
							if m == "single-nic-gw" {
								cfg.LANIFace = nics[0].Name
							} else if len(nics) >= 2 {
								cfg.LANIFace = nics[1].Name
							}
						}
						netos.ApplyInferredSubnet(&cfg, false)
					}
					if verr := netos.ValidateModeConfig(cfg, false); verr == nil {
						if serr := st.SaveConfig(cfg); serr == nil {
							_ = st.AddAudit("CONFIG", "Applied installer initial gateway mode: "+m)
							_ = os.Remove("/etc/portix/initial-gw-mode")
						}
					} else {
						log.Printf("portixosd: initial-gw-mode %q skipped (%v); staying in %s", m, verr, prevMode)
						_ = st.AddAudit("WARN", "Installer initial-gw-mode skipped: "+verr.Error())
						_ = os.Remove("/etc/portix/initial-gw-mode")
					}
				}
			} else {
				_ = os.Remove("/etc/portix/initial-gw-mode")
			}
		}
		if b, err := st.ExportBundle(); err != nil {
			log.Printf("portixosd: boot ExportBundle error: %v", err)
			bootNeedsApply = true
		} else {
			if _, err := applier.ApplyDiff(b, false, true); err != nil {
				log.Printf("portixosd: boot policy apply warning (will retry): %v", err)
				bootNeedsApply = true
			}
			// Re-apply Guest AP cleanly if enabled
			if b.GuestConfig.Enabled {
				if gerr := netos.ApplyGuestAP(b.GuestConfig, false, b.Config.LANIFace, b.Config.WANIFace); gerr != nil {
					log.Printf("portixosd: boot Guest AP warning: %v", gerr)
				}
			}
		}
	}

	stop := make(chan struct{})
	var bgWG sync.WaitGroup
	if !*demo {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			t := time.NewTicker(15 * time.Second)
			defer t.Stop()
			acInit := false
			wasAC := true
			wasPaused := netos.IsAdblockPaused()
			lastDay := time.Now().Format("2006-01-02")
			lastMin := -1
			lastFailoverIF := ""
			prevTunnelReady := map[string]bool{}
			needsApply := bootNeedsApply
			notify := func(ac store.AlertsConfig, key, title, body string) {
				srv.DispatchWebhook(ac, key, title, body)
			}
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					cfg, err := st.GetConfig()
					if err != nil {
						log.Printf("portixosd sync: GetConfig failed: %v", err)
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
					// Keep NAT masquerade aligned with active failover interface!
					curFailIF := ""
					if wdSt.Failover {
						curFailIF = wdSt.BackupIFace
					}
					if curFailIF != lastFailoverIF {
						lastFailoverIF = curFailIF
						applier.SetFailoverIFace(curFailIF)
						needsApply = true
					}
					if wentDown {
						notify(ac, "isp", "WAN Outage", wdSt.Summary())
					} else if recovered {
						notify(ac, "isp", "WAN Restored", wdSt.Summary())
					}
					// Wire on_tunnel alert when configured tunnels change ready state.
					tunOv := netos.GetTunnelOverview(false)
					for _, ti := range tunOv.Tunnels {
						if !ti.Configured {
							continue
						}
						prev, seen := prevTunnelReady[ti.ID]
						prevTunnelReady[ti.ID] = ti.Ready
						if seen && prev != ti.Ready {
							if ti.Ready {
								notify(ac, "tunnel", "Tunnel Connected", fmt.Sprintf("%s is back online (%s)", ti.Name, ti.Protocol))
							} else {
								notify(ac, "tunnel", "Tunnel Disconnected", fmt.Sprintf("%s lost connection (%s)", ti.Name, ti.Status))
							}
						}
					}

					rateIF := cfg.WANIFace
					if wdSt.Failover && wdSt.BackupIFace != "" {
						rateIF = wdSt.BackupIFace
					}
					hm := mon.SampleHost(rateIF)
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

					now := time.Now()
					curDay := now.Format("2006-01-02")
					dayRolled := curDay != lastDay
					lastDay = curDay
					// Trigger re-apply once per minute so Schedule/PauseUntil expirations take effect promptly!
					minuteTick := now.Hour()*60 + now.Minute()
					minChanged := minuteTick != lastMin
					lastMin = minuteTick

					if leasesChanged || len(crossed) > 0 || expired > 0 || adblockResumed || dayRolled || minChanged {
						needsApply = true
					}
					if needsApply {
						if _, aerr := applier.ApplyFromStore(st.ExportBundle, false, false); aerr != nil {
							log.Printf("portixosd sync: ApplyFromStore error (retrying next tick): %v", aerr)
						} else {
							needsApply = false
						}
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
	guestAddr := *guestListen
	if !*demo && guestAddr == ":8088" {
		if gc, gerr := st.GetGuestConfig(); gerr == nil && gc.Enabled && gc.GatewayIP != "" {
			guestAddr = gc.GatewayIP + ":8088"
		}
	}
	guestSrv := &http.Server{
		Addr:              guestAddr,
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
		shutdownCancel()
		var shutWG sync.WaitGroup
		shutWG.Add(2)
		go func() {
			defer shutWG.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := httpSrv.Shutdown(ctx); err != nil {
				_ = httpSrv.Close()
			}
		}()
		go func() {
			defer shutWG.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := guestSrv.Shutdown(ctx); err != nil {
				_ = guestSrv.Close()
			}
		}()
		shutWG.Wait()
	}()

	go func() {
		if err := guestSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("portixosd guest portal (%s): %v", guestAddr, err)
		}
	}()

	modeLabel := "HTTP"
	if *tlsCert != "" && *tlsKey != "" {
		modeLabel = "HTTPS"
	}
	fmt.Printf("PortixOS Server %s (%s) listening on %s (%s, guest=%s, demo=%v)\n", ver, netos.ReleaseCodename, *listen, modeLabel, guestAddr, *demo)
	var serveErr error
	if *tlsCert != "" && *tlsKey != "" {
		serveErr = httpSrv.ListenAndServeTLS(*tlsCert, *tlsKey)
	} else {
		serveErr = httpSrv.ListenAndServe()
	}
	if serveErr != nil && serveErr != http.ErrServerClosed {
		log.Printf("portixosd: %v", serveErr)
		exitCode = 1
	}
	bgWG.Wait()
}

func sanitizeAuditField(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		if b.Len() >= 48 {
			break
		}
	}
	return b.String()
}

func importSeedWifi(st *store.Store) {
	const path = "/etc/portix/.seed-wifi.tsv"
	fi, err := os.Lstat(path)
	if err != nil {
		return
	}
	if (fi.Mode() & os.ModeSymlink) != 0 {
		log.Printf("portixosd: refusing symlink seed wifi file %s", path)
		return
	}
	if fi.Mode().Perm()&0077 != 0 {
		_ = os.Chmod(path, 0600)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Printf("portixosd: failed reading seed wifi file: %v", err)
		return
	}
	allOK := true
	validLines := 0
	for _, rawLn := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		ln := strings.TrimRight(rawLn, "\r")
		if strings.TrimSpace(ln) == "" {
			continue
		}
		f := strings.Split(ln, "\t")
		if len(f) < 3 || strings.TrimSpace(f[0]) == "" {
			continue
		}
		validLines++
		prio := 50
		_, _ = fmt.Sscanf(strings.TrimSpace(f[2]), "%d", &prio)
		if prio < 0 {
			prio = 0
		} else if prio > 999 {
			prio = 999
		}
		ssid := sanitizeAuditField(f[0])
		if err := netos.WifiSaveAndConnect(f[0], f[1], prio, false, true, false); err != nil {
			log.Printf("portixosd: seed Wi-Fi %q failed: %v", ssid, err)
			allOK = false
		} else {
			_ = st.AddAudit("WIFI", fmt.Sprintf("Imported seed Wi-Fi %s (priority %d)", ssid, prio))
		}
	}
	if validLines == 0 || allOK {
		if rerr := os.Remove(path); rerr != nil {
			log.Printf("portixosd: warning removing seed wifi file: %v", rerr)
		}
	} else {
		failedPath := path + ".failed"
		_ = os.Rename(path, failedPath)
		_ = os.Chmod(failedPath, 0600)
		log.Printf("portixosd: preserved failed seed Wi-Fi entries at %s (0600)", failedPath)
	}
}
