package dbmanager

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var validSQLiteNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)

// SQLiteManager manages embedded pure-Go SQLite databases inside <dataDir>/dbs/.
type SQLiteManager struct {
	dir string
}

// SQLiteTableInfo describes a table and its columns.
type SQLiteTableInfo struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
}

// SQLiteQueryResult holds capped SQL query results.
type SQLiteQueryResult struct {
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowsAffected int64    `json:"rows_affected,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
}

func NewSQLiteManager(dataDir string) *SQLiteManager {
	dir := filepath.Join(dataDir, "dbs")
	_ = os.MkdirAll(dir, 0700)
	return &SQLiteManager{dir: dir}
}

func (m *SQLiteManager) dbPath(name string) (string, error) {
	if !validSQLiteNameRe.MatchString(name) {
		return "", fmt.Errorf("invalid database name %q (use letters, numbers, _, -)", name)
	}
	return filepath.Join(m.dir, name+".db"), nil
}

func (m *SQLiteManager) open(name string) (*sql.DB, error) {
	p, err := m.dbPath(name)
	if err != nil {
		return nil, err
	}
	return sql.Open("sqlite", p+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
}

func (m *SQLiteManager) ListDatabases() ([]Database, error) {
	_ = os.MkdirAll(m.dir, 0700)
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return nil, err
	}
	var out []Database
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".db")
		info, _ := e.Info()
		var size int64
		if info != nil {
			size = info.Size()
		}
		tables, _ := m.GetTables(name)
		out = append(out, Database{
			Name:   name,
			Size:   size,
			Tables: len(tables),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *SQLiteManager) CreateDatabase(name string) error {
	p, err := m.dbPath(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err == nil {
		return fmt.Errorf("database %q already exists", name)
	}
	db, err := m.open(name)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("PRAGMA user_version = 1;")
	return err
}

func (m *SQLiteManager) DropDatabase(name string) error {
	p, err := m.dbPath(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return fmt.Errorf("database %q not found", name)
	}
	_ = os.Remove(p + "-wal")
	_ = os.Remove(p + "-shm")
	return os.Remove(p)
}

func (m *SQLiteManager) GetTables(name string) ([]string, error) {
	db, err := m.open(name)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			tables = append(tables, t)
		}
	}
	return tables, nil
}

// RunQuery executes a single SQL statement with a 5s timeout and 200-row result cap.
func (m *SQLiteManager) RunQuery(name, query string) (*SQLiteQueryResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("query cannot be empty")
	}
	db, err := m.open(name)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	upper := strings.ToUpper(q)
	if strings.HasPrefix(upper, "SELECT") || strings.HasPrefix(upper, "PRAGMA") || strings.HasPrefix(upper, "WITH") || strings.HasPrefix(upper, "EXPLAIN") {
		rows, err := db.QueryContext(ctx, q)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		res := &SQLiteQueryResult{Columns: cols}
		const maxRows = 200
		for rows.Next() {
			if len(res.Rows) >= maxRows {
				res.Truncated = true
				break
			}
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return nil, err
			}
			for i, v := range vals {
				if b, ok := v.([]byte); ok {
					vals[i] = string(b)
				}
			}
			res.Rows = append(res.Rows, vals)
		}
		return res, rows.Err()
	}

	execRes, err := db.ExecContext(ctx, q)
	if err != nil {
		return nil, err
	}
	affected, _ := execRes.RowsAffected()
	return &SQLiteQueryResult{RowsAffected: affected}, nil
}
