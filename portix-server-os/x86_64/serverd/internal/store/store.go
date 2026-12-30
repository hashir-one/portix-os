package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Config holds the single active PortixOS Server & Gateway configuration.
type Config struct {
	Mode              string   `json:"mode"` // "host" | "single-nic-gw" | "dual-nic-gw"
	WANIFace          string   `json:"wan_iface"`
	LANIFace          string   `json:"lan_iface"`
	UpstreamGW        string   `json:"upstream_gw"`
	LANIP             string   `json:"lan_ip"`
	LANCIDR           string   `json:"lan_cidr"`
	DHCPStart         string   `json:"dhcp_start"`
	DHCPEnd           string   `json:"dhcp_end"`
	DHCPLease         string   `json:"dhcp_lease"`
	GlobalDLMbps      int      `json:"global_dl_mbps"`
	GlobalULMbps      int      `json:"global_ul_mbps"`
	SQMEnabled        bool     `json:"sqm_enabled"`
	QuarantineUnknown bool     `json:"quarantine_unknown"`
	DNSAdblock        bool     `json:"dns_adblock"`
	DNSUpstream       []string `json:"dns_upstream"`
	SYNFloodGuard     bool     `json:"syn_flood_guard"`
	ICMPRateLimit     bool     `json:"icmp_rate_limit"`
	BogonFilter       bool     `json:"bogon_filter"`
	WifiInetFailover  bool     `json:"wifi_inet_failover"`
	AppBlocks         []string `json:"app_blocks"`
	SafeSearch        bool     `json:"safe_search"`
	AutoFailover      bool     `json:"auto_failover"`
	AdminMAC          string   `json:"admin_mac"`
	UpdatedAt         int64    `json:"updated_at"`
}

// GuestConfig controls the isolated open Guest Wi-Fi AP & Captive Portal (:8088).
type GuestConfig struct {
	Enabled        bool   `json:"enabled"`
	Iface          string `json:"iface"`
	SSID           string `json:"ssid"`
	SubnetCIDR     string `json:"subnet_cidr"`
	GatewayIP      string `json:"gateway_ip"`
	ApprovalMode   string `json:"approval_mode"` // instant | manual
	DefaultDLMbps  int    `json:"default_dl_mbps"`
	DefaultULMbps  int    `json:"default_ul_mbps"`
	DefaultQuotaMB int64  `json:"default_quota_mb"`
	DefaultMins    int    `json:"default_mins"`
	IsolateClients bool   `json:"isolate_clients"`
}

// GuestSession tracks one guest Wi-Fi captive-portal request or active lease.
type GuestSession struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Reason      string `json:"reason"`
	MAC         string `json:"mac"`
	IP          string `json:"ip"`
	Status      string `json:"status"` // pending | active | denied | expired | kicked
	DLMbps      int    `json:"dl_mbps"`
	ULMbps      int    `json:"ul_mbps"`
	QuotaMB     int64  `json:"quota_mb"`
	UsedBytes   int64  `json:"used_bytes"`
	CreatedAt   int64  `json:"created_at"`
	ExpiresAt   int64  `json:"expires_at"`
	EndedAt     int64  `json:"ended_at"`
	EndReason   string `json:"end_reason"`
	StatusToken string `json:"status_token,omitempty"`
}

// AlertsConfig stores Discord/Telegram webhook settings (secrets masked on GET!).
type AlertsConfig struct {
	Enabled        bool   `json:"enabled"`
	DiscordWebhook string `json:"discord_webhook,omitempty"`
	HasDiscord     bool   `json:"has_discord"`
	ClearDiscord   bool   `json:"clear_discord,omitempty"`
	TelegramToken  string `json:"telegram_token,omitempty"`
	HasTelegram    bool   `json:"has_telegram"`
	ClearTelegram  bool   `json:"clear_telegram,omitempty"`
	TelegramChatID string `json:"telegram_chat_id"`
	OnISP          bool   `json:"on_isp"`
	OnNewDevice    bool   `json:"on_new_device"`
	OnQuota        bool   `json:"on_quota"`
	OnGuest        bool   `json:"on_guest"`
	OnBattery      bool   `json:"on_battery"`
	OnTunnel       bool   `json:"on_tunnel"`
}

func DefaultGuestConfig() GuestConfig {
	return GuestConfig{
		Enabled:        false,
		Iface:          "wlan0",
		SSID:           "Portix-Guest",
		SubnetCIDR:     "192.168.77.1/24",
		GatewayIP:      "192.168.77.1",
		ApprovalMode:   "instant",
		DefaultDLMbps:  5,
		DefaultULMbps:  2,
		DefaultQuotaMB: 1024,
		DefaultMins:    120,
		IsolateClients: true,
	}
}

func DefaultAlertsConfig() AlertsConfig {
	return AlertsConfig{
		Enabled:     false,
		OnISP:       true,
		OnNewDevice: true,
		OnQuota:     true,
		OnGuest:     true,
		OnBattery:   true,
		OnTunnel:    true,
	}
}

// Device stores per-MAC policy, DHCP reservation, bandwidth cap, quota & firewall state.
type Device struct {
	MAC            string  `json:"mac"`
	Name           string  `json:"name"`
	Hostname       string  `json:"hostname"`
	Vendor         string  `json:"vendor"`
	IP             string  `json:"ip"`
	StaticIP       bool    `json:"static_ip"`
	VLANID         int     `json:"vlan_id"`
	DLMbps         int     `json:"dl_mbps"`
	ULMbps         int     `json:"ul_mbps"`
	BurstMbps      int     `json:"burst_mbps"`
	QoSTier        string  `json:"qos_tier"`
	DailyQuotaMB   int64   `json:"daily_quota_mb"`
	MonthlyQuotaMB int64   `json:"monthly_quota_mb"`
	QuotaAction    string  `json:"quota_action"`
	Blocked        bool    `json:"blocked"`
	PauseUntil     int64   `json:"pause_until"`
	Schedule       string  `json:"schedule"`
	Trusted        bool    `json:"trusted"`
	IsAdmin        bool    `json:"is_admin"`
	Online         bool    `json:"online"`
	LiveDownMbps   float64 `json:"live_down_mbps"`
	LiveUpMbps     float64 `json:"live_up_mbps"`
	DailyUsedMB    float64 `json:"daily_used_mb"`
	MonthlyUsedMB  float64 `json:"monthly_used_mb"`
	QuotaState     string  `json:"quota_state"`
	Connections    int     `json:"connections"`
	LastSeen       int64   `json:"last_seen"`
}

// ACLRule represents one numbered nftables rule in PORTIX_INPUT or PORTIX_FWD.
type ACLRule struct {
	ID       int64  `json:"id"`
	Num      int    `json:"num"`
	Chain    string `json:"chain"`
	Action   string `json:"action"`
	Proto    string `json:"proto"`
	Src      string `json:"src"`
	Dst      string `json:"dst"`
	DstPort  string `json:"dst_port"`
	VLANSpec string `json:"vlan_spec"`
	Enabled  bool   `json:"enabled"`
	Locked   bool   `json:"locked"`
	Hits     int64  `json:"hits"`
	Bytes    int64  `json:"bytes"`
	Comment  string `json:"comment"`
}

