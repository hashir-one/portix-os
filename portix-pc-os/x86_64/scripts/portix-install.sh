#!/bin/sh
# PortixOS PC safe disk installer backend (invoked by portixos-pc-ui --mode=installer or CLI)
# Usage: portix-install --disk /dev/sda --scheme mbr|gpt --hostname portix-pc --lid server
# Streams JSON progress lines to stdout so the graphical installer shows live % & stages.
set -eu

DISK=""
SCHEME="mbr" # mbr (BIOS + UEFI, Toshiba A505 default!) | gpt (UEFI only)
HOSTNAME="portix-pc"
LID="server"
SQUASH="/run/live/portix-pc-rootfs.squashfs"

while [ $# -gt 0 ]; do
    case "$1" in
        --disk) DISK="$2"; shift 2 ;;
        --scheme) SCHEME="$2"; shift 2 ;;
        --hostname) HOSTNAME="$2"; shift 2 ;;
        --lid) LID="$2"; shift 2 ;;
        --squash) SQUASH="$2"; shift 2 ;;
        *) shift ;;
    esac
done

emit() {
    printf '{"pct":%d,"stage":"%s"}\n' "$1" "$2"
}

die() {
    printf '{"pct":0,"stage":"ERROR","error":"%s"}\n' "$1"
    exit 1
}

[ -b "$DISK" ] || die "Invalid target disk: $DISK"
[ -f "$SQUASH" ] || die "Missing live rootfs squashfs: $SQUASH"

# Hard safety guard: NEVER allow installing onto the live boot medium
LIVE_SRC="$(findmnt -n -o SOURCE /run/live 2>/dev/null || findmnt -n -o SOURCE / 2>/dev/null || true)"
case "$LIVE_SRC" in
    "${DISK}"*) die "REFUSED: $DISK is the active boot media!" ;;
esac

emit 8 "Unmounting existing partitions on $DISK..."
for mp in $(lsblk -ln -o MOUNTPOINT "$DISK" 2>/dev/null | grep -v '^$'); do
    umount -f "$mp" 2>/dev/null || true
done
swapoff -a 2>/dev/null || true

emit 16 "Wiping partition headers & creating $SCHEME layout..."
dd if=/dev/zero of="$DISK" bs=1M count=2 status=none 2>/dev/null || true
if [ "$SCHEME" = "gpt" ]; then
    parted -s "$DISK" mklabel gpt
    parted -s "$DISK" mkpart BOOT fat32 1MiB 513MiB
    parted -s "$DISK" set 1 esp on
    parted -s "$DISK" mkpart PORTIX_ROOT ext4 513MiB 100%
else
    # Classic Legacy BIOS + UEFI dual-compatible MBR aligned at 1 MiB (LBA 2048)
    parted -s "$DISK" mklabel msdos
    parted -s "$DISK" mkpart primary fat32 1MiB 513MiB
    parted -s "$DISK" set 1 boot on
    parted -s "$DISK" mkpart primary ext4 513MiB 100%
fi
partprobe "$DISK" 2>/dev/null || sleep 1

case "$DISK" in
    *nvme*|*mmcblk*) P1="${DISK}p1"; P2="${DISK}p2" ;;
    *) P1="${DISK}1"; P2="${DISK}2" ;;
esac

emit 28 "Formatting P1 (FAT32 BOOT) & P2 (ext4 PORTIX_ROOT)..."
mkfs.vfat -F 32 -n BOOT "$P1" >/dev/null
mkfs.ext4 -F -L PORTIX_ROOT "$P2" >/dev/null

emit 40 "Mounting target partitions..."
TGT="/mnt/portix-install"
mkdir -p "$TGT"
mount "$P2" "$TGT"
mkdir -p "$TGT/boot"
mount "$P1" "$TGT/boot"

emit 50 "Extracting PortixOS PC rootfs (this takes ~25-60s)..."
unsquashfs -f -d "$TGT" "$SQUASH" >/dev/null

emit 75 "Configuring hostname, fstab, and laptop lid policy..."
rm -f "$TGT/etc/portix/.live-iso" "$TGT/etc/portix/.needs-resize"
echo "$HOSTNAME" > "$TGT/etc/hostname"
echo "$LID" > "$TGT/etc/portix/lid-policy"
UUID_P1="$(blkid -s UUID -o value "$P1")"
UUID_P2="$(blkid -s UUID -o value "$P2")"
cat > "$TGT/etc/fstab" <<EOF
UUID=$UUID_P2  /      ext4  defaults,noatime  0 1
UUID=$UUID_P1  /boot  vfat  defaults,umask=0077  0 2
EOF
cp -f /boot/vmlinuz-lts /boot/initramfs-lts "$TGT/boot/" 2>/dev/null || \
    cp -f /run/live/vmlinuz-lts /run/live/initramfs-lts "$TGT/boot/"

emit 86 "Installing dual GRUB bootloader ($SCHEME)..."
for d in dev proc sys run; do mount --bind "/$d" "$TGT/$d"; done
if [ "$SCHEME" = "mbr" ]; then
    chroot "$TGT" grub-install --target=i386-pc --recheck "$DISK" >/dev/null 2>&1 || die "GRUB BIOS install failed"
fi
if [ -d "$TGT/usr/lib/grub/x86_64-efi" ]; then
    chroot "$TGT" grub-install --target=x86_64-efi --efi-directory=/boot --removable --no-nvram >/dev/null 2>&1 || true
fi
cat > "$TGT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
menuentry "PortixOS PC ($HOSTNAME)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz-lts root=UUID=$UUID_P2 rootwait rw quiet
    initrd /initramfs-lts
}
menuentry "PortixOS PC (Safe Console / Recovery)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz-lts root=UUID=$UUID_P2 rootwait rw single
    initrd /initramfs-lts
}
EOF
for d in run sys proc dev; do umount "$TGT/$d" 2>/dev/null || true; done

emit 96 "Flushing buffers to disk..."
sync
umount "$TGT/boot" 2>/dev/null || true
umount "$TGT" 2>/dev/null || true

emit 100 "Installation complete! Remove USB media and reboot."
