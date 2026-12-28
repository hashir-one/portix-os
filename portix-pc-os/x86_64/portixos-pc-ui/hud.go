package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os/exec"
	"strings"
	"time"
)

var (
	hudTabs    = []string{"Overview", "Services", "Network", "Storage", "Logs", "Power & Lid", "Settings"}
	hudTabKeys = []string{"overview", "services", "network", "storage", "logs", "power", "settings"}
	logSources = []string{"portix", "nginx", "panel-tunnel", "apps-tunnel", "wifi", "dmesg", "system"}
)

type hudHit struct {
	rect   HitRect
	action string
	arg    int
	str    string
}

type hudAsyncMsg struct {
	kind   string
	wifi   *WifiStatus
	scans  []WifiNet
	netSt  *NetStatus
	ntest  *NetTestResult
	setSt  *HostSettings
	extP   []ExtPart
	note   string
	updCnt string
}

type hudState struct {
	activeTab   int
	logSrc      string
	logLines    []string
	logScroll   int
	cpuHist     []float64
	ramHist     []float64
	dispCPU     float64
	dispRAM     float64
	dispDisk    float64
	dispHealth  float64
	radarAng    float64
	ioAng       float64
	pulsePhase  float64
	curX        int
	curY        int
	showCur     bool
	modal       string // "" | "reboot" | "poweroff" | "help" | "wifi" | "static" | "passwd" | "hostname"
	statusMsg   string
	wifiList    []WifiNet
	wifiScan    bool
	wifiSSID    string
	wifiPSK     string
	wifiHidden  bool
	showPW      bool
	staticIface string
	staticCIDR  string
	staticGW    string
	staticDNS   string
	editText    string
	editConf    string
	activeField int
	netTest     *NetTestResult
	updCount    string
	lastInputAt time.Time
	baseCanvas  *image.RGBA
	hits        []hudHit
	// Dirty rect anchors cached during Overview render for 30 FPS partial updates!
	rectClockColon HitRect
	rectHealthRing HitRect
	rectStorageIO  HitRect
	rectTopoPulse  HitRect
}

func newHUDState(snap SysSnapshot) *hudState {
	ramPct := 0.0
	if snap.MemTotalMB > 0 {
		ramPct = float64(snap.MemUsedMB) / float64(snap.MemTotalMB) * 100
	}
	ch := make([]float64, 22)
	rh := make([]float64, 22)
	for i := range ch {
		ch[i] = math.Max(3, snap.CPUPct)
		rh[i] = math.Max(3, ramPct)
	}
	return &hudState{
		logSrc:      "portix",
		logLines:    snap.Logs,
		cpuHist:     ch,
		ramHist:     rh,
		dispCPU:     snap.CPUPct / 100.0,
		dispRAM:     ramPct / 100.0,
		dispDisk:    snapDiskFrac(snap),
		dispHealth:  snapHealthFrac(snap),
		lastInputAt: time.Now(),
		staticCIDR:  "192.168.1.50/24",
		staticGW:    "192.168.1.1",
		staticDNS:   "1.1.1.1",
	}
}

func snapDiskFrac(snap SysSnapshot) float64 {
	if snap.DiskTotalG <= 0 {
		return 0
	}
	return snap.DiskUsedG / snap.DiskTotalG
}

func snapHealthFrac(snap SysSnapshot) float64 {
	if len(snap.Services) == 0 {
		return 0
	}
	ok := 0
	for _, s := range snap.Services {
		if s.Active {
			ok++
		}
	}
	return float64(ok) / float64(len(snap.Services))
}

func (hs *hudState) reg(r HitRect, action string, arg int, str string) {
	hs.hits = append(hs.hits, hudHit{rect: r, action: action, arg: arg, str: str})
}

func (hs *hudState) hovered(r HitRect) bool {
	return hs.showCur && r.Contains(hs.curX, hs.curY)
}

func (hs *hudState) snapshotBase(src *image.RGBA) {
	if src == nil {
		return
	}
	if hs.baseCanvas == nil || hs.baseCanvas.Bounds() != src.Bounds() {
		hs.baseCanvas = image.NewRGBA(src.Bounds())
	}
	copy(hs.baseCanvas.Pix, src.Pix)
}

func restoreSubRect(dst, base *image.RGBA, r HitRect) {
	if base == nil || dst == nil {
		return
	}
	b := dst.Bounds()
	x0, y0 := max(0, r.X), max(0, r.Y)
	x1, y1 := min(b.Dx(), r.X+r.W), min(b.Dy(), r.Y+r.H)
	for py := y0; py < y1; py++ {
		off := py*dst.Stride + x0*4
		n := (x1 - x0) * 4
		if n > 0 {
			copy(dst.Pix[off:off+n], base.Pix[off:off+n])
		}
	}
}

// RenderHUD draws the widescreen Obsidian Liquid Glass Server HUD (offscreen tests & previews).
func RenderHUD(fb *Framebuffer, snap SysSnapshot, activeTab int, curX, curY int, showCursor bool) {
	hs := newHUDState(snap)
	hs.activeTab = activeTab
	hs.curX, hs.curY, hs.showCur = curX, curY, showCursor
	renderHUDState(fb, snap, hs)
}

