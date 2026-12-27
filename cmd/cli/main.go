package main

import (
	"bufio"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
	"github.com/spf13/cobra"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"
)

const (
	dbPath      = "/etc/portix/panel.db"
	serviceName = "portix"
	version     = "1.0.0"
)

// ── ANSI colors ────────────────────────────────────────────────────────────────
const (
	reset   = "\033[0m"
	bold    = "\033[1m"
	dim     = "\033[2m"
	italic  = "\033[3m"
	under   = "\033[4m"
	red     = "\033[31m"
	green   = "\033[32m"
	yellow  = "\033[33m"
	blue    = "\033[34m"
	magenta = "\033[35m"
	cyan    = "\033[36m"
	white   = "\033[37m"
	bgBlue  = "\033[44m"
	bgGray  = "\033[48;5;236m"
)

var reader = bufio.NewReader(os.Stdin)

// ── Entry Point ────────────────────────────────────────────────────────────────

func main() {
	rootCmd := &cobra.Command{
		Use:   "portix",
		Short: "Portix CLI — Server panel management by Hashir",
		Long:  bold + cyan + "Portix CLI v" + version + reset + " — Server Control Panel by Hashir\n" + dim + "  github.com/muhammedhashirm009/portix" + reset,
		Run: func(cmd *cobra.Command, args []string) {
			runInteractive()
		},
	}

	// Direct commands (non-interactive)
	rootCmd.AddCommand(&cobra.Command{Use: "status", Short: "Show service status", Run: cmdStatus})
	rootCmd.AddCommand(&cobra.Command{Use: "start", Short: "Start panel", Run: func(cmd *cobra.Command, args []string) { serviceControl("start") }})
	rootCmd.AddCommand(&cobra.Command{Use: "stop", Short: "Stop panel", Run: func(cmd *cobra.Command, args []string) { serviceControl("stop") }})
	rootCmd.AddCommand(&cobra.Command{Use: "restart", Short: "Restart panel", Run: func(cmd *cobra.Command, args []string) { serviceControl("restart") }})
	rootCmd.AddCommand(&cobra.Command{Use: "info", Short: "Show panel info", Run: cmdInfo})
	rootCmd.AddCommand(&cobra.Command{Use: "logs", Short: "View logs", Run: cmdLogs})
	rootCmd.AddCommand(&cobra.Command{Use: "version", Short: "Show version", Run: func(cmd *cobra.Command, args []string) { fmt.Printf("Portix CLI v%s\n", version) }})

	passwordCmd := &cobra.Command{Use: "password", Short: "Password management"}
	passwordCmd.AddCommand(&cobra.Command{Use: "reset", Short: "Reset admin password", Run: cmdPasswordReset})
	passwordCmd.AddCommand(&cobra.Command{Use: "show", Short: "Show admin username", Run: cmdPasswordShow})
	rootCmd.AddCommand(passwordCmd)

	// User management commands
	userCmd := &cobra.Command{Use: "user", Short: "User management"}
	createUserCmd := &cobra.Command{
		Use:   "create",
		Short: "Create admin user (used by installer)",
		Run:   cmdUserCreate,
	}
	createUserCmd.Flags().String("username", "", "Admin username")
	createUserCmd.Flags().String("password", "", "Admin password")
	userCmd.AddCommand(createUserCmd)
	userCmd.AddCommand(&cobra.Command{Use: "reset", Short: "Reset admin username and password", Run: cmdCredentialsReset})
	userCmd.AddCommand(&cobra.Command{Use: "show", Short: "Show admin username", Run: cmdPasswordShow})
	rootCmd.AddCommand(userCmd)

	tunnelCmd := &cobra.Command{Use: "tunnel", Short: "Tunnel management"}
	tunnelCmd.AddCommand(&cobra.Command{Use: "status", Short: "Tunnel status", Run: cmdTunnelStatus})
	tunnelCmd.AddCommand(&cobra.Command{Use: "restart", Short: "Restart tunnels", Run: cmdTunnelRestart})
	rootCmd.AddCommand(tunnelCmd)

	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

// ── Interactive Mode ───────────────────────────────────────────────────────────

func runInteractive() {
	clearScreen()
	for {
		showMainMenu()
		choice := prompt(cyan + bold + " ❯ " + reset)

		switch choice {
		case "1":
			showDashboard()
		case "2":
			serviceMenu()
		case "3":
			tunnelMenu()
		case "4":
			databaseMenu()
		case "5":
			dockerMenu()
		case "6":
			securityMenu()
		case "7":
			cmdLogs(nil, nil)
			pause()
		case "8":
			cmdInfo(nil, nil)
			pause()
		case "0", "q", "exit", "quit":
			fmt.Println()
			printColored(cyan, "  👋 Goodbye! Portix is still running in the background.")
			fmt.Println()
			return
		default:
			printColored(red, "  ⚠  Invalid option. Try again.")
			time.Sleep(800 * time.Millisecond)
		}
	}
}

func showMainMenu() {
	clearScreen()
	printBanner()

	// Quick status line
	portixUp := isServiceActive(serviceName)
	panelTunnel := isServiceActive("portix-panel-tunnel")
	appsTunnel := isServiceActive("portix-apps-tunnel")

	fmt.Println()
	fmt.Printf("  %s Portix   %s Panel Tunnel   %s Apps Tunnel\n",
		statusDot(portixUp), statusDot(panelTunnel), statusDot(appsTunnel))
	fmt.Println()

	printColored(dim, "  ─────────────── MAIN MENU ───────────────")
	fmt.Println()
	menuItem("1", "📊", "Dashboard", "Live system overview")
	menuItem("2", "⚙️ ", "Services", "Start, stop, restart services")
	menuItem("3", "🔗", "Tunnels", "Manage Cloudflare tunnels")
	menuItem("4", "🗄️ ", "Databases", "MySQL/MariaDB management")
	menuItem("5", "🐳", "Docker", "Container management")
	menuItem("6", "🔒", "Security", "Users, passwords, access")
	menuItem("7", "📋", "Logs", "View panel logs")
	menuItem("8", "ℹ️ ", "Info", "Panel configuration & URLs")
	fmt.Println()
	menuItem("0", "🚪", "Exit", "Return to shell")
	fmt.Println()
}

// ── Dashboard ──────────────────────────────────────────────────────────────────

func showDashboard() {
	clearScreen()
	printHeader("SYSTEM DASHBOARD")

	// System info
	hostname, _ := os.Hostname()
	fmt.Println()
	printColored(bold+white, "  🖥  System")
	printColored(dim, "  ────────────────────────────────────────")
	fmt.Printf("  %-16s %s\n", dim+"Hostname:"+reset, hostname)
	fmt.Printf("  %-16s %s\n", dim+"OS:"+reset, runtime.GOOS+"/"+runtime.GOARCH)

	// Uptime
	if out, err := exec.Command("uptime", "-p").Output(); err == nil {
		fmt.Printf("  %-16s %s\n", dim+"Uptime:"+reset, strings.TrimSpace(string(out)))
	}

	// Memory
	if out, err := exec.Command("free", "-h", "--si").Output(); err == nil {
		lines := strings.Split(string(out), "\n")
		for _, line := range lines {
			if strings.HasPrefix(line, "Mem:") {
				fields := strings.Fields(line)
				if len(fields) >= 4 {
					fmt.Printf("  %-16s %s used / %s total\n", dim+"Memory:"+reset, fields[2], fields[1])
				}
			}
		}
	}

	// Disk
	if out, err := exec.Command("df", "-h", "/").Output(); err == nil {
		lines := strings.Split(string(out), "\n")
		if len(lines) >= 2 {
			fields := strings.Fields(lines[1])
			if len(fields) >= 5 {
				fmt.Printf("  %-16s %s used / %s (%s)\n", dim+"Disk /:"+reset, fields[2], fields[1], fields[4])
			}
		}
	}

	// Services
	fmt.Println()
	printColored(bold+white, "  📡 Services")
	printColored(dim, "  ────────────────────────────────────────")
	services := []struct{ name, label string }{
		{serviceName, "Portix Server"},
		{"portix-panel-tunnel", "Panel Tunnel"},
		{"portix-apps-tunnel", "Apps Tunnel"},
		{"nginx", "Nginx"},
		{"docker", "Docker"},
		{"mysql", "MySQL/MariaDB"},
	}
	for _, svc := range services {
		showServiceStatusColored(svc.name, svc.label)
	}

	// Panel URL
	fmt.Println()
	printColored(bold+white, "  🌐 Access")
	printColored(dim, "  ────────────────────────────────────────")
	db, err := openDB()
	if err == nil {
		defer db.Close()
		var panelDomain string
		db.QueryRow("SELECT panel_domain FROM cloudflare_config WHERE id = 1").Scan(&panelDomain)
		if panelDomain != "" {
			fmt.Printf("  Panel:  %s%shttps://%s%s\n", bold, cyan, panelDomain, reset)
		} else {
			fmt.Printf("  Panel:  %shttps://localhost:8443%s %s(no tunnel)%s\n", cyan, reset, dim, reset)
		}

		var siteCount int
		db.QueryRow("SELECT COUNT(*) FROM sites").Scan(&siteCount)
		var dockerCount int
		db.QueryRow("SELECT COUNT(*) FROM docker_apps").Scan(&dockerCount)
		fmt.Printf("  Sites:  %d active    Docker Apps: %d\n", siteCount, dockerCount)
	}

	fmt.Println()
	pause()
}

// ── Service Menu ───────────────────────────────────────────────────────────────

func serviceMenu() {
	for {
		clearScreen()
		printHeader("SERVICE MANAGEMENT")
		fmt.Println()

		allServices := []struct{ name, label string }{
			{serviceName, "Portix Server"},
			{"portix-panel-tunnel", "Panel Tunnel"},
			{"portix-apps-tunnel", "Apps Tunnel"},
			{"nginx", "Nginx"},
			{"docker", "Docker"},
			{"mysql", "MySQL/MariaDB"},
		}

		for _, svc := range allServices {
			showServiceStatusColored(svc.name, svc.label)
		}

		fmt.Println()
		printColored(dim, "  ─────────── ACTIONS ───────────")
		fmt.Println()
		menuItem("1", "▶️ ", "Start All", "Start portix + tunnels")
		menuItem("2", "⏹️ ", "Stop All", "Stop portix + tunnels")
		menuItem("3", "🔄", "Restart All", "Restart portix + tunnels")
		menuItem("4", "▶️ ", "Start Service", "Start a specific service")
		menuItem("5", "⏹️ ", "Stop Service", "Stop a specific service")
		menuItem("6", "🔄", "Restart Service", "Restart a specific service")
		menuItem("7", "📋", "Service Logs", "View logs for a service")
		fmt.Println()
		menuItem("0", "↩️ ", "Back", "Return to main menu")
		fmt.Println()

		choice := prompt(cyan + bold + " ❯ " + reset)

		switch choice {
		case "1":
			startAllServices()
			pause()
		case "2":
			stopAllServices()
			pause()
		case "3":
			restartAllServices()
			pause()
		case "4":
			svcName := pickService("start")
			if svcName != "" {
				spinAction("Starting "+svcName, func() error {
					return exec.Command("systemctl", "start", svcName).Run()
				})
				pause()
			}
		case "5":
			svcName := pickService("stop")
			if svcName != "" {
				if confirm(fmt.Sprintf("Stop %s?", svcName)) {
					spinAction("Stopping "+svcName, func() error {
						return exec.Command("systemctl", "stop", svcName).Run()
					})
				}
				pause()
			}
		case "6":
			svcName := pickService("restart")
			if svcName != "" {
				spinAction("Restarting "+svcName, func() error {
					return exec.Command("systemctl", "restart", svcName).Run()
				})
				pause()
			}
		case "7":
			svcName := pickService("view logs for")
			if svcName != "" {
				fmt.Println()
				out, _ := exec.Command("journalctl", "-u", svcName, "--no-pager", "-n", "40").CombinedOutput()
				fmt.Println(string(out))
				pause()
			}
		case "0", "q", "b":
			return
		}
	}
}

func pickService(action string) string {
	fmt.Println()
	printColored(bold+white, fmt.Sprintf("  Select service to %s:", action))
	fmt.Println()
	svcs := []struct{ key, name, label string }{
		{"1", serviceName, "Portix Server"},
		{"2", "portix-panel-tunnel", "Panel Tunnel"},
		{"3", "portix-apps-tunnel", "Apps Tunnel"},
		{"4", "nginx", "Nginx"},
		{"5", "docker", "Docker"},
		{"6", "mysql", "MySQL/MariaDB"},
	}
	for _, s := range svcs {
		active := isServiceActive(s.name)
		fmt.Printf("    %s%s%s) %s %-20s %s\n", cyan, s.key, reset, statusDot(active), s.label, dim+s.name+reset)
	}
	fmt.Println()
	c := prompt("  Select [1-6]: ")
	for _, s := range svcs {
		if c == s.key {
			return s.name
		}
	}
	return ""
}

func startAllServices() {
	fmt.Println()
	spinAction("Starting Portix server", func() error { return exec.Command("systemctl", "start", serviceName).Run() })
	spinAction("Starting Panel Tunnel", func() error { return exec.Command("systemctl", "start", "portix-panel-tunnel").Run() })
	spinAction("Starting Apps Tunnel", func() error { return exec.Command("systemctl", "start", "portix-apps-tunnel").Run() })
}

func stopAllServices() {
	if !confirm("Stop all Portix services?") {
		return
	}
	fmt.Println()
	spinAction("Stopping Apps Tunnel", func() error { return exec.Command("systemctl", "stop", "portix-apps-tunnel").Run() })
	spinAction("Stopping Panel Tunnel", func() error { return exec.Command("systemctl", "stop", "portix-panel-tunnel").Run() })
	spinAction("Stopping Portix server", func() error { return exec.Command("systemctl", "stop", serviceName).Run() })
}

func restartAllServices() {
	fmt.Println()
	spinAction("Restarting Portix server", func() error { return exec.Command("systemctl", "restart", serviceName).Run() })
	spinAction("Restarting Panel Tunnel", func() error { return exec.Command("systemctl", "restart", "portix-panel-tunnel").Run() })
	spinAction("Restarting Apps Tunnel", func() error { return exec.Command("systemctl", "restart", "portix-apps-tunnel").Run() })
}

// ── Tunnel Menu ────────────────────────────────────────────────────────────────

func tunnelMenu() {
	for {
		clearScreen()
		printHeader("TUNNEL MANAGEMENT")
		fmt.Println()

		showServiceStatusColored("portix-panel-tunnel", "Panel Tunnel (#1)")
		showServiceStatusColored("portix-apps-tunnel", "Apps Tunnel (#2)")

		// Show panel domain
		db, err := openDB()
		if err == nil {
			var panelDomain string
			db.QueryRow("SELECT panel_domain FROM cloudflare_config WHERE id = 1").Scan(&panelDomain)
			if panelDomain != "" {
				fmt.Printf("\n  %s🌐 Panel Domain:%s %shttps://%s%s\n", bold, reset, cyan, panelDomain, reset)
			}

			// Count ingress rules
			var ruleCount int
			db.QueryRow("SELECT COUNT(*) FROM tunnel_ingress_rules").Scan(&ruleCount)
			fmt.Printf("  %s📝 Ingress Rules:%s %d active\n", dim, reset, ruleCount)

			// Show recent recovery events
			var recoveryCount int
			db.QueryRow("SELECT COUNT(*) FROM tunnel_recovery_log WHERE created_at > datetime('now', '-24 hours')").Scan(&recoveryCount)
			if recoveryCount > 0 {
				fmt.Printf("  %s⚕️  Recoveries:%s %s%d in last 24h%s\n", dim, reset, yellow, recoveryCount, reset)
			}
			db.Close()
		}

		fmt.Println()
		printColored(dim, "  ─────────── ACTIONS ───────────")
		fmt.Println()
		menuItem("1", "📊", "Status Details", "Full tunnel diagnostics")
		menuItem("2", "🔄", "Restart Tunnels", "Restart both tunnels")
		menuItem("3", "▶️ ", "Start Tunnel", "Start a specific tunnel")
		menuItem("4", "⏹️ ", "Stop Tunnel", "Stop a specific tunnel")
		menuItem("5", "📝", "Ingress Rules", "List all ingress rules")
		menuItem("6", "🔧", "Repair Tunnel", "Force tunnel repair")
		menuItem("7", "📋", "Recovery Log", "Recent auto-recovery events")
		fmt.Println()
		menuItem("0", "↩️ ", "Back", "Return to main menu")
		fmt.Println()

		choice := prompt(cyan + bold + " ❯ " + reset)

		switch choice {
		case "1":
			showTunnelDetails()
			pause()
		case "2":
			cmdTunnelRestart(nil, nil)
			pause()
		case "3":
			fmt.Println()
			fmt.Printf("  %s1%s) Panel Tunnel   %s2%s) Apps Tunnel\n", cyan, reset, cyan, reset)
			c := prompt("  Select [1-2]: ")
			name := "portix-panel-tunnel"
			if c == "2" {
				name = "portix-apps-tunnel"
			}
			spinAction("Starting "+name, func() error { return exec.Command("systemctl", "start", name).Run() })
			pause()
		case "4":
			fmt.Println()
			fmt.Printf("  %s1%s) Panel Tunnel   %s2%s) Apps Tunnel\n", cyan, reset, cyan, reset)
			c := prompt("  Select [1-2]: ")
			name := "portix-panel-tunnel"
			if c == "2" {
				name = "portix-apps-tunnel"
			}
			if confirm("Stop " + name + "?") {
				spinAction("Stopping "+name, func() error { return exec.Command("systemctl", "stop", name).Run() })
			}
			pause()
		case "5":
			showIngressRules()
			pause()
		case "6":
			repairTunnel()
			pause()
		case "7":
			showRecoveryLog()
			pause()
		case "0", "q", "b":
			return
		}
	}
}

func showTunnelDetails() {
	fmt.Println()
	printColored(bold+white, "  🔗 Tunnel Diagnostics")
	printColored(dim, "  ────────────────────────────────────────")

	for _, t := range []struct{ service, label string }{
		{"portix-panel-tunnel", "Panel Tunnel (#1)"},
		{"portix-apps-tunnel", "Apps Tunnel (#2)"},
	} {
		fmt.Println()
		showServiceStatusColored(t.service, t.label)

		// Get recent logs
		out, _ := exec.Command("journalctl", "-u", t.service, "--no-pager", "-n", "5", "--output=short-iso").CombinedOutput()
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) > 0 && lines[0] != "" {
			printColored(dim, "  Recent logs:")
			for _, line := range lines {
				fmt.Printf("    %s%s%s\n", dim, truncate(line, 80), reset)
			}
		}
	}
}

