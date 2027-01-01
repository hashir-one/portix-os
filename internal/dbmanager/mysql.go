package dbmanager

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"

	"github.com/Muhammedhashirm009/portix/internal/validate"
)

// Manager provides MySQL/MariaDB management via CLI
type Manager struct {
	// Socket-auth mode: mysql runs as root via sudo, no password needed
	sudoUser string
}

// NewManager creates a new database manager
func NewManager() *Manager {
	return &Manager{sudoUser: "root"}
}

// Database represents a MySQL database
type Database struct {
	Name   string `json:"name"`
	Size   int64  `json:"size_bytes"`
	Tables int    `json:"tables"`
}

// DBGrant describes privileges granted to a MariaDB/MySQL user on one database (or "*").
type DBGrant struct {
	Database   string   `json:"database"`
	Privileges []string `json:"privileges"`
	Raw        string   `json:"raw"`
}

// DBUser represents a MySQL user and its current database grants.
type DBUser struct {
	User   string    `json:"user"`
	Host   string    `json:"host"`
	Grants []DBGrant `json:"grants"`
}

// UpdateUserRequest configures permission, password, or host updates for an existing MariaDB/MySQL user.
type UpdateUserRequest struct {
	User        string   `json:"user"`
	Host        string   `json:"host"`
	NewHost     string   `json:"new_host"`
	KeepOldHost bool     `json:"keep_old_host"`
	Password    string   `json:"password"`
	Database    string   `json:"database"`
	Privileges  []string `json:"privileges"`
	Revoke      bool     `json:"revoke"`
}

var allowedPrivileges = map[string]bool{
	"ALL PRIVILEGES": true,
	"SELECT":         true,
	"INSERT":         true,
	"UPDATE":         true,
	"DELETE":         true,
	"CREATE":         true,
	"ALTER":          true,
	"DROP":           true,
	"INDEX":          true,
	"REFERENCES":     true,
	"CREATE VIEW":    true,
	"SHOW VIEW":      true,
	"EXECUTE":        true,
	"TRIGGER":        true,
	"LOCK TABLES":    true,
}

// mysqlExec runs a mariadb/mysql command as root (socket auth), keeping stderr separate from stdout.
func (m *Manager) mysqlExec(query string) (string, error) {
	bin := "mariadb"
	if _, err := exec.LookPath("mariadb"); err != nil {
		bin = "mysql"
	}
	args := []string{
		"--user=root",
		"--execute=" + query,
		"--batch",
		"--skip-column-names",
	}
	var stderr bytes.Buffer
	cmd := exec.Command(bin, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// Try with sudo if direct root fails
		var stderr2 bytes.Buffer
		cmd2 := exec.Command("sudo", append([]string{bin}, args...)...)
		cmd2.Stderr = &stderr2
		out2, err2 := cmd2.Output()
		if err2 != nil {
			msg := strings.TrimSpace(stderr2.String())
			if msg == "" {
				msg = strings.TrimSpace(stderr.String())
			}
			if msg == "" {
				msg = err2.Error()
			}
			return string(out2), fmt.Errorf("mysql error: %s", msg)
		}
		return strings.TrimSpace(string(out2)), nil
	}
	return strings.TrimSpace(string(out)), nil
}

// IsAvailable checks if MySQL/MariaDB CLI is accessible
func (m *Manager) IsAvailable() bool {
	_, err := m.mysqlExec("SELECT 1")
	return err == nil
}

// ListDatabases returns all non-system databases
func (m *Manager) ListDatabases() ([]Database, error) {
	out, err := m.mysqlExec("SHOW DATABASES")
	if err != nil {
		return nil, err
	}

	systemDBs := map[string]bool{
		"information_schema": true,
		"performance_schema": true,
		"sys":                true,
		"mysql":              true,
	}

	var dbs []Database
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name == "" || systemDBs[name] {
			continue
		}
		db := Database{Name: name}

		// Get size
		sizeQuery := fmt.Sprintf(
			"SELECT COALESCE(SUM(data_length + index_length), 0) FROM information_schema.tables WHERE table_schema = '%s'",
			sanitize(name),
		)
		sizeOut, err := m.mysqlExec(sizeQuery)
		if err == nil {
			fmt.Sscanf(strings.TrimSpace(sizeOut), "%d", &db.Size)
		}

		// Get table count
		tableQuery := fmt.Sprintf(
			"SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = '%s'",
			sanitize(name),
		)
		tableOut, err := m.mysqlExec(tableQuery)
		if err == nil {
			fmt.Sscanf(strings.TrimSpace(tableOut), "%d", &db.Tables)
		}

		dbs = append(dbs, db)
	}
	return dbs, nil
}

