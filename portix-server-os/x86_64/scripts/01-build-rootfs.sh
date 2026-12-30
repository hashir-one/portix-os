#!/usr/bin/env bash
# Builds Debian 12 (bookworm) minimal x86_64 rootfs for PortixOS Server
# Exact Ubuntu-family stack (systemd + glibc + apt + NetworkManager + nftables) with zero Snap bloat.
# Target baseline: x86-64-v1 (runs on Toshiba Satellite A505 Core 2 Duo + modern UEFI servers).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRV_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT="$SRV_ROOT/out"
VERSION="${VERSION:-1.0.0-alpha.7}"
CODENAME="${CODENAME:-Kestrel}"
WORK="$(mktemp -d /tmp/portix-server-build.XXXXXX)"
CACHE_DIR="${PORTIX_CACHE_DIR:-/var/cache/portix-server-build}"
RF="$WORK/rootfs"
CLOUDFLARED_VER="2026.12.2"
CLOUDFLARED_URL="https://github.com/cloudflare/cloudflared/releases/download/${CLOUDFLARED_VER}/cloudflared-linux-amd64"
CLOUDFLARED_SHA256="758796d8fdea3c095a6899865e50a7a80b99d12d63a6e0e881ac14dcb1da51c2"

[ -f "$OUT/portixosd" ] || { echo "ERROR: missing $OUT/portixosd (cross-compile linux/amd64 GOAMD64=v1 first)" >&2; exit 1; }

mkdir -p "$OUT" "$CACHE_DIR" "$RF"

cleanup_all() {
    umount -lf "$RF/sys" "$RF/proc" "$RF/dev/pts" "$RF/dev" 2>/dev/null || true
    rm -rf "$WORK"
}
trap cleanup_all EXIT

echo "[1/6] Bootstrapping Debian 12 (bookworm) minbase amd64..."
debootstrap --variant=minbase --arch=amd64 --components=main,contrib,non-free,non-free-firmware \
    bookworm "$RF" http://deb.debian.org/debian

cat > "$RF/etc/apt/sources.list" <<'EOF'
deb http://deb.debian.org/debian bookworm main contrib non-free non-free-firmware
deb http://deb.debian.org/debian bookworm-updates main contrib non-free non-free-firmware
deb http://security.debian.org/debian-security bookworm-security main contrib non-free non-free-firmware
deb http://deb.debian.org/debian bookworm-backports main contrib non-free non-free-firmware
EOF

cat > "$RF/etc/apt/apt.conf.d/99portix" <<'EOF'
APT::Install-Recommends "false";
APT::Install-Suggests "false";
Acquire::Retries "3";
EOF

cp -f /etc/resolv.conf "$RF/etc/resolv.conf"
mount --bind /dev "$RF/dev"
mount --bind /dev/pts "$RF/dev/pts"
mount -t proc proc "$RF/proc"
mount -t sysfs sysfs "$RF/sys"

echo "[2/6] Installing curated Debian 12 Server, NetOS & Xorg kiosk packages..."
export DEBIAN_FRONTEND=noninteractive
chroot "$RF" apt-get update -qq

# Prevent services from attempting to start inside chroot
cat > "$RF/usr/sbin/policy-rc.d" <<'EOF'
#!/bin/sh
exit 101
EOF
chmod 0755 "$RF/usr/sbin/policy-rc.d"

PKGS="$(grep -vE '^\s*(#|$)' "$SRV_ROOT/configs/packages-debian.list" | tr '\n' ' ')"
# Fail hard if any package in the curated manifest cannot be installed.
# shellcheck disable=SC2086
chroot "$RF" env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends $PKGS

# Locale & default keymap setup (UTF-8)
sed -i 's/^# *en_US.UTF-8/en_US.UTF-8/' "$RF/etc/locale.gen"
chroot "$RF" locale-gen
echo 'LANG=en_US.UTF-8' > "$RF/etc/default/locale"

# Install hardware modprobe rules BEFORE initramfs generation so rtl8192se options bake into initrd.
mkdir -p "$RF/etc/modprobe.d"
cp -f "$SRV_ROOT/configs/rtl8192se.conf" "$RF/etc/modprobe.d/rtl8192se.conf"

