#!/usr/bin/env bash
# Mode 2: Builds Portable Persistent USB Disk Image (portix-os-server-x86_64-portable-<ver>.img.xz)
# Layout (exact contract matching Portix Studio InspectImage()):
#   MBR (DOS) aligned at 1 MiB (LBA 2048)
#   P1: BOOT        (FAT32, 512 MiB, Active 0x80) -> GRUB i386-pc + BOOTX64.EFI + kernel + seed template
#   P2: PORTIX_DATA (ext4, ~4.7 GiB initial)      -> Complete Debian 12 rootfs + .needs-resize (auto-expands!)
set -euo pipefail

VERSION="${VERSION:-1.0.0-alpha.7}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRV_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT="$SRV_ROOT/out"
REL="$OUT/release"
IMG_RAW="$OUT/portix-os-server-x86_64-portable-${VERSION}.img"
IMG_XZ="$REL/portix-os-server-x86_64-portable-${VERSION}.img.xz"
IMG_MB="${IMG_MB:-5200}"
MNT="$(mktemp -d /tmp/portix-server-img-mnt.XXXXXX)"
LOOP=""

for f in "$OUT/vmlinuz" "$OUT/initrd.img" "$OUT/portix-server-rootfs.tar.gz"; do
    [ -f "$f" ] || { echo "ERROR: missing $f (run 01-build-rootfs.sh first)" >&2; exit 1; }
done

mkdir -p "$REL"
rm -f "$IMG_RAW" "$IMG_XZ"

unmount_and_detach() {
    for d in "$MNT/boot/efi" "$MNT/boot" "$MNT"; do
        if mountpoint -q "$d" 2>/dev/null; then
            umount "$d" || umount -lf "$d" || true
        fi
    done
    if [ -n "$LOOP" ]; then
        losetup -d "$LOOP" 2>/dev/null || true
        LOOP=""
    fi
    rm -rf "$MNT"
}
cleanup() {
    unmount_and_detach
    rm -f "$IMG_RAW"
}
trap cleanup EXIT

echo "[1/5] Creating ${IMG_MB} MB sparse raw disk image with MBR (LBA 2048, Active 0x80)..."
truncate -s "${IMG_MB}M" "$IMG_RAW"
parted -s "$IMG_RAW" mklabel msdos
parted -s "$IMG_RAW" mkpart primary fat32 1MiB 513MiB
parted -s "$IMG_RAW" set 1 boot on
parted -s "$IMG_RAW" mkpart primary ext4 513MiB 100%

LOOP="$(losetup --find --show --partscan "$IMG_RAW")"
sleep 1

P1="${LOOP}p1"
P2="${LOOP}p2"
for _ in 1 2 3 4 5; do
    [ -b "$P1" ] && [ -b "$P2" ] && break
    partprobe "$LOOP" 2>/dev/null || true
    sleep 1
done
[ -b "$P1" ] && [ -b "$P2" ] || { echo "ERROR: loop partitions missing ($P1 $P2)" >&2; exit 1; }

echo "[2/5] Formatting P1 (FAT32 BOOT) & P2 (ext4 PORTIX_DATA)..."
mkfs.vfat -F 32 -n BOOT "$P1" >/dev/null
mkfs.ext4 -F -L PORTIX_DATA "$P2" >/dev/null

echo "[3/5] Extracting Debian 12 PortixOS Server rootfs into P2 & staging kernel + seed template..."
mount "$P2" "$MNT"
tar --xattrs --xattrs-include='*' --numeric-owner -C "$MNT" -xzf "$OUT/portix-server-rootfs.tar.gz"
touch "$MNT/etc/portix/.needs-resize"
rm -f "$MNT/etc/portix/.live-iso" "$MNT/etc/portix/.try-live"

UUID_P1="$(blkid -s UUID -o value "$P1")"
UUID_P2="$(blkid -s UUID -o value "$P2")"
cat > "$MNT/etc/fstab" <<EOF
UUID=$UUID_P2  /      ext4  defaults,noatime  0 1
UUID=$UUID_P1  /boot  vfat  defaults,umask=0077  0 2
EOF

mkdir -p "$MNT/boot"
mount "$P1" "$MNT/boot"
cp -f "$OUT/vmlinuz" "$MNT/boot/vmlinuz"
cp -f "$OUT/initrd.img" "$MNT/boot/initrd.img"

cat > "$MNT/boot/portix-seed.env.example" <<'EOF'
# Rename to portix-seed.env to pre-configure first boot from Windows!
PORTIX_HOSTNAME="portix-server"
PORTIX_TIMEZONE="Asia/Kolkata"
PORTIX_KEYMAP="us"
PORTIX_LID_POLICY="server"
PORTIX_ROOT_PASS=""
PORTIX_WIFI_SSID=""
PORTIX_WIFI_PSK=""
PORTIX_WIFI_SSID2=""
PORTIX_WIFI_PSK2=""
EOF

echo "[4/5] Installing dual GRUB2 (Legacy BIOS i386-pc MBR + UEFI BOOTX64.EFI)..."
mkdir -p "$MNT/boot/grub" "$MNT/boot/EFI/BOOT"
grub-install --target=i386-pc --boot-directory="$MNT/boot" --force --no-floppy "$LOOP" 2>&1 | tail -n 5
if [ -d /usr/lib/grub/x86_64-efi ]; then
    grub-install --target=x86_64-efi --efi-directory="$MNT/boot" --boot-directory="$MNT/boot" --removable --no-nvram --force 2>&1 | tail -n 5
else
    echo "ERROR: /usr/lib/grub/x86_64-efi missing; cannot install UEFI bootloader" >&2
    exit 1
fi

cat > "$MNT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0

menuentry "PortixOS Server ${VERSION} (Portable USB)" {
    search --no-floppy --fs-uuid --set=root ${UUID_P1}
    linux /vmlinuz root=UUID=${UUID_P2} rootfstype=ext4 rootwait rw quiet splash loglevel=0 udev.log_level=0 vt.global_cursor_default=0 plymouth.ignore-serial-consoles
    initrd /initrd.img
}

menuentry "PortixOS Server ${VERSION} (Verbose / Safe VGA)" {
    search --no-floppy --fs-uuid --set=root ${UUID_P1}
    linux /vmlinuz root=UUID=${UUID_P2} rootfstype=ext4 rootwait rw nomodeset loglevel=4
    initrd /initrd.img
}

menuentry "PortixOS Server ${VERSION} (Recovery Shell)" {
    search --no-floppy --fs-uuid --set=root ${UUID_P1}
    linux /vmlinuz root=UUID=${UUID_P2} rootfstype=ext4 rootwait rw single
    initrd /initrd.img
}
EOF

# Flush & strictly verify unmount BEFORE compressing raw image!
sync
umount "$MNT/boot"
umount "$MNT"
mountpoint -q "$MNT" && { echo "ERROR: $MNT still mounted before xz compression" >&2; exit 1; }
losetup -d "$LOOP"
LOOP=""
rm -rf "$MNT"

echo "[5/5] Compressing to .img.xz..."
xz -T0 -6 -c "$IMG_RAW" > "$IMG_XZ"
ls -lh "$IMG_RAW" "$IMG_XZ"
rm -f "$IMG_RAW"
trap - EXIT
(cd "$REL" && sha256sum "$(basename "$IMG_XZ")" > SHA256SUMS.txt)
echo "[OK] Mode 2 Portable Persistent USB ready: $IMG_XZ"
