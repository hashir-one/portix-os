#!/usr/bin/env bash
set -euo pipefail

WORK="/root/portix-os"
mkdir -p "$WORK"

echo "[1/3] Checking & installing host build deps..."
NEED_APT=0
for pkg in bc bison flex libssl-dev libelf-dev lz4 device-tree-compiler cpio abootimg e2fsprogs squashfs-tools gcc g++ make python3 curl git; do
  if ! dpkg -s "$pkg" >/dev/null 2>&1; then
    NEED_APT=1
    break
  fi
done
if [ "$NEED_APT" = "1" ]; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq --no-install-recommends \
    bc bison flex libssl-dev libelf-dev lz4 device-tree-compiler \
    cpio abootimg e2fsprogs squashfs-tools gcc g++ make python3 curl git ca-certificates
fi
# Ensure /usr/bin/python exists (GCC 4.9 wrapper script uses it)
if ! command -v python >/dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends python-is-python3
fi

echo "[2/3] Cloning aarch64-linux-android-4.9 toolchain..."
if [ ! -d "$WORK/tc/bin" ]; then
  rm -rf "$WORK/tc"
  git clone --depth 1 -b lineage-19.1 \
    https://github.com/LineageOS/android_prebuilts_gcc_linux-x86_aarch64_aarch64-linux-android-4.9.git \
    "$WORK/tc"
fi
"$WORK/tc/bin/aarch64-linux-android-gcc" --version 2>&1 | head -n 1 || "$WORK/tc/bin/aarch64-linux-android-gcc.real" --version 2>&1 | head -n 1

echo "[3/3] Cloning scverhagen/android_kernel_samsung_exynos7570 (depth 1)..."
if [ ! -f "$WORK/kernel/Makefile" ]; then
  rm -rf "$WORK/kernel"
  git clone --depth 1 \
    https://github.com/scverhagen/android_kernel_samsung_exynos7570.git \
    "$WORK/kernel"
fi
head -n 4 "$WORK/kernel/Makefile"
ls "$WORK/kernel/arch/arm64/configs/" | grep -i on5 || true
echo "[OK] Setup & clone complete."
du -sh "$WORK/tc" "$WORK/kernel"
