#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WORK="/root/portix-os"
ROOTFS="$WORK/rootfs"
INITRD="$WORK/initrd"
BACKUP="$MODEL_ROOT/device-backup"
OUT="$MODEL_ROOT/out"

echo "[1/4] Checking pulled Wi-Fi blobs..."
if [ -d "$BACKUP/wifi/wifi" ]; then
  WIFI_SRC="$BACKUP/wifi/wifi"
elif [ -d "$BACKUP/wifi" ] && [ -f "$BACKUP/wifi/mx140.bin" ]; then
  WIFI_SRC="$BACKUP/wifi"
else
  echo "ERROR: mx140.bin not found under $BACKUP/wifi" >&2
  find "$BACKUP" -maxdepth 4
  exit 1
fi
echo "Using WIFI_SRC=$WIFI_SRC ($(find "$WIFI_SRC" -type f | wc -l) files)"

echo "[2/4] Injecting mx140 Wi-Fi firmware + wpa_supplicant config & permissions into rootfs..."
rm -rf "$ROOTFS/system/etc/wifi" "$ROOTFS/vendor/etc/wifi"
mkdir -p "$ROOTFS/system/etc/wifi" "$ROOTFS/vendor/etc/wifi" "$ROOTFS/efs/wifi"
cp -a "$WIFI_SRC/." "$ROOTFS/system/etc/wifi/"
cp -a "$WIFI_SRC/." "$ROOTFS/vendor/etc/wifi/"
# Make sure mx140/ files are readable
chmod -R a+rX "$ROOTFS/system/etc/wifi" "$ROOTFS/vendor/etc/wifi"

# Also stash a fallback copy of .mac.info / .mac.cob (live /efs will be mounted ro over /efs at boot)
if [ -d "$BACKUP/efs-wifi/wifi" ]; then
  cp -a "$BACKUP/efs-wifi/wifi/." "$ROOTFS/efs/wifi/"
elif [ -f "$BACKUP/efs-wifi/.mac.info" ]; then
  cp -a "$BACKUP/efs-wifi/." "$ROOTFS/efs/wifi/"
fi

# Keep 00-portixos-init.start in sync with scripts/00-portixos-init.start (early hardware + Wi-Fi live in portixos-early)
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cp -f "$SCRIPT_DIR/00-portixos-init.start" "$ROOTFS/etc/local.d/00-portixos-init.start"
chmod 0755 "$ROOTFS/etc/local.d/00-portixos-init.start"

# Enable Docker manual helper note & allow SSH + Portix on usb0/rndis0/wlan0
sed -i 's/interface=/interface=/' "$ROOTFS/etc/ssh/sshd_config" || true

# Ensure Portix config is intact
mkdir -p "$ROOTFS/mnt/hostdata" "$ROOTFS/efs" "$ROOTFS/proc" "$ROOTFS/sys" "$ROOTFS/dev" "$ROOTFS/run"

echo "[3/4] Rebuilding initramfs-portix.cpio.gz with zero-wipe /data/portixos bind-mount support..."
rm -rf "$INITRD"
mkdir -p "$INITRD"/{bin,sbin,etc,proc,sys,dev,run,newroot,hostdata,efs}
cp -f "$ROOTFS/bin/busybox.static" "$INITRD/bin/busybox"
chmod 0755 "$INITRD/bin/busybox"
for cmd in sh mount umount mkdir mknod sleep cat echo ls ln rm cp grep awk sed switch_root ip ifconfig route udhcpd telnetd dmesg chmod stat pgrep; do
  ln -sf /bin/busybox "$INITRD/bin/$cmd"
done

cat > "$INITRD/init" <<'EOF'
#!/bin/sh
export PATH=/bin:/sbin:/usr/bin:/usr/sbin

mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev 2>/dev/null || mount -t tmpfs tmpfs /dev
mkdir -p /dev/pts /run /newroot /hostdata /efs
mount -t devpts devpts /dev/pts 2>/dev/null || true

setup_usb_net() {
  if [ -d /sys/class/android_usb/android0 ]; then
    echo 0 > /sys/class/android_usb/android0/enable 2>/dev/null || true
    [ -w /sys/class/android_usb/android0/f_rndis/ethaddr ] && echo 02:50:4f:52:54:02 > /sys/class/android_usb/android0/f_rndis/ethaddr 2>/dev/null || true
    [ -w /sys/class/android_usb/android0/f_rndis/wceis ] && echo 1 > /sys/class/android_usb/android0/f_rndis/wceis 2>/dev/null || true
    [ -w /sys/class/android_usb/android0/f_rndis/vendorID ] && echo 04e8 > /sys/class/android_usb/android0/f_rndis/vendorID 2>/dev/null || true
    echo 04e8 > /sys/class/android_usb/android0/idVendor 2>/dev/null || true
    echo 6863 > /sys/class/android_usb/android0/idProduct 2>/dev/null || true
    echo rndis > /sys/class/android_usb/android0/functions 2>/dev/null || true
    echo 1 > /sys/class/android_usb/android0/enable 2>/dev/null || true
    sleep 1
  fi
  USBIF=""
  for i in 1 2 3 4 5; do
    ip link show usb0 >/dev/null 2>&1 && { USBIF="usb0"; break; }
    ip link show rndis0 >/dev/null 2>&1 && { USBIF="rndis0"; break; }
    sleep 1
  done
  if [ -n "$USBIF" ]; then
    ip addr flush dev "$USBIF" 2>/dev/null || true
    ip link set dev "$USBIF" address 02:50:4f:52:54:01 2>/dev/null || true
    ip addr add 172.16.42.1/24 dev "$USBIF" 2>/dev/null || true
    ip link set "$USBIF" up 2>/dev/null || true
    cat > /etc/udhcpd.conf <<DCFG
start 172.16.42.2
end 172.16.42.250
max_leases 249
interface $USBIF
opt subnet 255.255.255.0
opt lease 3600
DCFG
    udhcpd -a 0 /etc/udhcpd.conf 2>/dev/null || true
  fi
}

