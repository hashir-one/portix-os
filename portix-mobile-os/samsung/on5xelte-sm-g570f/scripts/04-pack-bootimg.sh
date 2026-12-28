#!/usr/bin/env bash
# Packs out/Image + out/initramfs-portix.cpio.gz + out/dt.img into out/portix-os-boot.img
# Note: Once the phone is connected, ALWAYS cross-check boot.img header offsets against the
# device's own backed-up stock boot.img (via `abootimg -i stock-boot.img`) before flashing!
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
OUT_WIN="$MODEL_ROOT/out"
IMG="$OUT_WIN/Image"
RD="$OUT_WIN/initramfs-portix.cpio.gz"
DT="$OUT_WIN/dt.img"
OUT="$OUT_WIN/${OUT_IMG:-portix-os-boot.img}"

for f in "$IMG" "$RD"; do
  [ -f "$f" ] || { echo "ERROR: Missing $f" >&2; exit 1; }
done

# Standard Samsung Exynos 7570 boot.img defaults (verify against stock-boot.img before flashing!)
CMDLINE="${CMDLINE:-console=null androidboot.hardware=samsungexynos7570 clk_ignore_unused selinux=0}"
PAGESIZE="${PAGESIZE:-2048}"
BASE="${BASE:-0x10000000}"
KERNEL_OFFSET="${KERNEL_OFFSET:-0x00008000}"
RAMDISK_OFFSET="${RAMDISK_OFFSET:-0x01000000}"
TAGS_OFFSET="${TAGS_OFFSET:-0x00000100}"

if command -v mkbootimg >/dev/null 2>&1; then
  EXTRA=()
  [ -f "$DT" ] && EXTRA+=(--dt "$DT")
  mkbootimg \
    --kernel "$IMG" \
    --ramdisk "$RD" \
    "${EXTRA[@]}" \
    --cmdline "$CMDLINE" \
    --base "$BASE" \
    --pagesize "$PAGESIZE" \
    --kernel_offset "$KERNEL_OFFSET" \
    --ramdisk_offset "$RAMDISK_OFFSET" \
    --tags_offset "$TAGS_OFFSET" \
    -o "$OUT"
else
  # Pure-Python Android boot image v0 packer + optional Samsung dt.img (second/dt field)
  python3 - "$IMG" "$RD" "$DT" "$OUT" "$CMDLINE" "$PAGESIZE" "$BASE" "$KERNEL_OFFSET" "$RAMDISK_OFFSET" "$TAGS_OFFSET" <<'PY'
import hashlib, math, struct, sys
from pathlib import Path

img_p, rd_p, dt_p, out_p = sys.argv[1:5]
cmdline = sys.argv[5].encode("ascii")
pagesize = int(sys.argv[6], 0)
base = int(sys.argv[7], 0)
k_off = int(sys.argv[8], 0)
r_off = int(sys.argv[9], 0)
t_off = int(sys.argv[10], 0)

kernel = Path(img_p).read_bytes()
ramdisk = Path(rd_p).read_bytes()
dt = Path(dt_p).read_bytes() if Path(dt_p).exists() else b""

def pad(data, ps):
    rem = len(data) % ps
    return data if rem == 0 else data + b"\x00" * (ps - rem)

# Samsung Exynos Android boot.img v0 stores dt.img size in header.unused[0] (dt_size)
sha = hashlib.sha1()
for blob in (kernel, ramdisk, b""):
    sha.update(blob)
    sha.update(struct.pack("<I", len(blob)))
if dt:
    sha.update(dt)
    sha.update(struct.pack("<I", len(dt)))
img_id = sha.digest().ljust(32, b"\x00")

header = struct.pack(
    "<8sIIIIIIIIII16s512s32s1024s",
    b"ANDROID!",
    len(kernel), base + k_off,
    len(ramdisk), base + r_off,
    0, base + 0x00f00000,
    base + t_off,
    pagesize,
    len(dt),     # Samsung dt_size (header version 0 unused[0])
    0,           # unused[1]
    b"portixos", # product name (16 bytes)
    cmdline[:511],
    img_id,
    b"",         # extra_cmdline (1024 bytes)
)

with open(out_p, "wb") as f:
    f.write(pad(header, pagesize))
    f.write(pad(kernel, pagesize))
    f.write(pad(ramdisk, pagesize))
    if dt:
        f.write(pad(dt, pagesize))
print(f"Packed {out_p}: kernel={len(kernel)} ramdisk={len(ramdisk)} dt={len(dt)} total={Path(out_p).stat().st_size}")
PY
fi

# Append Samsung SEANDROIDENFORCE trailer to avoid "Kernel is not Seandroid Enforcing" warning/boot block
printf "SEANDROIDENFORCE" >> "$OUT"
ls -lh "$OUT"
abootimg -i "$OUT" 2>&1 || true
echo "[OK] Packed portix-os-boot.img."
