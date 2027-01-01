#!/usr/bin/env bash
# Builds a complete, sanitized, TWRP-flashable PortixOS release ZIP
# plus SHA256SUMS.txt inside out/release/.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
VERSION="${VERSION:-v1.1.12}"
EDITION="${EDITION:-Mobile}"
SERIES="${SERIES:-1.1}"
CODENAME="${CODENAME:-Nova}"
OUT="$MODEL_ROOT/out"
REL_DIR="$OUT/release"
STAGE="/tmp/portix-twrp-stage"
ZIP_NAME="portix-os-${VERSION}-on5xelte-twrp.zip"
BOOT_SRC="${BOOT_SRC:-$OUT/portix-os-boot-oc1690.img}"
ROOTFS_SRC="${ROOTFS_SRC:-$OUT/portix-os-rootfs.tar.gz}"

for f in "$BOOT_SRC" "$ROOTFS_SRC"; do
  [ -f "$f" ] || { echo "ERROR: missing $f" >&2; exit 1; }
done

rm -rf "$STAGE" "$REL_DIR"
mkdir -p "$STAGE/META-INF/com/google/android" "$REL_DIR"

echo "[1/4] Sanitizing rootfs.tar.gz (removing device-specific MACs, Wi-Fi blobs, keys, logs, DB state, blowfish secret)..."
WORK_RF="/tmp/portix-rf-clean"
rm -rf "$WORK_RF"
mkdir -p "$WORK_RF"
tar -C "$WORK_RF" -xzf "$ROOTFS_SRC"
rm -f "$WORK_RF/efs/wifi/.mac.info" "$WORK_RF/efs/wifi/.mac.cob" \
      "$WORK_RF/etc/portix/wpa_supplicant.conf" \
      "$WORK_RF/etc/portix/panel.db"* \
      "$WORK_RF/etc/portix/portix-"*.yml \
      "$WORK_RF/etc/portix/portix-"*.json \
      "$WORK_RF/etc/portix/.battery-care-state" \
      "$WORK_RF/etc/portix/storage.conf" \
      "$WORK_RF/etc/portix/alerts.json" \
      "$WORK_RF/etc/portix/.alerts-state" \
      "$WORK_RF/etc/portix/.alerts-key" \
      "$WORK_RF/etc/portix/hud-lock.conf" \
      "$WORK_RF/etc/portix/ota-state" \
      "$WORK_RF/etc/portix/.oc-enabled" \
      "$WORK_RF/etc/portix/.setup-done" \
      "$WORK_RF/etc/portix/.ui-prefs" \
      "$WORK_RF/etc/portix/tunnel-protocol" \
      "$WORK_RF/etc/portix/firewall-custom.conf" \
      "$WORK_RF/etc/portix/workers/"* \
      "$WORK_RF/etc/nginx/sites-enabled/"* \
      "$WORK_RF/root/.ssh/authorized_keys" \
      "$WORK_RF/etc/ssh/ssh_host_"* \
      "$WORK_RF/var/log/portix/"* \
      "$WORK_RF/var/log/portixos"* \
      "$WORK_RF/var/log/messages"* \
      "$WORK_RF/var/cache/portixos-ota/"* \
      "$WORK_RF/var/lib/portixos-ota/"* \
      "$WORK_RF/usr/bin/qemu-aarch64"*
# Strip proprietary Samsung Wi-Fi firmware from public release ZIP (copied from device /system|/vendor at flash time)
rm -rf "$WORK_RF/system/etc/wifi/"* "$WORK_RF/vendor/etc/wifi/"*
# Reset user web roots & MariaDB datadir & phpMyAdmin blowfish_secret so every fresh phone initializes cleanly
rm -rf "$WORK_RF/var/lib/mysql/"* "$WORK_RF/var/www/"*
if [ -f "$WORK_RF/etc/phpmyadmin/config.inc.php" ]; then
  sed -i "s|\['blowfish_secret'\] = '.*';|['blowfish_secret'] = '';|" "$WORK_RF/etc/phpmyadmin/config.inc.php"
fi
mkdir -p "$WORK_RF/efs/wifi" "$WORK_RF/system/etc/wifi" "$WORK_RF/vendor/etc/wifi" \
         "$WORK_RF/etc/portix/workers" "$WORK_RF/etc/nginx/sites-enabled" \
         "$WORK_RF/var/log/portix" "$WORK_RF/var/backups/portixos" \
         "$WORK_RF/var/cache/portixos-ota" "$WORK_RF/var/lib/portixos-ota/rollback" \
         "$WORK_RF/var/lib/mysql" "$WORK_RF/var/www"