func showIngressRules() {
	fmt.Println()
	db, err := openDB()
	if err != nil {
		printColored(red, "  ❌ Cannot read database")
		return
	}
	defer db.Close()

	rows, err := db.Query("SELECT domain, COALESCE(app_type,''), COALESCE(port,0), COALESCE(app_id,0) FROM tunnel_ingress_rules ORDER BY domain")
	if err != nil {
		printColored(red, "  ❌ Query failed")
		return
	}
	defer rows.Close()

	printColored(bold+white, "  📝 Active Ingress Rules")
	printColored(dim, "  ────────────────────────────────────────")
	fmt.Printf("  %-35s %-8s %-6s %s\n", dim+"Domain"+reset, "Type", "Port", "App ID")
	fmt.Printf("  %-35s %-8s %-6s %s\n", dim+"───────────────────────────────────"+reset, "────────", "──────", "──────")

	count := 0
	for rows.Next() {
		var domain, appType string
		var port, appID int
		rows.Scan(&domain, &appType, &port, &appID)
		fmt.Printf("  %-35s %-8s %-6d %d\n", cyan+domain+reset, appType, port, appID)
		count++
	}
	if count == 0 {
		printColored(dim, "  No ingress rules configured")
	}
	fmt.Printf("\n  %sTotal: %d rules%s\n", dim, count, reset)
}

