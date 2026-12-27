#!/usr/bin/env bash
# Builds a clean, device-agnostic, TWRP-flashable PortixOS release ZIP
# plus SHA256SUMS.txt inside out/release/.
# Strips device-specific /efs/wifi/.mac.* calibration files so personal MACs never leak.
set -euo pipefail

VERSION="${VERSION:-v1.0.0}"
OUT="/mnt/d/PROJECS/portix-os-on5xelte/out"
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

echo "[1/4] Sanitizing rootfs.tar.gz (removing device-specific /efs/wifi/.mac* and runtime state)..."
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
      "$WORK_RF/etc/portix/.oc-enabled" \
      "$WORK_RF/root/.ssh/authorized_keys" \
      "$WORK_RF/etc/ssh/ssh_host_"*
mkdir -p "$WORK_RF/efs/wifi" "$WORK_RF/etc/portix/workers" "$WORK_RF/var/log/portix" "$WORK_RF/var/backups/portixos"
tar -C "$WORK_RF" -czf "$STAGE/rootfs.tar.gz" .
rm -rf "$WORK_RF"

echo "[2/4] Copying boot.img and writing TWRP update-binary..."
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
ui_print "  PortixOS Installer (SM-G570F / on5xelte)  "
ui_print "  Alpine Linux aarch64 Server OS            "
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

# 3. Ensure /data is mounted rw
if ! mountpoint -q /data 2>/dev/null; then
  mkdir -p /data
  mount -t ext4 -o rw "$DATA_DEV" /data || abort "Failed to mount /data ($DATA_DEV). Format Data as ext4 in TWRP if encrypted."
fi

FREE_KB="$(df -k /data 2>/dev/null | tail -n1 | awk '{print $4}')"
ui_print "Free space on /data: ${FREE_KB:-unknown} KB"
if [ -n "$FREE_KB" ] && [ "$FREE_KB" -lt 614400 ]; then
  abort "Need at least 600 MB free on /data to extract PortixOS rootfs."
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

# 5. Preserve existing PortixOS user configs/data on upgrade flashes
TARGET="/data/portixos"
KEEP="/data/portixos-keep"
rm -rf "$KEEP"
if [ -f "$TARGET/etc/portix/panel.db" ] || [ -f "$TARGET/etc/portix/wpa_supplicant.conf" ]; then
  ui_print "Upgrade detected — preserving configs, DB, SSH keys, and Wi-Fi..."
  mkdir -p "$KEEP/etc-portix" "$KEEP/root-ssh"
  cp -a "$TARGET/etc/portix/." "$KEEP/etc-portix/" 2>/dev/null || true
  [ -d "$TARGET/root/.ssh" ] && cp -a "$TARGET/root/.ssh/." "$KEEP/root-ssh/" 2>/dev/null || true
fi

# 6. Stream rootfs.tar.gz directly into /data/portixos (zero extra RAM usage)
ui_print "Extracting PortixOS rootfs into /data/portixos..."
mkdir -p "$TARGET"
unzip -p "$ZIPFILE" rootfs.tar.gz | tar -C "$TARGET" -xzf - || abort "Rootfs extraction failed!"

# Restore user state on upgrade
if [ -d "$KEEP/etc-portix" ]; then
  cp -a "$KEEP/etc-portix/." "$TARGET/etc/portix/" 2>/dev/null || true
fi
if [ -d "$KEEP/root-ssh" ]; then
  mkdir -p "$TARGET/root/.ssh"
  chmod 0700 "$TARGET/root/.ssh"
  cp -a "$KEEP/root-ssh/." "$TARGET/root/.ssh/" 2>/dev/null || true
fi
rm -rf "$KEEP"

