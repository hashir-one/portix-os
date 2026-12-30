#!/bin/sh
# PortixOS Server Debian 12 disk installer backend (invoked by portixosd /api/installer/start)
# Streams rich Debian-style JSON progress lines AND throttles CPU/I/O (nice 19 + ionice idle + -p cap)
# so Xorg + mouse cursor stay silky smooth throughout extraction!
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

esc() {
    LC_ALL=C printf '%s' "$1" | LC_ALL=C tr '\r\n\t"\\' '     ' | LC_ALL=C tr -d '\000-\037\177' | cut -c1-200
}
clean_cmd_line() {
    LC_ALL=C awk '{
        s = $0
        gsub(/\r/, "\n", s)
        n = split(s, parts, "\n")
        pick = ""
        for (j = 1; j <= n; j++) {
            if (parts[j] != "") pick = parts[j]
        }
        s = pick
        out = ""
        len = length(s)
        for (i = 1; i <= len; i++) {
            c = substr(s, i, 1)
            if (c == "\b") {
                if (length(out) > 0) out = substr(out, 1, length(out) - 1)
            } else {
                out = out c
            }
        }
        gsub(/[[:cntrl:]]/, " ", out)
        sub(/^[ \t]+/, "", out)
        sub(/[ \t]+$/, "", out)
        if (out != "") print out
    }'
}
emit() {
    pct="$1"; phase="$2"; stage="$(esc "$3")"
    if [ "$#" -ge 4 ]; then
        line="$(esc "$4")"
    else
        line="$stage"
    fi
    printf '{"pct":%d,"phase":"%s","stage":"%s","line":"%s"}\n' "$pct" "$phase" "$stage" "$line"
}
emit_cmd() {
    pct="$1"; phase="$2"; stage="$3"; shift 3
    logf="/tmp/portix-cmd.log"
    rc=0
    rm -f "$logf"
    "$@" > "$logf" 2>&1 || rc=$?
    if [ -f "$logf" ]; then
        clean_cmd_line < "$logf" | while IFS= read -r l || [ -n "$l" ]; do
            if [ -n "$l" ]; then
                emit "$pct" "$phase" "$stage" "  $l"
            fi
        done || true
    fi
    rm -f "$logf"
    if [ "$rc" != "0" ]; then
        die "$stage failed (exit $rc)"
    fi
}
die() {
    printf '{"pct":0,"phase":"error","stage":"ERROR","error":"%s","line":"[ERROR] %s"}\n' "$(esc "$1")" "$(esc "$1")"
    exit 1
}

[ -b "$DISK" ] || die "Invalid target disk: $DISK"
if [ ! -f "$SQUASH" ]; then
    for cand in /run/live/medium/live/filesystem.squashfs /lib/live/mount/medium/live/filesystem.squashfs /usr/lib/live/mount/medium/live/filesystem.squashfs /live/filesystem.squashfs; do
        [ -f "$cand" ] && { SQUASH="$cand"; break; }
    done
fi
[ -f "$SQUASH" ] || die "Live rootfs squashfs not found: $SQUASH"

# Hard guard: never overwrite active live/boot media (exact disk or partition match only — never /dev/sda matching /dev/sdaa!)
for mp in /run/live/medium /lib/live/mount/medium /usr/lib/live/mount/medium / /boot; do
    SRC="$(findmnt -n -o SOURCE "$mp" 2>/dev/null || true)"
    case "$SRC" in
        "$DISK"|"${DISK}"[0-9]*|"${DISK}p"[0-9]*) die "REFUSED: $DISK is the active boot media ($mp)!" ;;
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

# Keep at least 1 CPU core fully free for Xorg & mouse cursor responsiveness!
CORES="$(nproc 2>/dev/null || echo 2)"
if [ "$CORES" -le 2 ]; then
    UNSQ_PROCS=1
else
    UNSQ_PROCS=$((CORES - 1))
fi

