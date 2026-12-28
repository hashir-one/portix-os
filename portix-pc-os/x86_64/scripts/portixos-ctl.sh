#!/bin/sh
# PortixOS PC Unified System & Wi-Fi Control CLI (/usr/local/bin/portixos-ctl)
# BusyBox ash compatible, allowlisted, zero shell injection.
# Used by: portixos-pc-ui (Wizard & 7-tab HUD), SSH users, and future Web Panel API.
set -u

PORTIX_DIR="/etc/portix"
WPA_CONF="/etc/wpa_supplicant/wpa_supplicant.conf"
IFACES_CONF="/etc/network/interfaces"
DIAG_FILE="/tmp/portixos-diag.txt"
BACKUP_DIR="/var/backups/portixos"

mkdir -p "$PORTIX_DIR" /etc/wpa_supplicant /etc/network /run "$BACKUP_DIR"

json_esc() {
    printf '%s' "${1:-}" | sed 's/\\/\\\\/g; s/"/\\"/g; s/\t/ /g' | tr -d '\r\n'
}

find_wifi() {
    for p in /sys/class/net/*; do
        [ -e "$p/wireless" ] || [ -e "$p/phy80211" ] || continue
        basename "$p"
        return 0
    done
    for p in /sys/class/net/wl*; do
        [ -e "$p" ] || continue
        basename "$p"
        return 0
    done
    return 1
}

iface_ipv4() {
    ip -4 -o addr show dev "$1" 2>/dev/null | awk '{print $4}' | head -n1 | cut -d/ -f1
}

iface_cidr() {
    ip -4 -o addr show dev "$1" 2>/dev/null | awk '{print $4}' | head -n1
}

rfkill_state() {
    soft="false"
    hard="false"
    if command -v rfkill >/dev/null 2>&1; then
        out="$(rfkill list wifi 2>/dev/null || rfkill list wlan 2>/dev/null || true)"
        printf '%s\n' "$out" | grep -qi 'Soft blocked: yes' && soft="true"
        printf '%s\n' "$out" | grep -qi 'Hard blocked: yes' && hard="true"
    fi
    printf '%s %s' "$soft" "$hard"
}

write_wpa_header() {
    {
        echo "ctrl_interface=/run/wpa_supplicant"
        echo "update_config=1"
        echo "country=IN"
    }
}

persist_iface_dhcp() {
    iface="$1"
    is_wifi="$2"
    [ -f "$IFACES_CONF" ] || printf 'auto lo\niface lo inet loopback\n' > "$IFACES_CONF"
    tmp="/tmp/.ifaces.$$"
    awk -v target="$iface" '
        /^auto[ \t]+/ && $2 == target { skip=1; next }
        /^iface[ \t]+/ && $2 == target { skip=1; next }
        skip && (/^[ \t]/ || /^$/) { next }
        { skip=0; print }
    ' "$IFACES_CONF" > "$tmp"
    {
        echo ""
        echo "auto $iface"
        echo "iface $iface inet dhcp"
        if [ "$is_wifi" = "1" ]; then
            echo "    wpa-conf $WPA_CONF"
        fi
    } >> "$tmp"
    mv -f "$tmp" "$IFACES_CONF"
    rm -f "$PORTIX_DIR/static-net.$iface"
}

persist_iface_static() {
    iface="$1"
    cidr="$2"
    gw="$3"
    dns="$4"
    ipaddr="${cidr%/*}"
    prefix="${cidr#*/}"
    [ -f "$IFACES_CONF" ] || printf 'auto lo\niface lo inet loopback\n' > "$IFACES_CONF"
    tmp="/tmp/.ifaces.$$"
    awk -v target="$iface" '
        /^auto[ \t]+/ && $2 == target { skip=1; next }
        /^iface[ \t]+/ && $2 == target { skip=1; next }
        skip && (/^[ \t]/ || /^$/) { next }
        { skip=0; print }
    ' "$IFACES_CONF" > "$tmp"
    {
        echo ""
        echo "auto $iface"
        echo "iface $iface inet static"
        echo "    address $ipaddr"
        echo "    netmask $prefix"
        [ -n "$gw" ] && echo "    gateway $gw"
    } >> "$tmp"
    mv -f "$tmp" "$IFACES_CONF"
    printf 'CIDR=%s\nGW=%s\nDNS=%s\n' "$cidr" "$gw" "$dns" > "$PORTIX_DIR/static-net.$iface"
    if [ -n "$dns" ]; then
        {
            for d in $(printf '%s' "$dns" | tr ',' ' '); do
                echo "nameserver $d"
            done
        } > /etc/resolv.conf
    fi
}

