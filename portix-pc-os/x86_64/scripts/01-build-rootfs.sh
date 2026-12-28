#!/usr/bin/env bash
# Builds sanitized Alpine Linux 3.21 LTS x86_64 rootfs for PortixOS PC
# Target baseline: x86-64-v1 (runs on Toshiba Satellite A505 Core 2 Duo + modern UEFI PCs!)
# Outputs:
#   out/portix-pc-rootfs.tar.gz
#   out/portix-pc-rootfs.squashfs
#   out/vmlinuz-lts
#   out/initramfs-lts
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PC_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT="$PC_ROOT/out"
ALPINE_VER="${ALPINE_VER:-3.21}"
ALPINE_POINT="${ALPINE_POINT:-3.21.3}"
WORK="/tmp/portix-pc-build"
RF="$WORK/rootfs"
MINI_URL="https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/releases/x86_64/alpine-minirootfs-${ALPINE_POINT}-x86_64.tar.gz"
CLOUDFLARED_URL="https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64"
REPO_ROOT="$(cd "$PC_ROOT/../.." && pwd)"
TUNNEL_RUN_SH="$REPO_ROOT/portix-mobile-os/samsung/on5xelte-sm-g570f/scripts/portixos-tunnel-run.sh"
UDHCPC_DNS_SH="$REPO_ROOT/portix-mobile-os/samsung/on5xelte-sm-g570f/scripts/udhcpc-portix-dns.sh"
BACKUP_SH="$REPO_ROOT/portix-mobile-os/samsung/on5xelte-sm-g570f/scripts/portixos-backup.sh"

for bin in portix portixos-pc-ui; do
    [ -f "$OUT/$bin" ] || { echo "ERROR: missing $OUT/$bin (cross-compile linux/amd64 GOAMD64=v1 first)" >&2; exit 1; }
done

mkdir -p "$OUT" "$WORK/cache"
rm -rf "$RF"
mkdir -p "$RF"

echo "[1/6] Fetching Alpine ${ALPINE_POINT} x86_64 minirootfs..."
MINI_TAR="$WORK/cache/alpine-minirootfs-${ALPINE_POINT}-x86_64.tar.gz"
[ -f "$MINI_TAR" ] || curl -fsSL -o "$MINI_TAR" "$MINI_URL"
tar -C "$RF" -xzf "$MINI_TAR"

echo "[2/6] Configuring Alpine repos & installing curated packages (x86_64, A505 drivers, full stack)..."
cat > "$RF/etc/apk/repositories" <<EOF
https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/main
https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/community
EOF
cp -f /etc/resolv.conf "$RF/etc/resolv.conf"

# Filter comments/blank lines from packages.list
PKGS="$(grep -vE '^\s*(#|$)' "$PC_ROOT/configs/packages.list" | tr '\n' ' ')"
mount --bind /dev "$RF/dev"
mount -t proc proc "$RF/proc"
mount -t sysfs sysfs "$RF/sys"
cleanup_mounts() {
    umount -lf "$RF/sys" "$RF/proc" "$RF/dev" 2>/dev/null || true
}
trap cleanup_mounts EXIT

chroot "$RF" apk update
# Install package set (allow missing optional meta-packages without halting entire build if renamed)
# shellcheck disable=SC2086
chroot "$RF" apk add --no-cache $PKGS || {
    echo "[warn] retrying package install individually to identify any unavailable package..."
    for p in $PKGS; do
        chroot "$RF" apk add --no-cache "$p" >/dev/null 2>&1 || echo "[skip] optional/unavailable pkg: $p"
    done
}

# Ensure Alpine 3.21 split firmware for Toshiba A505-S6980 RTL8191SE & rfkill are really present
if ! ls "$RF"/lib/firmware/rtlwifi/rtl8192sefw.bin* >/dev/null 2>&1; then
    echo "ERROR: linux-firmware-rtlwifi missing rtl8192sefw.bin* (required for Toshiba A505-S6980!)" >&2
    exit 1
fi
if ! chroot "$RF" /bin/sh -c 'command -v rfkill >/dev/null 2>&1'; then
    echo "ERROR: rfkill missing (should come from util-linux-misc)" >&2
    exit 1