LOW_PRIO=""
command -v nice >/dev/null 2>&1 && LOW_PRIO="nice -n 19"
command -v ionice >/dev/null 2>&1 && LOW_PRIO="$LOW_PRIO ionice -c 3"

emit 4 "unmount" "Preparing $DISK (checking active mounts)..." "Target: $DISK ($SCHEME) · CPU cores: $CORES (unsquashfs workers: $UNSQ_PROCS, idle I/O)"
cleanup_mounts
for mp in $(lsblk -ln -o MOUNTPOINT "$DISK" 2>/dev/null | grep -v '^$' || true); do
    emit 6 "unmount" "Unmounting $mp..." "umount -lf $mp"
    umount -lf "$mp" 2>/dev/null || true
done
# Only disable swap partitions belonging to $DISK — never zram0 (swapoff -a causes OOM on 2 GB VMs!)
for sw in $(awk -v d="$DISK" 'NR>1 && index($1, d)==1 {print $1}' /proc/swaps 2>/dev/null || true); do
    emit 7 "unmount" "Disabling swap $sw..." "swapoff $sw"
    swapoff "$sw" 2>/dev/null || true
done
sleep 1

emit 12 "partition" "Wiping old partition tables on $DISK..." "wipefs -a $DISK && sgdisk -Z $DISK"
command -v wipefs >/dev/null 2>&1 && wipefs -a "$DISK" >/dev/null 2>&1 || true
command -v sgdisk >/dev/null 2>&1 && sgdisk -Z "$DISK" >/dev/null 2>&1 || true
dd if=/dev/zero of="$DISK" bs=1M count=2 status=none 2>/dev/null || true

emit 16 "partition" "Creating $SCHEME partition layout on $DISK..." "parted -s $DISK mklabel $SCHEME"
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
command -v udevadm >/dev/null 2>&1 && udevadm settle 2>/dev/null || true

case "$DISK" in
    *nvme*|*mmcblk*) P1="${DISK}p${B_IDX}"; P2="${DISK}p${R_IDX}" ;;
    *) P1="${DISK}${B_IDX}"; P2="${DISK}${R_IDX}" ;;
esac

for _ in 1 2 3 4 5; do
    [ -b "$P1" ] && [ -b "$P2" ] && break
    partprobe "$DISK" 2>/dev/null || true
    command -v udevadm >/dev/null 2>&1 && udevadm settle 2>/dev/null || true
    sleep 1
done
[ -b "$P1" ] && [ -b "$P2" ] || die "Partitions $P1 / $P2 did not appear after partitioning"
emit 22 "partition" "Created $P1 (BOOT FAT32) & $P2 (PORTIX_ROOT ext4)" "lsblk: $(lsblk -dn -o NAME,SIZE "$P1" "$P2" 2>/dev/null | tr '\n' ' ')"

emit 26 "format" "Formatting $P1 as FAT32 (BOOT)..." "mkfs.vfat -F 32 -n BOOT $P1"
emit_cmd 27 "format" "Formatting $P1 as FAT32 (BOOT)..." $LOW_PRIO mkfs.vfat -F 32 -n BOOT "$P1"

emit 31 "format" "Formatting $P2 as ext4 (PORTIX_ROOT)..." "mkfs.ext4 -F -L PORTIX_ROOT $P2"
emit_cmd 33 "format" "Formatting $P2 as ext4 (PORTIX_ROOT)..." $LOW_PRIO mkfs.ext4 -F -L PORTIX_ROOT "$P2"

emit 36 "extract" "Mounting $P2 -> $TGT..." "mount $P2 $TGT"
mkdir -p "$TGT"
mount "$P2" "$TGT"

# Estimate target uncompressed size (~2.8x compressed squashfs) for smooth live % ticker
SQ_MB="$(du -m "$SQUASH" 2>/dev/null | awk '{print $1}')"
EST_MB=$(( ${SQ_MB:-700} * 28 / 10 ))
[ "$EST_MB" -lt 800 ] && EST_MB=800
rm -f /tmp/portix-unsquash.log /tmp/portix-unsquash.rc
emit 38 "extract" "Extracting Debian 12 PortixOS Server (idle I/O keeps mouse smooth)..." "unsquashfs -p $UNSQ_PROCS -f -d $TGT $SQUASH (~${EST_MB} MB)"

