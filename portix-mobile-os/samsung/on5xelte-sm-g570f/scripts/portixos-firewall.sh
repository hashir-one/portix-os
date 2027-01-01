#!/bin/sh
# PortixOS default-DROP host firewall (preserves Docker's FORWARD/NAT/DOCKER chains!)
set -eu
IPT="iptables"
command -v xtables-legacy-multi >/dev/null 2>&1 && IPT="iptables-legacy"

# Ensure our dedicated chain exists (idempotent, never wipes Docker rules!)
$IPT -N PORTIX_INPUT 2>/dev/null || true
$IPT -F PORTIX_INPUT

# Always allow loopback, established traffic, and ICMP ping
$IPT -A PORTIX_INPUT -i lo -j ACCEPT
$IPT -A PORTIX_INPUT -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
$IPT -A PORTIX_INPUT -p icmp -j ACCEPT

# Trust USB-Ethernet rescue gadget (rndis0/usb0) & Docker bridge
$IPT -A PORTIX_INPUT -i rndis0 -j ACCEPT
$IPT -A PORTIX_INPUT -i usb0 -j ACCEPT
$IPT -A PORTIX_INPUT -i docker0 -j ACCEPT
$IPT -A PORTIX_INPUT -i br-+ -j ACCEPT

# Allow DHCP client replies on wlan0
$IPT -A PORTIX_INPUT -i wlan0 -p udp --sport 67 --dport 68 -j ACCEPT

# Allow SSH (22) from RFC1918 LAN only, rate-limited against brute force
for net in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16; do
  $IPT -A PORTIX_INPUT -i wlan0 -s "$net" -p tcp --dport 22 -m conntrack --ctstate NEW -m recent --name SSH --set 2>/dev/null || true
  $IPT -A PORTIX_INPUT -i wlan0 -s "$net" -p tcp --dport 22 -m conntrack --ctstate NEW -m recent --name SSH --update --seconds 60 --hitcount 10 -j DROP 2>/dev/null || true
  $IPT -A PORTIX_INPUT -i wlan0 -s "$net" -p tcp --dport 22 -j ACCEPT
  # Allow LAN panel access on 8443 while blocking direct public/80/8080/3306 exposure
  $IPT -A PORTIX_INPUT -i wlan0 -s "$net" -p tcp --dport 8443 -j ACCEPT
done

# Drop everything else arriving unsolicited on INPUT (closes :80, :8080 phpMyAdmin, :3306, :20241/2, etc.)
# Replay Portix panel custom rules (persisted in /etc/portix/firewall-custom.conf)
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
$IPT -A PORTIX_INPUT -j DROP

# Attach PORTIX_INPUT at top of INPUT if not already present
$IPT -C INPUT -j PORTIX_INPUT 2>/dev/null || $IPT -I INPUT 1 -j PORTIX_INPUT

# IPv6: allow lo, established, ICMPv6, link-local SSH (for USB rndis0); drop unsolicited public IPv6
IP6T="ip6tables"
command -v ip6tables-legacy >/dev/null 2>&1 && IP6T="ip6tables-legacy"
if $IP6T -L INPUT -n >/dev/null 2>&1; then
  $IP6T -N PORTIX_INPUT6 2>/dev/null || true
  $IP6T -F PORTIX_INPUT6
  $IP6T -A PORTIX_INPUT6 -i lo -j ACCEPT
  $IP6T -A PORTIX_INPUT6 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
  $IP6T -A PORTIX_INPUT6 -p ipv6-icmp -j ACCEPT
  $IP6T -A PORTIX_INPUT6 -i rndis0 -j ACCEPT
  $IP6T -A PORTIX_INPUT6 -i usb0 -j ACCEPT
  $IP6T -A PORTIX_INPUT6 -s fe80::/10 -p tcp --dport 22 -j ACCEPT
  # Optional Cloudflare-only IPv6 allowlist for opt-in Direct IPv6 hosting or active probe
  if [ -f /etc/portix/ipv6-direct.enabled ] || [ -f /run/portix-ipv6-probe.active ]; then
    if [ -r /etc/portix/cf-ips-v6.conf ]; then
      while read -r cidr _rest; do
        case "$cidr" in ""|\#*) continue ;; esac
        $IP6T -A PORTIX_INPUT6 -i wlan0 -s "$cidr" -p tcp --dport 80 -j ACCEPT 2>/dev/null || true
        $IP6T -A PORTIX_INPUT6 -i wlan0 -s "$cidr" -p tcp --dport 443 -j ACCEPT 2>/dev/null || true
      done < /etc/portix/cf-ips-v6.conf
    fi
  fi
  $IP6T -A PORTIX_INPUT6 -j DROP
  $IP6T -C INPUT -j PORTIX_INPUT6 2>/dev/null || $IP6T -I INPUT 1 -j PORTIX_INPUT6
fi
echo "[portixos-firewall] applied OK"
