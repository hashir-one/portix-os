#!/usr/bin/env bash
# Builds the Alpine Linux 3.25 ARM64 Docker VM bundle (vmlinuz-virt, initramfs-docker.cpio.gz,
# alpine-rootfs.sqfs, manifest.json) inside WSL Ubuntu and optionally smoke-tests it under QEMU.
set -euo pipefail

REPO_ROOT="${1:-/mnt/d/PROJECS/portix-android}"
OUT_DIR="$REPO_ROOT/dist/docker-vm"
WORK_DIR="/var/tmp/portix-docker-vm-build"
ALPINE_VER="${ALPINE_VER:-3.25}"
ALPINE_POINT="${ALPINE_POINT:-3.25.1}"
ISO_URL="https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/releases/aarch64/alpine-virt-${ALPINE_POINT}-aarch64.iso"
MINI_URL="https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/releases/aarch64/alpine-minirootfs-${ALPINE_POINT}-aarch64.tar.gz"
APK_STATIC_URL="https://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/main/aarch64/"

mkdir -p "$OUT_DIR" "$WORK_DIR/cache"

ISO_FILE="$WORK_DIR/cache/alpine-virt-${ALPINE_POINT}-aarch64.iso"
MINI_FILE="$WORK_DIR/cache/alpine-minirootfs-${ALPINE_POINT}-aarch64.tar.gz"

if [ ! -f "$ISO_FILE" ]; then
  echo "[vm-build] Downloading $ISO_URL..."
  curl -fL --retry 3 -o "$ISO_FILE" "$ISO_URL"
fi
if [ ! -f "$MINI_FILE" ]; then
  echo "[vm-build] Downloading $MINI_URL..."
  curl -fL --retry 3 -o "$MINI_FILE" "$MINI_URL"
fi

# 1. Extract vmlinuz-virt & modloop-virt from ISO
ISO_MNT="$WORK_DIR/iso_mnt"
MOD_DIR="$WORK_DIR/modules_unpacked"
rm -rf "$MOD_DIR" "$WORK_DIR/rootfs" "$WORK_DIR/initrd"
mkdir -p "$ISO_MNT" "$WORK_DIR/rootfs" "$WORK_DIR/initrd"

mount -o loop,ro "$ISO_FILE" "$ISO_MNT"
trap 'umount "$ISO_MNT" 2>/dev/null || true' EXIT

rm -f "$OUT_DIR/vmlinuz-virt"
cp -f "$ISO_MNT/boot/vmlinuz-virt" "$OUT_DIR/vmlinuz-virt"
chmod 0644 "$OUT_DIR/vmlinuz-virt"
cp -f "$ISO_MNT/boot/initramfs-virt" "$WORK_DIR/initramfs-virt.orig"
unsquashfs -q -d "$MOD_DIR" "$ISO_MNT/boot/modloop-virt"
umount "$ISO_MNT"
trap - EXIT

KVER="$(ls "$MOD_DIR/modules" | head -n 1)"
echo "[vm-build] Alpine kernel version: $KVER"

# 2. Extract Alpine minirootfs + install docker packages using qemu-aarch64(-static) + chroot
tar -xzf "$MINI_FILE" -C "$WORK_DIR/rootfs"
cp /etc/resolv.conf "$WORK_DIR/rootfs/etc/resolv.conf"
QEMU_USER_BIN="$(command -v qemu-aarch64-static || command -v qemu-aarch64 || true)"
if [ -z "$QEMU_USER_BIN" ]; then
  echo "[vm-build] Installing qemu-user-static / qemu-user..."
  apt-get update -qq
  apt-get install -y -qq qemu-user-static || apt-get install -y -qq qemu-user
  QEMU_USER_BIN="$(command -v qemu-aarch64-static || command -v qemu-aarch64)"
fi
echo "[vm-build] Using user-mode emulator: $QEMU_USER_BIN"
# If qemu-aarch64 is dynamic, fall back to binfmt_misc or copy it with interpreter check
if ldd "$QEMU_USER_BIN" >/dev/null 2>&1; then
  echo "[vm-build] Dynamic qemu-aarch64 detected; relying on kernel binfmt_misc"
  CHROOT_EMU=""