fi
echo "[OK] Verified rtl8192sefw.bin* and rfkill inside rootfs."

# Ensure initramfs includes ext4, vfat, usb_storage, uas, ahci, i915, virtio, vmwgfx, e1000, r8169, nvme, overlay, isofs, squashfs, loop
mkdir -p "$RF/etc/mkinitfs/features.d"
cat > "$RF/etc/mkinitfs/features.d/portix-live.modules" <<'EOF'
kernel/fs/overlayfs/*.ko*
kernel/fs/isofs/*.ko*
kernel/fs/squashfs/*.ko*
kernel/drivers/block/loop.ko*
kernel/drivers/message/fusion/*.ko*
kernel/drivers/scsi/vmw_pvscsi.ko*
kernel/drivers/gpu/drm/vmwgfx/*.ko*
EOF
cat > "$RF/etc/mkinitfs/mkinitfs.conf" <<'EOF'
features="ata base cdrom ext4 keymap kms mmc nvme portix-live raid scsi squashfs usb virtio vfat"
EOF
KVER="$(ls "$RF/lib/modules" | sort -V | tail -n1)"
echo "[info] Building initramfs for kernel $KVER..."
chroot "$RF" mkinitfs "$KVER"

echo "[3/6] Installing Portix Panel, portixos-pc-ui, cloudflared, and PC scripts..."
install -m 0755 "$OUT/portix" "$RF/usr/local/bin/portix"
install -m 0755 "$OUT/portixos-pc-ui" "$RF/usr/local/bin/portixos-pc-ui"

CF_CACHE="$WORK/cache/cloudflared-linux-amd64"
[ -f "$CF_CACHE" ] || curl -fsSL -o "$CF_CACHE" "$CLOUDFLARED_URL"
install -m 0755 "$CF_CACHE" "$RF/usr/local/bin/cloudflared"

install -m 0755 "$SCRIPT_DIR/portixos-lid.sh" "$RF/usr/local/bin/portixos-lid"
install -m 0755 "$SCRIPT_DIR/portixos-firewall-pc.sh" "$RF/usr/local/bin/portixos-firewall"
install -m 0755 "$SCRIPT_DIR/portixos-powerd-pc.sh" "$RF/usr/local/bin/portixos-powerd"
install -m 0755 "$SCRIPT_DIR/portixos-ctl.sh" "$RF/usr/local/bin/portixos-ctl"
install -m 0755 "$SCRIPT_DIR/portix-install.sh" "$RF/usr/local/bin/portix-install"
[ -f "$TUNNEL_RUN_SH" ] && install -m 0755 "$TUNNEL_RUN_SH" "$RF/usr/local/bin/portixos-tunnel-run"
[ -f "$BACKUP_SH" ] && install -m 0755 "$BACKUP_SH" "$RF/usr/local/bin/portixos-backup"
mkdir -p "$RF/etc/udhcpc/post-bound" "$RF/etc/udhcpc/post-renew"
[ -f "$UDHCPC_DNS_SH" ] && {
    install -m 0755 "$UDHCPC_DNS_SH" "$RF/etc/udhcpc/post-bound/99-portixos-dns"
    install -m 0755 "$UDHCPC_DNS_SH" "$RF/etc/udhcpc/post-renew/99-portixos-dns"
}
mkdir -p "$RF/etc/acpi/events"
cp -f "$PC_ROOT/configs/acpid-portix-lid" "$RF/etc/acpi/events/portix-lid"

echo "[4/6] Writing OpenRC services, systemctl shims, Docker overlay2, PHP-FPM, MariaDB & branding..."
mkdir -p "$RF/etc/portix" "$RF/var/log/portix" "$RF/var/www" "$RF/var/run/php" "$RF/run/nginx" \
         "$RF/etc/nginx/sites-enabled" "$RF/etc/docker" "$RF/etc/my.cnf.d" "$RF/etc/fail2ban/jail.d" \
         "$RF/etc/sysctl.d" "$RF/etc/logrotate.d" "$RF/etc/periodic/daily"

# Cross-group www-data <-> nginx so Laravel/PHP-FPM sockets & /var/www work cleanly out of box
chroot "$RF" sh -c 'addgroup -S www-data 2>/dev/null || true; adduser -S -D -H -G www-data www-data 2>/dev/null || true; addgroup nginx www-data 2>/dev/null || true; addgroup www-data nginx 2>/dev/null || true'

# Root default password: "portixos" (must change on first login!)
echo "root:portixos" | chroot "$RF" chpasswd
sed -i 's/^#*PermitRootLogin.*/PermitRootLogin yes/' "$RF/etc/ssh/sshd_config" 2>/dev/null || true
sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication yes/' "$RF/etc/ssh/sshd_config" 2>/dev/null || true

