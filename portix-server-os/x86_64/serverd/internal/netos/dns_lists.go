package netos

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const adblockHostsPath = "/etc/portix/dns-blocklist.hosts"
const adblockDefaultURL = "https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts"

var appCategoryDomains = map[string][]string{
	"youtube": {"youtube.com", "googlevideo.com", "youtu.be", "ytimg.com"},
	"social":  {"instagram.com", "facebook.com", "fbcdn.net", "tiktok.com", "tiktokcdn.com", "twitter.com", "x.com", "snapchat.com"},
	"gaming":  {"steampowered.com", "steamcommunity.com", "epicgames.com", "riotgames.com", "roblox.com", "minecraft.net"},
	"adult":   {"pornhub.com", "xvideos.com", "xnxx.com", "redtube.com", "xhamster.com", "onlyfans.com"},
}

var (
	adblockPauseMu    sync.Mutex
	adblockPauseUntil int64
)

func PauseAdblock(minutes int) int64 {
	adblockPauseMu.Lock()
	defer adblockPauseMu.Unlock()
	if minutes <= 0 {
		adblockPauseUntil = 0
		return 0
	}
	if minutes > 10080 {
		minutes = 10080
	}
	adblockPauseUntil = time.Now().Add(time.Duration(minutes) * time.Minute).Unix()
	return adblockPauseUntil
}

func IsAdblockPaused() bool {
	adblockPauseMu.Lock()
	defer adblockPauseMu.Unlock()
	return adblockPauseUntil > time.Now().Unix()
}

func AdblockPauseRemaining() int64 {
	adblockPauseMu.Lock()
	defer adblockPauseMu.Unlock()
	rem := adblockPauseUntil - time.Now().Unix()
	if rem < 0 {
		return 0
	}
	return rem
}

// ExpandAppBlockDomains returns sorted deduplicated domains for enabled one-tap app categories.
func ExpandAppBlockDomains(categories []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, cat := range categories {
		key := strings.ToLower(strings.TrimSpace(cat))
		for _, d := range appCategoryDomains[key] {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	sort.Strings(out)
	return out
}

type AdblockStatus struct {
	Enabled      bool  `json:"enabled"`
	Paused       bool  `json:"paused"`
	PauseSeconds int64 `json:"pause_seconds"`
	EntryCount   int   `json:"entry_count"`
	UpdatedAt    int64 `json:"updated_at"`
}

func GetAdblockStatus(enabled bool, demo bool) AdblockStatus {
	st := AdblockStatus{
		Enabled:      enabled,
		Paused:       IsAdblockPaused(),
		PauseSeconds: AdblockPauseRemaining(),
	}
	if demo {
		st.EntryCount = 14820
		st.UpdatedAt = time.Now().Add(-3 * time.Hour).Unix()
		return st
	}
	info, err := os.Stat(adblockHostsPath)
	if err != nil {
		return st
	}
	st.UpdatedAt = info.ModTime().Unix()
	raw, err := os.ReadFile(adblockHostsPath)
	if err != nil {
		return st
	}
	count := 0
	for _, ln := range strings.Split(string(raw), "\n") {
		ln = strings.TrimSpace(ln)
		if strings.HasPrefix(ln, "0.0.0.0 ") {
			count++
		}
	}
	st.EntryCount = count
	return st
}

// UpdateAdblockList fetches a clean StevenBlack-style hosts file safely (bounded to 8 MB).
func UpdateAdblockList(sourceURL string, demo bool) (int, error) {
	if demo {
		return 15420, nil
	}
	if strings.TrimSpace(sourceURL) == "" {
		sourceURL = adblockDefaultURL
	}
	u, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return 0, fmt.Errorf("adblock list URL must use https://")
	}
	// Block private/loopback/link-local targets (SSRF guard)
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, serr := net.SplitHostPort(addr)
			if serr != nil {
				return nil, serr
			}
			ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
			if lerr != nil || len(ips) == 0 {
				return nil, fmt.Errorf("failed resolving host")
			}
			for _, ip := range ips {
				if ip.IP.IsLoopback() || ip.IP.IsPrivate() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsLinkLocalMulticast() || ip.IP.IsUnspecified() {
					return nil, fmt.Errorf("blocked private adblock source address")
				}
			}
			d := &net.Dialer{Timeout: 8 * time.Second}
			return d.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}
	client := &http.Client{
		Timeout:   20 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || req.URL.Scheme != "https" {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	resp, err := client.Get(u.String())
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return 0, err
	}
	var out strings.Builder
	out.WriteString("# PortixOS Server Adblock Blocklist (auto-sanitized)\n")
	count := 0
	for _, ln := range strings.Split(string(raw), "\n") {
		f := strings.Fields(ln)
		if len(f) < 2 || (f[0] != "0.0.0.0" && f[0] != "127.0.0.1") {
			continue
		}
		dom := strings.ToLower(strings.TrimSpace(f[1]))
		if dom == "localhost" || dom == "0.0.0.0" || !safeDomainRe.MatchString(dom) {
			continue
		}
		out.WriteString("0.0.0.0 ")
		out.WriteString(dom)
		out.WriteByte('\n')
		count++
	}
	if count == 0 {
		return 0, fmt.Errorf("no valid block entries found in list")
	}
	_ = os.MkdirAll("/etc/portix", 0750)
	if err := os.WriteFile(adblockHostsPath+".tmp", []byte(out.String()), 0644); err != nil {
		return 0, err
	}
	if err := os.Rename(adblockHostsPath+".tmp", adblockHostsPath); err != nil {
		return 0, err
	}
	return count, nil
}