echo "[3/6] Verifying critical hardware firmware, kernel modules, GRUB & binaries..."
test -f "$RF/lib/firmware/rtlwifi/rtl8192sefw.bin" || {
    echo "ERROR: missing /lib/firmware/rtlwifi/rtl8192sefw.bin (required for Toshiba A505-S6980!)" >&2
    exit 1
}
KVER="$(ls "$RF/lib/modules" | sort -V | tail -n1)"
[ -n "$KVER" ] || { echo "ERROR: no kernel installed under /lib/modules" >&2; exit 1; }
for mod in rtl8192se ifb sch_htb sch_fq_codel act_mirred squashfs overlay loop; do
    if find "$RF/lib/modules/$KVER" -name "${mod}.ko*" 2>/dev/null | grep -q .; then
        continue
    fi
    if [ -f "$RF/lib/modules/$KVER/modules.builtin" ] && grep -qE "/${mod}\.ko$" "$RF/lib/modules/$KVER/modules.builtin"; then
        echo "[builtin] $KVER includes $mod"
        continue
    fi
    echo "ERROR: kernel module missing for $KVER: $mod" >&2
    exit 1
done
for bin in nft tc nmcli dnsmasq conntrack hostapd rfkill Xorg openbox python3 plymouth parted resize2fs mkfs.vfat mkfs.ext4 grub-install unsquashfs startx nginx dockerd sshd; do
    chroot "$RF" /bin/sh -c "command -v $bin >/dev/null 2>&1" || {
        echo "ERROR: required binary missing inside rootfs: $bin" >&2
        exit 1
    }
done
chroot "$RF" python3 -c "import gi; gi.require_version('Gtk', '3.0'); from gi.repository import Gtk, Gdk, GLib; import cairo" || {
    echo "ERROR: GTK3/Cairo Python bindings missing inside rootfs" >&2
    exit 1
}
for dir in /usr/lib/grub/i386-pc /usr/lib/grub/x86_64-efi; do
    [ -d "$RF$dir" ] || { echo "ERROR: required GRUB directory missing: $dir" >&2; exit 1; }
done
[ -f "$RF/usr/lib/xorg/Xorg.wrap" ] || { echo "ERROR: xserver-xorg-legacy Xorg.wrap missing (required for Safe VGA / nomodeset!)" >&2; exit 1; }
echo "[OK] Verified kernel modules ($KVER), GRUB BIOS/UEFI dirs, Xorg.wrap & all required binaries."

# Install custom Swiss Precision Graphite Plymouth boot/shutdown animation theme BEFORE building initramfs!
mkdir -p "$RF/usr/share/plymouth/themes/portix-server" "$RF/etc/initramfs-tools/conf.d" "$RF/etc/plymouth"
cp -rf "$SRV_ROOT/plymouth/portix-server/." "$RF/usr/share/plymouth/themes/portix-server/"
echo "FRAMEBUFFER=y" > "$RF/etc/initramfs-tools/conf.d/splash"
cat > "$RF/etc/plymouth/plymouthd.conf" <<'EOF'
[Daemon]
Theme=portix-server
ShowDelay=0
DeviceTimeout=8
EOF
chroot "$RF" update-alternatives --install \
    /usr/share/plymouth/themes/default.plymouth default.plymouth \
    /usr/share/plymouth/themes/portix-server/portix-server.plymouth 200
chroot "$RF" update-alternatives --set default.plymouth \
    /usr/share/plymouth/themes/portix-server/portix-server.plymouth
if chroot "$RF" /bin/sh -c 'command -v plymouth-set-default-theme >/dev/null 2>&1'; then
    chroot "$RF" plymouth-set-default-theme portix-server
fi

# Ensure initramfs includes SATA/SCSI/VMware/USB/NVMe/DRM KMS drivers for zero-flash Plymouth splash
for mod in ahci libahci sd_mod sr_mod mptspi mptsas vmw_pvscsi nvme usb_storage uas ext4 vfat isofs squashfs overlay loop drm i915 vmwgfx virtio_gpu bochs; do
    grep -qx "$mod" "$RF/etc/initramfs-tools/modules" 2>/dev/null || echo "$mod" >> "$RF/etc/initramfs-tools/modules"
done
chroot "$RF" update-initramfs -c -k "$KVER" || chroot "$RF" update-initramfs -u -k "$KVER"
chroot "$RF" lsinitramfs "/boot/initrd.img-$KVER" | grep -q 'portix-server\.plymouth' || {
    echo "ERROR: Plymouth theme portix-server missing inside initrd.img-$KVER!" >&2
    exit 1
}
echo "[OK] Verified Plymouth portix-server theme packed inside initrd.img-$KVER."

