#!/bin/sh
# PortixOS Server Cloudflare Tunnel supervisor wrapper
# Prevents crash-loops on offline boots or dead-CMOS-battery clock skew.
set -eu

NAME="${1:-panel}"
METRICS="${2:-127.0.0.1:20241}"
CF_BIN="${3:-/usr/local/bin/cloudflared}"
MIN_YEAR=2025

BACKOFF=5
MAX_BACKOFF=60
LOG_PREFIX="[portix-tunnel-run:${NAME}]"
SLEEP_PID=""

on_term() {
    [ -n "$SLEEP_PID" ] && kill "$SLEEP_PID" 2>/dev/null || true
    exit 0
}
trap on_term INT TERM

nap() {
    sleep "$1" &
    SLEEP_PID=$!
    wait "$SLEEP_PID" || true
    SLEEP_PID=""
}

wait_for_clock() {
    yr="$(date +%Y 2>/dev/null || echo 1970)"
    if [ "${yr:-1970}" -ge "$MIN_YEAR" ]; then
        return 0
    fi
    echo "$LOG_PREFIX System clock year=$yr (<$MIN_YEAR); requesting chrony sync..." >&2
    command -v chronyc >/dev/null 2>&1 && chronyc -a makestep >/dev/null 2>&1 || true
    i=0
    while [ "$i" -lt 15 ]; do
        yr="$(date +%Y 2>/dev/null || echo 1970)"
        [ "${yr:-1970}" -ge "$MIN_YEAR" ] && return 0
        nap 2
        i=$((i + 1))
    done
    echo "$LOG_PREFIX Clock still <$MIN_YEAR; proceeding cautiously (TLS may retry)." >&2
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
    nap "$BACKOFF"
    BACKOFF=$((BACKOFF * 2))
    [ "$BACKOFF" -gt "$MAX_BACKOFF" ] && BACKOFF="$MAX_BACKOFF"
done

exec "$CF_BIN" tunnel --no-autoupdate --metrics "$METRICS" run
