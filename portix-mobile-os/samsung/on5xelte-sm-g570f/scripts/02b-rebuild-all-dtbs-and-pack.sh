#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
WORK="/root/portix-os"
KDIR="$WORK/kernel"
OUT="$MODEL_ROOT/out"
HOST_CFLAGS="-O2 -fcommon -std=gnu11 -Wno-error -Wno-implicit-function-declaration -Wno-int-conversion -Wno-incompatible-pointer-types"

export ARCH=arm64
export SUBARCH=arm64
export CROSS_COMPILE="$WORK/tc/bin/aarch64-linux-android-"
export ANDROID_MAJOR_VERSION=q

cd "$KDIR"

# Enable all 5 SM-G570F hardware revisions (00..04) so dt.img matches any board rev
for r in 00 01 02 03 04; do
  sed -i "/CONFIG_DTS_EXYNOS7570_ON5XELTE_SWA_OPEN_${r}/d" .config
  echo "CONFIG_DTS_EXYNOS7570_ON5XELTE_SWA_OPEN_${r}=y" >> .config
done

make HOSTCFLAGS="$HOST_CFLAGS" olddefconfig
make -j6 HOSTCFLAGS="$HOST_CFLAGS" dtbs

mkdir -p "$OUT/dtb"
rm -f "$OUT/dtb/"*.dtb "$OUT/dt.img"
cp -f arch/arm64/boot/dts/exynos7570-on5xelte*.dtb "$OUT/dtb/"
scripts/dtbtool_exynos/dtbtool -o "$OUT/dt.img" -s 2048 "$OUT/dtb/"*.dtb

echo "--- Packing boot.img ---"
bash "$SCRIPT_DIR/04-pack-bootimg.sh"