echo "[4/6] Installing PortixOS Server daemon (portixosd), pinned cloudflared & system scripts..."
install -m 0755 "$OUT/portixosd" "$RF/usr/local/bin/portixosd"
CF_CACHE="$CACHE_DIR/cloudflared-linux-amd64-${CLOUDFLARED_VER}"
if [ ! -f "$CF_CACHE" ]; then
    curl -fsSL -o "${CF_CACHE}.tmp" "$CLOUDFLARED_URL"
    mv -f "${CF_CACHE}.tmp" "$CF_CACHE"
fi
echo "${CLOUDFLARED_SHA256}  ${CF_CACHE}" | sha256sum -c -
install -m 0755 "$CF_CACHE" "$RF/usr/local/bin/cloudflared"

install -m 0755 "$SCRIPT_DIR/portix-early.sh" "$RF/usr/local/bin/portix-early"
install -m 0755 "$SCRIPT_DIR/portix-kiosk.sh" "$RF/usr/local/bin/portix-kiosk"
install -m 0755 "$SCRIPT_DIR/portix-lid.sh" "$RF/usr/local/bin/portix-lid"
install -m 0755 "$SCRIPT_DIR/portix-install.sh" "$RF/usr/local/bin/portix-install"
install -m 0755 "$SCRIPT_DIR/portix-boot-step.sh" "$RF/usr/local/bin/portix-boot-step"
install -m 0755 "$SCRIPT_DIR/portix-tunnel-run.sh" "$RF/usr/local/bin/portix-tunnel-run"
install -m 0755 "$SRV_ROOT/console/portix_console.py" "$RF/usr/local/bin/portix-console"

mkdir -p "$RF/etc/acpi/events" "$RF/etc/portix" "$RF/var/lib/portix-server" \
         "$RF/var/log/portix" "$RF/var/www" "$RF/etc/nginx/sites-enabled" "$RF/etc/docker" \
         "$RF/etc/dnsmasq.d" "$RF/etc/sysctl.d" "$RF/etc/systemd/journald.conf.d" \
         "$RF/etc/greetd" "$RF/etc/X11/xorg.conf.d" "$RF/etc/xdg/openbox" \
         "$RF/etc/systemd/system/docker.service.d" "$RF/etc/systemd/system/docker.socket.d" \
         "$RF/etc/NetworkManager/conf.d" "$RF/var/backups/portixos"
chmod 0755 "$RF/etc/portix"

cp -f "$SRV_ROOT/configs/acpid-portix-lid" "$RF/etc/acpi/events/portix-lid"

echo "[5/6] Configuring systemd services, NetworkManager, Docker, Nginx, MariaDB, ZRAM & branding..."
# Lock root password by default (no hardcoded default password exposed on LAN!).
# Users set a password in the Graphical Installer or portix-seed.env (which unlocks SSH password login).
chroot "$RF" passwd -l root
# Unprivileged kiosk user (Xorg session only; never root)
chroot "$RF" sh -c 'id -u portix-ui >/dev/null 2>&1 || useradd -m -s /bin/sh -G video,input,render,audio portix-ui'
# Unprivileged tunnel daemon user for cloudflared
chroot "$RF" sh -c 'id -u portix-cf >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin portix-cf'

# SSH secure defaults (unlocked automatically when user sets a root password via Installer or seed)
mkdir -p "$RF/etc/ssh/sshd_config.d"
cat > "$RF/etc/ssh/sshd_config.d/99-portix.conf" <<'EOF'
PermitRootLogin prohibit-password
PasswordAuthentication no
EOF

# Identity & defaults
echo "portix-server" > "$RF/etc/hostname"
cat > "$RF/etc/hosts" <<'EOF'
127.0.0.1   localhost portix-server portix.local
::1         localhost portix-server
EOF
echo "server" > "$RF/etc/portix/lid-policy"
echo "75" > "$RF/etc/portix/screen-brightness"
echo "balanced" > "$RF/etc/portix/power-mode"

# Kernel modules for NetOS shaping & Core 2 Duo thermal sensors (acpi-cpufreq autoloads when needed)
cat > "$RF/etc/modules-load.d/portix-server.conf" <<'EOF'
ifb
sch_htb
sch_fq_codel
act_mirred
sch_ingress
8021q
coretemp
EOF

