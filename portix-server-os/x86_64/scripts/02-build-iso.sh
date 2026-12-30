#!/usr/bin/env bash
# Mode 1: Builds hybrid isohybrid BIOS + UEFI Installer ISO (portix-os-server-x86_64-<ver>.iso)
# Uses official Debian live-boot + single cdboot.img MBR 0x80 active + embedded UEFI BOOTX64.EFI config.
set -euo pipefail

VERSION="${VERSION:-1.0.0-alpha.7}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRV_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT="$SRV_ROOT/out"
REL="$OUT/release"
STAGE="$(mktemp -d /tmp/portix-server-iso-stage.XXXXXX)"
EFI_IMG="$(mktemp /tmp/portix-server-efi.XXXXXX.img)"
EARLY_CFG="$(mktemp /tmp/portix-grub-early.XXXXXX.cfg)"
ISO_NAME="portix-os-server-x86_64-${VERSION}.iso"

cleanup() {
    rm -rf "$STAGE" "$EFI_IMG" "$EARLY_CFG"
}
trap cleanup EXIT

for f in "$OUT/vmlinuz" "$OUT/initrd.img" "$OUT/filesystem.squashfs"; do
    [ -f "$f" ] || { echo "ERROR: missing $f (run 01-build-rootfs.sh first)" >&2; exit 1; }
done

mkdir -p "$STAGE/boot/grub" "$STAGE/live" "$STAGE/EFI/BOOT" "$REL"

echo "[1/3] Staging Debian 12 live kernel, initrd, squashfs & GRUB dual BIOS+UEFI config..."
cp -f "$OUT/vmlinuz" "$STAGE/live/vmlinuz"
cp -f "$OUT/initrd.img" "$STAGE/live/initrd.img"
cp -f "$OUT/filesystem.squashfs" "$STAGE/live/filesystem.squashfs"

cat > "$STAGE/boot/grub/grub.cfg" <<EOF
set timeout=5
set default=0
search --no-floppy --set=root --label PORTIX_SRV

menuentry "Install PortixOS Server ${VERSION} (Graphical Installer)" {
    linux /live/vmlinuz boot=live components noprompt quiet splash loglevel=0 udev.log_level=0 vt.global_cursor_default=0 plymouth.ignore-serial-consoles portix_installer=1
    initrd /live/initrd.img
}

menuentry "Try PortixOS Server ${VERSION} Live (All-in-One RAM Mode)" {
    linux /live/vmlinuz boot=live components noprompt quiet splash loglevel=0 udev.log_level=0 vt.global_cursor_default=0 plymouth.ignore-serial-consoles portix_try=1
    initrd /live/initrd.img
}

menuentry "PortixOS Server ${VERSION} (Verbose / Safe VGA)" {
    linux /live/vmlinuz boot=live components noprompt nomodeset loglevel=4 portix_installer=1
    initrd /live/initrd.img
}
EOF

# Embedded UEFI early config guarantees BOOTX64.EFI always finds PORTIX_SRV grub.cfg
# on both real UEFI firmware and VMware EFI without dropping to a grub> rescue prompt.
cat > "$EARLY_CFG" <<'EOF'
search --no-floppy --set=root --label PORTIX_SRV
if [ -f ($root)/boot/grub/grub.cfg ]; then
    set prefix=($root)/boot/grub
    configfile $prefix/grub.cfg
else
    normal
fi
EOF

echo "[2/3] Building hybrid isohybrid ISO (MBR 0x80 active Legacy BIOS + UEFI ESP + El Torito)..."
GRUB_BIOS_MODS="biosdisk iso9660 part_msdos part_gpt search search_fs_uuid search_label normal configfile linux ls echo test true fat ext2 squash4 gzio"
GRUB_EFI_MODS="iso9660 part_msdos part_gpt search search_fs_uuid search_label normal configfile linux ls echo test true fat ext2 efi_gop all_video gzio"

grub-mkimage -O i386-pc-eltorito -p /boot/grub -o "$STAGE/boot/grub/bios.img" $GRUB_BIOS_MODS

# Regression guard: ensure cdboot.img appears exactly once at offset 0
HEAD_0="$(dd if="$STAGE/boot/grub/bios.img" bs=1 count=8 2>/dev/null | od -An -tx1 | tr -d ' \n')"
HEAD_2K="$(dd if="$STAGE/boot/grub/bios.img" bs=1 skip=2048 count=8 2>/dev/null | od -An -tx1 | tr -d ' \n')"
CDBOOT_0="$(dd if=/usr/lib/grub/i386-pc/cdboot.img bs=1 count=8 2>/dev/null | od -An -tx1 | tr -d ' \n')"
if [ "$HEAD_0" != "$CDBOOT_0" ] || [ "$HEAD_2K" = "$CDBOOT_0" ]; then
    echo "ERROR: invalid bios.img header (head0=$HEAD_0 head2k=$HEAD_2K cdboot=$CDBOOT_0)" >&2
    exit 1
fi
echo "[OK] Verified single cdboot.img prefix in bios.img (head2k=$HEAD_2K)"

grub-mkimage -O x86_64-efi -c "$EARLY_CFG" -p /EFI/BOOT -o "$STAGE/EFI/BOOT/BOOTX64.EFI" $GRUB_EFI_MODS
cp -f "$STAGE/boot/grub/grub.cfg" "$STAGE/EFI/BOOT/grub.cfg"

# 32 MiB FAT32 ESP holding BOOTX64.EFI + fallback grub.cfg
truncate -s 32M "$EFI_IMG"
mkfs.vfat -F 32 -n "PORTIX_EFI" "$EFI_IMG" >/dev/null
mmd -i "$EFI_IMG" ::/EFI ::/EFI/BOOT
mcopy -i "$EFI_IMG" "$STAGE/EFI/BOOT/BOOTX64.EFI" ::/EFI/BOOT/BOOTX64.EFI
mcopy -i "$EFI_IMG" "$STAGE/boot/grub/grub.cfg" ::/EFI/BOOT/grub.cfg

xorriso -as mkisofs \
    -iso-level 3 \
    -r \
    -full-iso9660-filenames \
    -volid "PORTIX_SRV" \
    -output "$REL/$ISO_NAME" \
    -b boot/grub/bios.img \
        -no-emul-boot -boot-load-size 4 -boot-info-table --grub2-boot-info \
    --grub2-mbr /usr/lib/grub/i386-pc/boot_hybrid.img \
    -partition_offset 16 \
    -iso_mbr_part_type 0x17 \
    --mbr-force-bootable \
    -eltorito-alt-boot \
    -e --interval:appended_partition_2:all:: \
        -no-emul-boot \
    -append_partition 2 0xef "$EFI_IMG" \
    "$STAGE" 2>&1 | tail -n 20

echo "[3/3] Verifying ISO MBR/GPT layout..."
command -v fdisk >/dev/null 2>&1 && fdisk -l "$REL/$ISO_NAME" || true
ls -lh "$REL/$ISO_NAME"
(cd "$REL" && sha256sum "$ISO_NAME" > SHA256SUMS.txt)
echo "[OK] Mode 1 Installer ISO ready: $REL/$ISO_NAME"
