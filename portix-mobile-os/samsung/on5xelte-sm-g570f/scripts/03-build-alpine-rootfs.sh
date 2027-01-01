#!/usr/bin/env bash
# Builds:
#   1. out/initramfs-portix.cpio.gz   (tiny busybox rescue + USB RNDIS + switch_root initramfs)
#   2. out/portix-os-rootfs.tar.gz    (full headless Alpine Linux aarch64 rootfs for PortixOS)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WORK="/root/portix-os"
OUT_WIN="$MODEL_ROOT/out"
VERSION="${VERSION:-v1.1.12}"
EDITION="${EDITION:-Mobile}"
SERIES="${SERIES:-1.1}"
CODENAME="${CODENAME:-Nova}"
PRETTY_NAME="PortixOS ${EDITION} ${SERIES} \"${CODENAME}\" (${VERSION})"
ALPINE_VER="${ALPINE_VER:-3.21}"
ALPINE_POINT="${ALPINE_POINT:-3.21.3}"
MINI_URL="https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/releases/aarch64/alpine-minirootfs-${ALPINE_POINT}-aarch64.tar.gz"
FUSE_SNAP_VER="2.1.7"
FUSE_SNAP_URL="https://github.com/containerd/fuse-overlayfs-snapshotter/releases/download/v${FUSE_SNAP_VER}/containerd-fuse-overlayfs-${FUSE_SNAP_VER}-linux-arm64.tar.gz"
FUSE_SNAP_SHA256="94ed6c2c3bece42e0c789ea056565b64fe487de4644121ee0dfb8acd8ef9369c"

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
    sfdisk \
    openssl \
    fuse-overlayfs \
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
  mkdir -p /etc/portix /var/log/portix /var/lib/portix/apps /var/www /mnt/portix-data /efs /system/etc/wifi /run/openrc
  echo "portixos" > /etc/hostname

  # Configure default root password (CHANGE ON FIRST LOGIN!)
  echo "root:portixos" | chpasswd

  # Allow root SSH login on LAN/USB
  sed -i "s/^#*PermitRootLogin.*/PermitRootLogin yes/" /etc/ssh/sshd_config
  sed -i "s/^#*PasswordAuthentication.*/PasswordAuthentication yes/" /etc/ssh/sshd_config

  # Create www-data user/group (UID/GID matching Alpine nginx/php ecosystems) and cross-add nginx <-> www-data
  getent group www-data >/dev/null 2>&1 || addgroup -g 82 -S www-data
  getent passwd www-data >/dev/null 2>&1 || adduser -u 82 -D -S -G www-data www-data
  addgroup nginx www-data 2>/dev/null || true
  addgroup www-data nginx 2>/dev/null || true

  # Universal UTC default timezone (users can switch via ln -sf /usr/share/zoneinfo/<Zone> /etc/localtime)
  ln -sf /usr/share/zoneinfo/UTC /etc/localtime
  echo "UTC" > /etc/timezone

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
  rc-update add syslog boot
  rc-update add local default
  rc-update add sshd default
  rc-update add networking default
  rc-update add chronyd default
  rc-update add crond default
  rc-update add fail2ban default
  rc-update add mariadb default
  rc-update add nginx default
  rc-update add php-fpm83 default
  rc-update add docker default
'

echo "[4/5] Installing Portix, PortixOS UI, cloudflared, OpenRC services & systemctl shims..."
install -m 0755 "$OUT_WIN/portix" "$WORK/rootfs/usr/local/bin/portix"
if [ -f "$OUT_WIN/portixos-ui" ]; then
  install -m 0755 "$OUT_WIN/portixos-ui" "$WORK/rootfs/usr/local/bin/portixos-ui"
fi
install -m 0755 "$OUT_WIN/cloudflared" "$WORK/rootfs/usr/local/bin/cloudflared"

# Official containerd-fuse-overlayfs proxy snapshotter (enables real CoW Docker layers on Linux 3.18.140+)
FUSE_SNAP_TGZ="$WORK/cache/containerd-fuse-overlayfs-${FUSE_SNAP_VER}-linux-arm64.tar.gz"
if [ ! -f "$FUSE_SNAP_TGZ" ]; then
  echo "  Downloading containerd-fuse-overlayfs v${FUSE_SNAP_VER} (linux/arm64)..."
  curl -fL --retry 3 -o "$FUSE_SNAP_TGZ" "$FUSE_SNAP_URL"