# Sysctl tuning (IP forwarding for GW modes, conntrack byte accounting, QUIC UDP buffers)
cat > "$RF/etc/sysctl.d/99-portix-server.conf" <<'EOF'
net.ipv4.ip_forward = 1
net.netfilter.nf_conntrack_acct = 1
net.ipv4.ping_group_range = 0 65535
net.core.rmem_max = 7500000
net.core.rmem_default = 262144
net.core.wmem_max = 7500000
net.core.default_qdisc = fq_codel
EOF

# Journald cap so logs never fill small USB sticks
cat > "$RF/etc/systemd/journald.conf.d/99-portix.conf" <<'EOF'
[Journal]
SystemMaxUse=64M
RuntimeMaxUse=32M
EOF

# ZRAM swap (50% RAM, lz4, high priority)
cat > "$RF/etc/default/zramswap" <<'EOF'
ALGO=lz4
PERCENT=50
PRIORITY=100
EOF

# NetworkManager owns all physical Wi-Fi/Ethernet interfaces (native multi-Wi-Fi priority failover!)
cat > "$RF/etc/NetworkManager/conf.d/99-portix.conf" <<'EOF'
[main]
plugins=keyfile
dns=default

[device]
wifi.scan-rand-mac-address=no

[connection]
wifi.powersave=2
EOF

# Docker CE / docker.io with native overlay2 (isolated from table inet portix_netos!)
cat > "$RF/etc/docker/daemon.json" <<'EOF'
{
  "storage-driver": "overlay2",
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "3" }
}
EOF

# Nginx sites-enabled (keep default disabled so Portix vhosts own port 80)
rm -f "$RF/etc/nginx/sites-enabled/default"

# MariaDB tuned for 4 GB RAM
mkdir -p "$RF/etc/mysql/mariadb.conf.d"
cat > "$RF/etc/mysql/mariadb.conf.d/99-portix.cnf" <<'EOF'
[mysqld]
bind-address = 127.0.0.1
innodb_buffer_pool_size = 256M
max_connections = 80
EOF

# Chrony RTC sync
if [ -f "$RF/etc/chrony/chrony.conf" ] && ! grep -q '^rtcsync' "$RF/etc/chrony/chrony.conf"; then
    echo "rtcsync" >> "$RF/etc/chrony/chrony.conf"
fi

# fail2ban SSH jail using systemd journal backend
mkdir -p "$RF/etc/fail2ban/jail.d"
cat > "$RF/etc/fail2ban/jail.d/portix.local" <<'EOF'
[DEFAULT]
bantime  = 1h
findtime = 10m
maxretry = 5
ignoreip = 127.0.0.1/8 ::1

[sshd]
enabled = true
backend = systemd
EOF

# Rootless Xorg wrapper config for Safe VGA (nomodeset fbdev/vesa) + SWcursor for Debian 12 modesetting
cat > "$RF/etc/X11/Xwrapper.config" <<'EOF'
allowed_users=anybody
needs_root_rights=yes
EOF

cat > "$RF/etc/X11/xorg.conf.d/10-portix-cursor.conf" <<'EOF'
Section "Device"
    Identifier "PortixGPU"
    Option "SWcursor" "true"
EndSection
EOF

cat > "$RF/etc/X11/xorg.conf.d/20-portix-touchpad.conf" <<'EOF'
Section "InputClass"
    Identifier "PortixTouchpad"
    MatchIsTouchpad "on"
    Driver "libinput"
    Option "Tapping" "on"
    Option "ScrollMethod" "twofinger"
    Option "MiddleEmulation" "on"
EndSection
EOF

mkdir -p "$RF/usr/share/icons/default"
cat > "$RF/usr/share/icons/default/index.theme" <<'EOF'
[Icon Theme]
Inherits=DMZ-White
EOF

# Borderless locked fullscreen appliance window config for openbox (no shortcut/menu escape)
cat > "$RF/etc/xdg/openbox/rc.xml" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<openbox_config xmlns="http://openbox.org/3.4/rc">
  <keyboard/>
  <mouse>
    <context name="Desktop"/>
  </mouse>
  <applications>
    <application class="*">
      <decor>no</decor>
      <maximized>yes</maximized>
      <fullscreen>yes</fullscreen>
    </application>
  </applications>
</openbox_config>
EOF

