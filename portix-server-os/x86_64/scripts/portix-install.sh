#!/bin/sh
# PortixOS Server Debian 12 disk installer backend (invoked by portixosd /api/installer/start)
# Streams rich Debian-style JSON progress lines AND throttles CPU/I/O (nice 19 + ionice idle)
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

require_arg() {
    [ "$#" -ge 2 ] || die "Missing value for flag $1"
}

esc() {
    # JSON-safe string escaping that preserves valid UTF-8 characters.
    LC_ALL=C awk -v s="$1" 'BEGIN {
        gsub(/\\/, "\\\\", s)
        gsub(/"/, "\\\"", s)
        gsub(/[\001-\037\177]/, " ", s)
        if (length(s) > 220) s = substr(s, 1, 220)
        printf "%s", s
    }'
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
die() {
    printf '{"pct":0,"phase":"error","stage":"ERROR","error":"%s","line":"[ERROR] %s"}\n' "$(esc "$1")" "$(esc "$1")"
    exit 1
}

while [ $# -gt 0 ]; do
    case "$1" in
        --disk) require_arg "$@"; DISK="$2"; shift 2 ;;
        --scheme) require_arg "$@"; SCHEME="$2"; shift 2 ;;
        --hostname) require_arg "$@"; HOSTNAME="$2"; shift 2 ;;
        --lid) require_arg "$@"; LID="$2"; shift 2 ;;
        --tz) require_arg "$@"; TZ="$2"; shift 2 ;;
        --profile) require_arg "$@"; PROFILE="$2"; shift 2 ;;
        --keymap) require_arg "$@"; KEYMAP="$2"; shift 2 ;;
        --password-file) require_arg "$@"; PW_FILE="$2"; shift 2 ;;
        --gw-mode) require_arg "$@"; GW_MODE="$2"; shift 2 ;;
        --squash) require_arg "$@"; SQUASH="$2"; shift 2 ;;
        *) die "Unknown flag: $1" ;;
    esac
done

