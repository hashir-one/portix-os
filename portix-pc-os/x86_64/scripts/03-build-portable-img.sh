#!/usr/bin/env bash
# Mode 2: Builds Portable Persistent USB Disk Image (portix-os-pc-x86_64-portable-<ver>.img.xz)
# Layout (exact contract matching Portix Studio v1.0.0 & portix-pc-os/x86_64/image.json):
#   MBR (DOS) aligned at 1 MiB (LBA 2048)
#   P1: BOOT        (FAT32, 512 MiB, Active 0x80) -> GRUB i386-pc + BOOTX64.EFI + kernel + seed template
#   P2: PORTIX_DATA (ext4, ~1.9 GiB initial)      -> Complete Alpine rootfs + .needs-resize (auto-expands!)
# Boots natively on Toshiba Satellite A505 (Legacy BIOS/MBR ONLY) AND modern UEFI PCs!
set -euo pipefail

VERSION="${VERSION:-0.1.0}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PC_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT="$PC_ROOT/out"
REL="$OUT/release"
IMG_RAW="$OUT/portix-os-pc-x86_64-portable-${VERSION}.img"
IMG_XZ="$REL/portix-os-pc-x86_64-portable-${VERSION}.img.xz"
IMG_MB="${IMG_MB:-2800}"

for f in "$OUT/vmlinuz-lts" "$OUT/initramfs-lts" "$OUT/portix-pc-rootfs.tar.gz"; do
    [ -f "$f" ] || { echo "ERROR: missing $f (run 01-build-rootfs.sh first)" >&2; exit 1; }
done

mkdir -p "$REL"
rm -f "$IMG_RAW" "$IMG_XZ"

echo "[1/5] Creating ${IMG_MB} MB sparse raw disk image with MBR (LBA 2048, Active 0x80)..."
truncate -s "${IMG_MB}M" "$IMG_RAW"
parted -s "$IMG_RAW" mklabel msdos
parted -s "$IMG_RAW" mkpart primary fat32 1MiB 513MiB
parted -s "$IMG_RAW" set 1 boot on
parted -s "$IMG_RAW" mkpart primary ext4 513MiB 100%

LOOP="$(losetup --find --show --partscan "$IMG_RAW")"
MNT="/tmp/portix-pc-img-mnt"
cleanup() {
    umount -lf "$MNT/boot/efi" "$MNT/boot" "$MNT" 2>/dev/null || true
    losetup -d "$LOOP" 2>/dev/null || true
    rm -rf "$MNT"
}
trap cleanup EXIT
sleep 1

P1="${LOOP}p1"
P2="${LOOP}p2"
for _ in 1 2 3 4 5; do
    [ -b "$P1" ] && [ -b "$P2" ] && break
    partprobe "$LOOP" 2>/dev/null || true
    sleep 1
done
[ -b "$P1" ] && [ -b "$P2" ] || { echo "ERROR: loop partitions not created ($P1 $P2)" >&2; ls -la "${LOOP}"* || true; exit 1; }

echo "[2/5] Formatting P1 (FAT32 BOOT) & P2 (ext4 PORTIX_DATA)..."
mkfs.vfat -F 32 -n BOOT "$P1" >/dev/null
mkfs.ext4 -F -L PORTIX_DATA "$P2" >/dev/null

echo "[3/5] Extracting PortixOS PC rootfs into P2 & staging kernel + seed template into P1..."
mkdir -p "$MNT"
mount "$P2" "$MNT"
tar -C "$MNT" -xzf "$OUT/portix-pc-rootfs.tar.gz"
touch "$MNT/etc/portix/.needs-resize"
rm -f "$MNT/etc/portix/.live-iso"

UUID_P1="$(blkid -s UUID -o value "$P1")"
UUID_P2="$(blkid -s UUID -o value "$P2")"
cat > "$MNT/etc/fstab" <<EOF
UUID=$UUID_P2  /      ext4  defaults,noatime  0 1
UUID=$UUID_P1  /boot  vfat  defaults,umask=0077  0 2
EOF

mkdir -p "$MNT/boot"
mount "$P1" "$MNT/boot"
cp -f "$OUT/vmlinuz-lts" "$MNT/boot/vmlinuz-lts"
cp -f "$OUT/initramfs-lts" "$MNT/boot/initramfs-lts"

cat > "$MNT/boot/portix-seed.env.example" <<'EOF'
# Rename to portix-seed.env to pre-configure first boot from Windows!
PORTIX_HOSTNAME="toshiba-a505"
PORTIX_WIFI_SSID=""
PORTIX_WIFI_PSK=""
EOF

echo "[4/5] Installing dual GRUB2 (Legacy BIOS i386-pc MBR + UEFI BOOTX64.EFI)..."
mkdir -p "$MNT/boot/grub" "$MNT/boot/EFI/BOOT"
# Legacy BIOS MBR + post-MBR gap (mandatory for Toshiba Satellite A505!)
grub-install --target=i386-pc --boot-directory="$MNT/boot" --force --no-floppy "$LOOP" 2>&1 | tail -n 5
# UEFI removable bootloader (for modern UEFI PCs & VMs)
if [ -d /usr/lib/grub/x86_64-efi ]; then
    grub-install --target=x86_64-efi --efi-directory="$MNT/boot" --boot-directory="$MNT/boot" --removable --no-nvram --force 2>&1 | tail -n 5 || true
fi

cat > "$MNT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0

menuentry "PortixOS PC ${VERSION} (Portable USB)" {
    search --no-floppy --fs-uuid --set=root ${UUID_P1}
    linux /vmlinuz-lts root=UUID=${UUID_P2} rootfstype=ext4 rootwait rw modules=sd-mod,ahci,mptspi,vmw_pvscsi,nvme,usb-storage,uas,ext4,vfat,i915,vmwgfx loglevel=3 vt.global_cursor_default=0
    initrd /initramfs-lts
}

menuentry "PortixOS PC ${VERSION} (Safe VGA / nomodeset)" {
    search --no-floppy --fs-uuid --set=root ${UUID_P1}
    linux /vmlinuz-lts root=UUID=${UUID_P2} rootfstype=ext4 rootwait rw modules=sd-mod,ahci,mptspi,vmw_pvscsi,nvme,usb-storage,uas,ext4,vfat nomodeset
    initrd /initramfs-lts
}

menuentry "PortixOS PC ${VERSION} (Recovery Shell)" {
    search --no-floppy --fs-uuid --set=root ${UUID_P1}
    linux /vmlinuz-lts root=UUID=${UUID_P2} rootfstype=ext4 rootwait rw modules=sd-mod,ahci,mptspi,vmw_pvscsi,nvme,usb-storage,uas,ext4,vfat single
    initrd /initramfs-lts
}
EOF

sync
cleanup
trap - EXIT

echo "[5/5] Compressing to .img.xz (keeping raw .img for VMware testing)..."
xz -T0 -6 -c "$IMG_RAW" > "$IMG_XZ"
ls -lh "$IMG_RAW" "$IMG_XZ"
(cd "$REL" && sha256sum "$(basename "$IMG_XZ")" >> SHA256SUMS.txt)
echo "[OK] Mode 2 Portable Persistent USB ready: $IMG_XZ"
