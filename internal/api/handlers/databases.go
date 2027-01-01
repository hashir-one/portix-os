package handlers

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/config"
	"github.com/Muhammedhashirm009/portix/internal/database"
	"github.com/Muhammedhashirm009/portix/internal/dbmanager"
	"github.com/Muhammedhashirm009/portix/internal/tunnel"
	"github.com/Muhammedhashirm009/portix/internal/validate"
	"github.com/gin-gonic/gin"
)

// DatabaseHandler handles MySQL (Linux) or built-in SQLite (Android) database management API.
type DatabaseHandler struct {
	mgr       *dbmanager.Manager
	sqliteMgr *dbmanager.SQLiteManager
	tunnelMgr *tunnel.Manager
}

// NewDatabaseHandler creates a new DatabaseHandler
func NewDatabaseHandler(tunnelMgr *tunnel.Manager) *DatabaseHandler {
	cfg := config.Get()
	var sq *dbmanager.SQLiteManager
	if cfg.Mode == config.ModeAndroid {
		sq = dbmanager.NewSQLiteManager(cfg.DataDir)
	}
	return &DatabaseHandler{mgr: dbmanager.NewManager(), sqliteMgr: sq, tunnelMgr: tunnelMgr}
}

func (h *DatabaseHandler) useSQLite() bool {
	return h.sqliteMgr != nil && !h.mgr.IsAvailable()
}

// ListDatabases returns all user-created databases
func (h *DatabaseHandler) ListDatabases(c *gin.Context) {
	if h.useSQLite() {
		dbs, err := h.sqliteMgr.ListDatabases()
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "engine": "sqlite", "error": err.Error()})
			return
		}
		if dbs == nil {
			dbs = []dbmanager.Database{}
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "engine": "sqlite", "data": dbs})
		return
	}
	if !h.mgr.IsAvailable() {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": "MySQL/MariaDB is not available. Please ensure it is installed and running."})
		return
	}
	dbs, err := h.mgr.ListDatabases()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	if dbs == nil {
		dbs = []dbmanager.Database{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "engine": "mysql", "data": dbs})
}

// CreateDatabase creates a new database
func (h *DatabaseHandler) CreateDatabase(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Database name is required"})
		return
	}
	if h.useSQLite() {
		if err := h.sqliteMgr.CreateDatabase(req.Name); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "SQLite database created: " + req.Name})
		return
	}
	if err := h.mgr.CreateDatabase(req.Name); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Database created: " + req.Name})
}

// DropDatabase drops a database
func (h *DatabaseHandler) DropDatabase(c *gin.Context) {
	name := c.Param("name")
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Database name is required"})
		return
	}
	if h.useSQLite() {
		if err := h.sqliteMgr.DropDatabase(name); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "SQLite database dropped: " + name})
		return
	}
	if err := h.mgr.DropDatabase(name); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Database dropped: " + name})
}

// GetTables returns tables in a specific database
func (h *DatabaseHandler) GetTables(c *gin.Context) {
	name := c.Param("name")
	if h.useSQLite() {
		tables, err := h.sqliteMgr.GetTables(name)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
			return
		}
		if tables == nil {
			tables = []string{}
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": tables})
		return
	}
	tables, err := h.mgr.GetTables(name)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	if tables == nil {
		tables = []string{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": tables})
}

// RunSQLiteQuery runs a single SQL statement against a managed SQLite DB (5s timeout, 200-row cap).
func (h *DatabaseHandler) RunSQLiteQuery(c *gin.Context) {
	if !h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "SQLite query runner is only available in Android SQLite mode"})
		return
	}
	var req struct {
		Query string `json:"query"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Query == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "SQL query is required"})
		return
	}
	res, err := h.sqliteMgr.RunQuery(c.Param("name"), req.Query)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": res})
}

// ListUsers returns all non-system MySQL users
func (h *DatabaseHandler) ListUsers(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusOK, gin.H{"success": true, "engine": "sqlite", "data": []dbmanager.DBUser{}})
		return
	}
	if !h.mgr.IsAvailable() {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": "MySQL/MariaDB is not available"})
		return
	}
	users, err := h.mgr.ListUsers()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	if users == nil {
		users = []dbmanager.DBUser{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": users})
}

// CreateUser creates a MySQL user
func (h *DatabaseHandler) CreateUser(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Database users are not used in Android SQLite mode"})
		return
	}
	var req struct {
		User       string   `json:"user"`
		Password   string   `json:"password"`
		Host       string   `json:"host"`
		Database   string   `json:"database"`
		Privileges []string `json:"privileges"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.User == "" || req.Password == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Username and password are required"})
		return
	}
	if req.Host == "" {
		req.Host = "localhost"
	}
	if err := h.mgr.CreateUserWithPrivileges(req.User, req.Password, req.Host, req.Database, req.Privileges); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "User created: " + req.User + "@" + req.Host})
}