// CreateDatabase creates a new database
func (m *Manager) CreateDatabase(name string) error {
	if err := validate.DBName(name); err != nil {
		return fmt.Errorf("invalid database name: %w", err)
	}
	if !isValidName(name) {
		return fmt.Errorf("invalid database name: must be alphanumeric with underscores/hyphens only")
	}
	_, err := m.mysqlExec(fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", name))
	return err
}

// DropDatabase drops a database
func (m *Manager) DropDatabase(name string) error {
	if err := validate.DBName(name); err != nil {
		return fmt.Errorf("invalid database name: %w", err)
	}
	if !isValidName(name) {
		return fmt.Errorf("invalid database name")
	}
	_, err := m.mysqlExec(fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", name))
	return err
}

// GetTables returns the tables in a database
func (m *Manager) GetTables(dbName string) ([]string, error) {
	if !isValidName(dbName) {
		return nil, fmt.Errorf("invalid database name")
	}
	out, err := m.mysqlExec(fmt.Sprintf("SHOW TABLES IN `%s`", dbName))
	if err != nil {
		return nil, err
	}
	var tables []string
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		if t != "" {
			tables = append(tables, t)
		}
	}
	return tables, nil
}

// ListUsers returns all non-system MySQL users
func (m *Manager) ListUsers() ([]DBUser, error) {
	out, err := m.mysqlExec("SELECT User, Host FROM mysql.user ORDER BY User, Host")
	if err != nil {
		return nil, err
	}
	systemUsers := map[string]bool{
		"root": true, "mysql.sys": true, "mysql.session": true,
		"mysql.infoschema": true, "debian-sys-maint": true,
	}
	var users []DBUser
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		user, host := parts[0], parts[1]
		if systemUsers[user] {
			continue
		}
		users = append(users, DBUser{User: user, Host: host})
	}
	for i := range users {
		if grants, gErr := m.ListUserGrants(users[i].User, users[i].Host); gErr == nil {
			users[i].Grants = grants
		}
		if users[i].Grants == nil {
			users[i].Grants = []DBGrant{}
		}
	}
	return users, nil
}

// ListUserGrants returns non-USAGE grants for a MySQL/MariaDB user@host.
func (m *Manager) ListUserGrants(user, host string) ([]DBGrant, error) {
	if host == "" {
		host = "localhost"
	}
	if !isValidName(user) {
		return nil, fmt.Errorf("invalid username")
	}
	if !isValidHost(host) {
		return nil, fmt.Errorf("invalid host")
	}
	out, err := m.mysqlExec(fmt.Sprintf("SHOW GRANTS FOR '%s'@'%s'", sanitize(user), sanitize(host)))
	if err != nil {
		return nil, err
	}
	var grants []DBGrant
	for _, line := range strings.Split(out, "\n") {
		if g, ok := parseGrantLine(line); ok {
			grants = append(grants, g)
		}
	}
	if grants == nil {
		grants = []DBGrant{}
	}
	return grants, nil
}

func parseGrantLine(line string) (DBGrant, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(strings.ToUpper(trimmed), "GRANT ") {
		return DBGrant{}, false
	}
	body := trimmed[6:]
	onIdx := strings.Index(strings.ToUpper(body), " ON ")
	if onIdx < 0 {
		return DBGrant{}, false
	}
	privStr := strings.TrimSpace(body[:onIdx])
	if strings.EqualFold(privStr, "USAGE") {
		return DBGrant{}, false
	}
	rest := body[onIdx+4:]
	toIdx := strings.Index(strings.ToUpper(rest), " TO ")
	if toIdx < 0 {
		return DBGrant{}, false
	}
	scope := strings.TrimSpace(rest[:toIdx])
	scope = strings.TrimSuffix(scope, ".*")
	scope = strings.Trim(scope, "`")
	scope = strings.ReplaceAll(scope, `\-`, "-")
	scope = strings.ReplaceAll(scope, `\_`, "_")

	var privs []string
	for _, p := range strings.Split(privStr, ",") {
		p = strings.TrimSpace(strings.ToUpper(p))
		if p != "" {
			privs = append(privs, p)
		}
	}
	return DBGrant{Database: scope, Privileges: privs, Raw: trimmed}, true
}

