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

# CRITICAL: Alpine initramfs ships /bin/busybox without symlinks until installed!
BB="/bin/busybox"
[ -x "$BB" ] || BB="/usr/bin/busybox"
if [ -x "$BB" ]; then
    "$BB" mkdir -p /usr/bin /usr/sbin /bin /sbin /proc /sys /dev /media/live /ro /rw /newroot
    "$BB" --install -s
fi

mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev 2>/dev/null || true
mkdir -p /media/live /ro /rw /newroot

# Load storage/fs/GPU drivers quickly for BIOS CD/USB, VMware SCSI, & UEFI boot
for m in ahci libahci sd_mod sr_mod mptspi mptsas mpt3sas vmw_pvscsi usb-storage uas virtio_blk virtio_pci isofs squashfs overlay loop vfat ext4 vmwgfx; do
    modprobe "$m" 2>/dev/null || true
done
echo "PortixOS PC Live: searching for live/portix-pc-rootfs.squashfs..."

# Wait up to 15s for ISO medium (CD or USB pendrive labeled PORTIX_PC)
FOUND=""
i=0
while [ "$i" -lt 30 ]; do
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
    sleep 0.5 2>/dev/null || sleep 1
    i=$((i + 1))
done

if [ -z "$FOUND" ]; then
    echo "PortixOS PC Live: could not locate live/portix-pc-rootfs.squashfs — dropping to shell."
    ls -la /dev/sr* /dev/sd* /dev/nvme* /dev/vd* 2>/dev/null || true
    exec /bin/sh
fi

echo "PortixOS PC Live: found $FOUND — mounting squashfs + tmpfs overlay..."
mount -t squashfs -o ro,loop /media/live/live/portix-pc-rootfs.squashfs /ro || {
    echo "PortixOS PC Live: failed to mount squashfs (loop/squashfs module missing?)"
    exec /bin/sh
}
mount -t tmpfs -o size=75% tmpfs /rw
mkdir -p /rw/upper /rw/work
mount -t overlay overlay -o lowerdir=/ro,upperdir=/rw/upper,workdir=/rw/work /newroot || {
    echo "PortixOS PC Live: failed to mount overlayfs"
    exec /bin/sh
}

# Pass live SquashFS + kernel + initrd into /newroot/media/live so mounts survive switch_root
mkdir -p /newroot/media/live /newroot/run /newroot/etc/portix
(mount --move /media/live /newroot/media/live 2>/dev/null || mount -o move /media/live /newroot/media/live 2>/dev/null) || cp -f /media/live/live/portix-pc-rootfs.squashfs /newroot/media/live/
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

echo "PortixOS PC Live: switching root to OpenRC..."
(mount --move /dev /newroot/dev 2>/dev/null || mount -o move /dev /newroot/dev 2>/dev/null || true)
(mount --move /proc /newroot/proc 2>/dev/null || mount -o move /proc /newroot/proc 2>/dev/null || true)
(mount --move /sys /newroot/sys 2>/dev/null || mount -o move /sys /newroot/sys 2>/dev/null || true)
exec switch_root /newroot /sbin/init
LIVEINIT
chmod 0755 "$LIVE_RD/init"
echo "[info] Verifying live initramfs contents (busybox + key modules)..."
[ -x "$LIVE_RD/bin/busybox" ] || [ -x "$LIVE_RD/usr/bin/busybox" ] || { echo "ERROR: busybox missing in initramfs-live!" >&2; exit 1; }
for mod in overlay squashfs isofs loop; do
    if ! find "$LIVE_RD/lib/modules" -name "${mod}.ko*" 2>/dev/null | grep -q .; then
        echo "[warn] module not found in initramfs-live: $mod"
    else
        echo "[OK] initramfs-live has module: $mod"
    fi
done
(cd "$LIVE_RD" && find . | cpio -H newc -o 2>/dev/null | gzip -6 > "$STAGE/boot/initramfs-live")
cp -f "$OUT/initramfs-lts" "$STAGE/boot/initramfs-lts"
rm -rf "$LIVE_RD"

cat > "$STAGE/boot/grub/grub.cfg" <<EOF
set timeout=5
set default=0
search --no-floppy --set=root --label PORTIX_PC

menuentry "Install PortixOS PC ${VERSION} (Graphical Installer)" {
    linux /boot/vmlinuz-lts modules=loop,squashfs,sd-mod,usb-storage,ahci,i915 loglevel=3 vt.global_cursor_default=0 portix_live=1
    initrd /boot/initramfs-live
}

menuentry "Try PortixOS PC ${VERSION} Live (RAM Mode)" {
    linux /boot/vmlinuz-lts modules=loop,squashfs,sd-mod,usb-storage,ahci,i915 loglevel=3 vt.global_cursor_default=0 portix_live=1 portix_try=1
    initrd /boot/initramfs-live
}

