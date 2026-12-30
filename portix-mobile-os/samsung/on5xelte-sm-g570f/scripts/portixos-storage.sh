#!/bin/sh
# PortixOS Selectable Storage & External Data Drive Manager
# Pure POSIX sh (BusyBox ash + Alpine util-linux/e2fsprogs compatible)
# Installed at: /usr/local/bin/portixos-storage
#
# Config: /etc/portix/storage.conf
# State : /run/portixos-storage-state
# Flags : /run/portixos-storage-degraded
#
# Subcommands:
#   status [--json]
#   scan [--json]
#   format <dev> --yes-erase [--label PORTIX_DATA]
#   use <uuid|dev>
#   set <docker|sites|backups|mysql|apps|safe|all> <sd|internal> [--migrate] [--clean-old]
#   cleanup-old [docker|sites|backups|mysql|apps|all]
#   is-protected <category>
#   mount-boot
#   umount-shutdown
#   eject [--disable]
#   help

set -eu

CONF="${PORTIX_STORAGE_CONF:-/etc/portix/storage.conf}"
STATE_FILE="${PORTIX_STORAGE_STATE:-/run/portixos-storage-state}"
DEGRADED_FILE="${PORTIX_STORAGE_DEGRADED:-/run/portixos-storage-degraded}"
LOCK_DIR="${PORTIX_STORAGE_LOCK:-/run/portixos-storage.lock}"
BACKUP_LOCK="/run/portixos-backup.lock"
LOG_FILE="${PORTIX_STORAGE_LOG:-/var/log/portix/storage.log}"
SYS_BLOCK="${PORTIX_STORAGE_SYS_BLOCK:-/sys/block}"
PROC_MOUNTS="${PORTIX_STORAGE_PROC_MOUNTS:-/proc/mounts}"
DEFAULT_MOUNT="/mnt/portix-data"
DEFAULT_LABEL="PORTIX_DATA"
HEADROOM_KB=262144   # 256 MiB free-space safety margin during migrations
BOOT_WAIT_TICKS=16   # 16 * 0.5s = 8s max wait for mmcblk1 at early boot

ALL_CATS="docker sites backups mysql apps"
SAFE_CATS="docker sites backups apps"

log_msg() {
    mkdir -p "$(dirname "$LOG_FILE")" 2>/dev/null || true
    printf '%s %s\n' "$(date -Iseconds 2>/dev/null || date)" "$1" >> "$LOG_FILE" 2>/dev/null || true
}

say() {
    printf '%s\n' "$1"
    log_msg "$1"
}

die() {
    printf 'ERROR: %s\n' "$1" >&2
    log_msg "ERROR: $1"
    exit 1
}

is_uint() {
    case "${1:-}" in
        ''|*[!0-9]*) return 1 ;;
        *) return 0 ;;
    esac
}

json_escape() {
    printf '%s' "${1:-}" | tr '\r\n\t' '   ' | sed 's/\\/\\\\/g; s/"/\\"/g'
}

acquire_lock() {
    mkdir -p "$(dirname "$LOCK_DIR")" 2>/dev/null || true
    if ! mkdir "$LOCK_DIR" 2>/dev/null; then
        die "Another storage operation is already running ($LOCK_DIR)."
    fi
    trap 'rmdir "$LOCK_DIR" 2>/dev/null || true' EXIT INT TERM
}

release_lock() {
    rmdir "$LOCK_DIR" 2>/dev/null || true
    trap - EXIT INT TERM
}

# --- Config helpers ---

init_default_vars() {
    DATA_ENABLED="0"
    DATA_UUID=""
    DATA_LABEL="$DEFAULT_LABEL"
    DATA_FSTYPE="ext4"
    DATA_MOUNT="$DEFAULT_MOUNT"
    TARGET_DOCKER="internal"
    TARGET_SITES="internal"
    TARGET_BACKUPS="internal"
    TARGET_MYSQL="internal"
    TARGET_APPS="internal"
}

load_conf() {
    init_default_vars
    [ -r "$CONF" ] || return 0
    while IFS='=' read -r _k _v; do
        # Skip blanks and comments
        case "$_k" in
            ''|'#'*) continue ;;
        esac
        _k="$(printf '%s' "$_k" | tr -d ' \t\r')"
        _v="$(printf '%s' "$_v" | tr -d '\r' | sed 's/^[[:space:]]*//; s/[[:space:]]*$//')"
        case "$_k" in
            DATA_ENABLED)
                case "$_v" in 0|1) DATA_ENABLED="$_v" ;; esac ;;
            DATA_UUID)   DATA_UUID="$_v" ;;
            DATA_LABEL)  [ -n "$_v" ] && DATA_LABEL="$_v" ;;
            DATA_FSTYPE)
                case "$_v" in ext4|f2fs|exfat|vfat|sdfat) DATA_FSTYPE="$_v" ;; esac ;;
            DATA_MOUNT)
                case "$_v" in /*) DATA_MOUNT="$_v" ;; esac ;;
            TARGET_DOCKER)
                case "$_v" in internal|sd) TARGET_DOCKER="$_v" ;; esac ;;
            TARGET_SITES)
                case "$_v" in internal|sd) TARGET_SITES="$_v" ;; esac ;;
            TARGET_BACKUPS)
                case "$_v" in internal|sd) TARGET_BACKUPS="$_v" ;; esac ;;
            TARGET_MYSQL)
                case "$_v" in internal|sd) TARGET_MYSQL="$_v" ;; esac ;;
            TARGET_APPS)
                case "$_v" in internal|sd) TARGET_APPS="$_v" ;; esac ;;
        esac
    done < "$CONF"
}

save_conf() {
    _cdir="$(dirname "$CONF")"
    mkdir -p "$_cdir"
    _tmp="${CONF}.tmp.$$"
    cat > "$_tmp" <<EOF
# PortixOS Selectable Storage Configuration (managed by portixos-storage)
DATA_ENABLED=${DATA_ENABLED}
DATA_UUID=${DATA_UUID}
DATA_LABEL=${DATA_LABEL}
DATA_FSTYPE=${DATA_FSTYPE}
DATA_MOUNT=${DATA_MOUNT}
TARGET_DOCKER=${TARGET_DOCKER}
TARGET_SITES=${TARGET_SITES}
TARGET_BACKUPS=${TARGET_BACKUPS}
TARGET_MYSQL=${TARGET_MYSQL}
TARGET_APPS=${TARGET_APPS}
EOF
    chmod 0644 "$_tmp" 2>/dev/null || true
    mv -f "$_tmp" "$CONF"
}

write_state() {
    mkdir -p "$(dirname "$STATE_FILE")" 2>/dev/null || true
    _tmp="${STATE_FILE}.tmp.$$"
    printf '%s\n' "$1" > "$_tmp"
    mv -f "$_tmp" "$STATE_FILE"
}

# --- Category definitions ---

cat_path() {
    case "$1" in
        docker)  printf '/var/lib/docker' ;;
        sites)   printf '/var/www' ;;
        backups) printf '/var/backups/portixos' ;;
        mysql)   printf '/var/lib/mysql' ;;
        apps)    printf '/var/lib/portix/apps' ;;
        *) return 1 ;;
    esac
}

cat_subdir() {
    case "$1" in
        docker)  printf 'docker' ;;
        sites)   printf 'www' ;;
        backups) printf 'backups' ;;
        mysql)   printf 'mysql' ;;
        apps)    printf 'apps' ;;
        *) return 1 ;;
    esac
}

cat_extra_paths() {
    case "$1" in
        docker)  printf '/var/lib/containerd /var/lib/containerd-fuse-overlayfs' ;;
        *)       printf '' ;;
    esac
}

extra_subdir() {
    case "$1" in
        /var/lib/containerd)                printf 'containerd' ;;
        /var/lib/containerd-fuse-overlayfs) printf 'containerd-fuse-overlayfs' ;;
        *) return 1 ;;
    esac
}

cat_services() {
    case "$1" in
        docker)
            _list="docker"
            [ -x /etc/init.d/containerd ] && _list="$_list containerd"
            [ -x /etc/init.d/containerd-fuse-overlayfs ] && _list="$_list containerd-fuse-overlayfs"
            printf '%s' "$_list"
            ;;
        sites)
            _list="nginx"
            for _pf in /etc/init.d/php-fpm*; do
                [ -x "$_pf" ] || continue
                _list="$_list ${_pf##*/}"
            done
            [ "$_list" = "nginx" ] && _list="nginx php-fpm83"
            printf '%s' "$_list"
            ;;
        backups) printf '' ;;
        mysql)   printf 'mariadb' ;;
        apps)    printf '' ;;
        *) return 1 ;;
    esac
}