echo "portix-pc" > "$RF/etc/hostname"
cat > "$RF/etc/hosts" <<'EOF'
127.0.0.1   localhost portix-pc portix.local
::1         localhost portix-pc
EOF
echo "server" > "$RF/etc/portix/lid-policy"
echo "balanced" > "$RF/etc/portix/power-mode"
echo "75" > "$RF/etc/portix/screen-brightness"
echo "300" > "$RF/etc/portix/idle-blank-sec"
echo "24h" > "$RF/etc/portix/clock-fmt"
echo "us" > "$RF/etc/portix/keymap"

# Toshiba A505-S6980 RTL8191SE stability fix (prevents sleep drops) + Core 2 Duo thermal/cpufreq modules
mkdir -p "$RF/etc/modprobe.d"
cat > "$RF/etc/modprobe.d/rtl8192se.conf" <<'EOF'
options rtl8192se swenc=1 fwlps=0 ips=0
EOF
touch "$RF/etc/modules"
for mod in coretemp acpi-cpufreq; do
    grep -qx "$mod" "$RF/etc/modules" 2>/dev/null || echo "$mod" >> "$RF/etc/modules"
done
# Keep RTC synced cleanly from chrony
[ -f "$RF/etc/chrony/chrony.conf" ] && ! grep -q '^rtcsync' "$RF/etc/chrony/chrony.conf" && echo "rtcsync" >> "$RF/etc/chrony/chrony.conf"