cmd_wifi_unblock() {
    if command -v rfkill >/dev/null 2>&1; then
        rfkill unblock wifi 2>/dev/null || rfkill unblock all 2>/dev/null || true
    fi
    for p in /sys/class/net/wl*; do
        [ -e "$p" ] || continue
        n="$(basename "$p")"
        ip link set "$n" up 2>/dev/null || true
    done
    echo "OK"
}

cmd_wifi_status() {
    wl="$(find_wifi || true)"
    set -- $(rfkill_state)
    soft="$1"; hard="$2"
    chip=""; drv=""; ssid=""; sig="0"; ip=""; ps="off"; diag=""
    if [ -n "$wl" ]; then
        ip="$(iface_ipv4 "$wl")"
        if [ -L "/sys/class/net/$wl/device/driver" ]; then
            drv="$(basename "$(readlink "/sys/class/net/$wl/device/driver")")"
        fi
        if command -v iw >/dev/null 2>&1; then
            lnk="$(iw dev "$wl" link 2>/dev/null || true)"
            ssid="$(printf '%s\n' "$lnk" | awk '/SSID:/ {sub(/.*SSID: /, ""); print; exit}')"
            sig="$(printf '%s\n' "$lnk" | awk '/signal:/ {print int($2); exit}')"
            [ -z "$sig" ] && sig="0"
            ps_out="$(iw dev "$wl" get power_save 2>/dev/null || true)"
            printf '%s\n' "$ps_out" | grep -qi 'on' && ps="on" || ps="off"
        fi
    fi
    if command -v lspci >/dev/null 2>&1; then
        chip="$(lspci -nn 2>/dev/null | grep -iE 'network|wireless|802\.11' | head -n1 | cut -d: -f3- | sed 's/^ *//')"
    fi
    if [ -z "$wl" ]; then
        if [ -n "$chip" ]; then
            diag="Wi-Fi hardware found ($chip) but interface missing — check firmware/driver."
        else
            diag="No Wi-Fi hardware detected (wired Ethernet or USB Wi-Fi dongle supported)."
        fi
    elif [ "$hard" = "true" ]; then
        diag="Hardware radio switch is OFF — press Fn+F8 (Toshiba A505) or toggle physical Wi-Fi switch."
    elif [ "$soft" = "true" ]; then
        diag="Wi-Fi is software-blocked by rfkill — click Unblock Radio."
    fi
    saved=""
    if [ -f "$WPA_CONF" ]; then
        saved="$(awk -F'"' '/^[ \t]*ssid="/ {print $2}' "$WPA_CONF" | sort -u | while read -r s; do
            [ -n "$s" ] && printf '"%s",' "$(json_esc "$s")"
        done | sed 's/,$//')"
    fi
    printf '{"iface":"%s","chip":"%s","driver":"%s","soft_blocked":%s,"hard_blocked":%s,"connected_ssid":"%s","signal_dbm":%s,"ip":"%s","power_save":"%s","diag":"%s","saved_ssids":[%s]}\n' \
        "$(json_esc "$wl")" "$(json_esc "$chip")" "$(json_esc "$drv")" "$soft" "$hard" \
        "$(json_esc "$ssid")" "$sig" "$(json_esc "$ip")" "$ps" "$(json_esc "$diag")" "$saved"
}

