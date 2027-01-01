package alerts

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultSMTPHost       = "smtp.gmail.com"
	DefaultSMTPPort       = 465
	DefaultLowBatPct      = 20
	DefaultCritBatPct     = 10
	DefaultHighTempC      = 45
	DefaultTunnelGraceSec = 120
	DefaultCooldownMin    = 30
	DefaultStatusPath     = "/run/portix-alerts-status.json"
)

// Config holds persisted Gmail SMTP alert settings (stored 0600 on disk).
type Config struct {
	Enabled        bool   `json:"enabled"`
	SMTPHost       string `json:"smtp_host"`
	SMTPPort       int    `json:"smtp_port"`
	GmailAddress   string `json:"gmail_address"`
	AppPasswordEnc string `json:"app_password_enc"`
	RecipientEmail string `json:"recipient_email"`
	LowBatPct      int    `json:"low_bat_pct"`
	CritBatPct     int    `json:"crit_bat_pct"`
	HighTempC      int    `json:"high_temp_c"`
	TunnelGraceSec int    `json:"tunnel_grace_sec"`
	CooldownMin    int    `json:"cooldown_min"`
	NotifyLowBat   bool   `json:"notify_low_bat"`
	NotifyTunnel   bool   `json:"notify_tunnel"`
	NotifyRecovery bool   `json:"notify_recovery"`
	NotifyThermal  bool   `json:"notify_thermal"`
}

// ConfigView is the API-safe representation that never exposes the App Password.
type ConfigView struct {
	Enabled        bool   `json:"enabled"`
	SMTPHost       string `json:"smtp_host"`
	SMTPPort       int    `json:"smtp_port"`
	GmailAddress   string `json:"gmail_address"`
	HasAppPassword bool   `json:"has_app_password"`
	RecipientEmail string `json:"recipient_email"`
	LowBatPct      int    `json:"low_bat_pct"`
	CritBatPct     int    `json:"crit_bat_pct"`
	HighTempC      int    `json:"high_temp_c"`
	TunnelGraceSec int    `json:"tunnel_grace_sec"`
	CooldownMin    int    `json:"cooldown_min"`
	NotifyLowBat   bool   `json:"notify_low_bat"`
	NotifyTunnel   bool   `json:"notify_tunnel"`
	NotifyRecovery bool   `json:"notify_recovery"`
	NotifyThermal  bool   `json:"notify_thermal"`
}

// DefaultConfig returns sensible defaults for unattended J5 Prime operation.
func DefaultConfig() Config {
	return Config{
		Enabled:        false,
		SMTPHost:       DefaultSMTPHost,
		SMTPPort:       DefaultSMTPPort,
		LowBatPct:      DefaultLowBatPct,
		CritBatPct:     DefaultCritBatPct,
		HighTempC:      DefaultHighTempC,
		TunnelGraceSec: DefaultTunnelGraceSec,
		CooldownMin:    DefaultCooldownMin,
		NotifyLowBat:   true,
		NotifyTunnel:   true,
		NotifyRecovery: true,
		NotifyThermal:  true,
	}
}

func (c Config) Sanitized() ConfigView {
	return ConfigView{
		Enabled:        c.Enabled,
		SMTPHost:       c.SMTPHost,
		SMTPPort:       c.SMTPPort,
		GmailAddress:   c.GmailAddress,
		HasAppPassword: c.AppPasswordEnc != "",
		RecipientEmail: c.RecipientEmail,
		LowBatPct:      c.LowBatPct,
		CritBatPct:     c.CritBatPct,
		HighTempC:      c.HighTempC,
		TunnelGraceSec: c.TunnelGraceSec,
		CooldownMin:    c.CooldownMin,
		NotifyLowBat:   c.NotifyLowBat,
		NotifyTunnel:   c.NotifyTunnel,
		NotifyRecovery: c.NotifyRecovery,
		NotifyThermal:  c.NotifyThermal,
	}
}

func StripWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func normalizeEmail(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("invalid characters in email address")
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return "", fmt.Errorf("invalid email address: %q", s)
	}
	return addr.Address, nil
}

