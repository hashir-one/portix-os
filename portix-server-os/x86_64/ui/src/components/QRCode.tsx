import { useMemo } from 'react';

/**
 * Minimal zero-dependency ISO/IEC 18004 Byte-mode QR Code SVG encoder (Versions 1-5, single-block, EC Level L).
 * 100% offline — zero external CDN or npm bloat. Fits UTF-8 URLs up to 106 bytes cleanly.
 */

const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
})();

function gfMul(a: number, b: number): number {
  return a === 0 || b === 0 ? 0 : GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsPoly(ecLen: number): Uint8Array {
  let p = new Uint8Array([1]);
  for (let i = 0; i < ecLen; i++) {
    const next = new Uint8Array(p.length + 1);
    for (let j = 0; j < p.length; j++) {
      next[j] ^= p[j];
      next[j + 1] ^= gfMul(p[j], GF_EXP[i]);
    }
    p = next;
  }
  return p;
}

function rsEncode(data: Uint8Array, ecLen: number): Uint8Array {
  const gen = rsPoly(ecLen);
  const res = new Uint8Array(data.length + ecLen);
  res.set(data);
  for (let i = 0; i < data.length; i++) {
    const coef = res[i];
    if (coef !== 0) {
      for (let j = 0; j < gen.length; j++) {
        res[i + j] ^= gfMul(gen[j], coef);
      }
    }
  }
  return res.slice(data.length);
}

// Single-block Version specs for EC Level L: [version, size, totalDataBytes, ecBytes, alignPos]
const VER_SPECS: [number, number, number, number, number[]][] = [
  [1, 21, 19, 7, []],
  [2, 25, 34, 10, [6, 18]],
  [3, 29, 55, 15, [6, 22]],
  [4, 33, 80, 20, [6, 26]],
  [5, 37, 108, 26, [6, 30]],
];

function encodeQR(text: string): { grid: boolean[][]; tooLong: boolean } {
  const bytes = new TextEncoder().encode(text);
  const maxSpec = VER_SPECS[VER_SPECS.length - 1];
  if (bytes.length + 2 > maxSpec[2]) {
    return { grid: [], tooLong: true };
  }
  const spec = VER_SPECS.find((s) => bytes.length + 2 <= s[2]) || maxSpec;
  const [, size, dataCap, ecLen, align] = spec;

  const bits: number[] = [];
  const push = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
  };
  push(0b0100, 4);
  push(bytes.length, 8);
  for (const b of bytes) push(b, 8);
  const rem = dataCap * 8 - bits.length;
  for (let i = 0; i < Math.min(4, rem); i++) bits.push(0);
  while (bits.length % 8 !== 0) bits.push(0);
  const data = new Uint8Array(dataCap);
  for (let i = 0; i < bits.length / 8; i++) {
    let v = 0;
    for (let j = 0; j < 8; j++) v = (v << 1) | bits[i * 8 + j];
    data[i] = v;
  }
  const pads = [0xec, 0x11];
  for (let i = bits.length / 8, p = 0; i < dataCap; i++, p++) data[i] = pads[p & 1];
  const ec = rsEncode(data, ecLen);
  const full = new Uint8Array(dataCap + ecLen);
  full.set(data);
  full.set(ec, dataCap);

  const grid: boolean[][] = Array.from({ length: size }, () => Array(size).fill(false));
  const used: boolean[][] = Array.from({ length: size }, () => Array(size).fill(false));
  const setMod = (r: number, c: number, v: boolean, mark = true) => {
    if (r < 0 || c < 0 || r >= size || c >= size) return;
    grid[r][c] = v;
    if (mark) used[r][c] = true;
  };
  const finder = (r0: number, c0: number) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const inside = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
        const dark = inside && (dr === 0 || dr === 6 || dc === 0 || dc === 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4));
        setMod(r0 + dr, c0 + dc, dark);
      }
    }
  };
  finder(0, 0);
  finder(0, size - 7);
  finder(size - 7, 0);
  for (let i = 8; i < size - 8; i++) {
    setMod(6, i, i % 2 === 0);
    setMod(i, 6, i % 2 === 0);
  }
  for (const ar of align) {
    for (const ac of align) {
      if (used[ar][ac]) continue;
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          setMod(ar + dr, ac + dc, Math.max(Math.abs(dr), Math.abs(dc)) !== 1);
        }
      }
    }
  }
  setMod(size - 8, 8, true);
  for (let i = 0; i < 9; i++) {
    if (i !== 6) { used[8][i] = true; used[i][8] = true; }
  }
  for (let i = 0; i < 8; i++) {
    used[8][size - 1 - i] = true;
    used[size - 1 - i][8] = true;
  }

  let bitIdx = 0;
  let up = true;
  for (let col = size - 1; col > 0; col -= 2) {
    if (col === 6) col--;
    for (let step = 0; step < size; step++) {
      const r = up ? size - 1 - step : step;
      for (let dc = 0; dc < 2; dc++) {
        const c = col - dc;
        if (used[r][c]) continue;
        const bit = bitIdx < full.length * 8 ? ((full[bitIdx >> 3] >> (7 - (bitIdx & 7))) & 1) === 1 : false;
        bitIdx++;
        grid[r][c] = (r + c) % 2 === 0 ? !bit : bit;
      }
    }
    up = !up;
  }

  const fmt = 0x77c4;
  for (let i = 0; i < 15; i++) {
    const bit = ((fmt >> i) & 1) === 1;
    if (i < 6) grid[i][8] = bit;
    else if (i < 8) grid[i + 1][8] = bit;
    else grid[size - 15 + i][8] = bit;

    if (i < 8) grid[8][size - 1 - i] = bit;
    else if (i < 9) grid[8][15 - i] = bit;
    else grid[8][14 - i] = bit;
  }
  return { grid, tooLong: false };
}

export function QRCode({ value, size = 148 }: { value: string; size?: number }) {
  const effectiveValue = value || 'http://portix.local:8443';
  const { grid: matrix, tooLong, dim, pathD } = useMemo(() => {
    const enc = encodeQR(effectiveValue);
    const quiet = 4;
    const d = enc.grid.length + quiet * 2;
    const paths: string[] = [];
    for (let r = 0; r < enc.grid.length; r++) {
      for (let c = 0; c < enc.grid.length; c++) {
        if (enc.grid[r][c]) paths.push(`M${c + quiet},${r + quiet}h1v1h-1z`);
      }
    }
    return { grid: enc.grid, tooLong: enc.tooLong, dim: d, pathD: paths.join('') };
  }, [effectiveValue]);

  if (tooLong || matrix.length === 0) {
    return (
      <div
        style={{ width: size, height: size }}
        className="flex flex-col items-center justify-center rounded-[6px] border border-warn/40 bg-warn/10 p-3 text-center font-mono text-[10px] text-warn"
        role="img"
        aria-label={`URL too long for QR code: ${effectiveValue}`}
      >
        <span>URL exceeds 106 bytes</span>
        <span className="mt-1 text-muted">Copy the link instead.</span>
      </div>
    );
  }
  return (
    <svg
      width={size}
      height={size}
      viewBox={`0 0 ${dim} ${dim}`}
      shapeRendering="crispEdges"
      className="rounded-[6px] bg-white ring-1 ring-line"
      role="img"
      aria-label={`QR code for ${effectiveValue}`}
    >
      <rect width={dim} height={dim} fill="#FFFFFF" />
      <path d={pathD} fill="#0C0D0F" />
    </svg>
  );
}
