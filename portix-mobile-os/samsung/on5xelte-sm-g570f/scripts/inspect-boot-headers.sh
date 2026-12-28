#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODEL_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
MODEL_ROOT="$MODEL_ROOT" python3 - <<'PY'
import os, struct
from pathlib import Path

root = Path(os.environ["MODEL_ROOT"])
for name in ("stock-boot.img", "stock-recovery.img", "portix-os-boot.img"):
    p = root / "device-backup" / name
    if not p.exists():
        p = root / "out" / name
    data = p.read_bytes()
    hdr = struct.unpack("<8sIIIIIIIIII16s512s32s1024s", data[:1632])
    magic, ksz, kaddr, rsz, raddr, ssz, saddr, taddr, ps, u0, u1, pname, cmd, iid, ext = hdr
    def pad(n, ps): return (n + ps - 1) // ps * ps
    k_off = ps
    k_magic = data[k_off+0x38:k_off+0x3c]
    print(f"=== {name} ===")
    print(f"  magic={magic} ps={ps} ksz={ksz} kaddr={hex(kaddr)} rsz={rsz} raddr={hex(raddr)}")
    print(f"  ssz={ssz} saddr={hex(saddr)} taddr={hex(taddr)} dt_size(u0)={u0} u1={u1}")
    print(f"  name={pname.rstrip(b'\\x00')!r} cmd={cmd.rstrip(b'\\x00')!r}")
    print(f"  kernel[0x38:0x3c]={k_magic!r} (b'ARMd' == ARM64 Image!)")
    dt_off = k_off + pad(ksz, ps) + pad(rsz, ps) + pad(ssz, ps)
    if u0 > 0:
        dt_hdr = data[dt_off:dt_off+16]
        print(f"  dt_off={dt_off} dt_magic={dt_hdr[:4]!r} version={struct.unpack('<I', dt_hdr[4:8])[0]} entries={struct.unpack('<I', dt_hdr[8:12])[0]}")
        # Dump dtb table entries
        for i in range(min(struct.unpack('<I', dt_hdr[8:12])[0], 8)):
            e = data[dt_off+12+i*24:dt_off+12+(i+1)*24]
            if len(e) == 24:
                print(f"    entry[{i}]: {struct.unpack('<IIIIII', e)}")
    tail_idx = dt_off + pad(u0, ps)
    print(f"  after_dt[0:32]={data[tail_idx:tail_idx+32]!r}")
    print(f"  file_tail[-32:]={data[-32:].rstrip(b'\\x00')!r}")
PY