// Validate normalizes defaults and verifies fields before persisting.
func (c *Config) Validate() error {
	c.SMTPHost = strings.TrimSpace(c.SMTPHost)
	if c.SMTPHost == "" {
		c.SMTPHost = DefaultSMTPHost
	}
	if strings.ContainsAny(c.SMTPHost, " \t\r\n\x00/:") {
		return errors.New("smtp_host must be a plain hostname (e.g. smtp.gmail.com)")
	}
	if c.SMTPPort == 0 {
		c.SMTPPort = DefaultSMTPPort
	}
	if c.SMTPPort != 465 && c.SMTPPort != 587 {
		return errors.New("smtp_port must be 465 (TLS) or 587 (STARTTLS)")
	}

	gmail, err := normalizeEmail(c.GmailAddress)
	if err != nil {
		return fmt.Errorf("gmail_address: %w", err)
	}
	c.GmailAddress = gmail

	recip, err := normalizeEmail(c.RecipientEmail)
	if err != nil {
		return fmt.Errorf("recipient_email: %w", err)
	}
	if recip == "" {
		recip = c.GmailAddress
	}
	c.RecipientEmail = recip

	if c.LowBatPct < 5 || c.LowBatPct > 50 {
		return errors.New("low_bat_pct must be between 5 and 50")
	}
	if c.CritBatPct < 3 || c.CritBatPct > 30 {
		return errors.New("crit_bat_pct must be between 3 and 30")
	}
	if c.CritBatPct >= c.LowBatPct {
		return errors.New("crit_bat_pct must be less than low_bat_pct")
	}
	if c.HighTempC < 38 || c.HighTempC > 55 {
		return errors.New("high_temp_c must be between 38 and 55")
	}
	if c.TunnelGraceSec < 60 || c.TunnelGraceSec > 600 {
		return errors.New("tunnel_grace_sec must be between 60 and 600")
	}
	if c.CooldownMin < 5 || c.CooldownMin > 180 {
		return errors.New("cooldown_min must be between 5 and 180")
	}
	if c.Enabled {
		if c.GmailAddress == "" {
			return errors.New("gmail_address is required when alerts are enabled")
		}
		if c.RecipientEmail == "" {
			return errors.New("recipient_email is required when alerts are enabled")
		}
		if c.AppPasswordEnc == "" {
			return errors.New("Google App Password is required when alerts are enabled")
		}
	}
	return nil
}

func deriveAlertKey(dataDir, jwtSecret string) ([]byte, error) {
	secret := strings.TrimSpace(jwtSecret)
	if secret == "" {
		keyPath := filepath.Join(dataDir, ".alerts-key")
		if b, err := os.ReadFile(keyPath); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
			secret = strings.TrimSpace(string(b))
		} else {
			buf := make([]byte, 32)
			if _, err := rand.Read(buf); err != nil {
				return nil, fmt.Errorf("generate alerts key: %w", err)
			}
			secret = hex.EncodeToString(buf)
			if err := writeFileAtomic(keyPath, []byte(secret+"\n"), 0600); err != nil {
				return nil, err
			}
		}
	}
	sum := sha256.Sum256([]byte("portix-alerts-v1:" + secret))
	return sum[:], nil
}

func EncryptSecret(key []byte, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func DecryptSecret(key []byte, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode app password: %w", err)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return "", errors.New("encrypted app password truncated")
	}
	plain, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("failed to decrypt app password (re-enter in Settings)")
	}
	return string(plain), nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	_ = os.Chmod(tmp, perm)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func loadConfigFile(path string) (Config, error) {
	cfg := DefaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return DefaultConfig(), err
	}
	if cfg.SMTPHost == "" {
		cfg.SMTPHost = DefaultSMTPHost
	}
	if cfg.SMTPPort == 0 {
		cfg.SMTPPort = DefaultSMTPPort
	}
	if cfg.LowBatPct == 0 {
		cfg.LowBatPct = DefaultLowBatPct
	}
	if cfg.CritBatPct == 0 {
		cfg.CritBatPct = DefaultCritBatPct
	}
	if cfg.HighTempC == 0 {
		cfg.HighTempC = DefaultHighTempC
	}
	if cfg.TunnelGraceSec == 0 {
		cfg.TunnelGraceSec = DefaultTunnelGraceSec
	}
	if cfg.CooldownMin == 0 {
		cfg.CooldownMin = DefaultCooldownMin
	}
	return cfg, nil
}

func saveConfigFile(path string, cfg Config) error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(b, '\n'), 0600)
}