cmd_wifi_scan() {
    wl="$(find_wifi || true)"
    [ -n "$wl" ] || { echo "[]"; exit 0; }
    command -v rfkill >/dev/null 2>&1 && rfkill unblock wifi 2>/dev/null || true
    ip link set "$wl" up 2>/dev/null || true
    sleep 0.2
    raw="$(iw dev "$wl" scan 2>/dev/null || true)"
    [ -n "$raw" ] || { echo "[]"; exit 0; }
    printf '%s\n' "$raw" | awk '
        function flush() {
            if (ssid != "" && ssid !~ /\\x00/) {
                if (!(ssid in best) || sig > best[ssid]) {
                    best[ssid] = sig
                    sec[ssid] = issec
                }
            }
            ssid=""; sig=-100; issec="false"
        }
        /^BSS / { flush() }
        /^[ \t]*SSID: / { sub(/^[ \t]*SSID: /, ""); ssid=$0 }
        /^[ \t]*signal: / { sub(/^[ \t]*signal: /, ""); sig=int($1) }
        /RSN:|WPA:/ { issec="true" }
        END {
            flush()
            printf "["
            first=1
            for (s in best) {
                if (!first) printf ","
                first=0
                gsub(/\\/, "\\\\", s); gsub(/"/, "\\\"", s)
                printf "{\"ssid\":\"%s\",\"signal_dbm\":%d,\"secured\":%s}", s, best[s], sec[s]
            }
            printf "]\n"
        }
    '
}

cmd_wifi_connect() {
    ssid="${1:-}"
    psk="${2:-}"
    hidden="${3:-0}"
    [ -n "$ssid" ] || { echo "ERR: empty SSID" >&2; exit 2; }
    wl="$(find_wifi || true)"
    [ -n "$wl" ] || { echo "ERR: no wireless adapter found" >&2; exit 1; }
    command -v rfkill >/dev/null 2>&1 && rfkill unblock wifi 2>/dev/null || true
    ip link set "$wl" up 2>/dev/null || true
    command -v iw >/dev/null 2>&1 && iw dev "$wl" set power_save off 2>/dev/null || true

    tmp="/tmp/.wpa.$$"
    {
        write_wpa_header
        echo ""
        if [ -z "$psk" ]; then
            echo "network={"
            printf '    ssid="%s"\n' "$(printf '%s' "$ssid" | sed 's/\\/\\\\/g; s/"/\\"/g')"
            echo "    key_mgmt=NONE"
            [ "$hidden" = "--hidden" ] || [ "$hidden" = "1" ] && echo "    scan_ssid=1"
            echo "}"
        else
            wpa_passphrase "$ssid" "$psk" | grep -v '#psk=' | while IFS= read -r line; do
                printf '%s\n' "$line"
                if [ "$line" = "}" ]; then
                    :
                fi
                case "$line" in
                    *psk=*)
                        if [ "$hidden" = "--hidden" ] || [ "$hidden" = "1" ]; then
                            echo "    scan_ssid=1"
                        fi
                        ;;
                esac
            done
        fi
    } > "$tmp"
    chmod 0600 "$tmp"
    mv -f "$tmp" "$WPA_CONF"
    persist_iface_dhcp "$wl" "1"

    killall wpa_supplicant 2>/dev/null || true
    rm -f "/run/wpa_supplicant/$wl" 2>/dev/null || true
    sleep 0.3
    wpa_supplicant -B -i "$wl" -c "$WPA_CONF" -P /run/wpa_supplicant.pid 2>/dev/null || {
        echo "ERR: wpa_supplicant failed to start on $wl" >&2
        exit 1
    }
    if command -v dhcpcd >/dev/null 2>&1; then
        dhcpcd -n "$wl" >/dev/null 2>&1 || dhcpcd -b "$wl" >/dev/null 2>&1 || true
    elif command -v udhcpc >/dev/null 2>&1; then
        udhcpc -b -i "$wl" >/dev/null 2>&1 || true
    fi
    echo "OK"
}

