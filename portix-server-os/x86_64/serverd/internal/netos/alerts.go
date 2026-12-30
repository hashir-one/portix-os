package netos

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

var (
	discordWebhookPathRe = regexp.MustCompile(`^/api/webhooks/[0-9]+/[A-Za-z0-9_-]+$`)
	telegramTokenRe      = regexp.MustCompile(`^[0-9]{5,16}:[A-Za-z0-9_-]{20,100}$`)
	telegramChatIDRe     = regexp.MustCompile(`^(-?[0-9]{4,20}|@[A-Za-z0-9_]{5,32})$`)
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
	if p := u.Port(); p != "" && p != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "discord.com", "discordapp.com", "canary.discord.com", "ptb.discord.com":
		return discordWebhookPathRe.MatchString(u.Path)
	}
	return false
}

func IsValidTelegramToken(tok string) bool {
	return telegramTokenRe.MatchString(strings.TrimSpace(tok))
}

func IsValidTelegramChatID(id string) bool {
	return telegramChatIDRe.MatchString(strings.TrimSpace(id))
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// SendAlertWebhook dispatches a concise event notification to Discord and/or Telegram (if enabled).
// Never leaks webhook URLs or bot tokens, and suppresses @everyone/@here mass mentions.
func SendAlertWebhook(cfg store.AlertsConfig, eventKey, title, body string, demo bool) error {
	if !cfg.Enabled || !eventAllowed(cfg, eventKey) {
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
			firstErr = fmt.Errorf("discord webhook must be an https://discord.com/api/webhooks/<id>/<token> URL")
		} else {
			payload, _ := json.Marshal(map[string]any{
				"content":          truncateRunes(msg, 1990),
				"allowed_mentions": map[string]any{"parse": []string{}},
			})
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
		if !IsValidTelegramToken(tok) || !IsValidTelegramChatID(cfg.TelegramChatID) {
			if firstErr == nil {
				firstErr = fmt.Errorf("invalid telegram bot token or chat ID format")
			}
		} else {
			tgURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", tok)
			payload, _ := json.Marshal(map[string]string{
				"chat_id": strings.TrimSpace(cfg.TelegramChatID),
				"text":    truncateRunes(msg, 4080),
			})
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
					if err := json.Unmarshal(bodyBytes, &tgResp); err != nil {
						if firstErr == nil {
							firstErr = fmt.Errorf("telegram returned non-JSON response")
						}
					} else if !tgResp.OK && firstErr == nil {
						firstErr = fmt.Errorf("telegram API returned ok=false")
					}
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
		return false
	}
}