func normalizePrivileges(privs []string) ([]string, error) {
	if len(privs) == 0 {
		return []string{"ALL PRIVILEGES"}, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, raw := range privs {
		p := strings.ToUpper(strings.TrimSpace(raw))
		if p == "" {
			continue
		}
		if p == "ALL" {
			p = "ALL PRIVILEGES"
		}
		if !allowedPrivileges[p] {
			return nil, fmt.Errorf("unsupported privilege: %s", raw)
		}
		if p == "ALL PRIVILEGES" {
			return []string{"ALL PRIVILEGES"}, nil
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{"ALL PRIVILEGES"}, nil
	}
	return out, nil
}

func formatGrantScope(database string) (string, error) {
	db := strings.TrimSpace(database)
	if db == "*" {
		return "*.*", nil
	}
	if !isValidName(db) {
		return "", fmt.Errorf("invalid database name")
	}
	return fmt.Sprintf("`%s`.*", sanitize(db)), nil
}

// CreateUser creates a MySQL user and optionally grants access to a database
func (m *Manager) CreateUser(user, password, host, database string) error {
	return m.CreateUserWithPrivileges(user, password, host, database, nil)
}

// CreateUserWithPrivileges creates a MySQL user and optionally grants specified privileges on a database.
func (m *Manager) CreateUserWithPrivileges(user, password, host, database string, privs []string) error {
	if host == "" {
		host = "localhost"
	}
	if err := validate.DBName(user); err != nil {
		return fmt.Errorf("invalid username: %w", err)
	}
	if !isValidName(user) {
		return fmt.Errorf("invalid username")
	}
	if !isValidHost(host) {
		return fmt.Errorf("invalid host pattern (use localhost, %%, IP, CIDR/wildcard like 172.17.%%, or hostname)")
	}

	createSQL := fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY '%s'",
		sanitize(user), sanitize(host), sanitize(password))
	if _, err := m.mysqlExec(createSQL); err != nil {
		return err
	}

	if database != "" {
		scope, err := formatGrantScope(database)
		if err != nil {
			return err
		}
		normPrivs, err := normalizePrivileges(privs)
		if err != nil {
			return err
		}
		grantSQL := fmt.Sprintf("GRANT %s ON %s TO '%s'@'%s'; FLUSH PRIVILEGES",
			strings.Join(normPrivs, ", "), scope, sanitize(user), sanitize(host))
		if _, err := m.mysqlExec(grantSQL); err != nil {
			return err
		}
	} else {
		_, _ = m.mysqlExec("FLUSH PRIVILEGES")
	}
	return nil
}

// UpdateUser updates an existing MariaDB/MySQL user's privileges, password, and/or host (rename or clone).
func (m *Manager) UpdateUser(req UpdateUserRequest) (string, error) {
	host := strings.TrimSpace(req.Host)
	if host == "" {
		host = "localhost"
	}
	if !isValidName(req.User) {
		return "", fmt.Errorf("invalid username")
	}
	if !isValidHost(host) {
		return "", fmt.Errorf("invalid current host")
	}
	targetHost := host
	newHost := strings.TrimSpace(req.NewHost)
	cloned := false
	if newHost != "" && newHost != host {
		if !isValidHost(newHost) {
			return "", fmt.Errorf("invalid new host pattern")
		}
		if req.KeepOldHost {
			cloned = true
			if req.Password != "" {
				sql := fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY '%s'",
					sanitize(req.User), sanitize(newHost), sanitize(req.Password))
				if _, err := m.mysqlExec(sql); err != nil {
					return "", err
				}
			} else {
				hashOut, err := m.mysqlExec(fmt.Sprintf(
					"SELECT COALESCE(Password, '') FROM mysql.user WHERE User = '%s' AND Host = '%s' LIMIT 1",
					sanitize(req.User), sanitize(host),
				))
				hash := strings.TrimSpace(hashOut)
				if err != nil || !strings.HasPrefix(hash, "*") {
					return "", fmt.Errorf("enter a password to copy this user to a new host (%s)", newHost)
				}
				sql := fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY PASSWORD '%s'",
					sanitize(req.User), sanitize(newHost), sanitize(hash))
				if _, err := m.mysqlExec(sql); err != nil {
					return "", err
				}
			}
			// Copy existing grants when cloning without specifying a single override database.
			if req.Database == "" {
				if existing, gErr := m.ListUserGrants(req.User, host); gErr == nil {
					for _, g := range existing {
						if scope, sErr := formatGrantScope(g.Database); sErr == nil && len(g.Privileges) > 0 {
							_, _ = m.mysqlExec(fmt.Sprintf("GRANT %s ON %s TO '%s'@'%s'",
								strings.Join(g.Privileges, ", "), scope, sanitize(req.User), sanitize(newHost)))
						}
					}
				}
			}
		} else {
			sql := fmt.Sprintf("RENAME USER '%s'@'%s' TO '%s'@'%s'",
				sanitize(req.User), sanitize(host), sanitize(req.User), sanitize(newHost))
			if _, err := m.mysqlExec(sql); err != nil {
				return "", err
			}
		}
		targetHost = newHost
	}

	if req.Password != "" && !cloned {
		sql := fmt.Sprintf("ALTER USER '%s'@'%s' IDENTIFIED BY '%s'",
			sanitize(req.User), sanitize(targetHost), sanitize(req.Password))
		if _, err := m.mysqlExec(sql); err != nil {
			return targetHost, err
		}
	}

	if req.Database != "" {
		scope, err := formatGrantScope(req.Database)
		if err != nil {
			return targetHost, err
		}
		existing, _ := m.ListUserGrants(req.User, targetHost)
		hasDBGrant := false
		for _, g := range existing {
			if strings.EqualFold(g.Database, strings.TrimSpace(req.Database)) {
				hasDBGrant = true
				break
			}
		}
		if req.Revoke {
			if hasDBGrant {
				if _, err := m.mysqlExec(fmt.Sprintf("REVOKE ALL PRIVILEGES ON %s FROM '%s'@'%s'",
					scope, sanitize(req.User), sanitize(targetHost))); err != nil {
					return targetHost, err
				}
			}
		} else {
			normPrivs, err := normalizePrivileges(req.Privileges)
			if err != nil {
				return targetHost, err
			}
			// Revoke prior database-level grant first so downgrading (e.g. ALL -> SELECT) actually takes effect.
			if hasDBGrant {
				_, _ = m.mysqlExec(fmt.Sprintf("REVOKE ALL PRIVILEGES ON %s FROM '%s'@'%s'",
					scope, sanitize(req.User), sanitize(targetHost)))
			}
			if _, err := m.mysqlExec(fmt.Sprintf("GRANT %s ON %s TO '%s'@'%s'",
				strings.Join(normPrivs, ", "), scope, sanitize(req.User), sanitize(targetHost))); err != nil {
				return targetHost, err
			}
		}
	}

	_, _ = m.mysqlExec("FLUSH PRIVILEGES")
	return targetHost, nil
}

// DropUser drops a MySQL user
func (m *Manager) DropUser(user, host string) error {
	if host == "" {
		host = "localhost"
	}
	if err := validate.DBName(user); err != nil {
		return fmt.Errorf("invalid username: %w", err)
	}
	_, err := m.mysqlExec(fmt.Sprintf("DROP USER IF EXISTS '%s'@'%s'; FLUSH PRIVILEGES",
		sanitize(user), sanitize(host)))
	return err
}

// sanitize removes single quotes to prevent SQL injection in CLI args
func sanitize(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\") // Escape backslashes first
	s = strings.ReplaceAll(s, "'", "''")
	return s
}

// isValidHost validates MariaDB/MySQL host patterns (localhost, %, IP, CIDR/wildcard, or DNS hostname).
func isValidHost(h string) bool {
	if h == "" || len(h) > 255 {
		return false
	}
	for _, c := range h {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '%' || c == '-' || c == '/') {
			return false
		}
	}
	return true
}

// isValidName validates identifiers to prevent injection
func isValidName(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