func repairTunnel() {
	fmt.Println()
	fmt.Printf("  %s1%s) Panel Tunnel   %s2%s) Apps Tunnel\n", cyan, reset, cyan, reset)
	c := prompt("  Select tunnel to repair [1-2]: ")

	name := "portix-panel-tunnel"
	label := "Panel"
	if c == "2" {
		name = "portix-apps-tunnel"
		label = "Apps"
	}

	if !confirm(fmt.Sprintf("Force repair %s tunnel? This will restart the service.", label)) {
		return
	}

	fmt.Println()
	spinAction("Stopping "+name, func() error { return exec.Command("systemctl", "stop", name).Run() })
	time.Sleep(2 * time.Second)
	spinAction("Starting "+name, func() error { return exec.Command("systemctl", "start", name).Run() })
	time.Sleep(2 * time.Second)

	if isServiceActive(name) {
		printColored(green, fmt.Sprintf("  ✅ %s tunnel is now active", label))
	} else {
		printColored(red, fmt.Sprintf("  ❌ %s tunnel failed to start. Check: journalctl -u %s", label, name))
	}
}

func showRecoveryLog() {
	fmt.Println()
	db, err := openDB()
	if err != nil {
		printColored(red, "  ❌ Cannot read database")
		return
	}
	defer db.Close()

	rows, err := db.Query("SELECT tunnel_type, recovery_level, COALESCE(reason,''), success, created_at FROM tunnel_recovery_log ORDER BY created_at DESC LIMIT 20")
	if err != nil {
		printColored(dim, "  No recovery events found")
		return
	}
	defer rows.Close()

	printColored(bold+white, "  ⚕️  Tunnel Recovery Log (last 20)")
	printColored(dim, "  ────────────────────────────────────────")
	fmt.Printf("  %-8s %-7s %-8s %-30s %s\n", dim+"Type"+reset, "Level", "Result", "Reason", "Time")

	count := 0
	for rows.Next() {
		var tunnelType, reason, createdAt string
		var level int
		var success bool
		rows.Scan(&tunnelType, &level, &reason, &success, &createdAt)

		resultIcon := green + "✓" + reset
		if !success {
			resultIcon = red + "✗" + reset
		}

		// Truncate reason
		reason = truncate(reason, 28)
		fmt.Printf("  %-8s L%-6d %s %-7s %-30s %s\n", tunnelType, level, resultIcon, "", reason, dim+createdAt+reset)
		count++
	}
	if count == 0 {
		printColored(dim, "  No recovery events recorded")
	}
}

