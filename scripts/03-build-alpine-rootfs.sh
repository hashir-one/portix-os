#!/usr/bin/env bash
# Builds:
#   1. out/initramfs-portix.cpio.gz   (tiny busybox rescue + USB RNDIS + switch_root initramfs)
#   2. out/portix-os-rootfs.tar.gz    (full headless Alpine Linux aarch64 rootfs for PortixOS)
set -euo pipefail

WORK="/root/portix-os"
OUT_WIN="/mnt/d/PROJECS/portix-os-on5xelte/out"
ALPINE_VER="${ALPINE_VER:-3.21}"
ALPINE_POINT="${ALPINE_POINT:-3.21.3}"
MINI_URL="https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/releases/aarch64/alpine-minirootfs-${ALPINE_POINT}-aarch64.tar.gz"

mkdir -p "$WORK/cache" "$OUT_WIN"
rm -rf "$WORK/rootfs" "$WORK/initrd"
mkdir -p "$WORK/rootfs" "$WORK/initrd"

if [ ! -f "$OUT_WIN/portix" ]; then
  echo "ERROR: $OUT_WIN/portix missing. Cross-compile Go server first." >&2
  exit 1
fi
if [ ! -f "$OUT_WIN/cloudflared" ]; then
  echo "ERROR: $OUT_WIN/cloudflared missing." >&2
  exit 1
fi

MINI_FILE="$WORK/cache/alpine-minirootfs-${ALPINE_POINT}-aarch64.tar.gz"
if [ ! -f "$MINI_FILE" ]; then
  echo "[1/5] Downloading Alpine ${ALPINE_POINT} aarch64 minirootfs..."
  curl -fL --retry 3 -o "$MINI_FILE" "$MINI_URL"
fi

echo "[2/5] Extracting Alpine rootfs & preparing qemu-aarch64 chroot..."
tar -xzf "$MINI_FILE" -C "$WORK/rootfs"
cp /etc/resolv.conf "$WORK/rootfs/etc/resolv.conf"

QEMU_BIN="$(command -v qemu-aarch64-static || command -v qemu-aarch64 || true)"
if [ -z "$QEMU_BIN" ]; then
  DEBIAN_FRONTEND=noninteractive apt-get update -qq
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends qemu-user-static || \
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends qemu-user
  QEMU_BIN="$(command -v qemu-aarch64-static || command -v qemu-aarch64)"
fi

CHROOT_EMU=""
if ! ldd "$QEMU_BIN" >/dev/null 2>&1; then
  cp "$QEMU_BIN" "$WORK/rootfs/usr/bin/qemu-aarch64-static"
  CHROOT_EMU="/usr/bin/qemu-aarch64-static"
fi

cat > "$WORK/rootfs/etc/apk/repositories" <<EOF
http://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/main
http://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/community
EOF

echo "[3/5] Installing headless server packages into Alpine rootfs..."
chroot "$WORK/rootfs" $CHROOT_EMU /bin/sh -ec '
  apk update
  apk add --no-cache \
    alpine-base \
    busybox-static \
    openrc \
    openssh \
    wpa_supplicant \
    iw \
    iproute2 \
    iptables \
    iptables-legacy \
    iptables-openrc \
    fail2ban \
    fail2ban-openrc \
    chrony \
    chrony-openrc \
    busybox-openrc \
    unzip \
    ca-certificates \
    curl \
    bash \
    e2fsprogs \
    tzdata \
    util-linux \
    htop \
    nano \
    zram-init \
    git \
    sqlite \
    nginx \
    mariadb \
    mariadb-client \
    mariadb-openrc \
    php83 php83-fpm php83-common php83-cli php83-opcache \
    php83-mysqli php83-mysqlnd php83-pdo php83-pdo_mysql php83-pdo_sqlite php83-sqlite3 \
    php83-mbstring php83-xml php83-dom php83-simplexml php83-xmlwriter php83-xmlreader \
    php83-zip php83-curl php83-gd php83-bcmath php83-intl php83-bz2 php83-sockets \
    php83-openssl php83-session php83-ctype php83-fileinfo php83-tokenizer \
    php83-iconv php83-phar php83-pecl-redis \
    composer phpmyadmin \
    python3 \
    docker-cli \
    docker-engine \
    containerd \
    runc || apk add --no-cache \
    alpine-base busybox-static openrc openssh wpa_supplicant iw iproute2 iptables \
    ca-certificates curl bash e2fsprogs tzdata util-linux htop nano git sqlite nginx

  # Create rootfs marker & standard dirs
  touch /.portixos-root
  mkdir -p /etc/portix /var/log/portix /var/lib/portix/apps /var/www /efs /system/etc/wifi /run/openrc
  echo "portixos" > /etc/hostname

  # Configure default root password (CHANGE ON FIRST LOGIN!)
  echo "root:portixos" | chpasswd

  # Allow root SSH login on LAN/USB
  sed -i "s/^#*PermitRootLogin.*/PermitRootLogin yes/" /etc/ssh/sshd_config
  sed -i "s/^#*PasswordAuthentication.*/PasswordAuthentication yes/" /etc/ssh/sshd_config

  # Enable OpenRC services at boot
  rc-update add devfs sysinit
  rc-update add dmesg sysinit
  rc-update add mdev sysinit
  rc-update add hwdrivers sysinit
  rc-update add procfs boot
  rc-update add modules boot
  rc-update add sysctl boot
  rc-update add hostname boot
  rc-update add bootmisc boot
  rc-update add local default
  rc-update add sshd default
  rc-update add networking default
  # Keep docker manual until verified on 3.18.140 kernel:
  # rc-update add docker default