func renderHUDState(fb *Framebuffer, snap SysSnapshot, hs *hudState) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	hs.hits = hs.hits[:0]

	blitAmbientBg(dst)

	// Glass Left Sidebar Rail (7 tabs + shortcuts footer!)
	railW := 214
	fillRect(dst, 0, 0, railW, h, ColSidebar)
	fillRect(dst, railW-1, 0, 1, h, ColDivider)
	DrawMiniHexIcon(dst, 36, 34, 1.35)
	drawText(dst, 60, 34, "PORTIX", 16, true, ColText)
	drawText(dst, 60, 50, "Server OS", 11, false, ColCyan)
	fillRect(dst, 18, 66, railW-36, 1, ColDivider)

	ty := 80
	for i, name := range hudTabs {
		r := HitRect{X: 12, Y: ty, W: railW - 24, H: 38}
		isCur := i == hs.activeTab
		if isCur {
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 10, ColCyanSoft, color.RGBA{56, 189, 248, 86})
			fillRoundRect(dst, r.X+2, r.Y+9, 3, 20, 2, ColCyan)
		} else if hs.hovered(r) {
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 10, ColCardHi, ColBorderDim)
		}
		icCol := ColMuted
		if isCur {
			icCol = ColCyan
		}
		DrawNavIcon(dst, hudTabKeys[i], float64(r.X+24), float64(r.Y+19), icCol)
		txCol := ColMuted
		if isCur {
			txCol = ColText
		}
		drawText(dst, r.X+44, r.Y+24, name, 13, isCur, txCol)
		drawTextRight(dst, r.X+r.W-12, r.Y+23, fmt.Sprintf("%d", i+1), 10, false, ColDim)
		hs.reg(r, "tab", i, "")
		ty += 43
	}

	// Sidebar Footer
	fillRect(dst, 18, h-108, railW-36, 1, ColDivider)
	acLbl := "Battery"
	if snap.ACOnline {
		acLbl = "AC Power"
	}
	if snap.BatteryPct >= 0 {
		acLbl = fmt.Sprintf("%s • %d%%", acLbl, snap.BatteryPct)
	}
	drawText(dst, 20, h-84, acLbl, 12, false, ColMuted)
	drawText(dst, 20, h-62, "Uptime  "+snap.Uptime, 12, false, ColMuted)
	drawText(dst, 20, h-32, "hashir.one", 12, true, ColCyan)
	hr := HitRect{X: railW - 60, Y: h - 48, W: 44, H: 24}
	hs.reg(drawButton(dst, hr.X, hr.Y, hr.W, hr.H, "?", "secondary", hs.hovered(hr)), "help", 0, "")

	ox := railW + 26
	oy := 22
	cw := w - ox - 26

	activeSvc := 0
	for _, s := range snap.Services {
		if s.Active {
			activeSvc++
		}
	}
	healthCol, healthBg := ColEmerald, ColEmeraldBg
	if activeSvc < len(snap.Services) {
		healthCol, healthBg = ColAmber, ColAmberBg
	}

	switch hs.activeTab {
	case 0: // Hero Overview (smooth 30 FPS dirty-rect animated bento!)
		now := time.Now()
		timeFmt := "15"
		ampm := ""
		if snap.Settings.ClockFmt == "12h" {
			timeFmt = "03"
			ampm = " " + now.Format("PM")
		}
		hh, mm := now.Format(timeFmt), now.Format("04")
		drawText(dst, ox, oy+32, hh, 34, true, ColText)
		hhW := measureText(hh, 34, true)
		hs.rectClockColon = HitRect{X: ox + hhW, Y: oy + 2, W: 14, H: 36}
		drawText(dst, ox+hhW+14, oy+32, mm+ampm, 34, false, color.RGBA{226, 232, 240, 255})
		subX := ox + hhW + 76
		if ampm != "" {
			subX += 46
		}
		drawText(dst, subX, oy+16, strings.ToUpper(snap.Hostname), 11, true, ColCyan)
		freqTxt := ""
		if snap.CPUMHz > 0 {
			freqTxt = fmt.Sprintf(" • %.2f GHz", float64(snap.CPUMHz)/1000.0)
		}
		drawText(dst, subX, oy+34, truncateText(snap.CPUModel+freqTxt, 320, 12, false), 12, false, ColMuted)

		pmTxt := fmt.Sprintf("%s • %d°C", strings.ToUpper(snap.PowerMode), snap.TempC)
		pw2 := measureText(pmTxt, 11, true) + 22
		drawPill(dst, ox+cw-pw2, oy+8, pmTxt, 11, ColCyanSoft, ColCyan, ColBorder)
		hTxt := fmt.Sprintf("%d/%d HEALTHY", activeSvc, len(snap.Services))
		pw1 := measureText(hTxt, 11, true) + 22
		drawPill(dst, ox+cw-pw2-pw1-10, oy+8, hTxt, 11, healthBg, healthCol, healthCol)

		rowY := oy + 58
		gap := 16
		cardW := (cw - gap*2) / 3
		cardH := 158
		cpuSub := fmt.Sprintf("%d Cores • %d°C", snap.CPUCores, snap.TempC)
		if snap.CPUMHz > 0 {
			cpuSub = fmt.Sprintf("%d MHz • %d°C", snap.CPUMHz, snap.TempC)
		}
		drawGaugeCard(dst, ox, rowY, cardW, cardH, "CPU LOAD", fmt.Sprintf("%.1f%%", snap.CPUPct), cpuSub, hs.dispCPU, ColCyan, hs.cpuHist)
		drawGaugeCard(dst, ox+cardW+gap, rowY, cardW, cardH, "MEMORY", fmt.Sprintf("%.1fG", float64(snap.MemUsedMB)/1024), fmt.Sprintf("of %.1f GB • ZRAM %dM", float64(snap.MemTotalMB)/1024, snap.ZramMB), hs.dispRAM, ColBlue, hs.ramHist)

		hx := ox + (cardW+gap)*2
		drawGlassCard(dst, hx, rowY, cardW, cardH, 16, ColCard, ColBorderDim)
		drawText(dst, hx+18, rowY+26, "SYSTEM HEALTH", 10, true, ColMuted)
		// Dynamic radar ring lives in its own dirty rect!
		hs.rectHealthRing = HitRect{X: hx + 12, Y: rowY + 34, W: 112, H: 112}
		drawText(dst, hx+126, rowY+70, "Lid Protect", 11, false, ColMuted)
		drawText(dst, hx+126, rowY+88, strings.ToUpper(snap.LidPolicy), 13, true, ColEmerald)
		drawText(dst, hx+126, rowY+112, "Firewall", 11, false, ColMuted)
		fwLbl := "PORTIX_INPUT"
		fwCol := ColCyan
		if !snap.Settings.Firewall {
			fwLbl, fwCol = "DISABLED", ColAmber
		}
		drawText(dst, hx+126, rowY+130, fwLbl, 12, true, fwCol)

		// Storage + Live Disk I/O spinner | Network + Wi-Fi signal + RX/TX
		sy := rowY + cardH + 16
		drawGlassCard(dst, ox, sy, cw, 76, 14, ColCard, ColBorderDim)
		hs.rectStorageIO = HitRect{X: ox + 14, Y: sy + 16, W: 44, H: 44}
		drawText(dst, ox+66, sy+26, "STORAGE /", 10, true, ColMuted)
		drawTextRight(dst, ox+cw/2-24, sy+26, fmt.Sprintf("%.1f / %.1f GB  •  R %.1f / W %.1f MB/s", snap.DiskUsedG, snap.DiskTotalG, snap.DiskReadMBs, snap.DiskWriteMBs), 11, true, ColText)
		drawProgressBar(dst, ox+66, sy+42, cw/2-90, 8, hs.dispDisk, ColEmerald)
		fillRect(dst, ox+cw/2, sy+18, 1, 40, ColDivider)
		drawText(dst, ox+cw/2+24, sy+26, "NETWORK", 10, true, ColMuted)
		if snap.Wifi.ConnectedSSID != "" {
			DrawWifiBars(dst, ox+cw/2+86, sy+11, snap.Wifi.SignalDBm, ColCyan)
		}
		netTop := snap.PrimaryNIC + " • " + snap.PrimaryIP
		if snap.Wifi.ConnectedSSID != "" {
			netTop = snap.Wifi.ConnectedSSID + " • " + snap.PrimaryIP
		}
		drawTextRight(dst, ox+cw-20, sy+26, truncateText(netTop, cw/2-135, 11, true), 11, true, ColCyan)
		drawText(dst, ox+cw/2+24, sy+50, fmt.Sprintf("↓ %.0f KB/s  ↑ %.0f KB/s  •  portix.local:8443", snap.NetRxKBs, snap.NetTxKBs), 11, false, ColMuted)

		// Topology (with animated traveling pulse dot!) + Cached QR Card
		midY := sy + 92
		qrW := min(370, cw*42/100)
		topoW := cw - qrW - 16
		drawGlassCard(dst, ox, midY, topoW, 152, 16, color.RGBA{11, 20, 36, 224}, ColBorder)
		drawText(dst, ox+20, midY+28, "WAN", 11, true, ColMuted)
		drawText(dst, ox+148, midY+28, "CLOUDFLARE", 11, true, ColCyan)
		drawText(dst, ox+328, midY+28, strings.ToUpper(snap.Hostname), 11, true, ColEmerald)
		hs.rectTopoPulse = HitRect{X: ox + 56, Y: midY + 18, W: 264, H: 14}
		drawTopoRow(dst, ox+20, midY+58, topoW-40, "Web Control Panel", "http://"+snap.PrimaryIP+":8443", ColEmerald)
		fillRect(dst, ox+20, midY+78, topoW-40, 1, ColDivider)
		drawTopoRow(dst, ox+20, midY+100, topoW-40, "SSH Access", "root@"+snap.PrimaryIP+" :22", ColCyan)
		fillRect(dst, ox+20, midY+120, topoW-40, 1, ColDivider)
		drawTopoRow(dst, ox+20, midY+138, topoW-40, "Docker Engine", "overlay2 • native x86_64", ColBlue)

		panelURL := "http://portix.local:8443"
		if snap.PrimaryIP != "Offline" && snap.PrimaryIP != "" {
			panelURL = "http://" + snap.PrimaryIP + ":8443"
		}
		qx := ox + topoW + 16
		drawGlassCard(dst, qx, midY, qrW, 152, 16, ColCard, ColBorderDim)
		drawQRCode(dst, qx+16, midY+18, 116, panelURL)
		drawText(dst, qx+148, midY+46, "Web Panel", 16, true, ColText)
		drawText(dst, qx+148, midY+72, truncateText(panelURL, qrW-162, 12, true), 12, true, ColCyan)
		drawText(dst, qx+148, midY+96, "portix.local:8443", 12, false, ColMuted)
		drawText(dst, qx+148, midY+122, "Scan from phone on LAN", 11, false, ColDim)

		logY := midY + 168
		logH := max(110, h-logY-20)
		drawGlassCard(dst, ox, logY, cw, logH, 14, ColCard, ColBorderDim)
		drawText(dst, ox+20, logY+26, "RECENT ACTIVITY", 10, true, ColMuted)
		ly := logY + 50
		for _, ln := range snap.Logs {
			if ly > logY+logH-14 {
				break
			}
			drawText(dst, ox+20, ly, truncateText(ln, cw-40, 12, false), 12, false, classifyLogColor(ln))
			ly += 20
		}

		// Snapshot static base BEFORE overlaying animated sprites for zero-cost 30 FPS dirty-rect updates!
		hs.snapshotBase(dst)
		drawOverviewDynamicSprites(dst, snap, hs, activeSvc, healthCol)

	case 1: // Services (now includes portixos-wifi & avahi-daemon!)
		drawText(dst, ox, oy+28, "OpenRC Stack Services", 22, true, ColText)
		if hs.statusMsg != "" {
			drawTextRight(dst, ox+cw, oy+26, hs.statusMsg, 12, true, ColCyan)
		}
		sy := oy + 52
		cols := 2
		gap := 14
		sw := (cw - gap) / cols
		for i, s := range snap.Services {
			sx := ox + (i%cols)*(sw+gap)
			yy := sy + (i/cols)*68
			if yy+58 > h-20 {
				break
			}
			drawGlassCard(dst, sx, yy, sw, 56, 12, ColCard, ColBorderDim)
			dot := ColRose
			if s.Active {
				dot = ColEmerald
			}
			fillRoundRect(dst, sx+16, yy+23, 10, 10, 5, dot)
			drawText(dst, sx+36, yy+33, s.Name, 13, true, ColText)
			rr := HitRect{X: sx + sw - 154, Y: yy + 13, W: 70, H: 30}
			hs.reg(drawButton(dst, rr.X, rr.Y, rr.W, rr.H, "Restart", "secondary", hs.hovered(rr)), "svc-restart", i, s.Name)
			actLbl, actStyle, actKey := "Start", "primary", "svc-start"
			if s.Active {
				actLbl, actStyle, actKey = "Stop", "danger", "svc-stop"
			}
			tr := HitRect{X: sx + sw - 76, Y: yy + 13, W: 62, H: 30}
			hs.reg(drawButton(dst, tr.X, tr.Y, tr.W, tr.H, actLbl, actStyle, hs.hovered(tr)), actKey, i, s.Name)
		}

	case 2: // Network & Wi-Fi (Full post-setup controls + rfkill/A505 diagnostics!)
		drawText(dst, ox, oy+28, "Network, Wi-Fi & Diagnostics", 22, true, ColText)
		if hs.statusMsg != "" {
			drawTextRight(dst, ox+cw, oy+26, truncateText(hs.statusMsg, 420, 12, true), 12, true, ColCyan)
		}
		ny := oy + 48
		// Action strip
		sr := HitRect{X: ox, Y: ny, W: 118, H: 34}
		sLbl := "Scan Wi-Fi"
		if hs.wifiScan {
			sLbl = "Scanning…"
		}
		hs.reg(drawButton(dst, sr.X, sr.Y, sr.W, sr.H, sLbl, "primary", hs.hovered(sr)), "scan-wifi", 0, "")
		hr := HitRect{X: ox + 128, Y: ny, W: 132, H: 34}
		hs.reg(drawButton(dst, hr.X, hr.Y, hr.W, hr.H, "+ Hidden SSID", "secondary", hs.hovered(hr)), "wifi-hidden", 0, "")
		tr := HitRect{X: ox + 270, Y: ny, W: 120, H: 34}
		hs.reg(drawButton(dst, tr.X, tr.Y, tr.W, tr.H, "Test Internet", "secondary", hs.hovered(tr)), "net-test", 0, "")
		pr := HitRect{X: ox + 400, Y: ny, W: 146, H: 34}
		psLbl := "Wi-Fi PS: OFF"
		if snap.Wifi.PowerSave == "on" {
			psLbl = "Wi-Fi PS: ON"
		}
		hs.reg(drawButton(dst, pr.X, pr.Y, pr.W, pr.H, psLbl, "secondary", hs.hovered(pr)), "wifi-ps", 0, "")
		dr := HitRect{X: ox + 556, Y: ny, W: 120, H: 34}
		hs.reg(drawButton(dst, dr.X, dr.Y, dr.W, dr.H, "Disconnect", "danger", hs.hovered(dr)), "wifi-disc", 0, "")
		fr := HitRect{X: ox + 686, Y: ny, W: 100, H: 34}
		hs.reg(drawButton(dst, fr.X, fr.Y, fr.W, fr.H, "Forget", "secondary", hs.hovered(fr)), "wifi-forget", 0, "")
		ny += 48

		// Wi-Fi Adapter & rfkill Diagnostic Banner
		if snap.Wifi.HardBlocked || snap.Wifi.SoftBlocked || snap.Wifi.Iface == "" {
			drawGlassCard(dst, ox, ny, cw, 56, 12, ColAmberBg, ColAmber)
			dmsg := snap.Wifi.Diag
			if dmsg == "" {
				dmsg = "No Wi-Fi adapter detected — verify rtl8192se firmware or press Fn+F8."
			}
			drawText(dst, ox+18, ny+33, truncateText(dmsg, cw-170, 12, true), 12, true, ColAmber)
			ur := HitRect{X: ox + cw - 140, Y: ny + 12, W: 124, H: 32}
			hs.reg(drawButton(dst, ur.X, ur.Y, ur.W, ur.H, "Unblock Radio", "primary", hs.hovered(ur)), "wifi-unblock", 0, "")
			ny += 68
		} else {
			drawGlassCard(dst, ox, ny, cw, 64, 12, ColCard, ColBorder)
			DrawWifiBars(dst, ox+18, ny+22, snap.Wifi.SignalDBm, ColCyan)
			wTitle := snap.Wifi.ConnectedSSID
			if wTitle == "" {
				wTitle = "Not connected"
			}
			drawText(dst, ox+54, ny+28, fmt.Sprintf("%s  —  %s (%d dBm)", snap.Wifi.Iface, wTitle, snap.Wifi.SignalDBm), 14, true, ColText)
			drawText(dst, ox+54, ny+48, fmt.Sprintf("Chip: %s  •  Driver: %s  •  IP: %s", snap.Wifi.Chip, snap.Wifi.Driver, snap.Wifi.IP), 11, false, ColMuted)
			ny += 76
		}

		if hs.netTest != nil {
			nt := hs.netTest
			g, d, ht := "FAIL", "FAIL", "FAIL"
			if nt.Gateway {
				g = "OK"
			}
			if nt.DNS {
				d = "OK"
			}
			if nt.HTTPS {
				ht = "OK"
			}
			drawText(dst, ox, ny+12, fmt.Sprintf("Connectivity Test:  Gateway %s  •  DNS %s  •  HTTPS %s", g, d, ht), 12, true, ColEmerald)
			ny += 24
		}

		// Interfaces Table (with DHCP/Static & WoL buttons!)
		drawText(dst, ox, ny+14, fmt.Sprintf("INTERFACES  (Gateway: %s  •  DNS: %s)", snap.Net.Gateway, snap.Net.DNS), 10, true, ColDim)
		ny += 26
		for _, n := range snap.Net.NICs {
			drawGlassCard(dst, ox, ny, cw, 54, 11, ColCard, ColBorderDim)
			dot := ColAmber
			if n.Up && n.IP != "" {
				dot = ColEmerald
			}
			fillRoundRect(dst, ox+16, ny+22, 10, 10, 5, dot)
			extra := strings.ToUpper(n.Mode)
			if n.Speed != "" {
				extra = n.Speed + " • " + extra
			}
			ipDisp := n.IP
			if ipDisp == "" {
				ipDisp = "No link"
			}
			drawText(dst, ox+36, ny+25, n.Name+"  •  "+ipDisp, 13, true, ColText)
			drawText(dst, ox+36, ny+43, extra, 11, false, ColMuted)
			ipBtn := HitRect{X: ox + cw - 208, Y: ny + 12, W: 100, H: 30}
			hs.reg(drawButton(dst, ipBtn.X, ipBtn.Y, ipBtn.W, ipBtn.H, "Static IP", "secondary", hs.hovered(ipBtn)), "net-static", 0, n.Name)
			dhBtn := HitRect{X: ox + cw - 98, Y: ny + 12, W: 82, H: 30}
			hs.reg(drawButton(dst, dhBtn.X, dhBtn.Y, dhBtn.W, dhBtn.H, "DHCP", "secondary", hs.hovered(dhBtn)), "net-dhcp", 0, n.Name)
			if !n.Wifi {
				wolLbl := "WoL: " + strings.ToUpper(n.WoL)
				wr := HitRect{X: ox + cw - 306, Y: ny + 12, W: 88, H: 30}
				hs.reg(drawButton(dst, wr.X, wr.Y, wr.W, wr.H, wolLbl, "secondary", hs.hovered(wr)), "net-wol", 0, n.Name)
			}
			ny += 62
		}

		// Nearby Wi-Fi Scan List
		drawText(dst, ox, ny+14, "AVAILABLE WI-FI NETWORKS", 10, true, ColDim)
		ny += 26
		if len(hs.wifiList) == 0 {
			drawGlassCard(dst, ox, ny, cw, 56, 12, ColSurfaceHi, ColBorderDim)
			drawText(dst, ox+18, ny+33, "Click 'Scan Wi-Fi' above to discover networks.", 12, false, ColMuted)
		} else {
			for _, wn := range hs.wifiList {
				if ny+46 > h-20 {
					break
				}
				wr := HitRect{X: ox, Y: ny, W: cw, H: 44}
				drawGlassCard(dst, wr.X, wr.Y, wr.W, wr.H, 10, ColCard, ColBorderDim)
				DrawWifiBars(dst, ox+16, ny+14, wn.SignalDBm, ColCyan)
				drawText(dst, ox+50, ny+27, wn.SSID, 13, true, ColText)
				sec := "Open"
				if wn.Secured {
					sec = "WPA2/3"
				}
				drawTextRight(dst, ox+cw-18, ny+27, fmt.Sprintf("%s • %d dBm", sec, wn.SignalDBm), 11, false, ColMuted)
				hs.reg(wr, "wifi-pick", 0, wn.SSID)
				ny += 50
			}
		}

	case 3: // Storage, SMART, External NTFS/exFAT USB & Junk Cleaner
		drawText(dst, ox, oy+28, "Storage, SMART & External USB Drives", 22, true, ColText)
		cr := HitRect{X: ox + cw - 150, Y: oy + 6, W: 150, H: 34}
		hs.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Clean Junk Cache", "secondary", hs.hovered(cr)), "stor-clean", 0, "")
		if hs.statusMsg != "" {
			drawTextRight(dst, ox+cw-164, oy+26, hs.statusMsg, 12, true, ColCyan)
		}
		dy := oy + 52
		drawText(dst, ox, dy+6, fmt.Sprintf("INTERNAL & BOOT DRIVES   (Live I/O: R %.1f MB/s  •  W %.1f MB/s)", snap.DiskReadMBs, snap.DiskWriteMBs), 10, true, ColDim)
		dy += 20
		for _, d := range snap.Disks {
			drawGlassCard(dst, ox, dy, cw, 64, 12, ColCard, ColBorderDim)
			drawText(dst, ox+20, dy+26, fmt.Sprintf("%s  —  %s", d.Path, d.Model), 14, true, ColText)
			drawText(dst, ox+20, dy+46, fmt.Sprintf("%.1f GB  •  %s  •  Temp %d°C", float64(d.SizeBytes)/(1<<30), strings.ToUpper(d.Tran), d.TempC), 12, false, ColMuted)
			bg, fg := ColEmeraldBg, ColEmerald
			if d.Smart == "FAIL" {
				bg, fg = ColRoseBg, ColRose
			} else if d.IsBoot {
				bg, fg = ColCyanSoft, ColCyan
			}
			bw := measureText(d.Smart, 11, true) + 22
			drawPill(dst, ox+cw-bw-18, dy+19, d.Smart, 11, bg, fg, fg)
			dy += 74
		}

		dy += 18
		drawText(dst, ox, dy, "EXTERNAL USB PARTITIONS  (FAT32 / ext4 / NTFS / exFAT)", 10, true, ColDim)
		dy += 16
		if len(snap.ExtParts) == 0 {
			drawGlassCard(dst, ox, dy, cw, 56, 12, ColSurfaceHi, ColBorderDim)
			drawText(dst, ox+18, dy+33, "No external USB storage partitions attached.", 12, false, ColMuted)
		} else {
			for _, ep := range snap.ExtParts {
				drawGlassCard(dst, ox, dy, cw, 60, 12, ColCard, ColBorderDim)
				lbl := ep.Label
				if lbl == "" {
					lbl = "USB Volume"
				}
				drawText(dst, ox+18, dy+26, fmt.Sprintf("%s  —  %s (%s, %.1f GB)", ep.Path, lbl, strings.ToUpper(ep.FSType), ep.SizeG), 13, true, ColText)
				mTxt := "Not mounted"
				btnLbl, act := "Mount", "usb-mount"
				if ep.Mount != "" {
					mTxt = "Mounted at " + ep.Mount
					btnLbl, act = "Unmount", "usb-unmount"
				}
				drawText(dst, ox+18, dy+46, mTxt, 11, false, ColMuted)
				mr := HitRect{X: ox + cw - 118, Y: dy + 14, W: 100, H: 32}
				hs.reg(drawButton(dst, mr.X, mr.Y, mr.W, mr.H, btnLbl, "secondary", hs.hovered(mr)), act, 0, ep.Path)
				dy += 70
			}
		}

	case 4: // Logs (with wifi & dmesg pills + scroll wheel support!)
		drawText(dst, ox, oy+28, "System, Wi-Fi & Kernel Logs", 22, true, ColText)
		drawTextRight(dst, ox+cw, oy+26, "Mouse wheel / Up / Down to scroll", 11, false, ColDim)
		lx := ox
		for _, src := range logSources {
			tw := measureText(src, 11, true) + 22
			r := HitRect{X: lx, Y: oy + 46, W: tw, H: 30}
			bg, fg, brd := ColCard, ColMuted, ColBorderDim
			if hs.logSrc == src {
				bg, fg, brd = ColCyanSoft, ColCyan, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 15, bg, brd)
			drawTextCenter(dst, r.X+r.W/2, r.Y+19, src, 11, true, fg)
			hs.reg(r, "log-src", 0, src)
			lx += tw + 8
		}
		drawGlassCard(dst, ox, oy+90, cw, h-oy-112, 14, ColBg, ColBorderDim)
		maxL := max(4, (h-oy-136)/20)
		start := max(0, len(hs.logLines)-maxL-hs.logScroll)
		end := min(len(hs.logLines), start+maxL)
		ly := oy + 118
		for _, ln := range hs.logLines[start:end] {
			drawText(dst, ox+18, ly, truncateText(ln, cw-36, 12, false), 12, false, classifyLogColor(ln))
			ly += 20
		}

	case 5: // Power, Lid, Brightness, Idle Auto-Blank & Battery Health
		drawText(dst, ox, oy+28, "Power, Display & Battery Health", 22, true, ColText)
		drawText(dst, ox, oy+56, "LID-CLOSE POLICY", 10, true, ColDim)
		thirdW := (cw - 24) / 3
		for i, k := range []string{"server", "ignore", "suspend"} {
			r := HitRect{X: ox + i*(thirdW+12), Y: oy + 68, W: thirdW, H: 66}
			sel := snap.LidPolicy == k
			bg, brd := ColCard, ColBorderDim
			if sel {
				bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
			drawRadioCircle(dst, r.X+22, r.Y+33, 8, sel)
			drawText(dst, r.X+42, r.Y+29, strings.ToUpper(k), 14, true, ColText)
			sub := "Ignore + LCD OFF"
			if k == "ignore" {
				sub = "Keep awake"
			} else if k == "suspend" {
				sub = "Sleep laptop"
			}
			drawText(dst, r.X+42, r.Y+48, sub, 11, false, ColMuted)
			hs.reg(r, "lid", 0, k)
		}

		drawText(dst, ox, oy+158, "CPU POWER MODE", 10, true, ColDim)
		qW := (cw - 36) / 4
		for i, m := range []string{"eco", "balanced", "turbo", "auto"} {
			r := HitRect{X: ox + i*(qW+12), Y: oy + 170, W: qW, H: 44}
			sel := snap.PowerMode == m
			bg, brd := ColCard, ColBorderDim
			if sel {
				bg, brd = ColCyanSoft, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, r.X, r.Y, r.W, r.H, 12, bg, brd)
			drawTextCenter(dst, r.X+r.W/2, r.Y+27, strings.ToUpper(m), 13, true, ColText)
			hs.reg(r, "power", 0, m)
		}

		// Brightness & Idle Auto-Blank row
		drawText(dst, ox, oy+238, fmt.Sprintf("SCREEN BRIGHTNESS  (%d%%)", snap.Settings.Brightness), 10, true, ColDim)
		drawProgressBar(dst, ox, oy+256, cw/2-116, 10, float64(snap.Settings.Brightness)/100.0, ColCyan)
		bm := HitRect{X: ox + cw/2 - 104, Y: oy + 245, W: 44, H: 32}
		bp := HitRect{X: ox + cw/2 - 52, Y: oy + 245, W: 44, H: 32}
		hs.reg(drawButton(dst, bm.X, bm.Y, bm.W, bm.H, "-", "secondary", hs.hovered(bm)), "bright-dn", 0, "")
		hs.reg(drawButton(dst, bp.X, bp.Y, bp.W, bp.H, "+", "secondary", hs.hovered(bp)), "bright-up", 0, "")

		drawText(dst, ox+cw/2+16, oy+238, "IDLE AUTO-BLANK", 10, true, ColDim)
		ix := ox + cw/2 + 16
		for _, opt := range []struct {
			sec int
			lbl string
		}{{0, "Off"}, {120, "2m"}, {300, "5m"}, {900, "15m"}, {1800, "30m"}} {
			ir := HitRect{X: ix, Y: oy + 245, W: 64, H: 32}
			sel := snap.Settings.IdleBlankSec == opt.sec
			bg, fg, brd := ColCard, ColMuted, ColBorderDim
			if sel {
				bg, fg, brd = ColCyanSoft, ColCyan, color.RGBA{56, 189, 248, 145}
			}
			drawGlassCard(dst, ir.X, ir.Y, ir.W, ir.H, 10, bg, brd)
			drawTextCenter(dst, ir.X+ir.W/2, ir.Y+20, opt.lbl, 11, true, fg)
			hs.reg(ir, "idle", opt.sec, "")
			ix += 72
		}

		// Battery Health Card
		drawGlassCard(dst, ox, oy+298, cw, 78, 14, ColCard, ColBorderDim)
		drawText(dst, ox+20, oy+324, "BATTERY HEALTH & POWER RECOVERY", 10, true, ColDim)
		bhTxt := "No battery detected (Desktop / AC)"
		if snap.BatteryPct >= 0 {
			hStr := "N/A"
			if snap.BatteryHealth >= 0 {
				hStr = fmt.Sprintf("%d%% health", snap.BatteryHealth)
			}
			bhTxt = fmt.Sprintf("Charge: %d%% (%s)  •  %s  •  %.2fV  •  Cap: %d%%", snap.BatteryPct, snap.BatteryStatus, hStr, float64(snap.BatteryMV)/1000.0, snap.Settings.BatteryCap)
		}
		drawText(dst, ox+20, oy+348, bhTxt, 13, true, ColEmerald)
		drawText(dst, ox+20, oy+366, "BIOS Tip (Toshiba A505): Tap F2 at boot -> Power Management for AC recovery & Wake-on-LAN.", 11, false, ColMuted)

		// Action row
		br := HitRect{X: ox, Y: oy + 402, W: 148, H: 40}
		rr := HitRect{X: ox + 162, Y: oy + 402, W: 126, H: 40}
		pr := HitRect{X: ox + 302, Y: oy + 402, W: 126, H: 40}
		sr := HitRect{X: ox + 442, Y: oy + 402, W: 164, H: 40}
		hs.reg(drawButton(dst, br.X, br.Y, br.W, br.H, "Blank Screen", "secondary", hs.hovered(br)), "blank", 0, "")
		hs.reg(drawButton(dst, rr.X, rr.Y, rr.W, rr.H, "Reboot", "primary", hs.hovered(rr)), "ask-reboot", 0, "")
		hs.reg(drawButton(dst, pr.X, pr.Y, pr.W, pr.H, "Power Off", "danger", hs.hovered(pr)), "ask-poweroff", 0, "")
		hs.reg(drawButton(dst, sr.X, sr.Y, sr.W, sr.H, "Reboot in 30m", "secondary", hs.hovered(sr)), "sched-30m", 0, "")

	case 6: // NEW Settings Tab — Complete Post-Setup OS Settings!
		drawText(dst, ox, oy+28, "System Settings & Maintenance", 22, true, ColText)
		if hs.statusMsg != "" {
			drawTextRight(dst, ox+cw, oy+26, truncateText(hs.statusMsg, 440, 12, true), 12, true, ColCyan)
		}
		st := snap.Settings
		halfW := (cw - 16) / 2
		sy := oy + 48

		// Left Column: Identity & Access
		drawGlassCard(dst, ox, sy, halfW, 250, 14, ColCard, ColBorderDim)
		drawText(dst, ox+18, sy+24, "IDENTITY & ACCESS", 10, true, ColDim)
		drawSettingRow(dst, ox+18, sy+44, halfW-36, "Hostname", st.Hostname, "Edit", hs, "edit-host")
		drawSettingRow(dst, ox+18, sy+92, halfW-36, "Root / SSH Password", "Protected (root)", "Change", hs, "edit-pw")
		tzBtn := "Asia/Kolkata"
		if st.Timezone == "Asia/Kolkata" {
			tzBtn = "UTC"
		}
		drawSettingRow(dst, ox+18, sy+140, halfW-36, "Timezone (NTP)", st.Timezone, "→ "+tzBtn, hs, "toggle-tz")
		kmBtn := "UK (gb)"
		if st.Keymap == "gb" {
			kmBtn = "US (us)"
		}
		drawSettingRow(dst, ox+18, sy+188, halfW-36, "Keyboard Layout", strings.ToUpper(st.Keymap), "→ "+kmBtn, hs, "toggle-km")

		// Right Column: Security, Clock & Stack
		rx := ox + halfW + 16
		drawGlassCard(dst, rx, sy, halfW, 250, 14, ColCard, ColBorderDim)
		drawText(dst, rx+18, sy+24, "SECURITY, CLOCK & STACK", 10, true, ColDim)
		fwLbl := "ON"
		if !st.Firewall {
			fwLbl = "OFF"
		}
		drawSettingRow(dst, rx+18, sy+44, halfW-36, "Multi-NIC Firewall", "PORTIX_INPUT", fwLbl, hs, "toggle-fw")
		mdLbl := "ON"
		if !st.MDNS {
			mdLbl = "OFF"
		}
		drawSettingRow(dst, rx+18, sy+92, halfW-36, "mDNS (portix.local)", "Avahi daemon", mdLbl, hs, "toggle-mdns")
		cfLbl := st.ClockFmt
		drawSettingRow(dst, rx+18, sy+140, halfW-36, "Clock Format", strings.ToUpper(cfLbl), "Toggle", hs, "toggle-cf")
		drawSettingRow(dst, rx+18, sy+188, halfW-36, "Software Profile", strings.ToUpper(st.Profile), "Toggle", hs, "toggle-prof")

		// Bottom Maintenance & Diagnostics Card
		my := sy + 266
		drawGlassCard(dst, ox, my, cw, 160, 14, ColCard, ColBorderDim)
		drawText(dst, ox+18, my+26, "MAINTENANCE, UPDATES & DIAGNOSTICS", 10, true, ColDim)
		updTxt := "Check Updates"
		if hs.updCount != "" {
			updTxt = hs.updCount + " pending"
		}
		b1 := HitRect{X: ox + 18, Y: my + 48, W: 164, H: 38}
		b2 := HitRect{X: ox + 194, Y: my + 48, W: 164, H: 38}
		b3 := HitRect{X: ox + 370, Y: my + 48, W: 174, H: 38}
		b4 := HitRect{X: ox + 556, Y: my + 48, W: 168, H: 38}
		hs.reg(drawButton(dst, b1.X, b1.Y, b1.W, b1.H, "NTP Force Sync", "secondary", hs.hovered(b1)), "ntp-sync", 0, "")
		hs.reg(drawButton(dst, b2.X, b2.Y, b2.W, b2.H, "Backup Config", "secondary", hs.hovered(b2)), "backup", 0, "")
		hs.reg(drawButton(dst, b3.X, b3.Y, b3.W, b3.H, updTxt, "secondary", hs.hovered(b3)), "upd-check", 0, "")
		hs.reg(drawButton(dst, b4.X, b4.Y, b4.W, b4.H, "Export Diagnostics", "primary", hs.hovered(b4)), "diag", 0, "")

		sshLbl := "SSH Password Auth: ON"
		if !st.SSHPwAuth {
			sshLbl = "SSH Password Auth: OFF"
		}
		b5 := HitRect{X: ox + 18, Y: my + 100, W: 210, H: 38}
		b6 := HitRect{X: ox + 240, Y: my + 100, W: 210, H: 38}
		hs.reg(drawButton(dst, b5.X, b5.Y, b5.W, b5.H, sshLbl, "secondary", hs.hovered(b5)), "toggle-sshpw", 0, "")
		hs.reg(drawButton(dst, b6.X, b6.Y, b6.W, b6.H, "Re-run Setup Wizard", "secondary", hs.hovered(b6)), "rerun-wiz", 0, "")
	}

	// Modals (confirm reboot/poweroff, help shortcuts, Wi-Fi passphrase, static IP, hostname, password)
	renderHUDModals(dst, w, h, hs)

	if fb.mem == nil && hs.showCur {
		drawCursor(dst, hs.curX, hs.curY)
	}
}

