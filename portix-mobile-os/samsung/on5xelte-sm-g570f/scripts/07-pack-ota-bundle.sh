#!/usr/bin/env bash
# Builds a signed, leak-audited PortixOS in-place OTA update bundle:
#   out/release/portix-os-ota-${VERSION}-on5xelte.tar.gz
#   out/release/ota-manifest.json
#   out/release/ota-manifest.json.sig   (if PORTIX_OTA_PRIVKEY is provided)
#
# Never touches user data, configs, DBs, SSH keys, Wi-Fi, /var/www, or BOOT/RECOVERY.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
VERSION="${VERSION:-v1.1.13}"
EDITION="${EDITION:-Mobile}"
SERIES="${SERIES:-1.1}"
CODENAME="${OTA_CODENAME:-Nova}"
REPO="${OTA_REPO:-hashir-one/portix-os}"
NOTES="${OTA_NOTES:-PortixOS Mobile 1.1 (Nova) v1.1.13: Fixes Boot to TWRP Recovery via direct Linux SYS_REBOOT(RESTART2, recovery) syscall (replacing BusyBox reboot which ignored the recovery arg); adds Traffic Ingress selection (Cloudflare Tunnel default vs Direct IPv6 CF-proxied with Tunnel fallback) on /sites Create & Config modals; adds automated go/ast mutex-deadlock guard plus 45s UI heartbeat watchdog with SIGQUIT stack capture; adds power-button replacement controls (Hold Back 1.2s sleep/wake toggle + 1-tap Sleep Screen button + cold Power Off warning); fixes WordPress/Docker-to-MariaDB connectivity (firewalled IPv4 bind-address=0.0.0.0, host.docker.internal:host-gateway, and 172.17.% Docker host preset).}"
OUT="$MODEL_ROOT/out"
REL_DIR="$OUT/release"
STAGE="/tmp/portix-ota-stage.$$"
BUNDLE_NAME="portix-os-ota-${VERSION}-on5xelte.tar.gz"
BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

mkdir -p "$REL_DIR"
rm -rf "$STAGE"
mkdir -p \
  "$STAGE/usr/local/bin" \
  "$STAGE/etc/init.d" \
  "$STAGE/etc/local.d" \
  "$STAGE/etc/udhcpc/post-bound" \
  "$STAGE/etc/udhcpc/post-renew" \
  "$STAGE/etc/periodic/daily" \
  "$STAGE/etc/periodic/15min"

echo "[1/4] Staging allowlisted PortixOS ${VERSION} runtime files..."
install -m 0755 "$SCRIPT_DIR/portixos-storage.sh" "$STAGE/usr/local/bin/portixos-storage"
install -m 0755 "$SCRIPT_DIR/portixos-ota.sh" "$STAGE/usr/local/bin/portixos-ota"
install -m 0755 "$SCRIPT_DIR/portixos-backup.sh" "$STAGE/usr/local/bin/portixos-backup"
install -m 0755 "$SCRIPT_DIR/portixos-shutdown.sh" "$STAGE/usr/local/bin/portixos-shutdown"
install -m 0755 "$SCRIPT_DIR/portixos-powerd.sh" "$STAGE/usr/local/bin/portixos-powerd"
[ -f "$SCRIPT_DIR/portixos-firewall.sh" ] && install -m 0755 "$SCRIPT_DIR/portixos-firewall.sh" "$STAGE/usr/local/bin/portixos-firewall"
install -m 0755 "$SCRIPT_DIR/portixos-stack.sh" "$STAGE/usr/local/bin/portixos-stack"
install -m 0755 "$SCRIPT_DIR/portixos-tunnel-run.sh" "$STAGE/usr/local/bin/portixos-tunnel-run"

if [ -f "$OUT/portixos-ui" ]; then
  install -m 0755 "$OUT/portixos-ui" "$STAGE/usr/local/bin/portixos-ui"
else
  echo "ERROR: $OUT/portixos-ui missing. Build portixos-ui for linux/arm64 first." >&2
  exit 1
fi
if [ -f "$OUT/portix" ]; then
  install -m 0755 "$OUT/portix" "$STAGE/usr/local/bin/portix"