# Cap systemd shutdown/stop timeouts globally so Power Off & Reboot never hang for 90s
mkdir -p "$RF/etc/systemd/system.conf.d"
cat > "$RF/etc/systemd/system.conf.d/99-portix-shutdown.conf" <<'EOF'
[Manager]
DefaultTimeoutStartSec=30s
DefaultTimeoutStopSec=10s
DefaultTimeoutAbortSec=10s
DefaultDeviceTimeoutSec=10s
EOF

# Skip dockerd + docker.socket cleanly on Live Installer & Try Live ISO (overlay2 cannot sit on overlay root).
cat > "$RF/etc/systemd/system/docker.service.d/99-portix-live.conf" <<'EOF'
[Unit]
ConditionPathExists=!/etc/portix/.live-iso
ConditionPathExists=!/etc/portix/.try-live
EOF
cp -f "$RF/etc/systemd/system/docker.service.d/99-portix-live.conf" "$RF/etc/systemd/system/docker.socket.d/99-portix-live.conf"

# Wait for Plymouth to completely release DRM before greetd launches Xorg (zero contention / flicker)
mkdir -p "$RF/etc/systemd/system/greetd.service.d"
cat > "$RF/etc/systemd/system/greetd.service.d/99-portix-plymouth.conf" <<'EOF'
[Unit]
After=systemd-user-sessions.service plymouth-quit-wait.service portix-early.service
Wants=plymouth-quit-wait.service

[Service]
TimeoutStopSec=5s
KillMode=control-group
EOF

# greetd autologin straight into our Xorg + openbox + native GTK3 portix-console wrapper
cat > "$RF/etc/greetd/config.toml" <<'EOF'
[terminal]
vt = 1

[default_session]
command = "/usr/local/bin/portix-kiosk"
user = "portix-ui"
EOF

# systemd units
cat > "$RF/etc/systemd/system/portix-early.service" <<'EOF'
[Unit]
Description=PortixOS Server first-boot seed, P2 auto-resize & kiosk token
DefaultDependencies=no
Conflicts=shutdown.target
After=local-fs.target systemd-udev-settle.service
Before=network-pre.target NetworkManager.service portixosd.service greetd.service shutdown.target

[Service]
Type=oneshot
ExecStart=/usr/local/bin/portix-early
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
EOF

# Seed starter offline DNS adblock hosts file (one-click update in UI pulls full StevenBlack list)
cat > "$RF/etc/portix/dns-blocklist.hosts" <<EOF
# PortixOS Server ${VERSION} "${CODENAME}" starter ad/tracker blocklist
0.0.0.0 doubleclick.net
0.0.0.0 pagead2.googlesyndication.com
0.0.0.0 adservice.google.com
0.0.0.0 ads.yahoo.com
0.0.0.0 ads.linkedin.com
0.0.0.0 analytics.tiktok.com
0.0.0.0 graph.facebook.com
0.0.0.0 pixel.facebook.com
0.0.0.0 telemetry.microsoft.com
0.0.0.0 vortex.data.microsoft.com
EOF
chmod 0644 "$RF/etc/portix/dns-blocklist.hosts"

cat > "$RF/etc/systemd/system/portixosd.service" <<EOF
[Unit]
Description=PortixOS Server Unified Daemon (Hosting + Firewall + Guest AP)
After=network.target portix-early.service NetworkManager.service
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/portixosd --listen :8443 --guest-listen :8088 --db /var/lib/portix-server/portix.db --kiosk-token-file /run/portixos-kiosk.token
ExecStartPost=-/usr/local/bin/portix-boot-step firewall
Restart=always
RestartSec=2
TimeoutStopSec=6s
KillMode=mixed
LimitNOFILE=65536
Environment=PORTIX_DATA_DIR=/etc/portix
Environment=PORTIX_VERSION=${VERSION}

[Install]
WantedBy=multi-user.target
EOF

# Step 6 (console -> 100%) runs as root so plymouthd IPC is never rejected by non-root portix-ui
cat > "$RF/etc/systemd/system/portix-boot-console.service" <<'EOF'
[Unit]
Description=PortixOS Server Plymouth Step 6 (console health ready)
Conflicts=shutdown.target
After=portixosd.service
Before=shutdown.target
Wants=portixosd.service

[Service]
Type=oneshot
ExecStart=/bin/sh -c 'i=0; while [ "$i" -lt 60 ]; do curl -fsS -m 1 http://127.0.0.1:8443/api/health >/dev/null 2>&1 && break; sleep 0.4; i=$((i+1)); done; /usr/local/bin/portix-boot-step console'
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
EOF