# OpenRC service: portixos-wifi (unblocks rfkill, waits for wl*, disables power_save, starts wpa_supplicant + DHCP/static)
cat > "$RF/etc/init.d/portixos-wifi" <<'EOF'
#!/sbin/openrc-run
name="portixos-wifi"
description="PortixOS PC Wi-Fi unblock, power-save off & auto-connect"
depend() {
    after udev-settle portixos-pc-early
    before portix portix-panel-tunnel portix-apps-tunnel
}
start() {
    ebegin "Initializing PortixOS PC Wi-Fi"
    command -v rfkill >/dev/null 2>&1 && rfkill unblock wifi 2>/dev/null || true
    WL=""
    i=0
    while [ "$i" -lt 10 ]; do
        for p in /sys/class/net/*; do
            if [ -e "$p/wireless" ] || [ -e "$p/phy80211" ]; then
                WL="$(basename "$p")"
                break
            fi
        done
        [ -n "$WL" ] && break
        sleep 1
        i=$((i + 1))
    done
    if [ -n "$WL" ]; then
        ip link set "$WL" up 2>/dev/null || true
        command -v iw >/dev/null 2>&1 && iw dev "$WL" set power_save off 2>/dev/null || true
        if [ -s /etc/wpa_supplicant/wpa_supplicant.conf ]; then
            grep -q '^ctrl_interface=' /etc/wpa_supplicant/wpa_supplicant.conf || {
                tmp="/tmp/.wpa-boot.$$"
                printf 'ctrl_interface=/run/wpa_supplicant\nupdate_config=1\n\n' > "$tmp"
                cat /etc/wpa_supplicant/wpa_supplicant.conf >> "$tmp"
                chmod 0600 "$tmp"
                mv -f "$tmp" /etc/wpa_supplicant/wpa_supplicant.conf
            }
            killall wpa_supplicant 2>/dev/null || true
            rm -f "/run/wpa_supplicant/$WL" 2>/dev/null || true
            wpa_supplicant -B -i "$WL" -c /etc/wpa_supplicant/wpa_supplicant.conf -P /run/wpa_supplicant.pid 2>/dev/null || true
            if [ -f "/etc/portix/static-net.$WL" ]; then
                . "/etc/portix/static-net.$WL" 2>/dev/null || true
                [ -n "${CIDR:-}" ] && ip addr replace "$CIDR" dev "$WL" 2>/dev/null || true
                [ -n "${GW:-}" ] && ip route replace default via "$GW" 2>/dev/null || true
            elif command -v dhcpcd >/dev/null 2>&1; then
                dhcpcd -b "$WL" >/dev/null 2>&1 || true
            fi
        fi
    fi
    /usr/local/bin/portixos-ctl wifi status > /run/portixos-wifi-diag 2>/dev/null || true
    eend 0
}
EOF
chmod 0755 "$RF/etc/init.d/portixos-wifi"

# Bind Portix Control Panel to 0.0.0.0:8443 for LAN access (still guarded by PORTIX_INPUT RFC1918 firewall!)
cat > "$RF/etc/portix/config.json" <<'EOF'
{
  "host": "0.0.0.0",
  "port": 8443,
  "allow_direct_access": true
}
EOF

# Reserve tty1 for our KD_GRAPHICS GUI; keep tty2-tty6 active (Ctrl+Alt+F2 for root console!)
if [ -f "$RF/etc/inittab" ]; then
    sed -i 's|^tty1::|#tty1::|' "$RF/etc/inittab"
fi

# OpenRC service: portixos-pc-early
install -m 0755 "$SCRIPT_DIR/portixos-pc-early.initd" "$RF/etc/init.d/portixos-pc-early"

# OpenRC service: portix web control panel (supervised so it auto-recovers cleanly)
cat > "$RF/etc/init.d/portix" <<'EOF'
#!/sbin/openrc-run
name="portix"
description="Portix Control Panel (:8443)"
supervisor="supervise-daemon"
command="/usr/local/bin/portix"
command_args=""
output_log="/var/log/portix/portix.log"
error_log="/var/log/portix/portix.log"
respawn_delay=3
respawn_max=0
export PORTIX_MODE="linux"
export PORTIX_DATA_DIR="/etc/portix"
export PORTIX_DB_PATH="/etc/portix/panel.db"
export PORTIX_LOG_DIR="/var/log/portix"
depend() {
    need net
    after portixos-pc-early loopback firewall
}
EOF
chmod 0755 "$RF/etc/init.d/portix"

# Supervised Cloudflare tunnels
for t in panel apps; do
    METRICS="127.0.0.1:20242"
    [ "$t" = "panel" ] && METRICS="127.0.0.1:20241"
    cat > "$RF/etc/init.d/portix-${t}-tunnel" <<EOF
#!/sbin/openrc-run
name="portix-${t}-tunnel"
description="Portix Cloudflare Tunnel (${t})"
supervisor="supervise-daemon"
command="/usr/local/bin/portixos-tunnel-run"
command_args="${t} ${METRICS} /etc/portix/portix-${t}.yml"
output_log="/var/log/portix/tunnel-${t}.log"
error_log="/var/log/portix/tunnel-${t}.log"
respawn_delay=5
respawn_max=0
depend() { need net; after portix; }
EOF
    chmod 0755 "$RF/etc/init.d/portix-${t}-tunnel"
done

# OpenRC service: portixos-powerd
cat > "$RF/etc/init.d/portixos-powerd" <<'EOF'
#!/sbin/openrc-run
name="portixos-powerd"
description="PortixOS PC adaptive governor, thermal & battery daemon"
supervisor="supervise-daemon"
command="/usr/local/bin/portixos-powerd"
respawn_delay=5
respawn_max=0
depend() { after portixos-pc-early; }
EOF
chmod 0755 "$RF/etc/init.d/portixos-powerd"

# Firewall start script
cat > "$RF/etc/local.d/02-portixos-firewall.start" <<'EOF'
#!/bin/sh
/usr/local/bin/portixos-firewall
EOF
chmod 0755 "$RF/etc/local.d/02-portixos-firewall.start"

# Signal mobile-ported boot animation when all default OpenRC services finish
cat > "$RF/etc/local.d/99-portixos-ready.start" <<'EOF'
#!/bin/sh
echo "100|System ready" > /run/portixos-boot-stage
EOF
chmod 0755 "$RF/etc/local.d/99-portixos-ready.start"

# Native overlay2 Docker on x86_64!
cat > "$RF/etc/docker/daemon.json" <<'EOF'
{
  "storage-driver": "overlay2",
  "iptables": true,
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "3" }
}
EOF

# Nginx sites-enabled include
if [ -f "$RF/etc/nginx/nginx.conf" ] && ! grep -q 'sites-enabled' "$RF/etc/nginx/nginx.conf"; then
    sed -i 's|include /etc/nginx/http.d/\*.conf;|include /etc/nginx/http.d/*.conf;\n\tinclude /etc/nginx/sites-enabled/*.conf;|' "$RF/etc/nginx/nginx.conf"
fi

# PHP-FPM 8.3 socket & worker tuning for 4 GB RAM
if [ -f "$RF/etc/php83/php-fpm.d/www.conf" ]; then
    sed -i 's/^user = .*/user = www-data/' "$RF/etc/php83/php-fpm.d/www.conf"
    sed -i 's/^group = .*/group = www-data/' "$RF/etc/php83/php-fpm.d/www.conf"
    sed -i 's|^listen = .*|listen = /var/run/php/php8.3-fpm.sock|' "$RF/etc/php83/php-fpm.d/www.conf"
    sed -i 's/^;*listen.owner = .*/listen.owner = nginx/' "$RF/etc/php83/php-fpm.d/www.conf"
    sed -i 's/^;*listen.group = .*/listen.group = www-data/' "$RF/etc/php83/php-fpm.d/www.conf"
    sed -i 's/^;*listen.mode = .*/listen.mode = 0660/' "$RF/etc/php83/php-fpm.d/www.conf"
fi

# MariaDB tuned safely for 4 GB RAM
cat > "$RF/etc/my.cnf.d/portixos.cnf" <<'EOF'
[mysqld]
bind-address = 127.0.0.1
innodb_buffer_pool_size = 256M
max_connections = 80
EOF

# fail2ban
cat > "$RF/etc/fail2ban/jail.d/portixos.local" <<'EOF'
[DEFAULT]
bantime  = 1h
findtime = 10m
maxretry = 5
ignoreip = 127.0.0.1/8 ::1
banaction = iptables-multiport

[sshd]
enabled = true
port    = ssh
backend = polling
logpath = /var/log/messages
EOF

# phpMyAdmin blank blowfish_secret (populated uniquely on first boot)
if [ -f "$RF/etc/phpmyadmin/config.inc.php" ]; then
    sed -i "s|\['blowfish_secret'\] = '.*';|['blowfish_secret'] = '';|" "$RF/etc/phpmyadmin/config.inc.php"
fi

# sysctl (QUIC UDP buffers + ip_forward + ICMP ping)
cat > "$RF/etc/sysctl.d/99-portix.conf" <<'EOF'
net.ipv4.ping_group_range = 0 65535
net.ipv4.ip_forward = 1
net.core.rmem_max = 7500000
net.core.rmem_default = 262144
net.core.wmem_max = 7500000
EOF

# logrotate
cat > "$RF/etc/logrotate.d/portixos" <<'EOF'
/var/log/portix/*.log /var/log/nginx/*.log /var/log/php83/*.log {
    daily
    rotate 7
    missingok
    notifempty
    compress
    delaycompress
    maxsize 20M
    copytruncate
}
EOF

# systemctl shim (matches Mobile PortixOS)
cat > "$RF/usr/local/bin/systemctl" <<'EOF'
#!/bin/sh
ACT="${1:-}"; SVC="${2:-}"
case "$ACT" in
  is-active) rc-service "$SVC" status >/dev/null 2>&1 && echo active || { echo inactive; exit 3; } ;;
  enable) rc-update add "$SVC" default ;;
  disable) rc-update del "$SVC" default ;;
  *) rc-service "$SVC" "$ACT" ;;
esac
EOF
chmod 0755 "$RF/usr/local/bin/systemctl"

# Branding
cat > "$RF/etc/motd" <<'EOF'
  ____            _   _       ___  ____     ____   ____
 |  _ \ ___  _ __| |_(_)_  __/ _ \/ ___|   |  _ \ / ___|
 | |_) / _ \| '__| __| \ \/ / | | \___ \   | |_) | |
 |  __/ (_) | |  | |_| |>  <| |_| |___) |  |  __/| |___
 |_|   \___/|_|   \__|_/_/\_\\___/|____/   |_|    \____|

 PortixOS PC (x86_64) — Built by Muhammed Hashir M (https://hashir.one)
 Web Panel: http://portix.local:8443  |  Repo: github.com/hashir-one/portix-os

EOF
cat > "$RF/etc/portixos-release" <<EOF
NAME="PortixOS PC"
VARIANT="pc-x86_64"
VERSION="${VERSION:-0.1.0}"
AUTHOR="Muhammed Hashir M (Hashir)"
WEBSITE="https://hashir.one"
REPO="https://github.com/hashir-one/portix-os"
EOF

# Enable OpenRC runlevels (prefer eudev over mdev so both never race)
if [ -e "$RF/etc/init.d/udev" ]; then
    for s in devfs dmesg udev udev-trigger udev-settle hwdrivers; do
        [ -e "$RF/etc/init.d/$s" ] && ln -sf "/etc/init.d/$s" "$RF/etc/runlevels/sysinit/$s"
    done
    rm -f "$RF/etc/runlevels/sysinit/mdev" "$RF/etc/runlevels/boot/udev"
else
    for s in devfs dmesg mdev hwdrivers; do
        [ -e "$RF/etc/init.d/$s" ] && ln -sf "/etc/init.d/$s" "$RF/etc/runlevels/sysinit/$s"
    done
fi
for s in modules loopback sysctl hostname bootmisc syslog urandom acpid dhcpcd portixos-pc-early; do
    [ -e "$RF/etc/init.d/$s" ] && ln -sf "/etc/init.d/$s" "$RF/etc/runlevels/boot/$s"
done
for s in dbus avahi-daemon chronyd crond sshd fail2ban portixos-wifi mariadb nginx php-fpm83 docker portix portix-panel-tunnel portix-apps-tunnel portixos-powerd local; do
    [ -e "$RF/etc/init.d/$s" ] && ln -sf "/etc/init.d/$s" "$RF/etc/runlevels/default/$s"
done

# Unmount chroot bind mounts cleanly before archiving
cleanup_mounts
trap - EXIT

echo "[5/6] Copying kernel + initramfs & running leak audit..."
cp -f "$RF/boot/vmlinuz-lts" "$OUT/vmlinuz-lts"
cp -f "$RF/boot/initramfs-lts" "$OUT/initramfs-lts"

for forbidden in "etc/portix/panel.db" "etc/portix/wpa_supplicant.conf" "root/.ssh/authorized_keys" "etc/ssh/ssh_host_ed25519_key"; do
    if [ -e "$RF/$forbidden" ]; then
        echo "LEAK AUDIT FAILED: $forbidden" >&2
        exit 1
    fi
done
rm -rf "$RF/var/cache/apk/"* "$RF/tmp/"*
echo "[OK] Leak audit passed."

echo "[6/6] Packing rootfs.tar.gz and rootfs.squashfs..."
tar -C "$RF" -czf "$OUT/portix-pc-rootfs.tar.gz" .
rm -f "$OUT/portix-pc-rootfs.squashfs"
mksquashfs "$RF" "$OUT/portix-pc-rootfs.squashfs" -comp xz -b 1M -noappend >/dev/null

ls -lh "$OUT/vmlinuz-lts" "$OUT/initramfs-lts" "$OUT/portix-pc-rootfs.tar.gz" "$OUT/portix-pc-rootfs.squashfs"
echo "[OK] PortixOS PC rootfs built cleanly!"