// ── Database Menu ──────────────────────────────────────────────────────────────

func databaseMenu() {
	for {
		clearScreen()
		printHeader("DATABASE MANAGEMENT")
		fmt.Println()

		showServiceStatusColored("mysql", "MySQL/MariaDB")

		// Show DB info
		if out, err := exec.Command("mysql", "--version").Output(); err == nil {
			fmt.Printf("  %sVersion:%s  %s\n", dim, reset, strings.TrimSpace(string(out)))
		}

		fmt.Println()
		printColored(dim, "  ─────────── ACTIONS ───────────")
		fmt.Println()
		menuItem("1", "📊", "Status", "Show MySQL status & connections")
		menuItem("2", "🗄️ ", "List Databases", "Show all databases")
		menuItem("3", "👤", "List Users", "Show database users")
		menuItem("4", "🔄", "Restart MySQL", "Restart the database server")
		menuItem("5", "📋", "MySQL Logs", "Recent MySQL logs")
		fmt.Println()
		menuItem("0", "↩️ ", "Back", "Return to main menu")
		fmt.Println()

		choice := prompt(cyan + bold + " ❯ " + reset)

		switch choice {
		case "1":
			fmt.Println()
			out, _ := exec.Command("mysqladmin", "status").CombinedOutput()
			fmt.Printf("  %s\n", strings.TrimSpace(string(out)))
			fmt.Println()
			out2, _ := exec.Command("mysqladmin", "processlist").CombinedOutput()
			fmt.Println(string(out2))
			pause()
		case "2":
			fmt.Println()
			out, _ := exec.Command("mysql", "-e", "SHOW DATABASES;", "--table").CombinedOutput()
			fmt.Println(string(out))
			pause()
		case "3":
			fmt.Println()
			out, _ := exec.Command("mysql", "-e", "SELECT user, host FROM mysql.user ORDER BY user;", "--table").CombinedOutput()
			fmt.Println(string(out))
			pause()
		case "4":
			if confirm("Restart MySQL?") {
				spinAction("Restarting MySQL", func() error {
					// Try mysql first, fall back to mariadb
					err := exec.Command("systemctl", "restart", "mysql").Run()
					if err != nil {
						err = exec.Command("systemctl", "restart", "mariadb").Run()
					}
					return err
				})
			}
			pause()
		case "5":
			fmt.Println()
			out, _ := exec.Command("journalctl", "-u", "mysql", "--no-pager", "-n", "30").CombinedOutput()
			if strings.TrimSpace(string(out)) == "" {
				out, _ = exec.Command("journalctl", "-u", "mariadb", "--no-pager", "-n", "30").CombinedOutput()
			}
			fmt.Println(string(out))
			pause()
		case "0", "q", "b":
			return
		}
	}
}

