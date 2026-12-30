package netos

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

// MaskAlerts returns a safe copy of AlertsConfig with webhook URL and bot token redacted!
func MaskAlerts(cfg store.AlertsConfig) store.AlertsConfig {
	cp := cfg
	if cp.DiscordWebhook != "" {
		cp.HasDiscord = true
		cp.DiscordWebhook = ""
	}
	if cp.TelegramToken != "" {
		cp.HasTelegram = true
		cp.TelegramToken = ""
	}
	return cp
}

// SendAlertWebhook dispatches a concise event notification to Discord and/or Telegram (if enabled).
func SendAlertWebhook(cfg store.AlertsConfig, eventKey, title, body string, demo bool) error {
	if !cfg.Enabled {
		return nil
	}
	if !eventAllowed(cfg, eventKey) {
		return nil
	}
	msg := fmt.Sprintf("[PortixOS] %s — %s", title, body)
	if demo {
		return nil
	}
	client := &http.Client{Timeout: 8 * time.Second}
	var firstErr error
	if cfg.DiscordWebhook != "" && strings.HasPrefix(cfg.DiscordWebhook, "https://") {
		payload, _ := json.Marshal(map[string]string{"content": msg})
		resp, err := client.Post(cfg.DiscordWebhook, "application/json", bytes.NewReader(payload))
		if err != nil {
			firstErr = err
		} else {
			_ = resp.Body.Close()
		}
	}
	if cfg.TelegramToken != "" && cfg.TelegramChatID != "" {
		url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", cfg.TelegramToken)
		payload, _ := json.Marshal(map[string]string{"chat_id": cfg.TelegramChatID, "text": msg})
		resp, err := client.Post(url, "application/json", bytes.NewReader(payload))
		if err != nil && firstErr == nil {
			firstErr = err
		} else if resp != nil {
			_ = resp.Body.Close()
		}
	}
	return firstErr
}

func eventAllowed(cfg store.AlertsConfig, key string) bool {
	switch key {
	case "test":
		return true
	case "isp":
		return cfg.OnISP
	case "new_device":
		return cfg.OnNewDevice
	case "quota":
		return cfg.OnQuota
	case "guest":
		return cfg.OnGuest
	case "battery":
		return cfg.OnBattery
	case "tunnel":
		return cfg.OnTunnel
	default:
		return true
	}
}