'

echo "[4/5] Installing Portix, PortixOS UI, cloudflared, OpenRC services & systemctl shims..."
install -m 0755 "$OUT_WIN/portix" "$WORK/rootfs/usr/local/bin/portix"
if [ -f "$OUT_WIN/portixos-ui" ]; then
  install -m 0755 "$OUT_WIN/portixos-ui" "$WORK/rootfs/usr/local/bin/portixos-ui"
fi
install -m 0755 "$OUT_WIN/cloudflared" "$WORK/rootfs/usr/local/bin/cloudflared"
mkdir -p "$WORK/rootfs/etc/portix/workers" "$WORK/rootfs/var/log/portix" "$WORK/rootfs/var/backups/portixos"

# Default Portix config (bound to 0.0.0.0:8443; iptables restricts public ingress to lo & usb0/wlan0 LAN until tunnels configured)
cat > "$WORK/rootfs/etc/portix/config.json" <<'EOF'
{
  "mode": "linux",
  "host": "0.0.0.0",
  "port": 8443,
  "allow_direct_access": true,
  "data_dir": "/etc/portix",
  "db_path": "/etc/portix/panel.db",
  "log_dir": "/var/log/portix",
  "apps_dir": "/var/lib/portix/apps",
  "cloudflared_bin": "/usr/local/bin/cloudflared",
  "port_range_min": 8080,
  "port_range_max": 9000,
  "session_expiry": 24
}
EOF

# OpenRC service: portix
cat > "$WORK/rootfs/etc/init.d/portix" <<'EOF'
#!/sbin/openrc-run
name="portix"
description="Portix Server Control Panel"
command="/usr/local/bin/portix"
command_background="yes"
pidfile="/run/portix.pid"
output_log="/var/log/portix/portix.log"
error_log="/var/log/portix/portix.log"
directory="/etc/portix"

depend() {
    need net localmount
    after firewall
}

start_pre() {
    mkdir -p /var/log/portix /etc/portix /var/lib/portix/apps
    export PORTIX_MODE=linux
    export PORTIX_DATA_DIR=/etc/portix
    export PORTIX_LOG_DIR=/var/log/portix
    export PORTIX_APPS_DIR=/var/lib/portix/apps
    export PORTIX_CLOUDFLARED_BIN=/usr/local/bin/cloudflared
}
EOF
chmod 0755 "$WORK/rootfs/etc/init.d/portix"

# OpenRC services: Cloudflare tunnels
# Uses explicit PID tracking + --grace-period 5s + TERM/15/KILL/5 so:
#   1) cloudflared finishes draining QUIC streams cleanly on restart
#   2) panel and apps tunnels never collide under start-stop-daemon's /proc/exe check
for t in panel apps; do
  if [ "$t" = "panel" ]; then
    METRICS="127.0.0.1:20241"
  else
    METRICS="127.0.0.1:20242"
  fi
  cat > "$WORK/rootfs/etc/init.d/portix-${t}-tunnel" <<EOF
