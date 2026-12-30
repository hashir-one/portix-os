package portmanager

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Muhammedhashirm009/portix/internal/database"
)

// Default port range for hosted apps
const (
	DefaultMinPort = 8080
	DefaultMaxPort = 9000
)

// PortManager handles port allocation for all app types (sites, docker, custom)
type PortManager struct {
	mu      sync.Mutex
	minPort int
	maxPort int
}

// PortInfo holds information about an allocated port
type PortInfo struct {
	Port        int       `json:"port"`
	AppType     string    `json:"app_type"`
	AppID       int       `json:"app_id"`
	AppName     string    `json:"app_name"`
	AllocatedAt time.Time `json:"allocated_at"`
}

var (
	instance *PortManager
	once     sync.Once
)

// Init creates the global port manager with the given range
func Init(minPort, maxPort int) *PortManager {
	once.Do(func() {
		if minPort <= 0 {
			minPort = DefaultMinPort
		}
		if maxPort <= 0 {
			maxPort = DefaultMaxPort
		}
		instance = &PortManager{
			minPort: minPort,
			maxPort: maxPort,
		}
	})
	return instance
}

// Get returns the global port manager (must call Init first)
func Get() *PortManager {
	if instance == nil {
		return Init(DefaultMinPort, DefaultMaxPort)
	}
	return instance
}

// Reserved system ports must never be handed out to hosted apps.
var reservedPorts = map[int]bool{
	22: true, 53: true, 80: true, 443: true,
	2375: true, 3306: true, 5555: true, 8080: true,
	8443: true, 20241: true, 20242: true,
}

// IsReservedPort reports whether port is reserved by Portix or core system services.
func IsReservedPort(port int) bool {
	return reservedPorts[port]
}

// CheckHostPortConflict verifies a manually selected host port is unprivileged,
// not reserved by system services, and not already assigned to another site or app.
func (pm *PortManager) CheckHostPortConflict(port int, excludeAppName string, checkListening bool) error {
	if port < 1024 || port > 65535 {
		return fmt.Errorf("host port %d must be between 1024 and 65535", port)
	}
	if reservedPorts[port] {
		return fmt.Errorf("host port %d is reserved by Portix/system services", port)
	}
	if db := database.DB(); db != nil {
		var siteName string
		if err := db.QueryRow("SELECT name FROM sites WHERE port = ?", port).Scan(&siteName); err == nil && siteName != "" {
			return fmt.Errorf("host port %d is already used by site %q", port, siteName)
		}
		var appName string
		if err := db.QueryRow("SELECT name FROM deploy_apps WHERE host_port = ? AND name != ?", port, excludeAppName).Scan(&appName); err == nil && appName != "" {
			return fmt.Errorf("host port %d is already assigned to app %q", port, appName)
		}
		var dName string
		if err := db.QueryRow("SELECT name FROM docker_apps WHERE mapped_port = ? AND name != ?", port, excludeAppName).Scan(&dName); err == nil && dName != "" {
			return fmt.Errorf("host port %d is already used by container %q", port, dName)
		}
		var pType string
		var pID int
		if err := db.QueryRow("SELECT app_type, app_id FROM ports WHERE port = ?", port).Scan(&pType, &pID); err == nil {
			if pType != "docker" || excludeAppName == "" {
				return fmt.Errorf("host port %d is already reserved (%s)", port, pType)
			}
			// Allow when this port belongs to the same managed docker app being updated/redeployed.
			var ownPort int
			if err2 := db.QueryRow("SELECT host_port FROM deploy_apps WHERE name = ?", excludeAppName).Scan(&ownPort); err2 != nil || ownPort != port {
				return fmt.Errorf("host port %d is already reserved (%s)", port, pType)
			}
		}
	}
	if checkListening && !isPortFree(port) {
		return fmt.Errorf("host port %d is already in use by another process", port)
	}
	return nil
}

// ReserveSpecific records a manually chosen port in the ports table if not already present.
func (pm *PortManager) ReserveSpecific(port int, appType string, appID int) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if database.DB() == nil {
		return nil
	}
	_, err := database.DB().Exec(
		"INSERT OR IGNORE INTO ports (port, app_type, app_id) VALUES (?, ?, ?)",
		port, appType, appID,
	)
	return err
}

