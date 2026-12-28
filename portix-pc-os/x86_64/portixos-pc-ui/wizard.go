package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// WizardState manages First-Time Setup Wizard state on fresh installs.
type WizardState struct {
	Step      int
	Hostname  string
	Timezone  string
	LidPolicy string
	WiFiSSID  string
	WiFiPSK   string
	StatusMsg string
}

func NewWizardState() *WizardState {
	h, _ := os.Hostname()
	if h == "" {
		h = "toshiba-a505"
	}
	return &WizardState{
		Step:      0,
		Hostname:  h,
		Timezone:  "UTC",
		LidPolicy: "server",
	}
}

// RenderWizard draws the clean centered First-Time Setup Wizard card.
func RenderWizard(fb *Framebuffer, ws *WizardState, snap SysSnapshot) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	blitAmbientBg(dst)

	cw := min(760, w-64)
	ch := min(490, h-64)
	cx := (w - cw) / 2
	cy := (h - ch) / 2

	drawShadowedWindow(dst, cx, cy, cw, ch, 18, ColContent, ColBorder)
	DrawMiniHexIcon(dst, float64(cx+44), float64(cy+44), 1.65)
	drawText(dst, cx+74, cy+46, "Welcome to PortixOS PC", 20, true, ColText)
	drawText(dst, cx+74, cy+66, "First-Time Setup  •  Arrows/Tab/Enter to navigate", 13, false, ColMuted)
	fillRect(dst, cx+24, cy+84, cw-48, 1, ColDivider)

	steps := []string{"1. Network", "2. Identity", "3. Lid Policy", "4. Finish"}
	sx := cx + 28
	for i, s := range steps {
		bg, fg, brd := ColCard, ColMuted, ColBorderDim
		if i == ws.Step {
			bg, fg, brd = ColCyanSoft, ColCyan, ColBorder
		} else if i < ws.Step {
			bg, fg, brd = ColEmeraldBg, ColEmerald, ColEmerald
		}
		sx += drawPill(dst, sx, cy+102, s, 12, bg, fg, brd) + 10
	}

	by := cy + 160
	switch ws.Step {
	case 0:
		drawText(dst, cx+28, by, "Detected Network Interface", 16, true, ColText)
		col := ColEmerald
		lbl := fmt.Sprintf("%s  •  %s  (Connected)", snap.PrimaryNIC, snap.PrimaryIP)
		if snap.PrimaryIP == "Offline" || snap.PrimaryIP == "" {
			col = ColAmber
			lbl = "No wired IP yet — plug Ethernet or configure Wi-Fi via SSH/Panel"
		}
		drawCard(dst, cx+28, by+18, cw-56, 54, 10, ColContent, ColBorder)
		drawText(dst, cx+46, by+50, lbl, 14, false, col)
		drawText(dst, cx+28, by+102, fmt.Sprintf("After setup, open: http://%s:8443  or  http://portix.local:8443", snap.PrimaryIP), 13, false, ColCyan)
	case 1:
		drawText(dst, cx+28, by, "Device Hostname & Timezone", 16, true, ColText)
		drawCard(dst, cx+28, by+18, cw-56, 50, 10, ColBg, ColCyan)
		drawText(dst, cx+46, by+48, "Hostname:  "+ws.Hostname+"_", 14, true, ColText)
		drawCard(dst, cx+28, by+82, cw-56, 50, 10, ColBg, ColBorderDim)
		drawText(dst, cx+46, by+112, "Timezone:  "+ws.Timezone+"  (press T to toggle UTC / Asia/Kolkata)", 14, false, ColMuted)
	case 2:
		drawText(dst, cx+28, by, "Laptop Lid-Close Server Protection", 16, true, ColText)
		opts := []struct {
			k, title, desc string
		}{
			{"server", "Server Mode (Recommended)", "Never suspend when lid closes; turn LCD backlight OFF (0%) to save power & heat."},
			{"ignore", "Ignore Only", "Keep both server and screen awake when lid closes."},
			{"suspend", "Suspend", "Traditional laptop sleep when lid closes (server goes offline!)."},
		}
		oy := by + 18
		for _, o := range opts {
			brd := ColBorderDim
			bg := ColCard
			if ws.LidPolicy == o.k {
				brd = ColCyan
				bg = ColCyanSoft
			}
			drawCard(dst, cx+28, oy, cw-56, 58, 10, bg, brd)
			drawText(dst, cx+46, oy+24, o.title, 14, true, ColText)
			drawText(dst, cx+46, oy+44, o.desc, 12, false, ColMuted)
			oy += 68
		}
	default:
		drawText(dst, cx+28, by, "Ready to Launch PortixOS PC!", 18, true, ColEmerald)
		drawText(dst, cx+28, by+34, "Hostname: "+ws.Hostname+"   •   Timezone: "+ws.Timezone+"   •   Lid Policy: "+ws.LidPolicy, 13, false, ColText)
		drawText(dst, cx+28, by+62, "Default SSH: root / portixos  (change immediately in Web Panel or SSH!)", 13, false, ColAmber)
		drawText(dst, cx+28, by+94, "Press ENTER to save settings and open the Server HUD.", 14, true, ColCyan)
	}

	if ws.StatusMsg != "" {
		drawText(dst, cx+28, cy+ch-58, ws.StatusMsg, 12, false, ColAmber)
	}
	fillRect(dst, cx+24, cy+ch-48, cw-48, 1, ColDivider)
	drawText(dst, cx+28, cy+ch-20, "[ESC] Back", 13, false, ColMuted)
	drawTextRight(dst, cx+cw-28, cy+ch-20, "[ENTER] Continue / Finish", 13, true, ColCyan)
}