#!/sbin/openrc-run
name="portix-${t}-tunnel"
description="Portix Cloudflare Tunnel (${t})"
pidfile="/run/portix-${t}-tunnel.pid"
retry="TERM/15/KILL/5"

depend() {
    need net
}

start_pre() {
    mkdir -p /var/log/portix /run
    [ -f /etc/portix/portix-${t}.yml ] || {
        eerror "/etc/portix/portix-${t}.yml not configured yet"
        return 1
    }
}

start() {
    ebegin "Starting portix-${t}-tunnel"
    if [ -f "/run/portix-${t}-tunnel.pid" ] && kill -0 "\$(cat "/run/portix-${t}-tunnel.pid" 2>/dev/null)" 2>/dev/null; then
        eend 0
        return 0
    fi
    rm -f "/run/portix-${t}-tunnel.pid"
    nohup /usr/local/bin/cloudflared tunnel --no-autoupdate --grace-period 5s --metrics ${METRICS} --config /etc/portix/portix-${t}.yml run >>/var/log/portix/portix-${t}-tunnel.log 2>&1 </dev/null &
    PID=\$!
    echo "\$PID" > "/run/portix-${t}-tunnel.pid"
    sleep 1
    if kill -0 "\$PID" 2>/dev/null; then
        eend 0
    else
        rm -f "/run/portix-${t}-tunnel.pid"
        eend 1 "cloudflared exited immediately — check /var/log/portix/portix-${t}-tunnel.log"
    fi
}

stop() {
    ebegin "Stopping portix-${t}-tunnel"
    if [ -f "/run/portix-${t}-tunnel.pid" ]; then
        PID="\$(cat "/run/portix-${t}-tunnel.pid" 2>/dev/null || true)"
        if [ -n "\$PID" ] && kill -0 "\$PID" 2>/dev/null; then
            kill -TERM "\$PID" 2>/dev/null || true
            i=0
            while kill -0 "\$PID" 2>/dev/null && [ \$i -lt 15 ]; do
                sleep 1
                i=\$((i + 1))
            done
            if kill -0 "\$PID" 2>/dev/null; then
                kill -KILL "\$PID" 2>/dev/null || true
                sleep 1
            fi
        fi
        rm -f "/run/portix-${t}-tunnel.pid"
    else
        pkill -TERM -f "cloudflared.*/etc/portix/portix-${t}.yml" 2>/dev/null || true
        sleep 2
        pkill -KILL -f "cloudflared.*/etc/portix/portix-${t}.yml" 2>/dev/null || true
    fi
    eend 0
}

status() {
    if [ -f "/run/portix-${t}-tunnel.pid" ] && kill -0 "\$(cat "/run/portix-${t}-tunnel.pid" 2>/dev/null)" 2>/dev/null; then
        einfo "status: started"
        return 0
    fi
    MPID="\$(pgrep -f "cloudflared.*/etc/portix/portix-${t}.yml" | head -n1 || true)"
    if [ -n "\$MPID" ]; then
        echo "\$MPID" > "/run/portix-${t}-tunnel.pid"
        einfo "status: started"
        return 0
    fi
    einfo "status: stopped"
    return 3
}
EOF
  chmod 0755 "$WORK/rootfs/etc/init.d/portix-${t}-tunnel"
done

# OpenRC systemctl shim so Portix Linux mode manages OpenRC cleanly
cat > "$WORK/rootfs/usr/local/bin/systemctl" <<'EOF'
#!/bin/sh
ACTION="$1"
SVC="$2"
SVC="${SVC%.service}"
case "$SVC" in
  php8.3-fpm|php8.2-fpm|php83-fpm|php-fpm) SVC="php-fpm83" ;;
  mysql|mysqld) SVC="mariadb" ;;
esac
case "$ACTION" in
  start|stop|restart|reload)
    exec rc-service "$SVC" "$ACTION"
    ;;
  is-active)
    if rc-service "$SVC" status >/dev/null 2>&1; then
      echo "active"
      exit 0
    else
      echo "inactive"
      exit 3
    fi
    ;;
  is-enabled)
    if rc-update show default 2>/dev/null | grep -qw "$SVC"; then
      echo "enabled"
      exit 0
    fi
    echo "disabled"
    exit 1
    ;;
  enable)
    exec rc-update add "$SVC" default
    ;;
  disable)
    exec rc-update del "$SVC" default
    ;;
  daemon-reload)
    exit 0
    ;;
  *)
    echo "systemctl-shim: unsupported action '$ACTION' for '$SVC'" >&2
    exit 1
    ;;