fi
echo "${FUSE_SNAP_SHA256}  ${FUSE_SNAP_TGZ}" | sha256sum -c -
rm -rf "$WORK/fuse-snap" && mkdir -p "$WORK/fuse-snap"
tar -C "$WORK/fuse-snap" -xzf "$FUSE_SNAP_TGZ"
install -m 0755 "$WORK/fuse-snap/containerd-fuse-overlayfs-grpc" "$WORK/rootfs/usr/local/bin/containerd-fuse-overlayfs-grpc"
install -m 0755 "$SCRIPT_DIR/fuse-overlayfs-wrapper.sh" "$WORK/rootfs/usr/local/bin/fuse-overlayfs"
rm -rf "$WORK/fuse-snap"

mkdir -p "$WORK/rootfs/etc/portix/workers" "$WORK/rootfs/var/log/portix" "$WORK/rootfs/var/backups/portixos" \
         "$WORK/rootfs/var/lib/containerd" "$WORK/rootfs/var/lib/containerd-fuse-overlayfs" \
         "$WORK/rootfs/var/cache/portixos-ota" "$WORK/rootfs/var/lib/portixos-ota/rollback"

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

# OpenRC services: Cloudflare tunnels (supervised with offline DNS backoff)
install -m 0755 "$SCRIPT_DIR/portixos-tunnel-run.sh" "$WORK/rootfs/usr/local/bin/portixos-tunnel-run"
mkdir -p "$WORK/rootfs/etc/udhcpc/post-bound" "$WORK/rootfs/etc/udhcpc/post-renew"
install -m 0755 "$SCRIPT_DIR/udhcpc-portix-dns.sh" "$WORK/rootfs/etc/udhcpc/post-bound/99-portixos-dns"
install -m 0755 "$SCRIPT_DIR/udhcpc-portix-dns.sh" "$WORK/rootfs/etc/udhcpc/post-renew/99-portixos-dns"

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
supervisor="supervise-daemon"
command="/usr/local/bin/portixos-tunnel-run"
command_args="${t} ${METRICS} /etc/portix/portix-${t}.yml"
output_log="/var/log/portix/portix-${t}-tunnel.log"
error_log="/var/log/portix/portix-${t}-tunnel.log"
pidfile="/run/portix-${t}-tunnel.pid"
respawn_delay=5
respawn_max=0
respawn_period=10
retry="TERM/15/KILL/5"

depend() {
    need net
    after networking chronyd firewall
}

