package netos

import (
	"context"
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
// Respects cfg.QuarantineUnknown, avoids duplicate IP collisions, and aborts safely on DB read errors.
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
	nowTime := time.Now()
	vlans, _ := st.ListVLANs()
	parsed := ParseDnsmasqLeasesAt(string(raw), nowTime, vlans)
	if len(parsed) == 0 {
		return false, nil
	}
	cfg, cerr := st.GetConfig()
	if cerr != nil {
		return false, nil
	}
	existing, lerr := st.ListDevices()
	if lerr != nil {
		// CRITICAL: never treat a DB read error as empty device list (would overwrite user policies!).
		return false, nil
	}
	byMAC := make(map[string]store.Device, len(existing))
	byIP := make(map[string][]string, len(existing))
	for _, d := range existing {
		m := strings.ToLower(d.MAC)
		byMAC[m] = d
		if d.IP != "" {
			byIP[d.IP] = append(byIP[d.IP], m)
		}
	}
	now := nowTime.Unix()
	changed := false
	var newDevices []store.Device
	for _, lease := range parsed {
		mac := strings.ToLower(lease.MAC)
		// Clear stale dynamic IP ownership from other non-static devices so duplicate IPs never double-count or block the wrong host!
		for _, otherMAC := range byIP[lease.IP] {
			if otherMAC == mac {
				continue
			}
			if other, ok := byMAC[otherMAC]; ok && !other.StaticIP && other.IP == lease.IP {
				other.IP = ""
				_ = st.UpsertDevice(other)
				byMAC[otherMAC] = other
				changed = true
			}
		}
		if cur, ok := byMAC[mac]; ok {
			needSave := false
			if cur.IP != lease.IP {
				cur.IP = lease.IP
				needSave = true
			}
			if cur.Hostname == "" && lease.Hostname != "" {
				cur.Hostname = lease.Hostname
				needSave = true
			}
			if cur.Name == "" && lease.Hostname != "" {
				cur.Name = lease.Hostname
				needSave = true
			}
			if cur.VLANID == 0 || (lease.VLANID > 1 && cur.VLANID != lease.VLANID) {
				cur.VLANID = lease.VLANID
				needSave = true
			}
			if !cur.Online || now-cur.LastSeen > 60 {
				cur.LastSeen = now
				cur.Online = true
				_ = st.UpsertDevice(cur)
				byMAC[mac] = cur
			}
			if needSave {
				cur.LastSeen = now
				cur.Online = true
				_ = st.UpsertDevice(cur)
				byMAC[mac] = cur
				changed = true
			}
			byIP[lease.IP] = []string{mac}
			continue
		}
		if st.IsDeletedMAC(mac) {
			// Do not resurrect explicitly deleted devices while their old lease sits on disk.
			continue
		}
		lease.LastSeen = now
		lease.Online = true
		lease.Trusted = !cfg.QuarantineUnknown
		lease.QoSTier = "normal"
		lease.QuotaAction = "throttle_1m"
		if lease.Name == "" {
			lease.Name = lease.Hostname
		}
		if err := st.UpsertDevice(lease); err == nil {
			byMAC[mac] = lease
			byIP[lease.IP] = []string{mac}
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
						Bytes uint64 `json:"bytes"`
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
		var bytes uint64
		for _, ex := range entry.Rule.Expr {
			if ex.Counter != nil {
				bytes = ex.Counter.Bytes
				break
			}
		}
		const maxInt64 = uint64(^uint64(0) >> 1)
		if bytes > maxInt64 {
			bytes = maxInt64
		}
		pair := res[mac]
		if isRx {
			pair[0] += int64(bytes)
		} else {
			pair[1] += int64(bytes)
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
						Bytes uint64 `json:"bytes"`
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
		const maxInt64 = uint64(^uint64(0) >> 1)
		for _, ex := range entry.Rule.Expr {
			if ex.Counter != nil {
				b := ex.Counter.Bytes
				if b > maxInt64 {
					b = maxInt64
				}
				res[id] += int64(b)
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

// ApplyDeltasDetailed updates SQLite quotas and returns true quota hard-limit transitions and 80% warnings.
func (ct *CounterTracker) ApplyDeltasDetailed(st *store.Store, snap map[string][2]int64, now time.Time) (quotaCrossed, quotaWarned []store.Device) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	devs, err := st.ListDevices()
	if err != nil {
		return nil, nil
	}
	prevStates := map[string]string{}
	for _, d := range devs {
		prevStates[strings.ToLower(d.MAC)] = d.QuotaState
	}
	activeMACs := map[string]bool{}
	for mac, cur := range snap {
		activeMACs[mac] = true
		old, seen := ct.prev[mac]
		ct.prev[mac] = cur
		if !seen {
			// Fresh baseline avoids double-counting pre-existing kernel counters on daemon restart.
			continue
		}
		var rxD, txD int64
		if cur[0] >= old[0] {
			rxD = cur[0] - old[0]
		} else {
			rxD = cur[0]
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
	for mac := range ct.prev {
		if !activeMACs[mac] {
			delete(ct.prev, mac)
		}
	}
	if len(snap) > 0 {
		updated, err := st.ListDevices()
		if err != nil {
			return nil, nil
		}
		for _, d := range updated {
			if d.Blocked || d.IsAdmin || d.PauseUntil > now.Unix() {
				continue // avoid mislabeling manual blocks/pauses as quota exhaustion!
			}
			m := strings.ToLower(d.MAC)
			prev, ok := prevStates[m]
			if !ok || prev == d.QuotaState {
				continue
			}
			// Recompute quota state using same `now` snapshot to prevent midnight drift.
			qs := store.ComputeQuotaState(d, now)
			if qs == "throttled" || qs == "blocked" {
				d.QuotaState = qs
				quotaCrossed = append(quotaCrossed, d)
			} else if qs == "warn" && prev == "ok" {
				d.QuotaState = qs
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nft", "-j", "list", "chain", "inet", "portix_netos", "acct").Output()
	if err != nil {
		return nil, nil
	}
	ct.ApplyGuestDeltas(st, ParseNftGuestAcctJSON(out))
	return ct.ApplyDeltasDetailed(st, ParseNftAcctJSON(out), time.Now())
}