cat_requires_posix() {
    case "$1" in
        docker|sites|mysql|apps) return 0 ;;
        backups) return 1 ;;
        *) return 0 ;;
    esac
}

cat_needs_private() {
    [ "$1" = "docker" ]
}

cat_target() {
    case "$1" in
        docker)  printf '%s' "$TARGET_DOCKER" ;;
        sites)   printf '%s' "$TARGET_SITES" ;;
        backups) printf '%s' "$TARGET_BACKUPS" ;;
        mysql)   printf '%s' "$TARGET_MYSQL" ;;
        apps)    printf '%s' "$TARGET_APPS" ;;
        *) return 1 ;;
    esac
}

set_cat_target_var() {
    case "$1" in
        docker)  TARGET_DOCKER="$2" ;;
        sites)   TARGET_SITES="$2" ;;
        backups) TARGET_BACKUPS="$2" ;;
        mysql)   TARGET_MYSQL="$2" ;;
        apps)    TARGET_APPS="$2" ;;
        *) return 1 ;;
    esac
}

cat_label() {
    case "$1" in
        docker)  printf 'Docker' ;;
        sites)   printf 'Websites' ;;
        backups) printf 'Backups' ;;
        mysql)   printf 'MariaDB' ;;
        apps)    printf 'Apps & Workers' ;;
        *) printf '%s' "$1" ;;
    esac
}

is_posix_fs() {
    case "${1:-}" in
        ext4|ext3|ext2|f2fs|btrfs|xfs) return 0 ;;
        *) return 1 ;;
    esac
}

# --- Block device & mount safety helpers ---

canon_dev() {
    if command -v readlink >/dev/null 2>&1; then
        readlink -f "$1" 2>/dev/null || printf '%s' "$1"
    else
        printf '%s' "$1"
    fi
}

parent_disk_name() {
    _b="${1##*/}"
    case "$_b" in
        mmcblk*p[0-9]*) printf '%s' "${_b%p[0-9]*}" ;;
        nvme*p[0-9]*)   printf '%s' "${_b%p[0-9]*}" ;;
        loop*p[0-9]*)   printf '%s' "${_b%p[0-9]*}" ;;
        sd[a-z]*[0-9]*) printf '%s' "$_b" | sed 's/[0-9]*$//' ;;
        *)              printf '%s' "$_b" ;;
    esac
}

first_partition_path() {
    _disk="$1"
    _b="${_disk##*/}"
    case "$_b" in
        mmcblk*|nvme*) printf '%sp1' "$_disk" ;;
        *)             printf '%s1' "$_disk" ;;
    esac
}

# Returns 0 (true) if device is forbidden (internal eMMC mmcblk0*, loop/zram/ram/dm, or backs OS mount)
is_protected_device() {
    _raw="${1:-}"
    [ -n "$_raw" ] || return 0
    _real="$(canon_dev "$_raw")"
    _base="${_real##*/}"
    _parent="$(parent_disk_name "$_base")"

    # Hard block: internal eMMC on SM-G570F and virtual block devices (cannot be overridden by env)
    case "$_base" in
        mmcblk0|mmcblk0p*|mmcblk0boot*|mmcblk0rpmb*|zram*|ram*|loop*|dm-*|mtd*)
            return 0
            ;;
    esac
    case "$_parent" in
        mmcblk0|zram*|ram*|loop*|dm-*|mtd*)
            return 0
            ;;
    esac

    # Block any device (or its parent disk) currently mounted on critical OS paths
    if [ -r "$PROC_MOUNTS" ]; then
        _sys_devs="$(awk '$2 == "/" || $2 == "/efs" || $2 == "/boot" || $2 == "/system" || $2 == "/vendor" || $2 == "/mnt/hostdata" || $2 == "/data" { print $1 }' "$PROC_MOUNTS" 2>/dev/null || true)"
        for _sdev in $_sys_devs; do
            case "$_sdev" in /dev/*) ;; *) continue ;; esac
            _sreal="$(canon_dev "$_sdev")"
            _sbase="${_sreal##*/}"
            _sparent="$(parent_disk_name "$_sbase")"
            if [ "$_base" = "$_sbase" ] || [ "$_parent" = "$_sparent" ] || [ "$_parent" = "$_sbase" ]; then
                return 0
            fi
        done
    fi

    return 1
}

is_mounted() {
    _mp="$1"
    [ -r "$PROC_MOUNTS" ] || return 1
    awk -v m="$_mp" '$2 == m { found=1 } END { exit !found }' "$PROC_MOUNTS"
}

mount_fstype() {
    _mp="$1"
    [ -r "$PROC_MOUNTS" ] || return 1
    awk -v m="$_mp" '$2 == m { fs=$3 } END { if (fs != "") print fs }' "$PROC_MOUNTS"
}

mount_source() {
    _mp="$1"
    [ -r "$PROC_MOUNTS" ] || return 1
    awk -v m="$_mp" '$2 == m { src=$1 } END { if (src != "") print src }' "$PROC_MOUNTS"
}

is_mount_ro() {
    _mp="$1"
    [ -r "$PROC_MOUNTS" ] || return 1
    _opts="$(awk -v m="$_mp" '$2 == m { opts=$4 } END { print opts }' "$PROC_MOUNTS")"
    case ",${_opts}," in
        *,ro,*) return 0 ;;
        *) return 1 ;;
    esac
}

# True ONLY when path is actually bind-mounted from the configured SD data drive
# (ignores Docker's own self-bind mount of /var/lib/docker on internal eMMC mmcblk0p24).
is_path_sd_mounted() {
    _mp_chk="$1"
    [ -n "$_mp_chk" ] || return 1
    is_mounted "$DATA_MOUNT" || return 1
    is_mounted "$_mp_chk" || return 1
    _dsrc="$(mount_source "$DATA_MOUNT" || true)"
    _msrc="$(mount_source "$_mp_chk" || true)"
    [ -n "$_dsrc" ] && [ -n "$_msrc" ] || return 1
    [ "$(canon_dev "$_msrc")" = "$(canon_dev "$_dsrc")" ]
}

is_cat_sd_mounted() {
    _cp="$(cat_path "$1" 2>/dev/null || true)"
    is_path_sd_mounted "$_cp"
}

# Portable blkid helpers (work with both util-linux blkid and BusyBox blkid)
get_blkid_tag() {
    _dev="$1"
    _tag="$2"
    [ -b "$_dev" ] || return 0
    _line="$(blkid "$_dev" 2>/dev/null | head -n 1 || true)"
    [ -n "$_line" ] || return 0
    printf '%s\n' "$_line" | sed -n "s/.*[[:space:]]${_tag}=\"\([^\"]*\)\".*/\1/p" | head -n 1
}

find_dev_by_uuid() {
    _want="$1"
    [ -n "$_want" ] || return 1
    _out="$(blkid 2>/dev/null | awk -v u="UUID=\"${_want}\"" 'index($0, u) { sub(":$", "", $1); print $1; exit }' || true)"
    if [ -n "$_out" ] && [ -b "$_out" ]; then
        printf '%s' "$_out"
        return 0
    fi
    return 1
}

find_dev_by_label() {
    _want="$1"
    [ -n "$_want" ] || return 1
    _out="$(blkid 2>/dev/null | awk -v l="LABEL=\"${_want}\"" 'index($0, l) { sub(":$", "", $1); print $1; exit }' || true)"
    if [ -n "$_out" ] && [ -b "$_out" ]; then
        printf '%s' "$_out"
        return 0
    fi
    return 1
}

dev_size_bytes() {
    _name="$1"
    _p="$(parent_disk_name "$_name")"
    _sf=""
    if [ -r "${SYS_BLOCK}/${_name}/size" ]; then
        _sf="${SYS_BLOCK}/${_name}/size"
    elif [ -r "${SYS_BLOCK}/${_p}/${_name}/size" ]; then
        _sf="${SYS_BLOCK}/${_p}/${_name}/size"
    fi
    if [ -n "$_sf" ]; then
        _sec="$(cat "$_sf" 2>/dev/null || echo 0)"
        if is_uint "$_sec"; then
            printf '%s' "$((_sec * 512))"
            return 0
        fi
    fi
    printf '0'
}

df_kb_field() {
    _path="$1"
    _col="$2" # 2=total, 3=used, 4=avail
    if [ ! -e "$_path" ]; then
        printf '0'
        return 0
    fi
    _val="$(df -Pk "$_path" 2>/dev/null | awk -v c="$_col" 'NR==2 { idx = (c==2 ? NF-4 : (c==3 ? NF-3 : NF-2)); if (idx >= 1) print $idx }' || echo 0)"
    is_uint "$_val" && printf '%s' "$_val" || printf '0'
}

