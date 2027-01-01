package api

import (
	"crypto/subtle"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/Muhammedhashirm009/portix/internal/api/handlers"
	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/ipv6"
	"github.com/Muhammedhashirm009/portix/internal/sites"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/web"
)

// SetupRouter configures all routes and returns the Gin engine
func SetupRouter(cfg *config.Config, tunnelMgr *tunnel.Manager) (*gin.Engine, *handlers.TunnelHandler) {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	_ = r.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	r.Use(gin.Logger(), gin.Recovery())

	// --- Load HTML templates from embedded FS ---
	tmpl := template.Must(template.New("").ParseFS(web.FS, "templates/pages/*.html", "templates/partials/*.html"))
	r.SetHTMLTemplate(tmpl)

	// --- Serve static files from embedded FS ---
	staticFS, _ := fs.Sub(web.FS, "static")
	staticGroup := r.Group("/static")
	staticGroup.Use(func(c *gin.Context) {
		p := c.Request.URL.Path
		if strings.HasPrefix(p, "/static/css/") || strings.HasPrefix(p, "/static/js/") {
			c.Header("Cache-Control", "no-cache, must-revalidate")
		}
		c.Next()
	})
	staticGroup.StaticFS("/", http.FS(staticFS))

	// --- Setup check middleware ---
	r.Use(SetupCheckMiddleware())
	r.Use(RateLimitMiddleware())

	// --- Handlers ---
	authHandler := handlers.NewAuthHandler(cfg, tunnelMgr)
	dashHandler := handlers.NewDashboardHandler()
	tunnelHandler := handlers.NewTunnelHandler(cfg, tunnelMgr)
	fileHandler := handlers.NewFileManagerHandler()
	siteMgr := sites.NewManager(tunnelMgr)
	sitesHandler := handlers.NewSitesHandler(siteMgr)
	if cfg.Mode != config.ModeAndroid {
		sitesHandler.SetIPv6Manager(ipv6.Get(tunnelMgr))
	}

	// --- Public routes ---
	r.GET("/favicon.ico", func(c *gin.Context) {
		const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="14" fill="#0f172a"/><path d="M20 14h16c8 0 13 5 13 12s-5 12-13 12h-8v12h-8V14zm8 8v8h8c3 0 5-2 5-4s-2-4-5-4h-8z" fill="#38bdf8"/></svg>`
		c.Header("Cache-Control", "public, max-age=604800")
		c.Data(http.StatusOK, "image/svg+xml", []byte(svg))
	})

	r.GET("/login", func(c *gin.Context) {
		c.HTML(http.StatusOK, "login.html", gin.H{"Title": "Login — Portix"})
	})

	// Optional one-time setup token protection for public temporary tunnels.
	// Local on-device WebView (no proxy headers) is allowed without the token.
	setupToken := os.Getenv("PORTIX_SETUP_TOKEN")
	checkSetupToken := func(c *gin.Context, setCookie bool) bool {
		if setupToken == "" || cfg.JWTSecret != "" {
			return true
		}
		proxied := c.GetHeader("Cf-Connecting-Ip") != "" || c.GetHeader("X-Forwarded-For") != ""
		if !proxied {
			return true
		}
		got := c.Query("token")
		if got == "" {
			got = c.GetHeader("X-Setup-Token")
		}
		if got == "" {
			if ck, err := c.Cookie("portix_setup_token"); err == nil {
				got = ck
			}
		}
		if len(got) == len(setupToken) && subtle.ConstantTimeCompare([]byte(got), []byte(setupToken)) == 1 {
			if setCookie {
				c.SetSameSite(http.SameSiteLaxMode)
				c.SetCookie("portix_setup_token", setupToken, 1800, "/", "", true, true)
			}
			return true
		}
		return false
	}

	r.GET("/setup", func(c *gin.Context) {
		if !checkSetupToken(c, true) {
			c.String(http.StatusForbidden, "Setup token required. Open the full setup link emailed to you or shown in the Portix Server app.")
			return
		}
		c.HTML(http.StatusOK, "setup.html", gin.H{"Title": "Setup — Portix"})
	})

	// --- Public API ---
	publicAPI := r.Group("/api")
	{
		publicAPI.POST("/auth/login", authHandler.Login)
		publicAPI.POST("/setup", func(c *gin.Context) {
			if !checkSetupToken(c, false) {
				c.JSON(http.StatusForbidden, gin.H{"error": "valid setup token required"})
				return
			}
			authHandler.Setup(c)
		})
	}

	isAndroid := cfg.Mode == config.ModeAndroid
	defaultFilePath := "/"
	if isAndroid {
		defaultFilePath = cfg.DataDir
	}
	pageData := func(title, active string, username any) gin.H {
		return gin.H{
			"Title":       title,
			"Active":      active,
			"Username":    username,
			"IsAndroid":   isAndroid,
			"DefaultPath": defaultFilePath,
		}
	}

	// --- Protected routes ---
	protected := r.Group("/")
	protected.Use(AuthMiddleware(cfg))
	{
		// Pages
		protected.GET("/", func(c *gin.Context) {
			c.Redirect(http.StatusFound, "/dashboard")
		})

		protected.GET("/dashboard", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "dashboard.html", pageData("Dashboard — Portix", "dashboard", username))
		})

		protected.GET("/tunnels", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "tunnels.html", pageData("Tunnel Manager — Portix", "tunnels", username))
		})

		protected.GET("/sites", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "sites.html", pageData("Sites — Portix", "sites", username))
		})

		protected.GET("/docker", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "docker.html", pageData("Docker — Portix", "docker", username))
		})

		protected.GET("/docker/deploy", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "docker_deploy.html", pageData("Deploy Service — Portix", "docker", username))
		})

		protected.GET("/docker/apps/:name", func(c *gin.Context) {
			username, _ := c.Get("username")
			pd := pageData(c.Param("name")+" — Portix", "docker", username)
			pd["AppName"] = c.Param("name")
			c.HTML(http.StatusOK, "docker_app.html", pd)
		})

		protected.GET("/files", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "filemanager.html", pageData("File Manager — Portix", "files", username))
		})

		protected.GET("/databases", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "databases.html", pageData("Databases — Portix", "databases", username))
		})

		protected.GET("/terminal", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "terminal.html", pageData("Terminal — Portix", "terminal", username))
		})

		protected.GET("/logs", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "logs.html", pageData("Logs — Portix", "logs", username))
		})

		if !isAndroid {
			protected.GET("/firewall", func(c *gin.Context) {
				username, _ := c.Get("username")
				c.HTML(http.StatusOK, "firewall.html", pageData("Firewall — Portix", "firewall", username))
			})
			protected.GET("/supervisor", func(c *gin.Context) {
				username, _ := c.Get("username")
				c.HTML(http.StatusOK, "supervisor.html", pageData("Supervisor — Portix", "supervisor", username))
			})
			protected.GET("/store", func(c *gin.Context) {
				username, _ := c.Get("username")
				c.HTML(http.StatusOK, "store.html", pageData("App Store — Portix", "store", username))
			})
			protected.GET("/cron", func(c *gin.Context) {
				username, _ := c.Get("username")
				c.HTML(http.StatusOK, "cron.html", pageData("Cron Jobs — Portix", "cron", username))
			})
			protected.GET("/backups", func(c *gin.Context) {
				username, _ := c.Get("username")
				c.HTML(http.StatusOK, "backups.html", pageData("Backups — Portix", "backups", username))
			})
		}

		if isAndroid {
			protected.GET("/android", func(c *gin.Context) {
				username, _ := c.Get("username")
				c.HTML(http.StatusOK, "androidlab.html", pageData("Android Lab — Portix", "android", username))
			})
		}

		protected.GET("/settings", func(c *gin.Context) {
			username, _ := c.Get("username")
			c.HTML(http.StatusOK, "settings.html", pageData("Settings — Portix", "settings", username))
		})
	}

	// --- Protected API ---
	protectedAPI := r.Group("/api")
	protectedAPI.Use(AuthMiddleware(cfg))
	{
		// Auth
		protectedAPI.POST("/auth/logout", authHandler.Logout)
		protectedAPI.GET("/auth/me", authHandler.Me)

		// Dashboard
		protectedAPI.GET("/dashboard/stats", dashHandler.GetStats)
		protectedAPI.GET("/dashboard/services", dashHandler.GetServices)
		protectedAPI.POST("/services/:name/:action", dashHandler.ControlService)

		// Settings
		settingsHandler := handlers.NewSettingsHandler()
		protectedAPI.GET("/settings", settingsHandler.Get)
		protectedAPI.PUT("/settings", settingsHandler.Update)

		// Email Alerts (Gmail SMTP)
		alertsHandler := handlers.NewAlertsHandler()
		protectedAPI.GET("/alerts/config", alertsHandler.GetConfig)
		protectedAPI.PUT("/alerts/config", alertsHandler.UpdateConfig)
		protectedAPI.POST("/alerts/test", alertsHandler.SendTest)

		// Tunnels
		protectedAPI.GET("/tunnels/status", tunnelHandler.GetStatus)
		protectedAPI.GET("/tunnels/logs/:which", tunnelHandler.GetTunnelLogs)
		protectedAPI.GET("/tunnels/ingress", tunnelHandler.GetIngressRules)
		protectedAPI.POST("/tunnels/ingress", tunnelHandler.AddIngressRule)
		protectedAPI.DELETE("/tunnels/ingress/:domain", tunnelHandler.RemoveIngressRule)
		protectedAPI.GET("/tunnels/cloudflare", tunnelHandler.GetCloudflareConfig)
		protectedAPI.PUT("/tunnels/cloudflare", tunnelHandler.UpdateCloudflareConfig)
		protectedAPI.GET("/tunnels/zones", tunnelHandler.ListZones)
		protectedAPI.POST("/tunnels/setup", tunnelHandler.SetupTunnels)
		protectedAPI.GET("/tunnels/health", tunnelHandler.GetHealth)
		protectedAPI.POST("/tunnels/repair/:tunnel", tunnelHandler.Repair)

		// Domain zone info & live subdomain availability
		domainHandler := handlers.NewDomainHandler()
		protectedAPI.GET("/domains/zone", domainHandler.GetZoneInfo)
		protectedAPI.GET("/domains/check", domainHandler.CheckDomain)

		// Optional Direct IPv6 (Cloudflare Proxied) & future Cellular/SIM WAN scaffolding
		netHandler := handlers.NewNetworkHandler(tunnelMgr)
		protectedAPI.GET("/network/ipv6/status", netHandler.GetIPv6Status)
		protectedAPI.POST("/network/ipv6/probe", netHandler.ProbeIPv6)
		protectedAPI.PUT("/network/ipv6/config", netHandler.ConfigureIPv6)
		protectedAPI.POST("/network/ipv6/revert", netHandler.RevertIPv6)
		protectedAPI.POST("/network/ipv6/cert", netHandler.SaveOriginCert)
		protectedAPI.DELETE("/network/ipv6/cert", netHandler.DeleteOriginCert)
		protectedAPI.GET("/network/wan/status", netHandler.GetWANStatus)
		protectedAPI.PUT("/network/wan/config", netHandler.UpdateWANConfig)

		// SSH Tunnel & Access (Linux/PortixOS only — returns 400 in Android mode)
		sshHandler := handlers.NewSSHHandler(tunnelMgr)
		protectedAPI.GET("/ssh/status", sshHandler.GetStatus)
		protectedAPI.PUT("/ssh/tunnel", sshHandler.UpdateTunnel)
		protectedAPI.GET("/ssh/keys", sshHandler.ListKeys)
		protectedAPI.POST("/ssh/keys", sshHandler.AddKey)
		protectedAPI.DELETE("/ssh/keys/:index", sshHandler.DeleteKey)
		protectedAPI.PUT("/ssh/auth", sshHandler.UpdateAuth)
		protectedAPI.POST("/ssh/fail2ban/unban", sshHandler.UnbanIP)

		// Junk Cleaner & Disk Reclamation
		cleanupHandler := handlers.NewCleanupHandler()
		protectedAPI.GET("/cleanup/scan", cleanupHandler.Scan)
		protectedAPI.POST("/cleanup/run", cleanupHandler.Run)

		// Web Logs Center
		logsHandler := handlers.NewLogsHandler()
		protectedAPI.GET("/logs/sources", logsHandler.Sources)
		protectedAPI.GET("/logs/:source", logsHandler.Read)
		protectedAPI.POST("/logs/:source/clear", logsHandler.Clear)

		// Cron Jobs (Linux/PortixOS)
		cronHandler := handlers.NewCronHandler()
		protectedAPI.GET("/cron", cronHandler.List)
		protectedAPI.POST("/cron", cronHandler.Create)
		protectedAPI.PUT("/cron/:id", cronHandler.Update)
		protectedAPI.DELETE("/cron/:id", cronHandler.Delete)
		protectedAPI.POST("/cron/:id/run", cronHandler.RunNow)
		protectedAPI.GET("/cron/:id/logs", cronHandler.Logs)

		// Backups & Restore (Linux/PortixOS)
		backupsHandler := handlers.NewBackupsHandler()
		protectedAPI.GET("/backups", backupsHandler.List)
		protectedAPI.POST("/backups/create", backupsHandler.Create)
		protectedAPI.GET("/backups/:name/download", backupsHandler.Download)
		protectedAPI.POST("/backups/:name/restore", backupsHandler.Restore)
		protectedAPI.DELETE("/backups/:name", backupsHandler.Delete)

		// Firewall & fail2ban (Linux/PortixOS)
		fwHandler := handlers.NewFirewallHandler()
		protectedAPI.GET("/firewall/status", fwHandler.Status)
		protectedAPI.POST("/firewall/rules", fwHandler.AddRule)
		protectedAPI.DELETE("/firewall/rules/:id", fwHandler.DeleteRule)
		protectedAPI.POST("/firewall/fail2ban/ban", fwHandler.BanIP)
		protectedAPI.POST("/firewall/fail2ban/unban", fwHandler.UnbanIP)

		// OpenRC Process Supervisor (Linux/PortixOS)
		supHandler := handlers.NewSupervisorHandler()
		protectedAPI.GET("/supervisor", supHandler.List)
		protectedAPI.POST("/supervisor", supHandler.Create)
		protectedAPI.PUT("/supervisor/:name", supHandler.Update)
		protectedAPI.POST("/supervisor/:name/:action", supHandler.Action)
		protectedAPI.GET("/supervisor/:name/logs", supHandler.Logs)
		protectedAPI.DELETE("/supervisor/:name", supHandler.Delete)

		// App Store — Alpine apk packages, PHP versions & extensions (Linux/PortixOS)
		storeHandler := handlers.NewAppStoreHandler()
		protectedAPI.GET("/store/catalog", storeHandler.Catalog)
		protectedAPI.GET("/store/search", storeHandler.Search)
		protectedAPI.POST("/store/update-index", storeHandler.UpdateIndex)
		protectedAPI.POST("/store/install", storeHandler.Install)
		protectedAPI.POST("/store/uninstall", storeHandler.Uninstall)
		protectedAPI.POST("/store/service/:id/:action", storeHandler.ServiceAction)

		// File Manager
		protectedAPI.GET("/files/browse", fileHandler.Browse)
		protectedAPI.GET("/files/read", fileHandler.ReadFile)
		protectedAPI.POST("/files/write", fileHandler.WriteFile)
		protectedAPI.POST("/files/create", fileHandler.CreateFile)
		protectedAPI.POST("/files/rename", fileHandler.Rename)
		protectedAPI.POST("/files/move", fileHandler.Move)
		protectedAPI.POST("/files/copy", fileHandler.CopyFiles)
		protectedAPI.POST("/files/delete", fileHandler.Delete)
		protectedAPI.POST("/files/chmod", fileHandler.Chmod)
		protectedAPI.POST("/files/zip", fileHandler.Zip)
		protectedAPI.POST("/files/unzip", fileHandler.Unzip)
		protectedAPI.GET("/files/search", fileHandler.Search)
		protectedAPI.POST("/files/upload", fileHandler.Upload)
		protectedAPI.GET("/files/download", fileHandler.Download)

		// Sites - specific routes FIRST
		protectedAPI.GET("/sites/php-versions", sitesHandler.GetPHPVersions)
		protectedAPI.GET("/sites", sitesHandler.List)
		protectedAPI.GET("/sites/:id", sitesHandler.Get)
		protectedAPI.POST("/sites", sitesHandler.Create)
		protectedAPI.DELETE("/sites/:id", sitesHandler.Delete)
		protectedAPI.PUT("/sites/:id/php", sitesHandler.UpdatePHP)
		protectedAPI.GET("/sites/:id/nginx", sitesHandler.GetNginxConfig)
		protectedAPI.PUT("/sites/:id/nginx", sitesHandler.UpdateNginxConfig)
		protectedAPI.PUT("/sites/:id/preset", sitesHandler.ApplyPreset)
		protectedAPI.PUT("/sites/:id/ingress", sitesHandler.UpdateIngress)

		// Port Management
		portHandler := handlers.NewPortHandler()
		protectedAPI.GET("/ports", portHandler.List)
		protectedAPI.DELETE("/ports/:port", portHandler.Release)

		// Docker Management
		dockerHandler := handlers.NewDockerHandler(tunnelMgr)
		protectedAPI.GET("/docker/vm/status", dockerHandler.GetVMStatus)
		protectedAPI.POST("/docker/vm/start", dockerHandler.StartVM)
		protectedAPI.POST("/docker/vm/stop", dockerHandler.StopVM)
		protectedAPI.POST("/docker/vm/bundle", dockerHandler.DownloadVMBundle)
		protectedAPI.PUT("/docker/config", dockerHandler.UpdateConfig)
		protectedAPI.GET("/docker/containers", dockerHandler.ListContainers)
		protectedAPI.POST("/docker/containers", dockerHandler.CreateContainer)
		protectedAPI.POST("/docker/containers/:id/:action", dockerHandler.ContainerAction)
		protectedAPI.GET("/docker/containers/:id/logs", dockerHandler.GetContainerLogs)
		protectedAPI.GET("/docker/images", dockerHandler.ListImages)
		protectedAPI.DELETE("/docker/images", dockerHandler.DeleteImage)
		protectedAPI.POST("/docker/images/pull", dockerHandler.PullImage)
		protectedAPI.POST("/docker/images/prune", dockerHandler.PruneImages)
		protectedAPI.POST("/docker/containers/prune", dockerHandler.PruneContainers)
		protectedAPI.POST("/docker/deploy", dockerHandler.DeployFromRepo)
		protectedAPI.GET("/docker/deploys", dockerHandler.ListDeploys)
		protectedAPI.GET("/docker/deploy/:id/status", dockerHandler.GetDeployStatus)
		protectedAPI.POST("/docker/deploy/:id/cancel", dockerHandler.CancelDeploy)
		protectedAPI.POST("/docker/env/parse", dockerHandler.ParseEnv)
		protectedAPI.GET("/docker/apps", dockerHandler.ListApps)
		protectedAPI.GET("/docker/apps/:name", dockerHandler.GetApp)
		protectedAPI.PUT("/docker/apps/:name", dockerHandler.UpdateApp)
		protectedAPI.POST("/docker/apps/:name/redeploy", dockerHandler.RedeployApp)
		protectedAPI.DELETE("/docker/apps/:name", dockerHandler.DeleteApp)

		// Database Management - specific routes FIRST
		dbHandler := handlers.NewDatabaseHandler(tunnelMgr)
		protectedAPI.GET("/databases/remote", dbHandler.GetRemoteDBStatus)
		protectedAPI.PUT("/databases/remote", dbHandler.UpdateRemoteDBTunnel)
		protectedAPI.GET("/databases/users", dbHandler.ListUsers)
		protectedAPI.POST("/databases/users", dbHandler.CreateUser)
		protectedAPI.GET("/databases/users/:user/grants", dbHandler.GetUserGrants)
		protectedAPI.PUT("/databases/users/:user", dbHandler.UpdateUser)
		protectedAPI.GET("/databases/status", dbHandler.GetStatus)
		protectedAPI.POST("/databases/phpmyadmin/tunnel", dbHandler.SetupPhpMyAdminTunnel)
		protectedAPI.GET("/databases", dbHandler.ListDatabases)
		protectedAPI.POST("/databases", dbHandler.CreateDatabase)
		protectedAPI.DELETE("/databases/:name", dbHandler.DropDatabase)
		protectedAPI.GET("/databases/:name/tables", dbHandler.GetTables)
		protectedAPI.GET("/databases/:name/export", dbHandler.ExportDatabase)
		protectedAPI.POST("/databases/:name/import", dbHandler.ImportDatabase)
		protectedAPI.POST("/databases/:name/query", dbHandler.RunSQLiteQuery)
		protectedAPI.DELETE("/databases/users/:user", dbHandler.DropUser)

		// Android Lab (only registered in android mode)
		if isAndroid {
			androidHandler := handlers.NewAndroidLabHandler(cfg)
			protectedAPI.GET("/android/status", androidHandler.GetStatus)
			protectedAPI.POST("/android/adb/connect", androidHandler.ConnectADB)
			protectedAPI.GET("/android/apps", androidHandler.ListApps)
			protectedAPI.POST("/android/apk/install", androidHandler.InstallAPK)
			protectedAPI.POST("/android/apps/:pkg/launch", androidHandler.LaunchApp)
			protectedAPI.POST("/android/apps/:pkg/stop", androidHandler.StopApp)
			protectedAPI.DELETE("/android/apps/:pkg", androidHandler.UninstallApp)
			protectedAPI.GET("/android/screenshot", androidHandler.Screenshot)
			protectedAPI.GET("/android/logs/:name", androidHandler.ServiceLogs)
		}
	}

	// WebSocket Terminal (auth via JWT query param)
	termHandler := handlers.NewTerminalHandler()
	protected.GET("/ws/terminal", termHandler.HandleWebSocket)

	return r, tunnelHandler
}
