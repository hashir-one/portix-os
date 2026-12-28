#!/bin/sh
# PortixOS PC Multi-NIC default-DROP host firewall (preserves Docker overlay2 FORWARD/NAT/DOCKER chains!)
set -eu
IPT="iptables"
command -v iptables-nft >/dev/null 2>&1 && IPT="iptables-nft"
# Match Docker's iptables backend automatically
if iptables-legacy -L DOCKER >/dev/null 2>&1; then
    IPT="iptables-legacy"
elif iptables -L DOCKER >/dev/null 2>&1; then
    IPT="iptables"
fi

$IPT -N PORTIX_INPUT 2>/dev/null || true
$IPT -F PORTIX_INPUT

# Always allow loopback, established traffic, ICMP ping, and mDNS (portix.local)
$IPT -A PORTIX_INPUT -i lo -j ACCEPT
$IPT -A PORTIX_INPUT -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
$IPT -A PORTIX_INPUT -p icmp -j ACCEPT
$IPT -A PORTIX_INPUT -p udp --dport 5353 -j ACCEPT

# Trust Docker bridges
$IPT -A PORTIX_INPUT -i docker0 -j ACCEPT
$IPT -A PORTIX_INPUT -i br-+ -j ACCEPT

# Dynamically protect every physical/virtual LAN NIC (eth*, en*, wl*, usb*, rndis*)
for iface_path in /sys/class/net/*; do
    iface="$(basename "$iface_path")"
    case "$iface" in
        lo|docker0|br-*|veth*) continue ;;
    esac
    # DHCP client replies
    $IPT -A PORTIX_INPUT -i "$iface" -p udp --sport 67 --dport 68 -j ACCEPT
    # Allow SSH (22) & Portix Panel (8443) from RFC1918 LAN ranges only (rate-limited SSH)
    for net in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
        $IPT -A PORTIX_INPUT -i "$iface" -s "$net" -p tcp --dport 22 -m conntrack --ctstate NEW -m recent --name SSH --set 2>/dev/null || true
        $IPT -A PORTIX_INPUT -i "$iface" -s "$net" -p tcp --dport 22 -m conntrack --ctstate NEW -m recent --name SSH --update --seconds 60 --hitcount 10 -j DROP 2>/dev/null || true
        $IPT -A PORTIX_INPUT -i "$iface" -s "$net" -p tcp --dport 22 -j ACCEPT
        $IPT -A PORTIX_INPUT -i "$iface" -s "$net" -p tcp --dport 8443 -j ACCEPT
    done
done

# Replay custom panel firewall rules (/etc/portix/firewall-custom.conf)
if [ -f /etc/portix/firewall-custom.conf ]; then
    while read -r ACT PROTO PORT SRC IFACE _REST; do
        case "$ACT" in ACCEPT|DROP) ;; *) continue ;; esac
        case "$PROTO" in tcp|udp) ;; *) continue ;; esac
        case "$PORT" in ""|*[!0-9]*) continue ;; esac
        ARGS="-p $PROTO --dport $PORT -j $ACT"
        [ "$SRC" != "-" ] && [ -n "$SRC" ] && ARGS="-s $SRC $ARGS"
        [ "$IFACE" != "-" ] && [ -n "$IFACE" ] && ARGS="-i $IFACE $ARGS"
        $IPT -A PORTIX_INPUT $ARGS 2>/dev/null || true
    done < /etc/portix/firewall-custom.conf
fi

# Default DROP everything else unsolicited (closes :80, :3306, :8080 phpMyAdmin, :20241-20242)
$IPT -A PORTIX_INPUT -j DROP
$IPT -C INPUT -j PORTIX_INPUT 2>/dev/null || $IPT -I INPUT 1 -j PORTIX_INPUT

# IPv6 defense-in-depth
IP6T="ip6tables"
if $IP6T -L INPUT -n >/dev/null 2>&1; then
    $IP6T -N PORTIX_INPUT6 2>/dev/null || true
    $IP6T -F PORTIX_INPUT6
    $IP6T -A PORTIX_INPUT6 -i lo -j ACCEPT
    $IP6T -A PORTIX_INPUT6 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
    $IP6T -A PORTIX_INPUT6 -p ipv6-icmp -j ACCEPT
    $IP6T -A PORTIX_INPUT6 -p udp --dport 5353 -j ACCEPT
    $IP6T -A PORTIX_INPUT6 -s fe80::/10 -p tcp --dport 22 -j ACCEPT
    $IP6T -A PORTIX_INPUT6 -s fe80::/10 -p tcp --dport 8443 -j ACCEPT
    $IP6T -A PORTIX_INPUT6 -j DROP
    $IP6T -C INPUT -j PORTIX_INPUT6 2>/dev/null || $IP6T -I INPUT 1 -j PORTIX_INPUT6
fi
echo "[portixos-firewall-pc] applied OK ($IPT)"
