import { useMemo, useState } from 'react';
import type { SeriesPoint } from '../types';

function safeNum(v: number): number {
  return Number.isFinite(v) ? Math.max(0, v) : 0;
}

export function ThroughputChart({ points, dark }: { points: SeriesPoint[]; dark: boolean }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const w = 720;
  const h = 216;
  const padL = 52;
  const padR = 24;
  const padT = 14;
  const padB = 26;
  const iw = w - padL - padR;
  const ih = h - padT - padB;

  const { maxY, ticks, dlPath, dlArea, ulPath, xTicks, px, py } = useMemo(() => {
    const rawMax = points.reduce((m, p) => Math.max(m, safeNum(p.down_mbps), safeNum(p.up_mbps)), 1);
    const bounded = Math.min(rawMax, 1e9);
    const target = bounded * 1.15;
    const rawStep = Math.max(0.25, target / 4);
    const mag = Math.pow(10, Math.floor(Math.log10(rawStep)));
    const norm = rawStep / mag;
    const step = (norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 5 ? 5 : 10) * mag;
    const cap = Math.max(step * 4, Math.ceil(target / step) * step);
    const yTicks: number[] = [];
    for (let v = 0; v <= cap + step * 1e-4; v += step) yTicks.push(Number(v.toFixed(1)));

    const n = Math.max(1, points.length - 1);
    const calcX = (i: number) => (points.length <= 1 ? padL + iw / 2 : padL + (i / n) * iw);
    const calcY = (v: number) => padT + ih - Math.max(0, Math.min(1, safeNum(v) / cap)) * ih;

    let dPath = '';
    let uPath = '';
    points.forEach((p, i) => {
      const cmd = i === 0 ? 'M' : 'L';
      dPath += `${cmd}${calcX(i).toFixed(1)},${calcY(p.down_mbps).toFixed(1)} `;
      uPath += `${cmd}${calcX(i).toFixed(1)},${calcY(p.up_mbps).toFixed(1)} `;
    });
    const area =
      points.length > 1
        ? `${dPath} L${calcX(points.length - 1).toFixed(1)},${(padT + ih).toFixed(1)} L${calcX(0).toFixed(1)},${(padT + ih).toFixed(1)} Z`
        : '';

    const xt: { i: number; label: string }[] = [];
    if (points.length > 1) {
      const spanSec = Math.abs(points[points.length - 1].ts - points[0].ts);
      const timeOpts: Intl.DateTimeFormatOptions =
        spanSec < 120
          ? { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }
          : { hour: '2-digit', minute: '2-digit', hour12: false };
      const uniq = Array.from(new Set([0, Math.floor(n * 0.25), Math.floor(n * 0.5), Math.floor(n * 0.75), n]));
      uniq.forEach((i) => {
        const label = new Date(points[i].ts * 1000).toLocaleTimeString([], timeOpts);
        xt.push({ i, label });
      });
    }
    return { maxY: cap, ticks: yTicks, dlPath: dPath, dlArea: area, ulPath: uPath, xTicks: xt, px: calcX, py: calcY };
  }, [points, iw, ih]);

  if (points.length === 0) {
    return <div className="flex h-[216px] items-center justify-center font-mono text-xs text-dim">Waiting for telemetry samples…</div>;
  }

  const gridCol = dark ? '#1E222A' : '#E5E7EB';
  const axisCol = dark ? '#8B95A5' : '#525B68';
  const dlCol = dark ? '#60A5FA' : '#1D4ED8';
  const upCol = dark ? '#94A3B8' : '#64748B';
  const n = Math.max(1, points.length - 1);
  const hp = hoverIdx !== null && hoverIdx >= 0 && hoverIdx < points.length ? points[hoverIdx] : null;
  const hx = hoverIdx !== null ? px(hoverIdx) : 0;
  const latest = points[points.length - 1];

  const handlePointer = (clientX: number, rect: DOMRect) => {
    if (rect.width <= 0) return;
    const x = ((clientX - rect.left) / rect.width) * w;
    if (x < padL - 8 || x > w - padR + 8) {
      setHoverIdx(null);
      return;
    }
    if (points.length === 1) {
      setHoverIdx(0);
      return;
    }
    const idx = Math.max(0, Math.min(points.length - 1, Math.round(((x - padL) / iw) * n)));
    setHoverIdx(idx);
  };

  return (
    <div className="w-full select-none">
      <svg
        viewBox={`0 0 ${w} ${h}`}
        className="h-[216px] w-full"
        role="img"
        aria-label={`Throughput chart: latest download ${safeNum(latest.down_mbps).toFixed(1)} Mbps, upload ${safeNum(latest.up_mbps).toFixed(1)} Mbps`}
        onMouseMove={(e) => handlePointer(e.clientX, e.currentTarget.getBoundingClientRect())}
        onTouchMove={(e) => {
          if (e.touches[0]) handlePointer(e.touches[0].clientX, e.currentTarget.getBoundingClientRect());
        }}
        onMouseLeave={() => setHoverIdx(null)}
        onTouchEnd={() => setHoverIdx(null)}
      >
        {ticks.map((v) => {
          const y = padT + ih - (v / maxY) * ih;
          return (
            <g key={v}>
              <line x1={padL} y1={y} x2={w - padR} y2={y} stroke={gridCol} strokeWidth="1" />
              <text x={padL - 8} y={y + 3.5} textAnchor="end" fontSize="10" fill={axisCol} fontFamily="JetBrains Mono, monospace">
                {v >= 1000 ? `${(v / 1000).toFixed(1)}G` : `${v}M`}
              </text>
            </g>
          );
        })}

        {dlArea && <path d={dlArea} fill={dark ? 'rgba(96,165,250,0.10)' : 'rgba(29,78,216,0.09)'} />}
        {points.length > 1 && ulPath && <path d={ulPath} fill="none" stroke={upCol} strokeWidth="1.5" strokeLinejoin="round" />}
        {points.length > 1 && dlPath && <path d={dlPath} fill="none" stroke={dlCol} strokeWidth="2" strokeLinejoin="round" />}

        {points.length === 1 && (
          <g>
            <circle cx={px(0)} cy={py(points[0].down_mbps)} r="4" fill={dlCol} />
            <circle cx={px(0)} cy={py(points[0].up_mbps)} r="3.5" fill={upCol} />
          </g>
        )}

        {xTicks.map((t) => (
          <text key={t.i} x={px(t.i)} y={h - 6} textAnchor="middle" fontSize="10" fill={axisCol} fontFamily="JetBrains Mono, monospace">
            {t.label}
          </text>
        ))}

        {hp && (
          <g>
            <line x1={hx} y1={padT} x2={hx} y2={padT + ih} stroke={dlCol} strokeWidth="1" strokeDasharray="3 3" opacity="0.6" />
            <circle cx={hx} cy={py(hp.down_mbps)} r="3.5" fill={dlCol} />
            <circle cx={hx} cy={py(hp.up_mbps)} r="3" fill={upCol} />
          </g>
        )}
      </svg>

      <div className="mt-1 flex flex-wrap items-center justify-between gap-2 font-mono text-[11px] tabular-nums text-muted">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
          <span className="inline-flex items-center gap-1.5">
            <span className="h-[2px] w-3" style={{ background: dlCol }} />
            Download ({safeNum((hp ?? latest).down_mbps).toFixed(1)} Mbps)
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="h-[2px] w-3" style={{ background: upCol }} />
            Upload ({safeNum((hp ?? latest).up_mbps).toFixed(1)} Mbps)
          </span>
        </div>
        {hp && <span className="text-dim">Latency {safeNum(hp.lat_ms).toFixed(1)} ms</span>}
      </div>
    </div>
  );
}