esac
EOF
chmod 0755 "$WORK/rootfs/usr/local/bin/systemctl"

# OpenRC journalctl shim reading /var/log/portix/*.log
cat > "$WORK/rootfs/usr/local/bin/journalctl" <<'EOF'
#!/bin/sh
SVC=""
LINES="50"
while [ $# -gt 0 ]; do
  case "$1" in
    -u) SVC="${2%.service}"; shift 2 ;;
    -n) LINES="$2"; shift 2 ;;
    *) shift ;;
  esac
done
LOG="/var/log/portix/${SVC}.log"
[ -f "$LOG" ] || LOG="/var/log/${SVC}.log"
[ -f "$LOG" ] && exec tail -n "$LINES" "$LOG"
echo "No log file for ${SVC}"
EOF
chmod 0755 "$WORK/rootfs/usr/local/bin/journalctl"

# Finalize boot stage & ensure services are ready (early hardware + bootanim live in portixos-early)
cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/00-portixos-init.start "$WORK/rootfs/etc/local.d/00-portixos-init.start"
chmod 0755 "$WORK/rootfs/etc/local.d/00-portixos-init.start"

# Early-boot hardware/cgroups/zram/RNDIS/Wi-Fi/bootanim + graceful shutdown/reboot sequence
cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-early.initd "$WORK/rootfs/etc/init.d/portixos-early"
chmod 0755 "$WORK/rootfs/etc/init.d/portixos-early"
ln -sf /etc/init.d/portixos-early "$WORK/rootfs/etc/runlevels/boot/portixos-early"

# Prevent 360+/min getty respawn loop on headless Exynos 7570 (no CONFIG_VT) & give MariaDB 30s on boot
[ -f "$WORK/rootfs/etc/inittab" ] && sed -i 's|^tty[1-6]::|#&|' "$WORK/rootfs/etc/inittab"
[ -f "$WORK/rootfs/etc/init.d/mariadb" ] && sed -i 's/ewaitfile 10 /ewaitfile 30 /' "$WORK/rootfs/etc/init.d/mariadb"

# Silence cloudflared ICMP proxy group warning & tune PHP-FPM83 for 1.8 GB RAM
mkdir -p "$WORK/rootfs/etc/sysctl.d"
cat > "$WORK/rootfs/etc/sysctl.d/99-portix.conf" <<'EOF'
net.ipv4.ping_group_range = 0 65535
net.ipv4.ip_forward = 1
EOF
if [ -f "$WORK/rootfs/etc/php83/php-fpm.d/www.conf" ]; then
  sed -i 's/^pm.max_children = .*/pm.max_children = 10/' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  grep -q '^pm.max_requests' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf" || echo 'pm.max_requests = 500' >> "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
fi
cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-backup.sh "$WORK/rootfs/usr/local/bin/portixos-backup"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-backup"
if [ -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-firewall.sh ]; then
  cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-firewall.sh "$WORK/rootfs/usr/local/bin/portixos-firewall"
  chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-firewall"
fi

cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-shutdown.sh "$WORK/rootfs/usr/local/bin/portixos-shutdown"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-shutdown"
cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-shutdown.initd "$WORK/rootfs/etc/init.d/portixos-shutdown"
chmod 0755 "$WORK/rootfs/etc/init.d/portixos-shutdown"
mkdir -p "$WORK/rootfs/etc/runlevels/shutdown"
ln -sf /etc/init.d/portixos-shutdown "$WORK/rootfs/etc/runlevels/shutdown/portixos-shutdown"
ln -sf /etc/init.d/killprocs "$WORK/rootfs/etc/runlevels/shutdown/killprocs"
ln -sf /etc/init.d/savecache "$WORK/rootfs/etc/runlevels/shutdown/savecache"
ln -sf /etc/init.d/mount-ro "$WORK/rootfs/etc/runlevels/shutdown/mount-ro"

# Enable Portix OpenRC service at default runlevel
ln -sf /etc/init.d/portix "$WORK/rootfs/etc/runlevels/default/portix"