func drawOverviewDynamicSprites(dst *image.RGBA, snap SysSnapshot, hs *hudState, activeSvc int, healthCol color.RGBA) {
	// 1. Pulsing Clock Colon
	if hs.rectClockColon.W > 0 {
		colonCol := ColCyan
		if int(hs.pulsePhase*2)%2 == 1 {
			colonCol = color.RGBA{56, 189, 248, 82}
		}
		drawText(dst, hs.rectClockColon.X+2, hs.rectClockColon.Y+28, ":", 30, false, colonCol)
	}
	// 2. Smooth 30 FPS SDF-AA System Health Radar Ring
	if hs.rectHealthRing.W > 0 {
		rcx := float64(hs.rectHealthRing.X) + 56
		rcy := float64(hs.rectHealthRing.Y) + 56
		DrawRingGaugeAA(dst, rcx, rcy, 40, 7.2, hs.dispHealth, color.RGBA{255, 255, 255, 22}, healthCol)
		DrawDashedArcAA(dst, rcx, rcy, 49, 1.8, hs.radarAng, 6, 0.56, color.RGBA{healthCol.R, healthCol.G, healthCol.B, 145})
		drawTextCenter(dst, int(rcx), int(rcy)+5, fmt.Sprintf("%d/%d", activeSvc, len(snap.Services)), 15, true, ColText)
	}
	// 3. Smooth Storage Disk I/O Activity Ring Spinner (zero lag!)
	if hs.rectStorageIO.W > 0 {
		scx := float64(hs.rectStorageIO.X) + 22
		scy := float64(hs.rectStorageIO.Y) + 22
		ioActive := snap.DiskReadMBs+snap.DiskWriteMBs > 0.2
		ringCol := ColEmerald
		if !ioActive {
			ringCol = color.RGBA{56, 189, 248, 120}
		}
		DrawRingGaugeAA(dst, scx, scy, 16, 3.0, 1.0, color.RGBA{255, 255, 255, 16}, color.RGBA{ringCol.R, ringCol.G, ringCol.B, 42})
		DrawDashedArcAA(dst, scx, scy, 16, 3.0, hs.ioAng, 3, 0.45, ringCol)
		drawDotAA(dst, scx, scy, 3.2, ringCol)
	}
	// 4. Animated WAN -> Cloudflare -> Host Pulse Dot (two clean segments, never crosses text!)
	if hs.rectTopoPulse.W > 0 {
		py := float64(hs.rectTopoPulse.Y) + 6
		x0 := float64(hs.rectTopoPulse.X)
		s1End := x0 + 82
		s2Start := x0 + 182
		s2End := x0 + float64(hs.rectTopoPulse.W)
		drawSegAA(dst, x0, py, s1End, py, 1.1, color.RGBA{56, 189, 248, 65})
		drawSegAA(dst, s2Start, py, s2End, py, 1.1, color.RGBA{16, 185, 129, 65})
		t := math.Mod(hs.pulsePhase*0.55, 1.0)
		var px float64
		dotCol := ColBootCyan
		if t < 0.5 {
			px = x0 + (t*2)*(s1End-x0)
		} else {
			px = s2Start + ((t-0.5)*2)*(s2End-s2Start)
			dotCol = ColEmerald
		}
		drawDotAA(dst, px, py, 4.0, color.RGBA{dotCol.R, dotCol.G, dotCol.B, 100})
		drawDotAA(dst, px, py, 2.2, dotCol)
	}
}