// VLAN represents an 802.1Q sub-interface network segment.
type VLAN struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Parent    string `json:"parent"`
	CIDR      string `json:"cidr"`
	DHCPStart string `json:"dhcp_start"`
	DHCPEnd   string `json:"dhcp_end"`
	Isolated  bool   `json:"isolated"`
	RateMbps  int    `json:"rate_mbps"`
	Enabled   bool   `json:"enabled"`
}

// PortForward represents a DNAT rule.
type PortForward struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Proto   string `json:"proto"`
	ExtPort int    `json:"ext_port"`
	IntIP   string `json:"int_ip"`
	IntPort int    `json:"int_port"`
	Enabled bool   `json:"enabled"`
}

// DNSRule holds a custom blocked or allowed domain.
type DNSRule struct {
	Domain  string `json:"domain"`
	Action  string `json:"action"`
	Note    string `json:"note"`
	Enabled bool   `json:"enabled"`
}

// AuditEntry records configuration commits, firewall events & security alerts.
type AuditEntry struct {
	ID       int64  `json:"id"`
	TS       int64  `json:"ts"`
	Category string `json:"category"`
	Message  string `json:"message"`
}

// Revision stores an immutable configuration snapshot for View Diff & Rollback.
type Revision struct {
	ID       int64  `json:"id"`
	TS       int64  `json:"ts"`
	Summary  string `json:"summary"`
	Snapshot string `json:"snapshot,omitempty"`
}

// ConfigBundle is serialized into revisions and downloadable backups.
type ConfigBundle struct {
	Config       Config         `json:"config"`
	Devices      []Device       `json:"devices"`
	ACLRules     []ACLRule      `json:"acl_rules"`
	VLANs        []VLAN         `json:"vlans"`
	PortForwards []PortForward  `json:"port_forwards"`
	DNSRules     []DNSRule      `json:"dns_rules"`
	GuestConfig  GuestConfig    `json:"guest_config"`
	GuestAllowed []GuestSession `json:"guest_allowed,omitempty"`
}

// Store wraps the pure-Go SQLite WAL database.
type Store struct {
	db *sql.DB
}

func DefaultConfig() Config {
	return Config{
		Mode:             "host",
		WANIFace:         "eth0",
		LANIFace:         "eth0",
		UpstreamGW:       "192.168.1.1",
		LANIP:            "192.168.1.2",
		LANCIDR:          "192.168.1.2/24",
		DHCPStart:        "192.168.1.100",
		DHCPEnd:          "192.168.1.220",
		DHCPLease:        "12h",
		GlobalDLMbps:     90,
		GlobalULMbps:     50,
		SQMEnabled:       true,
		DNSAdblock:       true,
		DNSUpstream:      []string{"1.1.1.1", "8.8.8.8"},
		SYNFloodGuard:    true,
		ICMPRateLimit:    true,
		BogonFilter:      true,
		WifiInetFailover: true,
		AppBlocks:        []string{},
		UpdatedAt:        time.Now().Unix(),
	}
}