# Hard leak audit — abort immediately if any personal/device artifact remains
for forbidden in \
  "efs/wifi/.mac.info" "efs/wifi/.mac.cob" \
  "etc/portix/wpa_supplicant.conf" "etc/portix/panel.db" \
  "etc/portix/portix-apps-creds.json" "etc/portix/portix-panel-creds.json" \
  "etc/portix/portix-apps.yml" "etc/portix/portix-panel.yml" \
  "etc/portix/storage.conf" \
  "etc/portix/alerts.json" \
  "etc/portix/.alerts-state" \
  "etc/portix/.alerts-key" \
  "etc/portix/hud-lock.conf" \
  "etc/portix/ota-state" \
  "etc/portix/.oc-enabled" "root/.ssh/authorized_keys" \
  "system/etc/wifi/mx140.bin" "vendor/etc/wifi/mx140.bin"; do
  if [ -e "$WORK_RF/$forbidden" ]; then
    echo "LEAK AUDIT FAILED: forbidden file present: $forbidden" >&2
    exit 1
  fi
done
if find "$WORK_RF/etc/portix" "$WORK_RF/root" "$WORK_RF/var" \( -name '*privkey*' -o -name '*.key' \) 2>/dev/null | grep -q .; then
  echo "LEAK AUDIT FAILED: private key material detected in rootfs!" >&2
  exit 1
fi
echo "[OK] Leak audit passed (0 forbidden artifacts)."
tar -C "$WORK_RF" -czf "$STAGE/rootfs.tar.gz" .
rm -rf "$WORK_RF"

echo "[2/4] Copying boot.img and writing hardened TWRP update-binary..."
cp -f "$BOOT_SRC" "$STAGE/boot.img"

cat > "$STAGE/META-INF/com/google/android/updater-script" <<'EOF'
# Dummy updater-script; all install steps run in update-binary (POSIX sh).
EOF

cat > "$STAGE/META-INF/com/google/android/update-binary" <<'EOF'
#!/sbin/sh
# PortixOS TWRP Flashable Installer for Samsung Galaxy J5 Prime (SM-G570F / on5xelte)
OUTFD="$2"
ZIPFILE="$3"

ui_print() {
  if [ -e "/proc/self/fd/$OUTFD" ]; then
    echo "ui_print $1" >> "/proc/self/fd/$OUTFD"
    echo "ui_print" >> "/proc/self/fd/$OUTFD"
  else
    echo "$1"
  fi
}

abort() {
  ui_print "ERROR: $1"
  exit 1
}

ui_print "============================================"
ui_print "  PortixOS ${EDITION} ${SERIES} \"${CODENAME}\" (${VERSION}) "
ui_print "  Cloud, AI & Systems Engineer • hashir.one "
ui_print "  Target: Samsung J5 Prime (SM-G570F)       "
ui_print "  github.com/hashir-one/portix-os           "
ui_print "============================================"

# 1. Basic device guard (bypass with /tmp/portix-skip-check if TWRP reports custom name)
DEV="$(getprop ro.product.device 2>/dev/null || true)"
MOD="$(getprop ro.product.model 2>/dev/null || true)"
BL="$(getprop ro.bootloader 2>/dev/null || true)"
ui_print "Detected: device=${DEV:-unknown} model=${MOD:-unknown}"
if [ ! -f /tmp/portix-skip-check ]; then
  case "${DEV}${MOD}${BL}" in
    *on5x*|*G570*|*g570*) ;;
    *) abort "Unsupported device (${DEV}/${MOD}). Expected SM-G570F (on5xelte)." ;;
  esac
fi

# 2. Locate USERDATA (/data) and BOOT partition
DATA_DEV=""
for d in /dev/block/platform/13540000.dwmmc0/by-name/USERDATA /dev/block/bootdevice/by-name/USERDATA /dev/block/mmcblk0p24 /dev/mmcblk0p24; do
  if [ -b "$d" ]; then DATA_DEV="$d"; break; fi
done
BOOT_DEV=""
for b in /dev/block/platform/13540000.dwmmc0/by-name/BOOT /dev/block/bootdevice/by-name/BOOT /dev/block/mmcblk0p10 /dev/mmcblk0p10; do
  if [ -b "$b" ]; then BOOT_DEV="$b"; break; fi
done
[ -n "$DATA_DEV" ] || abort "Could not find USERDATA partition (mmcblk0p24)."
[ -n "$BOOT_DEV" ] || abort "Could not find BOOT partition (mmcblk0p10)."