case "$SCHEME" in mbr|gpt) ;; *) die "Invalid partition scheme: $SCHEME" ;; esac
case "$LID" in server|ignore|suspend) ;; *) die "Invalid lid policy: $LID" ;; esac
case "$PROFILE" in full|minimal) ;; *) die "Invalid profile: $PROFILE" ;; esac
case "$KEYMAP" in us|gb|de|fr|es|in) ;; *) die "Invalid keymap: $KEYMAP" ;; esac
case "$GW_MODE" in host|single-nic-gw|dual-nic-gw) ;; *) die "Invalid gw-mode: $GW_MODE" ;; esac
case "$TZ" in *..*|/*|'') die "Invalid timezone: $TZ" ;; esac

if command -v readlink >/dev/null 2>&1 && [ -n "$DISK" ]; then
    DISK="$(readlink -f "$DISK" 2>/dev/null || echo "$DISK")"
fi
[ -b "$DISK" ] || die "Invalid target disk: $DISK"
DISK_TYPE="$(lsblk -dn -o TYPE "$DISK" 2>/dev/null | head -n1 || true)"
[ "$DISK_TYPE" = "disk" ] || die "Target must be a whole disk, not $DISK_TYPE ($DISK)"

if [ ! -f "$SQUASH" ]; then
    for cand in /run/live/medium/live/filesystem.squashfs /lib/live/mount/medium/live/filesystem.squashfs /usr/lib/live/mount/medium/live/filesystem.squashfs /live/filesystem.squashfs; do
        [ -f "$cand" ] && { SQUASH="$cand"; break; }
    done
fi
[ -f "$SQUASH" ] || die "Live rootfs squashfs not found: $SQUASH"

# Hard guard: never overwrite active live/boot media (exact disk or partition match only!)
for mp in /run/live/medium /lib/live/mount/medium /usr/lib/live/mount/medium / /boot; do
    SRC="$(findmnt -n -o SOURCE "$mp" 2>/dev/null || true)"
    case "$SRC" in
        "$DISK"|"${DISK}"[0-9]*|"${DISK}p"[0-9]*) die "REFUSED: $DISK is the active boot media ($mp)!" ;;
    esac
done

TMP_DIR="$(mktemp -d /tmp/portix-inst.XXXXXX)"
CMD_LOG="$TMP_DIR/cmd.log"
UNSQ_LOG="$TMP_DIR/unsquash.log"
GRUB_LOG="$TMP_DIR/grub.log"
UNSQ_PID=""
TGT="/mnt/portix-install"

cleanup_all() {
    if [ -n "$UNSQ_PID" ] && kill -0 "$UNSQ_PID" 2>/dev/null; then
        kill "$UNSQ_PID" 2>/dev/null || true
        wait "$UNSQ_PID" 2>/dev/null || true
    fi
    for d in run sys proc dev boot; do
        umount -lf "$TGT/$d" 2>/dev/null || true
    done
    umount -lf "$TGT" 2>/dev/null || true
    rm -rf "$TMP_DIR"
    if [ -n "$PW_FILE" ]; then
        case "$PW_FILE" in
            /tmp/*|/run/*) rm -f "$PW_FILE" 2>/dev/null || true ;;
        esac
    fi
}
trap cleanup_all EXIT

emit_cmd() {
    pct="$1"; phase="$2"; stage="$3"; shift 3
    rc=0
    : > "$CMD_LOG"
    "$@" > "$CMD_LOG" 2>&1 || rc=$?
    if [ -f "$CMD_LOG" ]; then
        clean_cmd_line < "$CMD_LOG" | while IFS= read -r l || [ -n "$l" ]; do
            if [ -n "$l" ]; then
                emit "$pct" "$phase" "$stage" "  $l"
            fi
        done || true
    fi
    if [ "$rc" != "0" ]; then
        die "$stage failed (exit $rc)"
    fi
}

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
for d in run sys proc dev boot; do umount -lf "$TGT/$d" 2>/dev/null || true; done
umount -lf "$TGT" 2>/dev/null || true

lsblk -ln -o MOUNTPOINT "$DISK" 2>/dev/null | while IFS= read -r mp; do
    [ -n "$mp" ] || continue
    emit 6 "unmount" "Unmounting $mp..." "umount -lf $mp"
    umount -lf "$mp" 2>/dev/null || true
done

# Only disable swap partitions belonging EXACTLY to $DISK (never match /dev/sdaa1 when wiping /dev/sda!)
awk -v d="$DISK" '
    NR > 1 {
        dev = $1
        if (dev == d) { print dev; next }
        if (index(dev, d) == 1) {
            suf = substr(dev, length(d) + 1)
            if (suf ~ /^p?[0-9]+$/) print dev
        }
    }
' /proc/swaps 2>/dev/null | while IFS= read -r sw; do
    [ -n "$sw" ] || continue
    emit 7 "unmount" "Disabling swap $sw..." "swapoff $sw"
    swapoff "$sw" 2>/dev/null || true
done
sleep 1

emit 12 "partition" "Wiping old partition tables on $DISK..." "wipefs -a $DISK && sgdisk -Z $DISK"
if command -v wipefs >/dev/null 2>&1; then
    wipefs -a "$DISK" >/dev/null 2>&1 || die "wipefs failed on $DISK"
fi
if command -v sgdisk >/dev/null 2>&1; then
    sgdisk -Z "$DISK" >/dev/null 2>&1 || true
fi
dd if=/dev/zero of="$DISK" bs=1M count=2 conv=fsync status=none || die "Failed clearing first 2 MiB of $DISK"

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
    *nvme*|*mmcblk*|*loop*) P1="${DISK}p${B_IDX}"; P2="${DISK}p${R_IDX}" ;;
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
# shellcheck disable=SC2086
emit_cmd 27 "format" "Formatting $P1 as FAT32 (BOOT)..." $LOW_PRIO mkfs.vfat -F 32 -n BOOT "$P1"

emit 31 "format" "Formatting $P2 as ext4 (PORTIX_ROOT)..." "mkfs.ext4 -F -L PORTIX_ROOT $P2"
# shellcheck disable=SC2086
emit_cmd 33 "format" "Formatting $P2 as ext4 (PORTIX_ROOT)..." $LOW_PRIO mkfs.ext4 -F -L PORTIX_ROOT "$P2"

emit 36 "extract" "Mounting $P2 -> $TGT..." "mount $P2 $TGT"
mkdir -p "$TGT"
mount "$P2" "$TGT"

# Estimate target uncompressed size (~2.8x compressed squashfs) for smooth live % ticker
SQ_MB="$(du -m "$SQUASH" 2>/dev/null | awk '{print $1}')"
EST_MB=$(( ${SQ_MB:-700} * 28 / 10 ))
[ "$EST_MB" -lt 800 ] && EST_MB=800
: > "$UNSQ_LOG"
emit 38 "extract" "Extracting Debian 12 PortixOS Server (idle I/O keeps mouse smooth)..." "unsquashfs -p $UNSQ_PROCS -f -d $TGT $SQUASH (~${EST_MB} MB)"

# Omit -info so tmpfs RAM is not flooded on 2 GB VMs.
# shellcheck disable=SC2086
$LOW_PRIO unsquashfs -f -d "$TGT" -p "$UNSQ_PROCS" -no-progress "$SQUASH" > "$UNSQ_LOG" 2>&1 &
UNSQ_PID=$!

PREV_MB=0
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
    DETAIL="Copied ${USED_MB} / ~${EST_MB} MB"
    [ "$SPD" -gt 0 ] && DETAIL="${DETAIL} (${SPD} MB/s)"
    emit "$PCT" "extract" "$DETAIL" ""
done
UNSQ_RC=0
wait "$UNSQ_PID" || UNSQ_RC=$?
UNSQ_PID=""
if [ "$UNSQ_RC" != "0" ]; then
    ERR_TAIL="$(tail -n 3 "$UNSQ_LOG" 2>/dev/null | tr '\n\"' '  ' | cut -c1-180)"
    die "Extraction failed (exit $UNSQ_RC): ${ERR_TAIL:-unknown error}"
fi
emit 75 "extract" "OS filesystem extracted cleanly!" "unsquashfs completed ($(df -BM --output=used "$TGT" 2>/dev/null | tail -n1 | tr -dc '0-9') MB written)"

emit 78 "configure" "Installing kernel, initrd & PortixOS Plymouth splash..." "mount $P1 $TGT/boot && cp vmlinuz initrd.img"
mkdir -p "$TGT/boot"
mount "$P1" "$TGT/boot"
KERNEL_DIR="$(dirname "$SQUASH")"
cp -f "$KERNEL_DIR/vmlinuz" "$TGT/boot/vmlinuz"
cp -f "$KERNEL_DIR/initrd.img" "$TGT/boot/initrd.img"

rm -f "$TGT/etc/portix/.live-iso" "$TGT/etc/portix/.try-live" "$TGT/etc/portix/.needs-resize"
CLEAN_HN="$(printf '%s' "$HOSTNAME" | tr -cd 'A-Za-z0-9-' | cut -c1-32)"
[ -z "$CLEAN_HN" ] && CLEAN_HN="portix-server"
echo "$CLEAN_HN" > "$TGT/etc/hostname"
sed -i "s|portix-server|$CLEAN_HN|g" "$TGT/etc/hosts" 2>/dev/null || true
echo "$LID" > "$TGT/etc/portix/lid-policy"
echo "$KEYMAP" > "$TGT/etc/portix/keymap"
echo "$GW_MODE" > "$TGT/etc/portix/initial-gw-mode"
touch "$TGT/etc/portix/.setup-done"
emit 80 "configure" "Applied hostname ($CLEAN_HN), lid ($LID), keymap ($KEYMAP), gw ($GW_MODE)" "Configured /etc/hostname, /etc/hosts, /etc/portix/*"

if [ -f "$TGT/usr/share/zoneinfo/$TZ" ] && [ ! -d "$TGT/usr/share/zoneinfo/$TZ" ]; then
    ln -sf "/usr/share/zoneinfo/$TZ" "$TGT/etc/localtime"
    echo "$TZ" > "$TGT/etc/timezone"
    emit 81 "configure" "Timezone set to $TZ" "ln -sf /usr/share/zoneinfo/$TZ /etc/localtime"
fi

if [ -n "$PW_FILE" ] && [ -s "$PW_FILE" ]; then
    PW="$(cat "$PW_FILE")"
    case "$PW" in
        *$(printf '\n')*|*$(printf '\r')*) die "Password cannot contain newlines" ;;
    esac
    printf 'root:%s\n' "$PW" | chroot "$TGT" chpasswd || die "Failed applying root password via chpasswd"
    mkdir -p "$TGT/etc/ssh/sshd_config.d"
    cat > "$TGT/etc/ssh/sshd_config.d/99-portix.conf" <<'SSHCONF'
PermitRootLogin yes
PasswordAuthentication yes
SSHCONF
    emit 82 "configure" "Root / SSH password updated" "chpasswd applied for root and SSH password login enabled"
else
    emit 82 "configure" "Root password kept locked (console-only / SSH keys)" "Set a password in Settings or via console later"
fi

if [ "$PROFILE" = "minimal" ]; then
    for s in docker.service docker.socket nginx.service mariadb.service; do
        rm -f "$TGT/etc/systemd/system/multi-user.target.wants/${s}" "$TGT/etc/systemd/system/sockets.target.wants/${s}"
    done
    emit 83 "configure" "Minimal Gateway profile selected (disabled docker/nginx/mariadb)" "Disabled hosting units for minimal footprint"
fi

UUID_P1="$(blkid -s UUID -o value "$P1")"
UUID_P2="$(blkid -s UUID -o value "$P2")"
[ -n "$UUID_P1" ] && [ -n "$UUID_P2" ] || die "Failed reading partition UUIDs"
cat > "$TGT/etc/fstab" <<EOF
UUID=$UUID_P2  /      ext4  defaults,noatime  0 1
UUID=$UUID_P1  /boot  vfat  defaults,umask=0077  0 2
EOF
emit 84 "configure" "Generated /etc/fstab" "ROOT UUID=$UUID_P2 · BOOT UUID=$UUID_P1"

emit 86 "bootloader" "Installing GRUB2 Legacy BIOS bootloader ($DISK)..." "grub-install --target=i386-pc --recheck $DISK"
mkdir -p "$TGT/var/log/portix"
for d in dev proc sys run; do mount --bind "/$d" "$TGT/$d"; done
# shellcheck disable=SC2086
if ! $LOW_PRIO chroot "$TGT" grub-install --target=i386-pc --recheck "$DISK" > "$GRUB_LOG" 2>&1; then
    ERR_TAIL="$(tail -n 3 "$GRUB_LOG" 2>/dev/null | tr '\n\"' '  ' | cut -c1-180)"
    die "GRUB BIOS install failed: $ERR_TAIL"
fi
while IFS= read -r l || [ -n "$l" ]; do
    if [ -n "$l" ]; then
        emit 88 "bootloader" "GRUB2 BIOS installed" "  $l"
    fi
done < "$GRUB_LOG"

if [ -d "$TGT/usr/lib/grub/x86_64-efi" ]; then
    emit 90 "bootloader" "Installing GRUB2 UEFI removable bootloader..." "grub-install --target=x86_64-efi --efi-directory=/boot --removable --no-nvram"
    # shellcheck disable=SC2086
    if ! $LOW_PRIO chroot "$TGT" grub-install --target=x86_64-efi --efi-directory=/boot --removable --no-nvram >>"$TGT/var/log/portix/install.log" 2>&1; then
        if [ "$SCHEME" = "gpt" ]; then
            die "GRUB2 UEFI bootloader install failed (see /var/log/portix/install.log)"
        fi
        emit 91 "bootloader" "Note: UEFI bootloader skipped/warned (BIOS MBR installed OK)" "UEFI grub-install non-zero on MBR disk; see /var/log/portix/install.log"
    fi
elif [ "$SCHEME" = "gpt" ]; then
    die "Missing /usr/lib/grub/x86_64-efi — cannot install UEFI bootloader on GPT disk"
fi

cat > "$TGT/boot/grub/grub.cfg" <<EOF
set timeout=3
set default=0
menuentry "PortixOS Server ($CLEAN_HN)" {
    search --no-floppy --fs-uuid --set=root $UUID_P1
    linux /vmlinuz root=UUID=$UUID_P2 rootfstype=ext4 rootwait rw quiet splash loglevel=0 udev.log_level=0 vt.global_cursor_default=0 plymouth.ignore-serial-consoles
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
for d in run sys proc dev boot; do umount -lf "$TGT/$d" 2>/dev/null || true; done
umount -lf "$TGT" 2>/dev/null || true
# shellcheck disable=SC2086
$LOW_PRIO sync

emit 100 "done" "Installation complete! Remove installer media and restart." "[DONE] PortixOS Server installed cleanly to $DISK ($SCHEME)."
