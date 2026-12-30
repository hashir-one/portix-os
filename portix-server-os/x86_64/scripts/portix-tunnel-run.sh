#!/bin/sh
# PortixOS Server Cloudflare Tunnel supervisor wrapper
# Prevents crash-loops on offline boots or dead-CMOS-battery clock skew (<2024).
set -eu

NAME="${1:-panel}"
METRICS="${2:-127.0.0.1:20241}"
CF_BIN="${3:-/usr/local/bin/cloudflared}"

BACKOFF=5
MAX_BACKOFF=60
LOG_PREFIX="[portix-tunnel-run:${NAME}]"

wait_for_clock() {
    yr="$(date +%Y 2>/dev/null || echo 1970)"
    if [ "${yr:-1970}" -ge 2024 ]; then
        return 0
    fi
    echo "$LOG_PREFIX System clock year=$yr (<2024); requesting chrony sync..." >&2
    command -v chronyc >/dev/null 2>&1 && chronyc -a makestep >/dev/null 2>&1 || true
    i=0
    while [ "$i" -lt 15 ]; do
        yr="$(date +%Y 2>/dev/null || echo 1970)"
        [ "${yr:-1970}" -ge 2024 ] && return 0
        sleep 2
        i=$((i + 1))
    done
    echo "$LOG_PREFIX Clock still <2024; proceeding cautiously (TLS may retry)." >&2
}

wait_for_dns() {
    if command -v getent >/dev/null 2>&1; then
        getent hosts region1.v2.argotunnel.com >/dev/null 2>&1 && return 0
        getent hosts cloudflare.com >/dev/null 2>&1 && return 0
        return 1
    fi
    return 0
}

wait_for_clock

while ! wait_for_dns; do
    echo "$LOG_PREFIX Waiting for DNS / internet before starting cloudflared (retry in ${BACKOFF}s)..." >&2
    sleep "$BACKOFF"
    BACKOFF=$((BACKOFF * 2))
    [ "$BACKOFF" -gt "$MAX_BACKOFF" ] && BACKOFF="$MAX_BACKOFF"
done

exec "$CF_BIN" tunnel --no-autoupdate --metrics "$METRICS" run
