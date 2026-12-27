# Portix Mobile

**Turn an unrooted ARM64 Android phone into a 24/7 self-hosted server, Docker PaaS, Cloudflare Tunnel host, and remote ADB test lab.**

Portix Mobile is the Android-first companion & fork of [Portix](https://github.com/Muhammedhashirm009/portix). It packages a pure-Go control panel (`libportix.so`), Android-native Cloudflare Tunnel binaries (`libcloudflared.so`), a 24/7 foreground service supervisor, and an embedded QEMU + Alpine Linux Docker Engine VM (`dockerd 29`, `containerd`, `runc`, `buildkit`) inside a standalone Android APK — **no root, no unlocked bootloader, and no public IP required.**

---

## Architecture

```mermaid
flowchart LR
    U[Browser / Client] -->|HTTPS| CF[Cloudflare Edge]
    CF -->|Panel Tunnel #1| P["libcloudflared.so<br/>(panel)"]
    CF -->|Apps Tunnel #2| A["libcloudflared.so<br/>(apps)"]
    P --> G["libportix.so<br/>Go + Gin (:8443)"]
    A --> S["Static / SPA Sites<br/>& Docker Apps"]
    G --> DB["SQLite (WAL)<br/>Pure Go"]
    G --> FM["File Manager &<br/>Web Terminal"]
    G --> ADB["Native Go ADB Client<br/>(TCP 5555)"]
    G --> Q["libqemu-system-aarch64.so<br/>QEMU TCG (ARM64)"]
    Q --> VM["Alpine Linux 3.25.1<br/>Docker Engine + BuildKit<br/>(tcp://127.0.0.1:2375)"]
    S --> VM
```

- **Zero CGO Go server:** Cross-compiled with `GOOS=android GOARCH=arm64 CGO_ENABLED=0` using pure-Go `modernc.org/sqlite`, avoiding Bionic/linker incompatibilities.
- **Standalone Android host:** Runs inside a `specialUse` Foreground Service with WakeLock, WiFiLock, `BootReceiver`, 15-minute `WorkManager` watchdog, and thermal guard (pauses Docker VM / server under high battery temperature).
- **Embedded Docker VM (no root):** Runs `qemu-system-aarch64` (Termux Bionic `.so` closure) booting Alpine Linux `3.25.1` (`linux-virt`) with an 8 GiB sparse raw `ext4` data disk (`docker-data.img`) and `overlay2`.
- **Two-tunnel networking:** Keeps the control panel and hosted apps on separate Cloudflare Tunnels, supervised by a 3-level auto-recovery watchdog.

---

## Features

| Area | What's Included |
| --- | --- |
| **Obsidian Glass Web UI** | Sleek dark frosted-glass dashboard (offline-first CSS/JS, responsive mobile drawer, keyboard focus states, XSS-safe DOM handling) |
| **24/7 Keep-Alive** | Foreground service (`stopWithTask="false"`), WakeLock, WiFiLock, auto-start on boot & APK upgrade, `WorkManager` watchdog, thermal protection |
| **Docker Engine on Android** | Embedded QEMU ARM64 + Alpine `3.25.1` VM with `dockerd`, `containerd`, `runc`, `buildkit`, live boot log tail, QMP port forwarding, configurable RAM & vCPUs |
| **PaaS App Deploys** | Heroku/Koyeb-style deploy flow (`/docker/deploy`, `/docker/apps/:name`): pure-Go GitHub tarball fetcher, `.env` importer, auto `TARGETARCH=arm64` build arg injection, deploy history in SQLite, safe-swap rollback |
| **Cloudflare Tunnels** | Dual-tunnel architecture (Panel & Apps) with Cloudflare API zone/DNS automation, ingress rules, health endpoint, and 3-level watchdog (`restart` -> `config regen` -> `API repair`) |
| **Quick Setup + Gmail Link** | Temporary Cloudflare quick tunnel with optional one-time setup token, plus a zero-dependency SMTPS (`smtp.gmail.com:465`) helper using a Google App Password |
| **Static / SPA Websites** | Pure-Go HTTP servers for static sites and SPAs with automatic port allocation and Apps Tunnel routing |
| **SQLite DB Manager** | Create/drop databases, inspect tables, and run queries directly from the browser (MySQL/MariaDB routes gracefully report SQLite-only mode on Android) |
| **Android Lab** | Live battery/thermal/keep-alive status, tunnel log viewer, and a **pure-Go native ADB TCP client** (RSA-2048 handshake, `shell:`, `exec:screencap -p`, `sync:` APK push — no bundled `adb` binary needed) |
| **Android-Native Telemetry** | `TelemetryBridge.kt` reads OS label (HarmonyOS, MIUI, One UI, ColorOS), SoC hardware, `cpufreq` clock %, `StatFs` disk, `TrafficStats` network I/O, RAM/Swap, and battery temp without requiring root or `/proc/stat` |
| **File Manager & Terminal** | Browse, search, edit, upload/download files rooted at the app data dir, plus an xterm.js WebSocket terminal |

---

## Quick Start (Prebuilt Release)

Grab the latest binaries from the [**`v1.0.0` Release**](https://github.com/hashir-one/portix-mobile/releases/tag/v1.0.0):

- `app-debug.apk` — Standalone ARM64 Android APK (`minSdk 26`, `targetSdk 34`, includes `libportix.so`, `libcloudflared.so`, and the Termux Bionic QEMU `.so` runtime)
- `vmlinuz-virt`, `initramfs-docker.cpio.gz`, `alpine-rootfs.sqfs`, `manifest.json` — Alpine Linux `3.25.1` (`7.3.9-0-virt`, `aarch64`) Docker VM bundle (~111 MB)

### 1. Install the APK

```powershell
adb install -r -g app-debug.apk
```

Open **Portix Server** on the phone, grant battery optimization exemption, and start the server. Use the on-device WebView or the temporary quick-tunnel setup URL to create your admin account.

> **HarmonyOS / EMUI / MIUI tip:** Disable automatic battery management for **Portix Server** (e.g. *Settings -> Battery -> App launch -> Manage manually -> enable Auto-launch, Secondary launch, Run in background*) so the OS does not kill the server overnight.

### 2. Push the Docker VM Bundle

You can verify checksums against `manifest.json`, then copy the 4 files into the app's private data directory:

```powershell
$adb = "adb"
$dir = ".\docker-vm"
& $adb shell "run-as com.portix.server mkdir -p files/portix/docker-vm"
foreach ($f in @("vmlinuz-virt", "initramfs-docker.cpio.gz", "alpine-rootfs.sqfs", "manifest.json")) {
    & $adb push "$dir\$f" "/data/local/tmp/$f"
    & $adb shell "run-as com.portix.server cp /data/local/tmp/$f files/portix/docker-vm/$f && rm -f /data/local/tmp/$f"
}
```

### 3. (Optional) Enable On-Device ADB Test Lab

Once over USB, enable loopback/LAN ADB TCP:

```bash
adb tcpip 5555
```

In the web panel, go to **Android Lab** and click **Authorize ADB** while the phone screen is awake, then tap **Allow** (*Always allow*) on the RSA prompt.

> **Note:** On Android 10, `adb tcpip 5555` resets after a full reboot. Keep port `5555` on a trusted LAN only — never expose it through a public tunnel.

---

## Build from Source

### Prerequisites

- **Go 1.26+**
- **JDK 17** and **Android SDK** (`compileSdk 34`, configured via `android-app/local.properties`)
- **WSL Ubuntu** (only needed if rebuilding the Termux Bionic QEMU `.so` closure or the Alpine Docker VM bundle)

### 1. Build the Go Server, `cloudflared`, and Android APK

```powershell
# Runs Go tests, cross-compiles libportix.so (android/arm64, CGO_ENABLED=0),
# downloads cloudflared-linux-arm64 if missing, preserves QEMU .so libs if present,
# and runs gradlew.bat assembleDebug.
.\scripts\build-android.ps1
```

Output: `android-app/app/build/outputs/apk/debug/app-debug.apk`

### 2. Build the QEMU Runtime & Alpine Docker VM Bundle (WSL Ubuntu)

```powershell
# Add -BuildQemu to also package the Bionic ARM64 QEMU native library closure into jniLibs/
# Add -PushToDevice to push the VM bundle directly to a connected phone via ADB
.\scripts\build-docker-vm.ps1 -BuildQemu
```

Output:
- `android-app/app/src/main/jniLibs/arm64-v8a/*.so` (70 Termux Bionic libraries + `libqemu-system-aarch64.so`)
- `dist/docker-vm/` (`vmlinuz-virt`, `initramfs-docker.cpio.gz`, `alpine-rootfs.sqfs`, `manifest.json`)

> Prebuilt native `.so` libraries and the 111 MB VM bundle are intentionally `.gitignore`d to keep the Git repository lightweight.

### 3. Run Unit Tests

```bash
go test -v ./internal/...
```

---

## Performance & Device Tuning

Tested on an unrooted **Honor 9X Pro (`HLK-AL10`, HarmonyOS 3.0.0 / Android 10, Kirin 810: `6x Cortex-A55` + `2x Cortex-A76`, ~5.6 GB RAM)**:

- **QEMU vCPUs on big.LITTLE SoCs:** Start with **`2 vCPUs`**. Assigning `2 vCPUs` stays scheduled on the 2 fast `2.28 GHz` Cortex-A76 cores (~94s to `DOCKER_READY`), whereas `4 vCPUs` contends across A76 + A55 cores under `tcg,thread=multi` (>300s).
- **Android 10 SELinux limits:** `/proc/stat` and `/proc/net/dev` are blocked for normal app UIDs; `TelemetryBridge.kt` uses `cpufreq`, `StatFs`, `TrafficStats`, `ActivityManager.MemoryInfo`, `BatteryManager`, and safe `getprop` lookups instead.
- **Cloudflare edge caching:** CSS/JS routes emit `Cache-Control: no-cache, must-revalidate` and versioned query strings (`?v=...`) to avoid stale 4-hour edge cache hits after UI updates.

---

## Cloudflare API Token Permissions

Create a custom token at [Cloudflare API Tokens](https://dash.cloudflare.com/profile/api-tokens) with:

| Permission | Scope |
| --- | --- |
| `Zone:DNS:Edit` | Target zone (or all zones) |
| `Zone:Zone:Read` | Target zone (or all zones) |
| `Account:Cloudflare Tunnel:Edit` | Your account |

Then open **Tunnels** in the Portix panel, enter your token, Account ID, and Zone ID, and click **Setup Tunnels**.

---

## Project Layout

```text
portix-mobile/
├── android-app/                  # Native Android host app (Kotlin, AGP, Gradle)
│   └── app/src/main/java/com/portix/server/
│       ├── MainActivity.kt       # Native status card, server toggle, setup email UI
│       ├── PanelWebActivity.kt   # Local WebView wrapper
│       ├── PortixForegroundService.kt  # 24/7 FGS, WakeLock, WiFiLock, process supervisor
│       ├── ReceiversAndWatchdog.kt     # BootReceiver + 15m WorkManager watchdog
│       ├── KeepAliveHelper.kt    # Battery optimization & OEM launch helpers
│       ├── TelemetryBridge.kt    # Android-native CPU/RAM/disk/net/battery telemetry
│       └── GmailSmtpClient.kt    # Zero-dependency SMTPS setup-link mailer
├── cmd/
│   ├── server/                   # Main HTTP/WebSocket control panel binary (libportix.so)
│   └── cli/                      # Interactive CLI (desktop/Linux compatibility)
├── internal/
│   ├── androidlab/               # Pure-Go ADB TCP protocol client + telemetry reader
│   ├── api/                      # Gin router, middleware, rate limiter, REST handlers
│   ├── auth/                     # bcrypt + JWT session handling
│   ├── config/                   # Config loader & mode detection (android/linux)
│   ├── database/                 # Pure-Go SQLite (WAL) store
│   ├── dbmanager/                # SQLite manager (+ Linux MySQL/phpMyAdmin support)
│   ├── docker/                   # Docker API client, VMManager, QMP client, repo fetcher, .env parser
│   ├── filemanager/              # Sandboxed file browser, editor, upload/download
│   ├── netfix/                   # Android DNS/TLS fallback resolver
│   ├── portmanager/              # Port pool allocator
│   ├── sites/                    # Pure-Go static/SPA servers (+ Linux nginx/PHP support)
│   ├── system/                   # Cross-platform system metrics monitor
│   ├── terminal/                 # PTY WebSocket terminal
│   └── tunnel/                   # Dual Cloudflare Tunnel manager & 3-level watchdog
├── scripts/
│   ├── build-android.ps1         # Test, cross-compile libportix.so, assemble APK
│   ├── build-docker-vm.ps1       # Orchestrate WSL builds & optional ADB push
│   ├── build-docker-vm.sh        # Build Alpine 3.25.1 ARM64 Docker VM bundle
│   ├── build-qemu-android.sh     # Package Termux Bionic QEMU ARM64 .so closure
│   └── install.sh                # Legacy Linux VPS installer (inherited from Portix)
├── web/                          # Embedded HTML templates & static assets (go:embed)
│   ├── static/                   # Obsidian Glass CSS, JS, vendored xterm.js & Lucide icons
│   └── templates/                # 13 pages + shared sidebar partial
└── THIRD_PARTY_NOTICES.md        # Termux QEMU & Alpine Linux license notices
```

---

## Security Notes

- **No secrets in repo:** API tokens, JWT secrets, and Gmail App Passwords are entered at runtime and stored only inside app-private storage (`android:allowBackup="false"`).
- **Proxy-aware rate limiting:** Gin trusts only loopback proxies (`127.0.0.1`, `::1`) and rate-limits using `CF-Connecting-IP` for tunneled requests.
- **Setup token protection:** Temporary public setup tunnels require the one-time `PORTIX_SETUP_TOKEN` (direct local WebView access skips it).
- **Release APK signing:** The `v1.0.0` release artifact is a **debug-signed APK** intended for sideloading and personal self-hosting. Build and sign your own release key if distributing more widely.
- **Go module path:** Kept as `github.com/Muhammedhashirm009/portix` to remain compatible with the upstream [Portix](https://github.com/Muhammedhashirm009/portix) codebase.

---

## Third-Party Notices & Credits

Portix Mobile builds on [Portix](https://github.com/Muhammedhashirm009/portix) and bundles prebuilt binaries from **Termux** (`qemu-system-aarch64-headless`, GPL-2.0) and **Alpine Linux** (`linux-virt`, Docker Engine). See [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for the full list of referenced Termux packages and versions.