func drawSettingRow(dst *image.RGBA, x, y, w int, label, val, btnLbl string, hs *hudState, action string) {
	drawText(dst, x, y+16, label, 12, false, ColMuted)
	drawText(dst, x, y+34, val, 13, true, ColText)
	r := HitRect{X: x + w - 104, Y: y + 6, W: 104, H: 32}
	hs.reg(drawButton(dst, r.X, r.Y, r.W, r.H, btnLbl, "secondary", hs.hovered(r)), action, 0, "")
}

func renderHUDModals(dst *image.RGBA, w, h int, hs *hudState) {
	if hs.modal == "" {
		return
	}
	FillDimOverlay(dst, 175)
	hs.hits = hs.hits[:0]
	switch hs.modal {
	case "reboot", "poweroff":
		mw, mh := 440, 190
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		title, actLbl, actStyle := "Reboot PortixOS PC?", "Reboot Now", "primary"
		if hs.modal == "poweroff" {
			title, actLbl, actStyle = "Shut down PortixOS PC?", "Power Off", "danger"
		}
		drawText(dst, mx+28, my+46, title, 18, true, ColText)
		drawText(dst, mx+28, my+78, "Running services & containers will stop gracefully.", 13, false, ColMuted)
		cr := HitRect{X: mx + 28, Y: my + mh - 60, W: 112, H: 38}
		ok := HitRect{X: mx + mw - 160, Y: my + mh - 60, W: 132, H: 38}
		hs.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", hs.hovered(cr)), "modal-cancel", 0, "")
		hs.reg(drawButton(dst, ok.X, ok.Y, ok.W, ok.H, actLbl, actStyle, hs.hovered(ok)), "modal-ok", 0, hs.modal)

	case "help":
		mw, mh := 520, 290
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		drawText(dst, mx+26, my+40, "Keyboard & Toshiba A505 Shortcuts", 17, true, ColText)
		lines := [][2]string{
			{"1 – 7", "Switch HUD tabs"},
			{"R  /  P  /  B", "Reboot / Power Off / Blank Screen"},
			{"Ctrl + Alt + F2", "Local root console shell"},
			{"Fn + F8  (A505)", "Hardware Wi-Fi radio toggle"},
			{"Fn + F5  (A505)", "Touchpad enable / disable"},
			{"Mouse Wheel", "Scroll Logs"},
		}
		ly := my + 78
		for _, ln := range lines {
			drawText(dst, mx+26, ly, ln[0], 13, true, ColCyan)
			drawTextRight(dst, mx+mw-26, ly, ln[1], 13, false, ColMuted)
			ly += 28
		}
		cr := HitRect{X: mx + mw - 126, Y: my + mh - 54, W: 100, H: 34}
		hs.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Close", "primary", hs.hovered(cr)), "modal-cancel", 0, "")

	case "wifi":
		mw, mh := 470, 260
		if !hs.wifiHidden {
			mh = 212
		}
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		drawText(dst, mx+26, my+38, "Connect to Wi-Fi", 17, true, ColText)
		iy := my + 56
		if hs.wifiHidden {
			sr := HitRect{X: mx + 26, Y: iy + 14, W: mw - 52, H: 38}
			drawGlassCard(dst, sr.X, sr.Y, sr.W, sr.H, 9, ColBg, fieldBorder(hs.activeField == 0))
			drawText(dst, sr.X+12, sr.Y+24, hs.wifiSSID+"_", 13, true, ColText)
			hs.reg(sr, "field", 0, "")
			iy += 58
		} else {
			drawText(dst, mx+26, iy+10, hs.wifiSSID, 13, true, ColCyan)
			iy += 20
		}
		pr := HitRect{X: mx + 26, Y: iy + 14, W: mw - 52, H: 38}
		drawGlassCard(dst, pr.X, pr.Y, pr.W, pr.H, 9, ColBg, fieldBorder(hs.activeField == 1))
		pdisp := strings.Repeat("•", len(hs.wifiPSK))
		if hs.showPW {
			pdisp = hs.wifiPSK
		}
		drawText(dst, pr.X+12, pr.Y+24, pdisp+"_", 13, true, ColText)
		hs.reg(pr, "field", 1, "")
		cr := HitRect{X: mx + 26, Y: my + mh - 56, W: 108, H: 36}
		ok := HitRect{X: mx + mw - 146, Y: my + mh - 56, W: 120, H: 36}
		hs.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", hs.hovered(cr)), "modal-cancel", 0, "")
		hs.reg(drawButton(dst, ok.X, ok.Y, ok.W, ok.H, "Connect", "primary", hs.hovered(ok)), "wifi-submit", 0, "")

	case "static":
		mw, mh := 470, 290
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		drawText(dst, mx+26, my+38, "Static IPv4 — "+hs.staticIface, 17, true, ColText)
		fields := []struct {
			lbl string
			val string
			idx int
		}{{"IP / CIDR", hs.staticCIDR, 0}, {"Gateway", hs.staticGW, 1}, {"DNS", hs.staticDNS, 2}}
		fy := my + 60
		for _, f := range fields {
			drawText(dst, mx+26, fy+8, f.lbl, 10, true, ColMuted)
			fr := HitRect{X: mx + 26, Y: fy + 16, W: mw - 52, H: 36}
			drawGlassCard(dst, fr.X, fr.Y, fr.W, fr.H, 9, ColBg, fieldBorder(hs.activeField == f.idx))
			v := f.val
			if hs.activeField == f.idx {
				v += "_"
			}
			drawText(dst, fr.X+12, fr.Y+23, v, 13, true, ColText)
			hs.reg(fr, "field", f.idx, "")
			fy += 58
		}
		cr := HitRect{X: mx + 26, Y: my + mh - 52, W: 108, H: 36}
		ok := HitRect{X: mx + mw - 146, Y: my + mh - 52, W: 120, H: 36}
		hs.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", hs.hovered(cr)), "modal-cancel", 0, "")
		hs.reg(drawButton(dst, ok.X, ok.Y, ok.W, ok.H, "Apply", "primary", hs.hovered(ok)), "static-submit", 0, "")

	case "hostname", "passwd":
		mw, mh := 450, 210
		mx, my := (w-mw)/2, (h-mh)/2
		drawShadowedWindow(dst, mx, my, mw, mh, 16, ColSurface, ColBorder)
		title := "Change Hostname"
		if hs.modal == "passwd" {
			title = "Change Root / SSH Password"
		}
		drawText(dst, mx+26, my+38, title, 17, true, ColText)
		fr := HitRect{X: mx + 26, Y: my + 68, W: mw - 52, H: 40}
		drawGlassCard(dst, fr.X, fr.Y, fr.W, fr.H, 9, ColBg, ColCyan)
		v := hs.editText
		if hs.modal == "passwd" && !hs.showPW {
			v = strings.Repeat("•", len(v))
		}
		drawText(dst, fr.X+12, fr.Y+25, v+"_", 14, true, ColText)
		if hs.modal == "passwd" {
			sc, scLbl := PasswordStrength(hs.editText)
			scCol := []color.RGBA{ColDim, ColRose, ColAmber, ColCyan, ColEmerald}[sc]
			drawProgressBar(dst, mx+26, my+118, mw-170, 5, float64(sc)/4.0, scCol)
			drawTextRight(dst, mx+mw-26, my+124, scLbl, 11, true, scCol)
		}
		cr := HitRect{X: mx + 26, Y: my + mh - 56, W: 108, H: 36}
		ok := HitRect{X: mx + mw - 146, Y: my + mh - 56, W: 120, H: 36}
		hs.reg(drawButton(dst, cr.X, cr.Y, cr.W, cr.H, "Cancel", "secondary", hs.hovered(cr)), "modal-cancel", 0, "")
		hs.reg(drawButton(dst, ok.X, ok.Y, ok.W, ok.H, "Save", "primary", hs.hovered(ok)), "edit-submit", 0, hs.modal)
	}
}