else
  cp "$QEMU_USER_BIN" "$WORK_DIR/rootfs/usr/bin/qemu-aarch64-static"
  CHROOT_EMU="/usr/bin/qemu-aarch64-static"
fi

# Copy full kernel modules into rootfs so dockerd can modprobe overlay/br_netfilter/iptables/veth cleanly
mkdir -p "$WORK_DIR/rootfs/lib/modules"
cp -a "$MOD_DIR/modules/$KVER" "$WORK_DIR/rootfs/lib/modules/$KVER"

# Ensure both main and community repos are enabled for docker packages
cat > "$WORK_DIR/rootfs/etc/apk/repositories" <<EOF
http://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/main
http://dl-cdn.alpinelinux.org/alpine/v${ALPINE_VER}/community
EOF

chroot "$WORK_DIR/rootfs" $CHROOT_EMU /bin/sh -ec '
  apk update
  apk add --no-cache \
    docker-engine \
    docker-cli \
    containerd \
    runc \
    iptables \
    ip6tables \
    ca-certificates \
    e2fsprogs \
    tini \
    kmod \
    iproute2-minimal
  rm -rf /var/cache/apk/*
'

# Remove emulator helper before packing rootfs
rm -f "$WORK_DIR/rootfs/usr/bin/qemu-aarch64-static"

# Create guest daemon config & startup script
mkdir -p "$WORK_DIR/rootfs/etc/docker" "$WORK_DIR/rootfs/var/lib/docker"
cat > "$WORK_DIR/rootfs/etc/docker/daemon.json" <<'EOF'
{
  "storage-driver": "overlay2",
  "data-root": "/var/lib/docker",
  "hosts": ["unix:///var/run/docker.sock", "tcp://0.0.0.0:2375"],
  "tls": false,
  "dns": ["1.1.1.1", "8.8.8.8"],
  "log-driver": "json-file",
  "log-opts": {
    "max-size": "10m",
    "max-file": "3"
  }
}
EOF

# Write clean /sbin/portix-init used after switch_root from initramfs
cat > "$WORK_DIR/rootfs/sbin/portix-init" <<'EOF'
#!/bin/sh
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

mount -t proc proc /proc 2>/dev/null || true
mount -t sysfs sysfs /sys 2>/dev/null || true
mount -t devtmpfs devtmpfs /dev 2>/dev/null || true
mkdir -p /dev/pts /dev/shm /run /tmp /var/log /run/containerd /var/lib/containerd
mount -t devpts devpts /dev/pts 2>/dev/null || true
mount -t tmpfs tmpfs /dev/shm 2>/dev/null || true
mount -t tmpfs tmpfs /run 2>/dev/null || true
mount -t tmpfs tmpfs /tmp 2>/dev/null || true

# Mount cgroup v2 (or v1 fallback)
if ! mount -t cgroup2 none /sys/fs/cgroup 2>/dev/null; then
  mount -t tmpfs cgroup_root /sys/fs/cgroup 2>/dev/null || true
fi

hostname portix-docker
ip link set lo up 2>/dev/null || true

# Bring up eth0 via SLIRP DHCP, then pin public DNS (Android lacks /etc/resolv.conf so SLIRP 10.0.2.3 times out)
ip link set eth0 up 2>/dev/null || true
udhcpc -i eth0 -n -q -s /usr/share/udhcpc/default.script >/var/log/udhcpc.log 2>&1 || true
printf "nameserver 1.1.1.1\nnameserver 8.8.8.8\n" > /etc/resolv.conf

# Ensure kernel modules for Docker networking & overlay2 are loaded
for m in overlay bridge br_netfilter veth nf_tables ip_tables iptable_nat iptable_filter xt_addrtype xt_conntrack xt_MASQUERADE; do
  modprobe "$m" 2>/dev/null || true
done
sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true
sysctl -w net.bridge.bridge-nf-call-iptables=1 >/dev/null 2>&1 || true

# Start containerd explicitly first so dockerd's 20s managed-containerd timeout cannot trigger under TCG
echo "[portix-vm] Starting containerd..."
containerd >/var/log/containerd.log 2>&1 &
CD_PID=$!
j=0
while [ $j -lt 120 ]; do
  if [ -S /run/containerd/containerd.sock ]; then
    echo "[portix-vm] containerd socket ready (${j}s)"
    break
  fi
  if ! kill -0 "$CD_PID" 2>/dev/null; then
    echo "[portix-vm] containerd exited early:"
    cat /var/log/containerd.log
    poweroff -f
  fi
  sleep 1
  j=$((j + 1))
done

echo "[portix-vm] Starting dockerd..."
mkdir -p /var/lib/docker /var/run/docker
dockerd --config-file=/etc/docker/daemon.json --containerd=/run/containerd/containerd.sock 2>&1 | tee /var/log/dockerd.log &
DOCKER_PID=$!

# Wait for Docker API readiness (max 300s for slower mobile TCG cores)
i=0
while [ $i -lt 300 ]; do
  if docker info >/dev/null 2>&1; then
    echo "[portix-vm] DOCKER_READY"
    break
  fi
  if ! kill -0 "$DOCKER_PID" 2>/dev/null; then
    break
  fi
  sleep 1
  i=$((i + 1))
done

# Graceful ACPI/SIGTERM shutdown handler
shutdown_vm() {
  echo "[portix-vm] Shutting down dockerd..."
  pkill -TERM dockerd 2>/dev/null || kill -TERM "$DOCKER_PID" 2>/dev/null || true
  wait "$DOCKER_PID" 2>/dev/null || true
  kill -TERM "$CD_PID" 2>/dev/null || true
  sync
  umount /var/lib/docker 2>/dev/null || true
  echo "[portix-vm] POWEROFF"
  poweroff -f
}
trap shutdown_vm TERM INT

# Listen on serial console for "poweroff" command or wait for dockerd
while kill -0 "$DOCKER_PID" 2>/dev/null; do
  if read -r -t 5 line </dev/ttyAMA0 2>/dev/null; then
    case "$line" in
      *poweroff*|*PORTIX_POWEROFF*) shutdown_vm ;;
    esac
  else
    sleep 1
  fi
done

echo "[portix-vm] dockerd exited unexpectedly"
tail -n 40 /var/log/dockerd.log || true
poweroff -f
EOF
chmod 0755 "$WORK_DIR/rootfs/sbin/portix-init"

# Pack alpine-rootfs.sqfs with zstd compression (bounded RAM & threads for WSL and mobile page reads)
rm -f "$OUT_DIR/alpine-rootfs.sqfs"
mksquashfs "$WORK_DIR/rootfs" "$OUT_DIR/alpine-rootfs.sqfs" -comp zstd -b 256k -processors 2 -mem 256M -no-progress -all-root

# 3. Build minimal initramfs that mounts SquashFS rootfs + ext4 data + overlayfs + switch_root
INITRD="$WORK_DIR/initrd"
rm -rf "$INITRD"
mkdir -p "$INITRD"

# Extract Alpine initramfs-virt.orig FIRST so its usrmerge symlinks (lib -> usr/lib) stay intact
(cd "$INITRD" && zcat "$WORK_DIR/initramfs-virt.orig" | cpio -idmu --quiet)
mkdir -p "$INITRD/usr/lib/modules/$KVER" "$INITRD/mnt/lower" "$INITRD/mnt/data" "$INITRD/mnt/newroot" "$INITRD/proc" "$INITRD/sys" "$INITRD/dev" "$INITRD/usr/sbin"
cp -a "$MOD_DIR/modules/$KVER/." "$INITRD/usr/lib/modules/$KVER/"

# Add mke2fs/mkfs.ext4/e2fsck (dereferencing Alpine 3.25 usrmerge symlinks) + required musl/ext2fs libs into usr/lib
for name in mke2fs mkfs.ext4 e2fsck; do
  for prefix in /usr/sbin /sbin; do
    if [ -e "$WORK_DIR/rootfs$prefix/$name" ]; then
      cp -aL "$WORK_DIR/rootfs$prefix/$name" "$INITRD/usr/sbin/$name"
      break
    fi
  done
done
cp -an "$WORK_DIR/rootfs/lib/ld-musl-aarch64.so.1" "$INITRD/usr/lib/" 2>/dev/null || true
for pat in "libext2fs.so*" "libcom_err.so*" "libe2p.so*" "libblkid.so*" "libuuid.so*" "libeconf.so*" "libgcc_s.so*"; do
  cp -an "$WORK_DIR/rootfs/lib"/$pat "$INITRD/usr/lib/" 2>/dev/null || true
  cp -an "$WORK_DIR/rootfs/usr/lib"/$pat "$INITRD/usr/lib/" 2>/dev/null || true
done

cat > "$INITRD/init" <<EOF
#!/bin/sh
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
if [ -x /usr/bin/busybox ]; then
  /usr/bin/busybox --install -s /usr/bin 2>/dev/null || true
  /usr/bin/busybox --install -s /usr/sbin 2>/dev/null || true
fi
mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t devtmpfs devtmpfs /dev
mkdir -p /mnt/lower /mnt/data /mnt/newroot

# Load minimal boot modules
for m in virtio virtio_ring virtio_mmio virtio_blk virtio_net crc16 mbcache jbd2 ext4 squashfs overlay loop; do
  modprobe "\$m" 2>/dev/null || true
done

# Wait up to 10s for both virtio disks
i=0
while [ ! -b /dev/vda ] || [ ! -b /dev/vdb ]; do
  [ \$i -ge 20 ] && break
  sleep 0.5
  i=\$((i + 1))
done

# Auto-detect SquashFS rootfs vs ext4 data disk (virtio-mmio order may reverse vda/vdb)
ROOT_DEV=""
DATA_DEV=""
for d in /dev/vda /dev/vdb; do
  [ -b "\$d" ] || continue
  if [ -z "\$ROOT_DEV" ] && mount -t squashfs -o ro "\$d" /mnt/lower 2>/dev/null; then
    ROOT_DEV="\$d"
  else
    DATA_DEV="\$d"
  fi
done

if [ -z "\$ROOT_DEV" ]; then
  echo "[portix-initrd] FATAL: no SquashFS rootfs found on /dev/vda or /dev/vdb"
  exec /bin/sh
fi
if [ -z "\$DATA_DEV" ]; then
  echo "[portix-initrd] FATAL: no writable data disk found"
  exec /bin/sh
fi
echo "[portix-initrd] rootfs=\$ROOT_DEV data=\$DATA_DEV"

# Format data disk on first boot if blank
if ! mount -t ext4 -o noatime "\$DATA_DEV" /mnt/data 2>/dev/null; then
  echo "[portix-initrd] Formatting \$DATA_DEV as ext4 (first boot)..."
  mkfs.ext4 -F -L docker-data "\$DATA_DEV" >/dev/console 2>&1
  mount -t ext4 -o noatime "\$DATA_DEV" /mnt/data || { echo "[portix-initrd] FATAL: failed to mount \$DATA_DEV"; exec /bin/sh; }
fi

mkdir -p /mnt/data/upper /mnt/data/work /mnt/data/docker
mount -t overlay overlay -o lowerdir=/mnt/lower,upperdir=/mnt/data/upper,workdir=/mnt/data/work /mnt/newroot || { echo "[portix-initrd] FATAL: overlay mount failed"; exec /bin/sh; }
mkdir -p /mnt/newroot/var/lib/docker
mount --bind /mnt/data/docker /mnt/newroot/var/lib/docker

echo "[portix-initrd] Switching root to Alpine Docker..."
exec switch_root /mnt/newroot /sbin/portix-init
EOF
chmod 0755 "$INITRD/init"

# Pack initramfs-docker.cpio.gz
(cd "$INITRD" && find . -print0 | cpio --null -ov --format=newc --quiet | gzip -9 > "$OUT_DIR/initramfs-docker.cpio.gz")

# Write manifest.json with SHA-256 checksums & sizes
python3 - "$OUT_DIR" "$ALPINE_POINT" "$KVER" <<'PY'
import hashlib, json, sys
from pathlib import Path

out_dir = Path(sys.argv[1])
alpine_ver = sys.argv[2]
kver = sys.argv[3]

files = {}
for name in ("vmlinuz-virt", "initramfs-docker.cpio.gz", "alpine-rootfs.sqfs"):
    p = out_dir / name
    h = hashlib.sha256()
    with p.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    files[name] = {"sha256": h.hexdigest(), "size": p.stat().st_size}

manifest = {
    "alpine_version": alpine_ver,
    "kernel_version": kver,
    "arch": "aarch64",
    "files": files,
}
(out_dir / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
print(json.dumps(manifest, indent=2))
PY

echo "[vm-build] Done! Output in $OUT_DIR"
ls -lh "$OUT_DIR"
