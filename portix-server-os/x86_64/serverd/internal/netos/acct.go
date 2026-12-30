package netos

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/hashir-one/portix-os/portix-server-os/x86_64/serverd/internal/store"
)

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

// CounterTracker computes reset-safe per-MAC byte deltas from nftables `acct` chain JSON counters.
type CounterTracker struct {
	mu   sync.Mutex
	prev map[string][2]int64 // mac -> [rxBytes, txBytes]
}

func NewCounterTracker() *CounterTracker {
	return &CounterTracker{prev: map[string][2]int64{}}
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

// ApplyDeltas updates SQLite quotas from a counter snapshot (handles ruleset reload resets safely).
func (ct *CounterTracker) ApplyDeltas(st *store.Store, snap map[string][2]int64, now time.Time) (quotaCrossed []store.Device) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	devs, _ := st.ListDevices()
	prevStates := map[string]string{}
	for _, d := range devs {
		prevStates[strings.ToLower(d.MAC)] = d.QuotaState
	}
	for mac, cur := range snap {
		old, seen := ct.prev[mac]
		var rxD, txD int64
		if seen {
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
		} else {
			rxD, txD = cur[0], cur[1]
		}
		ct.prev[mac] = cur
		if rxD > 0 || txD > 0 {
			_ = st.AddQuotaBytes(mac, rxD, txD, now)
		}
	}
	if len(snap) > 0 {
		updated, _ := st.ListDevices()
		for _, d := range updated {
			m := strings.ToLower(d.MAC)
			if prev, ok := prevStates[m]; ok && prev != d.QuotaState && (d.QuotaState == "throttled" || d.QuotaState == "blocked") {
				quotaCrossed = append(quotaCrossed, d)
			}
		}
	}
	return quotaCrossed
}

// Sample reads live nft counters and persists quota deltas.
func (ct *CounterTracker) Sample(st *store.Store, demo bool) []store.Device {
	if demo {
		return nil
	}
	out, err := exec.Command("nft", "-j", "list", "chain", "inet", "portix_netos", "acct").Output()
	if err != nil {
		return nil
	}
	return ct.ApplyDeltas(st, ParseNftAcctJSON(out), time.Now())
}
