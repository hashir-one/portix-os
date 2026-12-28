#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WORK="/root/portix-os"
KDIR="$WORK/kernel"
TC="$WORK/tc/bin/aarch64-linux-android-"
OUT_WIN="$MODEL_ROOT/out"
FRAG="$MODEL_ROOT/configs/portixos_on5xelte.fragment"
JOBS="${JOBS:-8}"

mkdir -p "$OUT_WIN"

export ARCH=arm64
export SUBARCH=arm64
export CROSS_COMPILE="$TC"
export ANDROID_MAJOR_VERSION=q

# Use wrapper if python works, otherwise fall back to .real directly
if ! "${CROSS_COMPILE}gcc" --version >/dev/null 2>&1; then
  export CROSS_COMPILE="${TC}gcc"
  echo "[warn] GCC wrapper failed; checking .real..."
  if [ -x "${WORK}/tc/bin/aarch64-linux-android-gcc.real" ]; then
    ln -sf /root/portix-os/tc/bin/aarch64-linux-android-gcc.real /usr/local/bin/aarch64-portix-gcc
    export CROSS_COMPILE="$TC"
    export CC=/root/portix-os/tc/bin/aarch64-linux-android-gcc.real
  fi
fi

# Compatibility flags for modern host GCC (Ubuntu 24.04/26.04) compiling 3.18 host tools
HOST_CFLAGS="-O2 -fcommon -std=gnu11 -Wno-error -Wno-implicit-function-declaration -Wno-int-conversion -Wno-incompatible-pointer-types"

cd "$KDIR"

echo "[1/5] Generating base config (exynos7570-on5xelte_defconfig)..."
make HOSTCFLAGS="$HOST_CFLAGS" exynos7570-on5xelte_defconfig

echo "[2/5] Applying PortixOS kernel config fragment..."
cat "$FRAG" >> .config
# Remove duplicates keeping the last occurrence so fragment wins cleanly
python3 - <<'PY'
from pathlib import Path
p = Path(".config")
lines = p.read_text().splitlines()
seen = {}
order = []
for line in lines:
    key = None
    if line.startswith("CONFIG_") and "=" in line:
        key = line.split("=", 1)[0]
    elif line.startswith("# CONFIG_") and line.endswith(" is not set"):
        key = line[2:].split(" ", 1)[0]
    if key:
        if key not in seen:
            order.append(key)
        seen[key] = line
    else:
        order.append(("__raw__", line))
out = []
emitted = set()
for item in order:
    if isinstance(item, tuple):
        out.append(item[1])
    elif item not in emitted:
        emitted.add(item)
        out.append(seen[item])
p.write_text("\n".join(out) + "\n")
PY

make HOSTCFLAGS="$HOST_CFLAGS" olddefconfig

echo "[3/5] Verifying critical PortixOS config flags..."
for sym in \
  CONFIG_DEVTMPFS CONFIG_DEVTMPFS_MOUNT CONFIG_EXT4_FS CONFIG_SQUASHFS \
  CONFIG_NAMESPACES CONFIG_UTS_NS CONFIG_IPC_NS CONFIG_PID_NS CONFIG_NET_NS CONFIG_USER_NS \
  CONFIG_CGROUPS CONFIG_CGROUP_FREEZER CONFIG_CGROUP_DEVICE CONFIG_CPUSETS CONFIG_MEMCG CONFIG_BLK_CGROUP \
  CONFIG_OVERLAY_FS CONFIG_VETH CONFIG_BRIDGE CONFIG_BRIDGE_NETFILTER \
  CONFIG_IP_NF_IPTABLES CONFIG_IP_NF_NAT CONFIG_IP_NF_TARGET_MASQUERADE \
  CONFIG_SECCOMP CONFIG_ZRAM CONFIG_USB_G_ANDROID CONFIG_SCSC_WLAN CONFIG_ANDROID_PARANOID_NETWORK; do
  grep -E "^(${sym}=|# ${sym} is not set)" .config || echo "MISSING: $sym"
done

echo "[4/5] Building Image and on5xelte DTBs (-j${JOBS})..."
make -j"$JOBS" HOSTCFLAGS="$HOST_CFLAGS" Image dtbs

echo "[5/5] Building dtbtool_exynos & dt.img..."
mkdir -p "$OUT_WIN/dtb"
rm -f "$OUT_WIN/dtb/"*.dtb
cp -f arch/arm64/boot/dts/exynos7570-on5xelte*.dtb "$OUT_WIN/dtb/"

if [ -f scripts/dtbtool_exynos/dtbtool.c ]; then
  gcc -O2 -o "$WORK/dtbtool_exynos" scripts/dtbtool_exynos/dtbtool.c
  "$WORK/dtbtool_exynos" -o "$OUT_WIN/dt.img" -s 2048 -p scripts/dtc/ "$OUT_WIN/dtb/" || \
  "$WORK/dtbtool_exynos" -o "$OUT_WIN/dt.img" "$OUT_WIN/dtb/"
fi

cp -f arch/arm64/boot/Image "$OUT_WIN/Image"
cp -f .config "$OUT_WIN/kernel.config"
ls -lh "$OUT_WIN/Image" "$OUT_WIN/dt.img" 2>/dev/null || ls -lh "$OUT_WIN/Image"
echo "[OK] Kernel build complete."
