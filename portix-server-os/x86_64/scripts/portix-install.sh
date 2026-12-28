#!/bin/sh
# PortixOS Server Debian 12 disk installer backend (invoked by portixosd /api/installer/start)
# Streams JSON progress lines to stdout: {"pct":50,"stage":"..."}
set -eu

DISK=""
SCHEME="mbr"
HOSTNAME="portix-server"
LID="server"
TZ="Asia/Kolkata"
PROFILE="full"
KEYMAP="us"
PW_FILE=""
GW_MODE="host"
SQUASH="/run/live/medium/live/filesystem.squashfs"

while [ $# -gt 0 ]; do
    case "$1" in
        --disk) DISK="$2"; shift 2 ;;
        --scheme) SCHEME="$2"; shift 2 ;;
        --hostname) HOSTNAME="$2"; shift 2 ;;
        --lid) LID="$2"; shift 2 ;;
        --tz) TZ="$2"; shift 2 ;;
        --profile) PROFILE="$2"; shift 2 ;;
        --keymap) KEYMAP="$2"; shift 2 ;;
        --password-file) PW_FILE="$2"; shift 2 ;;
        --gw-mode) GW_MODE="$2"; shift 2 ;;
        --squash) SQUASH="$2"; shift 2 ;;
        *) shift ;;
    esac
done

emit() { printf '{"pct":%d,"stage":"%s"}\n' "$1" "$2"; }
die()  { printf '{"pct":0,"stage":"ERROR","error":"%s"}\n' "$1"; exit 1; }

[ -b "$DISK" ] || die "Invalid target disk: $DISK"
if [ ! -f "$SQUASH" ]; then
    for cand in /run/live/medium/live/filesystem.squashfs /lib/live/mount/medium/live/filesystem.squashfs /live/filesystem.squashfs; do
        [ -f "$cand" ] && { SQUASH="$cand"; break; }
    done
fi
[ -f "$SQUASH" ] || die "Live rootfs squashfs not found: $SQUASH"

# Hard guard: never overwrite active live/boot media
for mp in /run/live/medium /lib/live/mount/medium / /boot; do
    SRC="$(findmnt -n -o SOURCE "$mp" 2>/dev/null || true)"
    case "$SRC" in
        "${DISK}"*) die "REFUSED: $DISK is the active boot media ($mp)!" ;;
    esac
done

TGT="/mnt/portix-install"
cleanup_mounts() {
    for d in run sys proc dev boot; do
        umount -lf "$TGT/$d" 2>/dev/null || true
    done
    umount -lf "$TGT" 2>/dev/null || true
}
trap cleanup_mounts EXIT

emit 8 "Unmounting existing partitions on $DISK..."
cleanup_mounts
for mp in $(lsblk -ln -o MOUNTPOINT "$DISK" 2>/dev/null | grep -v '^$' || true); do
    umount -lf "$mp" 2>/dev/null || true
done
# Only disable swap partitions belonging to $DISK — never zram0 (swapoff -a triggers OOM on 2 GB VMs!)
for sw in $(awk -v d="$DISK" 'NR>1 && index($1, d)==1 {print $1}' /proc/swaps 2>/dev/null || true); do
    swapoff "$sw" 2>/dev/null || true
done
sleep 1

emit 16 "Creating $SCHEME partition table on $DISK..."
command -v wipefs >/dev/null 2>&1 && wipefs -a "$DISK" >/dev/null 2>&1 || true
command -v sgdisk >/dev/null 2>&1 && sgdisk -Z "$DISK" >/dev/null 2>&1 || true
dd if=/dev/zero of="$DISK" bs=1M count=2 status=none 2>/dev/null || true
if [ "$SCHEME" = "gpt" ]; then
    parted -s "$DISK" mklabel gpt
    parted -s "$DISK" mkpart BIOS_GRUB 1MiB 3MiB
    parted -s "$DISK" set 1 bios_grub on
    parted -s "$DISK" mkpart BOOT fat32 3MiB 515MiB
    parted -s "$DISK" set 2 esp on
    parted -s "$DISK" mkpart PORTIX_ROOT ext4 515MiB 100%
    B_IDX=2; R_IDX=3
else
    parted -s "$DISK" mklabel msdos
    parted -s "$DISK" mkpart primary fat32 1MiB 513MiB
    parted -s "$DISK" set 1 boot on
    parted -s "$DISK" mkpart primary ext4 513MiB 100%
    B_IDX=1; R_IDX=2
fi
partprobe "$DISK" 2>/dev/null || true
sleep 1

case "$DISK" in
    *nvme*|*mmcblk*) P1="${DISK}p${B_IDX}"; P2="${DISK}p${R_IDX}" ;;
    *) P1="${DISK}${B_IDX}"; P2="${DISK}${R_IDX}" ;;
esac