dir_size_kb() {
    _path="$1"
    if [ ! -e "$_path" ]; then
        printf '0'
        return 0
    fi
    _val="$(du -skx "$_path" 2>/dev/null | awk '{ print $1 }' | head -n 1 || echo 0)"
    is_uint "$_val" && printf '%s' "$_val" || printf '0'
}

count_entries() {
    _path="$1"
    if [ ! -d "$_path" ]; then
        printf '0'
        return 0
    fi
    find "$_path" -xdev ! -type s ! -name '*.pid' 2>/dev/null | wc -l | tr -d ' \t\r\n'
}

tune_sd_scheduler() {
    _dev="$1"
    _parent="$(parent_disk_name "${_dev##*/}")"
    _sched="${SYS_BLOCK}/${_parent}/queue/scheduler"
    if [ -w "$_sched" ]; then
        if grep -qw "noop" "$_sched" 2>/dev/null; then
            printf 'noop\n' > "$_sched" 2>/dev/null || true
        elif grep -qw "none" "$_sched" 2>/dev/null; then
            printf 'none\n' > "$_sched" 2>/dev/null || true
        fi
    fi
    # Cap DMA transfer size to 64 KiB on external SD cards to avoid Exynos 3.18 card_busy_detect errors
    _maxkb="${SYS_BLOCK}/${_parent}/queue/max_sectors_kb"
    if [ -w "$_maxkb" ]; then
        _cur_kb="$(cat "$_maxkb" 2>/dev/null || echo 0)"
        if is_uint "$_cur_kb" && [ "$_cur_kb" -gt 64 ]; then
            printf '64\n' > "$_maxkb" 2>/dev/null || true
        fi
    fi
}

mount_data_fs() {
    _dev="$1"
    _mp="$2"
    _fs="$3"
    mkdir -p "$_mp"
    case "$_fs" in
        ext4)
            mount -t ext4 -o rw,noatime,data=ordered,errors=remount-ro "$_dev" "$_mp"
            ;;
        f2fs)
            mount -t f2fs -o rw,noatime "$_dev" "$_mp"
            ;;
        exfat|sdfat)
            mount -t exfat -o rw,noatime,utf8 "$_dev" "$_mp" 2>/dev/null || \
                mount -t sdfat -o rw,noatime,utf8 "$_dev" "$_mp"
            ;;
        vfat)
            mount -t vfat -o rw,noatime,utf8=1,umask=022 "$_dev" "$_mp"
            ;;
        *)
            mount -o rw,noatime "$_dev" "$_mp"
            ;;
    esac
}

ensure_sd_layout() {
    _mp="$1"
    mkdir -p "$_mp/docker" "$_mp/www" "$_mp/backups" "$_mp/mysql" "$_mp/apps"
    if [ ! -f "$_mp/.portix-data-marker" ]; then
        printf 'portixos-data-drive\ncreated=%s\n' "$(date -Iseconds 2>/dev/null || date)" > "$_mp/.portix-data-marker" 2>/dev/null || true
    fi
    if is_posix_fs "$(mount_fstype "$_mp" || true)"; then
        chmod 0711 "$_mp/docker" 2>/dev/null || true
        chown www-data:www-data "$_mp/www" 2>/dev/null || true
        chmod 0755 "$_mp/www" 2>/dev/null || true
        chmod 0700 "$_mp/backups" 2>/dev/null || true
        chown mysql:mysql "$_mp/mysql" 2>/dev/null || true
        chmod 0750 "$_mp/mysql" 2>/dev/null || true
        chmod 0755 "$_mp/apps" 2>/dev/null || true
    fi
}

bind_one_path() {
    _bsrc="$1"
    _bdst="$2"
    _bpriv="$3"
    mkdir -p "$_bsrc" "$_bdst"
    if is_path_sd_mounted "$_bdst"; then
        return 0
    fi
    # Detach any leftover non-SD self-bind mount (e.g. Docker's own internal eMMC bind)
    if is_mounted "$_bdst"; then
        umount "$_bdst" 2>/dev/null || return 1
    fi
    mount --bind "$_bsrc" "$_bdst" || return 1
    if [ "$_bpriv" -eq 1 ]; then
        mount --make-private "$_bdst" 2>/dev/null || true
    fi
    return 0
}

bind_mount_cat() {
    _cat="$1"
    _cpath="$(cat_path "$_cat")"
    _src="${DATA_MOUNT}/$(cat_subdir "$_cat")"
    _priv=0
    cat_needs_private "$_cat" && _priv=1
    bind_one_path "$_src" "$_cpath" "$_priv" || return 1
    for _ep in $(cat_extra_paths "$_cat"); do
        _esub="$(extra_subdir "$_ep" || true)"
        [ -n "$_esub" ] || continue
        _esrc="${DATA_MOUNT}/${_esub}"
        # Only bind extra dirs (e.g. containerd / fuse-overlayfs) if actually migrated to SD
        if [ -d "$_esrc" ]; then
            bind_one_path "$_esrc" "$_ep" "$_priv" || return 1
        fi
    done
    return 0
}

umount_one_path() {
    _upath="$1"
    if ! is_mounted "$_upath"; then
        return 0
    fi
    if umount "$_upath" 2>/dev/null; then
        return 0
    fi
    log_msg "WARN: Clean umount busy for $_upath — retrying lazy umount"
    umount -l "$_upath" 2>/dev/null || return 1
    return 0
}

umount_cat() {
    _cat="$1"
    # Unmount extra sub-stores first in reverse order (containerd-fuse-overlayfs -> containerd -> docker)
    _rev=""
    for _ep in $(cat_extra_paths "$_cat"); do
        _rev="${_ep} ${_rev}"
    done
    for _ep in $_rev; do
        is_path_sd_mounted "$_ep" && { umount_one_path "$_ep" || return 1; }
    done
    _cpath="$(cat_path "$_cat")"
    umount_one_path "$_cpath"
}

STOPPED_SVCS=""
stop_cat_services() {
    STOPPED_SVCS=""
    _svcs="$(cat_services "$1")"
    for _s in $_svcs; do
        if command -v rc-service >/dev/null 2>&1 && rc-service "$_s" status >/dev/null 2>&1; then
            say "Stopping service: $_s..."
            rc-service "$_s" stop >/dev/null 2>&1 || die "Failed to stop service $_s before migration."
            # Prepend so start_cat_services starts in exact reverse order (e.g. fuse-overlayfs -> containerd -> docker)
            STOPPED_SVCS="${_s} ${STOPPED_SVCS}"
        fi
    done
    [ -n "$STOPPED_SVCS" ] && sleep 1 || true
}

start_cat_services() {
    _svcs="$STOPPED_SVCS"
    _failed=0
    for _s in $_svcs; do
        if command -v rc-service >/dev/null 2>&1 && [ -x "/etc/init.d/$_s" ]; then
            say "Starting service: $_s..."
            if ! rc-service "$_s" start >/dev/null 2>&1; then
                log_msg "ERROR: Failed to start service $_s"
                _failed=1
            fi
        fi
    done
    return "$_failed"
}

resolve_configured_device() {
    _dev=""
    if [ -n "$DATA_UUID" ]; then
        _dev="$(find_dev_by_uuid "$DATA_UUID" || true)"
    fi
    if [ -z "$_dev" ] && [ -n "$DATA_LABEL" ]; then
        _dev="$(find_dev_by_label "$DATA_LABEL" || true)"
    fi
    if [ -n "$_dev" ] && ! is_protected_device "$_dev"; then
        printf '%s' "$_dev"
        return 0
    fi
    return 1
}

# --- Subcommands ---