cmd_wifi_disconnect() {
    wl="$(find_wifi || true)"
    killall wpa_supplicant 2>/dev/null || true
    if [ -n "$wl" ]; then
        command -v dhcpcd >/dev/null 2>&1 && dhcpcd -k "$wl" >/dev/null 2>&1 || true
        ip addr flush dev "$wl" 2>/dev/null || true
    fi
    echo "OK"
}

cmd_wifi_forget() {
    cmd_wifi_disconnect >/dev/null
    rm -f "$WPA_CONF"
    echo "OK"
}

cmd_net_status() {
    gw="$(ip route show default 2>/dev/null | awk '{print $3; exit}')"
    dns="$(awk '/^nameserver / {print $2}' /etc/resolv.conf 2>/dev/null | tr '\n' ',' | sed 's/,$//')"
    mdns="false"
    rc-service avahi-daemon status >/dev/null 2>&1 && mdns="true"
    items=""
    for p in /sys/class/net/*; do
        n="$(basename "$p")"
        case "$n" in lo|docker0|br-*|veth*) continue ;; esac
        ip="$(iface_ipv4 "$n")"
        cidr="$(iface_cidr "$n")"
        up="false"
        [ "$(cat "$p/operstate" 2>/dev/null || echo down)" = "up" ] && up="true"
        is_wifi="false"
        if [ -e "$p/wireless" ] || [ -e "$p/phy80211" ]; then is_wifi="true"; fi
        speed=""
        if [ "$is_wifi" = "false" ] && command -v ethtool >/dev/null 2>&1; then
            speed="$(ethtool "$n" 2>/dev/null | awk -F': ' '/Speed:/ {print $2; exit}')"
        fi
        wol="off"
        if [ "$is_wifi" = "false" ] && command -v ethtool >/dev/null 2>&1; then
            ethtool "$n" 2>/dev/null | grep -q 'Wake-on:.*g' && wol="on"
        fi
        mode="dhcp"
        [ -f "$PORTIX_DIR/static-net.$n" ] && mode="static"
        [ -n "$items" ] && items="${items},"
        items="${items}{\"name\":\"$(json_esc "$n")\",\"up\":$up,\"wifi\":$is_wifi,\"ip\":\"$(json_esc "$ip")\",\"cidr\":\"$(json_esc "$cidr")\",\"speed\":\"$(json_esc "$speed")\",\"wol\":\"$wol\",\"mode\":\"$mode\"}"
    done
    printf '{"gateway":"%s","dns":"%s","mdns":%s,"nics":[%s]}\n' "$(json_esc "$gw")" "$(json_esc "$dns")" "$mdns" "$items"
}

cmd_net_test() {
    gw="$(ip route show default 2>/dev/null | awk '{print $3; exit}')"
    gw_ok="false"; dns_ok="false"; https_ok="false"
    [ -n "$gw" ] && ping -c 1 -W 2 "$gw" >/dev/null 2>&1 && gw_ok="true"
    ping -c 1 -W 2 1.1.1.1 >/dev/null 2>&1 && gw_ok="true"
    nslookup cloudflare.com >/dev/null 2>&1 && dns_ok="true" || { getent hosts cloudflare.com >/dev/null 2>&1 && dns_ok="true"; }
    curl -fsS -m 4 https://1.1.1.1/cdn-cgi/trace >/dev/null 2>&1 && https_ok="true"
    printf '{"gateway":%s,"dns":%s,"https":%s}\n' "$gw_ok" "$dns_ok" "$https_ok"
}

cmd_sys_get() {
    hn="$(hostname 2>/dev/null || cat /etc/hostname 2>/dev/null || echo portix-pc)"
    tz="$(cat "$PORTIX_DIR/timezone" 2>/dev/null || readlink /etc/localtime 2>/dev/null | sed 's|.*/zoneinfo/||' || echo UTC)"
    km="$(cat "$PORTIX_DIR/keymap" 2>/dev/null || echo us)"
    cf="$(cat "$PORTIX_DIR/clock-fmt" 2>/dev/null || echo 24h)"
    lid="$(cat "$PORTIX_DIR/lid-policy" 2>/dev/null || echo server)"
    pw="$(cat "$PORTIX_DIR/power-mode" 2>/dev/null || echo balanced)"
    bl="$(cat "$PORTIX_DIR/screen-brightness" 2>/dev/null || echo 75)"
    ib="$(cat "$PORTIX_DIR/idle-blank-sec" 2>/dev/null || echo 300)"
    bc="$(cat "$PORTIX_DIR/battery-cap" 2>/dev/null || echo 80)"
    prof="$(cat "$PORTIX_DIR/profile" 2>/dev/null || echo full)"
    fw="true"
    [ -f "$PORTIX_DIR/firewall-disabled" ] && fw="false"
    ssh_pw="true"
    grep -qiE '^PasswordAuthentication[ \t]+no' /etc/ssh/sshd_config 2>/dev/null && ssh_pw="false"
    ssh_en="false"
    rc-service sshd status >/dev/null 2>&1 && ssh_en="true"
    mdns="false"
    rc-service avahi-daemon status >/dev/null 2>&1 && mdns="true"
    ntp="false"
    command -v chronyc >/dev/null 2>&1 && chronyc tracking 2>/dev/null | grep -qi 'Leap status.*Normal' && ntp="true"
    printf '{"hostname":"%s","timezone":"%s","keymap":"%s","clock_fmt":"%s","lid_policy":"%s","power_mode":"%s","brightness":%s,"idle_blank_sec":%s,"battery_cap":%s,"profile":"%s","firewall":%s,"ssh_pw_auth":%s,"ssh_enabled":%s,"mdns":%s,"ntp_synced":%s}\n' \
        "$(json_esc "$hn")" "$(json_esc "$tz")" "$(json_esc "$km")" "$(json_esc "$cf")" \
        "$(json_esc "$lid")" "$(json_esc "$pw")" "$bl" "$ib" "$bc" "$(json_esc "$prof")" \
        "$fw" "$ssh_pw" "$ssh_en" "$mdns" "$ntp"
}

