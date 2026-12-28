#!/usr/bin/env bash
# Mode 1: Builds hybrid isohybrid BIOS + UEFI Installer ISO (portix-os-pc-x86_64-<ver>.iso)
# Boots on Toshiba Satellite A505 (Legacy BIOS/MBR) AND modern UEFI PCs/VMs!
set -euo pipefail

VERSION="${VERSION:-0.1.0}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PC_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT="$PC_ROOT/out"
REL="$OUT/release"
STAGE="/tmp/portix-pc-iso-stage"
ISO_NAME="portix-os-pc-x86_64-${VERSION}.iso"

for f in "$OUT/vmlinuz-lts" "$OUT/initramfs-lts" "$OUT/portix-pc-rootfs.squashfs"; do
    [ -f "$f" ] || { echo "ERROR: missing $f (run 01-build-rootfs.sh first)" >&2; exit 1; }
done

rm -rf "$STAGE"
mkdir -p "$STAGE/boot/grub" "$STAGE/live" "$REL"

# Build tiny live-boot initramfs overlay that mounts the ISO CD/USB and unpacks SquashFS into tmpfs
echo "[1/3] Staging kernel, live SquashFS, live-boot initramfs overlay, and GRUB dual BIOS+UEFI config..."
cp -f "$OUT/vmlinuz-lts" "$STAGE/boot/vmlinuz-lts"
cp -f "$OUT/portix-pc-rootfs.squashfs" "$STAGE/live/portix-pc-rootfs.squashfs"

# Build a custom live-boot initramfs overlay wrapping Alpine's initramfs so kernel boots
# straight from CD/USB label=PORTIX_PC -> SquashFS + tmpfs overlay -> switch_root -> OpenRC GUI Installer!
LIVE_RD="/tmp/portix-live-rd"
rm -rf "$LIVE_RD"
mkdir -p "$LIVE_RD"
(cd "$LIVE_RD" && gzip -dc "$OUT/initramfs-lts" | cpio -idmu >/dev/null 2>&1)
mv -f "$LIVE_RD/init" "$LIVE_RD/init.alpine" 2>/dev/null || true
cat > "$LIVE_RD/init" <<'LIVEINIT'
#!/bin/sh
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev 2>/dev/null || true
mkdir -p /media/live /ro /rw /newroot

# Load storage/fs/GPU drivers quickly for BIOS CD/USB & UEFI boot
for m in ahci libahci sd_mod sr_mod usb-storage uas virtio_blk virtio_pci isofs squashfs overlay loop vfat ext4; do
    modprobe "$m" 2>/dev/null || true
done

# Wait up to 12s for ISO medium (CD or USB pendrive labeled PORTIX_PC)
FOUND=""
i=0
while [ "$i" -lt 24 ]; do
    for dev in /dev/sr* /dev/sd* /dev/nvme* /dev/vd*; do
        [ -b "$dev" ] || continue
        if mount -o ro "$dev" /media/live 2>/dev/null; then
            if [ -f /media/live/live/portix-pc-rootfs.squashfs ]; then
                FOUND="$dev"
                break
            fi
            umount /media/live 2>/dev/null || true
        fi
    done
    [ -n "$FOUND" ] && break
    sleep 0.5
    i=$((i + 1))
done

if [ -z "$FOUND" ]; then
    echo "PortixOS PC Live: could not locate live/portix-pc-rootfs.squashfs — dropping to shell."
    exec /bin/sh
fi

mount -t squashfs -o ro,loop /media/live/live/portix-pc-rootfs.squashfs /ro
mount -t tmpfs -o size=75% tmpfs /rw
mkdir -p /rw/upper /rw/work
mount -t overlay overlay -o lowerdir=/ro,upperdir=/rw/upper,workdir=/rw/work /newroot

# Pass live SquashFS + kernel + initrd into /newroot/media/live so mounts survive switch_root
mkdir -p /newroot/media/live /newroot/run /newroot/etc/portix
mount --move /media/live /newroot/media/live 2>/dev/null || cp -f /media/live/live/portix-pc-rootfs.squashfs /newroot/media/live/
if [ -d /newroot/media/live/live ]; then
    ln -sfn /media/live/live /newroot/run/live
else
    ln -sfn /media/live /newroot/run/live
fi
if ! grep -q 'portix_try=1' /proc/cmdline; then
    touch /newroot/etc/portix/.live-iso
fi
mkdir -p /newroot/boot
cp -f /newroot/media/live/boot/vmlinuz-lts /newroot/boot/vmlinuz-lts 2>/dev/null || true
cp -f /newroot/media/live/boot/initramfs-lts /newroot/boot/initramfs-lts 2>/dev/null || true

mount --move /dev /newroot/dev 2>/dev/null || true
mount --move /proc /newroot/proc 2>/dev/null || true
mount --move /sys /newroot/sys 2>/dev/null || true
exec switch_root /newroot /sbin/init
LIVEINIT
chmod 0755 "$LIVE_RD/init"
(cd "$LIVE_RD" && find . | cpio -H newc -o 2>/dev/null | gzip -6 > "$STAGE/boot/initramfs-live")
cp -f "$OUT/initramfs-lts" "$STAGE/boot/initramfs-lts"
rm -rf "$LIVE_RD"

cat > "$STAGE/boot/grub/grub.cfg" <<EOF
set timeout=5
set default=0

menuentry "Install PortixOS PC ${VERSION} (Graphical Installer)" {
    linux /boot/vmlinuz-lts modules=loop,squashfs,sd-mod,usb-storage,ahci,i915 quiet portix_live=1
    initrd /boot/initramfs-live
}

menuentry "Try PortixOS PC ${VERSION} Live (RAM Mode)" {
    linux /boot/vmlinuz-lts modules=loop,squashfs,sd-mod,usb-storage,ahci,i915 quiet portix_live=1 portix_try=1
    initrd /boot/initramfs-live
}

menuentry "PortixOS PC ${VERSION} (Safe VGA / nomodeset)" {
    linux /boot/vmlinuz-lts modules=loop,squashfs,sd-mod,usb-storage,ahci nomodeset portix_live=1
    initrd /boot/initramfs-live
}
EOF

echo "[2/3] Creating hybrid isohybrid ISO (GRUB i386-pc + x86_64-efi)..."
grub-mkrescue \
    -o "$REL/$ISO_NAME" \
    "$STAGE" \
    -- -volid "PORTIX_PC" 2>&1 | tail -n 15

echo "[3/3] Verifying ISO & writing checksum..."
rm -rf "$STAGE"
ls -lh "$REL/$ISO_NAME"
(cd "$REL" && sha256sum "$ISO_NAME" >> SHA256SUMS.txt)
echo "[OK] Mode 1 Installer ISO ready: $REL/$ISO_NAME"