cmd_scan() {
    _json=0
    [ "${1:-}" = "--json" ] && _json=1

    _first=1
    [ "$_json" -eq 1 ] && printf '['

    if [ -d "$SYS_BLOCK" ]; then
        for _entry in "$SYS_BLOCK"/mmcblk* "$SYS_BLOCK"/sd*; do
            [ -e "$_entry" ] || continue
            _dname="${_entry##*/}"
            case "$_dname" in
                mmcblk0*|*boot*|*rpmb*) continue ;;
            esac
            _dpath="/dev/${_dname}"
            if is_protected_device "$_dpath"; then
                continue
            fi
            _dbytes="$(dev_size_bytes "$_dname")"
            _model="$(tr -d '\r\n' < "$_entry/device/name" 2>/dev/null || tr -d '\r\n' < "$_entry/device/model" 2>/dev/null || printf 'SD/USB Drive')"

            # Check partitions first; if none exist, emit the raw disk itself
            _has_part=0
            for _pentry in "$_entry"/"${_dname}"*; do
                [ -d "$_pentry" ] && [ -f "$_pentry/partition" ] || continue
                _has_part=1
                _pname="${_pentry##*/}"
                _ppath="/dev/${_pname}"
                if is_protected_device "$_ppath"; then
                    continue
                fi
                _pbytes="$(dev_size_bytes "$_pname")"
                _uuid="$(get_blkid_tag "$_ppath" UUID)"
                _label="$(get_blkid_tag "$_ppath" LABEL)"
                _fstype="$(get_blkid_tag "$_ppath" TYPE)"
                _posix=0
                is_posix_fs "$_fstype" && _posix=1
                _is_cur=0
                if [ -n "$DATA_UUID" ] && [ "$_uuid" = "$DATA_UUID" ]; then
                    _is_cur=1
                fi
                if [ "$_json" -eq 1 ]; then
                    [ "$_first" -eq 1 ] && _first=0 || printf ','
                    printf '{"disk":"%s","dev":"%s","size_bytes":%s,"model":"%s","is_partition":true,"uuid":"%s","label":"%s","fstype":"%s","posix":%s,"configured":%s}' \
                        "$(json_escape "$_dpath")" "$(json_escape "$_ppath")" "$_pbytes" \
                        "$(json_escape "$_model")" "$(json_escape "$_uuid")" "$(json_escape "$_label")" \
                        "$(json_escape "$_fstype")" "$([ "$_posix" -eq 1 ] && printf true || printf false)" \
                        "$([ "$_is_cur" -eq 1 ] && printf true || printf false)"
                else
                    printf '%-16s  disk=%-12s  size=%sB  fs=%-6s  label=%-12s  uuid=%s  model=%s\n' \
                        "$_ppath" "$_dname" "$_pbytes" "${_fstype:-raw}" "${_label:--}" "${_uuid:--}" "$_model"
                fi
            done

            if [ "$_has_part" -eq 0 ]; then
                _uuid="$(get_blkid_tag "$_dpath" UUID)"
                _label="$(get_blkid_tag "$_dpath" LABEL)"
                _fstype="$(get_blkid_tag "$_dpath" TYPE)"
                _posix=0
                is_posix_fs "$_fstype" && _posix=1
                if [ "$_json" -eq 1 ]; then
                    [ "$_first" -eq 1 ] && _first=0 || printf ','
                    printf '{"disk":"%s","dev":"%s","size_bytes":%s,"model":"%s","is_partition":false,"uuid":"%s","label":"%s","fstype":"%s","posix":%s,"configured":false}' \
                        "$(json_escape "$_dpath")" "$(json_escape "$_dpath")" "$_dbytes" \
                        "$(json_escape "$_model")" "$(json_escape "$_uuid")" "$(json_escape "$_label")" \
                        "$(json_escape "$_fstype")" "$([ "$_posix" -eq 1 ] && printf true || printf false)"
                else
                    printf '%-16s  disk=%-12s  size=%sB  fs=%-6s  label=%-12s  uuid=%s  model=%s  (unpartitioned)\n' \
                        "$_dpath" "$_dname" "$_dbytes" "${_fstype:-raw}" "${_label:--}" "${_uuid:--}" "$_model"
                fi
            fi
        done
    fi

    [ "$_json" -eq 1 ] && printf ']\n'
    return 0
}

cmd_status() {
    _json=0
    [ "${1:-}" = "--json" ] && _json=1

    _state="INTERNAL_ONLY"
    [ -r "$STATE_FILE" ] && _state="$(head -n 1 "$STATE_FILE" | tr -d '\r')"
    _state_code="${_state%%|*}"
    _degraded=0
    [ -f "$DEGRADED_FILE" ] && _degraded=1

    _int_tot="$(df_kb_field / 2)"
    _int_used="$(df_kb_field / 3)"
    _int_free="$(df_kb_field / 4)"

    _sd_mounted=0
    _sd_ro=0
    _sd_tot=0
    _sd_used=0
    _sd_free=0
    _sd_live_fs=""
    _sd_live_dev=""
    if is_mounted "$DATA_MOUNT"; then
        _sd_mounted=1
        is_mount_ro "$DATA_MOUNT" && _sd_ro=1
        _sd_tot="$(df_kb_field "$DATA_MOUNT" 2)"
        _sd_used="$(df_kb_field "$DATA_MOUNT" 3)"
        _sd_free="$(df_kb_field "$DATA_MOUNT" 4)"
        _sd_live_fs="$(mount_fstype "$DATA_MOUNT" || true)"
        _sd_live_dev="$(mount_source "$DATA_MOUNT" || true)"
    fi

    if [ "$_json" -eq 1 ]; then
        printf '{"enabled":%s,"state":"%s","degraded":%s,"uuid":"%s","label":"%s","fstype":"%s","mount":"%s","mounted":%s,"readonly":%s,"device":"%s","internal_total_kb":%s,"internal_used_kb":%s,"internal_free_kb":%s,"sd_total_kb":%s,"sd_used_kb":%s,"sd_free_kb":%s,"categories":[' \
            "$([ "$DATA_ENABLED" = "1" ] && printf true || printf false)" \
            "$(json_escape "$_state_code")" \
            "$([ "$_degraded" -eq 1 ] && printf true || printf false)" \
            "$(json_escape "$DATA_UUID")" "$(json_escape "$DATA_LABEL")" \
            "$(json_escape "${_sd_live_fs:-$DATA_FSTYPE}")" "$(json_escape "$DATA_MOUNT")" \
            "$([ "$_sd_mounted" -eq 1 ] && printf true || printf false)" \
            "$([ "$_sd_ro" -eq 1 ] && printf true || printf false)" \
            "$(json_escape "$_sd_live_dev")" \
            "$_int_tot" "$_int_used" "$_int_free" \
            "$_sd_tot" "$_sd_used" "$_sd_free"

        _first=1
        for _cat in $ALL_CATS; do
            _cp="$(cat_path "$_cat")"
            _sub="$(cat_subdir "$_cat")"
            _tgt="$(cat_target "$_cat")"
            _bm=0
            is_cat_sd_mounted "$_cat" && _bm=1
            _sz="$(dir_size_kb "$_cp")"
            _old_path="${_cp}.pre-migrate"
            _sd_old_path="${DATA_MOUNT}/${_sub}.pre-migrate"
            _has_old=0
            _old_kb=0
            if [ -d "$_old_path" ]; then
                _has_old=1
                _old_kb="$(dir_size_kb "$_old_path")"
            elif [ "$_sd_mounted" -eq 1 ] && [ -d "$_sd_old_path" ]; then
                _has_old=1
                _old_kb="$(dir_size_kb "$_sd_old_path")"
            fi
            for _ep in $(cat_extra_paths "$_cat"); do
                [ -d "$_ep" ] && _sz=$((_sz + $(dir_size_kb "$_ep")))
                _esub="$(extra_subdir "$_ep" || true)"
                if [ -d "${_ep}.pre-migrate" ]; then
                    _has_old=1
                    _old_kb=$((_old_kb + $(dir_size_kb "${_ep}.pre-migrate")))
                elif [ "$_sd_mounted" -eq 1 ] && [ -n "$_esub" ] && [ -d "${DATA_MOUNT}/${_esub}.pre-migrate" ]; then
                    _has_old=1
                    _old_kb=$((_old_kb + $(dir_size_kb "${DATA_MOUNT}/${_esub}.pre-migrate")))
                fi
            done
            _req_posix=0
            cat_requires_posix "$_cat" && _req_posix=1
            [ "$_first" -eq 1 ] && _first=0 || printf ','
            printf '{"key":"%s","label":"%s","path":"%s","target":"%s","mounted":%s,"size_kb":%s,"has_old":%s,"old_kb":%s,"requires_posix":%s}' \
                "$_cat" "$(json_escape "$(cat_label "$_cat")")" "$(json_escape "$_cp")" \
                "$_tgt" "$([ "$_bm" -eq 1 ] && printf true || printf false)" \
                "$_sz" "$([ "$_has_old" -eq 1 ] && printf true || printf false)" \
                "$_old_kb" "$([ "$_req_posix" -eq 1 ] && printf true || printf false)"
        done
        printf ']}\n'
    else
        printf '=== PortixOS Storage Status ===\n'
        printf 'State       : %s%s\n' "$_state_code" "$([ "$_degraded" -eq 1 ] && printf ' [DEGRADED]' || printf '')"
        printf 'Internal /  : %s KB free / %s KB total\n' "$_int_free" "$_int_tot"
        if [ "$DATA_ENABLED" = "1" ]; then
            printf 'Data Drive  : UUID=%s LABEL=%s FS=%s MOUNT=%s\n' "${DATA_UUID:-none}" "$DATA_LABEL" "${_sd_live_fs:-$DATA_FSTYPE}" "$DATA_MOUNT"
            if [ "$_sd_mounted" -eq 1 ]; then
                printf 'SD Space    : %s KB free / %s KB total (%s%s)\n' "$_sd_free" "$_sd_tot" "$_sd_live_dev" "$([ "$_sd_ro" -eq 1 ] && printf ', READ-ONLY' || printf '')"
            else
                printf 'SD Space    : NOT MOUNTED\n'
            fi
        else
            printf 'Data Drive  : disabled (internal eMMC only)\n'
        fi
        printf 'Categories  :\n'
        for _cat in $ALL_CATS; do
            _cp="$(cat_path "$_cat")"
            _tgt="$(cat_target "$_cat")"
            _bm="internal"
            is_cat_sd_mounted "$_cat" && _bm="bind-mounted"
            _old_note=""
            [ -d "${_cp}.pre-migrate" ] && _old_note=" [old copy: $(dir_size_kb "${_cp}.pre-migrate") KB]"
            printf '  %-10s %-22s target=%-8s state=%s%s\n' "$_cat" "$_cp" "$_tgt" "$_bm" "$_old_note"
        done
    fi
}