start_pre() {
    mkdir -p /var/log/portix /run
    if [ ! -s /etc/portix/portix-${t}.yml ]; then
        eerror "/etc/portix/portix-${t}.yml missing or empty"
        return 1
    fi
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

# Local.d scripts: finalize boot stage, runtime dirs, and host firewall
cp -f "$SCRIPT_DIR/00-portixos-init.start" "$WORK/rootfs/etc/local.d/00-portixos-init.start"
chmod 0755 "$WORK/rootfs/etc/local.d/00-portixos-init.start"

cat > "$WORK/rootfs/etc/local.d/01-portixos-stack.start" <<'EOF'
#!/bin/sh
mkdir -p /var/run/php /run/nginx /var/log/nginx
chown www-data:www-data /var/run/php 2>/dev/null || true
chmod 0775 /var/run/php
# Backwards-compat symlink for legacy PHP 8.2 nginx configs
[ -S /var/run/php/php8.3-fpm.sock ] && ln -sf /var/run/php/php8.3-fpm.sock /var/run/php/php8.2-fpm.sock || true
EOF
chmod 0755 "$WORK/rootfs/etc/local.d/01-portixos-stack.start"

cat > "$WORK/rootfs/etc/local.d/02-portixos-firewall.start" <<'EOF'
#!/bin/sh
/usr/local/bin/portixos-firewall
EOF
chmod 0755 "$WORK/rootfs/etc/local.d/02-portixos-firewall.start"

# Ensure Nginx includes /etc/nginx/sites-enabled/*.conf
mkdir -p "$WORK/rootfs/etc/nginx/sites-enabled"
if [ -f "$WORK/rootfs/etc/nginx/nginx.conf" ] && ! grep -q 'sites-enabled' "$WORK/rootfs/etc/nginx/nginx.conf"; then
  sed -i 's|include /etc/nginx/http.d/\*.conf;|include /etc/nginx/http.d/*.conf;\n\tinclude /etc/nginx/sites-enabled/*.conf;|' "$WORK/rootfs/etc/nginx/nginx.conf"
fi

# MariaDB tuned for 1.8 GB RAM & IPv4 binding (protected from LAN/WAN by PORTIX_INPUT DROP; allows Docker bridge 172.17.0.1)
mkdir -p "$WORK/rootfs/etc/my.cnf.d"
cat > "$WORK/rootfs/etc/my.cnf.d/portixos.cnf" <<'EOF'
[mariadbd]
bind-address = 0.0.0.0
innodb_buffer_pool_size = 64M
max_connections = 40
performance_schema = OFF
EOF

# Docker + containerd + fuse-overlayfs proxy snapshotter (real CoW layers on Linux 3.18.140+)
mkdir -p "$WORK/rootfs/etc/docker" "$WORK/rootfs/etc/containerd"
cat > "$WORK/rootfs/etc/docker/daemon.json" <<'EOF'
{
  "storage-driver": "fuse-overlayfs",
  "features": { "containerd-snapshotter": true },
  "containerd": "/run/containerd/containerd.sock",
  "iptables": true,
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "2" }
}
EOF
install -m 0755 "$SCRIPT_DIR/containerd-fuse-overlayfs.initd" "$WORK/rootfs/etc/init.d/containerd-fuse-overlayfs"
if [ ! -f "$WORK/rootfs/etc/containerd/config.toml" ]; then
  cat > "$WORK/rootfs/etc/containerd/config.toml" <<'EOF'
version = 2

[proxy_plugins]
  [proxy_plugins.'fuse-overlayfs']
    type = 'snapshot'
    address = '/run/containerd-fuse-overlayfs.sock'
EOF
elif ! grep -q "proxy_plugins\.'fuse-overlayfs'" "$WORK/rootfs/etc/containerd/config.toml"; then
  cat >> "$WORK/rootfs/etc/containerd/config.toml" <<'EOF'

[proxy_plugins]
  [proxy_plugins.'fuse-overlayfs']
    type = 'snapshot'
    address = '/run/containerd-fuse-overlayfs.sock'
EOF
fi
if [ -f "$WORK/rootfs/etc/init.d/containerd" ] && ! grep -q "containerd-fuse-overlayfs" "$WORK/rootfs/etc/init.d/containerd"; then
  sed -i 's/need sysfs cgroups/need sysfs cgroups containerd-fuse-overlayfs/' "$WORK/rootfs/etc/init.d/containerd"
fi
for _svc in containerd docker; do
  if [ -f "$WORK/rootfs/etc/init.d/$_svc" ] && ! grep -q '^export PATH="/usr/local/bin:\${PATH}"' "$WORK/rootfs/etc/init.d/$_svc"; then
    sed -i '/^export PATH=/d' "$WORK/rootfs/etc/init.d/$_svc"
    sed -i '2i export PATH="/usr/local/bin:${PATH}"' "$WORK/rootfs/etc/init.d/$_svc"
  fi
done
if [ -f "$WORK/rootfs/etc/init.d/docker" ] && ! grep -q "containerd" "$WORK/rootfs/etc/init.d/docker"; then
  sed -i 's/need sysfs cgroups net/need sysfs cgroups net containerd/' "$WORK/rootfs/etc/init.d/docker"
fi

# fail2ban SSH protection (protects USB rescue subnet from accidental lockout)
mkdir -p "$WORK/rootfs/etc/fail2ban/jail.d"
cat > "$WORK/rootfs/etc/fail2ban/jail.d/portixos.local" <<'EOF'
[DEFAULT]
bantime  = 1h
findtime = 10m
maxretry = 5
ignoreip = 127.0.0.1/8 ::1 172.16.42.0/24
banaction = iptables-multiport

[sshd]
enabled = true
port    = ssh
backend = polling
logpath = /var/log/messages
EOF

