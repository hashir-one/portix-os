#!/bin/sh
# PortixOS Server 1.0 "Kestrel" real systemd -> Plymouth milestone reporter.
# Parallel-safe & monotonic: tracks completed steps in /run/portix-boot-steps/
# and NEVER fakes progress when a service stalls.
set -eu

DIR="${PORTIX_BOOT_STEPS_DIR:-/run/portix-boot-steps}"
mkdir -p "$DIR"

if [ "${1:-}" = "--shutdown" ]; then
    shift
    MSG="${*:-Stopping services safely...}"
    if command -v plymouth >/dev/null 2>&1; then
        plymouth display-message --text="$MSG" 2>/dev/null || true
    fi
    exit 0
fi

STEP="${1:-}"
[ -n "$STEP" ] || exit 0
touch "$DIR/$STEP"

# On Live ISO, Docker is intentionally skipped (overlay2 on overlay root),
# so treat stack as auto-satisfied when .live-iso is present.
if [ -f /etc/portix/.live-iso ]; then
    touch "$DIR/stack"
fi

DONE=0
for s in kernel early network firewall stack console; do
    if [ -f "$DIR/$s" ]; then
        DONE=$((DONE + 1))
    fi
done

PCT=$((DONE * 100 / 6))
[ "$DONE" -ge 6 ] && PCT=100

if command -v plymouth >/dev/null 2>&1; then
    plymouth display-message --text="STEP:${DONE}" 2>/dev/null || true
    plymouth system-update --progress="$PCT" 2>/dev/null || true
fi

echo "STEP:${DONE} PCT:${PCT}"
exit 0
