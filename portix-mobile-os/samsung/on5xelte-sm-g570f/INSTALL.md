# PortixOS Installation Guide — Samsung Galaxy J5 Prime (`SM-G570F` / `on5xelte`)

Complete step-by-step instructions to flash, configure, update, and safely roll back **PortixOS** using **TWRP**.

---

## What You Need

- **Exact phone model:** Samsung Galaxy J5 Prime **`SM-G570F`** (`on5xelte`, Exynos 7570)
  *(Check in Settings → About phone or Download Mode; do **not** flash on Qualcomm variants or other Galaxy J5 models!)*
- Battery charged above **60%** and inspected (no swelling or physical damage).
- Good **micro-USB data cable** and a Windows/Linux PC.
- **Downloads:**
  - Latest `portix-os-v1.0.3-on5xelte-twrp.zip` (and `SHA256SUMS.txt`) from **[GitHub Releases](https://github.com/hashir-one/portix-os/releases)**
  - **TWRP** for `on5xelte` (`.tar` for Odin)
  - **Odin3** (Windows) or **Heimdall** (Linux/macOS)
  - **ADB / Fastboot** (`platform-tools`)

---

## Step 1 — Verify `OEM Unlock` & Flash TWRP

1. On stock Android, enable **Developer Options** (tap *Build number* 7 times).
2. Enable **OEM unlocking** and **USB debugging**.
3. Power off completely, then enter **Download Mode**:
   - Hold **`Volume Down + Home + Power`** together.
   - Press **`Volume Up`** to continue.
   - Confirm **`OEM LOCK: OFF`** (and no `RMM State: Prenormal` lock) and product name **`SM-G570F`**.
4. Flash TWRP using **Odin3** on Windows:
   - Open Odin3 → click **`AP`** → select your `twrp-on5xelte.tar`.
   - Under *Options*, **uncheck `Auto Reboot`**.
   - Click **`Start`** and wait for `PASS!`.
5. Boot **straight into TWRP** (so stock Android cannot overwrite TWRP):
   - Hold **`Volume Down + Home + Power`** until the screen goes black, then **immediately** switch to **`Volume Up + Home + Power`**.

---

## Step 2 — Take Mandatory Backups in TWRP

1. In TWRP, go to **Backup**.
2. Check **`EFS`**, **`Boot`**, and **`Recovery`** (at minimum!).
3. Swipe to back up, and copy the backup folder from the phone to your PC via USB/ADB:
   ```bash
   adb pull /sdcard/TWRP/BACKUPS/ ./j5-stock-backups/
   ```
   *(Never lose your `EFS` backup — it contains your IMEI and Wi-Fi MAC calibration!)*

---

## Step 3 — Verify Checksum & Flash PortixOS ZIP

### Option C — Guided One-Click Flasher (Easiest!)
Download **`portix-flasher-windows-amd64.exe`** (or `portix-flasher-linux-amd64`) from [GitHub Releases](https://github.com/hashir-one/portix-os/releases), run it with the phone plugged in under TWRP (or already running PortixOS over USB RNDIS `172.16.42.1`), and follow the browser wizard: it verifies `SM-G570F`, backs up `EFS`/`BOOT`/`RECOVERY`, downloads & SHA-256-verifies the latest ZIP, flashes, and opens Setup automatically.

### Option A — TWRP On-Screen Install
1. Verify `SHA256SUMS.txt` on your PC:
   ```powershell
   Get-FileHash .\portix-os-v1.0.3-on5xelte-twrp.zip -Algorithm SHA256
   ```
2. Copy the ZIP to the phone (or push via ADB in TWRP):
   ```bash
   adb push portix-os-v1.0.3-on5xelte-twrp.zip /tmp/
   ```
3. In TWRP: **Install** → select `portix-os-v1.0.3-on5xelte-twrp.zip` → **Swipe to confirm Flash**.
   - What the installer automatically does:
     1. Verifies device is `on5xelte` / `SM-G570F`.
     2. Checks `/data` is mountable ext4 with `>= 1 GB` free *(if `/data` is encrypted and won't mount, run **Wipe → Format Data → yes** first, then reboot recovery)*.
     3. Backs up your existing `BOOT` (`/dev/mmcblk0p10`) to **`/data/portixos-backup/stock-boot.img`**.
     4. Installs the complete PortixOS stack (Nginx, PHP 8.3 + Composer, MariaDB, phpMyAdmin, Docker, fail2ban, crond, chronyd, iptables-legacy, HUD, Panel) cleanly into **`/data/portixos/`** (zero-wipe dual-boot; on upgrades preserves `panel.db`, Wi-Fi, SSH keys, MariaDB data, and `/var/www`).
     5. Opportunistically copies your phone's own `/system/etc/wifi/` firmware if missing.
     6. Validates the `ANDROID!` boot header, flashes `boot.img` to `/dev/mmcblk0p10`, and verifies read-back SHA-256.
4. Tap **Reboot → System**.

### Option B — Headless ADB Install (If Your Display/Touch Is Broken)
While connected in TWRP recovery:
```bash
adb push portix-os-v1.0.3-on5xelte-twrp.zip /tmp/portixos.zip
adb shell "twrp install /tmp/portixos.zip"
adb reboot
```

---

## Step 4 — First Boot & Network Setup

First boot takes **~25–45 seconds** and shows the animated PortixOS splash screen.

### Method 1 — On-Device Touchscreen Wizard
1. On the **First-Time Setup** screen, pick your Wi-Fi network, enter the password, and connect.
2. Note the displayed LAN IP (e.g., `http://192.168.1.50:8443`).

### Method 2 — USB-Ethernet Rescue (Works Without Wi-Fi or Screen!)
1. Plug the phone into your PC over micro-USB.
2. It enumerates as a USB **RNDIS network adapter** (with fixed valid MAC) and serves DHCP (`172.16.42.2–250`, no DNS hijack) with the phone at **`172.16.42.1`**.
3. SSH in:
   ```bash
   ssh root@172.16.42.1
   # Default password: portixos
   ```

---

## Step 5 — Secure & Configure Your Server

1. **Change the `root` password immediately:**
   ```bash
   passwd
   ```
2. **Open the Portix Web Panel:**
   - Go to `http://<phone-ip>:8443` (or `http://172.16.42.1:8443` over USB).
   - Create your admin account on `/setup`.
3. **Connect Cloudflare Tunnels & Domain:**
   - In **Tunnels**, paste your Cloudflare API Token (`Zone:DNS:Edit`, `Account:Cloudflare Tunnel:Edit`), Account ID, and Zone.
   - Click **Setup Tunnels** to spin up `portix-panel-tunnel` and `portix-apps-tunnel` with automatic HTTPS!
   - Enable **SSH over Cloudflare Tunnel** in the SSH Access card, add your SSH public key, then optionally disable password login (lockout-guarded).
4. **Install / Verify Services (if building from minimal base):**
   - Check running services: `rc-status` (or open the phone HUD **Services** tab).
   - All core services (`portix`, `portix-panel-tunnel`, `portix-apps-tunnel`, `nginx`, `php-fpm83`, `mariadb`, `docker`, `sshd`, `fail2ban`, `portixos-powerd`) start automatically at boot.
5. **Optional — Enable `1690 MHz` Stage 1 CPU Overclock:**
   - By default, `portix-os-boot-oc1690.img` boots safely at **`1378 MHz`** and caps `BALANCED` at **`1586 MHz`**.
   - Once you confirm stable cooling, enable `1690 MHz` inside `TURBO` (plugged-in + load ≥ 65% + bat < 38.5°C + SoC < 60°C):
     ```bash
     touch /etc/portix/.oc-enabled
     ```
   - To turn it back off instantly (no reboot needed):
     ```bash
     rm -f /etc/portix/.oc-enabled
     ```
6. **Configure Smart Battery Care (24/7 Plugged-In):**
   - On the phone touchscreen: **System → Battery Care** → choose **`Smart Auto`**, **`Server (Cap 50–65%)`**, or **`Pocket (100%)`**.

---

## Step 6 — Hosting Apps (PHP, Laravel, WordPress, Docker, Workers)

- **Websites → Create Site:** Pick a subdomain under your Cloudflare zone and choose a preset:
  - **`Laravel (/public)`** — automatically serves `<docRoot>/public` while keeping **Files** pointed at the project root.
  - **`WordPress`**, **`Default PHP`**, **`Static / SPA`**, **`Reverse Proxy`**, or **`Redirect (301/302)`**.
  - Click **Config** on any site to edit raw Nginx config safely (`nginx -t` + auto-rollback).
- **Databases:** Create MariaDB databases/users, launch phpMyAdmin tunnel, or **Export `.sql.gz` / Import `.sql`/`.sql.gz`**.
- **File Manager:** Upload a project `.zip` archive and click **Extract** directly on the phone.
- **Supervisor:** Run long-lived workers (`php83 artisan queue:work`, `schedule:work`, Node, Python, Go) using lightweight OpenRC `supervise-daemon`.
- **Cron Jobs & Backups:** Schedule nightly backups (`mariadb-all.sql.gz` + `panel.db` + configs + optional `/var/www`), webhooks, log trims, and RAM cache drops.

---

## Step 7 — Upgrading PortixOS Safely

Flashing a newer `portix-os-*-on5xelte-twrp.zip` directly in TWRP over an existing install automatically preserves:
- `/data/portixos/etc/portix/` (`panel.db`, `config.json`, `wpa_supplicant.conf`, tunnels, `battery-care.conf`, `.oc-enabled`)
- `/data/portixos/root/.ssh/` (`authorized_keys`)
- `/data/portixos/var/www/` (your websites)

*(Still run a **Backups → Backup Now** beforehand as good practice!)*

---

## Step 8 — Rollback / Unbrick to Stock

1. Boot into **TWRP** (`Volume Up + Home + Power`).
2. Restore your original `BOOT` image:
   - **Option A (TWRP UI):** **Install → Install Image** → `/data/portixos-backup/stock-boot.img` (or `portix-os-boot-stock1586.img`) → select **Boot** → Swipe.
   - **Option B (ADB shell in TWRP):**
     ```bash
     adb shell "dd if=/data/portixos-backup/stock-boot.img of=/dev/mmcblk0p10 bs=4096 conv=fsync && sync"
     adb reboot
     ```
3. To completely remove PortixOS files later (while in TWRP or Android root): `rm -rf /data/portixos`.

---

## Troubleshooting

| Symptom | Fix |
|---|---|
| **TWRP fails: `Failed to mount /data`** | Samsung stock `/data` is FBE-encrypted. Back up personal files, then in TWRP run **Wipe → Format Data → `yes`**, reboot to TWRP, and flash again. |
| **USB RNDIS doesn't get an IP on Windows** | Open Device Manager → update the unknown RNDIS device driver to *Microsoft → Remote NDIS Compatible Device*, or configure Wi-Fi from the phone screen. |
| **Touchscreen dead after cold power-off + USB** | Fixed in `portix-os-boot-oc1690.img` (`lpcharge` bypass). On older `stock1586`, run a warm reboot (`ssh root@172.16.42.1 reboot`). |
| **Wi-Fi didn't connect after flash** | Ensure `/system/etc/wifi/mx140.bin` exists inside `/data/portixos/system/etc/wifi/` and configure SSID/password from the phone Setup Wizard. |
| **Want to disable `1690 MHz` OC** | `rm -f /etc/portix/.oc-enabled` (live, no reboot). |
| **Forgot Portix Panel admin login** | Reset via SSH or inspect `/etc/portix/panel.db` (`sqlite3`). |
| **Odin says `Custom binary blocked by FRP/RMM`** | Re-enable **OEM unlocking** in Developer Options and wait out any Samsung RMM timer. |