func drawGaugeCard(dst *image.RGBA, x, y, w, h int, label, value, sub string, frac float64, col color.RGBA, hist []float64) {
	drawGlassCard(dst, x, y, w, h, 16, ColCard, ColBorderDim)
	drawText(dst, x+18, y+26, label, 10, true, ColMuted)
	DrawRingGaugeAA(dst, float64(x+60), float64(y+88), 34, 6.5, frac, color.RGBA{255, 255, 255, 22}, col)
	drawTextCenter(dst, x+60, y+93, value, 13, true, ColText)
	if len(hist) > 1 {
		DrawSparklineAuto(dst, x+110, y+52, w-128, 66, hist, col)
	}
	drawText(dst, x+18, y+140, sub, 11, false, ColMuted)
}

func drawTopoRow(dst *image.RGBA, x, y, w int, label, val string, dotCol color.RGBA) {
	drawDotAA(dst, float64(x+6), float64(y-4), 4.0, dotCol)
	drawText(dst, x+18, y, label, 12, false, ColMuted)
	drawTextRight(dst, x+w, y, val, 12, true, ColText)
}

// RunHUD runs the smooth 30 FPS dirty-rect animated Server HUD with 3-tier async polling!
func RunHUD(fb *Framebuffer, in *InputManager) {
	snap := CollectSnapshot()
	hs := newHUDState(snap)
	hs.curX, hs.curY = fb.Width/2, fb.Height/2
	hs.showCur = true
	fb.SetCursorState(hs.curX, hs.curY, true)

	renderHUDState(fb, snap, hs)
	fb.Present()

	fastCh := make(chan SysSnapshot, 2)
	svcCh := make(chan []ServiceState, 2)
	diskCh := make(chan struct {
		d []DiskItem
		e []ExtPart
	}, 2)
	asyncCh := make(chan hudAsyncMsg, 8)
	stopPoll := make(chan struct{})
	defer close(stopPoll)

	// Tier 1: Fast 2s zero-fork telemetry
	go func() {
		for {
			select {
			case <-stopPoll:
				return
			case <-time.After(2 * time.Second):
				if IsLidClosed() || !fb.awake {
					continue
				}
				fastCh <- CollectFastMetrics(snap)
			}
		}
	}()
	// Tier 2: Medium 6s single-fork OpenRC + Wi-Fi signal
	go func() {
		for {
			select {
			case <-stopPoll:
				return
			case <-time.After(6 * time.Second):
				if IsLidClosed() || !fb.awake {
					continue
				}
				svcCh <- CollectServiceStates()
				w := CollectWifiStatus()
				asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w}
			}
		}
	}()
	// Tier 3: Slow 30s storage/SMART (zero USB HDD thrash!)
	go func() {
		for {
			select {
			case <-stopPoll:
				return
			case <-time.After(30 * time.Second):
				if IsLidClosed() || !fb.awake {
					continue
				}
				diskCh <- struct {
					d []DiskItem
					e []ExtPart
				}{ListBlockDisks(), ListExtPartitions()}
			}
		}
	}()

	// Smooth 30 FPS dirty-rect animation ticker (~75 KB/frame vs 4.2 MB!)
	animTicker := time.NewTicker(33 * time.Millisecond)
	defer animTicker.Stop()

	activeSvcCount := func() (int, color.RGBA) {
		n := 0
		for _, s := range snap.Services {
			if s.Active {
				n++
			}
		}
		if n < len(snap.Services) {
			return n, ColAmber
		}
		return n, ColEmerald
	}

	for {
		needFull := false
		select {
		case fs := <-fastCh:
			snap.CPUPct, snap.CPUMHz, snap.TempC = fs.CPUPct, fs.CPUMHz, fs.TempC
			snap.MemTotalMB, snap.MemUsedMB, snap.ZramMB = fs.MemTotalMB, fs.MemUsedMB, fs.ZramMB
			snap.DiskTotalG, snap.DiskUsedG, snap.DiskReadMBs, snap.DiskWriteMBs = fs.DiskTotalG, fs.DiskUsedG, fs.DiskReadMBs, fs.DiskWriteMBs
			snap.NetRxKBs, snap.NetTxKBs = fs.NetRxKBs, fs.NetTxKBs
			snap.PrimaryNIC, snap.PrimaryIP, snap.Uptime = fs.PrimaryNIC, fs.PrimaryIP, fs.Uptime
			snap.ACOnline, snap.BatteryPct = fs.ACOnline, fs.BatteryPct
			snap.BatteryHealth, snap.BatteryMV, snap.BatteryStatus = fs.BatteryHealth, fs.BatteryMV, fs.BatteryStatus
			snap.LidPolicy, snap.PowerMode = fs.LidPolicy, fs.PowerMode
			hs.cpuHist = append(hs.cpuHist[1:], math.Max(2, snap.CPUPct))
			rp := 0.0
			if snap.MemTotalMB > 0 {
				rp = float64(snap.MemUsedMB) / float64(snap.MemTotalMB) * 100
			}
			hs.ramHist = append(hs.ramHist[1:], math.Max(2, rp))
			if hs.activeTab == 0 {
				needFull = true
			}

		case sv := <-svcCh:
			snap.Services = sv
			if hs.activeTab == 0 || hs.activeTab == 1 {
				needFull = true
			}

		case dk := <-diskCh:
			snap.Disks, snap.ExtParts = dk.d, dk.e
			if hs.activeTab == 3 {
				needFull = true
			}

		case m := <-asyncCh:
			switch m.kind {
			case "wifi":
				if m.wifi != nil {
					snap.Wifi = *m.wifi
				}
			case "scan":
				hs.wifiScan = false
				hs.wifiList = m.scans
				hs.statusMsg = m.note
			case "net":
				if m.netSt != nil {
					snap.Net = *m.netSt
				}
				if m.note != "" {
					hs.statusMsg = m.note
				}
			case "ntest":
				hs.netTest = m.ntest
				hs.statusMsg = "Connectivity test complete."
			case "set":
				if m.setSt != nil {
					snap.Settings = *m.setSt
					snap.Hostname = m.setSt.Hostname
					snap.LidPolicy = m.setSt.LidPolicy
					snap.PowerMode = m.setSt.PowerMode
				}
				if m.note != "" {
					hs.statusMsg = m.note
				}
			case "ext":
				snap.ExtParts = m.extP
				if m.note != "" {
					hs.statusMsg = m.note
				}
			case "upd":
				hs.updCount = m.updCnt
				hs.statusMsg = m.note
			case "note":
				hs.statusMsg = m.note
			}
			needFull = true

		case <-animTicker.C:
			if IsLidClosed() {
				continue
			}
			// Configurable idle screen auto-blank (0 = Never)
			if snap.Settings.IdleBlankSec > 0 && fb.awake && time.Since(hs.lastInputAt) > time.Duration(snap.Settings.IdleBlankSec)*time.Second {
				fb.Sleep()
				continue
			}
			if !fb.awake {
				continue
			}
			// Ease telemetry fractions smoothly
			targetCPU := snap.CPUPct / 100.0
			targetRAM := 0.0
			if snap.MemTotalMB > 0 {
				targetRAM = float64(snap.MemUsedMB) / float64(snap.MemTotalMB)
			}
			hs.dispCPU += (targetCPU - hs.dispCPU) * 0.14
			hs.dispRAM += (targetRAM - hs.dispRAM) * 0.14
			hs.dispDisk += (snapDiskFrac(snap) - hs.dispDisk) * 0.14
			hs.dispHealth += (snapHealthFrac(snap) - hs.dispHealth) * 0.14

			if hs.activeTab == 0 && hs.modal == "" && hs.baseCanvas != nil {
				hs.radarAng += 0.032
				ioSpeed := 0.035 + math.Min(0.28, (snap.DiskReadMBs+snap.DiskWriteMBs)*0.015)
				hs.ioAng += ioSpeed
				hs.pulsePhase += 0.033

				// Restore ONLY the 4 tiny animated dirty rects (~75 KB total!)
				for _, r := range []HitRect{hs.rectClockColon, hs.rectHealthRing, hs.rectStorageIO, hs.rectTopoPulse} {
					restoreSubRect(fb.Canvas, hs.baseCanvas, r)
				}
				ac, hc := activeSvcCount()
				drawOverviewDynamicSprites(fb.Canvas, snap, hs, ac, hc)
				for _, r := range []HitRect{hs.rectClockColon, hs.rectHealthRing, hs.rectStorageIO, hs.rectTopoPulse} {
					fb.PresentRect(r.X, r.Y, r.W, r.H)
				}
			}

		case ev := <-in.Events:
			hs.lastInputAt = time.Now()
			if !fb.awake {
				fb.Wake()
				needFull = true
				continue
			}
			switch ev.Kind {
			case "move":
				hs.curX, hs.curY = ev.X, ev.Y
				hs.showCur = true
				fb.MoveCursorFast(ev.X, ev.Y)
				continue

			case "click":
				hs.curX, hs.curY = ev.X, ev.Y
				hs.showCur = true
				for i := len(hs.hits) - 1; i >= 0; i-- {
					h := hs.hits[i]
					if !h.rect.Contains(ev.X, ev.Y) {
						continue
					}
					switch h.action {
					case "tab":
						hs.activeTab = h.arg
						hs.statusMsg = ""
						if h.arg == 2 {
							go func() {
								n := CollectNetStatus()
								w := CollectWifiStatus()
								asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w}
								asyncCh <- hudAsyncMsg{kind: "net", netSt: &n}
							}()
						} else if h.arg == 3 {
							go func() {
								asyncCh <- hudAsyncMsg{kind: "ext", extP: ListExtPartitions()}
							}()
						} else if h.arg == 4 {
							hs.logLines = ReadLogTailSource(hs.logSrc, 60)
							hs.logScroll = 0
						} else if h.arg == 6 {
							go func() {
								s := CollectHostSettings()
								asyncCh <- hudAsyncMsg{kind: "set", setSt: &s}
							}()
						}
					case "help":
						hs.modal = "help"
					case "log-src":
						hs.logSrc = h.str
						hs.logLines = ReadLogTailSource(hs.logSrc, 60)
						hs.logScroll = 0
					case "svc-start", "svc-stop", "svc-restart":
						act := strings.TrimPrefix(h.action, "svc-")
						hs.statusMsg = strings.Title(act) + "ing " + h.str + "..."
						go func(n, a string) { _ = ServiceAction(n, a); svcCh <- CollectServiceStates() }(h.str, act)
					case "scan-wifi":
						hs.wifiScan = true
						hs.statusMsg = "Scanning Wi-Fi..."
						go func() {
							w := CollectWifiStatus()
							list := ScanWifiNetworks()
							asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w}
							asyncCh <- hudAsyncMsg{kind: "scan", scans: list, note: fmt.Sprintf("Found %d network(s).", len(list))}
						}()
					case "wifi-unblock":
						go func() { _ = CtlWifiUnblock(); time.Sleep(400 * time.Millisecond); w := CollectWifiStatus(); asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w, note: "Radio unblocked."} }()
					case "wifi-hidden":
						hs.modal = "wifi"
						hs.wifiHidden = true
						hs.wifiSSID, hs.wifiPSK = "", ""
						hs.activeField = 0
					case "wifi-pick":
						hs.modal = "wifi"
						hs.wifiHidden = false
						hs.wifiSSID, hs.wifiPSK = h.str, ""
						hs.activeField = 1
					case "wifi-submit":
						ssid, psk, hid := strings.TrimSpace(hs.wifiSSID), hs.wifiPSK, hs.wifiHidden
						hs.modal = ""
						hs.statusMsg = "Connecting to " + ssid + "..."
						go func() {
							if err := ConnectWifiHidden(ssid, psk, hid); err != nil {
								asyncCh <- hudAsyncMsg{kind: "note", note: "Wi-Fi error: " + err.Error()}
								return
							}
							time.Sleep(2500 * time.Millisecond)
							w := CollectWifiStatus()
							n := CollectNetStatus()
							asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w}
							asyncCh <- hudAsyncMsg{kind: "net", netSt: &n, note: "Connected to " + ssid}
						}()
					case "wifi-disc":
						go func() { _ = CtlWifiDisconnect(); w := CollectWifiStatus(); asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w, note: "Wi-Fi disconnected."} }()
					case "wifi-forget":
						go func() { _ = CtlWifiForget(); w := CollectWifiStatus(); asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w, note: "Saved Wi-Fi cleared."} }()
					case "wifi-ps":
						turnOn := snap.Wifi.PowerSave != "on"
						go func() { _ = CtlWifiPowerSave(turnOn); w := CollectWifiStatus(); asyncCh <- hudAsyncMsg{kind: "wifi", wifi: &w, note: "Updated Wi-Fi power-save."} }()
					case "net-test":
						hs.statusMsg = "Running connectivity test..."
						go func() { r := CtlNetTest(); asyncCh <- hudAsyncMsg{kind: "ntest", ntest: &r} }()
					case "net-static":
						hs.modal = "static"
						hs.staticIface = h.str
						hs.activeField = 0
					case "static-submit":
						iface, cidr, gw, dns := hs.staticIface, hs.staticCIDR, hs.staticGW, hs.staticDNS
						hs.modal = ""
						go func() {
							_ = CtlNetStatic(iface, cidr, gw, dns)
							n := CollectNetStatus()
							asyncCh <- hudAsyncMsg{kind: "net", netSt: &n, note: "Applied static IP on " + iface}
						}()
					case "net-dhcp":
						go func(ifc string) {
							_ = CtlNetDHCP(ifc)
							time.Sleep(1500 * time.Millisecond)
							n := CollectNetStatus()
							asyncCh <- hudAsyncMsg{kind: "net", netSt: &n, note: "Switched " + ifc + " to DHCP"}
						}(h.str)
					case "net-wol":
						go func(ifc string) {
							on := true
							for _, nc := range snap.Net.NICs {
								if nc.Name == ifc && nc.WoL == "on" {
									on = false
								}
							}
							_ = CtlNetWoL(ifc, on)
							n := CollectNetStatus()
							asyncCh <- hudAsyncMsg{kind: "net", netSt: &n, note: "Updated Wake-on-LAN on " + ifc}
						}(h.str)
					case "usb-mount":
						go func(dev string) {
							mnt, err := CtlStorageMount(dev)
							note := "Mounted " + mnt
							if err != nil {
								note = "Mount failed for " + dev
							}
							asyncCh <- hudAsyncMsg{kind: "ext", extP: ListExtPartitions(), note: note}
						}(h.str)
					case "usb-unmount":
						go func(dev string) {
							_ = CtlStorageUnmount(dev)
							asyncCh <- hudAsyncMsg{kind: "ext", extP: ListExtPartitions(), note: "Safely unmounted " + dev}
						}(h.str)
					case "stor-clean":
						hs.statusMsg = "Cleaning caches & dangling images..."
						go func() { _ = CtlStorageClean(); asyncCh <- hudAsyncMsg{kind: "note", note: "Junk cache cleaned!"} }()
					case "lid":
						snap.LidPolicy = h.str
						SetLidPolicy(h.str)
						go func(v string) { _ = CtlSysSet("lid", v) }(h.str)
					case "power":
						snap.PowerMode = h.str
						SetPowerMode(h.str)
						go func(v string) { _ = CtlSysSet("power", v) }(h.str)
					case "bright-dn":
						np := max(10, snap.Settings.Brightness-10)
						snap.Settings.Brightness = np
						go func(v int) { _ = CtlSysSet("brightness", fmt.Sprintf("%d", v)) }(np)
					case "bright-up":
						np := min(100, snap.Settings.Brightness+10)
						snap.Settings.Brightness = np
						go func(v int) { _ = CtlSysSet("brightness", fmt.Sprintf("%d", v)) }(np)
					case "idle":
						snap.Settings.IdleBlankSec = h.arg
						go func(v int) { _ = CtlSysSet("idle-blank", fmt.Sprintf("%d", v)) }(h.arg)
					case "sched-30m":
						go func() { _ = CtlSysSet("schedule", "reboot-30m"); asyncCh <- hudAsyncMsg{kind: "note", note: "Reboot scheduled in 30 min."} }()
					case "blank":
						fb.Sleep()
						continue
					case "edit-host":
						hs.modal = "hostname"
						hs.editText = snap.Settings.Hostname
					case "edit-pw":
						hs.modal = "passwd"
						hs.editText = ""
					case "edit-submit":
						if h.str == "hostname" {
							hn := hs.editText
							hs.modal = ""
							go func() {
								if err := CtlSysSet("hostname", hn); err != nil {
									asyncCh <- hudAsyncMsg{kind: "note", note: "Error: " + err.Error()}
									return
								}
								s := CollectHostSettings()
								asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "Hostname updated to " + hn}
							}()
						} else {
							pw := hs.editText
							hs.modal = ""
							go func() {
								if err := CtlPasswd(pw); err != nil {
									asyncCh <- hudAsyncMsg{kind: "note", note: "Error: " + err.Error()}
									return
								}
								asyncCh <- hudAsyncMsg{kind: "note", note: "Root/SSH password updated."}
							}()
						}
					case "toggle-tz":
						nt := "Asia/Kolkata"
						if snap.Settings.Timezone == "Asia/Kolkata" {
							nt = "UTC"
						}
						go func() { _ = CtlSysSet("tz", nt); s := CollectHostSettings(); asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "Timezone set to " + nt} }()
					case "toggle-km":
						nk := "gb"
						if snap.Settings.Keymap == "gb" {
							nk = "us"
						}
						go func() { _ = CtlSysSet("keymap", nk); s := CollectHostSettings(); asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "Keymap set to " + nk} }()
					case "toggle-fw":
						v := "off"
						if !snap.Settings.Firewall {
							v = "on"
						}
						go func() { _ = CtlSysSet("firewall", v); s := CollectHostSettings(); asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "Firewall turned " + v} }()
					case "toggle-mdns":
						v := "off"
						if !snap.Settings.MDNS {
							v = "on"
						}
						go func() { _ = CtlSysSet("mdns", v); s := CollectHostSettings(); asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "mDNS turned " + v} }()
					case "toggle-cf":
						v := "12h"
						if snap.Settings.ClockFmt == "12h" {
							v = "24h"
						}
						go func() { _ = CtlSysSet("clock-fmt", v); s := CollectHostSettings(); asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "Clock format: " + v} }()
					case "toggle-prof":
						v := "minimal"
						if snap.Settings.Profile == "minimal" {
							v = "full"
						}
						go func() { _ = CtlSysSet("profile", v); s := CollectHostSettings(); asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "Profile set to " + v} }()
					case "toggle-sshpw":
						v := "off"
						if !snap.Settings.SSHPwAuth {
							v = "on"
						}
						go func() {
							if err := CtlSysSet("ssh-pw-auth", v); err != nil {
								asyncCh <- hudAsyncMsg{kind: "note", note: err.Error()}
								return
							}
							s := CollectHostSettings()
							asyncCh <- hudAsyncMsg{kind: "set", setSt: &s, note: "SSH password auth: " + v}
						}()
					case "ntp-sync":
						go func() { _ = CtlSysSet("ntp-sync", "now"); asyncCh <- hudAsyncMsg{kind: "note", note: "NTP & RTC synced."} }()
					case "backup":
						go func() { p, err := CtlBackupCreate(); note := "Saved " + p; if err != nil { note = "Backup failed" }; asyncCh <- hudAsyncMsg{kind: "note", note: note} }()
					case "upd-check":
						hs.statusMsg = "Checking Alpine updates..."
						go func() { c := CtlUpdatesCheck(); asyncCh <- hudAsyncMsg{kind: "upd", updCnt: c, note: c + " package update(s) available."} }()
					case "diag":
						go func() { p, _ := CtlDiag(); asyncCh <- hudAsyncMsg{kind: "note", note: "Saved diagnostics to " + p} }()
					case "rerun-wiz":
						RunSetupWizard(fb, in)
						snap = CollectSnapshot()
					case "field":
						hs.activeField = h.arg
					case "ask-reboot":
						hs.modal = "reboot"
					case "ask-poweroff":
						hs.modal = "poweroff"
					case "modal-cancel":
						hs.modal = ""
					case "modal-ok":
						mode := h.str
						hs.modal = ""
						RunExitAnim(fb, mode)
						if mode == "reboot" {
							_ = exec.Command("reboot").Run()
						} else {
							_ = exec.Command("poweroff").Run()
						}
						return
					}
					break
				}
				needFull = true

			case "key":
				if hs.modal == "wifi" || hs.modal == "static" || hs.modal == "hostname" || hs.modal == "passwd" {
					handleHUDModalKey(hs, ev.Key)
					needFull = true
					break
				}
				switch ev.Key {
				case "1", "2", "3", "4", "5", "6", "7":
					hs.activeTab = int(ev.Key[0] - '1')
					if hs.activeTab == 4 {
						hs.logLines = ReadLogTailSource(hs.logSrc, 60)
						hs.logScroll = 0
					}
				case "scroll-up":
					if hs.activeTab == 4 && hs.logScroll+3 < len(hs.logLines) {
						hs.logScroll += 3
					}
				case "scroll-down":
					if hs.activeTab == 4 && hs.logScroll >= 3 {
						hs.logScroll -= 3
					} else {
						hs.logScroll = 0
					}
				case "up":
					if hs.activeTab == 4 && hs.logScroll+1 < len(hs.logLines) {
						hs.logScroll++
					} else {
						hs.activeTab = (hs.activeTab + len(hudTabs) - 1) % len(hudTabs)
					}
				case "down", "tab":
					if hs.activeTab == 4 && hs.logScroll > 0 && ev.Key == "down" {
						hs.logScroll--
					} else {
						hs.activeTab = (hs.activeTab + 1) % len(hudTabs)
					}
				case "r":
					hs.modal = "reboot"
				case "p":
					hs.modal = "poweroff"
				case "b":
					fb.Sleep()
					continue
				case "esc":
					hs.modal = ""
				}
				needFull = true
			}
		}

		if needFull {
			fb.SetCursorState(hs.curX, hs.curY, hs.showCur)
			renderHUDState(fb, snap, hs)
			fb.Present()
		}
	}
}

func handleHUDModalKey(hs *hudState, key string) {
	if key == "esc" {
		hs.modal = ""
		return
	}
	if key == "tab" {
		if hs.modal == "wifi" && hs.wifiHidden {
			hs.activeField = (hs.activeField + 1) % 2
		} else if hs.modal == "static" {
			hs.activeField = (hs.activeField + 1) % 3
		}
		return
	}
	edit := func(s *string, maxLen int) {
		if key == "backspace" && len(*s) > 0 {
			*s = (*s)[:len(*s)-1]
		} else if len(key) == 1 && key[0] >= 32 && key[0] <= 126 && len(*s) < maxLen {
			*s += key
		}
	}
	switch hs.modal {
	case "wifi":
		if hs.wifiHidden && hs.activeField == 0 {
			edit(&hs.wifiSSID, 32)
		} else {
			edit(&hs.wifiPSK, 64)
		}
	case "static":
		if hs.activeField == 0 {
			edit(&hs.staticCIDR, 24)
		} else if hs.activeField == 1 {
			edit(&hs.staticGW, 20)
		} else {
			edit(&hs.staticDNS, 48)
		}
	case "hostname":
		edit(&hs.editText, 32)
	case "passwd":
		edit(&hs.editText, 64)
	}
}
