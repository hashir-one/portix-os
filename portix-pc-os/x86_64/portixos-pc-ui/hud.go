package main

import (
	"fmt"
	"image"
	"image/color"
	"os/exec"
	"strings"
	"time"
)

var hudTabs = []string{"Overview", "Services", "Network", "Storage", "Logs", "Power & Lid"}

// RenderHUD draws the sleek widescreen Obsidian Gold PortixOS PC Server HUD.
func RenderHUD(fb *Framebuffer, snap SysSnapshot, activeTab int, curX, curY int, showCursor bool) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	fillRect(dst, 0, 0, w, h, ColContent)

	// Topbar
	fillRect(dst, 0, 0, w, 52, ColSidebar)
	fillRect(dst, 0, 51, w, 1, ColBorder)
	drawPortixLogo(dst, 18, 12, 28)
	drawText(dst, 56, 31, "PortixOS PC", 16, true, ColText)
	drawText(dst, 174, 31, fmt.Sprintf("%s  •  %s", snap.Hostname, snap.CPUModel), 12, false, ColMuted)

	activeSvc := 0
	for _, s := range snap.Services {
		if s.Active {
			activeSvc++
		}
	}
	pillW := drawPill(dst, w-290, 12, fmt.Sprintf("%d/%d Services", activeSvc, len(snap.Services)), 11, ColEmeraldBg, ColEmerald, ColEmerald)
	_ = pillW
	drawPill(dst, w-152, 12, fmt.Sprintf("%s • %d°C", strings.ToUpper(snap.PowerMode), snap.TempC), 11, ColGoldSoft, ColGold, ColGold)

	// Sidebar
	railW := 188
	fillRect(dst, 0, 52, railW, h-52, ColSidebar)
	fillRect(dst, railW-1, 52, 1, h-52, ColBorder)

	ty := 68
	for i, name := range hudTabs {
		if i == activeTab {
			fillRoundRect(dst, 10, ty, railW-22, 36, 8, ColGoldSoft)
			fillRect(dst, 10, ty+8, 3, 20, ColGold)
			drawText(dst, 26, ty+23, name, 13, true, ColText)
		} else {
			drawText(dst, 26, ty+23, name, 13, false, ColMuted)
		}
		drawTextRight(dst, railW-22, ty+23, fmt.Sprintf("%d", i+1), 11, false, ColDim)
		ty += 42
	}

	// Sidebar footer
	fillRect(dst, 14, h-92, railW-28, 1, ColBorder)
	acLbl := "Battery"
	if snap.ACOnline {
		acLbl = "AC Online"
	}
	if snap.BatteryPct >= 0 {
		acLbl = fmt.Sprintf("%s • %d%%", acLbl, snap.BatteryPct)
	}
	drawText(dst, 18, h-68, acLbl, 12, false, ColMuted)
	drawText(dst, 18, h-46, "Uptime: "+snap.Uptime, 12, false, ColMuted)
	drawText(dst, 18, h-24, "hashir.one", 12, true, ColGold)

	// Content area
	ox := railW + 24
	oy := 76
	cw := w - ox - 24

	switch activeTab {
	case 0: // Overview
		gap := 14
		kw := (cw - gap*3) / 4
		kh := 116
		drawKPICard(dst, ox, oy, kw, kh, "CPU LOAD", fmt.Sprintf("%.1f%%", snap.CPUPct), fmt.Sprintf("%d Cores • %d°C", snap.CPUCores, snap.TempC), snap.CPUPct/100.0, ColCyan)
		ramPct := 0.0
		if snap.MemTotalMB > 0 {
			ramPct = float64(snap.MemUsedMB) / float64(snap.MemTotalMB)
		}
		drawKPICard(dst, ox+(kw+gap), oy, kw, kh, "MEMORY", fmt.Sprintf("%.2f / %.1f GB", float64(snap.MemUsedMB)/1024, float64(snap.MemTotalMB)/1024), fmt.Sprintf("ZRAM %d MB", snap.ZramMB), ramPct, ColEmerald)
		dPct := 0.0
		if snap.DiskTotalG > 0 {
			dPct = snap.DiskUsedG / snap.DiskTotalG
		}
		drawKPICard(dst, ox+(kw+gap)*2, oy, kw, kh, "STORAGE /", fmt.Sprintf("%.1f / %.1f GB", snap.DiskUsedG, snap.DiskTotalG), "ext4 Persistent", dPct, ColGold)
		drawCard(dst, ox+(kw+gap)*3, oy, kw, kh, 12, ColCard, ColBorder)
		drawText(dst, ox+(kw+gap)*3+16, oy+24, "NETWORK", 11, true, ColMuted)
		drawText(dst, ox+(kw+gap)*3+16, oy+56, snap.PrimaryIP, 18, true, ColText)
		drawText(dst, ox+(kw+gap)*3+16, oy+82, snap.PrimaryNIC+" • mDNS portix.local", 12, false, ColCyan)
		drawText(dst, ox+(kw+gap)*3+16, oy+102, "Lid: "+strings.ToUpper(snap.LidPolicy)+" protect", 11, true, ColEmerald)

		// QR + Web Control Panel card
		rowY := oy + kh + 18
		panelURL := fmt.Sprintf("http://%s:8443", snap.PrimaryIP)
		if snap.PrimaryIP == "Offline" || snap.PrimaryIP == "" {
			panelURL = "http://portix.local:8443"
		}
		qrCardW := min(420, cw*45/100)
		drawCard(dst, ox, rowY, qrCardW, 152, 12, ColCard, ColBorder)
		drawQRCode(dst, ox+18, rowY+18, 116, panelURL)
		drawText(dst, ox+150, rowY+44, "Web Control Panel", 16, true, ColText)
		drawText(dst, ox+150, rowY+70, panelURL, 13, true, ColCyan)
		drawText(dst, ox+150, rowY+94, "http://portix.local:8443", 12, false, ColMuted)
		drawText(dst, ox+150, rowY+122, "Scan QR from phone on LAN", 12, false, ColDim)

		// System Specs Card
		specX := ox + qrCardW + 16
		specW := cw - qrCardW - 16
		drawCard(dst, specX, rowY, specW, 152, 12, ColCard, ColBorder)
		drawText(dst, specX+20, rowY+30, "System & Laptop Care", 15, true, ColText)
		drawText(dst, specX+20, rowY+62, "Base OS: Alpine 3.21 LTS (x86_64)  •  OpenRC", 13, false, ColMuted)
		drawText(dst, specX+20, rowY+86, "Docker: native overlay2  •  Firewall: PORTIX_INPUT (multi-NIC)", 13, false, ColMuted)
		drawText(dst, specX+20, rowY+110, "Lid Close: Ignore suspend + Backlight OFF (0% CPU)", 13, true, ColEmerald)
		drawText(dst, specX+20, rowY+134, "Keys: [1-6] Switch Tabs  •  [L] Lid Mode  •  [R] Reboot", 12, false, ColDim)

		// Recent logs strip
		logY := rowY + 170
		logH := max(120, h-logY-20)
		drawCard(dst, ox, logY, cw, logH, 12, ColCard, ColBorder)
		drawText(dst, ox+20, logY+28, "Recent Activity", 14, true, ColText)
		ly := logY + 54
		for _, ln := range snap.Logs {
			if ly > logY+logH-14 {
				break
			}
			drawText(dst, ox+20, ly, ln, 12, false, classifyLogColor(ln))
			ly += 22
		}

	case 1: // Services
		drawText(dst, ox, oy+16, "OpenRC Stack Services", 18, true, ColText)
		cols := 2
		gap := 14
		sw := (cw - gap) / cols
		sy := oy + 36
		for i, s := range snap.Services {
			colIdx := i % cols
			rowIdx := i / cols
			sx := ox + colIdx*(sw+gap)
			yy := sy + rowIdx*66
			drawCard(dst, sx, yy, sw, 54, 10, ColCard, ColBorder)
			drawText(dst, sx+18, yy+33, s.Name, 14, true, ColText)
			if s.Active {
				drawPill(dst, sx+sw-96, yy+14, "ACTIVE", 11, ColEmeraldBg, ColEmerald, ColEmerald)
			} else {
				drawPill(dst, sx+sw-104, yy+14, "STOPPED", 11, ColRoseBg, ColRose, ColRose)
			}
		}

	case 2: // Network
		drawText(dst, ox, oy+16, "Network, mDNS & Cloudflare Tunnels", 18, true, ColText)
		drawCard(dst, ox, oy+36, cw, 160, 12, ColCard, ColBorder)
		drawText(dst, ox+20, oy+70, "Primary Interface:  "+snap.PrimaryNIC+"  —  "+snap.PrimaryIP, 15, true, ColText)
		drawText(dst, ox+20, oy+100, "mDNS Address:       http://portix.local:8443", 14, false, ColCyan)
		drawText(dst, ox+20, oy+128, "Firewall:           PORTIX_INPUT default-DROP (multi-NIC IPv4 + IPv6)", 14, false, ColEmerald)
		drawText(dst, ox+20, oy+156, "Tunnel Control:     Manage domains, SSH & workers in the Web Panel (:8443)", 13, false, ColMuted)

	case 3: // Storage & SMART
		drawText(dst, ox, oy+16, "Storage & SMART Disk Health", 18, true, ColText)
		dy := oy + 36
		for _, d := range snap.Disks {
			drawCard(dst, ox, dy, cw, 64, 10, ColCard, ColBorder)
			szG := float64(d.SizeBytes) / float64(1<<30)
			drawText(dst, ox+20, dy+28, fmt.Sprintf("%s  —  %s", d.Path, d.Model), 14, true, ColText)
			drawText(dst, ox+20, dy+48, fmt.Sprintf("%.1f GB • %s • Temp %d°C", szG, strings.ToUpper(d.Tran), d.TempC), 12, false, ColMuted)
			bg, fg, brd := ColEmeraldBg, ColEmerald, ColEmerald
			if d.Smart == "FAIL" {
				bg, fg, brd = ColRoseBg, ColRose, ColRose
			} else if d.IsBoot {
				bg, fg, brd = ColGoldSoft, ColGold, ColGold
			}
			drawPill(dst, ox+cw-118, dy+19, d.Smart, 11, bg, fg, brd)
			dy += 76
		}

	case 4: // Logs
		drawText(dst, ox, oy+16, "System & Service Logs", 18, true, ColText)
		drawCard(dst, ox, oy+36, cw, h-oy-60, 12, ColCard, ColBorder)
		ly := oy + 66
		for _, ln := range snap.Logs {
			if ly > h-40 {
				break
			}
			drawText(dst, ox+18, ly, ln, 12, false, classifyLogColor(ln))
			ly += 22
		}

	case 5: // Power & Lid
		drawText(dst, ox, oy+16, "Power, Governor & Laptop Lid Protection", 18, true, ColText)
		drawCard(dst, ox, oy+36, cw, 160, 12, ColCard, ColBorder)
		drawText(dst, ox+20, oy+70, "Current Lid Policy:  "+strings.ToUpper(snap.LidPolicy)+"   [Press L to cycle server / ignore / suspend]", 14, true, ColEmerald)
		drawText(dst, ox+20, oy+100, "Current CPU Mode:    "+strings.ToUpper(snap.PowerMode)+"   [Press G to cycle eco / balanced / turbo / auto]", 14, true, ColGold)
		drawText(dst, ox+20, oy+134, "Power Actions:       [R] Graceful Reboot    •    [P] Graceful Power Off", 13, false, ColMuted)
		drawText(dst, ox+20, oy+162, "Screen Blank:        [B] Turn LCD Backlight Off (wakes on keypress or lid open)", 13, false, ColDim)
	}

	if showCursor {
		drawCursor(dst, curX, curY)
	}
}

