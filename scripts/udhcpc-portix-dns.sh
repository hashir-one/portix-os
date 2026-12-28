#!/bin/sh
# udhcpc post-bound / post-renew hook for PortixOS.
# 1. Keeps DHCP-provided DNS first and guarantees fallback resolvers (1.1.1.1, 8.8.8.8)
#    (also works around Alpine default.script renew() missing filename arg to grep).
# 2. Triggers async chrony step when RTC is still <2024.
# 3. On wlan0 IPv4 change (Wi-Fi roam / new subnet), signals cloudflared to rebind fast.

RESOLV="/etc/resolv.conf"
LOG="/var/log/portixos-net.log"
IP_STATE="/run/portixos-${interface:-wlan0}.ip"

mkdir -p /run /var/log

# 1. Guarantee fallback nameservers without dropping DHCP DNS
if [ -f "$RESOLV" ]; then
    TMP="${RESOLV}.portix.$$"
    cp "$RESOLV" "$TMP" 2>/dev/null || : > "$TMP"
    for ns in 1.1.1.1 8.8.8.8; do
        grep -q "^nameserver[[:space:]]\+${ns}$" "$TMP" 2>/dev/null || echo "nameserver $ns" >> "$TMP"
    done
    chmod 0644 "$TMP"
    mv -f "$TMP" "$RESOLV"
else
    printf 'nameserver 1.1.1.1\nnameserver 8.8.8.8\n' > "$RESOLV"
    chmod 0644 "$RESOLV"
fi

# 2. Async chrony sync on cold boot clock skew
YEAR="$(date +%Y 2>/dev/null || echo 2016)"
if [ "$YEAR" -lt 2024 ] && command -v chronyc >/dev/null 2>&1; then
    (chronyc burst 4/4 >/dev/null 2>&1; sleep 2; chronyc makestep >/dev/null 2>&1) &
fi

# 3. Keep wlan0 power save off after DHCP bind/renew
if [ "${interface:-}" = "wlan0" ] && command -v iw >/dev/null 2>&1; then
    iw dev wlan0 set power_save off 2>/dev/null || true
fi

# 4. Log & fast-rebind cloudflared if wlan0 IPv4 actually changed
if [ "${interface:-}" = "wlan0" ] && [ -n "${ip:-}" ]; then
    OLD_IP=""
    [ -f "$IP_STATE" ] && OLD_IP="$(cat "$IP_STATE" 2>/dev/null || true)"
    echo "$ip" > "$IP_STATE"
    echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) iface=${interface} old_ip=${OLD_IP:-none} new_ip=${ip} router=${router:-none} dns=${dns:-none}" >> "$LOG"
    if [ -n "$OLD_IP" ] && [ "$OLD_IP" != "$ip" ]; then
        echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) IP changed (${OLD_IP} -> ${ip}); gracefully recycling cloudflared for fast rebind" >> "$LOG"
        (
            sleep 2
            for p in $(pidof cloudflared 2>/dev/null || true); do
                cmd="$(tr '\0' ' ' < "/proc/$p/cmdline" 2>/dev/null || true)"
                case "$cmd" in
                    *portix-apps.yml*|*portix-panel.yml*) kill -TERM "$p" 2>/dev/null || true ;;
                esac
            done
        ) &
    fi
fi

exit 0
