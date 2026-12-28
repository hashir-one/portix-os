package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"image/color"
	"os/exec"
	"strings"
)

// InstallerState drives the graphical /dev/fb0 OS Installer GUI (Mode 1 Live ISO).
type InstallerState struct {
	Step      int // 0=Select Disk & Scheme, 1=Confirm Wipe, 2=Installing, 3=Done/Error
	Disks     []DiskItem
	Selected  int
	Scheme    string // "mbr" (default for Toshiba A505 Legacy BIOS + UEFI) | "gpt"
	Hostname  string
	LidPolicy string
	Pct       int
	Stage     string
	ErrMsg    string
}

func NewInstallerState(disks []DiskItem) *InstallerState {
	sel := 0
	for i, d := range disks {
		if !d.IsBoot {
			sel = i
			break
		}
	}
	return &InstallerState{
		Disks:     disks,
		Selected:  sel,
		Scheme:    "mbr",
		Hostname:  "portix-a505",
		LidPolicy: "server",
		Stage:     "Ready to install",
	}
}

// RenderInstaller draws the widescreen graphical disk installer.
func RenderInstaller(fb *Framebuffer, st *InstallerState) {
	dst := fb.Canvas
	w, h := fb.Width, fb.Height
	fillRect(dst, 0, 0, w, h, ColBg)

	// Header
	fillRect(dst, 0, 0, w, 58, ColSidebar)
	fillRect(dst, 0, 57, w, 1, ColBorder)
	drawPortixLogo(dst, 24, 13, 32)
	drawText(dst, 68, 34, "Install PortixOS PC to Disk", 18, true, ColText)
	drawPill(dst, w-210, 14, "Mode 1 • Live Installer", 12, ColGoldSoft, ColGold, ColGold)

	// Stepper bar
	labels := []string{"1. Disk & Boot", "2. Confirm Erase", "3. Installing", "4. Done"}
	sx := 32
	for i, lb := range labels {
		bg, fg, brd := ColCard, ColMuted, ColBorder
		if i == st.Step {
			bg, fg, brd = ColGoldSoft, ColGold, ColGold
		} else if i < st.Step {
			bg, fg, brd = ColEmeraldBg, ColEmerald, ColEmerald
		}
		sx += drawPill(dst, sx, 76, lb, 12, bg, fg, brd) + 12
	}

	cw := w - 64
	cy := 126
	ch := h - 188
	drawCard(dst, 32, cy, cw, ch, 14, ColCard, ColBorder)

	switch st.Step {
	case 0:
		drawText(dst, 56, cy+34, "Select Target Drive  (Boot USB is permanently locked)", 16, true, ColText)
		dy := cy + 54
		for i, d := range st.Disks {
			bg, brd := ColContent, ColBorder
			if d.IsBoot {
				bg, brd = ColBg, ColBorder
			} else if i == st.Selected {
				bg, brd = ColGoldSoft, ColGold
			}
			drawCard(dst, 56, dy, cw-48, 56, 10, bg, brd)
			szG := float64(d.SizeBytes) / float64(1<<30)
			title := fmt.Sprintf("%s  —  %s  (%.1f GB  %s)", d.Path, d.Model, szG, strings.ToUpper(d.Tran))
			col := ColText
			if d.IsBoot {
				col = ColDim
			}
			drawText(dst, 76, dy+34, title, 14, !d.IsBoot && i == st.Selected, col)
			if d.IsBoot {
				drawPill(dst, 32+cw-200, dy+15, "LOCKED • BOOT MEDIA", 11, ColRoseBg, ColRose, ColRose)
			} else if i == st.Selected {
				drawPill(dst, 32+cw-140, dy+15, "SELECTED", 11, ColEmeraldBg, ColEmerald, ColEmerald)
			}
			dy += 66
		}
		// Scheme bar
		sy := cy + ch - 110
		drawText(dst, 56, sy, "Firmware / Partition Table  [press M to toggle MBR/GPT]:", 13, false, ColMuted)
		schemeLbl := "MBR — Legacy BIOS + UEFI (Recommended for Toshiba A505!)"
		if st.Scheme == "gpt" {
			schemeLbl = "GPT — Modern UEFI Only"
		}
		drawPill(dst, 56, sy+12, schemeLbl, 12, ColGoldSoft, ColGold, ColGold)

		// Layout bar
		by := sy + 54
		fillRoundRect(dst, 56, by, (cw-48)/5, 28, 6, colorWithAlpha(ColCyan, 70))
		drawTextCenter(dst, 56+(cw-48)/10, by+18, "BOOT 512M", 12, true, ColText)
		fillRoundRect(dst, 56+(cw-48)/5+4, by, ((cw-48)*4)/5-4, 28, 6, colorWithAlpha(ColEmerald, 60))
		drawTextCenter(dst, 56+(cw-48)*3/5, by+18, "PORTIX_ROOT (ext4 • Full Disk)", 12, true, ColText)
	case 1:
		sel := st.Disks[st.Selected]
		drawCard(dst, 56, cy+34, cw-48, 120, 12, ColRoseBg, ColRose)
		drawText(dst, 78, cy+72, "WARNING: Every partition on the selected drive will be erased!", 16, true, ColRose)
		drawText(dst, 78, cy+104, fmt.Sprintf("Target: %s — %s (%.1f GB)   •   Scheme: %s   •   Hostname: %s", sel.Path, sel.Model, float64(sel.SizeBytes)/(1<<30), strings.ToUpper(st.Scheme), st.Hostname), 13, false, ColText)
		drawText(dst, 78, cy+132, "Lid-Close Protection: Server Mode (ignore suspend + LCD backlight OFF)", 13, false, ColEmerald)
		drawText(dst, 56, cy+202, "Press [ENTER] to start installation, or [ESC] to go back safely.", 14, true, ColGold)
	case 2:
		drawText(dst, 56, cy+52, "Installing PortixOS PC...", 20, true, ColText)
		drawText(dst, 56, cy+84, st.Stage, 14, false, ColMuted)
		drawProgressBar(dst, 56, cy+118, cw-48, 16, float64(st.Pct)/100.0, ColGold)
		drawTextRight(dst, 32+cw-24, cy+158, fmt.Sprintf("%d%%", st.Pct), 16, true, ColGold)
	case 3:
		if st.ErrMsg != "" {
			drawText(dst, 56, cy+64, "Installation Failed", 20, true, ColRose)
			drawText(dst, 56, cy+98, st.ErrMsg, 14, false, ColText)
		} else {
			drawText(dst, 56, cy+64, "Installation Complete!", 22, true, ColEmerald)
			drawText(dst, 56, cy+98, "GRUB dual bootloader (BIOS i386-pc + UEFI BOOTX64.EFI) installed cleanly.", 14, false, ColText)
			drawText(dst, 56, cy+130, "Remove the USB pendrive and press [ENTER] to reboot.", 14, true, ColGold)
		}
	}

	// Footer
	fillRect(dst, 0, h-46, w, 46, ColSidebar)
	fillRect(dst, 0, h-46, w, 1, ColBorder)
	drawText(dst, 32, h-18, "Arrows: Select Disk   •   M: MBR/GPT   •   ESC: Back   •   ENTER: Next", 12, false, ColMuted)
	drawTextRight(dst, w-32, h-18, "Muhammed Hashir M • hashir.one", 12, false, ColDim)
}

