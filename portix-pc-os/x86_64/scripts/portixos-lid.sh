#!/bin/sh
# PortixOS PC Lid-Close Protection & Backlight Handler (invoked by acpid)
# Default server behavior: NEVER suspend when laptop lid closes;
# immediately turn LCD backlight OFF (0%) & blank fb0 to save heat/power/screen,
# then restore brightness cleanly when lid opens.
set -eu

CONF="/etc/portix/lid-policy"
STATE="/run/portixos-lid-state"
SAVED_BL="/run/portixos-saved-brightness"
MODE="server" # server (ignore+backlight-off) | ignore (ignore, keep screen) | suspend
[ -f "$CONF" ] && MODE="$(tr -d ' \t\r\n' < "$CONF" | tr 'A-Z' 'a-z')"

# Determine lid state ("open" or "closed") from arg or /proc/acpi/button/lid
ACTION="${1:-}"
if [ -z "$ACTION" ]; then
    if grep -qi 'closed' /proc/acpi/button/lid/*/state 2>/dev/null; then
        ACTION="close"
    else
        ACTION="open"
    fi
fi

set_backlight() {
    val="$1"
    for bl in /sys/class/backlight/*; do
        [ -d "$bl" ] || continue
        if [ "$val" = "off" ]; then
            if [ -f "$bl/brightness" ] && [ ! -f "$SAVED_BL.$(basename "$bl")" ]; then
                cat "$bl/brightness" > "$SAVED_BL.$(basename "$bl")" 2>/dev/null || true
            fi
            [ -w "$bl/bl_power" ] && echo 4 > "$bl/bl_power" 2>/dev/null || true
            [ -w "$bl/brightness" ] && echo 0 > "$bl/brightness" 2>/dev/null || true
        else
            [ -w "$bl/bl_power" ] && echo 0 > "$bl/bl_power" 2>/dev/null || true
            pref="$(cat /etc/portix/screen-brightness 2>/dev/null || echo 75)"
            case "$pref" in ""|*[!0-9]*) pref=75 ;; esac
            saved=""
            if [ -f "$SAVED_BL.$(basename "$bl")" ]; then
                saved="$(cat "$SAVED_BL.$(basename "$bl")" 2>/dev/null || true)"
            fi
            if [ -z "$saved" ] && [ -f "$bl/max_brightness" ]; then
                mx="$(cat "$bl/max_brightness" 2>/dev/null || echo 255)"
                saved="$(( (mx * pref) / 100 ))"
            fi
            [ -z "$saved" ] && saved=128
            [ "$saved" -lt 10 ] 2>/dev/null && saved=50
            [ -w "$bl/brightness" ] && echo "$saved" > "$bl/brightness" 2>/dev/null || true
            rm -f "$SAVED_BL.$(basename "$bl")" 2>/dev/null || true
        fi
    done
}

case "$ACTION" in
    close|closed)
        echo "closed" > "$STATE"
        case "$MODE" in
            suspend)
                logger -t portixos-lid "Lid closed -> suspending (policy=suspend)"
                echo mem > /sys/power/state 2>/dev/null || true
                ;;
            ignore)
                logger -t portixos-lid "Lid closed -> keeping server & screen awake (policy=ignore)"
                ;;
            *)
                set_backlight off
                [ -w /sys/class/graphics/fb0/blank ] && echo 4 > /sys/class/graphics/fb0/blank 2>/dev/null || true
                logger -t portixos-lid "Lid closed -> server stays ONLINE, LCD backlight OFF (policy=server)"
                ;;
        esac
        ;;
    open|opened)
        echo "open" > "$STATE"
        [ -w /sys/class/graphics/fb0/blank ] && echo 0 > /sys/class/graphics/fb0/blank 2>/dev/null || true
        set_backlight on
        logger -t portixos-lid "Lid opened -> LCD backlight restored"
        ;;
esac