# Helpful status CLI
cat > "$WORK/rootfs/etc/motd" <<'EOF'
  ____            _   _       ___  ____
 |  _ \ ___  _ __| |_(_)_  __/ _ \/ ___|
 | |_) / _ \| '__| __| \ \/ / | | \___ \
 |  __/ (_) | |  | |_| |>  <| |_| |___) |
 |_|   \___/|_|   \__|_/_/\_\\___/|____/

 PortixOS • Samsung Galaxy J5 Prime (SM-G570F / on5xelte)
 Built by Muhammed Hashir M — Cloud, AI & Systems Engineer
 Web: https://hashir.one  |  GitHub: https://github.com/hashir-one/portix-os

EOF
cat > "$WORK/rootfs/etc/portixos-release" <<'EOF'
NAME="PortixOS"
VARIANT="mobile-on5xelte"
AUTHOR="Muhammed Hashir M (Hashir)"
ROLE="Cloud, AI & Systems Engineer"
WEBSITE="https://hashir.one"
EMAIL="hi@hashir.one"
REPO="https://github.com/hashir-one/portix-os"
EOF
cat > "$WORK/rootfs/usr/local/bin/portixos-status" <<'EOF'
#!/bin/sh
echo "=== PortixOS (SM-G570F / on5xelte) — by Muhammed Hashir M (hashir.one) ==="
echo "Kernel : $(uname -r) ($(uname -m))"
echo "Uptime : $(uptime)"
echo "Memory :"
free -h
echo "Disk   :"
df -h /
if [ -d /sys/class/power_supply/battery ]; then
  echo "Battery: $(cat /sys/class/power_supply/battery/capacity 2>/dev/null)% | $(cat /sys/class/power_supply/battery/status 2>/dev/null) | temp=$(cat /sys/class/power_supply/battery/temp 2>/dev/null) (0.1C)"
fi
echo "Network:"
ip -4 -brief addr show 2>/dev/null || ip -4 addr show | grep inet
echo "Services:"
for s in sshd portix portix-panel-tunnel portix-apps-tunnel docker; do
  printf "  %-22s %s\n" "$s" "$(systemctl is-active "$s" 2>/dev/null || echo inactive)"
done
EOF
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-status"

# Adaptive Power & Thermal Controller (portixos-powerd)
cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-powerd.sh "$WORK/rootfs/usr/local/bin/portixos-powerd"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-powerd"
cp -f /mnt/d/PROJECS/portix-os-on5xelte/scripts/portixos-powerd.initd "$WORK/rootfs/etc/init.d/portixos-powerd"
chmod 0755 "$WORK/rootfs/etc/init.d/portixos-powerd"
ln -sf /etc/init.d/portixos-powerd "$WORK/rootfs/etc/runlevels/default/portixos-powerd"
mkdir -p "$WORK/rootfs/etc/periodic/15min"
cat > "$WORK/rootfs/etc/periodic/15min/portixos-thermal" <<'EOF'
#!/bin/sh
rc-service portixos-powerd status >/dev/null 2>&1 || rc-service portixos-powerd start >/dev/null 2>&1 || true
EOF
chmod 0755 "$WORK/rootfs/etc/periodic/15min/portixos-thermal"
cat > "$WORK/rootfs/usr/local/bin/portixos-thermal-guard" <<'EOF'
#!/bin/sh
exec /usr/local/bin/portixos-powerd --once
EOF
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-thermal-guard"

# Keep /etc/hosts & resolv.conf clean
cat > "$WORK/rootfs/etc/hosts" <<'EOF'
127.0.0.1 localhost portixos
::1       localhost ip6-localhost ip6-loopback
EOF
cat > "$WORK/rootfs/etc/resolv.conf" <<'EOF'
nameserver 1.1.1.1
nameserver 8.8.8.8
EOF

# Remove qemu-aarch64-static from target rootfs
rm -f "$WORK/rootfs/usr/bin/qemu-aarch64-static"

# Build tiny rescue + switch_root initramfs using busybox-static from the Alpine rootfs
echo "[5/5] Building tiny initramfs-portix.cpio.gz and portix-os-rootfs.tar.gz..."
INITRD="$WORK/initrd"
mkdir -p "$INITRD"/{bin,sbin,etc,proc,sys,dev,run,newroot,efs}
cp -f "$WORK/rootfs/bin/busybox.static" "$INITRD/bin/busybox"
chmod 0755 "$INITRD/bin/busybox"
for cmd in sh mount umount mkdir mknod sleep cat echo ls ln rm cp grep awk sed switch_root ip ifconfig route udhcpd telnetd dmesg chmod; do
  ln -sf /bin/busybox "$INITRD/bin/$cmd"
