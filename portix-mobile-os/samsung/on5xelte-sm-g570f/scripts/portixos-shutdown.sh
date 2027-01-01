#!/bin/sh
# PortixOS Graceful Shutdown / Restart / Recovery Sequence
# Usage: portixos-shutdown [reboot|poweroff|recovery] [noexec]

MODE="${1:-poweroff}"
NOEXEC="${2:-}"
LOCK="/run/portixos-shutdown.lock"
STAGE="/run/portixos-shutdown-stage"
LOG="/var/log/portixos-shutdown.log"

mkdir -p /run /var/log
if ! mkdir "$LOCK" 2>/dev/null; then
    exit 0
fi

log() {
    printf '%s %s\n' "$(date -Iseconds 2>/dev/null || date)" "$1" >> "$LOG"
}

stage() {
    printf '%s|%s\n' "$1" "$2" > "$STAGE"
    log "[$1%] $2"
}

SPLASH_MODE="shutdown"
DONE_TEXT="Safe to power off"
case "$MODE" in
    reboot)
        SPLASH_MODE="reboot"
        DONE_TEXT="Restarting now..."
        ;;
    recovery)
        SPLASH_MODE="recovery"
        DONE_TEXT="Rebooting to recovery..."
        ;;
esac

log "=== PortixOS graceful ${MODE} started ==="
stage 8 "Preparing ${MODE}..."

# Swap running HUD cleanly to the exit splash animation
if [ -x /usr/local/bin/portixos-ui ] && [ -c /dev/fb0 ]; then
    old_ui=$(pidof portixos-ui 2>/dev/null || true)
    if [ -n "$old_ui" ]; then
        kill $old_ui 2>/dev/null || true
        sleep 1
        kill -9 $(pidof portixos-ui 2>/dev/null) 2>/dev/null || true
    fi
    nohup /usr/local/bin/portixos-ui --mode "$SPLASH_MODE" >>/var/log/portixos-ui.log 2>&1 </dev/null &
    SPLASH_PID=$!
else
    SPLASH_PID=""
fi

stage 16 "Closing Cloudflare tunnels..."
rc-service portix-apps-tunnel stop >/dev/null 2>&1 || true
rc-service portix-panel-tunnel stop >/dev/null 2>&1 || true

stage 36 "Stopping Portix Panel..."
rc-service portix stop >/dev/null 2>&1 || true

stage 54 "Stopping Docker containers..."
rc-service docker stop >/dev/null 2>&1 || true

stage 68 "Stopping Nginx & PHP-FPM..."
rc-service nginx stop >/dev/null 2>&1 || true
rc-service php-fpm83 stop >/dev/null 2>&1 || true

stage 80 "Flushing MariaDB tablespaces..."
rc-service mariadb stop >/dev/null 2>&1 || true

stage 88 "Restoring battery & clocks..."
rc-service portixos-powerd stop >/dev/null 2>&1 || true
# Extra safety guarantee: never leave charge-pause stuck on after shutdown
[ -w /sys/class/power_supply/battery/batt_slate_mode ] && printf '0\n' > /sys/class/power_supply/battery/batt_slate_mode 2>/dev/null || true

stage 93 "Stopping fail2ban & SSH..."
rc-service fail2ban stop >/dev/null 2>&1 || true
rc-service sshd stop >/dev/null 2>&1 || true

stage 96 "Syncing filesystems..."
sync
sync
if [ -x /usr/local/bin/portixos-storage ]; then
    stage 97 "Unmounting data drive..."
    /usr/local/bin/portixos-storage umount-shutdown >>"$LOG" 2>&1 || true
    sync
fi

stage 100 "$DONE_TEXT"

# Let the exit splash finish its smooth fade to black (capped at 4s)
if [ -n "$SPLASH_PID" ]; then
    i=0
    while kill -0 "$SPLASH_PID" 2>/dev/null && [ "$i" -lt 4 ]; do
        sleep 1
        i=$((i + 1))
    done
fi

if [ "$SPLASH_MODE" = "shutdown" ] && [ -w /sys/class/backlight/panel/bl_power ]; then
    printf '0\n' > /sys/class/backlight/panel/brightness 2>/dev/null || true
    printf '4\n' > /sys/class/backlight/panel/bl_power 2>/dev/null || true
fi

log "=== Graceful stop complete (${MODE}) ==="
sync

if [ "$NOEXEC" = "noexec" ]; then
    exit 0
fi

case "$MODE" in
    reboot)
        exec /sbin/reboot
        ;;
    recovery)
        # BusyBox reboot drops extra args, so invoke Linux SYS_REBOOT(RESTART2, "recovery") directly.
        if [ -x /usr/local/bin/portixos-ui ]; then
            /usr/local/bin/portixos-ui --mode reboot-recovery && exit 0
            log "ERROR: portixos-ui --mode reboot-recovery failed, trying python3 syscall fallback"
        fi
        if [ -x /usr/bin/python3 ]; then
            /usr/bin/python3 -c 'import ctypes, os, sys
os.sync()
libc = ctypes.CDLL("libc.so.6", use_errno=True)
rc = libc.syscall(142, 0xfee1dead, 0x28121969, 0xa1b2c3d4, b"recovery")
sys.exit(0 if rc == 0 else (ctypes.get_errno() or 1))' && exit 0
            log "ERROR: python3 SYS_REBOOT recovery fallback failed"
        fi
        log "ERROR: Unable to trigger recovery reboot reason; aborting instead of silently restarting into PortixOS"
        exit 1
        ;;
    *)
        exec /sbin/poweroff
        ;;
esac
