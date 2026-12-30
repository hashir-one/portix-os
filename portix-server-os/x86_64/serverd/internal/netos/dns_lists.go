package netos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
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
	adblockUpdateMu   sync.Mutex
	blockedSSRFNets   = func() []netip.Prefix {
		raw := []string{
			"0.0.0.0/8",
			"10.0.0.0/8",
			"100.64.0.0/10",
			"127.0.0.0/8",
			"169.254.0.0/16",
			"172.16.0.0/12",
			"192.0.0.0/24",
			"192.0.2.0/24",
			"192.168.0.0/16",
			"198.18.0.0/15",
			"198.51.100.0/24",
			"203.0.113.0/24",
			"224.0.0.0/4",
			"240.0.0.0/4",
			"::/128",
			"::1/128",
			"64:ff9b::/96",
			"2001::/32",
			"2002::/16",
			"fc00::/7",
			"fe80::/10",
			"ff00::/8",
		}
		out := make([]netip.Prefix, 0, len(raw))
		for _, s := range raw {
			if p, err := netip.ParsePrefix(s); err == nil {
				out = append(out, p)
			}
		}
		return out
	}()
)

func isBlockedSSRFIp(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, p := range blockedSSRFNets {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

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
	f, err := os.Open(adblockHostsPath)
	if err != nil {
		return st
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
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

// UpdateAdblockList fetches a clean StevenBlack-style hosts file safely (bounded to 8 MiB, strict SSRF protection).
func UpdateAdblockList(sourceURL string, demo bool) (int, error) {
	if demo {
		return 15420, nil
	}
	adblockUpdateMu.Lock()
	defer adblockUpdateMu.Unlock()
	if strings.TrimSpace(sourceURL) == "" {
		sourceURL = adblockDefaultURL
	}
	u, err := url.Parse(strings.TrimSpace(sourceURL))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return 0, fmt.Errorf("adblock list URL must use https://")
	}
	tr := &http.Transport{
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, serr := net.SplitHostPort(addr)
			if serr != nil {
				return nil, serr
			}
			ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
			if lerr != nil || len(ips) == 0 {
				return nil, fmt.Errorf("failed resolving host")
			}
			allowed := make([]net.IPAddr, 0, len(ips))
			for _, ip := range ips {
				if isBlockedSSRFIp(ip.IP) {
					return nil, fmt.Errorf("blocked non-public adblock source address")
				}
				allowed = append(allowed, ip)
			}
			d := &net.Dialer{Timeout: 8 * time.Second}
			var lastErr error
			for _, ip := range allowed {
				conn, derr := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		},
	}
	client := &http.Client{
		Timeout:   20 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" || req.URL.Hostname() == "" || req.URL.User != nil {
				return errors.New("redirect target must be a clean https:// URL")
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
	const maxListBytes = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxListBytes+1))
	if err != nil {
		return 0, err
	}
	if len(raw) > maxListBytes {
		return 0, fmt.Errorf("adblock list exceeds 8 MiB limit")
	}
	var out strings.Builder
	out.WriteString("# PortixOS Server Adblock Blocklist (auto-sanitized)\n")
	seenDom := map[string]bool{}
	count := 0
	for _, ln := range strings.Split(string(raw), "\n") {
		f := strings.Fields(ln)
		if len(f) < 2 || (f[0] != "0.0.0.0" && f[0] != "127.0.0.1") {
			continue
		}
		dom := strings.ToLower(strings.TrimSpace(f[1]))
		if isReservedLocalDomain(dom) || dom == "0.0.0.0" || !IsSafeDomain(dom) || seenDom[dom] {
			continue
		}
		seenDom[dom] = true
		out.WriteString("0.0.0.0 ")
		out.WriteString(dom)
		out.WriteByte('\n')
		count++
	}
	if count == 0 {
		return 0, fmt.Errorf("no valid block entries found in list")
	}
	_ = os.MkdirAll("/etc/portix", 0755)
	tmp, err := os.CreateTemp("/etc/portix", ".dns-blocklist-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(out.String()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return 0, err
	}
	_ = tmp.Chmod(0644)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Rename(tmpPath, adblockHostsPath); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	return count, nil
}
