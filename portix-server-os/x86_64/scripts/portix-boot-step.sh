#!/bin/sh
# PortixOS Server 1.0 "Kestrel" real systemd -> Plymouth milestone reporter.
# Parallel-safe & monotonic: tracks completed steps in /run/portix-boot-steps/
# and NEVER fakes progress when a service stalls.
set -eu

DIR="${PORTIX_BOOT_STEPS_DIR:-/run/portix-boot-steps}"
if [ ! -d "$DIR" ]; then
    mkdir -p "$DIR" 2>/dev/null || true
    chown root:portix-ui "$DIR" 2>/dev/null || true
    chmod 0775 "$DIR" 2>/dev/null || true
fi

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
case "$STEP" in
    kernel|early|network|firewall|stack|console) ;;
    *) exit 0 ;;
esac
touch "$DIR/$STEP" 2>/dev/null || true

# On Live ISO or minimal profile, Docker is intentionally skipped, so mark stack done.
if [ -f /etc/portix/.live-iso ] || { [ -d /etc/systemd/system/multi-user.target.wants ] && [ ! -e /etc/systemd/system/multi-user.target.wants/docker.service ]; }; then
    touch "$DIR/stack" 2>/dev/null || true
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
    plymouth update --status="STEP:${DONE}" 2>/dev/null || true
fi

echo "STEP:${DONE} PCT:${PCT}"
exit 0