menuentry "PortixOS PC ${VERSION} (Safe VGA / nomodeset)" {
    linux /boot/vmlinuz-lts modules=loop,squashfs,sd-mod,usb-storage,ahci nomodeset loglevel=3 vt.global_cursor_default=0 portix_live=1
    initrd /boot/initramfs-live
}
EOF

echo "[2/3] Creating hybrid isohybrid ISO (MBR 0x80 active Legacy BIOS + UEFI ESP + El Torito)..."
# Build explicit BIOS El Torito + UEFI removable images so xorriso emits a classic
# Toshiba-A505-friendly MBR (Slot 1: 0x80 active, type 0xCD; Slot 2: 0xEF EFI ESP)
# instead of grub-mkrescue's GPT-only protective 0xEE layout (BootFlag=0x00).
# IMPORTANT: `grub-mkimage -O i386-pc-eltorito` ALREADY prepends the 2048-byte cdboot.img!
# Do NOT concatenate cdboot.img again (doubling it hangs BIOS boot with a blinking cursor!).
GRUB_BIOS_MODS="biosdisk iso9660 part_msdos part_gpt search search_fs_uuid search_label normal configfile linux ls echo test true fat ext2 squash4 gzio"
GRUB_EFI_MODS="iso9660 part_msdos part_gpt search search_fs_uuid search_label normal configfile linux ls echo test true fat ext2 efi_gop all_video gzio"

mkdir -p "$STAGE/EFI/BOOT"
grub-mkimage -O i386-pc-eltorito -p /boot/grub -o "$STAGE/boot/grub/bios.img" $GRUB_BIOS_MODS

# Regression guard: verify cdboot.img appears ONLY once (at offset 0, NOT doubled at offset 2048)
HEAD_0="$(dd if="$STAGE/boot/grub/bios.img" bs=1 count=8 2>/dev/null | od -An -tx1 | tr -d ' \n')"
HEAD_2K="$(dd if="$STAGE/boot/grub/bios.img" bs=1 skip=2048 count=8 2>/dev/null | od -An -tx1 | tr -d ' \n')"
CDBOOT_0="$(dd if=/usr/lib/grub/i386-pc/cdboot.img bs=1 count=8 2>/dev/null | od -An -tx1 | tr -d ' \n')"
if [ "$HEAD_0" != "$CDBOOT_0" ] || [ "$HEAD_2K" = "$CDBOOT_0" ]; then
    echo "ERROR: invalid bios.img header (head0=$HEAD_0 head2k=$HEAD_2K cdboot=$CDBOOT_0)" >&2
    exit 1
fi
echo "[OK] Verified single cdboot.img prefix in bios.img (head2k=$HEAD_2K)"

grub-mkimage -O x86_64-efi -p /boot/grub -o "$STAGE/EFI/BOOT/BOOTX64.EFI" $GRUB_EFI_MODS
EFI_IMG="/tmp/portix-pc-efi.img"
rm -f "$EFI_IMG"
truncate -s 4M "$EFI_IMG"
mkfs.vfat -F 12 -n "PORTIX_EFI" "$EFI_IMG" >/dev/null
mmd -i "$EFI_IMG" ::/EFI ::/EFI/BOOT
mcopy -i "$EFI_IMG" "$STAGE/EFI/BOOT/BOOTX64.EFI" ::/EFI/BOOT/BOOTX64.EFI

xorriso -as mkisofs \
    -iso-level 3 \
    -full-iso9660-filenames \
    -volid "PORTIX_PC" \
    -output "$REL/$ISO_NAME" \
    -b boot/grub/bios.img \
        -no-emul-boot -boot-load-size 4 -boot-info-table --grub2-boot-info \
    --grub2-mbr /usr/lib/grub/i386-pc/boot_hybrid.img \
    -partition_offset 16 \
    -iso_mbr_part_type 0xCD \
    --mbr-force-bootable \
    -eltorito-alt-boot \
    -e --interval:appended_partition_2:all:: \
        -no-emul-boot \
    -append_partition 2 0xef "$EFI_IMG" \
    "$STAGE" 2>&1 | tail -n 20

rm -f "$EFI_IMG"

echo "[3/3] Verifying ISO MBR/GPT layout & writing checksum..."
command -v fdisk >/dev/null 2>&1 && fdisk -l "$REL/$ISO_NAME" || true
rm -rf "$STAGE"
ls -lh "$REL/$ISO_NAME"
(cd "$REL" && sha256sum "$ISO_NAME" >> SHA256SUMS.txt)
echo "[OK] Mode 1 Installer ISO ready: $REL/$ISO_NAME"