func (ws *WizardState) ApplyAndFinish() error {
	_ = os.MkdirAll("/etc/portix", 0755)
	if h := strings.TrimSpace(ws.Hostname); h != "" {
		_ = os.WriteFile("/etc/hostname", []byte(h+"\n"), 0644)
		_ = exec.Command("hostname", h).Run()
	}
	SetLidPolicy(ws.LidPolicy)
	if ws.Timezone == "Asia/Kolkata" {
		_ = os.Remove("/etc/localtime")
		_ = os.Symlink("/usr/share/zoneinfo/Asia/Kolkata", "/etc/localtime")
	}
	return os.WriteFile(setupDoneFile, []byte("done\n"), 0644)
}

// RunSetupWizard executes the interactive setup loop and transitions cleanly to HUD.
func RunSetupWizard(fb *Framebuffer, in *InputManager) {
	ws := NewWizardState()
	snap := CollectSnapshot()
	for {
		RenderWizard(fb, ws, snap)
		fb.Present()
		ev := <-in.Events
		if ev.Kind != "key" {
			continue
		}
		switch ev.Key {
		case "esc":
			if ws.Step > 0 {
				ws.Step--
			}
		case "enter":
			if ws.Step < 3 {
				ws.Step++
			} else {
				_ = ws.ApplyAndFinish()
				return
			}
		case "up":
			if ws.Step == 2 {
				ws.LidPolicy = "server"
			}
		case "down":
			if ws.Step == 2 {
				if ws.LidPolicy == "server" {
					ws.LidPolicy = "ignore"
				} else {
					ws.LidPolicy = "suspend"
				}
			}
		case "t":
			if ws.Step == 1 {
				if ws.Timezone == "UTC" {
					ws.Timezone = "Asia/Kolkata"
				} else {
					ws.Timezone = "UTC"
				}
			}
		case "backspace":
			if ws.Step == 1 && len(ws.Hostname) > 0 {
				ws.Hostname = ws.Hostname[:len(ws.Hostname)-1]
			}
		default:
			if ws.Step == 1 && len(ev.Key) == 1 && len(ws.Hostname) < 32 {
				ch := ev.Key[0]
				if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' {
					ws.Hostname += ev.Key
				}
			}
		}
	}
}