# Clean phpMyAdmin config with empty blowfish_secret (populated uniquely on first boot by portixos-early)
mkdir -p "$WORK/rootfs/etc/phpmyadmin" "$WORK/rootfs/var/lib/phpmyadmin/tmp" "$WORK/rootfs/usr/share/webapps/phpmyadmin/tmp"
if [ -f "$WORK/rootfs/etc/phpmyadmin/config.inc.php" ]; then
  sed -i "s|\['blowfish_secret'\] = '.*';|['blowfish_secret'] = '';|" "$WORK/rootfs/etc/phpmyadmin/config.inc.php"
fi
chmod 0640 "$WORK/rootfs/etc/phpmyadmin/config.inc.php" 2>/dev/null || true
chown root:www-data "$WORK/rootfs/etc/phpmyadmin/config.inc.php" 2>/dev/null || true

# Daily automated backup & OTA check cron scripts
mkdir -p "$WORK/rootfs/etc/periodic/daily"
cat > "$WORK/rootfs/etc/periodic/daily/portixos-backup" <<'EOF'
#!/bin/sh
/usr/local/bin/portixos-backup
EOF
chmod 0755 "$WORK/rootfs/etc/periodic/daily/portixos-backup"
cat > "$WORK/rootfs/etc/periodic/daily/portixos-ota-check" <<'EOF'
#!/bin/sh
/usr/local/bin/portixos-ota check >/dev/null 2>&1 || true
EOF
chmod 0755 "$WORK/rootfs/etc/periodic/daily/portixos-ota-check"

# Early-boot hardware/cgroups/zram/RNDIS/Wi-Fi/bootanim + graceful shutdown/reboot sequence
cp -f "$SCRIPT_DIR/portixos-early.initd" "$WORK/rootfs/etc/init.d/portixos-early"
chmod 0755 "$WORK/rootfs/etc/init.d/portixos-early"
ln -sf /etc/init.d/portixos-early "$WORK/rootfs/etc/runlevels/boot/portixos-early"

# Prevent 360+/min getty respawn loop on headless Exynos 7570 (no CONFIG_VT) & give MariaDB 30s on boot
[ -f "$WORK/rootfs/etc/inittab" ] && sed -i 's|^tty[1-6]::|#&|' "$WORK/rootfs/etc/inittab"
[ -f "$WORK/rootfs/etc/init.d/mariadb" ] && sed -i 's/ewaitfile 10 /ewaitfile 30 /' "$WORK/rootfs/etc/init.d/mariadb"

# Silence cloudflared ICMP proxy warning, raise QUIC UDP buffers, and tune PHP-FPM83 for 1.8 GB RAM
mkdir -p "$WORK/rootfs/etc/sysctl.d" "$WORK/rootfs/etc/logrotate.d"
cat > "$WORK/rootfs/etc/sysctl.d/99-portix.conf" <<'EOF'
net.ipv4.ping_group_range = 0 65535
net.ipv4.ip_forward = 1
net.core.rmem_max = 7500000
net.core.rmem_default = 262144
net.core.wmem_max = 7500000
vm.page-cluster = 0
vm.swappiness = 100
EOF
cat > "$WORK/rootfs/etc/logrotate.d/portixos" <<'EOF'
/var/log/portix/*.log /var/log/nginx/*.log /var/log/php83/*.log /var/log/php84/*.log /var/log/portixos*.log {
    daily
    rotate 7
    missingok
    notifempty
    compress
    delaycompress
    maxsize 10M
    copytruncate
}
EOF
if [ -f "$WORK/rootfs/etc/php83/php-fpm.d/www.conf" ]; then
  sed -i 's/^user = .*/user = www-data/' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  sed -i 's/^group = .*/group = www-data/' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  sed -i 's|^listen = .*|listen = /var/run/php/php8.3-fpm.sock|' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  sed -i 's/^;*listen.owner = .*/listen.owner = nginx/' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  sed -i 's/^;*listen.group = .*/listen.group = www-data/' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  sed -i 's/^;*listen.mode = .*/listen.mode = 0660/' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  sed -i 's/^pm.max_children = .*/pm.max_children = 10/' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
  grep -q '^pm.max_requests' "$WORK/rootfs/etc/php83/php-fpm.d/www.conf" || echo 'pm.max_requests = 500' >> "$WORK/rootfs/etc/php83/php-fpm.d/www.conf"