// GetUserGrants handles GET /api/databases/users/:user/grants?host=...
func (h *DatabaseHandler) GetUserGrants(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": []dbmanager.DBGrant{}})
		return
	}
	user := c.Param("user")
	host := c.DefaultQuery("host", "localhost")
	grants, err := h.mgr.ListUserGrants(user, host)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": grants})
}

// UpdateUser handles PUT /api/databases/users/:user (updates grants, password, and/or host).
func (h *DatabaseHandler) UpdateUser(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Database users are not used in Android SQLite mode"})
		return
	}
	user := c.Param("user")
	var req dbmanager.UpdateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid JSON payload"})
		return
	}
	req.User = user
	targetHost, err := h.mgr.UpdateUser(req)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	grants, _ := h.mgr.ListUserGrants(user, targetHost)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Updated " + user + "@" + targetHost,
		"data":    gin.H{"user": user, "host": targetHost, "grants": grants},
	})
}

const remoteDBTarget = "tcp://127.0.0.1:3306"

func buildRemoteDBSnippets(domain string) (proxyCmd, mysqlCmd string) {
	if domain == "" {
		return "", ""
	}
	proxyCmd = fmt.Sprintf("cloudflared access tcp --hostname %s --url 127.0.0.1:3307", domain)
	mysqlCmd = "mysql -h 127.0.0.1 -P 3307 -u <db_user> -p"
	return proxyCmd, mysqlCmd
}

func (h *DatabaseHandler) currentRemoteDBDomain() string {
	var domain string
	_ = database.DB().QueryRow(
		"SELECT domain FROM tunnel_ingress_rules WHERE target = ? LIMIT 1", remoteDBTarget,
	).Scan(&domain)
	return domain
}

// GetRemoteDBStatus handles GET /api/databases/remote.
func (h *DatabaseHandler) GetRemoteDBStatus(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"enabled": false, "available": false}})
		return
	}
	domain := h.currentRemoteDBDomain()
	proxyCmd, mysqlCmd := buildRemoteDBSnippets(domain)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"available": true,
			"enabled":   domain != "",
			"domain":    domain,
			"target":    remoteDBTarget,
			"proxy_cmd": proxyCmd,
			"mysql_cmd": mysqlCmd,
		},
	})
}

