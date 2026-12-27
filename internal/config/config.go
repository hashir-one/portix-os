package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	ModeLinux   = "linux"
	ModeAndroid = "android"

	DefaultPort         = 8443
	DefaultHost         = "127.0.0.1"
	DefaultDataDir      = "/etc/portix"
	DefaultDBPath       = "/etc/portix/panel.db"
	DefaultLogDir       = "/var/log/portix"
	DefaultAppsDir      = "/var/lib/portix/apps"
	DefaultADBAddr      = "127.0.0.1:5555"
	DefaultDockerVMRam  = 1024
	DefaultDockerVMCPUs = 2
	DefaultPortRangeMin = 8080
	DefaultPortRangeMax = 9000
	AppName             = "Portix"
	Version             = "1.0.0-android"
)

// DetectDefaultMode determines whether Portix is running on Linux VPS or Android.
func DetectDefaultMode() string {
	if m := os.Getenv("PORTIX_MODE"); m == ModeAndroid || m == ModeLinux {
		return m
	}
	if os.Getenv("TERMUX_VERSION") != "" || os.Getenv("ANDROID_ROOT") != "" {
		return ModeAndroid
	}
	return ModeLinux
}

func defaultDataDir(mode string) string {
	if d := os.Getenv("PORTIX_DATA_DIR"); d != "" {
		return d
	}
	if mode == ModeAndroid {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, ".portix")
		}
		return "/data/local/tmp/portix"
	}
	return DefaultDataDir
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Config holds the application configuration
type Config struct {
	mu sync.RWMutex

	// Runtime mode: "linux" or "android"
	Mode string `json:"mode"`

	// Server settings
	Host string `json:"host"`
	Port int    `json:"port"`

	// Allow direct IP access (emergency fallback)
	AllowDirectAccess bool `json:"allow_direct_access"`

	// Paths
	DataDir        string `json:"data_dir"`
	DBPath         string `json:"db_path"`
	LogDir         string `json:"log_dir"`
	AppsDir        string `json:"apps_dir"`
	CloudflaredBin    string `json:"cloudflared_bin"`
	DockerHost        string `json:"docker_host"`
	DockerMode        string `json:"docker_mode"`         // "auto" | "vm" | "remote" | "disabled"
	DockerVMRamMB     int    `json:"docker_vm_ram_mb"`    // default 1024 (768..1536)
	DockerVMCPUs      int    `json:"docker_vm_cpus"`      // default 2 (1..4)
	DockerVMAutoStart bool   `json:"docker_vm_autostart"` // default false
	QEMUBin           string `json:"qemu_bin"`
	DockerVMDir       string `json:"docker_vm_dir"`
	ADBAddr           string `json:"adb_addr"`

	// Port allocation range for hosted apps
	PortRangeMin int `json:"port_range_min"`
	PortRangeMax int `json:"port_range_max"`

	// JWT secret (auto-generated on first run)
	JWTSecret string `json:"jwt_secret"`

	// Session expiry in hours
	SessionExpiry int `json:"session_expiry"`

	// Cloudflare
	CloudflareAPIToken  string `json:"cloudflare_api_token"`
	CloudflareAccountID string `json:"cloudflare_account_id"`
	CloudflareZoneID    string `json:"cloudflare_zone_id"`
	CloudflareZoneName  string `json:"cloudflare_zone_name"`

	// Tunnel IDs
	PanelTunnelID string `json:"panel_tunnel_id"`
	AppsTunnelID  string `json:"apps_tunnel_id"`
	PanelDomain   string `json:"panel_domain"`
}

var (
	globalConfig *Config
	configOnce   sync.Once
	configErr    error
)

// DefaultConfig returns a Config with sensible defaults for the detected mode.
func DefaultConfig() *Config {
	mode := DetectDefaultMode()
	dataDir := defaultDataDir(mode)
	logDir := DefaultLogDir
	appsDir := DefaultAppsDir
	dockerVMDir := ""
	if mode == ModeAndroid {
		logDir = filepath.Join(dataDir, "logs")
		appsDir = filepath.Join(dataDir, "apps")
		dockerVMDir = filepath.Join(dataDir, "docker-vm")
	}
	return &Config{
		Mode:              mode,
		Host:              DefaultHost,
		Port:              DefaultPort,
		AllowDirectAccess: false,
		DataDir:           dataDir,
		DBPath:            getenv("PORTIX_DB_PATH", filepath.Join(dataDir, "panel.db")),
		LogDir:            getenv("PORTIX_LOG_DIR", logDir),
		AppsDir:           getenv("PORTIX_APPS_DIR", appsDir),
		CloudflaredBin:    getenv("PORTIX_CLOUDFLARED_BIN", "cloudflared"),
		DockerHost:        os.Getenv("PORTIX_DOCKER_HOST"),
		DockerMode:        getenv("PORTIX_DOCKER_MODE", "auto"),
		DockerVMRamMB:     DefaultDockerVMRam,
		DockerVMCPUs:      DefaultDockerVMCPUs,
		DockerVMAutoStart: false,
		QEMUBin:           os.Getenv("PORTIX_QEMU_BIN"),
		DockerVMDir:       getenv("PORTIX_DOCKER_VM_DIR", dockerVMDir),
		ADBAddr:           getenv("PORTIX_ADB_ADDR", DefaultADBAddr),
		PortRangeMin:      DefaultPortRangeMin,
		PortRangeMax:      DefaultPortRangeMax,
		SessionExpiry:     24,
	}
}