func drawKPICard(dst *image.RGBA, x, y, w, h int, label, value, sub string, frac float64, barCol color.RGBA) {
	drawCard(dst, x, y, w, h, 12, ColCard, ColBorder)
	drawText(dst, x+16, y+24, label, 11, true, ColMuted)
	drawText(dst, x+16, y+56, value, 20, true, ColText)
	drawProgressBar(dst, x+16, y+72, w-32, 6, frac, barCol)
	drawText(dst, x+16, y+100, sub, 12, false, ColMuted)
}

// RunHUD executes the interactive Server HUD loop (0% CPU when laptop lid is closed!).
func RunHUD(fb *Framebuffer, in *InputManager) {
	activeTab := 0
	snap := CollectSnapshot()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	RenderHUD(fb, snap, activeTab, fb.Width/2, fb.Height/2, false)
	fb.Present()

	for {
		select {
		case <-ticker.C:
			if IsLidClosed() {
				continue // Zero wasted redraw CPU while lid is shut
			}
			snap = CollectSnapshot()
			cx, cy := in.Cursor()
			RenderHUD(fb, snap, activeTab, cx, cy, false)
			fb.Present()
		case ev := <-in.Events:
			if ev.Kind == "key" {
				switch ev.Key {
				case "1":
					activeTab = 0
				case "2":
					activeTab = 1
				case "3":
					activeTab = 2
				case "4":
					activeTab = 3
				case "5":
					activeTab = 4
				case "6":
					activeTab = 5
				case "up":
					activeTab = (activeTab + len(hudTabs) - 1) % len(hudTabs)
				case "down", "tab":
					activeTab = (activeTab + 1) % len(hudTabs)
				case "l":
					switch snap.LidPolicy {
					case "server":
						snap.LidPolicy = "ignore"
					case "ignore":
						snap.LidPolicy = "suspend"
					default:
						snap.LidPolicy = "server"
					}
					SetLidPolicy(snap.LidPolicy)
				case "g":
					switch snap.PowerMode {
					case "eco":
						snap.PowerMode = "balanced"
					case "balanced":
						snap.PowerMode = "turbo"
					case "turbo":
						snap.PowerMode = "auto"
					default:
						snap.PowerMode = "eco"
					}
					SetPowerMode(snap.PowerMode)
				case "b":
					fb.Sleep()
					continue
				case "r":
					RunExitAnim(fb, "reboot")
					_ = exec.Command("reboot").Run()
					return
				case "p":
					RunExitAnim(fb, "shutdown")
					_ = exec.Command("poweroff").Run()
					return
				}
				fb.Wake()
				cx, cy := in.Cursor()
				RenderHUD(fb, snap, activeTab, cx, cy, true)
				fb.Present()
			} else if ev.Kind == "move" {
				if IsLidClosed() {
					continue
				}
				RenderHUD(fb, snap, activeTab, ev.X, ev.Y, true)
				fb.Present()
			} else if ev.Kind == "click" {
				fb.Wake()
				if ev.X < 188 && ev.Y >= 68 {
					idx := (ev.Y - 68) / 42
					if idx >= 0 && idx < len(hudTabs) {
						activeTab = idx
					}
				}
				RenderHUD(fb, snap, activeTab, ev.X, ev.Y, true)
				fb.Present()
			}
		}
	}
}