func colorWithAlpha(c color.RGBA, a uint8) color.RGBA {
	c.A = a
	return c
}

// RunInstaller launches the live GUI installer loop and streams portix-install JSON progress.
func RunInstaller(fb *Framebuffer, in *InputManager) {
	st := NewInstallerState(ListBlockDisks())
	for {
		RenderInstaller(fb, st)
		fb.Present()
		ev := <-in.Events
		if ev.Kind != "key" {
			continue
		}
		switch ev.Key {
		case "up":
			if st.Step == 0 && len(st.Disks) > 0 {
				for i := st.Selected - 1; i >= 0; i-- {
					if !st.Disks[i].IsBoot {
						st.Selected = i
						break
					}
				}
			}
		case "down":
			if st.Step == 0 && len(st.Disks) > 0 {
				for i := st.Selected + 1; i < len(st.Disks); i++ {
					if !st.Disks[i].IsBoot {
						st.Selected = i
						break
					}
				}
			}
		case "m":
			if st.Step == 0 {
				if st.Scheme == "mbr" {
					st.Scheme = "gpt"
				} else {
					st.Scheme = "mbr"
				}
			}
		case "esc":
			if st.Step == 1 {
				st.Step = 0
			}
		case "enter":
			if st.Step == 0 && len(st.Disks) > 0 && !st.Disks[st.Selected].IsBoot {
				st.Step = 1
			} else if st.Step == 1 {
				st.Step = 2
				runInstallBackend(fb, st)
			} else if st.Step == 3 {
				if st.ErrMsg == "" {
					_ = exec.Command("reboot").Run()
				}
				return
			}
		}
	}
}

func runInstallBackend(fb *Framebuffer, st *InstallerState) {
	sel := st.Disks[st.Selected]
	cmd := exec.Command("/usr/local/bin/portix-install",
		"--disk", sel.Path,
		"--scheme", st.Scheme,
		"--hostname", st.Hostname,
		"--lid", st.LidPolicy,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		st.ErrMsg = err.Error()
		st.Step = 3
		return
	}
	if err := cmd.Start(); err != nil {
		st.ErrMsg = err.Error()
		st.Step = 3
		return
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		var p struct {
			Pct   int    `json:"pct"`
			Stage string `json:"stage"`
			Error string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &p) == nil {
			st.Pct = p.Pct
			st.Stage = p.Stage
			if p.Error != "" {
				st.ErrMsg = p.Error
			}
			RenderInstaller(fb, st)
			fb.Present()
		}
	}
	if err := cmd.Wait(); err != nil && st.ErrMsg == "" {
		st.ErrMsg = err.Error()
	}
	st.Step = 3
}
