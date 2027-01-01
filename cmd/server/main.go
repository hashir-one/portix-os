package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/Muhammedhashirm009/portix/internal/alerts"
	"github.com/Muhammedhashirm009/portix/internal/api"
	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/docker"
	"github.com/Muhammedhashirm009/portix/internal/filemanager"
	"github.com/Muhammedhashirm009/portix/internal/ipv6"
	"github.com/Muhammedhashirm009/portix/internal/netfix"
	"github.com/Muhammedhashirm009/portix/internal/portmanager"
	"github.com/Muhammedhashirm009/portix/internal/sites"
	"github.com/Muhammedhashirm009/portix/internal/svc"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
)

func main() {
	fmt.Println("╔══════════════════════════════════════════════╗")
	fmt.Println("║           🚀 Portix v1.0.0                  ║")
	fmt.Println("║     Server Control Panel + CF Tunnels        ║")
	fmt.Println("║                                              ║")
	fmt.Println("║     Created by Hashir                        ║")
	fmt.Println("║     github.com/muhammedhashirm009/portix     ║")
	fmt.Println("╚══════════════════════════════════════════════╝")
	fmt.Println()

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	log.Printf("Config loaded from %s (mode=%s)", cfg.DataDir, cfg.Mode)

	// Ensure log directory exists early
	_ = os.MkdirAll(cfg.LogDir, 0755)
	_ = os.MkdirAll(cfg.AppsDir, 0755)

	// Configure Android TLS CA store, DNS fallback, File Manager sandbox, and in-process service supervisor
	if cfg.Mode == config.ModeAndroid {
		netfix.EnsureAndroidTLSAndDNS()
		filemanager.SetAllowedRoot(cfg.DataDir)
		sup := svc.NewProcessSupervisor(cfg.LogDir, cfg.DataDir+"/pids")
		svc.SetDefault(sup)
		log.Println("Android mode active: using built-in ProcessSupervisor (no systemd)")
	}

	// Initialize database
	if err := database.Init(cfg.DBPath); err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer database.Close()
	log.Printf("Database initialized at %s", cfg.DBPath)

	// Initialize port manager
	pm := portmanager.Init(cfg.PortRangeMin, cfg.PortRangeMax)
	minP, maxP := pm.GetRange()
	_, used, avail := pm.GetStats()
	log.Printf("Port manager ready: range %d-%d (%d used, %d available)", minP, maxP, used, avail)

	// Initialize tunnel manager — prefer SQLite cloudflare_config for live tunnel IDs
	// so repaired tunnels never revert to stale IDs in config.json.
	var tunnelMgr *tunnel.Manager

	cfToken := cfg.CloudflareAPIToken
	cfAccount := cfg.CloudflareAccountID
	cfZoneID := cfg.CloudflareZoneID
	cfZoneName := cfg.CloudflareZoneName
	appsTunnelID := cfg.AppsTunnelID

	var dbToken, dbAccount, dbZoneID, dbZoneName, dbAppsID string
	database.DB().QueryRow(
		"SELECT COALESCE(api_token,''), COALESCE(account_id,''), COALESCE(zone_id,''), COALESCE(zone_name,''), COALESCE(tunnel_apps_id,'') FROM cloudflare_config WHERE id = 1",
	).Scan(&dbToken, &dbAccount, &dbZoneID, &dbZoneName, &dbAppsID)

	if cfToken == "" {
		cfToken, cfAccount, cfZoneID, cfZoneName = dbToken, dbAccount, dbZoneID, dbZoneName
	}
	if dbAppsID != "" {
		if appsTunnelID != "" && appsTunnelID != dbAppsID {
			log.Printf("Tunnel ID drift corrected: config.json had %s, using DB %s", appsTunnelID, dbAppsID)
		}
		appsTunnelID = dbAppsID
	}

	if cfToken != "" {
		cf := tunnel.NewCloudflareClient(cfToken, cfAccount, cfZoneID, cfZoneName)
		tunnelMgr = tunnel.NewManager(cf, cfg.DataDir, appsTunnelID, "")
		log.Printf("Tunnel manager initialized (apps tunnel: %s)", appsTunnelID)
	} else {
		// No CF config anywhere — create stub
		tunnelMgr = tunnel.NewManager(nil, cfg.DataDir, "", "")
		log.Println("Tunnel manager initialized (Cloudflare not configured)")
	}

	// Initialize single IPv6 manager BEFORE SetupRouter so Web UI, watcher, and HUD IPC share one instance.
	var ipv6Mgr *ipv6.Manager
	if cfg.Mode != config.ModeAndroid {
		ipv6Mgr = ipv6.Init(tunnelMgr)
	}

	// Setup router (web assets are embedded via web.FS inside the router)
	router, tunnelHandler := api.SetupRouter(cfg, tunnelMgr)

	// Register & auto-start existing Cloudflare tunnel configs and static sites when in Android mode
	if cfg.Mode == config.ModeAndroid {
		vmMgr := docker.InitVMManager(cfg)
		if cfg.DockerVMAutoStart && (cfg.DockerMode == "vm" || cfg.DockerMode == "auto") && cfg.DockerHost == "" {
			if err := vmMgr.Start(); err != nil {
				log.Printf("[docker-vm] Auto-start skipped: %v", err)
			}
		}
		tunnelMgr.RegisterAndStartExistingTunnels(cfg.CloudflaredBin, netfix.ChildEnv())
		sites.StartAllStaticSitesFromDB()
	}

	// Start Gmail SMTP alert manager & wire watchdog transitions
	alertsMgr := alerts.Init(cfg)
	if alertsMgr != nil {
		alertsMgr.Start()
		defer alertsMgr.Stop()
	}

	// Start watchdog
	watchdog := tunnel.NewWatchdog(tunnelMgr)
	if alertsMgr != nil {
		watchdog.SetStateCallback(alertsMgr.OnTunnelState)
	}
	watchdog.Start()
	tunnelHandler.SetWatchdog(watchdog)

	// Start lightweight 15s local IPv6 watcher on Linux hosts (zero DNS writes when disabled / IPv4-only).
	if ipv6Mgr != nil {
		ipv6Mgr.StartWatcher()
		defer ipv6Mgr.Stop()
		log.Println("IPv6 capability watcher initialized (default: tunnel-only)")
	}

	// Start server
	listenAddr := cfg.GetListenAddr()
	log.Printf("Portix server starting on %s", listenAddr)

	if cfg.AllowDirectAccess {
		log.Println("⚠️  Direct IP access is ENABLED (emergency fallback mode)")
	} else {
		log.Println("🔒 Listening on localhost only — access via Cloudflare Tunnel")
	}

	srv := &http.Server{
		Addr:    listenAddr,
		Handler: router,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server failed: %v", err)
		}
	}()

	// Graceful shutdown
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down Portix...")

	watchdog.Stop()
	docker.ShutdownVMManager()
	sites.ShutdownStaticSites()
	svc.Default().Shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("HTTP server forced shutdown: %v", err)
	}

	log.Println("Portix stopped.")
}
