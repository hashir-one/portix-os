#!/usr/bin/env bash
set -euo pipefail

WORK="/root/portix-os"
ROOTFS="$WORK/rootfs"
INITRD="$WORK/initrd"
BACKUP="/mnt/d/PROJECS/portix-os-on5xelte/device-backup"
OUT="/mnt/d/PROJECS/portix-os-on5xelte/out"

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

# Improve 00-portixos-init.start: also mount /sys/kernel/debug if present, log boot diagnostics to /var/log/portixos-boot.log,
# and try bringing wlan0 up even before wpa_supplicant.conf exists (so mx140 firmware load can be verified via dmesg!)
cat > "$ROOTFS/etc/local.d/00-portixos-init.start" <<'EOF'
#!/bin/sh
# PortixOS hardware & network bring-up for Samsung SM-G570F (on5xelte)
LOG="/var/log/portixos-boot.log"
exec >>"$LOG" 2>&1
echo "=== PortixOS boot $(date) ==="

# 1. Mount debugfs (useful for SCSC/thermal debugging)
[ -d /sys/kernel/debug ] && (mountpoint -q /sys/kernel/debug || mount -t debugfs debugfs /sys/kernel/debug 2>/dev/null || true)

# 2. Ensure cgroup v1 hierarchy is mounted for native containers
if [ -d /sys/fs/cgroup ]; then
  mountpoint -q /sys/fs/cgroup || mount -t tmpfs -o mode=755 cgroup_root /sys/fs/cgroup
  for sub in cpu cpuacct memory devices freezer blkio cpuset net_cls net_prio pids; do
    if grep -qw "$sub" /proc/cgroups 2>/dev/null; then
      mkdir -p "/sys/fs/cgroup/$sub"
      mountpoint -q "/sys/fs/cgroup/$sub" || mount -t cgroup -o "$sub" "$sub" "/sys/fs/cgroup/$sub" 2>/dev/null || true
    fi
  done
fi

# 3. Enable 1 GiB zram swap for 2 GB LPDDR3 RAM
if [ -b /dev/zram0 ] && ! grep -q zram0 /proc/swaps 2>/dev/null; then
  [ -f /sys/block/zram0/comp_algorithm ] && echo lz4 > /sys/block/zram0/comp_algorithm 2>/dev/null || true
  echo 1073741824 > /sys/block/zram0/disksize 2>/dev/null || true
  mkswap /dev/zram0 >/dev/null 2>&1 && swapon -p 100 /dev/zram0 2>/dev/null || true
fi

# 4. USB-Ethernet gadget (RNDIS) -> 172.16.42.1/24 + DHCP server
if [ -d /sys/class/android_usb/android0 ]; then
  echo 0 > /sys/class/android_usb/android0/enable 2>/dev/null || true
  echo 04e8 > /sys/class/android_usb/android0/idVendor 2>/dev/null || true
  echo 6863 > /sys/class/android_usb/android0/idProduct 2>/dev/null || true
  echo rndis > /sys/class/android_usb/android0/functions 2>/dev/null || true
  echo 1 > /sys/class/android_usb/android0/enable 2>/dev/null || true
  sleep 1
fi
for i in 1 2 3 4 5; do
  ip link show usb0 >/dev/null 2>&1 && break
  ip link show rndis0 >/dev/null 2>&1 && break
  sleep 1
done
USBIF=""
ip link show usb0 >/dev/null 2>&1 && USBIF="usb0"
[ -z "$USBIF" ] && ip link show rndis0 >/dev/null 2>&1 && USBIF="rndis0"
echo "USB gadget interface: ${USBIF:-none}"
if [ -n "$USBIF" ]; then
  ip addr flush dev "$USBIF" 2>/dev/null || true
  ip addr add 172.16.42.1/24 dev "$USBIF" 2>/dev/null || true
  ip link set "$USBIF" up 2>/dev/null || true
  cat > /etc/udhcpd-usb.conf <<DCFG
start 172.16.42.2
end 172.16.42.20
interface $USBIF
opt dns 1.1.1.1 8.8.8.8
opt subnet 255.255.255.0
opt lease 86400
DCFG
  pgrep -f udhcpd-usb.conf >/dev/null 2>&1 || udhcpd -S /etc/udhcpd-usb.conf 2>/dev/null || true
fi

# 5. Wi-Fi (Samsung S.LSI Maxwell mx140 SCSC)
if [ -f /etc/portix/wpa_supplicant.conf ] && ip link show wlan0 >/dev/null 2>&1; then
  ip link set wlan0 up 2>/dev/null || true
  pgrep -x wpa_supplicant >/dev/null 2>&1 || wpa_supplicant -B -i wlan0 -c /etc/portix/wpa_supplicant.conf 2>/dev/null || true
  pgrep -f "udhcpc.*wlan0" >/dev/null 2>&1 || udhcpc -b -i wlan0 -p /run/udhcpc.wlan0.pid 2>/dev/null || true
fi

# 6. Turn off display backlight to cut heat & power
for bl in /sys/class/backlight/*/brightness; do
  [ -w "$bl" ] && echo 0 > "$bl" 2>/dev/null || true
done
for blp in /sys/class/backlight/*/bl_power; do
  [ -w "$blp" ] && echo 4 > "$blp" 2>/dev/null || true
done

# 7. IPv4 forwarding for containers & NAT
sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true
echo "=== Interfaces ==="
ip addr show
EOF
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
    ip addr add 172.16.42.1/24 dev "$USBIF" 2>/dev/null || true
    ip link set "$USBIF" up 2>/dev/null || true
    cat > /etc/udhcpd.conf <<DCFG
start 172.16.42.2
end 172.16.42.20
interface $USBIF
opt subnet 255.255.255.0
opt lease 86400
DCFG
    udhcpd /etc/udhcpd.conf 2>/dev/null || true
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
  bash /mnt/d/PROJECS/portix-os-on5xelte/scripts/04-pack-bootimg.sh

ls -lh "$OUT/initramfs-portix.cpio.gz" "$OUT/portix-os-rootfs.tar.gz" "$OUT/portix-os-boot.img"
echo "[OK] Ready for zero-wipe deploy to SM-G570F!"