# Shutdown/reboot Plymouth message runs ONLY on real system shutdown, never on daemon restart
cat > "$RF/etc/systemd/system/portix-shutdown-msg.service" <<'EOF'
[Unit]
Description=PortixOS Server shutdown Plymouth message
DefaultDependencies=no
IgnoreOnIsolate=yes
Before=shutdown.target reboot.target halt.target

[Service]
Type=oneshot
TimeoutStartSec=3s
ExecStart=/usr/local/bin/portix-boot-step --shutdown "Stopping services & syncing disks..."

[Install]
WantedBy=halt.target reboot.target shutdown.target
EOF

# tmpfiles.d rule guarantees /run/portix-boot-steps directory exists with tight permissions
mkdir -p "$RF/usr/lib/tmpfiles.d"
cat > "$RF/usr/lib/tmpfiles.d/portix-boot-steps.conf" <<'EOF'
d /run/portix-boot-steps 0755 root root -
EOF

# Keep FAT32 /boot/vmlinuz and /boot/initrd.img synced atomically to the highest installed kernel!
mkdir -p "$RF/etc/kernel/postinst.d" "$RF/etc/initramfs/post-update.d"
cat > "$RF/etc/kernel/postinst.d/zz-portix-boot-sync" <<'EOF'
#!/bin/sh
set -eu
latest="$(ls /boot/vmlinuz-* 2>/dev/null | sed 's|^/boot/vmlinuz-||' | sort -V | tail -n1 || true)"
[ -n "$latest" ] || exit 0
if [ -f "/boot/vmlinuz-${latest}" ]; then
    cp -f "/boot/vmlinuz-${latest}" /boot/vmlinuz.tmp
    mv -f /boot/vmlinuz.tmp /boot/vmlinuz
fi
if [ -f "/boot/initrd.img-${latest}" ]; then
    cp -f "/boot/initrd.img-${latest}" /boot/initrd.img.tmp
    mv -f /boot/initrd.img.tmp /boot/initrd.img
fi
sync
exit 0
EOF
chmod 0755 "$RF/etc/kernel/postinst.d/zz-portix-boot-sync"
cp -f "$RF/etc/kernel/postinst.d/zz-portix-boot-sync" "$RF/etc/initramfs/post-update.d/zz-portix-boot-sync"

# Real systemd milestone drop-ins for Concept G boot progress (zero fake timer!)
mkdir -p "$RF/etc/systemd/system/NetworkManager.service.d" "$RF/etc/systemd/system/nginx.service.d"
cat > "$RF/etc/systemd/system/NetworkManager.service.d/99-portix-bootstep.conf" <<'EOF'
[Service]
ExecStartPost=-/usr/local/bin/portix-boot-step network
EOF
cat > "$RF/etc/systemd/system/nginx.service.d/99-portix-bootstep.conf" <<'EOF'
[Service]
ExecStartPost=-/usr/local/bin/portix-boot-step stack
EOF

# Fail hard if any required unit fails to enable
chroot "$RF" systemctl enable \
    portix-early.service portixosd.service portix-boot-console.service portix-shutdown-msg.service greetd.service \
    NetworkManager.service ssh.service avahi-daemon.service chrony.service \
    acpid.service fail2ban.service zramswap.service cron.service \
    docker.service nginx.service mariadb.service

# Disable systemd-logind automatic lid suspend so acpid + portix-lid owns server/ignore/suspend policy
mkdir -p "$RF/etc/systemd/logind.conf.d"
cat > "$RF/etc/systemd/logind.conf.d/99-portix-lid.conf" <<'EOF'
[Login]
HandleLidSwitch=ignore
HandleLidSwitchExternalPower=ignore
HandleLidSwitchDocked=ignore
EOF

# Disable standalone dnsmasq/hostapd (managed by portixosd) and getty@tty1 (prevents race with greetd on vt1)
chroot "$RF" systemctl disable dnsmasq.service 2>/dev/null || true
chroot "$RF" systemctl disable hostapd.service 2>/dev/null || true
chroot "$RF" systemctl disable getty@tty1.service 2>/dev/null || true
chroot "$RF" systemctl set-default graphical.target

