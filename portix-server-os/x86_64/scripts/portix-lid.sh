#!/bin/sh
# PortixOS Server laptop lid-close protection
# Policies (/etc/portix/lid-policy): server (ignore suspend + LCD off) | ignore | suspend
set -u

POLICY="$(cat /etc/portix/lid-policy 2>/dev/null || echo server)"
RAW_BL="$(cat /etc/portix/screen-brightness 2>/dev/null || echo 75)"
case "$RAW_BL" in
    ''|*[!0-9]*) SAVED_BL=75 ;;
    *) SAVED_BL="$RAW_BL" ;;
esac
[ "$SAVED_BL" -gt 100 ] && SAVED_BL=100

set_backlight() {
    pct="$1"
    pwr="$2"
    for bl in /sys/class/backlight/*; do
        [ -d "$bl" ] || continue
        if [ -w "$bl/bl_power" ]; then
            echo "$pwr" > "$bl/bl_power" 2>/dev/null || true
        fi
        if [ -w "$bl/brightness" ] && [ -r "$bl/max_brightness" ]; then
            mx="$(cat "$bl/max_brightness" 2>/dev/null || echo 0)"
            case "$mx" in
                ''|*[!0-9]*|0) continue ;;
            esac
            val=$(( mx * pct / 100 ))
            [ "$pct" -gt 0 ] && [ "$val" -lt 1 ] && val=1
            echo "$val" > "$bl/brightness" 2>/dev/null || true
        fi
    done
}

STATE="open"
for f in /proc/acpi/button/lid/*/state; do
    [ -r "$f" ] || continue
    grep -qi 'closed' "$f" && STATE="closed"
done

case "$POLICY" in
    suspend)
        if [ "$STATE" = "closed" ]; then
            systemctl suspend 2>/dev/null || true
        else
            set_backlight "$SAVED_BL" 0
        fi
        ;;
    ignore)
        set_backlight "$SAVED_BL" 0
        ;;
    *)
        if [ "$STATE" = "closed" ]; then
            set_backlight 0 4
        else
            set_backlight "$SAVED_BL" 0
        fi
        ;;
esac
