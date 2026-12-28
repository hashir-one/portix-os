#!/bin/sh
# PortixOS PC safe disk installer backend (invoked by portixos-pc-ui --mode=installer or CLI)
# Usage: portix-install --disk /dev/sda --scheme mbr|gpt --hostname portix-pc --lid server
# Streams JSON progress lines to stdout so the graphical installer shows live % & stages.
set -eu

DISK=""
SCHEME="mbr" # mbr (BIOS + UEFI, Toshiba A505 default!) | gpt (UEFI only)
HOSTNAME="portix-pc"
LID="server"
TZ="Asia/Kolkata"
PROFILE="full"
KEYMAP="us"
PW_FILE=""
ENABLE_FW="1"
SQUASH="/run/live/portix-pc-rootfs.squashfs"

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
        --no-firewall) ENABLE_FW="0"; shift 1 ;;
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
if [ ! -f "$SQUASH" ]; then
    for cand in /media/live/live/portix-pc-rootfs.squashfs /media/live/portix-pc-rootfs.squashfs /run/live/portix-pc-rootfs.squashfs; do
        if [ -f "$cand" ]; then
            SQUASH="$cand"
            break
        fi
    done
fi
[ -f "$SQUASH" ] || die "Missing live rootfs squashfs: $SQUASH"

# Hard safety guard: NEVER allow installing onto the live boot medium
LIVE_SRC="$(findmnt -n -o SOURCE /media/live 2>/dev/null || findmnt -n -o SOURCE /run/live 2>/dev/null || findmnt -n -o SOURCE / 2>/dev/null || true)"
case "$LIVE_SRC" in
    "${DISK}"*) die "REFUSED: $DISK is the active boot media!" ;;
esac

emit 8 "Unmounting existing partitions on $DISK..."
TGT="/mnt/portix-install"
umount -lf "$TGT/boot" "$TGT" 2>/dev/null || true
for mp in $(lsblk -ln -o MOUNTPOINT "$DISK" 2>/dev/null | grep -v '^$'); do
    umount -lf "$mp" 2>/dev/null || true
done
swapoff -a 2>/dev/null || true
sleep 1

emit 16 "Wiping partition headers & creating $SCHEME layout..."
dd if=/dev/zero of="$DISK" bs=1M count=2 status=none 2>/dev/null || true
if [ "$SCHEME" = "gpt" ]; then
    parted -s "$DISK" mklabel gpt
    parted -s "$DISK" mkpart BIOS_GRUB 1MiB 3MiB
    parted -s "$DISK" set 1 bios_grub on
    parted -s "$DISK" mkpart BOOT fat32 3MiB 515MiB
    parted -s "$DISK" set 2 esp on
    parted -s "$DISK" mkpart PORTIX_ROOT ext4 515MiB 100%
    BOOT_PART_IDX=2
    ROOT_PART_IDX=3
else
    # Classic Legacy BIOS + UEFI dual-compatible MBR aligned at 1 MiB (LBA 2048)
    parted -s "$DISK" mklabel msdos
    parted -s "$DISK" mkpart primary fat32 1MiB 513MiB
    parted -s "$DISK" set 1 boot on
    parted -s "$DISK" mkpart primary ext4 513MiB 100%
    BOOT_PART_IDX=1
    ROOT_PART_IDX=2
fi
partprobe "$DISK" 2>/dev/null || true
sleep 1

case "$DISK" in
    *nvme*|*mmcblk*) P1="${DISK}p${BOOT_PART_IDX}"; P2="${DISK}p${ROOT_PART_IDX}" ;;
    *) P1="${DISK}${BOOT_PART_IDX}"; P2="${DISK}${ROOT_PART_IDX}" ;;
esac

emit 28 "Formatting BOOT (FAT32) & PORTIX_ROOT (ext4)..."
mkfs.vfat -F 32 -n BOOT "$P1" >/dev/null
mkfs.ext4 -F -L PORTIX_ROOT "$P2" >/dev/null

emit 40 "Mounting target root partition..."
mkdir -p "$TGT"
mount "$P2" "$TGT"

emit 50 "Extracting PortixOS PC rootfs (this takes ~25-60s)..."
# Extract onto pure ext4 FIRST — Alpine's /boot contains a symlink (/boot/boot -> .)
# which FAT32 rejects with EPERM (unsquashfs exit status 2)!
if ! unsquashfs -f -d "$TGT" "$SQUASH" >/tmp/portix-unsquash.log 2>&1; then
    ERR_TAIL="$(tail -n 3 /tmp/portix-unsquash.log 2>/dev/null | tr '\n\"' '  ' | cut -c1-180)"
    die "Rootfs extraction failed: ${ERR_TAIL:-unknown error}"