// Allocate finds and reserves the next available port in the range
func (pm *PortManager) Allocate(appType string, appID int, appName string) (int, error) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	// Get all used ports from the database
	rows, err := database.DB().Query("SELECT port FROM ports ORDER BY port ASC")
	if err != nil {
		return 0, fmt.Errorf("failed to query ports: %w", err)
	}
	defer rows.Close()

	usedPorts := make(map[int]bool)
	for rows.Next() {
		var port int
		if err := rows.Scan(&port); err != nil {
			continue
		}
		usedPorts[port] = true
	}

	// Also account for host ports stored directly in deploy_apps or sites
	if r2, err2 := database.DB().Query("SELECT host_port FROM deploy_apps WHERE host_port > 0"); err2 == nil {
		for r2.Next() {
			var p int
			if r2.Scan(&p) == nil {
				usedPorts[p] = true
			}
		}
		r2.Close()
	}
	if r3, err3 := database.DB().Query("SELECT port FROM sites WHERE port > 0"); err3 == nil {
		for r3.Next() {
			var p int
			if r3.Scan(&p) == nil {
				usedPorts[p] = true
			}
		}
		r3.Close()
	}

	// Find next available port that is not in use by another process
	for port := pm.minPort; port <= pm.maxPort; port++ {
		if usedPorts[port] || reservedPorts[port] {
			continue
		}

		// Also check if the port is actually free on the system
		if !isPortFree(port) {
			continue
		}

		// Reserve this port in the database
		_, err := database.DB().Exec(
			"INSERT INTO ports (port, app_type, app_id) VALUES (?, ?, ?)",
			port, appType, appID,
		)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint") {
				// Race condition on this port, try next
				continue
			}
			return 0, fmt.Errorf("failed to reserve port %d (app_type=%q): %w", port, appType, err)
		}
		return port, nil
	}

	return 0, fmt.Errorf("no available ports in range %d-%d (%d ports in use)",
		pm.minPort, pm.maxPort, len(usedPorts))
}

// Release frees a previously allocated port
func (pm *PortManager) Release(port int) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	_, err := database.DB().Exec("DELETE FROM ports WHERE port = ?", port)
	return err
}

// UpdateAppID updates the app_id for a port (used after DB insert gives us the real ID)
func (pm *PortManager) UpdateAppID(port int, appID int) error {
	_, err := database.DB().Exec("UPDATE ports SET app_id = ? WHERE port = ?", appID, port)
	if err != nil {
		return fmt.Errorf("failed to update app_id for port %d: %w", port, err)
	}
	return nil
}

// GetAll returns all currently allocated ports with app info
func (pm *PortManager) GetAll() ([]PortInfo, error) {
	rows, err := database.DB().Query(`
		SELECT p.port, p.app_type, p.app_id, p.allocated_at,
			COALESCE(
				CASE p.app_type
					WHEN 'site' THEN (SELECT name FROM sites WHERE id = p.app_id)
					WHEN 'docker' THEN (SELECT name FROM docker_apps WHERE id = p.app_id)
					ELSE 'custom'
				END, 'unknown'
			) as app_name
		FROM ports p ORDER BY p.port ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ports []PortInfo
	for rows.Next() {
		var p PortInfo
		var allocatedAt string
		if err := rows.Scan(&p.Port, &p.AppType, &p.AppID, &allocatedAt, &p.AppName); err != nil {
			continue
		}
		parsedTime, err := time.Parse("2006-01-02 15:04:05", allocatedAt)
		if err != nil {
			p.AllocatedAt = time.Time{}
		} else {
			p.AllocatedAt = parsedTime
		}
		ports = append(ports, p)
	}
	return ports, nil
}

// GetStats returns port allocation statistics
func (pm *PortManager) GetStats() (total, used, available int) {
	total = pm.maxPort - pm.minPort + 1
	var count int
	database.DB().QueryRow("SELECT COUNT(*) FROM ports").Scan(&count)
	used = count
	available = total - used
	return
}

// GetRange returns the configured port range
func (pm *PortManager) GetRange() (min, max int) {
	return pm.minPort, pm.maxPort
}

// isPortFree checks if a port has nothing listening on it.
// Uses DialTimeout (connect) not net.Listen (bind) to avoid WSL2/Hyper-V
// port reservation failures — reserved ports reject bind but not connect checks.
func isPortFree(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 150*time.Millisecond)
	if err != nil {
		// Connection refused / timeout = nothing listening = port is free
		return true
	}
	conn.Close()
	// Successfully connected = something is already listening = not free
	return false
}