# Wait for eMMC block devices to appear
for i in 1 2 3 4 5 6; do
  [ -b /dev/block/mmcblk0p24 ] || [ -b /dev/mmcblk0p24 ] && break
  sleep 1
done

FOUND_ROOT=""
# Mode A: Zero-wipe dual-boot from /data/portixos on USERDATA (mmcblk0p24)
for data_dev in \
  /dev/block/platform/13540000.dwmmc0/by-name/USERDATA \
  /dev/block/bootdevice/by-name/USERDATA \
  /dev/block/mmcblk0p24 \
  /dev/mmcblk0p24; do
  [ -b "$data_dev" ] || continue
  if mount -t ext4 -o rw,noatime,data=ordered "$data_dev" /hostdata 2>/dev/null; then
    if [ -f /hostdata/portixos/.portixos-root ] && [ -x /hostdata/portixos/sbin/init ]; then
      if mount --bind /hostdata/portixos /newroot 2>/dev/null; then
        FOUND_ROOT="$data_dev:/portixos"
        # Detach /hostdata lazily; bind mount at /newroot stays valid
        mkdir -p /newroot/mnt/hostdata
        umount -l /hostdata 2>/dev/null || true
        break
      fi
    fi
    # Mode B: Dedicated formatted partition with /.portixos-root directly at root
    if [ -f /hostdata/.portixos-root ] && [ -x /hostdata/sbin/init ]; then
      mount --move /hostdata /newroot 2>/dev/null && { FOUND_ROOT="$data_dev:/"; break; }
    fi
    umount /hostdata 2>/dev/null || true
  fi
done

# Mode C: Fallback scan across SYSTEM if user later migrates rootfs there
if [ -z "$FOUND_ROOT" ]; then
  for sys_dev in \
    /dev/block/platform/13540000.dwmmc0/by-name/SYSTEM \
    /dev/block/mmcblk0p20 \
    /dev/mmcblk0p20; do
    [ -b "$sys_dev" ] || continue
    if mount -t ext4 -o rw,noatime "$sys_dev" /newroot 2>/dev/null; then
      if [ -f /newroot/.portixos-root ] && [ -x /newroot/sbin/init ]; then
        FOUND_ROOT="$sys_dev:/"
        break
      fi
      umount /newroot 2>/dev/null || true
    fi
  done
fi

if [ -n "$FOUND_ROOT" ]; then
  echo "[PortixOS initramfs] Booting rootfs from $FOUND_ROOT" > /dev/kmsg 2>/dev/null || true
  # Mount EFS read-only so Samsung SCSC Wi-Fi reads /efs/wifi/.mac.info
  for efs in \
    /dev/block/platform/13540000.dwmmc0/by-name/EFS \
    /dev/block/mmcblk0p3 \
    /dev/mmcblk0p3; do
    if [ -b "$efs" ] && mount -t ext4 -o ro "$efs" /newroot/efs 2>/dev/null; then
      echo "[PortixOS initramfs] Mounted /efs from $efs" > /dev/kmsg 2>/dev/null || true
      break
    fi
  done
  mount --move /dev /newroot/dev
  mount --move /proc /newroot/proc
  mount --move /sys /newroot/sys
  exec switch_root /newroot /sbin/init
fi

# Failsafe rescue shell over USB RNDIS
setup_usb_net
echo "[PortixOS initramfs] Rootfs not found — rescue telnetd active on 172.16.42.1:23" > /dev/kmsg 2>/dev/null || true
telnetd -b 172.16.42.1 -p 23 -l /bin/sh 2>/dev/null || true
while true; do
  /bin/sh
  sleep 1
done
EOF
chmod 0755 "$INITRD/init"

(cd "$INITRD" && find . -print0 | cpio --null -o --format=newc 2>/dev/null | gzip -9 > "$OUT/initramfs-portix.cpio.gz")

echo "[4/4] Re-tarring portix-os-rootfs.tar.gz and re-packing portix-os-boot.img..."
tar -C "$ROOTFS" -czf "$OUT/portix-os-rootfs.tar.gz" .
# Use stock-like cmdline preserving hardware params & permissive selinux
CMDLINE="console=null androidboot.hardware=samsungexynos7570 androidboot.selinux=permissive clk_ignore_unused selinux=0" \
  bash "$SCRIPT_DIR/04-pack-bootimg.sh"

ls -lh "$OUT/initramfs-portix.cpio.gz" "$OUT/portix-os-rootfs.tar.gz" "$OUT/portix-os-boot.img"
echo "[OK] Ready for zero-wipe deploy to SM-G570F!"