cmd_format() {
    _raw_dev="${1:-}"
    [ -n "$_raw_dev" ] || die "Usage: portixos-storage format <dev> --yes-erase [--label PORTIX_DATA]"
    shift

    _confirmed=0
    _label="$DEFAULT_LABEL"
    while [ $# -gt 0 ]; do
        case "$1" in
            --yes-erase) _confirmed=1 ;;
            --label) shift; _label="${1:-$DEFAULT_LABEL}" ;;
            *) die "Unknown option: $1" ;;
        esac
        shift
    done

    [ "$_confirmed" -eq 1 ] || die "Refusing to erase $_raw_dev without explicit --yes-erase flag."
    [ -b "$_raw_dev" ] || die "Device not found or not a block device: $_raw_dev"

    _dev="$(canon_dev "$_raw_dev")"
    if is_protected_device "$_dev"; then
        die "SAFETY BLOCK: Refusing to format protected/system/internal device: $_dev"
    fi

    # Accept either whole disk (/dev/mmcblk1) or partition (/dev/mmcblk1p1) -> normalize to parent disk
    _pname="$(parent_disk_name "${_dev##*/}")"
    _disk="/dev/${_pname}"
    if is_protected_device "$_disk"; then
        die "SAFETY BLOCK: Refusing to format protected/system disk: $_disk"
    fi

    command -v fdisk >/dev/null 2>&1 || die "fdisk not installed (install util-linux)."
    command -v mkfs.ext4 >/dev/null 2>&1 || die "mkfs.ext4 not installed (install e2fsprogs)."

    acquire_lock

    # Unmount anything mounted from this disk (refuse if any active Portix category is still using it!)
    for _cat in $ALL_CATS; do
        _cp="$(cat_path "$_cat")"
        if is_cat_sd_mounted "$_cat"; then
            _msrc="$(mount_source "$_cp" || true)"
            case "$_msrc" in
                /dev/"${_pname}"*|"${DATA_MOUNT}"*)
                    die "Active category '$_cat' is currently mounted from $_disk. Migrate it back to internal or run 'eject' first."
                    ;;
            esac
        fi
    done

    if is_mounted "$DATA_MOUNT"; then
        _msrc="$(mount_source "$DATA_MOUNT" || true)"
        case "$_msrc" in
            /dev/"${_pname}"*)
                umount "$DATA_MOUNT" || die "Failed to unmount $DATA_MOUNT ($_msrc)."
                ;;
        esac
    fi

    # Unmount any other mounted partitions belonging to this disk
    if [ -r "$PROC_MOUNTS" ]; then
        _mpts="$(awk -v p="/dev/${_pname}" '$1 == p || $1 ~ ("^" p "p?[0-9]+$") { print $2 }' "$PROC_MOUNTS" || true)"
        for _m in $_mpts; do
            umount "$_m" || die "Failed to unmount $_m before formatting $_disk."
        done
    fi

    say "Wiping partition header on $_disk..."
    if command -v wipefs >/dev/null 2>&1; then
        for _wp in "$_disk"* ; do
            [ -b "$_wp" ] && wipefs -a "$_wp" >/dev/null 2>&1 || true
        done
    fi
    dd if=/dev/zero of="$_disk" bs=1048576 count=4 conv=fsync >/dev/null 2>&1 || die "Failed to clear header on $_disk."

    say "Creating single primary Linux partition on $_disk..."
    printf 'o\nn\np\n1\n\n\nw\n' | fdisk "$_disk" >/dev/null 2>&1 || die "fdisk failed on $_disk."
    command -v blockdev >/dev/null 2>&1 && blockdev --rereadpt "$_disk" >/dev/null 2>&1 || true
    command -v partprobe >/dev/null 2>&1 && partprobe "$_disk" >/dev/null 2>&1 || true
    command -v mdev >/dev/null 2>&1 && mdev -s 2>/dev/null || true

    _part="$(first_partition_path "$_disk")"
    _i=0
    while [ ! -b "$_part" ] && [ "$_i" -lt 10 ]; do
        sleep 1
        command -v mdev >/dev/null 2>&1 && mdev -s 2>/dev/null || true
        _i=$((_i + 1))
    done
    [ -b "$_part" ] || die "Partition $_part did not appear after partitioning $_disk."

    say "Formatting $_part as ext4 (label=$_label, -m 1 reserved, journaling enabled, 3.18-compatible, nodiscard)..."
    # Disable mke2fs 1.47+ defaults unsupported by Linux 3.18.140 (metadata_csum_seed=0x2000, orphan_file, metadata_csum, 64bit)
    # and skip discard (-E nodiscard) so marginal microSD cards never stall during formatting.
    mkfs.ext4 -F -m 1 -E nodiscard -O ^64bit,^metadata_csum,^metadata_csum_seed,^orphan_file -L "$_label" "$_part" >/dev/null 2>&1 || \
        mkfs.ext4 -F -m 1 -E nodiscard -O ^metadata_csum,^64bit -L "$_label" "$_part" >/dev/null 2>&1 || \
        die "mkfs.ext4 failed on $_part."
    sync

    _uuid="$(get_blkid_tag "$_part" UUID)"
    [ -n "$_uuid" ] || die "Could not read UUID from newly formatted $_part."

    release_lock
    cmd_use "$_uuid"
    say "OK: Formatted $_part as ext4 (UUID=$_uuid, label=$_label) and mounted at $DATA_MOUNT."
}

cmd_use() {
    _ref="${1:-}"
    [ -n "$_ref" ] || die "Usage: portixos-storage use <uuid|dev>"

    _dev=""
    if [ -b "$_ref" ]; then
        _dev="$(canon_dev "$_ref")"
    else
        _dev="$(find_dev_by_uuid "$_ref" || find_dev_by_label "$_ref" || true)"
    fi
    [ -n "$_dev" ] && [ -b "$_dev" ] || die "Could not find block device for: $_ref"
    if is_protected_device "$_dev"; then
        die "SAFETY BLOCK: Refusing to use protected/system/internal device: $_dev"
    fi

    _fstype="$(get_blkid_tag "$_dev" TYPE)"
    [ -n "$_fstype" ] || die "No filesystem detected on $_dev. Format it first (portixos-storage format)."
    _uuid="$(get_blkid_tag "$_dev" UUID)"
    [ -n "$_uuid" ] || die "No UUID detected on $_dev."
    _label="$(get_blkid_tag "$_dev" LABEL)"
    [ -n "$_label" ] || _label="$DEFAULT_LABEL"

    acquire_lock
    if is_mounted "$DATA_MOUNT"; then
        _cur_src="$(mount_source "$DATA_MOUNT" || true)"
        if [ "$(canon_dev "$_cur_src")" != "$_dev" ]; then
            umount "$DATA_MOUNT" || die "Another drive is mounted at $DATA_MOUNT and busy."
        fi
    fi

    if ! is_mounted "$DATA_MOUNT"; then
        mount_data_fs "$_dev" "$DATA_MOUNT" "$_fstype" || die "Failed to mount $_dev ($_fstype) at $DATA_MOUNT."
    fi
    tune_sd_scheduler "$_dev"
    ensure_sd_layout "$DATA_MOUNT"

    DATA_ENABLED="1"
    DATA_UUID="$_uuid"
    DATA_LABEL="$_label"
    DATA_FSTYPE="$_fstype"
    DATA_MOUNT="$DEFAULT_MOUNT"
    save_conf
    rm -f "$DEGRADED_FILE"
    write_state "OK|${DATA_UUID}|${DATA_FSTYPE}|${DATA_MOUNT}"
    release_lock
    say "OK: Adopted $_dev (UUID=$_uuid, fs=$_fstype) at $DATA_MOUNT."
}

