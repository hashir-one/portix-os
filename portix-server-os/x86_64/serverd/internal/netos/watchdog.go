package netos

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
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
	mu          sync.Mutex
	st          WatchdogState
	downAlerted bool
	demo        bool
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

func pingVia(iface, host string) (ok bool, ms float64) {
	if net.ParseIP(host) == nil {
		return false, 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
	defer cancel()
	args := []string{"-c", "1", "-W", "2"}
	if iface != "" && IsSafeIFace(iface) {
		args = append(args, "-I", iface)
	}
	args = append(args, "--", host)
	out, err := exec.CommandContext(ctx, "ping", args...).CombinedOutput()
	if err != nil {
		return false, 0
	}
	if m := pingTimeRe.FindStringSubmatch(string(out)); len(m) == 2 {
		v, _ := strconv.ParseFloat(m[1], 64)
		return true, v
	}
	return true, 1.0
}

func pingOne(host string) (ok bool, ms float64) {
	return pingVia("", host)
}

// Probe samples modem vs. public DNS latency and returns (changedDown, recovered, state).
func (w *WANWatchdog) Probe(upstreamGW string, autoFailover bool) (wentDown, recovered bool, st WatchdogState) {
	return w.ProbeWithIFace("", upstreamGW, autoFailover)
}

// ProbeWithIFace probes primary WAN without holding w.mu across blocking subprocesses,
// and coordinates failover route + backup changes cleanly.
func (w *WANWatchdog) ProbeWithIFace(primaryWAN, upstreamGW string, autoFailover bool) (wentDown, recovered bool, st WatchdogState) {
	if w.demo {
		return false, false, w.Status()
	}
	w.mu.Lock()
	currentlyFailedOver := w.st.Failover
	prevBackup := w.st.BackupIFace
	prevFails := w.st.FailCount
	w.mu.Unlock()

	modOK, modMs := false, 0.0
	if upstreamGW != "" && net.ParseIP(upstreamGW) != nil {
		modOK, modMs = pingVia(primaryWAN, upstreamGW)
	}
	probeIf := ""
	if currentlyFailedOver && primaryWAN != "" {
		probeIf = primaryWAN
	}
	inetOK, inetMs := pingVia(probeIf, "1.1.1.1")
	if !inetOK {
		inetOK, inetMs = pingVia(probeIf, "8.8.8.8")
	}

	// Execute route/backup probes OUTSIDE w.mu so API Status() calls never stall!
	newBackup := ""
	switchedRoute := false
	clearedOld := false
	if inetOK {
		if currentlyFailedOver && prevBackup != "" {
			clearFailoverRoute(prevBackup)
			clearedOld = true
		}
	} else if autoFailover && prevFails+1 >= 3 {
		if bk := findBackupWAN(primaryWAN); bk != "" {
			if prevBackup != "" && prevBackup != bk {
				clearFailoverRoute(prevBackup)
			}
			// Verify backup actually has connectivity before promoting default route.
			if ok, _ := pingVia(bk, "1.1.1.1"); ok && applyFailoverRoute(bk) {
				newBackup = bk
				switchedRoute = true
			}
		} else if prevBackup != "" {
			clearFailoverRoute(prevBackup)
			clearedOld = true
		}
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
		if w.downAlerted || prevStatus == "isp_down" || prevStatus == "modem_down" {
			recovered = w.downAlerted
			w.downAlerted = false
		}
		if clearedOld || !currentlyFailedOver {
			w.st.Failover = false
			w.st.BackupIFace = ""
		}
	} else {
		w.st.FailCount++
		w.st.LossPct = 100
		w.st.HistoryMs = append(w.st.HistoryMs, 0)
		if len(w.st.HistoryMs) > 24 {
			w.st.HistoryMs = w.st.HistoryMs[len(w.st.HistoryMs)-24:]
		}
		if upstreamGW != "" && !modOK {
			w.st.Status = "modem_down"
		} else {
			w.st.Status = "isp_down"
		}
		if w.st.FailCount >= 3 && !w.downAlerted {
			wentDown = true
			w.downAlerted = true
		}
		if switchedRoute {
			w.st.Failover = true
			w.st.BackupIFace = newBackup
		} else if clearedOld {
			w.st.Failover = false
			w.st.BackupIFace = ""
		}
	}
	cp := w.st
	cp.HistoryMs = append([]float64(nil), w.st.HistoryMs...)
	return wentDown, recovered, cp
}

func nmDeviceGateway(iface string) string {
	if !IsSafeIFace(iface) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nmcli", "-t", "-f", "IP4.GATEWAY", "device", "show", iface).Output()
	if err == nil {
		for _, ln := range strings.Split(string(out), "\n") {
			if idx := strings.IndexByte(ln, ':'); idx >= 0 {
				gw := strings.TrimSpace(ln[idx+1:])
				if ip := net.ParseIP(gw); ip != nil && ip.To4() != nil {
					return ip.String()
				}
			}
		}
	}
	// Fallback: inspect kernel route table for non-NM DHCP/static gateways on this interface.
	rctx, rcancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer rcancel()
	rout, rerr := exec.CommandContext(rctx, "ip", "-4", "route", "show", "default", "dev", iface).Output()
	if rerr == nil {
		f := strings.Fields(string(rout))
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "via" {
				if ip := net.ParseIP(f[i+1]).To4(); ip != nil {
					return ip.String()
				}
			}
		}
	}
	return ""
}