(
    # shellcheck disable=SC2086
    $LOW_PRIO unsquashfs -f -d "$TGT" -p "$UNSQ_PROCS" -no-progress -info "$SQUASH" > /tmp/portix-unsquash.log 2>&1
    echo $? > /tmp/portix-unsquash.rc
) &
UNSQ_PID=$!

PREV_MB=0
PREV_LINE=""
LAST_TS="$(date +%s)"
while kill -0 "$UNSQ_PID" 2>/dev/null; do
    sleep 0.7
    NOW_TS="$(date +%s)"
    DT=$((NOW_TS - LAST_TS))
    USED_MB="$(df -BM --output=used "$TGT" 2>/dev/null | tail -n1 | tr -dc '0-9')"
    [ -z "$USED_MB" ] && USED_MB=0
    SPD=0
    if [ "$DT" -gt 0 ] && [ "$USED_MB" -ge "$PREV_MB" ]; then
        SPD=$(( (USED_MB - PREV_MB) / DT ))
        PREV_MB="$USED_MB"
        LAST_TS="$NOW_TS"
    fi
    PCT=$(( 38 + (USED_MB * 36 / EST_MB) ))
    [ "$PCT" -gt 74 ] && PCT=74
    CUR_LINE="$(tail -n 1 /tmp/portix-unsquash.log 2>/dev/null | clean_cmd_line || true)"
    DETAIL="Copied ${USED_MB} / ~${EST_MB} MB"
    [ "$SPD" -gt 0 ] && DETAIL="${DETAIL} (${SPD} MB/s)"
    if [ -n "$CUR_LINE" ] && [ "$CUR_LINE" != "$PREV_LINE" ]; then
        PREV_LINE="$CUR_LINE"
        emit "$PCT" "extract" "$DETAIL" "  $CUR_LINE"
    else
        emit "$PCT" "extract" "$DETAIL" ""
    fi
done
wait "$UNSQ_PID" || true
UNSQ_RC="$(cat /tmp/portix-unsquash.rc 2>/dev/null || echo 1)"
if [ "$UNSQ_RC" != "0" ]; then
    ERR_TAIL="$(tail -n 3 /tmp/portix-unsquash.log 2>/dev/null | tr '\n\"' '  ' | cut -c1-180)"
    die "Extraction failed (exit $UNSQ_RC): ${ERR_TAIL:-unknown error}"
fi
rm -f /tmp/portix-unsquash.rc
emit 75 "extract" "OS filesystem extracted cleanly!" "unsquashfs completed ($(df -BM --output=used "$TGT" 2>/dev/null | tail -n1 | tr -dc '0-9') MB written)"

emit 78 "configure" "Installing kernel, initrd & PortixOS Plymouth splash..." "mount $P1 $TGT/boot && cp vmlinuz initrd.img"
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
emit 80 "configure" "Applied hostname ($CLEAN_HN), lid ($LID), gw ($GW_MODE)" "Configured /etc/hostname, /etc/hosts, /etc/portix/*"

if [ -n "$TZ" ] && [ -f "$TGT/usr/share/zoneinfo/$TZ" ]; then
    ln -sf "/usr/share/zoneinfo/$TZ" "$TGT/etc/localtime"
    echo "$TZ" > "$TGT/etc/timezone"
    emit 81 "configure" "Timezone set to $TZ" "ln -sf /usr/share/zoneinfo/$TZ /etc/localtime"
fi
if [ -n "$PW_FILE" ] && [ -f "$PW_FILE" ]; then
    PW="$(cat "$PW_FILE")"
    printf 'root:%s\n' "$PW" | chroot "$TGT" chpasswd >/dev/null 2>&1 || true
    emit 82 "configure" "Root / SSH password updated" "chpasswd applied for root"