fi
cp -f "$SCRIPT_DIR/portixos-backup.sh" "$WORK/rootfs/usr/local/bin/portixos-backup"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-backup"
cp -f "$SCRIPT_DIR/portixos-storage.sh" "$WORK/rootfs/usr/local/bin/portixos-storage"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-storage"
cp -f "$SCRIPT_DIR/portixos-ota.sh" "$WORK/rootfs/usr/local/bin/portixos-ota"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-ota"
cat > "$WORK/rootfs/etc/portix/ota.conf" <<'EOF'
# PortixOS OTA Configuration (managed by portixos-ota)
OTA_REPO=hashir-one/portix-os
OTA_CHANNEL=stable
OTA_AUTO_CHECK=1
OTA_REQUIRE_SIG=1
OTA_MANIFEST_URL=
EOF
if [ -f "$SCRIPT_DIR/ota-pubkey.pem" ]; then
  install -m 0644 "$SCRIPT_DIR/ota-pubkey.pem" "$WORK/rootfs/etc/portix/ota-pubkey.pem"
fi
mkdir -p "$WORK/rootfs/mnt/portix-data"
if [ -f "$SCRIPT_DIR/portixos-firewall.sh" ]; then
  cp -f "$SCRIPT_DIR/portixos-firewall.sh" "$WORK/rootfs/usr/local/bin/portixos-firewall"
  chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-firewall"
fi

cp -f "$SCRIPT_DIR/portixos-shutdown.sh" "$WORK/rootfs/usr/local/bin/portixos-shutdown"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-shutdown"
cp -f "$SCRIPT_DIR/portixos-shutdown.initd" "$WORK/rootfs/etc/init.d/portixos-shutdown"
chmod 0755 "$WORK/rootfs/etc/init.d/portixos-shutdown"
mkdir -p "$WORK/rootfs/etc/runlevels/shutdown"
ln -sf /etc/init.d/portixos-shutdown "$WORK/rootfs/etc/runlevels/shutdown/portixos-shutdown"
ln -sf /etc/init.d/killprocs "$WORK/rootfs/etc/runlevels/shutdown/killprocs"
ln -sf /etc/init.d/savecache "$WORK/rootfs/etc/runlevels/shutdown/savecache"
ln -sf /etc/init.d/mount-ro "$WORK/rootfs/etc/runlevels/shutdown/mount-ro"

# Enable Portix, containerd-fuse-overlayfs & Cloudflare tunnel OpenRC services at default runlevel
ln -sf /etc/init.d/portix "$WORK/rootfs/etc/runlevels/default/portix"
ln -sf /etc/init.d/portix-panel-tunnel "$WORK/rootfs/etc/runlevels/default/portix-panel-tunnel"
ln -sf /etc/init.d/portix-apps-tunnel "$WORK/rootfs/etc/runlevels/default/portix-apps-tunnel"
[ -x "$WORK/rootfs/etc/init.d/containerd-fuse-overlayfs" ] && ln -sf /etc/init.d/containerd-fuse-overlayfs "$WORK/rootfs/etc/runlevels/default/containerd-fuse-overlayfs"
[ -x "$WORK/rootfs/etc/init.d/containerd" ] && ln -sf /etc/init.d/containerd "$WORK/rootfs/etc/runlevels/default/containerd"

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
cat > "$WORK/rootfs/etc/portixos-release" <<EOF
NAME="PortixOS"
EDITION="${EDITION}"
SERIES="${SERIES}"
CODENAME="${CODENAME}"
VERSION="${VERSION}"
PRETTY_NAME="PortixOS ${EDITION} ${SERIES} \\"${CODENAME}\\" (${VERSION})"
VARIANT="mobile-on5xelte"
CHANNEL="stable"
AUTHOR="Muhammed Hashir M (Hashir)"
ROLE="Cloud, AI & Systems Engineer"
WEBSITE="https://hashir.one"
EMAIL="hi@hashir.one"
REPO="https://github.com/hashir-one/portix-os"
EOF
cat > "$WORK/rootfs/usr/local/bin/portixos-status" <<'EOF'
#!/bin/sh
echo "=== PortixOS (SM-G570F / on5xelte) — by Muhammed Hashir M (hashir.one) ==="
if [ -r /etc/portixos-release ]; then
  _pname="$(awk -F= '/^PRETTY_NAME=/{ sub(/^[^=]*=/,""); gsub(/^"|"$/,""); gsub(/\\"/,"\""); print; exit }' /etc/portixos-release)"
  _ver="$(awk -F= '/^VERSION=/{ gsub(/"/, "", $2); print $2; exit }' /etc/portixos-release)"
  _code="$(awk -F= '/^CODENAME=/{ gsub(/"/, "", $2); print $2; exit }' /etc/portixos-release)"
  if [ -n "$_pname" ]; then
    echo "Release: $_pname"
  elif [ -n "$_code" ]; then
    echo "Version: $_ver \"$_code\""
  else
    echo "Version: $_ver"
  fi