// ── Docker Menu ────────────────────────────────────────────────────────────────

func dockerMenu() {
	for {
		clearScreen()
		printHeader("DOCKER MANAGEMENT")
		fmt.Println()

		showServiceStatusColored("docker", "Docker Engine")

		if out, err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").Output(); err == nil {
			fmt.Printf("  %sVersion:%s  %s\n", dim, reset, strings.TrimSpace(string(out)))
		}

		// Count containers
		if out, err := exec.Command("docker", "ps", "-q").Output(); err == nil {
			running := len(strings.Fields(string(out)))
			fmt.Printf("  %sRunning:%s  %d containers\n", dim, reset, running)
		}
		if out, err := exec.Command("docker", "ps", "-aq").Output(); err == nil {
			total := len(strings.Fields(string(out)))
			fmt.Printf("  %sTotal:%s    %d containers\n", dim, reset, total)
		}

		fmt.Println()
		printColored(dim, "  ─────────── ACTIONS ───────────")
		fmt.Println()
		menuItem("1", "📊", "Containers", "List all containers")
		menuItem("2", "🖼️ ", "Images", "List Docker images")
		menuItem("3", "📈", "Stats", "Live container resource usage")
		menuItem("4", "🧹", "Prune", "Clean up unused resources")
		menuItem("5", "🔄", "Restart Docker", "Restart Docker engine")
		menuItem("6", "📋", "Docker Logs", "Recent Docker daemon logs")
		fmt.Println()
		menuItem("0", "↩️ ", "Back", "Return to main menu")
		fmt.Println()

		choice := prompt(cyan + bold + " ❯ " + reset)

		switch choice {
		case "1":
			fmt.Println()
			out, _ := exec.Command("docker", "ps", "-a", "--format", "table {{.Names}}\t{{.Status}}\t{{.Ports}}\t{{.Image}}").CombinedOutput()
			fmt.Println(string(out))
			pause()
		case "2":
			fmt.Println()
			out, _ := exec.Command("docker", "images", "--format", "table {{.Repository}}\t{{.Tag}}\t{{.Size}}\t{{.CreatedSince}}").CombinedOutput()
			fmt.Println(string(out))
			pause()
		case "3":
			fmt.Println()
			printColored(dim, "  Press Ctrl+C to exit stats view")
			fmt.Println()
			cmd := exec.Command("docker", "stats", "--no-stream")
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			cmd.Run()
			pause()
		case "4":
			if confirm("Remove all unused Docker resources (dangling images, stopped containers)?") {
				fmt.Println()
				out, _ := exec.Command("docker", "system", "prune", "-f").CombinedOutput()
				fmt.Println(string(out))
			}
			pause()
		case "5":
			if confirm("Restart Docker engine? Running containers will be stopped.") {
				spinAction("Restarting Docker", func() error { return exec.Command("systemctl", "restart", "docker").Run() })
			}
			pause()
		case "6":
			fmt.Println()
			out, _ := exec.Command("journalctl", "-u", "docker", "--no-pager", "-n", "30").CombinedOutput()
			fmt.Println(string(out))
			pause()
		case "0", "q", "b":
			return
		}
	}
}

// ── Security Menu ──────────────────────────────────────────────────────────────

func securityMenu() {
	for {
		clearScreen()
		printHeader("SECURITY & ACCESS")
		fmt.Println()

		db, err := openDB()
		if err == nil {
			var username string
			var userCount int
			db.QueryRow("SELECT username FROM users LIMIT 1").Scan(&username)
			db.QueryRow("SELECT COUNT(*) FROM users").Scan(&userCount)
			fmt.Printf("  %sAdmin User:%s  %s\n", dim, reset, bold+username+reset)
			fmt.Printf("  %sTotal Users:%s %d\n", dim, reset, userCount)

			// Recent logins
			var loginCount int
			db.QueryRow("SELECT COUNT(*) FROM audit_log WHERE action = 'login_success' AND created_at > datetime('now', '-24 hours')").Scan(&loginCount)
			var failCount int
			db.QueryRow("SELECT COUNT(*) FROM audit_log WHERE action = 'login_failed' AND created_at > datetime('now', '-24 hours')").Scan(&failCount)
			fmt.Printf("  %sLast 24h:%s   %s%d logins%s, ", dim, reset, green, loginCount, reset)
			if failCount > 0 {
				fmt.Printf("%s%d failed%s\n", red, failCount, reset)
			} else {
				fmt.Printf("%s0 failed%s\n", green, reset)
			}
			db.Close()
		}

		fmt.Println()
		printColored(dim, "  ─────────── ACTIONS ───────────")
		fmt.Println()
		menuItem("1", "🔑", "Reset Credentials", "Change admin username & password")
		menuItem("2", "🔒", "Reset Password Only", "Generate new random password")
		menuItem("3", "👤", "Show Username", "Display admin username")
		menuItem("4", "📋", "Audit Log", "Recent security events")
		menuItem("5", "🚫", "Failed Logins", "Show failed login attempts")
		fmt.Println()
		menuItem("0", "↩️ ", "Back", "Return to main menu")
		fmt.Println()

		choice := prompt(cyan + bold + " ❯ " + reset)

		switch choice {
		case "1":
			cmdCredentialsReset(nil, nil)
			pause()
		case "2":
			if confirm("Reset admin password?") {
				cmdPasswordReset(nil, nil)
			}
			pause()
		case "3":
			cmdPasswordShow(nil, nil)
			pause()
		case "4":
			showAuditLog()
			pause()
		case "5":
			showFailedLogins()
			pause()
		case "0", "q", "b":
			return
		}
	}
}

