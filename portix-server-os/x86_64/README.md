# PortixOS Server (`x86_64`)

All-in-one **Hosting Server + Home Firewall / Switch / Bandwidth Controller OS** built by **Muhammed Hashir M (Hashir)** — [hashir.one](https://hashir.one).

## Stack
- **Base OS:** Debian 12 (`bookworm`, `systemd`, `glibc`, `apt`, zero Snap bloat) targeting `x86-64-v1` (Legacy BIOS/MBR + UEFI — runs on Toshiba Satellite A505 Core 2 Duo through modern UEFI servers).
- **Network & Firewall Engine:** `portixosd` (Go + SQLite WAL) driving atomic `nftables` (`table inet portix_netos`, isolated from Docker), `tc` HTB + `fq_codel` + `ifb0` bidirectional shaping, persistent daily/monthly per-device data quotas, `dnsmasq` DHCP/DNS/adblock, `802.1Q` VLANs, and native `NetworkManager` multi-Wi-Fi priority failover.
- **Gateway Modes (top-bar selector):** `Host Only`, `Single-NIC GW` (stock 1-port server), and `Dual-NIC GW` (WAN + LAN inline router).
- **Desktop & Remote UI:** `Xorg` (`SWcursor=true`, `xserver-xorg-legacy` Safe VGA support, `DMZ-White` cursor, `libinput` touchpad tap-to-click) + `openbox` + **native GTK3/Cairo `portix-console`** (zero Chromium/browser engine, ~15–25 MB RAM, built-in `ABC`/`SYM`/`123` On-Screen Keyboard & native 6-step Disk Installer). The full **Swiss Precision Graphite** React/TypeScript web panel runs on `:8443` for phone/PC browsers.
- **Security Defaults:** Root password is locked by default until configured in the Graphical Installer or `portix-seed.env` (which also enables SSH password login). `cloudflared` runs unprivileged as `portix-cf`.
- **Hosting Stack:** Docker, Nginx, PHP 8.2-FPM (+ Laravel extensions & Composer), MariaDB, Fail2ban, Avahi (`portix.local`), Chrony NTP, ZRAM, and laptop lid-close protection.

## Layout
- `configs/` — Debian 12 package manifest, ACPI lid hook, RTL8191SE stability config
- `scripts/` — `01-build-rootfs.sh`, `02-build-iso.sh`, `03-build-portable-img.sh`, `portix-install.sh`, `portix-kiosk.sh`, `portix-early.sh`, `portix-boot-step.sh`, `portix-tunnel-run.sh`, `portix-lid.sh`
- `console/` — Pure native GTK3/Cairo appliance console (`portix_console.py`) + unit tests (`test_portix_console.py`)
- `plymouth/` — Smooth 50 Hz Concept G + F `Kestrel` Plymouth theme generator & assets
- `serverd/` — Unified pure-Go daemon (`portixosd`) with REST + `1 Hz` WebSocket API & embedded UI
- `ui/` — Unified React + TypeScript + Tailwind v3 + SVG telemetry frontend & Graphical OS Installer