func applyFailoverRoute(iface string) bool {
	gw := nmDeviceGateway(iface)
	if gw == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	// Use metric 1 so backup overrides even metric-0/metric-100 primary default routes during outage.
	return exec.CommandContext(ctx, "ip", "route", "replace", "default", "via", gw, "dev", iface, "metric", "1").Run() == nil
}

func clearFailoverRoute(iface string) {
	if !IsSafeIFace(iface) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "ip", "route", "del", "default", "dev", iface, "metric", "1").Run()
	_ = exec.CommandContext(ctx, "ip", "route", "del", "default", "dev", iface, "metric", "50").Run()
}

func findBackupWAN(primaryWAN string) string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var usbCands, wiredCands, wifiCands []string
	for _, ifc := range ifs {
		n := ifc.Name
		if n == primaryWAN || isVirtualNIC(n) || strings.Contains(n, ".") || (ifc.Flags&net.FlagUp) == 0 || (ifc.Flags&net.FlagRunning) == 0 {
			continue
		}
		hasV4 := false
		if addrs, aerr := ifc.Addrs(); aerr == nil {
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLinkLocalUnicast() {
					hasV4 = true
					break
				}
			}
		}
		if !hasV4 {
			continue
		}
		switch {
		case strings.HasPrefix(n, "usb") || strings.HasPrefix(n, "rndis") || strings.HasPrefix(n, "enx") || strings.HasPrefix(n, "wwan"):
			usbCands = append(usbCands, n)
		case strings.HasPrefix(n, "wl"):
			wifiCands = append(wifiCands, n)
		default:
			wiredCands = append(wiredCands, n)
		}
	}
	cands := append(append(usbCands, wiredCands...), wifiCands...)
	for _, c := range cands {
		if nmDeviceGateway(c) != "" {
			return c
		}
	}
	return ""
}

func (w WatchdogState) Summary() string {
	switch w.Status {
	case "online":
		return fmt.Sprintf("WAN OK (%.1f ms)", w.InternetMs)
	case "isp_down":
		if w.Failover && w.BackupIFace != "" {
			return fmt.Sprintf("ISP down · Failover via %s", w.BackupIFace)
		}
		return "Modem OK · ISP fiber unreachable"
	case "modem_down":
		if w.Failover && w.BackupIFace != "" {
			return fmt.Sprintf("Modem down · Failover via %s", w.BackupIFace)
		}
		return "Upstream modem unreachable"
	default:
		return "Checking WAN..."
	}
}