migrate_one() {
    _cat="$1"
    _dest_target="$2"
    _clean_old="$3"

    _cur_target="$(cat_target "$_cat")"
    _cp="$(cat_path "$_cat")"
    _sub="$(cat_subdir "$_cat")"
    _sd_dir="${DATA_MOUNT}/${_sub}"

    if [ "$_dest_target" = "sd" ]; then
        [ "$DATA_ENABLED" = "1" ] || die "External data drive is not enabled. Run 'format' or 'use' first."
        is_mounted "$DATA_MOUNT" || die "External data drive is not mounted at $DATA_MOUNT."
        is_mount_ro "$DATA_MOUNT" && die "External data drive at $DATA_MOUNT is mounted read-only."
        _live_fs="$(mount_fstype "$DATA_MOUNT" || printf '%s' "$DATA_FSTYPE")"
        if cat_requires_posix "$_cat" && ! is_posix_fs "$_live_fs"; then
            die "Category '$_cat' requires POSIX filesystem (ext4/f2fs); $DATA_MOUNT is $_live_fs."
        fi
    fi

    # Fast path if already routed & in desired mount state
    if [ "$_cur_target" = "$_dest_target" ]; then
        if [ "$_dest_target" = "sd" ] && is_cat_sd_mounted "$_cat"; then
            say "Category '$_cat' is already active on SD."
            return 0
        fi
        if [ "$_dest_target" = "internal" ] && ! is_cat_sd_mounted "$_cat"; then
            say "Category '$_cat' is already on internal eMMC."
            return 0
        fi
    fi

    # Guard against active backup when moving backups
    if [ "$_cat" = "backups" ] && [ -d "$BACKUP_LOCK" ]; then
        die "A backup is currently in progress ($BACKUP_LOCK). Retry after it finishes."
    fi

    # Build list of extra co-managed paths (e.g. /var/lib/containerd and /var/lib/containerd-fuse-overlayfs for docker)
    _active_extras=""
    for _ep in $(cat_extra_paths "$_cat"); do
        if [ "$_dest_target" = "sd" ]; then
            [ -d "$_ep" ] && _active_extras="${_active_extras} ${_ep}"
        else
            is_path_sd_mounted "$_ep" && _active_extras="${_active_extras} ${_ep}"
        fi
    done

    if [ "$_dest_target" = "sd" ]; then
        _old_backup="${_cp}.pre-migrate"
        [ ! -e "$_old_backup" ] || die "Rollback copy $_old_backup already exists. Run 'portixos-storage cleanup-old $_cat' or inspect it first."
        for _ep in $_active_extras; do
            [ ! -e "${_ep}.pre-migrate" ] || die "Rollback copy ${_ep}.pre-migrate already exists. Run 'portixos-storage cleanup-old $_cat' first."
        done

        mkdir -p "$_cp" "$_sd_dir"
        _src_kb="$(dir_size_kb "$_cp")"
        for _ep in $_active_extras; do
            _src_kb=$((_src_kb + $(dir_size_kb "$_ep")))
        done
        _dst_free="$(df_kb_field "$DATA_MOUNT" 4)"
        _need_kb=$((_src_kb + HEADROOM_KB))
        if [ "$_dst_free" -lt "$_need_kb" ]; then
            die "Not enough free space on $DATA_MOUNT for '$_cat' (need ${_need_kb} KB, have ${_dst_free} KB)."
        fi

        stop_cat_services "$_cat"
        _stage="${DATA_MOUNT}/.${_sub}.staging.$$"
        rm -rf "$_stage"
        mkdir -p "$_stage"

        # Copy & verify primary directory + any co-managed extra directories into staging first
        _all_paths="$_cp"
        for _ep in $_active_extras; do
            _all_paths="${_all_paths} ${_ep}"
        done
        _copied_stages="$_stage"
        for _p in $_all_paths; do
            if [ "$_p" = "$_cp" ]; then
                _psub="$_sub"
                _pstage="$_stage"
            else
                _psub="$(extra_subdir "$_p")"
                _pstage="${DATA_MOUNT}/.${_psub}.staging.$$"
                rm -rf "$_pstage"
                mkdir -p "$_pstage"
                _copied_stages="${_copied_stages} ${_pstage}"
            fi
            _pkb="$(dir_size_kb "$_p")"
            say "Copying $_p -> $_pstage (${_pkb} KB)..."
            if ! cp -a "$_p/." "$_pstage/"; then
                rm -rf $_copied_stages
                start_cat_services "$_cat" || true
                die "Copy failed for '$_p'. Original data on internal eMMC untouched."
            fi
            sync
            _src_cnt="$(count_entries "$_p")"
            _dst_cnt="$(count_entries "$_pstage")"
            if [ "$_src_cnt" != "$_dst_cnt" ]; then
                rm -rf $_copied_stages
                start_cat_services "$_cat" || true
                die "Entry count mismatch for '$_p' (src=$_src_cnt, dst=$_dst_cnt). Aborted cleanly."
            fi
        done

        # Swap staging dirs into final SD dirs, move internals -> .pre-migrate, create stubs
        _swapped=""
        for _p in $_all_paths; do
            if [ "$_p" = "$_cp" ]; then
                _psub="$_sub"
                _pstage="$_stage"
                _pdest="$_sd_dir"
            else
                _psub="$(extra_subdir "$_p")"
                _pstage="${DATA_MOUNT}/.${_psub}.staging.$$"
                _pdest="${DATA_MOUNT}/${_psub}"
            fi
            _orig_mode="$(stat -c '%a' "$_p" 2>/dev/null || printf '755')"
            _orig_uid="$(stat -c '%u' "$_p" 2>/dev/null || printf '0')"
            _orig_gid="$(stat -c '%g' "$_p" 2>/dev/null || printf '0')"

            if [ -d "$_pdest" ]; then
                _sd_prev="${DATA_MOUNT}/${_psub}.pre-swap.$$"
                mv "$_pdest" "$_sd_prev"
                mv "$_pstage" "$_pdest"
                rm -rf "$_sd_prev"
            else
                mv "$_pstage" "$_pdest"
            fi

            # Detach any non-SD self-bind mount (e.g. Docker's internal eMMC bind mount) before mv
            if is_mounted "$_p"; then
                if ! umount "$_p" 2>/dev/null; then
                    for _rp in $_swapped; do
                        rmdir "$_rp" 2>/dev/null || true
                        [ -d "${_rp}.pre-migrate" ] && mv "${_rp}.pre-migrate" "$_rp" 2>/dev/null || true
                    done
                    start_cat_services "$_cat" || true
                    die "Failed to unmount existing mount at $_p (still busy)."
                fi
            fi
            mv "$_p" "${_p}.pre-migrate" || {
                for _rp in $_swapped; do
                    rmdir "$_rp" 2>/dev/null || true
                    [ -d "${_rp}.pre-migrate" ] && mv "${_rp}.pre-migrate" "$_rp" 2>/dev/null || true
                done
                start_cat_services "$_cat" || true
                die "Failed to move $_p to ${_p}.pre-migrate."
            }
            mkdir -p "$_p"
            chown "${_orig_uid}:${_orig_gid}" "$_p" 2>/dev/null || true
            chmod "$_orig_mode" "$_p" 2>/dev/null || true
            _swapped="${_swapped} ${_p}"
        done

        if ! bind_mount_cat "$_cat"; then
            for _rp in $_swapped; do
                umount_one_path "$_rp" || true
                rmdir "$_rp" 2>/dev/null || true
                [ -d "${_rp}.pre-migrate" ] && mv "${_rp}.pre-migrate" "$_rp" 2>/dev/null || true
            done
            start_cat_services "$_cat" || true
            die "Bind mount failed for '$_cat'. Rolled back to internal eMMC."
        fi

        set_cat_target_var "$_cat" "sd"
        save_conf

        if ! start_cat_services "$_cat"; then
            log_msg "ERROR: Service restart failed after migrating '$_cat' to SD — rolling back"
            umount_cat "$_cat" || true
            for _rp in $_swapped; do
                rmdir "$_rp" 2>/dev/null || true
                [ -d "${_rp}.pre-migrate" ] && mv "${_rp}.pre-migrate" "$_rp" 2>/dev/null || true
            done
            set_cat_target_var "$_cat" "$_cur_target"
            save_conf
            start_cat_services "$_cat" || true
            die "Service health check failed after migrating '$_cat'. Rolled back to internal eMMC."
        fi

        if [ "$_clean_old" -eq 1 ]; then
            for _rp in $_swapped; do
                rm -rf "${_rp}.pre-migrate"
            done
            sync
            say "OK: Migrated '$_cat' -> SD and reclaimed ${_src_kb} KB from internal eMMC."
        else
            say "OK: Migrated '$_cat' -> SD. Rollback copy kept at $_old_backup (${_src_kb} KB total). Run 'portixos-storage cleanup-old $_cat' to reclaim space."
        fi
    else
        # Migrate sd -> internal
        if ! is_cat_sd_mounted "$_cat"; then
            set_cat_target_var "$_cat" "internal"
            save_conf
            say "OK: '$_cat' switched to internal (was not bind-mounted from SD)."
            return 0
        fi
        is_mounted "$DATA_MOUNT" || die "SD card not mounted; cannot read '$_cat' to migrate back to internal."

        _all_paths="$_cp"
        _src_kb="$(dir_size_kb "$_cp")"
        for _ep in $_active_extras; do
            _all_paths="${_all_paths} ${_ep}"
            _src_kb=$((_src_kb + $(dir_size_kb "$_ep")))
        done
        _int_free="$(df_kb_field / 4)"
        _need_kb=$((_src_kb + HEADROOM_KB))
        if [ "$_int_free" -lt "$_need_kb" ]; then
            die "Not enough free space on internal / for '$_cat' (need ${_need_kb} KB, have ${_int_free} KB)."
        fi

        stop_cat_services "$_cat"
        _copied_stages=""
        for _p in $_all_paths; do
            _pstage="${_p}.restore.$$"
            rm -rf "$_pstage"
            mkdir -p "$_pstage"
            _copied_stages="${_copied_stages} ${_pstage}"
            _pkb="$(dir_size_kb "$_p")"
            say "Copying $_p -> $_pstage (${_pkb} KB)..."
            if ! cp -a "$_p/." "$_pstage/"; then
                rm -rf $_copied_stages
                start_cat_services "$_cat" || true
                die "Copy back to internal failed for '$_p'. SD copy untouched."
            fi
            sync
            _src_cnt="$(count_entries "$_p")"
            _dst_cnt="$(count_entries "$_pstage")"
            if [ "$_src_cnt" != "$_dst_cnt" ]; then
                rm -rf $_copied_stages
                start_cat_services "$_cat" || true
                die "Entry count mismatch moving '$_p' back to internal (src=$_src_cnt, dst=$_dst_cnt)."
            fi
        done

        if ! umount_cat "$_cat"; then
            rm -rf $_copied_stages
            start_cat_services "$_cat" || true
            die "Failed to unmount $_cp before restoring internal directory."
        fi

        for _p in $_all_paths; do
            _stub_tmp="${_p}.stub.$$"
            mv "$_p" "$_stub_tmp"
            mv "${_p}.restore.$$" "$_p"
            rm -rf "$_stub_tmp"
        done

        set_cat_target_var "$_cat" "internal"
        save_conf

        if ! start_cat_services "$_cat"; then
            log_msg "ERROR: Service restart failed after restoring '$_cat' to internal — rolling back"
            for _p in $_all_paths; do
                mv "$_p" "${_p}.restore.$$" 2>/dev/null || true
                mkdir -p "$_p"
            done
            bind_mount_cat "$_cat" || true
            set_cat_target_var "$_cat" "sd"
            save_conf
            start_cat_services "$_cat" || true
            die "Service health check failed restoring '$_cat' to internal. Rolled back to SD."
        fi

        for _p in $_all_paths; do
            if [ "$_p" = "$_cp" ]; then
                _psub="$_sub"
            else
                _psub="$(extra_subdir "$_p")"
            fi
            _psddir="${DATA_MOUNT}/${_psub}"
            _psdold="${DATA_MOUNT}/${_psub}.pre-migrate"
            if [ "$_clean_old" -eq 1 ]; then
                rm -rf "$_psddir"
                [ "$_p" = "$_cp" ] && mkdir -p "$_psddir"
            elif [ -d "$_psddir" ] && [ ! -e "$_psdold" ]; then
                mv "$_psddir" "$_psdold"
                [ "$_p" = "$_cp" ] && mkdir -p "$_psddir"
            fi
        done
        sync
        if [ "$_clean_old" -eq 1 ]; then
            say "OK: Moved '$_cat' back to internal and cleaned SD copy."
        else
            say "OK: Moved '$_cat' back to internal. SD rollback copy kept on $DATA_MOUNT."
        fi
    fi
}

