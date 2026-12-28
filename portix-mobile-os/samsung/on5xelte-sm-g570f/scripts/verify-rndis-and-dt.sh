#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd /root/portix-os/kernel
OUT="$MODEL_ROOT/out"

echo "--- DTS MAKEFILE (on5xelte) ---"
grep -n -C 2 "on5xelte" arch/arm64/boot/dts/Makefile || true

echo "--- VERIFY RNDIS IN g_android.o ---"
/root/portix-os/tc/bin/aarch64-linux-android-nm drivers/usb/gadget/g_android.o | grep -E "rndis_function|rndis_init|rndis_bind" | head -n 15 || true

echo "--- GENERATING dt.img ---"
scripts/dtbtool_exynos/dtbtool -o "$OUT/dt.img" -s 2048 "$OUT/dtb/"*.dtb
ls -lh "$OUT/Image" "$OUT/dt.img" "$OUT/dtb/"