func Open(path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
			return nil, err
		}
	}
	dsn := path
	if path != ":memory:" {
		dsn = path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	} else {
		dsn = ":memory:?_pragma=foreign_keys(1)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if path != ":memory:" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Chmod(path+suffix, 0600); err != nil && !os.IsNotExist(err) {
				// Non-fatal if filesystem doesn't support POSIX modes, but report clearly on Linux.
				if suffix == "" {
					_ = db.Close()
					return nil, fmt.Errorf("chmod %s: %w", path+suffix, err)
				}
			}
		}
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);`,
		`CREATE TABLE IF NOT EXISTS devices (
			mac TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', hostname TEXT NOT NULL DEFAULT '',
			vendor TEXT NOT NULL DEFAULT '', ip TEXT NOT NULL DEFAULT '', static_ip INTEGER NOT NULL DEFAULT 0,
			vlan_id INTEGER NOT NULL DEFAULT 1, dl_mbps INTEGER NOT NULL DEFAULT 0, ul_mbps INTEGER NOT NULL DEFAULT 0,
			burst_mbps INTEGER NOT NULL DEFAULT 0, qos_tier TEXT NOT NULL DEFAULT 'normal',
			daily_quota_mb INTEGER NOT NULL DEFAULT 0, monthly_quota_mb INTEGER NOT NULL DEFAULT 0,
			quota_action TEXT NOT NULL DEFAULT 'throttle_1m', blocked INTEGER NOT NULL DEFAULT 0,
			pause_until INTEGER NOT NULL DEFAULT 0, schedule TEXT NOT NULL DEFAULT '',
			trusted INTEGER NOT NULL DEFAULT 1, is_admin INTEGER NOT NULL DEFAULT 0, last_seen INTEGER NOT NULL DEFAULT 0
		);`,
		`CREATE TABLE IF NOT EXISTS quota_usage (
			mac TEXT NOT NULL, bucket TEXT NOT NULL, rx_bytes INTEGER NOT NULL DEFAULT 0, tx_bytes INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(mac, bucket)
		);`,
		`CREATE TABLE IF NOT EXISTS acl_rules (
			id INTEGER PRIMARY KEY AUTOINCREMENT, num INTEGER NOT NULL, chain TEXT NOT NULL,
			action TEXT NOT NULL, proto TEXT NOT NULL DEFAULT 'any', src TEXT NOT NULL DEFAULT 'any',
			dst TEXT NOT NULL DEFAULT 'any', dst_port TEXT NOT NULL DEFAULT '', vlan_spec TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1, locked INTEGER NOT NULL DEFAULT 0,
			hits INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0, comment TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS vlans (
			id INTEGER PRIMARY KEY, name TEXT NOT NULL, parent TEXT NOT NULL, cidr TEXT NOT NULL,
			dhcp_start TEXT NOT NULL DEFAULT '', dhcp_end TEXT NOT NULL DEFAULT '',
			isolated INTEGER NOT NULL DEFAULT 0, rate_mbps INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS port_forwards (
			id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, proto TEXT NOT NULL,
			ext_port INTEGER NOT NULL, int_ip TEXT NOT NULL, int_port INTEGER NOT NULL, enabled INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS dns_rules (
			domain TEXT PRIMARY KEY, action TEXT NOT NULL DEFAULT 'block', note TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS audit_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, category TEXT NOT NULL, message TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS revisions (
			id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, summary TEXT NOT NULL, snapshot TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS pending_config (id INTEGER PRIMARY KEY CHECK(id=1), json TEXT NOT NULL);`,
		`CREATE TABLE IF NOT EXISTS auth_users (
			username TEXT PRIMARY KEY, password_hash TEXT NOT NULL, created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS revoked_tokens (
			jti TEXT PRIMARY KEY, exp_unix INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS deleted_macs (
			mac TEXT PRIMARY KEY, deleted_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS guest_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, reason TEXT NOT NULL,
			mac TEXT NOT NULL, ip TEXT NOT NULL, status TEXT NOT NULL,
			dl_mbps INTEGER NOT NULL DEFAULT 5, ul_mbps INTEGER NOT NULL DEFAULT 2,
			quota_mb INTEGER NOT NULL DEFAULT 1024, used_bytes INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL DEFAULT 0,
			ended_at INTEGER NOT NULL DEFAULT 0, end_reason TEXT NOT NULL DEFAULT '',
			status_token TEXT NOT NULL DEFAULT ''
		);`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	cols := []struct{ table, col, def string }{
		{"guest_sessions", "status_token", "TEXT NOT NULL DEFAULT ''"},
		{"devices", "schedule", "TEXT NOT NULL DEFAULT ''"},
		{"devices", "pause_until", "INTEGER NOT NULL DEFAULT 0"},
		{"devices", "trusted", "INTEGER NOT NULL DEFAULT 1"},
		{"devices", "is_admin", "INTEGER NOT NULL DEFAULT 0"},
		{"devices", "burst_mbps", "INTEGER NOT NULL DEFAULT 0"},
		{"devices", "monthly_quota_mb", "INTEGER NOT NULL DEFAULT 0"},
		{"devices", "quota_action", "TEXT NOT NULL DEFAULT 'throttle_1m'"},
	}
	for _, c := range cols {
		if err := s.ensureColumn(c.table, c.col, c.def); err != nil {
			return fmt.Errorf("ensureColumn %s.%s: %w", c.table, c.col, err)
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 3;`); err != nil {
		return fmt.Errorf("set user_version: %w", err)
	}
	if _, err := s.getMeta("config"); errors.Is(err, sql.ErrNoRows) {
		if err := s.SaveConfig(DefaultConfig()); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if seeded, err := s.getMeta("seeded_v1"); errors.Is(err, sql.ErrNoRows) || seeded != "1" {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := s.seedDefaults(); err != nil {
			return err
		}
		if err := s.setMeta("seeded_v1", "1"); err != nil {
			return err
		}
	}
	_, _ = s.db.Exec(`DELETE FROM revoked_tokens WHERE exp_unix < ?`, time.Now().Unix())
	return nil
}

func (s *Store) ensureColumn(table, col, def string) error {
	switch table {
	case "devices", "guest_sessions":
	default:
		return fmt.Errorf("disallowed table %q", table)
	}
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == col {
			found = true
		}
	}
	rerr := rows.Err()
	_ = rows.Close()
	if rerr != nil {
		return rerr
	}
	if found {
		return nil
	}
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def)
	return err
}

func (s *Store) seedDefaults() error {
	var aclCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM acl_rules`).Scan(&aclCount); err != nil {
		return err
	}
	if aclCount == 0 {
		rules := []ACLRule{
			{Num: 100, Chain: "FWD", Action: "ALLOW", Proto: "any", Src: "admin", Dst: "any", VLANSpec: "1", Enabled: true, Locked: true, Comment: "Anti-lockout admin access"},
			{Num: 110, Chain: "INPUT", Action: "ALLOW", Proto: "udp", Src: "rfc1918", Dst: "self", DstPort: "53,67,5353", Enabled: true, Locked: true, Comment: "DHCP, DNS & mDNS (portix.local)"},
			{Num: 120, Chain: "INPUT", Action: "ALLOW", Proto: "tcp", Src: "rfc1918", Dst: "self", DstPort: "22,8443", Enabled: true, Locked: true, Comment: "LAN SSH & PortixOS Server Console"},
			{Num: 130, Chain: "FWD", Action: "DROP", Proto: "any", Src: "vlan:20", Dst: "vlan:1", VLANSpec: "20->1", Enabled: true, Comment: "Isolate IoT VLAN from core LAN"},
			{Num: 140, Chain: "FWD", Action: "DROP", Proto: "tcp", Src: "vlan:30", Dst: "self", DstPort: "22,8443", VLANSpec: "30", Enabled: true, Comment: "Block Guest access to SSH/Admin"},
			{Num: 999, Chain: "INPUT", Action: "DROP", Proto: "any", Src: "any", Dst: "self", Enabled: true, Locked: true, Comment: "Default DROP unsolicited inbound"},
		}
		for _, r := range rules {
			if _, err := s.UpsertACLRule(r); err != nil {
				return err
			}
		}
	}
	var vlanCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM vlans`).Scan(&vlanCount); err != nil {
		return err
	}
	if vlanCount == 0 {
		defaults := []VLAN{
			{ID: 1, Name: "Core LAN", Parent: "eth0", CIDR: "192.168.1.0/24", DHCPStart: "192.168.1.100", DHCPEnd: "192.168.1.220", Isolated: false, Enabled: true},
			{ID: 20, Name: "IoT Devices", Parent: "eth0", CIDR: "192.168.20.0/24", DHCPStart: "192.168.20.50", DHCPEnd: "192.168.20.150", Isolated: true, RateMbps: 20, Enabled: false},
			{ID: 30, Name: "Guest", Parent: "eth0", CIDR: "192.168.30.0/24", DHCPStart: "192.168.30.50", DHCPEnd: "192.168.30.150", Isolated: true, RateMbps: 15, Enabled: false},
		}
		for _, v := range defaults {
			if err := s.SaveVLAN(v); err != nil {
				return err
			}
		}
	}
	_ = s.AddAudit("CONFIG", "Initialized PortixOS Server SQLite policy store (Host Only safe default)")
	if _, err := s.SaveRevision("Initial default ruleset"); err != nil {
		return err
	}
	return nil
}

func (s *Store) getMeta(key string) (string, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&val)
	return val, err
}

func (s *Store) setMeta(key, val string) error {
	_, err := s.db.Exec(`INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, val)
	return err
}

func (s *Store) GetConfig() (Config, error) {
	raw, err := s.getMeta("config")
	if err != nil {
		return DefaultConfig(), err
	}
	var c Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return DefaultConfig(), err
	}
	if c.DNSUpstream == nil {
		c.DNSUpstream = []string{"1.1.1.1", "8.8.8.8"}
	}
	if c.AppBlocks == nil {
		c.AppBlocks = []string{}
	}
	return c, nil
}

func (s *Store) SaveConfig(c Config) error {
	if c.DNSUpstream == nil {
		c.DNSUpstream = []string{"1.1.1.1", "8.8.8.8"}
	}
	if c.AppBlocks == nil {
		c.AppBlocks = []string{}
	}
	c.UpdatedAt = time.Now().Unix()
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.setMeta("config", string(b))
}

func (s *Store) HasPending() (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM pending_config`).Scan(&n)
	return n > 0, err
}

func (s *Store) SetPending(flag string) error {
	_, err := s.db.Exec(`INSERT INTO pending_config(id,json) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET json=excluded.json`, flag)
	return err
}

func (s *Store) ClearPending() error {
	_, err := s.db.Exec(`DELETE FROM pending_config`)
	return err
}

func normMAC(m string) string { return strings.ToLower(strings.TrimSpace(m)) }

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) IsDeletedMAC(mac string) bool {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM deleted_macs WHERE mac=?`, normMAC(mac)).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

func (s *Store) ClearDeletedMAC(mac string) error {
	_, err := s.db.Exec(`DELETE FROM deleted_macs WHERE mac=?`, normMAC(mac))
	return err
}

func (s *Store) RevokeToken(jti string, expUnix int64) error {
	if jti == "" {
		return nil
	}
	_, _ = s.db.Exec(`DELETE FROM revoked_tokens WHERE exp_unix < ?`, time.Now().Unix())
	_, err := s.db.Exec(`INSERT INTO revoked_tokens(jti,exp_unix) VALUES(?,?) ON CONFLICT(jti) DO UPDATE SET exp_unix=excluded.exp_unix`, jti, expUnix)
	return err
}

func (s *Store) IsTokenRevoked(jti string) bool {
	if jti == "" {
		return false
	}
	var exp int64
	if err := s.db.QueryRow(`SELECT exp_unix FROM revoked_tokens WHERE jti=?`, jti).Scan(&exp); err != nil {
		return false
	}
	return exp >= time.Now().Unix()
}

func (s *Store) UpsertDevice(d Device) error {
	d.MAC = normMAC(d.MAC)
	if d.MAC == "" {
		return fmt.Errorf("empty MAC")
	}
	if d.VLANID == 0 {
		d.VLANID = 1
	}
	if d.QoSTier == "" {
		d.QoSTier = "normal"
	}
	if d.QuotaAction == "" {
		d.QuotaAction = "throttle_1m"
	}
	if d.IsAdmin {
		d.Blocked = false
		d.PauseUntil = 0
	}
	if d.LastSeen == 0 {
		d.LastSeen = time.Now().Unix()
	}
	_, err := s.db.Exec(`INSERT INTO devices(
		mac,name,hostname,vendor,ip,static_ip,vlan_id,dl_mbps,ul_mbps,burst_mbps,qos_tier,
		daily_quota_mb,monthly_quota_mb,quota_action,blocked,pause_until,schedule,trusted,is_admin,last_seen
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(mac) DO UPDATE SET
		name=excluded.name, hostname=excluded.hostname, vendor=excluded.vendor, ip=excluded.ip,
		static_ip=excluded.static_ip, vlan_id=excluded.vlan_id, dl_mbps=excluded.dl_mbps, ul_mbps=excluded.ul_mbps,
		burst_mbps=excluded.burst_mbps, qos_tier=excluded.qos_tier, daily_quota_mb=excluded.daily_quota_mb,
		monthly_quota_mb=excluded.monthly_quota_mb, quota_action=excluded.quota_action, blocked=excluded.blocked,
		pause_until=excluded.pause_until, schedule=excluded.schedule, trusted=excluded.trusted,
		is_admin=excluded.is_admin, last_seen=excluded.last_seen`,
		d.MAC, d.Name, d.Hostname, d.Vendor, d.IP, boolInt(d.StaticIP), d.VLANID, d.DLMbps, d.ULMbps,
		d.BurstMbps, d.QoSTier, d.DailyQuotaMB, d.MonthlyQuotaMB, d.QuotaAction, boolInt(d.Blocked),
		d.PauseUntil, d.Schedule, boolInt(d.Trusted), boolInt(d.IsAdmin), d.LastSeen,
	)
	return err
}

func (s *Store) ListDevices() ([]Device, error) {
	now := time.Now()
	dayB := now.Format("2006-01-02")
	monB := now.Format("2006-01")
	rows, err := s.db.Query(`SELECT d.mac,d.name,d.hostname,d.vendor,d.ip,d.static_ip,d.vlan_id,d.dl_mbps,d.ul_mbps,d.burst_mbps,d.qos_tier,
		d.daily_quota_mb,d.monthly_quota_mb,d.quota_action,d.blocked,d.pause_until,d.schedule,d.trusted,d.is_admin,d.last_seen,
		COALESCE(qd.rx_bytes + qd.tx_bytes, 0), COALESCE(qm.rx_bytes + qm.tx_bytes, 0)
		FROM devices d
		LEFT JOIN quota_usage qd ON qd.mac = d.mac AND qd.bucket = ?
		LEFT JOIN quota_usage qm ON qm.mac = d.mac AND qm.bucket = ?
		ORDER BY d.is_admin DESC, d.static_ip DESC, d.mac ASC`, dayB, monB)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Device, 0)
	for rows.Next() {
		var d Device
		var st, bl, tr, ad int
		var dayBytes, monBytes int64
		if err := rows.Scan(&d.MAC, &d.Name, &d.Hostname, &d.Vendor, &d.IP, &st, &d.VLANID, &d.DLMbps, &d.ULMbps, &d.BurstMbps,
			&d.QoSTier, &d.DailyQuotaMB, &d.MonthlyQuotaMB, &d.QuotaAction, &bl, &d.PauseUntil, &d.Schedule, &tr, &ad, &d.LastSeen,
			&dayBytes, &monBytes); err != nil {
			return nil, err
		}
		d.StaticIP, d.Blocked, d.Trusted, d.IsAdmin = st == 1, bl == 1, tr == 1, ad == 1
		d.DailyUsedMB = float64(dayBytes) / (1024 * 1024)
		d.MonthlyUsedMB = float64(monBytes) / (1024 * 1024)
		d.QuotaState = ComputeQuotaState(d, now)
		out = append(out, d)
	}
	return out, rows.Err()
}

func ComputeQuotaState(d Device, now time.Time) string {
	// Admin anti-lockout devices are never blocked or quota-throttled!
	if d.IsAdmin {
		return "ok"
	}
	if d.Blocked || (d.PauseUntil > now.Unix()) {
		return "blocked"
	}
	overDaily := d.DailyQuotaMB > 0 && d.DailyUsedMB >= float64(d.DailyQuotaMB)
	overMonthly := d.MonthlyQuotaMB > 0 && d.MonthlyUsedMB >= float64(d.MonthlyQuotaMB)
	if overDaily || overMonthly {
		if d.QuotaAction == "block" {
			return "blocked"
		}
		if d.QuotaAction == "throttle_1m" {
			return "throttled"
		}
		return "warn"
	}
	if (d.DailyQuotaMB > 0 && d.DailyUsedMB >= float64(d.DailyQuotaMB)*0.8) ||
		(d.MonthlyQuotaMB > 0 && d.MonthlyUsedMB >= float64(d.MonthlyQuotaMB)*0.8) {
		return "warn"
	}
	return "ok"
}

func (s *Store) AddQuotaBytes(mac string, rxDelta, txDelta int64, now time.Time) error {
	if rxDelta <= 0 && txDelta <= 0 {
		return nil
	}
	m := normMAC(mac)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, b := range []string{now.Format("2006-01-02"), now.Format("2006-01")} {
		if _, err := tx.Exec(`INSERT INTO quota_usage(mac,bucket,rx_bytes,tx_bytes) VALUES(?,?,?,?)
			ON CONFLICT(mac,bucket) DO UPDATE SET rx_bytes=rx_bytes+excluded.rx_bytes, tx_bytes=tx_bytes+excluded.tx_bytes`,
			m, b, max(int64(0), rxDelta), max(int64(0), txDelta)); err != nil {
			return err
		}
	}
	// Keep daily quota history bounded (~90 days)
	cutoffDay := now.AddDate(0, 0, -90).Format("2006-01-02")
	_, _ = tx.Exec(`DELETE FROM quota_usage WHERE length(bucket)=10 AND bucket < ?`, cutoffDay)
	return tx.Commit()
}

func (s *Store) GetDevice(mac string) (Device, error) {
	now := time.Now()
	dayB := now.Format("2006-01-02")
	monB := now.Format("2006-01")
	var d Device
	var st, bl, tr, ad int
	var dayBytes, monBytes int64
	err := s.db.QueryRow(`SELECT d.mac,d.name,d.hostname,d.vendor,d.ip,d.static_ip,d.vlan_id,d.dl_mbps,d.ul_mbps,d.burst_mbps,d.qos_tier,
		d.daily_quota_mb,d.monthly_quota_mb,d.quota_action,d.blocked,d.pause_until,d.schedule,d.trusted,d.is_admin,d.last_seen,
		COALESCE(qd.rx_bytes + qd.tx_bytes, 0), COALESCE(qm.rx_bytes + qm.tx_bytes, 0)
		FROM devices d
		LEFT JOIN quota_usage qd ON qd.mac = d.mac AND qd.bucket = ?
		LEFT JOIN quota_usage qm ON qm.mac = d.mac AND qm.bucket = ?
		WHERE d.mac = ?`, dayB, monB, normMAC(mac)).
		Scan(&d.MAC, &d.Name, &d.Hostname, &d.Vendor, &d.IP, &st, &d.VLANID, &d.DLMbps, &d.ULMbps, &d.BurstMbps,
			&d.QoSTier, &d.DailyQuotaMB, &d.MonthlyQuotaMB, &d.QuotaAction, &bl, &d.PauseUntil, &d.Schedule, &tr, &ad, &d.LastSeen,
			&dayBytes, &monBytes)
	if err != nil {
		return Device{}, err
	}
	d.StaticIP, d.Blocked, d.Trusted, d.IsAdmin = st == 1, bl == 1, tr == 1, ad == 1
	d.DailyUsedMB = float64(dayBytes) / (1024 * 1024)
	d.MonthlyUsedMB = float64(monBytes) / (1024 * 1024)
	d.QuotaState = ComputeQuotaState(d, now)
	return d, nil
}

func (s *Store) DeleteDevice(mac string) error {
	m := normMAC(mac)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM devices WHERE mac=?`, m); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM quota_usage WHERE mac=?`, m); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO deleted_macs(mac,deleted_at) VALUES(?,?) ON CONFLICT(mac) DO UPDATE SET deleted_at=excluded.deleted_at`, m, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListACLRules() ([]ACLRule, error) {
	rows, err := s.db.Query(`SELECT id,num,chain,action,proto,src,dst,dst_port,vlan_spec,enabled,locked,hits,bytes,comment FROM acl_rules ORDER BY num ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ACLRule, 0)
	for rows.Next() {
		var r ACLRule
		var en, lk int
		if err := rows.Scan(&r.ID, &r.Num, &r.Chain, &r.Action, &r.Proto, &r.Src, &r.Dst, &r.DstPort, &r.VLANSpec, &en, &lk, &r.Hits, &r.Bytes, &r.Comment); err != nil {
			return nil, err
		}
		r.Enabled, r.Locked = en == 1, lk == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpsertACLRule(r ACLRule) (int64, error) {
	if r.Proto == "" {
		r.Proto = "any"
	}
	if r.Src == "" {
		r.Src = "any"
	}
	if r.Dst == "" {
		r.Dst = "any"
	}
	if r.ID > 0 {
		res, err := s.db.Exec(`UPDATE acl_rules SET num=?,chain=?,action=?,proto=?,src=?,dst=?,dst_port=?,vlan_spec=?,enabled=?,comment=? WHERE id=? AND locked=0`,
			r.Num, r.Chain, r.Action, r.Proto, r.Src, r.Dst, r.DstPort, r.VLANSpec, boolInt(r.Enabled), r.Comment, r.ID)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return 0, sql.ErrNoRows
		}
		return r.ID, nil
	}
	res, err := s.db.Exec(`INSERT INTO acl_rules(num,chain,action,proto,src,dst,dst_port,vlan_spec,enabled,locked,comment) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		r.Num, r.Chain, r.Action, r.Proto, r.Src, r.Dst, r.DstPort, r.VLANSpec, boolInt(r.Enabled), boolInt(r.Locked), r.Comment)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) DeleteACLRule(id int64) error {
	res, err := s.db.Exec(`DELETE FROM acl_rules WHERE id=? AND locked=0`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ListVLANs() ([]VLAN, error) {
	rows, err := s.db.Query(`SELECT id,name,parent,cidr,dhcp_start,dhcp_end,isolated,rate_mbps,enabled FROM vlans ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]VLAN, 0)
	for rows.Next() {
		var v VLAN
		var iso, en int
		if err := rows.Scan(&v.ID, &v.Name, &v.Parent, &v.CIDR, &v.DHCPStart, &v.DHCPEnd, &iso, &v.RateMbps, &en); err != nil {
			return nil, err
		}
		v.Isolated, v.Enabled = iso == 1, en == 1
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) SaveVLAN(v VLAN) error {
	_, err := s.db.Exec(`INSERT INTO vlans(id,name,parent,cidr,dhcp_start,dhcp_end,isolated,rate_mbps,enabled) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,parent=excluded.parent,cidr=excluded.cidr,
		dhcp_start=excluded.dhcp_start,dhcp_end=excluded.dhcp_end,isolated=excluded.isolated,
		rate_mbps=excluded.rate_mbps,enabled=excluded.enabled`,
		v.ID, v.Name, v.Parent, v.CIDR, v.DHCPStart, v.DHCPEnd, boolInt(v.Isolated), v.RateMbps, boolInt(v.Enabled))
	return err
}

func (s *Store) DeleteVLAN(id int) error {
	if id == 1 {
		return fmt.Errorf("cannot delete default VLAN 1")
	}
	res, err := s.db.Exec(`DELETE FROM vlans WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ListPortForwards() ([]PortForward, error) {
	rows, err := s.db.Query(`SELECT id,name,proto,ext_port,int_ip,int_port,enabled FROM port_forwards ORDER BY ext_port ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PortForward, 0)
	for rows.Next() {
		var pf PortForward
		var en int
		if err := rows.Scan(&pf.ID, &pf.Name, &pf.Proto, &pf.ExtPort, &pf.IntIP, &pf.IntPort, &en); err != nil {
			return nil, err
		}
		pf.Enabled = en == 1
		out = append(out, pf)
	}
	return out, rows.Err()
}

func (s *Store) SavePortForward(pf PortForward) error {
	if pf.ID > 0 {
		res, err := s.db.Exec(`UPDATE port_forwards SET name=?,proto=?,ext_port=?,int_ip=?,int_port=?,enabled=? WHERE id=?`,
			pf.Name, pf.Proto, pf.ExtPort, pf.IntIP, pf.IntPort, boolInt(pf.Enabled), pf.ID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return sql.ErrNoRows
		}
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO port_forwards(name,proto,ext_port,int_ip,int_port,enabled) VALUES(?,?,?,?,?,?)`,
		pf.Name, pf.Proto, pf.ExtPort, pf.IntIP, pf.IntPort, boolInt(pf.Enabled))
	return err
}

func (s *Store) DeletePortForward(id int64) error {
	res, err := s.db.Exec(`DELETE FROM port_forwards WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) ListDNSRules() ([]DNSRule, error) {
	rows, err := s.db.Query(`SELECT domain,action,note,enabled FROM dns_rules ORDER BY domain ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]DNSRule, 0)
	for rows.Next() {
		var r DNSRule
		var en int
		if err := rows.Scan(&r.Domain, &r.Action, &r.Note, &en); err != nil {
			return nil, err
		}
		r.Enabled = en == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SaveDNSRule(r DNSRule) error {
	r.Domain = strings.ToLower(strings.TrimSpace(r.Domain))
	if r.Domain == "" {
		return fmt.Errorf("empty domain")
	}
	if r.Action != "allow" && r.Action != "block" {
		return fmt.Errorf("action must be block or allow")
	}
	_, err := s.db.Exec(`INSERT INTO dns_rules(domain,action,note,enabled) VALUES(?,?,?,?)
		ON CONFLICT(domain) DO UPDATE SET action=excluded.action,note=excluded.note,enabled=excluded.enabled`,
		r.Domain, r.Action, r.Note, boolInt(r.Enabled))
	return err
}

func (s *Store) DeleteDNSRule(domain string) error {
	_, err := s.db.Exec(`DELETE FROM dns_rules WHERE domain=?`, strings.ToLower(strings.TrimSpace(domain)))
	return err
}

func (s *Store) AddAudit(cat, msg string) error {
	_, err := s.db.Exec(`INSERT INTO audit_log(ts,category,message) VALUES(?,?,?)`, time.Now().Unix(), cat, msg)
	_, _ = s.db.Exec(`DELETE FROM audit_log WHERE id NOT IN (SELECT id FROM audit_log ORDER BY id DESC LIMIT 500)`)
	return err
}

func (s *Store) ListAudit(limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id,ts,category,message FROM audit_log ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var a AuditEntry
		if err := rows.Scan(&a.ID, &a.TS, &a.Category, &a.Message); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) exportBundle(includeGuests bool) (ConfigBundle, error) {
	cfg, err := s.GetConfig()
	if err != nil {
		return ConfigBundle{}, err
	}
	devs, err := s.ListDevices()
	if err != nil {
		return ConfigBundle{}, fmt.Errorf("export devices: %w", err)
	}
	acls, err := s.ListACLRules()
	if err != nil {
		return ConfigBundle{}, fmt.Errorf("export acl: %w", err)
	}
	vlans, err := s.ListVLANs()
	if err != nil {
		return ConfigBundle{}, fmt.Errorf("export vlans: %w", err)
	}
	pfs, err := s.ListPortForwards()
	if err != nil {
		return ConfigBundle{}, fmt.Errorf("export port forwards: %w", err)
	}
	dns, err := s.ListDNSRules()
	if err != nil {
		return ConfigBundle{}, fmt.Errorf("export dns: %w", err)
	}
	gc, err := s.GetGuestConfig()
	if err != nil {
		return ConfigBundle{}, fmt.Errorf("export guest config: %w", err)
	}
	var allowed []GuestSession
	if includeGuests {
		allowed, err = s.ListActiveGuestSessions(time.Now().Unix())
		if err != nil {
			return ConfigBundle{}, fmt.Errorf("export active guests: %w", err)
		}
	}
	return ConfigBundle{Config: cfg, Devices: devs, ACLRules: acls, VLANs: vlans, PortForwards: pfs, DNSRules: dns, GuestConfig: gc, GuestAllowed: allowed}, nil
}

func (s *Store) ExportBundle() (ConfigBundle, error) {
	return s.exportBundle(true)
}

// ExportBackup omits guest session PII so revisions and downloaded backups stay clean.
func (s *Store) ExportBackup() (ConfigBundle, error) {
	return s.exportBundle(false)
}

func (s *Store) SaveRevision(summary string) (int64, error) {
	b, err := s.ExportBackup()
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`INSERT INTO revisions(ts,summary,snapshot) VALUES(?,?,?)`, time.Now().Unix(), summary, string(raw))
	if err != nil {
		return 0, err
	}
	_, _ = s.db.Exec(`DELETE FROM revisions WHERE id NOT IN (SELECT id FROM revisions ORDER BY id DESC LIMIT 30)`)
	return res.LastInsertId()
}

func (s *Store) ListRevisions(includeSnap bool) ([]Revision, error) {
	rows, err := s.db.Query(`SELECT id,ts,summary,snapshot FROM revisions ORDER BY id DESC LIMIT 30`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Revision, 0)
	for rows.Next() {
		var r Revision
		var snap string
		if err := rows.Scan(&r.ID, &r.TS, &r.Summary, &snap); err != nil {
			return nil, err
		}
		if includeSnap {
			r.Snapshot = snap
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RestoreRevision(id int64) error {
	var raw string
	if err := s.db.QueryRow(`SELECT snapshot FROM revisions WHERE id=?`, id).Scan(&raw); err != nil {
		return err
	}
	return s.RestoreBundleJSON(raw, fmt.Sprintf("Rolled back policy to Revision #%d", id))
}

func (s *Store) RestoreBundleJSON(raw, auditMsg string) error {
	var b ConfigBundle
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return err
	}
	if b.Config.DNSUpstream == nil {
		b.Config.DNSUpstream = []string{"1.1.1.1", "8.8.8.8"}
	}
	if b.Config.AppBlocks == nil {
		b.Config.AppBlocks = []string{}
	}
	// If snapshot predates guest_config (empty SSID), explicitly restore safe disabled defaults!
	if b.GuestConfig.SSID == "" {
		b.GuestConfig = DefaultGuestConfig()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	b.Config.UpdatedAt = time.Now().Unix()
	cfgJSON, err := json.Marshal(b.Config)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('config',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(cfgJSON)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM acl_rules WHERE locked=0`); err != nil {
		return err
	}
	for _, r := range b.ACLRules {
		if !r.Locked {
			if r.Proto == "" {
				r.Proto = "any"
			}
			if r.Src == "" {
				r.Src = "any"
			}
			if r.Dst == "" {
				r.Dst = "any"
			}
			if _, err := tx.Exec(`INSERT INTO acl_rules(num,chain,action,proto,src,dst,dst_port,vlan_spec,enabled,locked,comment) VALUES(?,?,?,?,?,?,?,?,?,0,?)`,
				r.Num, r.Chain, r.Action, r.Proto, r.Src, r.Dst, r.DstPort, r.VLANSpec, boolInt(r.Enabled), r.Comment); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM port_forwards`); err != nil {
		return err
	}
	for _, pf := range b.PortForwards {
		if _, err := tx.Exec(`INSERT INTO port_forwards(name,proto,ext_port,int_ip,int_port,enabled) VALUES(?,?,?,?,?,?)`,
			pf.Name, pf.Proto, pf.ExtPort, pf.IntIP, pf.IntPort, boolInt(pf.Enabled)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM dns_rules`); err != nil {
		return err
	}
	for _, dr := range b.DNSRules {
		dom := strings.ToLower(strings.TrimSpace(dr.Domain))
		if dom == "" {
			continue
		}
		act := "block"
		if dr.Action == "allow" {
			act = "allow"
		}
		if _, err := tx.Exec(`INSERT INTO dns_rules(domain,action,note,enabled) VALUES(?,?,?,?)`, dom, act, dr.Note, boolInt(dr.Enabled)); err != nil {
			return err
		}
	}
	if len(b.VLANs) > 0 || b.VLANs != nil {
		if _, err := tx.Exec(`DELETE FROM vlans`); err != nil {
			return err
		}
		for _, v := range b.VLANs {
			if _, err := tx.Exec(`INSERT INTO vlans(id,name,parent,cidr,dhcp_start,dhcp_end,isolated,rate_mbps,enabled) VALUES(?,?,?,?,?,?,?,?,?)`,
				v.ID, v.Name, v.Parent, v.CIDR, v.DHCPStart, v.DHCPEnd, boolInt(v.Isolated), v.RateMbps, boolInt(v.Enabled)); err != nil {
				return err
			}
		}
	}
	if b.Devices != nil {
		if _, err := tx.Exec(`DELETE FROM devices`); err != nil {
			return err
		}
		for _, d := range b.Devices {
			m := normMAC(d.MAC)
			if m == "" {
				continue
			}
			if d.VLANID == 0 {
				d.VLANID = 1
			}
			if d.QoSTier == "" {
				d.QoSTier = "normal"
			}
			if d.QuotaAction == "" {
				d.QuotaAction = "throttle_1m"
			}
			if _, err := tx.Exec(`INSERT INTO devices(mac,name,hostname,vendor,ip,static_ip,vlan_id,dl_mbps,ul_mbps,burst_mbps,qos_tier,daily_quota_mb,monthly_quota_mb,quota_action,blocked,pause_until,schedule,trusted,is_admin,last_seen)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				m, d.Name, d.Hostname, d.Vendor, d.IP, boolInt(d.StaticIP), d.VLANID, d.DLMbps, d.ULMbps, d.BurstMbps,
				d.QoSTier, d.DailyQuotaMB, d.MonthlyQuotaMB, d.QuotaAction, boolInt(d.Blocked), d.PauseUntil, d.Schedule,
				boolInt(d.Trusted), boolInt(d.IsAdmin), d.LastSeen); err != nil {
				return err
			}
		}
	}
	gcJSON, err := json.Marshal(b.GuestConfig)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('guest_config',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(gcJSON)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if auditMsg != "" {
		_ = s.AddAudit("CONFIG", auditMsg)
	}
	return nil
}

func (s *Store) HasAdminUser() (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM auth_users`).Scan(&n)
	return n > 0, err
}

// CreateAdminUserOnce is strictly insert-only so initial setup can NEVER overwrite an existing password!
func (s *Store) CreateAdminUserOnce(username, hash string) error {
	_, err := s.db.Exec(`INSERT INTO auth_users(username,password_hash,created_at) VALUES(?,?,?)`, username, hash, time.Now().Unix())
	return err
}

func (s *Store) SaveAdminUser(username, hash string) error {
	_, err := s.db.Exec(`INSERT INTO auth_users(username,password_hash,created_at) VALUES(?,?,?)
		ON CONFLICT(username) DO UPDATE SET password_hash=excluded.password_hash`, username, hash, time.Now().Unix())
	return err
}

func (s *Store) GetAdminHash(username string) (string, error) {
	var hash string
	err := s.db.QueryRow(`SELECT password_hash FROM auth_users WHERE username=?`, username).Scan(&hash)
	return hash, err
}

func (s *Store) GetGuestConfig() (GuestConfig, error) {
	raw, err := s.getMeta("guest_config")
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultGuestConfig(), nil
	}
	if err != nil {
		return DefaultGuestConfig(), err
	}
	gc := DefaultGuestConfig()
	if err := json.Unmarshal([]byte(raw), &gc); err != nil {
		return DefaultGuestConfig(), err
	}
	return gc, nil
}

func (s *Store) SaveGuestConfig(gc GuestConfig) error {
	gc.SSID = strings.TrimSpace(gc.SSID)
	if gc.SSID == "" {
		gc.SSID = "Portix-Guest"
	}
	if gc.SubnetCIDR == "" {
		gc.SubnetCIDR = "192.168.77.1/24"
	}
	if gc.GatewayIP == "" {
		gc.GatewayIP = "192.168.77.1"
	}
	if gc.ApprovalMode != "manual" {
		gc.ApprovalMode = "instant"
	}
	if gc.DefaultDLMbps <= 0 || gc.DefaultDLMbps > 1000 {
		gc.DefaultDLMbps = 5
	}
	if gc.DefaultULMbps <= 0 || gc.DefaultULMbps > 1000 {
		gc.DefaultULMbps = 2
	}
	if gc.DefaultQuotaMB < 0 || gc.DefaultQuotaMB > 1048576 {
		gc.DefaultQuotaMB = 1024
	}
	if gc.DefaultMins <= 0 || gc.DefaultMins > 10080 {
		gc.DefaultMins = 120
	}
	b, err := json.Marshal(gc)
	if err != nil {
		return err
	}
	return s.setMeta("guest_config", string(b))
}

func randomHexToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func (s *Store) CreateGuestSession(g GuestSession) (int64, error) {
	if g.QuotaMB < 0 || g.QuotaMB > 1048576 {
		return 0, fmt.Errorf("guest quota_mb out of range (0-1048576)")
	}
	if g.CreatedAt == 0 {
		g.CreatedAt = time.Now().Unix()
	}
	if g.StatusToken == "" {
		tok, err := randomHexToken(16)
		if err != nil {
			return 0, fmt.Errorf("failed generating session token: %w", err)
		}
		g.StatusToken = tok
	}
	res, err := s.db.Exec(`INSERT INTO guest_sessions(name,reason,mac,ip,status,dl_mbps,ul_mbps,quota_mb,used_bytes,created_at,expires_at,ended_at,end_reason,status_token)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.Name, g.Reason, normMAC(g.MAC), g.IP, g.Status, g.DLMbps, g.ULMbps, g.QuotaMB, g.UsedBytes, g.CreatedAt, g.ExpiresAt, g.EndedAt, g.EndReason, g.StatusToken)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FindOpenGuestByMAC(mac string) (GuestSession, bool) {
	var g GuestSession
	err := s.db.QueryRow(`SELECT id,name,reason,mac,ip,status,dl_mbps,ul_mbps,quota_mb,used_bytes,created_at,expires_at,ended_at,end_reason,status_token
		FROM guest_sessions WHERE mac=? AND status IN ('pending','active') ORDER BY id DESC LIMIT 1`, normMAC(mac)).
		Scan(&g.ID, &g.Name, &g.Reason, &g.MAC, &g.IP, &g.Status, &g.DLMbps, &g.ULMbps, &g.QuotaMB, &g.UsedBytes, &g.CreatedAt, &g.ExpiresAt, &g.EndedAt, &g.EndReason, &g.StatusToken)
	if err != nil {
		return GuestSession{}, false
	}
	return g, true
}

func (s *Store) ListGuestSessions(limit int) ([]GuestSession, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id,name,reason,mac,ip,status,dl_mbps,ul_mbps,quota_mb,used_bytes,created_at,expires_at,ended_at,end_reason
		FROM guest_sessions ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return []GuestSession{}, err
	}
	defer rows.Close()
	out := make([]GuestSession, 0)
	for rows.Next() {
		var g GuestSession
		if err := rows.Scan(&g.ID, &g.Name, &g.Reason, &g.MAC, &g.IP, &g.Status, &g.DLMbps, &g.ULMbps, &g.QuotaMB, &g.UsedBytes, &g.CreatedAt, &g.ExpiresAt, &g.EndedAt, &g.EndReason); err != nil {
			return out, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) ListActiveGuestSessions(now int64) ([]GuestSession, error) {
	rows, err := s.db.Query(`SELECT id,name,reason,mac,ip,status,dl_mbps,ul_mbps,quota_mb,used_bytes,created_at,expires_at,ended_at,end_reason
		FROM guest_sessions
		WHERE status='active' AND (expires_at=0 OR expires_at>?) AND (quota_mb<=0 OR (used_bytes / 1048576) < quota_mb)
		ORDER BY id DESC`, now)
	if err != nil {
		return []GuestSession{}, err
	}
	defer rows.Close()
	out := make([]GuestSession, 0)
	for rows.Next() {
		var g GuestSession
		if err := rows.Scan(&g.ID, &g.Name, &g.Reason, &g.MAC, &g.IP, &g.Status, &g.DLMbps, &g.ULMbps, &g.QuotaMB, &g.UsedBytes, &g.CreatedAt, &g.ExpiresAt, &g.EndedAt, &g.EndReason); err != nil {
			return out, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GetGuestByID(id int64) (GuestSession, error) {
	var g GuestSession
	err := s.db.QueryRow(`SELECT id,name,reason,mac,ip,status,dl_mbps,ul_mbps,quota_mb,used_bytes,created_at,expires_at,ended_at,end_reason,status_token
		FROM guest_sessions WHERE id=?`, id).
		Scan(&g.ID, &g.Name, &g.Reason, &g.MAC, &g.IP, &g.Status, &g.DLMbps, &g.ULMbps, &g.QuotaMB, &g.UsedBytes, &g.CreatedAt, &g.ExpiresAt, &g.EndedAt, &g.EndReason, &g.StatusToken)
	return g, err
}

func (s *Store) UpdateGuestStatus(id int64, status string, expiresAt int64, endReason string) error {
	ended := int64(0)
	if status == "denied" || status == "expired" || status == "kicked" {
		ended = time.Now().Unix()
	}
	_, err := s.db.Exec(`UPDATE guest_sessions SET status=?, expires_at=?, ended_at=?, end_reason=? WHERE id=?`, status, expiresAt, ended, endReason, id)
	return err
}

func (s *Store) AddGuestBytes(id int64, delta int64) error {
	if id <= 0 || delta <= 0 {
		return nil
	}
	_, err := s.db.Exec(`UPDATE guest_sessions SET used_bytes = used_bytes + ? WHERE id=? AND status='active'`, delta, id)
	return err
}

func (s *Store) ExpireGuests(now int64) int64 {
	tx, err := s.db.Begin()
	if err != nil {
		return 0
	}
	defer func() { _ = tx.Rollback() }()
	var total int64
	if res, err := tx.Exec(`UPDATE guest_sessions SET status='expired', ended_at=?, end_reason='time_limit' WHERE status='active' AND expires_at > 0 AND expires_at <= ?`, now, now); err == nil {
		n, _ := res.RowsAffected()
		total += n
	} else {
		return 0
	}
	if res, err := tx.Exec(`UPDATE guest_sessions SET status='expired', ended_at=?, end_reason='quota_limit' WHERE status='active' AND quota_mb > 0 AND (used_bytes / 1048576) >= quota_mb`, now); err == nil {
		n, _ := res.RowsAffected()
		total += n
	} else {
		return 0
	}
	// Prune ended guest sessions older than 30 days to keep SQLite compact.
	_, _ = tx.Exec(`DELETE FROM guest_sessions WHERE status IN ('expired','denied','kicked') AND ended_at > 0 AND ended_at < ?`, now-30*86400)
	if err := tx.Commit(); err != nil {
		return 0
	}
	return total
}

func (s *Store) GetAlertsConfig() (AlertsConfig, error) {
	raw, err := s.getMeta("alerts_config")
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultAlertsConfig(), nil
	}
	if err != nil {
		return DefaultAlertsConfig(), err
	}
	ac := DefaultAlertsConfig()
	if err := json.Unmarshal([]byte(raw), &ac); err != nil {
		return DefaultAlertsConfig(), err
	}
	return ac, nil
}

func (s *Store) SaveAlertsConfig(ac AlertsConfig) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var prevRaw string
	prev := DefaultAlertsConfig()
	if qerr := tx.QueryRow(`SELECT value FROM meta WHERE key='alerts_config'`).Scan(&prevRaw); qerr == nil {
		_ = json.Unmarshal([]byte(prevRaw), &prev)
	} else if !errors.Is(qerr, sql.ErrNoRows) {
		return qerr
	}
	ac.DiscordWebhook = strings.TrimSpace(ac.DiscordWebhook)
	ac.TelegramToken = strings.TrimSpace(ac.TelegramToken)
	ac.TelegramChatID = strings.TrimSpace(ac.TelegramChatID)
	if ac.ClearDiscord {
		ac.DiscordWebhook = ""
	} else if ac.DiscordWebhook == "" && prev.DiscordWebhook != "" {
		ac.DiscordWebhook = prev.DiscordWebhook
	}
	if ac.ClearTelegram {
		ac.TelegramToken = ""
	} else if ac.TelegramToken == "" && prev.TelegramToken != "" {
		ac.TelegramToken = prev.TelegramToken
	}
	ac.ClearDiscord = false
	ac.ClearTelegram = false
	ac.HasDiscord = ac.DiscordWebhook != ""
	ac.HasTelegram = ac.TelegramToken != ""
	b, err := json.Marshal(ac)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('alerts_config',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, string(b)); err != nil {
		return err
	}
	return tx.Commit()
}