// applyEnvOverrides lets launcher wrappers (like the Android APK) override paths cleanly.
func (c *Config) applyEnvOverrides() {
	if m := os.Getenv("PORTIX_MODE"); m == ModeAndroid || m == ModeLinux {
		c.Mode = m
	}
	if v := os.Getenv("PORTIX_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := os.Getenv("PORTIX_DB_PATH"); v != "" {
		c.DBPath = v
	}
	if v := os.Getenv("PORTIX_LOG_DIR"); v != "" {
		c.LogDir = v
	}
	if v := os.Getenv("PORTIX_APPS_DIR"); v != "" {
		c.AppsDir = v
	}
	if v := os.Getenv("PORTIX_CLOUDFLARED_BIN"); v != "" {
		c.CloudflaredBin = v
	}
	if v := os.Getenv("PORTIX_DOCKER_HOST"); v != "" {
		c.DockerHost = v
	}
	if v := os.Getenv("PORTIX_DOCKER_MODE"); v != "" {
		c.DockerMode = v
	}
	if v := os.Getenv("PORTIX_QEMU_BIN"); v != "" {
		c.QEMUBin = v
	}
	if v := os.Getenv("PORTIX_DOCKER_VM_DIR"); v != "" {
		c.DockerVMDir = v
	}
	if v := os.Getenv("PORTIX_ADB_ADDR"); v != "" {
		c.ADBAddr = v
	}
	if c.DockerMode == "" {
		c.DockerMode = "auto"
	}
	if c.DockerVMRamMB < 512 || c.DockerVMRamMB > 4096 {
		c.DockerVMRamMB = DefaultDockerVMRam
	}
	if c.DockerVMCPUs < 1 || c.DockerVMCPUs > 6 {
		c.DockerVMCPUs = DefaultDockerVMCPUs
	}
	if c.Mode == ModeAndroid {
		if c.DBPath == DefaultDBPath || c.DBPath == "" {
			c.DBPath = filepath.Join(c.DataDir, "panel.db")
		}
		if c.LogDir == DefaultLogDir || c.LogDir == "" {
			c.LogDir = filepath.Join(c.DataDir, "logs")
		}
		if c.AppsDir == DefaultAppsDir || c.AppsDir == "" {
			c.AppsDir = filepath.Join(c.DataDir, "apps")
		}
		if c.DockerVMDir == "" {
			c.DockerVMDir = filepath.Join(c.DataDir, "docker-vm")
		}
		if c.CloudflaredBin == "" {
			c.CloudflaredBin = "cloudflared"
		}
		if c.ADBAddr == "" {
			c.ADBAddr = DefaultADBAddr
		}
	}
}

// Load reads configuration from the config file
func Load() (*Config, error) {
	cfg := DefaultConfig()
	configPath := filepath.Join(cfg.DataDir, "config.json")

	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			if err := cfg.Save(); err != nil {
				return nil, err
			}
			globalConfig = cfg
			return cfg, nil
		}
		return nil, err
	}

	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	cfg.applyEnvOverrides()

	globalConfig = cfg
	return cfg, nil
}

// Get returns the global config (call Load first)
func Get() *Config {
	configOnce.Do(func() {
		if globalConfig == nil {
			globalConfig, configErr = Load()
		}
	})
	if globalConfig == nil {
		return DefaultConfig()
	}
	return globalConfig
}

// Save writes the configuration to disk
func (c *Config) Save() error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.saveUnlocked()
}

func (c *Config) saveUnlocked() error {
	configPath := filepath.Join(c.DataDir, "config.json")
	if err := os.MkdirAll(c.DataDir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath, data, 0600)
}

// Update applies a modifier function to the config and saves
func (c *Config) Update(fn func(cfg *Config)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(c)
	return c.saveUnlocked()
}

// GetListenAddr returns "host:port"
func (c *Config) GetListenAddr() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.AllowDirectAccess {
		return "0.0.0.0:" + fmt.Sprintf("%d", c.Port)
	}
	return c.Host + ":" + fmt.Sprintf("%d", c.Port)
}

// EffectiveDockerHost returns the active Docker Engine endpoint based on mode and config.
func (c *Config) EffectiveDockerHost() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.Mode == ModeAndroid {
		switch c.DockerMode {
		case "disabled":
			return ""
		case "remote":
			if c.DockerHost != "" {
				return c.DockerHost
			}
			return os.Getenv("DOCKER_HOST")
		case "vm":
			return "tcp://127.0.0.1:2375"
		default: // "auto"
			if c.DockerHost != "" {
				return c.DockerHost
			}
			if env := os.Getenv("DOCKER_HOST"); env != "" {
				return env
			}
			return "tcp://127.0.0.1:2375"
		}
	}

	if c.DockerHost != "" {
		return c.DockerHost
	}
	if env := os.Getenv("DOCKER_HOST"); env != "" {
		return env
	}
	return "unix:///var/run/docker.sock"
}