cmd_sys_set() {
    k="${1:-}"; v="${2:-}"
    case "$k" in
        hostname)
            clean="$(printf '%s' "$v" | tr -cd 'A-Za-z0-9-' | cut -c1-32)"
            [ -n "$clean" ] || { echo "ERR: invalid hostname" >&2; exit 2; }
            echo "$clean" > /etc/hostname
            hostname "$clean" 2>/dev/null || true
            printf '127.0.0.1   localhost %s portix.local\n::1         localhost %s\n' "$clean" "$clean" > /etc/hosts
            rc-service avahi-daemon restart >/dev/null 2>&1 || true
            ;;
        tz)
            [ -f "/usr/share/zoneinfo/$v" ] || { echo "ERR: unknown timezone $v" >&2; exit 2; }
            ln -sf "/usr/share/zoneinfo/$v" /etc/localtime
            echo "$v" > "$PORTIX_DIR/timezone"
            rc-service chronyd restart >/dev/null 2>&1 || true
            ;;
        ntp-sync)
            command -v chronyc >/dev/null 2>&1 && chronyc -a makestep >/dev/null 2>&1 || true
            command -v hwclock >/dev/null 2>&1 && hwclock --systohc 2>/dev/null || true
            ;;
        keymap)
            case "$v" in
                us) echo "us" > "$PORTIX_DIR/keymap"; [ -f /etc/conf.d/loadkmap ] && sed -i 's/KEYMAP=.*/KEYMAP="us"/' /etc/conf.d/loadkmap 2>/dev/null || true ;;
                gb) echo "gb" > "$PORTIX_DIR/keymap"; mkdir -p /etc/conf.d; echo 'KEYMAP="uk"' > /etc/conf.d/loadkmap 2>/dev/null || true ;;
                *) echo "ERR: unsupported keymap $v" >&2; exit 2 ;;
            esac
            ;;
        clock-fmt)
            case "$v" in 12h|24h) echo "$v" > "$PORTIX_DIR/clock-fmt" ;; *) exit 2 ;; esac
            ;;
        lid)
            case "$v" in server|ignore|suspend) echo "$v" > "$PORTIX_DIR/lid-policy" ;; *) exit 2 ;; esac
            ;;
        power)
            case "$v" in eco|balanced|turbo|auto) echo "$v" > "$PORTIX_DIR/power-mode" ;; *) exit 2 ;; esac
            ;;
        brightness)
            case "$v" in ""|*[!0-9]*) exit 2 ;; esac
            [ "$v" -lt 10 ] && v=10
            [ "$v" -gt 100 ] && v=100
            echo "$v" > "$PORTIX_DIR/screen-brightness"
            for bl in /sys/class/backlight/*; do
                [ -d "$bl" ] || continue
                mx="$(cat "$bl/max_brightness" 2>/dev/null || echo 100)"
                target="$(( (mx * v) / 100 ))"
                [ "$target" -lt 1 ] && target=1
                [ -w "$bl/bl_power" ] && echo 0 > "$bl/bl_power" 2>/dev/null || true
                [ -w "$bl/brightness" ] && echo "$target" > "$bl/brightness" 2>/dev/null || true
            done
            ;;
        idle-blank)
            case "$v" in 0|120|300|900|1800) echo "$v" > "$PORTIX_DIR/idle-blank-sec" ;; *) exit 2 ;; esac
            ;;
        battery-cap)
            case "$v" in ""|*[!0-9]*) exit 2 ;; esac
            [ "$v" -lt 50 ] && v=50
            [ "$v" -gt 100 ] && v=100
            echo "$v" > "$PORTIX_DIR/battery-cap"
            for f in /sys/class/power_supply/BAT*/charge_control_end_threshold /sys/class/power_supply/BAT*/charge_stop_threshold; do
                [ -w "$f" ] && echo "$v" > "$f" 2>/dev/null || true
            done
            ;;
        firewall)
            if [ "$v" = "on" ] || [ "$v" = "true" ]; then
                rm -f "$PORTIX_DIR/firewall-disabled"
                /usr/local/bin/portixos-firewall >/dev/null 2>&1 || true
            else
                touch "$PORTIX_DIR/firewall-disabled"
                iptables -F PORTIX_INPUT 2>/dev/null || true
                iptables -A PORTIX_INPUT -j ACCEPT 2>/dev/null || true
            fi
            ;;
        ssh-pw-auth)
            if [ "$v" = "off" ] || [ "$v" = "false" ]; then
                # Lockout guard: require at least 1 authorized key before disabling password SSH!
                if [ ! -s /root/.ssh/authorized_keys ]; then
                    echo "ERR: add an SSH key before disabling password auth" >&2
                    exit 3
                fi
                sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication no/' /etc/ssh/sshd_config
            else
                sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config
            fi
            rc-service sshd restart >/dev/null 2>&1 || true
            ;;
        ssh-enabled)
            if [ "$v" = "on" ] || [ "$v" = "true" ]; then
                rc-update add sshd default >/dev/null 2>&1 || true
                rc-service sshd start >/dev/null 2>&1 || true
            else
                rc-service sshd stop >/dev/null 2>&1 || true
                rc-update del sshd default >/dev/null 2>&1 || true
            fi
            ;;
        mdns)
            if [ "$v" = "on" ] || [ "$v" = "true" ]; then
                rc-update add avahi-daemon default >/dev/null 2>&1 || true
                rc-service avahi-daemon start >/dev/null 2>&1 || true
            else
                rc-service avahi-daemon stop >/dev/null 2>&1 || true
                rc-update del avahi-daemon default >/dev/null 2>&1 || true
            fi
            ;;
        profile)
            case "$v" in
                full)
                    echo "full" > "$PORTIX_DIR/profile"
                    for s in docker mariadb nginx php-fpm83; do
                        rc-update add "$s" default >/dev/null 2>&1 || true
                        rc-service "$s" start >/dev/null 2>&1 || true
                    done
                    ;;
                minimal)
                    echo "minimal" > "$PORTIX_DIR/profile"
                    for s in docker mariadb nginx php-fpm83; do
                        rc-service "$s" stop >/dev/null 2>&1 || true
                        rc-update del "$s" default >/dev/null 2>&1 || true
                    done
                    ;;
                *) exit 2 ;;
            esac
            ;;
        schedule)
            case "$v" in
                cancel) shutdown -c 2>/dev/null || killall sleep 2>/dev/null || true; rm -f /run/portixos-sched ;;
                reboot-30m) echo "Reboot in 30m" > /run/portixos-sched; (sleep 1800 && reboot) >/dev/null 2>&1 & ;;
                reboot-1h) echo "Reboot in 1h" > /run/portixos-sched; (sleep 3600 && reboot) >/dev/null 2>&1 & ;;
                poweroff-30m) echo "Poweroff in 30m" > /run/portixos-sched; (sleep 1800 && poweroff) >/dev/null 2>&1 & ;;
                *) exit 2 ;;
            esac
            ;;
        *)
            echo "ERR: unknown setting $k" >&2
            exit 2
            ;;
    esac
    echo "OK"
}

