# PortixOS for Samsung Galaxy J5 Prime (`SM-G570F` / `on5xelte`)

[![Release](https://img.shields.io/github/v/release/hashir-one/portix-os?style=flat-square)](https://github.com/hashir-one/portix-os/releases)
[![Kernel](https://img.shields.io/badge/kernel-3.18.140%2B_arm64-38bdf8?style=flat-square)](#architecture)
[![OS](https://img.shields.io/badge/rootfs-Alpine_Linux_aarch64-10b981?style=flat-square)](#architecture)
[![Panel Branch](https://img.shields.io/badge/panel-panel_branch-0ea5e9?style=flat-square)](https://github.com/hashir-one/portix-os/tree/panel)

Turn a spare or display-cracked **Samsung Galaxy J5 Prime (`SM-G570F`, Exynos 7570)** into a silent, low-power, 24/7 **headless Alpine Linux (`aarch64`) hosting server** with a native touchscreen framebuffer HUD, smart Li-ion battery care, Cloudflare Tunnels, Docker, Nginx + PHP 8.3 (Laravel/WordPress ready), MariaDB, and an aaPanel-style web control panel — **zero Android framework overhead**.

> **Want to install it right now?** Follow the full step-by-step guide in **[INSTALL.md](INSTALL.md)** and grab the TWRP-flashable ZIP from **[Releases](https://github.com/hashir-one/portix-os/releases)**.

---

## Repository Branches

| Branch | Contents |
|---|---|
| **`mobile`** *(this branch)* | **PortixOS Mobile (`SM-G570F` / `on5xelte`)** — framebuffer HUD (`portixos-ui`), OpenRC init/shutdown/power/battery/backup/firewall scripts, kernel config fragment, and TWRP release build pipeline |
| **[`panel`](https://github.com/hashir-one/portix-os/tree/panel)** | **Portix Control Panel** — Go backend + Obsidian Glass web UI used on PortixOS |
| **[`main`](https://github.com/hashir-one/portix-os/tree/main)** | Platform index & overview (future `pc` OS branch will be added here) |

*(Looking for the non-root Android app? See **[`hashir-one/portix-mobile`](https://github.com/hashir-one/portix-mobile)**.)*

---

## Features

### On-Device OS & Hardware (`main`)
- **First-Time Setup Wizard & Boot Animations (`portixos-ui`):** Pure-Go `720×1280` `/dev/fb0` UI (`RGBA`) with animated boot, shutdown, reboot, and recovery splashes, Wi-Fi setup right on the phone screen, and 1.6s Power-button long-press menu.
- **Gateway Obsidian Pro HUD:** Smooth cached rendering (`~5%` awake CPU, `0%` sleeping), live CPU/RAM/ZRAM/Storage gauges, live **CPU & LPDDR3 MIF bus clocks**, power-mode pill, services control sheet, safe disk cleanup, and bounded color-coded log viewer.
- **Adaptive Power & Thermal Daemon (`portixos-powerd`):** 5-state hysteresis (`ECO` / `BALANCED` / `TURBO` / `THROTTLE` / `CRITICAL`) driven by real `/proc/stat` CPU% + battery/SoC sensors. Includes **safe `1690 MHz` Stage 1 CPU overclock** gated behind `/etc/portix/.oc-enabled` (boots safely at `1378`/`1586 MHz`!).
- **Smart Battery Care (24/7 Safe):** Reversible charge-pause using Samsung `sec_battery` `batt_slate_mode` (never one-way `store_mode`) with `Smart Auto`, `Server (Cap)`, and `Pocket (100%)` modes configurable right from the touchscreen.
- **Cold USB Touch Fix (`lpcharge` Bypass):** Kernel patch keeps `sec_touchscreen` (`event7`) and `sec_touchkey` (`event2`) active even when booting cold on USB (`androidboot.mode=charger`).
- **Lifecycle & Networking:** Early-boot hardware init (`portixos-early`), auto-initialized MariaDB & random phpMyAdmin secret on first boot, `chronyd` NTP sync, graceful ordered shutdown (`portixos-shutdown`), 1 GiB LZ4/LZO `zram0`, `noop` eMMC scheduler, USB-Ethernet RNDIS rescue (`172.16.42.1/24` + DHCP), `PORTIX_INPUT` default-DROP firewall (`iptables-legacy`, preserves Docker chains), `fail2ban`, and `crond` nightly backups.

### Web Control Panel ([`panel`](https://github.com/hashir-one/portix-os/tree/panel) branch)
- **Websites:** Zone-locked Cloudflare subdomain picker with live DNS conflict checking, presets (`Default PHP`, **`Laravel (/public)`**, `WordPress`, `Static / SPA`, `Reverse Proxy`, `Redirect 301/302`), **per-site PHP version switcher**, **per-site Web Terminal** (scoped `php` + `composer` shims + 1-tap Artisan bar), raw Nginx config editor with mandatory `nginx -t` + auto-rollback, and per-site error log links.
- **Mobile-First UI & App Store:** Responsive bottom-dock app shell, **Obsidian Dark / Porcelain Light / System Auto**, **5 WCAG-tuned accents** (Gold default), and built-in **Alpine App Store (`/store`)** (PHP `8.2`/`8.3`/`8.4`, extensions, Redis, PostgreSQL, Node.js, etc.).
- **Resilient Cloudflare Tunnels:** Supervised via OpenRC `supervise-daemon` (`QUIC` primary with automatic `HTTP/2` fallback), offline DNS backoff wrapper, non-destructive watchdog (never auto-deletes tunnels), atomic config/credential writes, cached API status, and manual Stop pause markers.
- **Operations & Security:** **Cron Jobs** UI, **Backups & Restore** Center, **Firewall & `fail2ban`** UI, **SSH over Cloudflare Tunnel** manager (with key-only lockout guard), unified **Logs Center**, **Junk Cleaner**, **Web Terminal**, and **File Manager** with streaming uploads & pure-Go **Zip / Unzip** (`50,000` entries / `1 GB`, auto `www-data` ownership).

---

## Verified Live Metrics (`SM-G570F` / `on5xelte` rev04)

| Metric | Measured Result |
|---|---|
| RAM Available (full 10-service stack) | **`~1,386 MB` / `1.8 GB`** |
| Awake HUD CPU (`portixos-ui`) | **`~5%`** (`85%` system idle; `0%` sleeping) |
| Graceful Stop / Reboot | **`~14 s`** clean ordered stop |
| `1690 MHz` Stage 1 OC Voltage (`BUCK1`) | **`1037.5 mV`** (`+56 mV` vs `1586 MHz`; `262.5 mV` under `1300 mV` ceiling) |
| 90s 4-Core Thermal Soak (`1690 MHz`) | **106/106 locked**, peak SoC **`65.0°C`**, bat `34.5→34.7°C`, **0 errors** |
| Pure-CPU ABAB Benchmark (`1586 → 1690 MHz`) | `8.300 s → 7.780 s` (**`+6.68%` speedup**, matches `+6.56%` clock) |

---

## Architecture

```mermaid
flowchart TB
    BOOT["BOOT (mmcblk0p10)<br/>Kernel 3.18.140+ arm64 + dt.img<br/>lpcharge touch fix • 1690 MHz DVFS"]
    INIT["BusyBox Initramfs<br/>Zero-wipe bind-mount /data/portixos<br/>or dedicated partition • /efs ro"]
    EARLY["portixos-early (boot)<br/>cgroups • zram0 • RNDIS 172.16.42.1<br/>Wi-Fi • /var/run/php • portixos-ui"]
    STACK["OpenRC Default Stack (10/10)<br/>portix (:8443) • panel & apps tunnels<br/>nginx • php-fpm83 • mariadb • docker<br/>sshd • fail2ban • portixos-powerd"]
    CF["Cloudflare Edge<br/>HTTPS Panel • Sites • phpMyAdmin • SSH"]

    BOOT --> INIT --> EARLY --> STACK --> CF
```

- **Kernel:** `scverhagen/android_kernel_samsung_exynos7570` (`3.18.140+`, `ARCH=arm64`, AOSP GCC 4.9) + `configs/portixos_on5xelte.fragment`.
- **Rootfs:** Alpine Linux `aarch64` with OpenRC + `systemctl`/`journalctl` shims.
- **Partitions:** `BOOT` = `/dev/mmcblk0p10`, `RECOVERY` (TWRP) = `/dev/mmcblk0p11`, `USERDATA` (`/data/portixos`) = `/dev/mmcblk0p24`, `EFS` (read-only MAC calibration) = `/dev/mmcblk0p3`.

---

## Default Access & Safety

| Service | Default |
|---|---|
| SSH (USB RNDIS or LAN) | `root@172.16.42.1` — password **`portixos`** *(change immediately!)* |
| Web Panel (USB / LAN) | `http://172.16.42.1:8443` or `http://<wifi-ip>:8443` |
| Rescue Telnet (only if rootfs missing) | `172.16.42.1:23` |
| Optional `1690 MHz` OC Toggle | `touch /etc/portix/.oc-enabled` (or `rm -f` to stay at `1586 MHz`) |

---

## Build From Source (WSL2 Ubuntu)

```bash
# 0. Cross-compile Portix panel from the `panel` branch
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
  -o /mnt/d/PROJECS/portix-os/portix-mobile-os/samsung/on5xelte-sm-g570f/out/portix ./cmd/server

# 1. Cross-compile framebuffer HUD
cd portixos-ui
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
  -o ../out/portixos-ui .

# 2. Build kernel, DTBs, Alpine rootfs, boot image, and TWRP release ZIP
bash scripts/01-setup-and-clone.sh
bash scripts/02-build-kernel.sh
bash scripts/03-build-alpine-rootfs.sh
bash scripts/04-pack-bootimg.sh
bash scripts/06-pack-twrp-zip.sh
```

Release outputs land in `out/release/`:
- `portix-os-v1.0.3-on5xelte-twrp.zip` — Complete sanitized TWRP flashable package (branded for Muhammed Hashir M / `hashir.one`; mobile UI, App Store, per-site PHP terminal, hardened supervised tunnels, fixed USB RNDIS MAC, PHP 8.3, MariaDB, phpMyAdmin, Docker, fail2ban, crond, chronyd, UTC default, zero personal MACs/keys/DBs/proprietary Wi-Fi blobs)
- `portix-os-boot-oc1690.img` — Boot image with `lpcharge` touch bypass + `1690 MHz` DVFS unlocked + fixed USB RNDIS rescue initramfs
- `portix-os-boot-stock1586.img` — Stock `1586 MHz` fallback boot image + fixed USB RNDIS rescue initramfs
- `portix-flasher-windows-amd64.exe` / `portix-flasher-linux-amd64` — Guided single-binary flasher & updater wizard (`flasher/`)
- `SHA256SUMS.txt` — Verification checksums

---

## Author & Credits

Built by **Muhammed Hashir M (Hashir)** — *Cloud, AI & Systems Engineer, Kerala, India*

- Website: **[hashir.one](https://hashir.one)**
- Email: **[hi@hashir.one](mailto:hi@hashir.one)**
- GitHub: **[@hashir-one](https://github.com/hashir-one)**
- LinkedIn: **[in/hashir-one](https://www.linkedin.com/in/hashir-one)**
- Instagram: **[@hashir.one](https://instagram.com/hashir.one)**

---

## Disclaimer

Flashing custom kernels/boot images carries risk of data loss or soft-brick if performed on the wrong model. **Only flash on Samsung Galaxy J5 Prime (`SM-G570F` / `on5xelte`)**, always keep a backup of `EFS`, `BOOT`, and `RECOVERY`, and inspect the battery before 24/7 plugged-in operation.