fi
echo "Kernel : $(uname -r) ($(uname -m))"
echo "Uptime : $(uptime)"
echo "Memory :"
free -h
echo "Disk   :"
df -h /
if mountpoint -q /mnt/portix-data 2>/dev/null; then
  df -h /mnt/portix-data | tail -n 1
fi
[ -x /usr/local/bin/portixos-storage ] && /usr/local/bin/portixos-storage status | sed -n '/^State/p; /^Categories/,$p'
if [ -x /usr/local/bin/portixos-ota ]; then
  echo "OTA    : $(/usr/local/bin/portixos-ota status 2>/dev/null | tr '\n' ' ' | sed 's/  */ /g')"
fi
if [ -d /sys/class/power_supply/battery ]; then
  echo "Battery: $(cat /sys/class/power_supply/battery/capacity 2>/dev/null)% | $(cat /sys/class/power_supply/battery/status 2>/dev/null) | temp=$(cat /sys/class/power_supply/battery/temp 2>/dev/null) (0.1C)"
fi
echo "Network:"
ip -4 -brief addr show 2>/dev/null || ip -4 addr show | grep inet
echo "Services:"
for s in sshd nginx php-fpm84 php-fpm83 mariadb portix portix-panel-tunnel portix-apps-tunnel containerd-fuse-overlayfs containerd docker; do
  if [ -x "/etc/init.d/$s" ]; then
    st="$(rc-service "$s" status 2>/dev/null | awk -F: '{gsub(/^ +/,"",$2); print $2}' | head -n 1)"
    printf "  %-26s %s\n" "$s" "${st:-unknown}"
  fi
done
EOF
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-status"

# Adaptive Power & Thermal Controller (portixos-powerd)
cp -f "$SCRIPT_DIR/portixos-powerd.sh" "$WORK/rootfs/usr/local/bin/portixos-powerd"
chmod 0755 "$WORK/rootfs/usr/local/bin/portixos-powerd"
cp -f "$SCRIPT_DIR/portixos-powerd.initd" "$WORK/rootfs/etc/init.d/portixos-powerd"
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
    [ -w /sys/class/android_usb/android0/f_rndis/ethaddr ] && echo 02:50:4f:52:54:02 > /sys/class/android_usb/android0/f_rndis/ethaddr 2>/dev/null || true
    [ -w /sys/class/android_usb/android0/f_rndis/wceis ] && echo 1 > /sys/class/android_usb/android0/f_rndis/wceis 2>/dev/null || true
    [ -w /sys/class/android_usb/android0/f_rndis/vendorID ] && echo 04e8 > /sys/class/android_usb/android0/f_rndis/vendorID 2>/dev/null || true
    echo 04e8 > /sys/class/android_usb/android0/idVendor 2>/dev/null || true
    echo 6863 > /sys/class/android_usb/android0/idProduct 2>/dev/null || true
    echo rndis > /sys/class/android_usb/android0/functions 2>/dev/null || true
    echo 1 > /sys/class/android_usb/android0/enable 2>/dev/null || true
    sleep 1
  fi
  if ip link show usb0 >/dev/null 2>&1; then
    ip link set dev usb0 address 02:50:4f:52:54:01 2>/dev/null || true
    ip addr add 172.16.42.1/24 dev usb0 2>/dev/null || true
    ip link set usb0 up 2>/dev/null || true
    cat > /etc/udhcpd.conf <<'DCFG'
start 172.16.42.2
end 172.16.42.250
max_leases 249
interface usb0
opt subnet 255.255.255.0
opt lease 3600
DCFG
    udhcpd -a 0 /etc/udhcpd.conf 2>/dev/null || true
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
