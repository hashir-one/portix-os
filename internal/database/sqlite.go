package database

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

var db *sql.DB

// Init opens the SQLite database and creates tables
func Init(dbPath string) error {
	// Ensure directory exists
	if err := os.MkdirAll(filepath.Dir(dbPath), 0700); err != nil {
		return fmt.Errorf("failed to create db directory: %w", err)
	}

	var err error
	db, err = sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}

	// Enable WAL mode and foreign keys
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		return err
	}
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		return err
	}

	return migrate()
}

// DB returns the global database connection
func DB() *sql.DB {
	return db
}

// Close closes the database connection
func Close() error {
	if db != nil {
		return db.Close()
	}
	return nil
}

// migrate creates all tables if they don't exist
func migrate() error {
	schema := `
	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT UNIQUE NOT NULL,
		password_hash TEXT NOT NULL,
		is_admin INTEGER DEFAULT 1,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		last_login DATETIME
	);

	CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS cloudflare_config (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		api_token TEXT NOT NULL DEFAULT '',
		account_id TEXT NOT NULL DEFAULT '',
		zone_id TEXT NOT NULL DEFAULT '',
		zone_name TEXT NOT NULL DEFAULT '',
		tunnel_panel_id TEXT DEFAULT '',
		tunnel_panel_name TEXT DEFAULT '',
		tunnel_apps_id TEXT DEFAULT '',
		tunnel_apps_name TEXT DEFAULT '',
		panel_domain TEXT DEFAULT '',
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS sites (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		domain TEXT UNIQUE NOT NULL,
		document_root TEXT NOT NULL,
		php_version TEXT DEFAULT '8.2',
		port INTEGER UNIQUE NOT NULL,
		nginx_config_path TEXT DEFAULT '',
		dns_record_id TEXT DEFAULT '',
		status TEXT DEFAULT 'active' CHECK(status IN ('active','stopped','error')),
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS docker_apps (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		container_id TEXT DEFAULT '',
		image TEXT NOT NULL,
		domain TEXT DEFAULT '',
		internal_port INTEGER DEFAULT 0,
		mapped_port INTEGER DEFAULT 0,
		dns_record_id TEXT DEFAULT '',
		status TEXT DEFAULT 'created' CHECK(status IN ('running','stopped','created','error')),
		env_vars TEXT DEFAULT '{}',
		volumes TEXT DEFAULT '[]',
		compose_file TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS ports (
		port INTEGER PRIMARY KEY,
		app_type TEXT NOT NULL CHECK(app_type IN ('site','docker','system','custom')),
		app_id INTEGER NOT NULL,
		allocated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS databases_managed (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL,
		db_type TEXT DEFAULT 'mysql' CHECK(db_type IN ('mysql','mariadb','postgres')),
		db_user TEXT NOT NULL,
		db_password_enc TEXT NOT NULL,
		site_id INTEGER DEFAULT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (site_id) REFERENCES sites(id) ON DELETE SET NULL
	);

	CREATE TABLE IF NOT EXISTS audit_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER,
		action TEXT NOT NULL,
		details TEXT DEFAULT '',
		ip_address TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL
	);

	CREATE TABLE IF NOT EXISTS tunnel_ingress_rules (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		domain TEXT UNIQUE NOT NULL,
		target TEXT NOT NULL,
		app_type TEXT NOT NULL CHECK(app_type IN ('site','docker','custom')),
		app_id INTEGER DEFAULT 0,
		enabled INTEGER DEFAULT 1,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	-- Insert default cloudflare config row if not exists
	INSERT OR IGNORE INTO cloudflare_config (id) VALUES (1);

	-- Insert setup_complete setting if not exists
	INSERT OR IGNORE INTO settings (key, value) VALUES ('setup_complete', 'false');

	CREATE INDEX IF NOT EXISTS idx_docker_apps_container_id ON docker_apps(container_id);
	CREATE INDEX IF NOT EXISTS idx_docker_apps_domain ON docker_apps(domain);
	CREATE INDEX IF NOT EXISTS idx_tunnel_ingress_domain ON tunnel_ingress_rules(domain);
	CREATE INDEX IF NOT EXISTS idx_tunnel_ingress_app_type ON tunnel_ingress_rules(app_type);
	CREATE INDEX IF NOT EXISTS idx_ports_app_type ON ports(app_type);
	CREATE INDEX IF NOT EXISTS idx_audit_log_created ON audit_log(created_at);

	CREATE TABLE IF NOT EXISTS tunnel_recovery_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tunnel_type TEXT NOT NULL,
		recovery_level INTEGER NOT NULL,
		reason TEXT,
		success BOOLEAN DEFAULT TRUE,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS deploy_apps (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL,
		source_type TEXT NOT NULL DEFAULT 'git',
		repo_url TEXT DEFAULT '',
		branch TEXT DEFAULT 'main',
		dockerfile_path TEXT DEFAULT 'Dockerfile',
		build_context TEXT DEFAULT '.',
		image_tag TEXT DEFAULT '',
		host_port INTEGER DEFAULT 0,
		internal_port INTEGER DEFAULT 0,
		tunnel_domain TEXT DEFAULT '',
		env_json TEXT DEFAULT '[]',
		build_args_json TEXT DEFAULT '[]',
		health_path TEXT DEFAULT '/',
		restart_policy TEXT DEFAULT 'unless-stopped',
		active_container_id TEXT DEFAULT '',
		status TEXT DEFAULT 'deploying',
		last_deploy_id TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS deploy_history (
		id TEXT PRIMARY KEY,
		app_name TEXT NOT NULL,
		trigger TEXT DEFAULT 'initial',
		ref TEXT DEFAULT '',
		status TEXT NOT NULL,
		step TEXT DEFAULT '',
		steps_json TEXT DEFAULT '{}',
		log TEXT DEFAULT '',
		error TEXT DEFAULT '',
		image_tag TEXT DEFAULT '',
		container_id TEXT DEFAULT '',
		port INTEGER DEFAULT 0,
		internal_port INTEGER DEFAULT 0,
		tunnel_domain TEXT DEFAULT '',
		tunnel_status TEXT DEFAULT '',
		started_at INTEGER NOT NULL,
		elapsed_sec INTEGER DEFAULT 0,
		complete INTEGER DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_deploy_history_app ON deploy_history(app_name, started_at DESC);

	CREATE TABLE IF NOT EXISTS cron_jobs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		job_type TEXT NOT NULL DEFAULT 'shell' CHECK(job_type IN ('shell','http_get','backup_db','backup_full','log_trim','drop_caches')),
		schedule TEXT NOT NULL,
		command TEXT DEFAULT '',
		enabled INTEGER DEFAULT 1,
		last_run DATETIME,
		last_status TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS cron_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		job_id INTEGER NOT NULL,
		status TEXT NOT NULL,
		output TEXT DEFAULT '',
		duration_ms INTEGER DEFAULT 0,
		ran_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (job_id) REFERENCES cron_jobs(id) ON DELETE CASCADE
	);

	CREATE INDEX IF NOT EXISTS idx_cron_history_job ON cron_history(job_id, ran_at DESC);

	CREATE TABLE IF NOT EXISTS firewall_rules (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		action TEXT NOT NULL DEFAULT 'ACCEPT' CHECK(action IN ('ACCEPT','DROP')),
		protocol TEXT NOT NULL DEFAULT 'tcp' CHECK(protocol IN ('tcp','udp')),
		port INTEGER NOT NULL,
		source TEXT DEFAULT '',
		iface TEXT DEFAULT '',
		comment TEXT DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS supervisor_apps (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL,
		preset TEXT DEFAULT 'custom',
		command TEXT NOT NULL,
		work_dir TEXT DEFAULT '/var/www',
		run_user TEXT DEFAULT 'root',
		autostart INTEGER DEFAULT 1,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS wan_config (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		mode TEXT NOT NULL DEFAULT 'wifi',
		apn TEXT DEFAULT '',
		auth_type TEXT DEFAULT 'none',
		username TEXT DEFAULT '',
		sim_slot INTEGER DEFAULT 1,
		prefer_ipv6 INTEGER DEFAULT 1,
		mtu INTEGER DEFAULT 0,
		roaming INTEGER DEFAULT 0,
		auto_reconnect INTEGER DEFAULT 1,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT OR IGNORE INTO wan_config (id) VALUES (1);
	`

	if _, err := db.Exec(schema); err != nil {
		return err
	}

	// Idempotent column migrations for enhanced site controls (Phase 2) & Direct IPv6 opt-in.
	siteCols := []string{
		"ALTER TABLE sites ADD COLUMN preset TEXT DEFAULT 'default'",
		"ALTER TABLE sites ADD COLUMN proxy_port INTEGER DEFAULT 0",
		"ALTER TABLE sites ADD COLUMN redirect_url TEXT DEFAULT ''",
		"ALTER TABLE sites ADD COLUMN redirect_code INTEGER DEFAULT 301",
		"ALTER TABLE deploy_apps ADD COLUMN volumes_json TEXT DEFAULT '[]'",
		"ALTER TABLE tunnel_ingress_rules ADD COLUMN ipv6_direct INTEGER DEFAULT 0",
		"ALTER TABLE tunnel_ingress_rules ADD COLUMN ipv6_last_ip TEXT DEFAULT ''",
	}
	for _, stmt := range siteCols {
		_, _ = db.Exec(stmt)
	}

	// Deduplicate docker_apps by name (keep newest row) before enforcing UNIQUE(name).
	_, _ = db.Exec(`
		DELETE FROM docker_apps
		WHERE id NOT IN (
			SELECT MAX(id) FROM docker_apps GROUP BY name
		)
	`)
	if _, err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS idx_docker_apps_name ON docker_apps(name)"); err != nil {
		return fmt.Errorf("failed to create unique index on docker_apps(name): %w", err)
	}
	return nil
}