// UpdateRemoteDBTunnel handles PUT /api/databases/remote (binds a subdomain to tcp://127.0.0.1:3306 via Cloudflare Tunnel).
func (h *DatabaseHandler) UpdateRemoteDBTunnel(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Remote MySQL/MariaDB tunnel is only available in Linux/PortixOS mode"})
		return
	}
	var req struct {
		Enabled bool   `json:"enabled"`
		Domain  string `json:"domain"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid JSON payload"})
		return
	}
	if h.tunnelMgr == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "Tunnel manager not available — configure Cloudflare first"})
		return
	}
	currentDomain := h.currentRemoteDBDomain()
	if !req.Enabled {
		if currentDomain != "" {
			if err := h.tunnelMgr.RemoveIngressRule(currentDomain); err != nil {
				c.JSON(http.StatusOK, gin.H{"success": false, "error": "Failed to remove remote DB tunnel: " + err.Error()})
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "Remote DB domain disabled", "data": gin.H{"enabled": false, "domain": ""}})
		return
	}
	fqdn, err := EnforceDomainAvailability(nil, req.Domain, currentDomain, false)
	if err != nil {
		var dce *DomainCheckError
		if errors.As(err, &dce) {
			c.JSON(dce.StatusCode, gin.H{"success": false, "error": dce.Error(), "check": dce.Result})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	if err := h.tunnelMgr.AddRawIngressRule(fqdn, remoteDBTarget, "custom", 0); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": "Failed to wire TCP tunnel: " + err.Error()})
		return
	}
	if currentDomain != "" && !strings.EqualFold(currentDomain, fqdn) {
		_ = h.tunnelMgr.RemoveIngressRule(currentDomain)
	}
	proxyCmd, mysqlCmd := buildRemoteDBSnippets(fqdn)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Remote DB tunnel active on " + fqdn + " → " + remoteDBTarget,
		"data": gin.H{
			"enabled":   true,
			"domain":    fqdn,
			"target":    remoteDBTarget,
			"proxy_cmd": proxyCmd,
			"mysql_cmd": mysqlCmd,
		},
	})
}

// DropUser drops a MySQL user
func (h *DatabaseHandler) DropUser(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Database users are not used in Android SQLite mode"})
		return
	}
	user := c.Param("user")
	host := c.DefaultQuery("host", "localhost")
	if user == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Username is required"})
		return
	}
	if err := h.mgr.DropUser(user, host); err != nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "User dropped: " + user})
}

// GetStatus returns the status of MySQL/MariaDB (or SQLite on Android) and phpMyAdmin
func (h *DatabaseHandler) GetStatus(c *gin.Context) {
	if h.useSQLite() {
		dbs, _ := h.sqliteMgr.ListDatabases()
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"engine":               "sqlite",
				"sqlite_running":       true,
				"sqlite_count":         len(dbs),
				"mysql_running":        false,
				"mysql_port_open":      false,
				"phpmyadmin_installed": false,
			},
		})
		return
	}
	status := h.mgr.GetServiceStatus()

	// Check if phpMyAdmin already has a tunnel ingress rule
	if status.PhpMyAdminInstalled {
		var domain string
		database.DB().QueryRow(
			"SELECT domain FROM tunnel_ingress_rules WHERE app_type = 'custom' AND target LIKE '%:%' AND (domain LIKE '%pma%' OR domain LIKE '%phpmyadmin%') LIMIT 1",
		).Scan(&domain)
		if domain == "" {
			// Broader search: check for our phpmyadmin port in targets
			if status.PhpMyAdminPort > 0 {
				target := fmt.Sprintf("http://localhost:%d", status.PhpMyAdminPort)
				database.DB().QueryRow(
					"SELECT domain FROM tunnel_ingress_rules WHERE target = ? LIMIT 1", target,
				).Scan(&domain)
			}
		}
		status.PhpMyAdminTunneled = domain != ""
		status.PhpMyAdminDomain = domain
	}

	c.JSON(http.StatusOK, gin.H{"success": true, "data": status})
}

// SetupPhpMyAdminTunnel provisions phpMyAdmin access using the exact same flow as Sites:
//   1. EnsurePhpMyAdminServed → portmanager port + nginx in sites-enabled/
//   2. AddIngressRule(domain, port) → Cloudflare DNS + cloudflared YAML + restart
func (h *DatabaseHandler) SetupPhpMyAdminTunnel(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "phpMyAdmin is not available in Android SQLite mode"})
		return
	}
	var req struct {
		Domain string `json:"domain"` // e.g. pma.hxdev.in
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Domain == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "subdomain is required"})
		return
	}

	var currentDomain string
	_ = database.DB().QueryRow(
		"SELECT domain FROM tunnel_ingress_rules WHERE app_type = 'custom' AND (domain LIKE '%pma%' OR domain LIKE '%phpmyadmin%') LIMIT 1",
	).Scan(&currentDomain)
	fqdn, err := EnforceDomainAvailability(nil, req.Domain, currentDomain, false)
	if err != nil {
		var dce *DomainCheckError
		if errors.As(err, &dce) {
			c.JSON(dce.StatusCode, gin.H{"success": false, "error": dce.Error(), "check": dce.Result})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	req.Domain = fqdn

	log.Printf("[pma-tunnel] Step 1: EnsurePhpMyAdminServed (domain=%s)", req.Domain)
	result, err := dbmanager.EnsurePhpMyAdminServed()
	if err != nil {
		log.Printf("[pma-tunnel] Step 1 FAILED: %v", err)
		c.JSON(http.StatusOK, gin.H{"success": false, "error": "nginx setup failed: " + err.Error()})
		return
	}
	log.Printf("[pma-tunnel] Step 1 OK: port=%d created=%v", result.Port, result.Created)

	log.Printf("[pma-tunnel] Step 2: AddIngressRule (tunnelMgr nil=%v)", h.tunnelMgr == nil)
	if h.tunnelMgr == nil {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": "tunnel manager not available — ensure Cloudflare is configured first"})
		return
	}
	if err := h.tunnelMgr.AddIngressRule(req.Domain, result.Port, "custom", 0); err != nil {
		log.Printf("[pma-tunnel] Step 2 FAILED: %v", err)
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"error":   fmt.Sprintf("phpMyAdmin is serving on port %d but tunnel wiring failed: %s", result.Port, err.Error()),
		})
		return
	}
	log.Printf("[pma-tunnel] Step 2 OK: ingress rule added")


	action := "already running"
	if result.Created {
		action = "set up fresh"
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": fmt.Sprintf("✅ phpMyAdmin %s on port %d — now accessible at https://%s", action, result.Port, req.Domain),
		"data": gin.H{
			"port":   result.Port,
			"domain": req.Domain,
			"url":    "https://" + req.Domain,
		},
	})
}

func resolveMariaDBBinary(primary, fallback string) string {
	if p, err := exec.LookPath(primary); err == nil {
		return p
	}
	return fallback
}

// ExportDatabase streams a gzipped SQL dump of a MariaDB/MySQL database (GET /api/databases/:name/export).
func (h *DatabaseHandler) ExportDatabase(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "SQL export is only available in MariaDB/MySQL mode"})
		return
	}
	name := c.Param("name")
	if err := validate.DBName(name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	dbs, err := h.mgr.ListDatabases()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	found := false
	for _, db := range dbs {
		if db.Name == name {
			found = true
			break
		}
	}
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "Database not found"})
		return
	}

	dumpBin := resolveMariaDBBinary("mariadb-dump", "mysqldump")
	cmd := exec.Command(dumpBin, "--user=root", "--single-transaction", "--routines", "--triggers", "--quick", name)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": err.Error()})
		return
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": "Failed to start dump: " + err.Error()})
		return
	}

	br := bufio.NewReader(stdout)
	if _, err := br.Peek(1); err != nil && err != io.EOF {
		_ = cmd.Wait()
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "error": "Dump failed: " + strings.TrimSpace(stderr.String())})
		return
	}

	c.Header("Content-Type", "application/gzip")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.sql.gz"`, name))
	gz := gzip.NewWriter(c.Writer)
	_, copyErr := io.Copy(gz, br)
	_ = gz.Close()
	waitErr := cmd.Wait()
	if copyErr != nil || waitErr != nil {
		log.Printf("[db-export] %s error: copy=%v wait=%v stderr=%s", name, copyErr, waitErr, strings.TrimSpace(stderr.String()))
	}
}

// ImportDatabase imports an uploaded .sql or .sql.gz file into a MariaDB/MySQL database (POST /api/databases/:name/import).
func (h *DatabaseHandler) ImportDatabase(c *gin.Context) {
	if h.useSQLite() {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "SQL import is only available in MariaDB/MySQL mode"})
		return
	}
	name := c.Param("name")
	if err := validate.DBName(name); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": err.Error()})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 100*1024*1024)
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "SQL file is required: " + err.Error()})
		return
	}
	defer file.Close()

	br := bufio.NewReader(file)
	magic, _ := br.Peek(2)
	var in io.Reader = br
	isGzip := (len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b) || strings.HasSuffix(strings.ToLower(header.Filename), ".gz")
	if isGzip {
		gz, err := gzip.NewReader(br)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "Invalid gzip archive: " + err.Error()})
			return
		}
		defer gz.Close()
		in = gz
	}

	dbBin := resolveMariaDBBinary("mariadb", "mysql")
	cmd := exec.Command(dbBin, "--user=root", name)
	cmd.Stdin = io.LimitReader(in, 250*1024*1024)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "SQL import failed: " + msg})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Imported " + header.Filename + " into " + name})
}



