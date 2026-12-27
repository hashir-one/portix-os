# PortixOS

[![Release](https://img.shields.io/github/v/release/hashir-one/portix-os?style=flat-square)](https://github.com/hashir-one/portix-os/releases)
[![Mobile OS](https://img.shields.io/badge/branch-mobile_(SM--G570F)-38bdf8?style=flat-square)](https://github.com/hashir-one/portix-os/tree/mobile)
[![Panel](https://img.shields.io/badge/branch-panel-10b981?style=flat-square)](https://github.com/hashir-one/portix-os/tree/panel)
[![PC OS](https://img.shields.io/badge/branch-pc_(planned)-64748b?style=flat-square)](#branches)

**PortixOS** is a lightweight, self-hosted server operating system built on **Alpine Linux** + OpenRC + Cloudflare Tunnels + the **Portix Control Panel** — organized **one branch per hardware platform**.

> **Looking for the non-root Android app?** Visit **[`hashir-one/portix-mobile`](https://github.com/hashir-one/portix-mobile)**.

---

## Branches

| Branch | Platform | Status | Highlights |
|---|---|---|---|
| **[`mobile`](https://github.com/hashir-one/portix-os/tree/mobile)** | **Samsung Galaxy J5 Prime (`SM-G570F` / `on5xelte`, ARM64)** | **Active (`v1.0.2`)** | Headless Alpine Linux `aarch64`, `720×1280` touchscreen framebuffer HUD (`portixos-ui`), Smart Battery Care (`batt_slate_mode`), `lpcharge` touch bypass, opt-in `1690 MHz` OC, Nginx/PHP 8.3/MariaDB/Docker, TWRP flashable ZIP |
| **[`panel`](https://github.com/hashir-one/portix-os/tree/panel)** | **Portix Web Control Panel (Go)** | **Active** | Obsidian Glass panel (Websites w/ Laravel/WP/SPA/Proxy/Redirect presets, DB SQL import/export, OpenRC Supervisor, Firewall, Cron, Backups, Logs, File Manager w/ Zip/Unzip, SSH Tunnel Manager) |
| **`pc`** | **x86_64 PC / Mini-PC / Laptop** | Planned | Headless Alpine/Linux server OS ISO for desktop/mini-PC hosts |

---

## Quick Start — Mobile (`SM-G570F` / `on5xelte`)

1. Download **`portix-os-v1.0.2-on5xelte-twrp.zip`** from **[Releases](https://github.com/hashir-one/portix-os/releases/tag/v1.0.2)**.
2. Follow the full step-by-step flashing guide in **[`mobile/INSTALL.md`](https://github.com/hashir-one/portix-os/blob/mobile/INSTALL.md)**.
3. Inspect the OS source, HUD, scripts, and build pipeline on the **[`mobile` branch](https://github.com/hashir-one/portix-os/tree/mobile)**.

---

## Repository Separation

- **`hashir-one/portix-mobile`** — Non-root Android app (`APK` + embedded QEMU Docker VM).
- **`hashir-one/portix-os`** — Bare-metal / flashed **PortixOS** builds, organized by branch (`mobile`, future `pc`, and shared `panel`).