fi
if [ -f "$OUT/containerd-fuse-overlayfs-grpc" ]; then
  install -m 0755 "$OUT/containerd-fuse-overlayfs-grpc" "$STAGE/usr/local/bin/containerd-fuse-overlayfs-grpc"
fi
install -m 0755 "$SCRIPT_DIR/fuse-overlayfs-wrapper.sh" "$STAGE/usr/local/bin/fuse-overlayfs"

cat > "$STAGE/usr/local/bin/portixos-status" <<'EOF'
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
chmod 0755 "$STAGE/usr/local/bin/portixos-status"

install -m 0755 "$SCRIPT_DIR/portixos-early.initd" "$STAGE/etc/init.d/portixos-early"
install -m 0755 "$SCRIPT_DIR/portixos-shutdown.initd" "$STAGE/etc/init.d/portixos-shutdown"
install -m 0755 "$SCRIPT_DIR/portixos-powerd.initd" "$STAGE/etc/init.d/portixos-powerd"
install -m 0755 "$SCRIPT_DIR/containerd-fuse-overlayfs.initd" "$STAGE/etc/init.d/containerd-fuse-overlayfs"
install -m 0755 "$SCRIPT_DIR/00-portixos-init.start" "$STAGE/etc/local.d/00-portixos-init.start"
install -m 0755 "$SCRIPT_DIR/udhcpc-portix-dns.sh" "$STAGE/etc/udhcpc/post-bound/99-portixos-dns"
install -m 0755 "$SCRIPT_DIR/udhcpc-portix-dns.sh" "$STAGE/etc/udhcpc/post-renew/99-portixos-dns"

cat > "$STAGE/etc/periodic/daily/portixos-backup" <<'EOF'
#!/bin/sh
/usr/local/bin/portixos-backup
EOF
chmod 0755 "$STAGE/etc/periodic/daily/portixos-backup"

cat > "$STAGE/etc/periodic/daily/portixos-ota-check" <<'EOF'
#!/bin/sh
/usr/local/bin/portixos-ota check >/dev/null 2>&1 || true
EOF
chmod 0755 "$STAGE/etc/periodic/daily/portixos-ota-check"

cat > "$STAGE/etc/portixos-release" <<EOF
NAME="PortixOS"
EDITION="${EDITION}"
SERIES="${SERIES}"
CODENAME="${CODENAME}"
VERSION="${VERSION}"
PRETTY_NAME="PortixOS ${EDITION} ${SERIES} \\"${CODENAME}\\" (${VERSION})"
VARIANT="mobile-on5xelte"
CHANNEL="stable"
BUILD_DATE="${BUILD_DATE}"
AUTHOR="Muhammed Hashir M (Hashir)"
ROLE="Cloud, AI & Systems Engineer"
WEBSITE="https://hashir.one"
EMAIL="hi@hashir.one"
REPO="https://github.com/${REPO}"
EOF

# Idempotent post-install migration hook (never wipes user data or hides existing vfs containers!)
cat > "$STAGE/post-install.sh" <<'EOF'
#!/bin/sh
set -eu
mkdir -p /mnt/portix-data /var/cache/portixos-ota /var/lib/portixos-ota/rollback /var/lib/containerd /var/lib/containerd-fuse-overlayfs /var/log/portix

# Disable Android 3.18 lowmemorykiller live (stops premature kills of containerd-shim & compilers at 6-8MB page cache)
if [ -d /sys/module/lowmemorykiller/parameters ]; then
    echo 0 > /sys/module/lowmemorykiller/parameters/debug_level 2>/dev/null || true
    echo "0,0,0,0" > /sys/module/lowmemorykiller/parameters/minfree 2>/dev/null || true
    echo "1001,1001,1001,1001" > /sys/module/lowmemorykiller/parameters/adj 2>/dev/null || true
fi
for _p in $(pidof containerd containerd-fuse-overlayfs-grpc portix portixos-ui 2>/dev/null || true); do
    [ -w "/proc/$_p/oom_score_adj" ] && echo -500 > "/proc/$_p/oom_score_adj" 2>/dev/null || true
done

