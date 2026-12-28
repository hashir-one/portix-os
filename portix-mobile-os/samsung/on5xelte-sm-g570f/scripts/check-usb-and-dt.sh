#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd /root/portix-os/kernel
OUT="$MODEL_ROOT/out"

echo "--- RNDIS / USB GADGET CONFIG ---"
grep -E "RNDIS|USB_F_|USB_ETH|ECM|NCM|G_ANDROID|USB_CONFIGFS" .config || true

echo "--- BUILT ARTIFACTS ---"
ls -lh arch/arm64/boot/Image scripts/dtbtool_exynos/ arch/arm64/boot/dts/exynos7570-on5xelte*.dtb

echo "--- GENERATING dt.img ---"
mkdir -p "$OUT/dtb"
rm -f "$OUT/dtb/"*.dtb
cp -f arch/arm64/boot/dts/exynos7570-on5xelte*.dtb "$OUT/dtb/"
cp -f arch/arm64/boot/Image "$OUT/Image"
cp -f .config "$OUT/kernel.config"

if [ -x scripts/dtbtool_exynos/dtbtool ]; then
  scripts/dtbtool_exynos/dtbtool -o "$OUT/dt.img" -s 2048 -p scripts/dtc/ "$OUT/dtb/" || \
  scripts/dtbtool_exynos/dtbtool -o "$OUT/dt.img" "$OUT/dtb/"
else
  gcc -O2 -Iscripts/dtc/libfdt -o /root/portix-os/dtbtool_exynos \
    scripts/dtbtool_exynos/dtbtool.c \
    scripts/dtc/libfdt/fdt.c \
    scripts/dtc/libfdt/fdt_ro.c \
    scripts/dtc/libfdt/fdt_sw.c \
    scripts/dtc/libfdt/fdt_rw.c \
    scripts/dtc/libfdt/fdt_wip.c \
    scripts/dtc/libfdt/fdt_strerror.c
  /root/portix-os/dtbtool_exynos -o "$OUT/dt.img" -s 2048 "$OUT/dtb/"
fi
ls -lh "$OUT/Image" "$OUT/dt.img"
