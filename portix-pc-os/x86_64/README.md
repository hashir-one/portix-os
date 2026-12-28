# PortixOS PC (`x86_64`)

Built by **Muhammed Hashir M (Hashir)** — [hashir.one](https://hashir.one)

Lightweight, full-stack server OS based on **Alpine Linux `3.21` LTS (`x86_64`, `GOAMD64=v1`)** with a **native pure-Go `/dev/fb0` GUI (`portixos-pc-ui`)** — tested first in **VMware Workstation** (BIOS/MBR + UEFI) and tuned for old laptops like the **Toshiba Satellite A505** (`Core 2 Duo`, `4 GB` RAM, `Intel GMA 4500MHD i915`, `Intel 5100AGN`/`Realtek RTL8191SE`, `r8169`, **Legacy BIOS/MBR only**) as well as modern UEFI servers.

## Included in `v0.1.0`
- **Dual Boot Artifacts (Portix Studio v1.0.0 compatible):**
  - **Mode 1 — Installer ISO (`portix-os-pc-x86_64-0.1.0.iso`):** Hybrid `isohybrid` BIOS + UEFI ISO booting straight into the graphical `/dev/fb0` disk installer (`portixos-pc-ui --mode=installer`).
  - **Mode 2 — Portable Persistent USB (`portix-os-pc-x86_64-portable-0.1.0.img.xz`):** MBR (`0x80` active, LBA `2048`), `P1 BOOT` (FAT32, 512 MB, GRUB `i386-pc` + `BOOTX64.EFI` + `portix-seed.env`), `P2 PORTIX_DATA` (`ext4`, auto-expands to full pendrive on first boot!).
- **Native Graphical UI (`portixos-pc-ui`, ~15 MB RAM, zero X11):** Boot/Exit splash, First-Time Setup Wizard, Graphical Disk Installer, and Widescreen Server HUD (QR code for Web Panel, Services, Network, Storage/SMART, Color-coded Logs, Power & Lid).
- **Laptop Lid-Close Protection:** `acpid` ignores suspend when the lid shuts, turns LCD backlight to `0%` (blanks `/dev/fb0`), pauses HUD redraws (`0%` CPU), and restores on lid open.
- **Full PortixOS Stack (`amd64`):** Portix Control Panel (`:8443`), Nginx, PHP 8.3 (+ Composer/Laravel), MariaDB + phpMyAdmin, **native `overlay2` Docker + Compose**, supervised Cloudflare Tunnels (`QUIC` → `HTTP/2` fallback), `avahi` (`http://portix.local:8443`), multi-NIC `PORTIX_INPUT` default-DROP firewall, `fail2ban`, `chronyd`, `zram`, `logrotate`, `lm-sensors`, and `smartctl`.

## Test in VMware Workstation (Before Flashing Real Hardware)

```powershell
# Mode 2 Portable Persistent USB (BIOS/MBR — mirrors Toshiba A505)
powershell -ExecutionPolicy Bypass -File .\scripts\test-vmware.ps1 -Mode portable -Firmware bios

# Mode 1 Graphical Installer ISO (BIOS/MBR or UEFI)
powershell -ExecutionPolicy Bypass -File .\scripts\test-vmware.ps1 -Mode installer -Firmware bios
powershell -ExecutionPolicy Bypass -File .\scripts\test-vmware.ps1 -Mode installer -Firmware uefi
```

## Build (GitHub Actions or WSL2 Ubuntu)
- **Recommended (Cloud, zero local RAM load):** Run workflow **Build PortixOS PC (x86_64)** on GitHub Actions.
- **Local WSL2 Ubuntu (requires ≥ 2 GB free host RAM):**
  ```bash
  bash scripts/01-build-rootfs.sh
  bash scripts/02-build-iso.sh
  bash scripts/03-build-portable-img.sh
  ```