# Multi-core zram0 sysctl tuning (live + persistent; 1.5 GiB zram0 applies cleanly on next boot)
if [ -d /etc/sysctl.d ]; then
    touch /etc/sysctl.d/99-portix.conf
    grep -q '^vm.page-cluster' /etc/sysctl.d/99-portix.conf || printf 'vm.page-cluster = 0\n' >> /etc/sysctl.d/99-portix.conf
    grep -q '^vm.swappiness' /etc/sysctl.d/99-portix.conf || printf 'vm.swappiness = 100\n' >> /etc/sysctl.d/99-portix.conf
    sysctl -w vm.page-cluster=0 >/dev/null 2>&1 || true
    sysctl -w vm.swappiness=100 >/dev/null 2>&1 || true
fi

# Provision 2 GiB priority-10 overflow build swapfile (fast eMMC if >=4.5 GiB free, else SD data drive if >=4 GiB free)
_sf=""
if [ -f /var/swap/portix-build.swap ]; then
    _sf="/var/swap/portix-build.swap"
elif [ -f /mnt/portix-data/.portix-build.swap ] && mountpoint -q /mnt/portix-data 2>/dev/null; then
    _sf="/mnt/portix-data/.portix-build.swap"
else
    _root_free_kb="$(df -Pk / 2>/dev/null | awk 'NR==2 {print $(NF-2)}' || echo 0)"
    case "${_root_free_kb:-0}" in ''|*[!0-9]*) _root_free_kb=0 ;; esac
    if [ "$_root_free_kb" -ge 4718592 ]; then
        mkdir -p /var/swap
        _sf="/var/swap/portix-build.swap"
    elif mountpoint -q /mnt/portix-data 2>/dev/null; then
        _sd_free_kb="$(df -Pk /mnt/portix-data 2>/dev/null | awk 'NR==2 {print $(NF-2)}' || echo 0)"
        case "${_sd_free_kb:-0}" in ''|*[!0-9]*) _sd_free_kb=0 ;; esac
        if [ "$_sd_free_kb" -ge 4194304 ]; then
            _sf="/mnt/portix-data/.portix-build.swap"
        fi
    fi
    if [ -n "$_sf" ] && [ ! -f "$_sf" ]; then
        echo "[OTA] Creating 2 GiB overflow build swapfile at $_sf (priority 10, below zram0)..."
        if dd if=/dev/zero of="$_sf" bs=1M count=2048 conv=fsync >/dev/null 2>&1; then
            chmod 0600 "$_sf"
            mkswap "$_sf" >/dev/null 2>&1 || rm -f "$_sf"
        else
            rm -f "$_sf"
        fi
    fi
fi
if [ -n "$_sf" ] && [ -f "$_sf" ] && ! grep -q "$_sf" /proc/swaps 2>/dev/null; then
    swapon -p 10 "$_sf" 2>/dev/null || true
fi

# Ensure containerd-fuse-overlayfs proxy plugin & PATH wrapper are registered across all Docker daemons
for _svc in containerd-fuse-overlayfs containerd docker; do
    if [ -f "/etc/init.d/$_svc" ] && ! grep -q '^export PATH="/usr/local/bin:\${PATH}"' "/etc/init.d/$_svc"; then
        sed -i '/^export PATH=/d' "/etc/init.d/$_svc"
        sed -i '2i export PATH="/usr/local/bin:${PATH}"' "/etc/init.d/$_svc"
    fi
done
# Ensure PHP 8.2 legacy socket symlink exists for older nginx configs
if [ -f /etc/local.d/01-portixos-stack.start ] && ! grep -q 'php8.2-fpm.sock' /etc/local.d/01-portixos-stack.start; then
    printf '\n# Backwards-compat symlink for legacy PHP 8.2 nginx configs\n[ -S /var/run/php/php8.3-fpm.sock ] && ln -sf /var/run/php/php8.3-fpm.sock /var/run/php/php8.2-fpm.sock || true\n' >> /etc/local.d/01-portixos-stack.start
