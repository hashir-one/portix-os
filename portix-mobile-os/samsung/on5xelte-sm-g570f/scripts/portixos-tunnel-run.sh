#!/bin/sh
# PortixOS resilient cloudflared launcher (designed for OpenRC supervise-daemon).
# Features:
#   - Respects PORTIX_TUNNEL_PROTOCOL / /etc/portix/tunnel-protocol (default: auto = QUIC primary + HTTP/2 fallback)
#   - Checks config file exists & is non-empty
#   - Nudges chronyd if RTC reset to <2024 (dead-battery cold boot)
#   - Waits for DNS/network reachability with exponential backoff (5s->15s->30s->60s)
#     so offline boots never spam ~50 MB/day of cloudflared precheck failure boxes
#   - Execs cloudflared directly so supervise-daemon tracks its real PID (0 idle shell RAM)
#   - Clean SIGTERM handling during offline wait

TYPE="${1:-apps}"
METRICS="${2:-127.0.0.1:20242}"
CFG="${3:-/etc/portix/portix-${TYPE}.yml}"
BIN="/usr/local/bin/cloudflared"

trap 'exit 0' TERM INT

ts() {
    date -u +"%Y-%m-%dT%H:%M:%SZ"
}

if [ ! -x "$BIN" ]; then
    echo "$(ts) ERR [portixos-tunnel-run:${TYPE}] cloudflared binary missing at $BIN"
    sleep 30
    exit 1
fi

if [ ! -s "$CFG" ]; then
    echo "$(ts) WRN [portixos-tunnel-run:${TYPE}] config missing or empty: $CFG"
    sleep 20
    exit 1
fi

# Resolve protocol: env > /etc/portix/tunnel-protocol > auto (QUIC primary, HTTP/2 fallback)
PROTO="${PORTIX_TUNNEL_PROTOCOL:-}"
if [ -z "$PROTO" ] && [ -f /etc/portix/tunnel-protocol ]; then
    PROTO="$(tr -d ' \t\r\n' < /etc/portix/tunnel-protocol | tr 'A-Z' 'a-z')"
fi
case "$PROTO" in
    quic|http2) PROTO_ARGS="--protocol $PROTO" ;;
    *)          PROTO_ARGS="" ;;
esac

# Brief clock-sync check (dead-battery SM-G570F boots at Jan 1 2016)
YEAR="$(date +%Y 2>/dev/null || echo 2016)"
if [ "$YEAR" -lt 2024 ]; then
    echo "$(ts) INF [portixos-tunnel-run:${TYPE}] system clock unsynced (year=${YEAR}); nudging chronyd..."
    if command -v chronyc >/dev/null 2>&1; then
        (chronyc burst 4/4 >/dev/null 2>&1; sleep 2; chronyc makestep >/dev/null 2>&1) &
    fi
    waited=0
    while [ "$waited" -lt 30 ]; do
        YEAR="$(date +%Y 2>/dev/null || echo 2016)"
        [ "$YEAR" -ge 2024 ] && break
        sleep 3 &
        wait $! || exit 0
        waited=$((waited + 3))
    done
fi

# Pre-flight DNS check with backoff so cloudflared never crash-loops offline
dns_ok() {
    if command -v nslookup >/dev/null 2>&1; then
        nslookup region1.v2.argotunnel.com >/dev/null 2>&1 && return 0
        nslookup api.cloudflare.com >/dev/null 2>&1 && return 0
        return 1
    fi
    return 0
}

delay=5
attempts=0
while ! dns_ok; do
    attempts=$((attempts + 1))
    if [ "$attempts" -eq 1 ] || [ $((attempts % 10)) -eq 0 ]; then
        echo "$(ts) WRN [portixos-tunnel-run:${TYPE}] DNS/network unreachable (attempt=${attempts}); retrying in ${delay}s"
    fi
    sleep "$delay" &
    wait $! || exit 0
    if [ "$delay" -lt 15 ]; then
        delay=15
    elif [ "$delay" -lt 30 ]; then
        delay=30
    else
        delay=60
    fi
done

if [ "$attempts" -gt 0 ]; then
    echo "$(ts) INF [portixos-tunnel-run:${TYPE}] DNS/network reachable after ${attempts} wait cycle(s); launching cloudflared (protocol=${PROTO:-auto})"
fi

# Replace shell PID directly with cloudflared
# shellcheck disable=SC2086
exec "$BIN" tunnel \
    --no-autoupdate \
    --grace-period 5s \
    --metrics "$METRICS" \
    --config "$CFG" \
    $PROTO_ARGS \
    run