# 3. Ensure /data is mounted rw (avoid relying on mountpoint applet missing in some TWRP builds)
if ! grep -q ' /data ' /proc/mounts 2>/dev/null; then
  mkdir -p /data
  mount -t ext4 -o rw "$DATA_DEV" /data || abort "Failed to mount /data ($DATA_DEV). Format Data as ext4 in TWRP if encrypted."
fi

FREE_KB="$(df -k /data 2>/dev/null | tail -n1 | awk '{print $4}')"
ui_print "Free space on /data: ${FREE_KB:-unknown} KB"
if [ -n "$FREE_KB" ] && [ "$FREE_KB" -lt 1048576 ]; then
  abort "Need at least 1 GB free on /data to extract PortixOS rootfs."
fi

# 4. One-time automatic stock BOOT backup
mkdir -p /data/portixos-backup
if [ ! -f /data/portixos-backup/stock-boot.img ]; then
  ui_print "Backing up current BOOT -> /data/portixos-backup/stock-boot.img..."
  dd if="$BOOT_DEV" of=/data/portixos-backup/stock-boot.img bs=1048576 || abort "BOOT backup failed!"
  sync
else
  ui_print "Existing BOOT backup found; preserving /data/portixos-backup/stock-boot.img"
fi

# 5. Preserve existing PortixOS user configs, SSH keys, and MariaDB data on upgrades
TARGET="/data/portixos"
KEEP="/data/portixos-keep"
rm -rf "$KEEP"
if [ -f "$TARGET/etc/portix/panel.db" ] || [ -f "$TARGET/etc/portix/wpa_supplicant.conf" ]; then
  ui_print "Upgrade detected — preserving configs, DB, nginx sites, SSH keys, and Wi-Fi..."
  mkdir -p "$KEEP/etc-portix" "$KEEP/root-ssh" "$KEEP/mysql" "$KEEP/pma" "$KEEP/nginx-sites" "$KEEP/wifi"
  cp -a "$TARGET/etc/portix/." "$KEEP/etc-portix/" 2>/dev/null || true
  [ -d "$TARGET/root/.ssh" ] && cp -a "$TARGET/root/.ssh/." "$KEEP/root-ssh/" 2>/dev/null || true
  [ -d "$TARGET/var/lib/mysql/mysql" ] && cp -a "$TARGET/var/lib/mysql/." "$KEEP/mysql/" 2>/dev/null || true
  [ -f "$TARGET/etc/phpmyadmin/config.inc.php" ] && cp -a "$TARGET/etc/phpmyadmin/config.inc.php" "$KEEP/pma/" 2>/dev/null || true
  [ -d "$TARGET/etc/nginx/sites-enabled" ] && cp -a "$TARGET/etc/nginx/sites-enabled/." "$KEEP/nginx-sites/" 2>/dev/null || true
  [ -f "$TARGET/system/etc/wifi/mx140.bin" ] && cp -a "$TARGET/system/etc/wifi/." "$KEEP/wifi/" 2>/dev/null || true
fi

# 6. Stream rootfs.tar.gz directly into /data/portixos (gzip -dc compatible with older BusyBox tar)
ui_print "Extracting PortixOS rootfs into /data/portixos..."
mkdir -p "$TARGET"
if command -v gzip >/dev/null 2>&1; then
  unzip -p "$ZIPFILE" rootfs.tar.gz | gzip -dc | tar -C "$TARGET" -xf - || abort "Rootfs extraction failed!"
else
  unzip -p "$ZIPFILE" rootfs.tar.gz | tar -C "$TARGET" -xzf - || abort "Rootfs extraction failed!"
fi

# Restore user state on upgrade (never wipes /data/portixos/var/www)
if [ -d "$KEEP/etc-portix" ]; then
  cp -a "$KEEP/etc-portix/." "$TARGET/etc/portix/" 2>/dev/null || true
fi
if [ -d "$KEEP/root-ssh" ]; then
  mkdir -p "$TARGET/root/.ssh"
  chmod 0700 "$TARGET/root/.ssh"
  cp -a "$KEEP/root-ssh/." "$TARGET/root/.ssh/" 2>/dev/null || true
fi
if [ -d "$KEEP/mysql/mysql" ]; then
  cp -a "$KEEP/mysql/." "$TARGET/var/lib/mysql/" 2>/dev/null || true