cmd_set() {
    _sel="${1:-}"
    _tgt="${2:-}"
    [ -n "$_sel" ] && [ -n "$_tgt" ] || die "Usage: portixos-storage set <cat|safe|all> <sd|internal> [--migrate] [--clean-old]"
    shift 2

    case "$_tgt" in sd|internal) ;; *) die "Target must be 'sd' or 'internal'." ;; esac

    _migrate=0
    _clean_old=0
    while [ $# -gt 0 ]; do
        case "$1" in
            --migrate) _migrate=1 ;;
            --clean-old) _clean_old=1 ;;
            *) die "Unknown option: $1" ;;
        esac
        shift
    done

    case "$_sel" in
        all)  _cats="$ALL_CATS" ;;
        safe) _cats="$SAFE_CATS" ;;
        docker|sites|backups|mysql|apps) _cats="$_sel" ;;
        *) die "Unknown category: $_sel (use docker, sites, backups, mysql, apps, safe, or all)." ;;
    esac

    acquire_lock
    for _c in $_cats; do
        if [ "$_migrate" -eq 1 ]; then
            migrate_one "$_c" "$_tgt" "$_clean_old"
        else
            if [ "$_tgt" = "sd" ]; then
                [ "$DATA_ENABLED" = "1" ] || die "External data drive not configured."
                if cat_requires_posix "$_c" && ! is_posix_fs "$DATA_FSTYPE"; then
                    die "Category '$_c' requires POSIX filesystem (ext4/f2fs); configured FS is $DATA_FSTYPE."
                fi
            fi
            set_cat_target_var "$_c" "$_tgt"
            save_conf
            say "Set target '$_c' = $_tgt (config only; no data moved)."
        fi
    done
    release_lock
}

cmd_cleanup_old() {
    _sel="${1:-all}"
    case "$_sel" in
        all) _cats="$ALL_CATS" ;;
        docker|sites|backups|mysql|apps) _cats="$_sel" ;;
        *) die "Unknown category: $_sel" ;;
    esac

    acquire_lock
    _total_kb=0
    for _c in $_cats; do
        _cp="$(cat_path "$_c")"
        _sub="$(cat_subdir "$_c")"
        _tgt="$(cat_target "$_c")"
        _int_old="${_cp}.pre-migrate"
        _sd_old="${DATA_MOUNT}/${_sub}.pre-migrate"

        if [ -d "$_int_old" ]; then
            if [ "$_tgt" = "sd" ] && is_cat_sd_mounted "$_c"; then
                _kb="$(dir_size_kb "$_int_old")"
                rm -rf "$_int_old"
                _total_kb=$((_total_kb + _kb))
                say "Removed internal rollback copy $_int_old (${_kb} KB)."
            else
                say "SKIP $_int_old: '$_c' is not actively bind-mounted from SD."
            fi
        fi

        if is_mounted "$DATA_MOUNT" && [ -d "$_sd_old" ]; then
            if [ "$_tgt" = "internal" ] && ! is_cat_sd_mounted "$_c"; then
                _kb="$(dir_size_kb "$_sd_old")"
                rm -rf "$_sd_old"
                _total_kb=$((_total_kb + _kb))
                say "Removed SD rollback copy $_sd_old (${_kb} KB)."
            else
                say "SKIP $_sd_old: '$_c' is not actively running on internal eMMC."
            fi
        fi

        for _ep in $(cat_extra_paths "$_c"); do
            _esub="$(extra_subdir "$_ep" || true)"
            if [ -d "${_ep}.pre-migrate" ]; then
                if [ "$_tgt" = "sd" ] && is_path_sd_mounted "$_ep"; then
                    _kb="$(dir_size_kb "${_ep}.pre-migrate")"
                    rm -rf "${_ep}.pre-migrate"
                    _total_kb=$((_total_kb + _kb))
                    say "Removed internal rollback copy ${_ep}.pre-migrate (${_kb} KB)."
                fi
            fi
            if is_mounted "$DATA_MOUNT" && [ -n "$_esub" ] && [ -d "${DATA_MOUNT}/${_esub}.pre-migrate" ]; then
                if [ "$_tgt" = "internal" ] && ! is_path_sd_mounted "$_ep"; then
                    _kb="$(dir_size_kb "${DATA_MOUNT}/${_esub}.pre-migrate")"
                    rm -rf "${DATA_MOUNT}/${_esub}.pre-migrate"
                    _total_kb=$((_total_kb + _kb))
                    say "Removed SD rollback copy ${DATA_MOUNT}/${_esub}.pre-migrate (${_kb} KB)."
                fi
            fi
        done
    done
    sync
    release_lock
    say "OK: Cleanup reclaimed ${_total_kb} KB."
}

