package netos

import (
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"
)

type WatchdogState struct {
	ModemOK     bool      `json:"modem_ok"`
	ModemMs     float64   `json:"modem_ms"`
	InternetOK  bool      `json:"internet_ok"`
	InternetMs  float64   `json:"internet_ms"`
	LossPct     float64   `json:"loss_pct"`
	Status      string    `json:"status"` // online | isp_down | modem_down | checking
	FailCount   int       `json:"fail_count"`
	Failover    bool      `json:"failover_active"`
	BackupIFace string    `json:"backup_iface"`
	UpdatedAt   int64     `json:"updated_at"`
	HistoryMs   []float64 `json:"history_ms"`
}

type WANWatchdog struct {
	mu   sync.Mutex
	st   WatchdogState
	demo bool
}

func NewWANWatchdog(demo bool) *WANWatchdog {
	w := &WANWatchdog{demo: demo}
	if demo {
		w.st = WatchdogState{
			ModemOK: true, ModemMs: 1.4,
			InternetOK: true, InternetMs: 14.2,
			LossPct: 0, Status: "online",
			UpdatedAt: time.Now().Unix(),
			HistoryMs: []float64{13.1, 14.8, 12.9, 15.0, 14.2, 13.7, 16.1, 14.0, 13.4, 14.5, 14.1, 14.2},
		}
	} else {
		w.st = WatchdogState{Status: "checking", HistoryMs: []float64{}}
	}
	return w
}

func (w *WANWatchdog) Status() WatchdogState {
	w.mu.Lock()
	defer w.mu.Unlock()
	cp := w.st
	cp.HistoryMs = append([]float64(nil), w.st.HistoryMs...)
	return cp
}

var pingTimeRe = regexp.MustCompile(`time[=<]([0-9.]+)\s*ms`)

func pingOne(host string) (ok bool, ms float64) {
	if net.ParseIP(host) == nil {
		return false, 0
	}
	out, err := exec.Command("ping", "-c", "1", "-W", "2", host).CombinedOutput()
	if err != nil {
		return false, 0
	}
	if m := pingTimeRe.FindStringSubmatch(string(out)); len(m) == 2 {
		v, _ := strconv.ParseFloat(m[1], 64)
		return true, v
	}
	return true, 1.0
}

// Probe samples modem vs. public DNS latency and returns (changedDown, recovered, state).
func (w *WANWatchdog) Probe(upstreamGW string, autoFailover bool) (wentDown, recovered bool, st WatchdogState) {
	if w.demo {
		return false, false, w.Status()
	}
	modOK, modMs := false, 0.0
	if upstreamGW != "" && net.ParseIP(upstreamGW) != nil {
		modOK, modMs = pingOne(upstreamGW)
	}
	inetOK, inetMs := pingOne("1.1.1.1")
	if !inetOK {
		inetOK, inetMs = pingOne("8.8.8.8")
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	prevStatus := w.st.Status
	w.st.ModemOK, w.st.ModemMs = modOK, modMs
	w.st.InternetOK, w.st.InternetMs = inetOK, inetMs
	w.st.UpdatedAt = time.Now().Unix()

	if inetOK {
		w.st.FailCount = 0
		w.st.LossPct = 0
		w.st.Status = "online"
		w.st.HistoryMs = append(w.st.HistoryMs, inetMs)
		if len(w.st.HistoryMs) > 24 {
			w.st.HistoryMs = w.st.HistoryMs[len(w.st.HistoryMs)-24:]
		}
		if prevStatus == "isp_down" || prevStatus == "modem_down" {
			recovered = true
		}
		w.st.Failover = false
		w.st.BackupIFace = ""
	} else {
		w.st.FailCount++
		w.st.LossPct = 100
		if upstreamGW != "" && !modOK {
			w.st.Status = "modem_down"
		} else {
			w.st.Status = "isp_down"
		}
		if w.st.FailCount == 3 && prevStatus != "isp_down" && prevStatus != "modem_down" {
			wentDown = true
		}
		if autoFailover && w.st.FailCount >= 3 {
			if bk := findBackupWAN(); bk != "" {
				w.st.Failover = true
				w.st.BackupIFace = bk
			}
		}
	}
	return wentDown, recovered, w.st
}

func findBackupWAN() string {
	for _, cand := range []string{"usb0", "rndis0", "wlan0", "wwan0"} {
		ifc, err := net.InterfaceByName(cand)
		if err != nil || (ifc.Flags&net.FlagUp) == 0 {
			continue
		}
		if addrs, err := ifc.Addrs(); err == nil {
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
					return cand
				}
			}
		}
	}
	return ""
}

func (w WatchdogState) Summary() string {
	switch w.Status {
	case "online":
		return fmt.Sprintf("WAN OK (%.1f ms)", w.InternetMs)
	case "isp_down":
		return "Modem OK · ISP fiber unreachable"
	case "modem_down":
		return "Upstream modem unreachable"
	default:
		return "Checking WAN..."
	}
}
