package netos

import (
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

// OnlineMACs returns MAC addresses with an active, unexpired lease in dnsmasq.leases.
func OnlineMACs(leasePath string, now time.Time) map[string]bool {
	out := map[string]bool{}
	if leasePath == "" {
		leasePath = "/var/lib/misc/dnsmasq.leases"
	}
	raw, err := os.ReadFile(leasePath)
	if err != nil {
		return out
	}
	nowUnix := now.Unix()
	for _, ln := range strings.Split(string(raw), "\n") {
		f := strings.Fields(ln)
		if len(f) < 4 {
			continue
		}
		exp, _ := strconv.ParseInt(f[0], 10, 64)
		if exp > 0 && exp <= nowUnix {
			continue
		}
		if hw, ok := isValidNonZeroMAC(f[1]); ok {
			out[strings.ToLower(hw.String())] = true
		}
	}
	return out
}

// SyncDnsmasqLeases reads dnsmasq.leases and upserts discovered LAN clients into SQLite
// WITHOUT overwriting user-configured names, static IPs, speed caps, quotas, or trust flags.
func SyncDnsmasqLeases(st *store.Store, leasePath string, demo bool) (bool, []store.Device) {
	if demo {
		return false, nil
	}
	if leasePath == "" {
		leasePath = "/var/lib/misc/dnsmasq.leases"
	}
	raw, err := os.ReadFile(leasePath)
	if err != nil {
		return false, nil
	}
	parsed := ParseDnsmasqLeases(string(raw))
	if len(parsed) == 0 {
		return false, nil
	}
	existing, _ := st.ListDevices()
	byMAC := make(map[string]store.Device, len(existing))
	for _, d := range existing {
		byMAC[strings.ToLower(d.MAC)] = d
	}
	now := time.Now().Unix()
	changed := false
	var newDevices []store.Device
	for _, lease := range parsed {
		mac := strings.ToLower(lease.MAC)
		if cur, ok := byMAC[mac]; ok {
			if cur.IP != lease.IP || (cur.Hostname == "" && lease.Hostname != "") {
				cur.IP = lease.IP
				if cur.Hostname == "" {
					cur.Hostname = lease.Hostname
				}
				if cur.Name == "" {
					cur.Name = lease.Hostname
				}
				cur.LastSeen = now
				cur.Online = true
				_ = st.UpsertDevice(cur)
				changed = true
			}
			continue
		}
		lease.LastSeen = now
		lease.Online = true
		lease.Trusted = true
		lease.QoSTier = "normal"
		lease.QuotaAction = "throttle_1m"
		if lease.Name == "" {
			lease.Name = lease.Hostname
		}
		if err := st.UpsertDevice(lease); err == nil {
			changed = true
			newDevices = append(newDevices, lease)
		}
	}
	return changed, newDevices
}

// CounterTracker computes reset-safe per-MAC & per-guest-session byte deltas from nftables `acct` chain JSON counters.
type CounterTracker struct {
	mu        sync.Mutex
	prev      map[string][2]int64 // mac -> [rxBytes, txBytes]
	prevGuest map[int64]int64     // guest session id -> total bytes
}

func NewCounterTracker() *CounterTracker {
	return &CounterTracker{
		prev:      map[string][2]int64{},
		prevGuest: map[int64]int64{},
	}
}

// ParseNftAcctJSON parses `nft -j list chain inet portix_netos acct` output into mac -> [rx, tx].
func ParseNftAcctJSON(raw []byte) map[string][2]int64 {
	res := map[string][2]int64{}
	var doc struct {
		NFTables []struct {
			Rule *struct {
				Comment string `json:"comment"`
				Expr    []struct {
					Counter *struct {
						Bytes int64 `json:"bytes"`
					} `json:"counter"`
				} `json:"expr"`
			} `json:"rule"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return res
	}
	for _, entry := range doc.NFTables {
		if entry.Rule == nil || entry.Rule.Comment == "" {
			continue
		}
		c := entry.Rule.Comment
		var mac string
		var isRx bool
		switch {
		case strings.HasPrefix(c, "rx_"):
			mac = strings.TrimPrefix(c, "rx_")
			isRx = true
		case strings.HasPrefix(c, "tx_"):
			mac = strings.TrimPrefix(c, "tx_")
		default:
			continue
		}
		if len(mac) == 12 {
			mac = mac[0:2] + ":" + mac[2:4] + ":" + mac[4:6] + ":" + mac[6:8] + ":" + mac[8:10] + ":" + mac[10:12]
		}
		var bytes int64
		for _, ex := range entry.Rule.Expr {
			if ex.Counter != nil {
				bytes = ex.Counter.Bytes
				break
			}
		}
		pair := res[mac]
		if isRx {
			pair[0] += bytes
		} else {
			pair[1] += bytes
		}
		res[mac] = pair
	}
	return res
}

// ParseNftGuestAcctJSON parses active guest session counters (`grx_<id>` / `gtx_<id>`) into id -> total bytes.
func ParseNftGuestAcctJSON(raw []byte) map[int64]int64 {
	res := map[int64]int64{}
	var doc struct {
		NFTables []struct {
			Rule *struct {
				Comment string `json:"comment"`
				Expr    []struct {
					Counter *struct {
						Bytes int64 `json:"bytes"`
					} `json:"counter"`
				} `json:"expr"`
			} `json:"rule"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return res
	}
	for _, entry := range doc.NFTables {
		if entry.Rule == nil || entry.Rule.Comment == "" {
			continue
		}
		c := entry.Rule.Comment
		var idStr string
		switch {
		case strings.HasPrefix(c, "grx_"):
			idStr = strings.TrimPrefix(c, "grx_")
		case strings.HasPrefix(c, "gtx_"):
			idStr = strings.TrimPrefix(c, "gtx_")
		default:
			continue
		}
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		for _, ex := range entry.Rule.Expr {
			if ex.Counter != nil {
				res[id] += ex.Counter.Bytes
				break
			}
		}
	}
	return res
}

// ApplyDeltas updates SQLite quotas from a counter snapshot (handles ruleset reload resets safely).
func (ct *CounterTracker) ApplyDeltas(st *store.Store, snap map[string][2]int64, now time.Time) (quotaCrossed []store.Device) {
	crossed, _ := ct.ApplyDeltasDetailed(st, snap, now)
	return crossed
}

// ApplyDeltasDetailed updates SQLite quotas and returns both hard-limit transitions (throttled/blocked)
// and soft 80% warning transitions separately so policy reload only runs when enforcement changes.
func (ct *CounterTracker) ApplyDeltasDetailed(st *store.Store, snap map[string][2]int64, now time.Time) (quotaCrossed, quotaWarned []store.Device) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	devs, _ := st.ListDevices()
	prevStates := map[string]string{}
	for _, d := range devs {
		prevStates[strings.ToLower(d.MAC)] = d.QuotaState
	}
	for mac, cur := range snap {
		old, seen := ct.prev[mac]
		ct.prev[mac] = cur
		if !seen {
			// Seed baseline on first read after daemon start so existing kernel counters aren't double-counted!
			continue
		}
		var rxD, txD int64
		if cur[0] >= old[0] {
			rxD = cur[0] - old[0]
		} else {
			rxD = cur[0] // counter reset after nft reload
		}
		if cur[1] >= old[1] {
			txD = cur[1] - old[1]
		} else {
			txD = cur[1]
		}
		if rxD > 0 || txD > 0 {
			_ = st.AddQuotaBytes(mac, rxD, txD, now)
		}
	}
	if len(snap) > 0 {
		updated, _ := st.ListDevices()
		for _, d := range updated {
			m := strings.ToLower(d.MAC)
			prev, ok := prevStates[m]
			if !ok || prev == d.QuotaState {
				continue
			}
			if d.QuotaState == "throttled" || d.QuotaState == "blocked" {
				quotaCrossed = append(quotaCrossed, d)
			} else if d.QuotaState == "warn" && prev == "ok" {
				quotaWarned = append(quotaWarned, d)
			}
		}
	}
	return quotaCrossed, quotaWarned
}

// ApplyGuestDeltas records reset-safe guest session traffic usage so guest quotas are enforced!
func (ct *CounterTracker) ApplyGuestDeltas(st *store.Store, snap map[int64]int64) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	active := map[int64]bool{}
	for id, cur := range snap {
		active[id] = true
		old, seen := ct.prevGuest[id]
		ct.prevGuest[id] = cur
		if !seen {
			continue
		}
		delta := cur - old
		if cur < old {
			delta = cur
		}
		if delta > 0 {
			_ = st.AddGuestBytes(id, delta)
		}
	}
	for id := range ct.prevGuest {
		if !active[id] {
			delete(ct.prevGuest, id)
		}
	}
}

// Sample reads live nft counters and persists both LAN device and Guest session quota deltas.
func (ct *CounterTracker) Sample(st *store.Store, demo bool) []store.Device {
	crossed, _ := ct.SampleDetailed(st, demo)
	return crossed
}

// SampleDetailed returns (hardCrossed, softWarned) devices and updates guest session counters.
func (ct *CounterTracker) SampleDetailed(st *store.Store, demo bool) (crossed, warned []store.Device) {
	if demo {
		return nil, nil
	}
	out, err := exec.Command("nft", "-j", "list", "chain", "inet", "portix_netos", "acct").Output()
	if err != nil {
		return nil, nil
	}
	ct.ApplyGuestDeltas(st, ParseNftGuestAcctJSON(out))
	return ct.ApplyDeltasDetailed(st, ParseNftAcctJSON(out), time.Now())
}