for _ in 1 2 3 4 5; do
    [ -b "$P1" ] && [ -b "$P2" ] && break
    partprobe "$DISK" 2>/dev/null || true
    udevadm settle 2>/dev/null || true
    sleep 1
done
[ -b "$P1" ] && [ -b "$P2" ] || die "Partitions $P1 / $P2 did not appear after partitioning"

emit 26 "Formatting BOOT (FAT32) & PORTIX_ROOT (ext4)..."
mkfs.vfat -F 32 -n BOOT "$P1" >/dev/null
mkfs.ext4 -F -L PORTIX_ROOT "$P2" >/dev/null

emit 38 "Extracting Debian 12 PortixOS Server system (takes ~45-90s)..."
mkdir -p "$TGT"
mount "$P2" "$TGT"
if ! unsquashfs -f -d "$TGT" "$SQUASH" >/tmp/portix-unsquash.log 2>&1; then
    ERR_TAIL="$(tail -n 3 /tmp/portix-unsquash.log 2>/dev/null | tr '\n\"' '  ' | cut -c1-180)"
    die "Extraction failed: ${ERR_TAIL:-unknown error}"
fi

emit 72 "Configuring kernel, identity, account, timezone & lid care..."
mkdir -p "$TGT/boot"
mount "$P1" "$TGT/boot"
KERNEL_DIR="$(dirname "$SQUASH")"
cp -f "$KERNEL_DIR/vmlinuz" "$TGT/boot/vmlinuz"
cp -f "$KERNEL_DIR/initrd.img" "$TGT/boot/initrd.img"

rm -f "$TGT/etc/portix/.live-iso" "$TGT/etc/portix/.needs-resize"
CLEAN_HN="$(printf '%s' "$HOSTNAME" | tr -cd 'A-Za-z0-9-' | cut -c1-32)"
[ -z "$CLEAN_HN" ] && CLEAN_HN="portix-server"
echo "$CLEAN_HN" > "$TGT/etc/hostname"
sed -i "s|portix-server|$CLEAN_HN|g" "$TGT/etc/hosts" 2>/dev/null || true
echo "$LID" > "$TGT/etc/portix/lid-policy"
echo "$KEYMAP" > "$TGT/etc/portix/keymap"
echo "$GW_MODE" > "$TGT/etc/portix/initial-gw-mode"
touch "$TGT/etc/portix/.setup-done"

if [ -n "$TZ" ] && [ -f "$TGT/usr/share/zoneinfo/$TZ" ]; then
    ln -sf "/usr/share/zoneinfo/$TZ" "$TGT/etc/localtime"
    echo "$TZ" > "$TGT/etc/timezone"
fi
if [ -n "$PW_FILE" ] && [ -f "$PW_FILE" ]; then
    PW="$(cat "$PW_FILE")"
    printf 'root:%s\n' "$PW" | chroot "$TGT" chpasswd >/dev/null 2>&1 || true
fi
if [ "$PROFILE" = "minimal" ]; then
    for s in docker nginx mariadb; do
        rm -f "$TGT/etc/systemd/system/multi-user.target.wants/${s}.service"
    done
fi

UUID_P1="$(blkid -s UUID -o value "$P1")"
UUID_P2="$(blkid -s UUID -o value "$P2")"
cat > "$TGT/etc/fstab" <<EOF
UUID=$UUID_P2  /      ext4  defaults,noatime  0 1
UUID=$UUID_P1  /boot  vfat  defaults,umask=0077  0 2
EOF

emit 86 "Installing dual GRUB2 bootloader ($SCHEME: Legacy BIOS + UEFI)..."
mkdir -p "$TGT/var/log/portix"
for d in dev proc sys run; do mount --bind "/$d" "$TGT/$d"; done
chroot "$TGT" grub-install --target=i386-pc --recheck "$DISK" >>"$TGT/var/log/portix/install.log" 2>&1 || die "GRUB BIOS install failed"
if [ -d "$TGT/usr/lib/grub/x86_64-efi" ]; then
    chroot "$TGT" grub-install --target=x86_64-efi --efi-directory=/boot --removable --no-nvram >>"$TGT/var/log/portix/install.log" 2>&1 || true
fi
cat > "$TGT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
menuentry "PortixOS Server ($CLEAN_HN)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw quiet loglevel=3 vt.global_cursor_default=0
    initrd /initrd.img
}
menuentry "PortixOS Server (Safe VGA / Software Wayland)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw nomodeset portix_pixman=1
    initrd /initrd.img
}
menuentry "PortixOS Server (Recovery Shell)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw single
    initrd /initrd.img
}
EOF
for d in run sys proc dev; do umount "$TGT/$d" 2>/dev/null || true; done

emit 96 "Flushing buffers to disk..."
sync
cleanup_mounts
trap - EXIT

emit 100 "Installation complete! Remove installer media and restart."