fi
[ -S /var/run/php/php8.3-fpm.sock ] && ln -sf /var/run/php/php8.3-fpm.sock /var/run/php/php8.2-fpm.sock || true
# Tune MariaDB config idempotently ([mariadbd] + performance_schema = OFF + Docker-reachable IPv4 bind protected by PORTIX_INPUT DROP)
if [ -f /etc/my.cnf.d/portixos.cnf ]; then
    sed -i 's/^\[mysqld\]/[mariadbd]/' /etc/my.cnf.d/portixos.cnf
    grep -q '^performance_schema' /etc/my.cnf.d/portixos.cnf || printf 'performance_schema = OFF\n' >> /etc/my.cnf.d/portixos.cnf
    if grep -qE '^bind-address[[:space:]]*=[[:space:]]*127\.0\.0\.1' /etc/my.cnf.d/portixos.cnf; then
        sed -i 's/^bind-address[[:space:]]*=[[:space:]]*127\.0\.0\.1/bind-address = 0.0.0.0/' /etc/my.cnf.d/portixos.cnf
        if command -v rc-service >/dev/null 2>&1 && rc-service mariadb status >/dev/null 2>&1; then
            rc-service mariadb restart >/dev/null 2>&1 || true
        fi
    fi
fi
if [ -x /usr/local/bin/containerd-fuse-overlayfs-grpc ] && [ -f /etc/containerd/config.toml ]; then
    if ! grep -q "proxy_plugins\.'fuse-overlayfs'" /etc/containerd/config.toml; then
        [ -f /etc/containerd/config.toml.orig ] || cp -a /etc/containerd/config.toml /etc/containerd/config.toml.orig
        cat >> /etc/containerd/config.toml <<'TOML'

[proxy_plugins]
  [proxy_plugins.'fuse-overlayfs']
    type = 'snapshot'
    address = '/run/containerd-fuse-overlayfs.sock'
TOML
    fi
    if [ -f /etc/init.d/containerd ] && ! grep -q "containerd-fuse-overlayfs" /etc/init.d/containerd; then
        sed -i 's/need sysfs cgroups/need sysfs cgroups containerd-fuse-overlayfs/' /etc/init.d/containerd
    fi
    if [ -f /etc/init.d/docker ] && ! grep -q "containerd" /etc/init.d/docker; then
        sed -i 's/need sysfs cgroups net/need sysfs cgroups net containerd/' /etc/init.d/docker
    fi
    if command -v rc-update >/dev/null 2>&1; then
        rc-update add containerd-fuse-overlayfs default >/dev/null 2>&1 || true
        rc-update add containerd default >/dev/null 2>&1 || true
    fi
    # Only auto-switch Docker vfs -> fuse-overlayfs when NO containers/images exist yet (never hides user data!)
    if [ -f /etc/docker/daemon.json ] && grep -q '"vfs"' /etc/docker/daemon.json; then
        _cnt="1"
        if command -v docker >/dev/null 2>&1; then
            _c="$(docker ps -aq 2>/dev/null | wc -l | tr -d ' \t\r\n' || echo 1)"
            _i="$(docker images -q 2>/dev/null | wc -l | tr -d ' \t\r\n' || echo 1)"
            [ "${_c:-1}" = "0" ] && [ "${_i:-1}" = "0" ] && _cnt="0"
        fi
        if [ "$_cnt" = "0" ] && command -v fuse-overlayfs >/dev/null 2>&1; then
            cp -a /etc/docker/daemon.json /etc/docker/daemon.json.vfs-bak
            cat > /etc/docker/daemon.json <<'JSON'
{
  "storage-driver": "fuse-overlayfs",
  "features": { "containerd-snapshotter": true },
  "containerd": "/run/containerd/containerd.sock",
  "iptables": true,
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "2" }
}
JSON
            rc-service docker stop >/dev/null 2>&1 || true
            rc-service containerd-fuse-overlayfs start >/dev/null 2>&1 || true
            rc-service containerd start >/dev/null 2>&1 || true
            rc-service docker start >/dev/null 2>&1 || true
        else
            echo "[OTA] INFO: Existing Docker images/containers kept on vfs; switch to fuse-overlayfs when ready."
        fi
    fi
fi