# Opportunistically copy stock Wi-Fi firmware from /system if missing
if [ ! -f "$TARGET/system/etc/wifi/mx140.bin" ]; then
  mkdir -p /tmp/sysmnt
  for s in /dev/block/platform/13540000.dwmmc0/by-name/SYSTEM /dev/block/mmcblk0p20 /dev/mmcblk0p20; do
    if [ -b "$s" ] && mount -t ext4 -o ro "$s" /tmp/sysmnt 2>/dev/null; then
      if [ -d /tmp/sysmnt/system/etc/wifi ]; then
        mkdir -p "$TARGET/system/etc/wifi" "$TARGET/vendor/etc/wifi"
        cp -a /tmp/sysmnt/system/etc/wifi/. "$TARGET/system/etc/wifi/" 2>/dev/null || true
        cp -a /tmp/sysmnt/system/etc/wifi/. "$TARGET/vendor/etc/wifi/" 2>/dev/null || true
        chmod -R a+rX "$TARGET/system/etc/wifi" "$TARGET/vendor/etc/wifi" 2>/dev/null || true
        ui_print "Copied stock Wi-Fi firmware from /system"
      fi
      umount /tmp/sysmnt 2>/dev/null || true
      break
    fi
  done
  rmdir /tmp/sysmnt 2>/dev/null || true
fi

# 7. Extract, validate, and flash boot.img
ui_print "Extracting and flashing boot.img to $BOOT_DEV..."
rm -f /tmp/portix-boot.img
unzip -p "$ZIPFILE" boot.img > /tmp/portix-boot.img || abort "Failed to extract boot.img!"
MAGIC="$(dd if=/tmp/portix-boot.img bs=8 count=1 2>/dev/null || true)"
[ "$MAGIC" = "ANDROID!" ] || abort "Invalid boot.img header ($MAGIC)!"
dd if=/tmp/portix-boot.img of="$BOOT_DEV" bs=4096 conv=fsync || abort "Failed to flash boot.img!"
rm -f /tmp/portix-boot.img

sync
ui_print "============================================"
ui_print "  PortixOS installed successfully!          "
ui_print "  Reboot -> System.                         "
ui_print "  Default SSH: root / portixos              "
ui_print "  Rescue USB:  172.16.42.1:8443 / :22       "
ui_print "  Backup: /data/portixos-backup/stock-boot  "
ui_print "============================================"
exit 0
EOF
chmod 0755 "$STAGE/META-INF/com/google/android/update-binary"

cat > "$STAGE/README.txt" <<EOF
PortixOS ${VERSION} — TWRP Flashable Package (Samsung SM-G570F / on5xelte)
==========================================================================
1. Boot into TWRP recovery (Vol Up + Home + Power).
2. Back up EFS, BOOT, and RECOVERY before flashing.
3. Flash this ZIP via Install -> select zip -> Swipe to confirm.
   - Zero-wipe dual-boot install into /data/portixos/
   - Automatically backs up current BOOT to /data/portixos-backup/stock-boot.img
   - Upgrades preserve panel.db, Wi-Fi, SSH keys, and /var/www
4. Reboot -> System. Complete Wi-Fi setup on screen or via USB RNDIS (172.16.42.1).
5. Default SSH: root / portixos  (CHANGE IMMEDIATELY!)
6. 1690 MHz OC stays disabled until you run: touch /etc/portix/.oc-enabled

Rollback: Flash /data/portixos-backup/stock-boot.img (or portix-os-boot-stock1586.img)
to BOOT inside TWRP.
EOF

echo "[3/4] Creating ZIP archive (store pre-compressed blobs fast + valid zip)..."
(cd "$STAGE" && zip -r -0 "$REL_DIR/$ZIP_NAME" META-INF README.txt boot.img rootfs.tar.gz)

# Also publish standalone stock & OC boot images for Odin/TWRP rollback
[ -f "$OUT/portix-os-boot.img" ] && cp -f "$OUT/portix-os-boot.img" "$REL_DIR/portix-os-boot-stock1586.img"
cp -f "$BOOT_SRC" "$REL_DIR/portix-os-boot-oc1690.img"

echo "[4/4] Writing SHA256SUMS.txt & verifying zip integrity..."
(cd "$REL_DIR" && sha256sum "$ZIP_NAME" portix-os-boot-*.img > SHA256SUMS.txt)
unzip -t "$REL_DIR/$ZIP_NAME" >/dev/null
rm -rf "$STAGE"

ls -lh "$REL_DIR"
cat "$REL_DIR/SHA256SUMS.txt"
echo "[OK] Release ready in $REL_DIR"