done

cat > "$INITRD/init" <<'EOF'
#!/bin/sh
export PATH=/bin:/sbin:/usr/bin:/usr/sbin

mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev 2>/dev/null || mount -t tmpfs tmpfs /dev
mkdir -p /dev/pts /run /newroot /efs
mount -t devpts devpts /dev/pts 2>/dev/null || true

# Bring up USB RNDIS gadget immediately for unbrickable rescue/debug access
setup_usb_net() {
  if [ -d /sys/class/android_usb/android0 ]; then
    echo 0 > /sys/class/android_usb/android0/enable 2>/dev/null || true
    echo 04e8 > /sys/class/android_usb/android0/idVendor 2>/dev/null || true
    echo 6863 > /sys/class/android_usb/android0/idProduct 2>/dev/null || true
    echo rndis > /sys/class/android_usb/android0/functions 2>/dev/null || true
    echo 1 > /sys/class/android_usb/android0/enable 2>/dev/null || true
    sleep 1
  fi
  if ip link show usb0 >/dev/null 2>&1; then
    ip addr add 172.16.42.1/24 dev usb0 2>/dev/null || true
    ip link set usb0 up 2>/dev/null || true
    cat > /etc/udhcpd.conf <<'DCFG'
start 172.16.42.2
end 172.16.42.20
interface usb0
opt subnet 255.255.255.0
opt lease 86400
DCFG
    udhcpd /etc/udhcpd.conf 2>/dev/null || true
  fi
}

# Wait briefly for eMMC partitions
sleep 2

ROOT_DEV=""
for cand in \
  /dev/disk/by-label/portixos \
  /dev/block/platform/*/by-name/USERDATA \
  /dev/block/platform/*/by-name/userdata \
  /dev/block/platform/*/by-name/SYSTEM \
  /dev/block/platform/*/by-name/system \
  /dev/mmcblk0p21 /dev/mmcblk0p20 /dev/mmcblk0p19 /dev/mmcblk0p18 /dev/mmcblk0p22 /dev/mmcblk0p23 /dev/mmcblk0p24 /dev/mmcblk0p25; do
  [ -b "$cand" ] || continue
  if mount -t ext4 -o rw,noatime "$cand" /newroot 2>/dev/null; then
    if [ -f /newroot/.portixos-root ] && [ -x /newroot/sbin/init ]; then
      ROOT_DEV="$cand"
      break
    fi
    umount /newroot 2>/dev/null || true
  fi
done

if [ -n "$ROOT_DEV" ]; then
  # Mount /efs read-only for Samsung SCSC Wi-Fi MAC calibration (.mac.info)
  for efs in /dev/block/platform/*/by-name/EFS /dev/block/platform/*/by-name/efs /dev/mmcblk0p3; do
    if [ -b "$efs" ] && mount -t ext4 -o ro "$efs" /newroot/efs 2>/dev/null; then
      break
    fi
  done
  mount --move /dev /newroot/dev
  mount --move /proc /newroot/proc
  mount --move /sys /newroot/sys
  exec switch_root /newroot /sbin/init
fi

# Failsafe rescue shell over USB RNDIS if rootfs isn't flashed yet
setup_usb_net
echo "[PortixOS initramfs] Rootfs (/.portixos-root) not found — starting rescue telnetd on 172.16.42.1:23" > /dev/kmsg 2>/dev/null || true
telnetd -b 172.16.42.1 -p 23 -l /bin/sh 2>/dev/null || true
while true; do
  /bin/sh
  sleep 1
done
EOF
chmod 0755 "$INITRD/init"

(cd "$INITRD" && find . -print0 | cpio --null -o --format=newc 2>/dev/null | gzip -9 > "$OUT_WIN/initramfs-portix.cpio.gz")
tar -C "$WORK/rootfs" -czf "$OUT_WIN/portix-os-rootfs.tar.gz" .

ls -lh "$OUT_WIN/initramfs-portix.cpio.gz" "$OUT_WIN/portix-os-rootfs.tar.gz"
echo "[OK] Alpine rootfs & initramfs built."