func showAuditLog() {
	fmt.Println()
	db, err := openDB()
	if err != nil {
		printColored(red, "  ❌ Cannot read database")
		return
	}
	defer db.Close()

	rows, err := db.Query("SELECT COALESCE(action,''), COALESCE(details,''), COALESCE(ip_address,''), created_at FROM audit_log ORDER BY created_at DESC LIMIT 20")
	if err != nil {
		printColored(dim, "  No audit events found")
		return
	}
	defer rows.Close()

	printColored(bold+white, "  📋 Audit Log (last 20)")
	printColored(dim, "  ────────────────────────────────────────────────────")
	fmt.Printf("  %-18s %-20s %-16s %s\n", dim+"Action"+reset, "Details", "IP", "Time")

	for rows.Next() {
		var action, details, ip, createdAt string
		rows.Scan(&action, &details, &ip, &createdAt)

		color := reset
		if strings.Contains(action, "fail") {
			color = red
		} else if strings.Contains(action, "success") {
			color = green
		}

		fmt.Printf("  %s%-18s%s %-20s %-16s %s%s%s\n", color, action, reset, truncate(details, 18), ip, dim, createdAt, reset)
	}
}

func showFailedLogins() {
	fmt.Println()
	db, err := openDB()
	if err != nil {
		printColored(red, "  ❌ Cannot read database")
		return
	}
	defer db.Close()

	rows, err := db.Query("SELECT COALESCE(details,''), COALESCE(ip_address,''), created_at FROM audit_log WHERE action = 'login_failed' ORDER BY created_at DESC LIMIT 20")
	if err != nil {
		printColored(dim, "  No failed login attempts")
		return
	}
	defer rows.Close()

	printColored(bold+white, "  🔒 Failed Login Attempts (last 20)")
	printColored(dim, "  ────────────────────────────────────────")

	count := 0
	for rows.Next() {
		var details, ip, createdAt string
		rows.Scan(&details, &ip, &createdAt)
		fmt.Printf("  %s✗%s %-25s from %s%-16s%s at %s%s%s\n", red, reset, details, yellow, ip, reset, dim, createdAt, reset)
		count++
	}
	if count == 0 {
		printColored(green, "  ✅ No failed login attempts")
	}
}

// ── Cobra command handlers (also used for non-interactive mode) ─────────────

func cmdStatus(cmd *cobra.Command, args []string) {
	fmt.Println()
	printColored(bold+white, "  📊 Service Status")
	printColored(dim, "  ────────────────────────────────────────")
	showServiceStatusColored(serviceName, "Portix Server")
	showServiceStatusColored("portix-panel-tunnel", "Panel Tunnel (#1)")
	showServiceStatusColored("portix-apps-tunnel", "Apps Tunnel (#2)")
	showServiceStatusColored("nginx", "Nginx")
	showServiceStatusColored("docker", "Docker")
	showServiceStatusColored("mysql", "MySQL/MariaDB")
	fmt.Println()
}

func cmdInfo(cmd *cobra.Command, args []string) {
	fmt.Println()
	printColored(bold+white, "  ℹ️  Portix Info")
	printColored(dim, "  ────────────────────────────────────────")
	fmt.Printf("  %-14s %s%s%s\n", dim+"Version:"+reset, bold, version, reset)
	fmt.Printf("  %-14s %s\n", dim+"Config:"+reset, "/etc/portix/config.json")
	fmt.Printf("  %-14s %s\n", dim+"Database:"+reset, dbPath)
	fmt.Printf("  %-14s %s\n", dim+"Logs:"+reset, "/var/log/portix/")

	db, err := openDB()
	if err != nil {
		fmt.Printf("  %-14s %sUnable to read config%s\n", dim+"Panel URL:"+reset, red, reset)
		fmt.Println()
		return
	}
	defer db.Close()

	var panelDomain string
	db.QueryRow("SELECT panel_domain FROM cloudflare_config WHERE id = 1").Scan(&panelDomain)
	if panelDomain != "" {
		fmt.Printf("  %-14s %s%shttps://%s%s\n", dim+"Panel URL:"+reset, bold, cyan, panelDomain, reset)
	} else {
		fmt.Printf("  %-14s %shttps://localhost:8443 (no tunnel)%s\n", dim+"Panel URL:"+reset, yellow, reset)
	}

	var username string
	db.QueryRow("SELECT username FROM users LIMIT 1").Scan(&username)
	if username != "" {
		fmt.Printf("  %-14s %s%s%s\n", dim+"Admin:"+reset, bold, username, reset)
	}
	fmt.Println()
}