fi
if [ -f "$KEEP/pma/config.inc.php" ]; then
  cp -a "$KEEP/pma/config.inc.php" "$TARGET/etc/phpmyadmin/config.inc.php" 2>/dev/null || true
fi
if [ -d "$KEEP/nginx-sites" ]; then
  mkdir -p "$TARGET/etc/nginx/sites-enabled"
  cp -a "$KEEP/nginx-sites/." "$TARGET/etc/nginx/sites-enabled/" 2>/dev/null || true
fi
if [ -f "$KEEP/wifi/mx140.bin" ]; then
  mkdir -p "$TARGET/system/etc/wifi" "$TARGET/vendor/etc/wifi"
  cp -a "$KEEP/wifi/." "$TARGET/system/etc/wifi/" 2>/dev/null || true
  cp -a "$KEEP/wifi/." "$TARGET/vendor/etc/wifi/" 2>/dev/null || true
  chmod -R a+rX "$TARGET/system/etc/wifi" "$TARGET/vendor/etc/wifi" 2>/dev/null || true
fi
rm -rf "$KEEP"

# Copy stock Wi-Fi firmware from device /system partition (supports Android 6/7/8 layouts)
if [ ! -f "$TARGET/system/etc/wifi/mx140.bin" ]; then
  mkdir -p /tmp/sysmnt
  for s in /dev/block/platform/13540000.dwmmc0/by-name/SYSTEM /dev/block/bootdevice/by-name/SYSTEM /dev/block/mmcblk0p20 /dev/mmcblk0p20; do
    if [ -b "$s" ] && mount -t ext4 -o ro "$s" /tmp/sysmnt 2>/dev/null; then
      for wdir in /tmp/sysmnt/vendor/etc/wifi /tmp/sysmnt/etc/wifi /tmp/sysmnt/system/vendor/etc/wifi /tmp/sysmnt/system/etc/wifi; do
        if [ -f "$wdir/mx140.bin" ]; then
          mkdir -p "$TARGET/system/etc/wifi" "$TARGET/vendor/etc/wifi"
          cp -a "$wdir/." "$TARGET/system/etc/wifi/" 2>/dev/null || true
          cp -a "$wdir/." "$TARGET/vendor/etc/wifi/" 2>/dev/null || true
          chmod -R a+rX "$TARGET/system/etc/wifi" "$TARGET/vendor/etc/wifi" 2>/dev/null || true
          ui_print "Copied stock Wi-Fi firmware from $wdir"
          break
        fi
      done
      umount /tmp/sysmnt 2>/dev/null || true
      [ -f "$TARGET/system/etc/wifi/mx140.bin" ] && break
    fi
  done
  rmdir /tmp/sysmnt 2>/dev/null || true
  [ -f "$TARGET/system/etc/wifi/mx140.bin" ] || ui_print "WARNING: mx140.bin not found on /system; Wi-Fi firmware must be added manually."
fi

# 7. Extract, validate, flash, and read-back verify boot.img
ui_print "Extracting and flashing boot.img to $BOOT_DEV..."
rm -f /tmp/portix-boot.img
unzip -p "$ZIPFILE" boot.img > /tmp/portix-boot.img || abort "Failed to extract boot.img!"
MAGIC="$(dd if=/tmp/portix-boot.img bs=8 count=1 2>/dev/null || true)"
[ "$MAGIC" = "ANDROID!" ] || abort "Invalid boot.img header ($MAGIC)!"
SZ="$(wc -c < /tmp/portix-boot.img 2>/dev/null || echo 0)"
dd if=/tmp/portix-boot.img of="$BOOT_DEV" bs=4096 conv=fsync || abort "Failed to flash boot.img!"
if command -v sha256sum >/dev/null 2>&1 && [ "$SZ" -gt 0 ]; then
  EXP="$(sha256sum /tmp/portix-boot.img | awk '{print $1}')"
  CNT="$(( (SZ + 4095) / 4096 ))"
  GOT="$(dd if="$BOOT_DEV" bs=4096 count="$CNT" 2>/dev/null | head -c "$SZ" | sha256sum | awk '{print $1}')"
  [ "$EXP" = "$GOT" ] || abort "BOOT read-back SHA-256 mismatch! Do NOT reboot; restore stock-boot.img."
  ui_print "BOOT read-back SHA-256 verified OK."
fi
rm -f /tmp/portix-boot.img