cmd_storage_clean() {
    rm -rf /var/cache/apk/* /tmp/portix-pw-* 2>/dev/null || true
    find /var/log/portix /var/log/nginx -type f -name '*.gz' -delete 2>/dev/null || true
    command -v docker >/dev/null 2>&1 && docker image prune -f >/dev/null 2>&1 || true
    echo "OK"
}

cmd_backup_create() {
    ts="$(date +%Y%m%d-%H%M%S)"
    out="$BACKUP_DIR/portixos-config-$ts.tar.gz"
    tar -czf "$out" /etc/portix /etc/wpa_supplicant /etc/network/interfaces /etc/hostname /etc/ssh/sshd_config 2>/dev/null || true
    echo "$out"
}

cmd_diag() {
    {
        echo "=== PortixOS PC Diagnostics ($(date -Iseconds 2>/dev/null || date)) ==="
        cat /etc/portixos-release 2>/dev/null || true
        echo "--- Kernel & CPU ---"
        uname -a
        grep -m1 'model name' /proc/cpuinfo || true
        echo "--- Wi-Fi & rfkill ---"
        cmd_wifi_status
        command -v rfkill >/dev/null 2>&1 && rfkill list || echo "rfkill missing"
        command -v lspci >/dev/null 2>&1 && lspci -nnk | grep -A3 -iE 'network|ethernet|wireless' || true
        echo "--- Firmware / dmesg Wi-Fi ---"
        ls -la /lib/firmware/rtlwifi/ 2>/dev/null | head -n 20 || true
        dmesg 2>/dev/null | grep -iE 'rtl|iwl|wlan|firmware|rfkill|toshiba|backlight|alps|synaptics' | tail -n 30 || true
        echo "--- Network ---"
        ip addr
        ip route
        echo "--- Backlight & Battery ---"
        ls -la /sys/class/backlight/ /sys/class/power_supply/ 2>/dev/null || true
        echo "--- Storage ---"
        lsblk -o NAME,SIZE,FSTYPE,MOUNTPOINT,MODEL
    } > "$DIAG_FILE"
    echo "$DIAG_FILE"
}

case "${1:-}" in
    wifi)
        sub="${2:-status}"; shift 2 2>/dev/null || shift 1
        case "$sub" in
            status) cmd_wifi_status ;;
            unblock) cmd_wifi_unblock ;;
            scan) cmd_wifi_scan ;;
            connect) cmd_wifi_connect "${1:-}" "${2:-}" "${3:-0}" ;;
            disconnect) cmd_wifi_disconnect ;;
            forget) cmd_wifi_forget ;;
            powersave)
                wl="$(find_wifi || true)"
                [ -n "$wl" ] && iw dev "$wl" set power_save "${1:-off}" 2>/dev/null || true
                echo "OK"
                ;;
            *) echo "Usage: portixos-ctl wifi status|unblock|scan|connect|disconnect|forget|powersave" >&2; exit 2 ;;
        esac
        ;;
    net)
        sub="${2:-status}"; shift 2 2>/dev/null || shift 1
        case "$sub" in
            status) cmd_net_status ;;
            test) cmd_net_test ;;
            dhcp)
                iface="${1:-eth0}"
                is_w="0"; [ -e "/sys/class/net/$iface/wireless" ] || [ -e "/sys/class/net/$iface/phy80211" ] && is_w="1"
                persist_iface_dhcp "$iface" "$is_w"
                command -v dhcpcd >/dev/null 2>&1 && (dhcpcd -k "$iface" 2>/dev/null || true; dhcpcd -b "$iface" 2>/dev/null || true)
                echo "OK"
                ;;
            static)
                persist_iface_static "${1:-}" "${2:-}" "${3:-}" "${4:-1.1.1.1}"
                ip addr flush dev "${1:-}" 2>/dev/null || true
                ip addr add "${2:-}" dev "${1:-}" 2>/dev/null || true
                [ -n "${3:-}" ] && ip route replace default via "${3:-}" 2>/dev/null || true
                echo "OK"
                ;;
            wol)
                iface="${1:-eth0}"; mode="${2:-g}"
                [ "$mode" = "on" ] && mode="g"
                [ "$mode" = "off" ] && mode="d"
                command -v ethtool >/dev/null 2>&1 && ethtool -s "$iface" wol "$mode" 2>/dev/null || true
                echo "OK"
                ;;
            *) exit 2 ;;
        esac
        ;;
    sys)
        sub="${2:-get}"; shift 2 2>/dev/null || shift 1
        case "$sub" in
            get) cmd_sys_get ;;
            set) cmd_sys_set "${1:-}" "${2:-}" ;;
            passwd)
                IFS= read -r npw || true
                [ "${#npw}" -ge 6 ] || { echo "ERR: password must be >= 6 chars" >&2; exit 2; }
                printf 'root:%s\n' "$npw" | chpasswd
                echo "OK"
                ;;
            *) exit 2 ;;
        esac
        ;;
    storage)
        sub="${2:-clean}"; shift 2 2>/dev/null || shift 1
        case "$sub" in
            mount)
                dev="${1:-}"
                case "$dev" in /dev/sd*|/dev/nvme*|/dev/mmcblk*) ;; *) exit 2 ;; esac
                name="$(basename "$dev")"
                mnt="/mnt/usb/$name"
                mkdir -p "$mnt"
                mount "$dev" "$mnt" 2>/dev/null || ntfs-3g "$dev" "$mnt" 2>/dev/null || mount -t exfat "$dev" "$mnt" 2>/dev/null || exit 1
                echo "$mnt"
                ;;
            unmount)
                dev="${1:-}"
                umount "$dev" 2>/dev/null || exit 1
                echo "OK"
                ;;
            clean) cmd_storage_clean ;;
            *) exit 2 ;;
        esac
        ;;
    backup)
        cmd_backup_create
        ;;
    updates)
        sub="${2:-check}"
        case "$sub" in
            check)
                apk update >/dev/null 2>&1 || true
                cnt="$(apk version -l '<' 2>/dev/null | grep -c '<' || echo 0)"
                echo "$cnt"
                ;;
            upgrade)
                apk update && apk upgrade
                ;;
        esac
        ;;
    diag)
        cmd_diag
        ;;
    *)
        echo "Usage: portixos-ctl wifi|net|sys|storage|backup|updates|diag ..." >&2
        exit 2
        ;;
esac