func cmdPasswordReset(cmd *cobra.Command, args []string) {
	db, err := openDB()
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Database error: %v", err))
		return
	}
	defer db.Close()

	newPass := generatePassword()
	hash, err := bcrypt.GenerateFromPassword([]byte(newPass), bcrypt.DefaultCost)
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Error: %v", err))
		return
	}

	result, err := db.Exec("UPDATE users SET password_hash = ? WHERE id = (SELECT id FROM users LIMIT 1)", string(hash))
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Error: %v", err))
		return
	}

	rowsAffected, _ := result.RowsAffected()
	if rowsAffected == 0 {
		printColored(red, "  ❌ No admin user found. Run setup first.")
		return
	}

	var username string
	db.QueryRow("SELECT username FROM users LIMIT 1").Scan(&username)

	fmt.Println()
	printColored(green+bold, "  ✅ Password reset successful!")
	printColored(dim, "  ────────────────────────────────────────")
	fmt.Printf("  %sUsername:%s  %s%s%s\n", dim, reset, bold, username, reset)
	fmt.Printf("  %sPassword:%s  %s%s%s\n", dim, reset, bold+green, newPass, reset)
	printColored(dim, "  ────────────────────────────────────────")
	printColored(yellow, "  ⚠️  Save this password — it won't be shown again!")
	fmt.Println()
}

// cmdUserCreate creates an admin user — used by the installer for non-interactive setup.
// Usage: portix-cli user create --username admin --password secret
func cmdUserCreate(cmd *cobra.Command, args []string) {
	username, _ := cmd.Flags().GetString("username")
	password, _ := cmd.Flags().GetString("password")

	// If flags not provided, prompt interactively
	if username == "" {
		username = prompt("  Enter admin username: ")
	}
	if password == "" {
		password = readPasswordPrompt("  Enter admin password: ")
	}

	if len(username) < 3 {
		printColored(red, "  ❌ Username must be at least 3 characters")
		os.Exit(1)
	}
	if len(password) < 8 {
		printColored(red, "  ❌ Password must be at least 8 characters")
		os.Exit(1)
	}

	db, err := openDB()
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Database error: %v", err))
		os.Exit(1)
	}
	defer db.Close()

	// Check if user already exists
	var count int
	db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	if count > 0 {
		// Update existing admin user
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			printColored(red, fmt.Sprintf("  ❌ Error: %v", err))
			os.Exit(1)
		}
		_, err = db.Exec("UPDATE users SET username = ?, password_hash = ? WHERE id = (SELECT id FROM users LIMIT 1)", username, string(hash))
		if err != nil {
			printColored(red, fmt.Sprintf("  ❌ Failed to update user: %v", err))
			os.Exit(1)
		}
		printColored(green, "  ✅ Admin credentials updated")
	} else {
		// Create new user
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			printColored(red, fmt.Sprintf("  ❌ Error: %v", err))
			os.Exit(1)
		}
		_, err = db.Exec("INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, datetime('now'))", username, string(hash))
		if err != nil {
			printColored(red, fmt.Sprintf("  ❌ Failed to create user: %v", err))
			os.Exit(1)
		}
		printColored(green, fmt.Sprintf("  ✅ Admin user '%s' created", username))
	}

	// Mark setup complete
	db.Exec("INSERT OR REPLACE INTO settings (key, value) VALUES ('setup_complete', 'true')")
}

// cmdCredentialsReset interactively resets both username and password
func cmdCredentialsReset(cmd *cobra.Command, args []string) {
	fmt.Println()
	printColored(bold+white, "  🔑 Reset Admin Credentials")
	printColored(dim, "  ────────────────────────────────────────")

	db, err := openDB()
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Database error: %v", err))
		return
	}
	defer db.Close()

	// Show current username
	var currentUser string
	db.QueryRow("SELECT username FROM users LIMIT 1").Scan(&currentUser)
	if currentUser != "" {
		fmt.Printf("  %sCurrent admin:%s %s%s%s\n\n", dim, reset, bold, currentUser, reset)
	}

	// Get new username
	newUsername := prompt("  New username (min 3 chars): ")
	if len(newUsername) < 3 {
		printColored(red, "  ❌ Username must be at least 3 characters")
		return
	}

	// Get new password
	newPassword := readPasswordPrompt("  New password (min 8 chars): ")
	if len(newPassword) < 8 {
		printColored(red, "  ❌ Password must be at least 8 characters")
		return
	}

	// Confirm password
	confirmPass := readPasswordPrompt("  Confirm password: ")
	if newPassword != confirmPass {
		printColored(red, "  ❌ Passwords do not match")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Error: %v", err))
		return
	}

	var count int
	db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)

	if count > 0 {
		_, err = db.Exec("UPDATE users SET username = ?, password_hash = ? WHERE id = (SELECT id FROM users LIMIT 1)", newUsername, string(hash))
	} else {
		_, err = db.Exec("INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, datetime('now'))", newUsername, string(hash))
		db.Exec("INSERT OR REPLACE INTO settings (key, value) VALUES ('setup_complete', 'true')")
	}
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Failed: %v", err))
		return
	}

	fmt.Println()
	printColored(green+bold, "  ✅ Credentials updated successfully!")
	printColored(dim, "  ────────────────────────────────────────")
	fmt.Printf("  %sUsername:%s  %s%s%s\n", dim, reset, bold, newUsername, reset)
	fmt.Printf("  %sPassword:%s  %s(as entered)%s\n", dim, reset, dim, reset)
	printColored(dim, "  ────────────────────────────────────────")
	fmt.Println()
}

// readPasswordPrompt reads a password from the terminal with echo disabled
func readPasswordPrompt(promptText string) string {
	fmt.Print(promptText)
	bytePw, err := term.ReadPassword(int(syscall.Stdin))
	fmt.Println() // newline after hidden input
	if err != nil {
		// Fallback to regular input if terminal tricks fail
		fmt.Print(promptText)
		input, _ := reader.ReadString('\n')
		return strings.TrimSpace(input)
	}
	return strings.TrimSpace(string(bytePw))
}

func cmdPasswordShow(cmd *cobra.Command, args []string) {
	db, err := openDB()
	if err != nil {
		printColored(red, fmt.Sprintf("  ❌ Database error: %v", err))
		return
	}
	defer db.Close()

	var username string
	db.QueryRow("SELECT username FROM users LIMIT 1").Scan(&username)
	if username == "" {
		printColored(red, "  ❌ No admin user found")
		return
	}
	fmt.Println()
	fmt.Printf("  %sAdmin username:%s  %s%s%s\n", dim, reset, bold, username, reset)
	printColored(dim, "  Use 'portix password reset' to reset password")
	fmt.Println()
}