sync
ui_print "============================================"
ui_print "  PortixOS ${VERSION} (${CODENAME}) installed OK! "
ui_print "  Built by Muhammed Hashir M • hashir.one   "
ui_print "  Reboot -> System.                         "
ui_print "  Default SSH: root / portixos              "
ui_print "  Rescue USB:  172.16.42.1:8443 / :22       "
ui_print "  Backup: /data/portixos-backup/stock-boot  "
ui_print "============================================"
exit 0
EOF
sed -i "s|\${VERSION}|${VERSION}|g; s|\${EDITION}|${EDITION}|g; s|\${SERIES}|${SERIES}|g; s|\${CODENAME}|${CODENAME}|g" "$STAGE/META-INF/com/google/android/update-binary"
chmod 0755 "$STAGE/META-INF/com/google/android/update-binary"

cat > "$STAGE/README.txt" <<EOF
PortixOS ${EDITION} ${SERIES} "${CODENAME}" (${VERSION}) — Complete TWRP Flashable Package (Samsung SM-G570F / on5xelte)
Built by Muhammed Hashir M (Hashir) — Cloud, AI & Systems Engineer
Website: https://hashir.one  |  Email: hi@hashir.one
GitHub:  https://github.com/hashir-one/portix-os
===================================================================================
Includes full stack out of the box: Portix Panel (mobile-first Dark/Light + 5 accents,
App Store, per-site PHP/Composer terminal), PortixOS HUD, Nginx, PHP 8.3 (+ Composer &
Laravel extensions), MariaDB, phpMyAdmin, Docker, fail2ban, crond, chronyd (NTP),
iptables-legacy, cloudflared (supervised QUIC/HTTP2 fallback + offline DNS backoff),
logrotate, and OpenRC boot/shutdown/powerd.

New in ${VERSION}:
- Selectable SD Card data-drive manager (portixos-storage + HUD SD CARD card & Storage page)
  with UUID pinning, 3.18-compatible ext4 (-E nodiscard), noop + 64 KiB DMA cap, safe migration
  with rollback copies, containerd/fuse-overlayfs co-migration, and missing-card protection
- Real Copy-on-Write Docker via official containerd-fuse-overlayfs-grpc v2.1.7 proxy snapshotter
  (fixes vfs layer duplication & "no space left on device" on large images like NPM)
- Signed, atomic in-place OTA update system (portixos-ota + System -> Updates) with Ed25519
  manifest verification, SHA-256 checksums, path allowlist, pre-flight sh -n, and auto-rollback
- Multi-core LZO zram0 (all online cores + vm.page-cluster=0)
- Power-button-free fallback: Home long-press (1.6s) opens Power Menu; Vol Up/Down wake screen
- All v1.0.3 features (mobile-first panel, App Store, per-site PHP/Composer, hardened tunnels)

1. Boot into TWRP recovery (Vol Up + Home + Power) — or run portix-flasher.exe.
2. Back up EFS, BOOT, and RECOVERY before flashing.
3. Flash this ZIP via Install -> select zip -> Swipe to confirm.
   - Zero-wipe dual-boot install into /data/portixos/
   - Automatically backs up current BOOT to /data/portixos-backup/stock-boot.img
   - Upgrades preserve panel.db, Wi-Fi, SSH keys, MariaDB data, and /var/www
4. Reboot -> System. Complete Wi-Fi setup on screen or via USB RNDIS (172.16.42.1).
5. Default SSH: root / portixos  (CHANGE IMMEDIATELY!)
6. 1690 MHz OC stays disabled until you run: touch /etc/portix/.oc-enabled

Rollback: Flash /data/portixos-backup/stock-boot.img (or portix-os-boot-stock1586.img)
to BOOT inside TWRP.
EOF

echo "[3/4] Creating ZIP archive..."
(cd "$STAGE" && zip -r -0 "$REL_DIR/$ZIP_NAME" META-INF README.txt boot.img rootfs.tar.gz)

[ -f "$OUT/portix-os-boot.img" ] && cp -f "$OUT/portix-os-boot.img" "$REL_DIR/portix-os-boot-stock1586.img"
cp -f "$BOOT_SRC" "$REL_DIR/portix-os-boot-oc1690.img"

echo "[4/4] Writing SHA256SUMS.txt & verifying zip integrity..."
(cd "$REL_DIR" && sha256sum "$ZIP_NAME" portix-os-boot-*.img > SHA256SUMS.txt)
unzip -t "$REL_DIR/$ZIP_NAME" >/dev/null
rm -rf "$STAGE"

ls -lh "$REL_DIR"
cat "$REL_DIR/SHA256SUMS.txt"
echo "[OK] Release ready in $REL_DIR"