fi
if [ "$PROFILE" = "minimal" ]; then
    for s in docker.service docker.socket nginx.service mariadb.service; do
        rm -f "$TGT/etc/systemd/system/multi-user.target.wants/${s}" "$TGT/etc/systemd/system/sockets.target.wants/${s}"
    done
    emit 83 "configure" "Minimal Gateway profile selected (disabled docker/nginx/mariadb)" "Disabled hosting units for minimal footprint"
fi

UUID_P1="$(blkid -s UUID -o value "$P1")"
UUID_P2="$(blkid -s UUID -o value "$P2")"
cat > "$TGT/etc/fstab" <<EOF
UUID=$UUID_P2  /      ext4  defaults,noatime  0 1
UUID=$UUID_P1  /boot  vfat  defaults,umask=0077  0 2
EOF
emit 84 "configure" "Generated /etc/fstab" "ROOT UUID=$UUID_P2 · BOOT UUID=$UUID_P1"

emit 86 "bootloader" "Installing GRUB2 Legacy BIOS bootloader ($DISK)..." "grub-install --target=i386-pc --recheck $DISK"
mkdir -p "$TGT/var/log/portix"
for d in dev proc sys run; do mount --bind "/$d" "$TGT/$d"; done
# shellcheck disable=SC2086
if ! $LOW_PRIO chroot "$TGT" grub-install --target=i386-pc --recheck "$DISK" > /tmp/portix-grub.log 2>&1; then
    ERR_TAIL="$(tail -n 3 /tmp/portix-grub.log 2>/dev/null | tr '\n\"' '  ' | cut -c1-180)"
    die "GRUB BIOS install failed: $ERR_TAIL"
fi
while IFS= read -r l || [ -n "$l" ]; do
    if [ -n "$l" ]; then
        emit 88 "bootloader" "GRUB2 BIOS installed" "  $l"
    fi
done < /tmp/portix-grub.log
rm -f /tmp/portix-grub.log

if [ -d "$TGT/usr/lib/grub/x86_64-efi" ]; then
    emit 90 "bootloader" "Installing GRUB2 UEFI removable bootloader..." "grub-install --target=x86_64-efi --efi-directory=/boot --removable --no-nvram"
    # shellcheck disable=SC2086
    if ! $LOW_PRIO chroot "$TGT" grub-install --target=x86_64-efi --efi-directory=/boot --removable --no-nvram >>"$TGT/var/log/portix/install.log" 2>&1; then
        if [ "$SCHEME" = "gpt" ]; then
            die "GRUB2 UEFI bootloader install failed (see /var/log/portix/install.log)"
        fi
        emit 91 "bootloader" "Note: UEFI bootloader skipped/warned (BIOS MBR installed OK)" "UEFI grub-install non-zero on MBR disk; see /var/log/portix/install.log"
    fi
fi

cat > "$TGT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
menuentry "PortixOS Server ($CLEAN_HN)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw quiet splash loglevel=0 rd.udev.log_level=0 vt.global_cursor_default=0 plymouth.ignore-serial-consoles
    initrd /initrd.img
}
menuentry "PortixOS Server (Verbose / Safe VGA)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw nomodeset loglevel=4
    initrd /initrd.img
}
menuentry "PortixOS Server (Recovery Shell)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw single
    initrd /initrd.img
}
EOF
emit 93 "bootloader" "Wrote GRUB2 config (Plymouth splash enabled)" "/boot/grub/grub.cfg written (BIOS + UEFI + Recovery)"

emit 96 "finalize" "Flushing disk buffers (sync)..." "sync"
cleanup_mounts
trap - EXIT
# shellcheck disable=SC2086
$LOW_PRIO sync

emit 100 "done" "Installation complete! Remove installer media and restart." "[DONE] PortixOS Server installed cleanly to $DISK ($SCHEME)."
