package netos

import (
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
	args := []string{"-c", "1", "-W", "2"}
	if iface != "" && IsSafeIFace(iface) {
		args = append(args, "-I", iface)
	}
	args = append(args, host)
	out, err := exec.Command("ping", args...).CombinedOutput()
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

// ProbeWithIFace probes primary WAN (never confused by failover route!) and switches/restores metric-50 backup default route when autoFailover is enabled.
func (w *WANWatchdog) ProbeWithIFace(primaryWAN, upstreamGW string, autoFailover bool) (wentDown, recovered bool, st WatchdogState) {
	if w.demo {
		return false, false, w.Status()
	}
	w.mu.Lock()
	currentlyFailedOver := w.st.Failover
	prevBackup := w.st.BackupIFace
	w.mu.Unlock()

	modOK, modMs := false, 0.0
	if upstreamGW != "" && net.ParseIP(upstreamGW) != nil {
		modOK, modMs = pingVia(primaryWAN, upstreamGW)
	}
	probeIf := ""
	if currentlyFailedOver && primaryWAN != "" {
		// Probe primary directly while failed over so recovery detection never flaps!
		probeIf = primaryWAN
	}
	inetOK, inetMs := pingVia(probeIf, "1.1.1.1")
	if !inetOK {
		inetOK, inetMs = pingVia(probeIf, "8.8.8.8")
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
		if w.st.Failover && prevBackup != "" {
			clearFailoverRoute(prevBackup)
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
		if w.st.FailCount >= 3 && !w.downAlerted {
			wentDown = true
			w.downAlerted = true
		}
		if autoFailover && w.st.FailCount >= 3 {
			if bk := findBackupWAN(primaryWAN); bk != "" {
				if applyFailoverRoute(bk) {
					w.st.Failover = true
					w.st.BackupIFace = bk
				}
			}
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
	out, err := exec.Command("nmcli", "-t", "-f", "IP4.GATEWAY", "device", "show", iface).Output()
	if err != nil {
		return ""
	}
	for _, ln := range strings.Split(string(out), "\n") {
		if idx := strings.IndexByte(ln, ':'); idx >= 0 {
			gw := strings.TrimSpace(ln[idx+1:])
			if ip := net.ParseIP(gw); ip != nil && ip.To4() != nil {
				return ip.String()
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
	return exec.Command("ip", "route", "replace", "default", "via", gw, "dev", iface, "metric", "50").Run() == nil
}

func clearFailoverRoute(iface string) {
	if !IsSafeIFace(iface) {
		return
	}
	_ = exec.Command("ip", "route", "del", "default", "dev", iface, "metric", "50").Run()
}

func findBackupWAN(primaryWAN string) string {
	ifs, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var usbCands, wifiCands []string
	for _, ifc := range ifs {
		n := ifc.Name
		if n == primaryWAN || isVirtualNIC(n) || strings.Contains(n, ".") || (ifc.Flags&net.FlagUp) == 0 {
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
		if strings.HasPrefix(n, "usb") || strings.HasPrefix(n, "rndis") || strings.HasPrefix(n, "enx") || strings.HasPrefix(n, "wwan") {
			usbCands = append(usbCands, n)
		} else if strings.HasPrefix(n, "wl") {
			wifiCands = append(wifiCands, n)
		}
	}
	for _, c := range append(usbCands, wifiCands...) {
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
		return "Modem OK · ISP fiber unreachable"
	case "modem_down":
		return "Upstream modem unreachable"
	default:
		return "Checking WAN..."
	}
}