cmd_is_protected() {
    _cat="${1:-}"
    [ -n "$_cat" ] || return 1
    [ "$DATA_ENABLED" = "1" ] || return 1
    [ "$(cat_target "$_cat" 2>/dev/null || printf internal)" = "sd" ] || return 1
    if is_cat_sd_mounted "$_cat"; then
        return 1
    fi
    return 0
}

cmd_mount_boot() {
    if [ "$DATA_ENABLED" != "1" ]; then
        rm -f "$DEGRADED_FILE"
        write_state "INTERNAL_ONLY"
        return 0
    fi

    # Wait briefly for slow microSD card enumeration on cold boot
    _dev=""
    _t=0
    while [ "$_t" -lt "$BOOT_WAIT_TICKS" ]; do
        _dev="$(resolve_configured_device || true)"
        [ -n "$_dev" ] && break
        sleep 1 2>/dev/null || break
        _t=$((_t + 2))
    done

    if [ -z "$_dev" ]; then
        write_state "MISSING_CARD|${DATA_UUID}|${DATA_FSTYPE}|${DATA_MOUNT}"
        : > "$DEGRADED_FILE"
        for _c in $ALL_CATS; do
            if [ "$(cat_target "$_c")" = "sd" ]; then
                printf '%s\n' "$_c" >> "$DEGRADED_FILE"
            fi
        done
        log_msg "WARN mount-boot: SD data drive (UUID=${DATA_UUID} LABEL=${DATA_LABEL}) not found — booting degraded on internal eMMC"
        return 0
    fi

    _live_fs="$(get_blkid_tag "$_dev" TYPE)"
    [ -n "$_live_fs" ] || _live_fs="$DATA_FSTYPE"

    if ! is_mounted "$DATA_MOUNT"; then
        if [ "$_live_fs" = "ext4" ] && command -v e2fsck >/dev/null 2>&1; then
            set +e
            e2fsck -p "$_dev" >>"$LOG_FILE" 2>&1
            _rc=$?
            set -e
            if [ "$_rc" -ge 4 ]; then
                write_state "MOUNT_FAILED|${DATA_UUID}|${_live_fs}|${DATA_MOUNT}"
                : > "$DEGRADED_FILE"
                for _c in $ALL_CATS; do
                    [ "$(cat_target "$_c")" = "sd" ] && printf '%s\n' "$_c" >> "$DEGRADED_FILE"
                done
                log_msg "ERROR mount-boot: e2fsck failed (rc=$_rc) on $_dev — refusing mount to protect data"
                return 0
            fi
        fi

        if ! mount_data_fs "$_dev" "$DATA_MOUNT" "$_live_fs" >>"$LOG_FILE" 2>&1; then
            write_state "MOUNT_FAILED|${DATA_UUID}|${_live_fs}|${DATA_MOUNT}"
            : > "$DEGRADED_FILE"
            for _c in $ALL_CATS; do
                [ "$(cat_target "$_c")" = "sd" ] && printf '%s\n' "$_c" >> "$DEGRADED_FILE"
            done
            log_msg "ERROR mount-boot: mount failed on $_dev ($_live_fs)"
            return 0
        fi
    fi

    tune_sd_scheduler "$_dev"
    ensure_sd_layout "$DATA_MOUNT"

    _degraded=0
    : > "${DEGRADED_FILE}.tmp"
    for _c in $ALL_CATS; do
        [ "$(cat_target "$_c")" = "sd" ] || continue
        if cat_requires_posix "$_c" && ! is_posix_fs "$_live_fs"; then
            printf '%s\n' "$_c" >> "${DEGRADED_FILE}.tmp"
            _degraded=1
            log_msg "WARN mount-boot: skipping bind-mount for '$_c' (non-POSIX $_live_fs)"
            continue
        fi
        if ! bind_mount_cat "$_c" >>"$LOG_FILE" 2>&1; then
            printf '%s\n' "$_c" >> "${DEGRADED_FILE}.tmp"
            _degraded=1
            log_msg "ERROR mount-boot: bind-mount failed for '$_c'"
        fi
    done

    if [ "$_degraded" -eq 1 ]; then
        mv -f "${DEGRADED_FILE}.tmp" "$DEGRADED_FILE"
        write_state "MOUNT_FAILED|${DATA_UUID}|${_live_fs}|${DATA_MOUNT}"
    else
        rm -f "${DEGRADED_FILE}.tmp" "$DEGRADED_FILE"
        write_state "OK|${DATA_UUID}|${_live_fs}|${DATA_MOUNT}"
        log_msg "INFO mount-boot: SD data drive ready ($_dev $_live_fs -> $DATA_MOUNT)"
    fi
    return 0
}

cmd_umount_shutdown() {
    sync
    # Detach optional SD overflow build swapfile before unmounting DATA_MOUNT
    if [ -n "${DATA_MOUNT:-}" ] && grep -q "${DATA_MOUNT}/.portix-build.swap" /proc/swaps 2>/dev/null; then
        swapoff "${DATA_MOUNT}/.portix-build.swap" 2>/dev/null || log_msg "WARN umount-shutdown: failed to swapoff SD build swap"
    fi
    # Reverse order so Docker/Nginx/MariaDB bind mounts detach cleanly before DATA_MOUNT
    for _c in apps mysql backups sites docker; do
        if is_cat_sd_mounted "$_c"; then
            umount_cat "$_c" || log_msg "WARN umount-shutdown: failed to unmount $_c"
        fi
    done
    sync
    if is_mounted "$DATA_MOUNT"; then
        if ! umount "$DATA_MOUNT" 2>/dev/null; then
            log_msg "WARN umount-shutdown: $DATA_MOUNT busy — falling back to lazy umount"
            umount -l "$DATA_MOUNT" 2>/dev/null || true
        fi
    fi
    sync
    return 0
}

cmd_eject() {
    _disable=0
    [ "${1:-}" = "--disable" ] && _disable=1

    acquire_lock
    for _c in $ALL_CATS; do
        if is_cat_sd_mounted "$_c"; then
            stop_cat_services "$_c"
        fi
    done
    cmd_umount_shutdown
    if [ "$_disable" -eq 1 ]; then
        DATA_ENABLED="0"
        save_conf
    fi
    write_state "EJECTED|${DATA_UUID}|${DATA_FSTYPE}|${DATA_MOUNT}"
    release_lock
    say "OK: Data drive safely unmounted and ready to eject."
}

cmd_help() {
    cat <<'EOF'
Usage: portixos-storage <command> [args]

Commands:
  status [--json]                                  Show internal & SD space and routing
  scan [--json]                                    List external SD/USB drives (excludes mmcblk0)
  format <dev> --yes-erase [--label PORTIX_DATA]   Partition & format SD card as ext4 (-m 1)
  use <uuid|dev>                                   Adopt an existing formatted partition by UUID
  set <cat|safe|all> <sd|internal> [--migrate] [--clean-old]
                                                   Route/migrate category (docker|sites|backups|mysql|apps)
  cleanup-old [cat|all]                            Delete verified .pre-migrate rollback copies
  is-protected <category>                          Exit 0 if category is routed to unmounted SD
  mount-boot                                       Mount configured SD drive & bind-mounts (boot)
  umount-shutdown                                  Flush & cleanly unmount bind-mounts + SD (shutdown)
  eject [--disable]                                Stop routed services & safely unmount SD
EOF
}

load_conf

ACTION="${1:-status}"
[ $# -gt 0 ] && shift

case "$ACTION" in
    status)          cmd_status "$@" ;;
    scan)            cmd_scan "$@" ;;
    format)          cmd_format "$@" ;;
    use)             cmd_use "$@" ;;
    set)             cmd_set "$@" ;;
    cleanup-old)     cmd_cleanup_old "$@" ;;
    is-protected)    cmd_is_protected "$@" ;;
    mount-boot)      cmd_mount_boot ;;
    umount-shutdown) cmd_umount_shutdown ;;
    eject)           cmd_eject "$@" ;;
    -h|--help|help)  cmd_help ;;
    *) die "Unknown command: $ACTION (run 'portixos-storage help')" ;;
esac