# Branding (preserve VERSION_CODENAME=bookworm for apt/Debian compatibility!)
cat > "$RF/etc/motd" <<'EOF'
  ____            _   _       ___  ____     ____
 |  _ \ ___  _ __| |_(_)_  __/ _ \/ ___|   / ___|  ___ _ ____   _____ _ __
 | |_) / _ \| '__| __| \ \/ / | | \___ \   \___ \ / _ \ '__\ \ / / _ \ '__|
 |  __/ (_) | |  | |_| |>  <| |_| |___) |   ___) |  __/ |   \ V /  __/ |
 |_|   \___/|_|   \__|_/_/\_\\___/|____/   |____/ \___|_|    \_/ \___|_|

 PortixOS Server (x86_64) — All-in-One Server, Firewall & Bandwidth Controller
 Built by Muhammed Hashir M (https://hashir.one) | http://portix.local:8443

EOF
cat > "$RF/etc/os-release" <<EOF
PRETTY_NAME="PortixOS Server ${VERSION} (${CODENAME})"
NAME="PortixOS Server"
VERSION_ID="${VERSION}"
VERSION="${VERSION} (${CODENAME})"
VERSION_CODENAME=bookworm
PORTIX_CODENAME=$(echo "${CODENAME}" | tr '[:upper:]' '[:lower:]')
ID=portixos
ID_LIKE=debian
HOME_URL="https://hashir.one"
SUPPORT_URL="https://github.com/hashir-one/portix-os"
BUG_REPORT_URL="https://github.com/hashir-one/portix-os/issues"
EOF
cat > "$RF/etc/portixos-release" <<EOF
NAME="PortixOS Server"
VARIANT="server-x86_64"
BASE="Debian 12 (bookworm)"
CODENAME="${CODENAME}"
VERSION="${VERSION}"
AUTHOR="Muhammed Hashir M (Hashir)"
WEBSITE="https://hashir.one"
REPO="https://github.com/hashir-one/portix-os"
EOF

# Restore policy-rc.d & clean APT caches
rm -f "$RF/usr/sbin/policy-rc.d"
chroot "$RF" apt-get clean
rm -rf "$RF/var/lib/apt/lists/"* "$RF/tmp/"* "$RF/var/cache/apt/archives/"*.deb

# Reset build-host DNS resolver & machine-id so every flashed system starts clean & unique
rm -f "$RF/etc/resolv.conf"
printf '# Managed by PortixOS NetworkManager\n' > "$RF/etc/resolv.conf"
: > "$RF/etc/machine-id"
rm -f "$RF/var/lib/dbus/machine-id"
ln -sf /etc/machine-id "$RF/var/lib/dbus/machine-id"

# Remove build-time SSH host keys so every flashed device generates unique keys on first boot
rm -f "$RF"/etc/ssh/ssh_host_*

# Leak audit
for forbidden in "var/lib/portix-server/portix.db" "root/.ssh/authorized_keys" "etc/ssh/ssh_host_ed25519_key"; do
    if [ -e "$RF/$forbidden" ]; then
        echo "LEAK AUDIT FAILED: $forbidden" >&2
        exit 1
    fi
done
if grep -q '127\.0\.0\.53' "$RF/etc/resolv.conf" 2>/dev/null; then
    echo "LEAK AUDIT FAILED: build-host 127.0.0.53 leaked into /etc/resolv.conf" >&2
    exit 1
fi
if [ -s "$RF/etc/machine-id" ]; then
    echo "LEAK AUDIT FAILED: /etc/machine-id is non-empty" >&2
    exit 1
fi

umount -lf "$RF/sys" "$RF/proc" "$RF/dev/pts" "$RF/dev" 2>/dev/null || true

echo "[6/6] Copying kernel/initrd & packing squashfs + tar.gz (with xattrs/capabilities)..."
cp -f "$RF/boot/vmlinuz-$KVER" "$OUT/vmlinuz"
cp -f "$RF/boot/initrd.img-$KVER" "$OUT/initrd.img"
rm -f "$OUT/filesystem.squashfs" "$OUT/portix-server-rootfs.tar.gz"
mksquashfs "$RF" "$OUT/filesystem.squashfs" -comp xz -b 1M -noappend >/dev/null
tar --xattrs --xattrs-include='*' --numeric-owner -C "$RF" -czf "$OUT/portix-server-rootfs.tar.gz" .

ls -lh "$OUT/vmlinuz" "$OUT/initrd.img" "$OUT/filesystem.squashfs" "$OUT/portix-server-rootfs.tar.gz"
echo "[OK] PortixOS Server Debian 12 rootfs built cleanly!"