# Prune older cached OTA bundles (keep only current release to free internal eMMC space)
if [ -d /var/cache/portixos-ota ]; then
    for _old_b in /var/cache/portixos-ota/bundle-*.tar.gz; do
        [ -f "$_old_b" ] || continue
        case "$_old_b" in
            */bundle-v1.1.13.tar.gz) continue ;;
        esac
        rm -f "$_old_b" 2>/dev/null || true
    done
    rm -rf /var/cache/portixos-ota/stage.* /var/cache/portixos-ota/list.* /var/cache/portixos-ota/curl-err.* 2>/dev/null || true
fi

# Ensure default OTA config exists without overwriting user's channel choice
if [ ! -f /etc/portix/ota.conf ]; then
    cat > /etc/portix/ota.conf <<'CONF'
OTA_REPO=hashir-one/portix-os
OTA_CHANNEL=stable
OTA_AUTO_CHECK=1
OTA_REQUIRE_SIG=1
OTA_MANIFEST_URL=
CONF
fi
EOF
chmod 0755 "$STAGE/post-install.sh"

echo "[2/4] Running strict leak audit..."
for forbidden in \
  "etc/portix/panel.db" "etc/portix/storage.conf" "etc/portix/wpa_supplicant.conf" \
  "etc/portix/ipv6-origin.crt" "etc/portix/ipv6-origin.key" "etc/portix/cf-ips-v6.conf" \
  "etc/portix/ipv6-direct.enabled" \
  "efs/wifi/.mac.info" "root/.ssh/authorized_keys" "var/www" "var/lib/mysql"; do
  if [ -e "$STAGE/$forbidden" ]; then
    echo "LEAK AUDIT FAILED: $forbidden present in OTA stage!" >&2
    rm -rf "$STAGE"
    exit 1
  fi
done
if find "$STAGE" -name '*privkey*' -o -name '*.key' | grep -q .; then
  echo "LEAK AUDIT FAILED: private key material detected in OTA stage!" >&2
  rm -rf "$STAGE"
  exit 1
fi
echo "[OK] OTA leak audit passed."

echo "[3/4] Packing $BUNDLE_NAME & ota-manifest.json..."
if tar --help 2>/dev/null | grep -q -- '--numeric-owner'; then
  tar --numeric-owner --owner=0 --group=0 -C "$STAGE" -czf "$REL_DIR/$BUNDLE_NAME" .
else
  tar -C "$STAGE" -czf "$REL_DIR/$BUNDLE_NAME" .
fi
rm -rf "$STAGE"

SHA="$(sha256sum "$REL_DIR/$BUNDLE_NAME" | awk '{print $1}')"
SIZE="$(wc -c < "$REL_DIR/$BUNDLE_NAME" | tr -d ' ')"
DL_URL="https://github.com/${REPO}/releases/download/${VERSION}/${BUNDLE_NAME}"
NOTES_ESC="$(printf '%s' "$NOTES" | sed 's/\\/\\\\/g; s/"/\\"/g')"

CODENAME_ESC="$(printf '%s' "$CODENAME" | sed 's/\\/\\\\/g; s/"/\\"/g')"

cat > "$REL_DIR/ota-manifest.json" <<EOF
{
  "version": "${VERSION}",
  "codename": "${CODENAME_ESC}",
  "variant": "mobile-on5xelte",
  "channel": "stable",
  "built_at": "${BUILD_DATE}",
  "url": "${DL_URL}",
  "sha256": "${SHA}",
  "size_bytes": ${SIZE},
  "notes": "${NOTES_ESC}"
}
EOF

echo "[4/4] Signing manifest (if PORTIX_OTA_PRIVKEY set)..."
if [ -n "${PORTIX_OTA_PRIVKEY:-}" ] && [ -r "$PORTIX_OTA_PRIVKEY" ]; then
  openssl pkeyutl -sign -inkey "$PORTIX_OTA_PRIVKEY" -rawin \
    -in "$REL_DIR/ota-manifest.json" \
    -out "$REL_DIR/ota-manifest.json.sig"
  echo "[OK] Signed $REL_DIR/ota-manifest.json.sig (Ed25519)."
else
  echo "[WARN] PORTIX_OTA_PRIVKEY not set — ota-manifest.json left unsigned (sign before publishing!)."
fi

ls -lh "$REL_DIR/$BUNDLE_NAME" "$REL_DIR/ota-manifest.json"
echo "[OK] OTA bundle ready in $REL_DIR"
