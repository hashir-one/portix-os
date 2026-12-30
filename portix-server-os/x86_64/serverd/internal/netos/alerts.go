package netos

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

func IsAllowedDiscordWebhook(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "discord.com", "discordapp.com", "canary.discord.com", "ptb.discord.com":
		return strings.HasPrefix(u.Path, "/api/webhooks/")
	}
	return false
}

// SendAlertWebhook dispatches a concise event notification to Discord and/or Telegram (if enabled).
// Never leaks webhook URLs or bot tokens in returned error messages.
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
	client := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var firstErr error
	if wh := strings.TrimSpace(cfg.DiscordWebhook); wh != "" {
		if !IsAllowedDiscordWebhook(wh) {
			firstErr = fmt.Errorf("discord webhook must be an https://discord.com/api/webhooks/ URL")
		} else {
			payload, _ := json.Marshal(map[string]string{"content": msg})
			resp, err := client.Post(wh, "application/json", bytes.NewReader(payload))
			if err != nil {
				firstErr = fmt.Errorf("discord delivery failed (network error)")
			} else {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					firstErr = fmt.Errorf("discord rejected alert (HTTP %d)", resp.StatusCode)
				}
			}
		}
	}
	if tok := strings.TrimSpace(cfg.TelegramToken); tok != "" && strings.TrimSpace(cfg.TelegramChatID) != "" {
		tgURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", tok)
		payload, _ := json.Marshal(map[string]string{"chat_id": strings.TrimSpace(cfg.TelegramChatID), "text": msg})
		resp, err := client.Post(tgURL, "application/json", bytes.NewReader(payload))
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("telegram delivery failed (network error)")
			}
		} else {
			bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
			_ = resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				if firstErr == nil {
					firstErr = fmt.Errorf("telegram rejected alert (HTTP %d)", resp.StatusCode)
				}
			} else {
				var tgResp struct {
					OK bool `json:"ok"`
				}
				if json.Unmarshal(bodyBytes, &tgResp) == nil && !tgResp.OK && firstErr == nil {
					firstErr = fmt.Errorf("telegram API returned ok=false")
				}
			}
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