func cmdTunnelStatus(cmd *cobra.Command, args []string) {
	fmt.Println()
	printColored(bold+white, "  🔗 Tunnel Status")
	printColored(dim, "  ────────────────────────────────────────")
	showServiceStatusColored("portix-panel-tunnel", "Panel Tunnel (#1)")
	showServiceStatusColored("portix-apps-tunnel", "Apps Tunnel (#2)")
	fmt.Println()
}

func cmdTunnelRestart(cmd *cobra.Command, args []string) {
	fmt.Println()
	spinAction("Restarting Panel Tunnel", func() error { return exec.Command("systemctl", "restart", "portix-panel-tunnel").Run() })
	spinAction("Restarting Apps Tunnel", func() error { return exec.Command("systemctl", "restart", "portix-apps-tunnel").Run() })
	time.Sleep(2 * time.Second)
	cmdTunnelStatus(nil, nil)
}

func cmdLogs(cmd *cobra.Command, args []string) {
	fmt.Println()
	printColored(bold+white, "  📋 Recent Portix Logs")
	printColored(dim, "  ────────────────────────────────────────")
	out, _ := exec.Command("journalctl", "-u", serviceName, "--no-pager", "-n", "50").CombinedOutput()
	fmt.Println(string(out))
}

// ── UI Helpers ──────────────────────────────────────────────────────────────

func printBanner() {
	fmt.Print(bold + cyan)
	fmt.Println("  ╔═══════════════════════════════════════════════╗")
	fmt.Printf("  ║         🚀  P O R T I X  CLI  v%-5s         ║\n", version)
	fmt.Println("  ║       Server Control Panel by Hashir          ║")
	fmt.Print(reset + dim + cyan)
	fmt.Println("  ║   github.com/muhammedhashirm009/portix        ║")
	fmt.Print(reset + bold + cyan)
	fmt.Println("  ╚═══════════════════════════════════════════════╝")
	fmt.Print(reset)
}

func printHeader(title string) {
	w := 47
	pad := (w - len(title) - 2) / 2
	if pad < 1 {
		pad = 1
	}
	fmt.Println()
	fmt.Printf("  %s%s╔%s╗%s\n", bold, cyan, strings.Repeat("═", w), reset)
	fmt.Printf("  %s%s║%s%s%s%s║%s\n", bold, cyan, reset, strings.Repeat(" ", pad), bold+white+title+reset, strings.Repeat(" ", w-pad-len(title)), bold+cyan+reset)
	fmt.Printf("  %s%s╚%s╝%s\n", bold, cyan, strings.Repeat("═", w), reset)
}

func menuItem(key, icon, label, desc string) {
	fmt.Printf("    %s%s%s  %s %-18s %s%s%s\n", cyan+bold, key, reset, icon, bold+label+reset, dim, desc, reset)
}

func statusDot(active bool) string {
	if active {
		return green + "●" + reset
	}
	return red + "●" + reset
}

func showServiceStatusColored(name, label string) {
	out, err := exec.Command("systemctl", "is-active", name).Output()
	status := strings.TrimSpace(string(out))
	if err != nil {
		status = "inactive"
	}

	icon := red + "⏹ " + reset
	statusColor := red
	if status == "active" {
		icon = green + "▶ " + reset
		statusColor = green
	}
	fmt.Printf("  %s %-25s %s%s%s\n", icon, label, statusColor, status, reset)
}

func isServiceActive(name string) bool {
	out, _ := exec.Command("systemctl", "is-active", name).Output()
	return strings.TrimSpace(string(out)) == "active"
}

func clearScreen() {
	fmt.Print("\033[2J\033[H")
}

func prompt(prefix string) string {
	fmt.Print(prefix)
	input, _ := reader.ReadString('\n')
	return strings.TrimSpace(input)
}

func confirm(question string) bool {
	fmt.Printf("\n  %s%s%s %s[y/N]%s: ", yellow, question, reset, dim, reset)
	input, _ := reader.ReadString('\n')
	input = strings.ToLower(strings.TrimSpace(input))
	return input == "y" || input == "yes"
}

func pause() {
	fmt.Printf("\n  %sPress Enter to continue...%s", dim, reset)
	reader.ReadString('\n')
}

func printColored(color, text string) {
	fmt.Printf("%s%s%s\n", color, text, reset)
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-1] + "…"
}

func spinAction(label string, action func() error) {
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	done := make(chan error, 1)

	go func() {
		done <- action()
	}()

	i := 0
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-done:
			if err != nil {
				fmt.Printf("\r  %s✗%s %-40s %sfailed%s\n", red, reset, label, red, reset)
			} else {
				fmt.Printf("\r  %s✓%s %-40s %sdone%s\n", green, reset, label, green, reset)
			}
			return
		case <-ticker.C:
			fmt.Printf("\r  %s%s%s %s%s", cyan, frames[i%len(frames)], reset, label, strings.Repeat(" ", 10))
			i++
		}
	}
}

// capitalizeFirst returns s with the first letter uppercased.
func capitalizeFirst(s string) string {
	if s == "" {
		return s
	}
	runes := []rune(s)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func serviceControl(action string) {
	fmt.Printf("\n%s %s...\n", capitalizeFirst(action)+"ing", serviceName)
	cmd := exec.Command("systemctl", action, serviceName)
	if err := cmd.Run(); err != nil {
		printColored(red, fmt.Sprintf("  ❌ Failed to %s: %v", action, err))
		return
	}
	printColored(green, fmt.Sprintf("  ✅ %s %s successful", serviceName, action))
}

func openDB() (*sql.DB, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.Exec("PRAGMA journal_mode=WAL")
	db.Exec("PRAGMA busy_timeout=5000")
	db.Exec("PRAGMA foreign_keys=ON")
	return db, nil
}

func generatePassword() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		log.Fatal("Failed to generate random password")
	}
	return hex.EncodeToString(b)[:16]
}

// unused but kept for compatibility
var _ = strconv.Atoi