fi

emit 70 "Mounting BOOT (FAT32) partition & copying kernel..."
mkdir -p "$TGT/boot"
mount "$P1" "$TGT/boot"

emit 75 "Configuring hostname, account, timezone & lid policy..."
rm -f "$TGT/etc/portix/.live-iso" "$TGT/etc/portix/.needs-resize"
echo "$HOSTNAME" > "$TGT/etc/hostname"
sed -i "s|portix-pc|$HOSTNAME|g" "$TGT/etc/hosts" 2>/dev/null || true
echo "$LID" > "$TGT/etc/portix/lid-policy"
touch "$TGT/etc/portix/.setup-done"
if [ -n "$TZ" ] && [ -f "$TGT/usr/share/zoneinfo/$TZ" ]; then
    ln -sf "/usr/share/zoneinfo/$TZ" "$TGT/etc/localtime"
    echo "$TZ" > "$TGT/etc/timezone"
fi
if [ -n "$PW_FILE" ] && [ -f "$PW_FILE" ]; then
    PW="$(cat "$PW_FILE")"
    printf 'root:%s\n' "$PW" | chroot "$TGT" chpasswd >/dev/null 2>&1 || true
fi
if [ "$ENABLE_FW" = "0" ]; then
    rm -f "$TGT/etc/local.d/02-portixos-firewall.start"
fi
if [ "$PROFILE" = "minimal" ]; then
    for svc in docker mariadb nginx php-fpm83; do
        rm -f "$TGT/etc/runlevels/default/$svc"
    done
fi
echo "$KEYMAP" > "$TGT/etc/portix/keymap"
if [ "$KEYMAP" = "gb" ]; then
    mkdir -p "$TGT/etc/conf.d"
    echo 'KEYMAP="uk"' > "$TGT/etc/conf.d/loadkmap" 2>/dev/null || true
fi
UUID_P1="$(blkid -s UUID -o value "$P1")"
UUID_P2="$(blkid -s UUID -o value "$P2")"
cat > "$TGT/etc/fstab" <<EOF
UUID=$UUID_P2  /      ext4  defaults,noatime  0 1
UUID=$UUID_P1  /boot  vfat  defaults,umask=0077  0 2
EOF
cp -f /boot/vmlinuz-lts /boot/initramfs-lts "$TGT/boot/" 2>/dev/null || \
    cp -f /media/live/boot/vmlinuz-lts /media/live/boot/initramfs-lts "$TGT/boot/" 2>/dev/null || \
    cp -f /run/live/vmlinuz-lts /run/live/initramfs-lts "$TGT/boot/"

emit 86 "Installing dual GRUB bootloader ($SCHEME)..."
mkdir -p "$TGT/var/log/portix"
for d in dev proc sys run; do mount --bind "/$d" "$TGT/$d"; done
# Install BIOS GRUB for BOTH MBR and GPT (bios_grub partition 1 makes GPT boot on Legacy BIOS too!)
chroot "$TGT" grub-install --target=i386-pc --recheck "$DISK" >>"$TGT/var/log/portix/install.log" 2>&1 || die "GRUB BIOS install failed (see /var/log/portix/install.log)"
if [ -d "$TGT/usr/lib/grub/x86_64-efi" ]; then
    chroot "$TGT" grub-install --target=x86_64-efi --efi-directory=/boot --removable --no-nvram >>"$TGT/var/log/portix/install.log" 2>&1 || true
fi
cat > "$TGT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
menuentry "PortixOS PC ($HOSTNAME)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz-lts root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw modules=sd-mod,ahci,mptspi,vmw_pvscsi,nvme,usb-storage,uas,ext4,vfat,i915,vmwgfx loglevel=3 vt.global_cursor_default=0
    initrd /initramfs-lts
}
menuentry "PortixOS PC (Safe Console / Recovery)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz-lts root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw modules=sd-mod,ahci,mptspi,vmw_pvscsi,nvme,usb-storage,uas,ext4,vfat single
    initrd /initramfs-lts
}
EOF
for d in run sys proc dev; do umount "$TGT/$d" 2>/dev/null || true; done

emit 96 "Flushing buffers to disk..."
sync
umount "$TGT/boot" 2>/dev/null || true
umount "$TGT" 2>/dev/null || true

emit 100 "Installation complete! Remove USB media and reboot."
