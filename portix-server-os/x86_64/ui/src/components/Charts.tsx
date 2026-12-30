import { useMemo, useState } from 'react';
import type { SeriesPoint } from '../types';

export function ThroughputChart({ points, dark }: { points: SeriesPoint[]; dark: boolean }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const w = 720;
  const h = 216;
  const padL = 44;
  const padR = 28;
  const padT = 14;
  const padB = 26;
  const iw = w - padL - padR;
  const ih = h - padT - padB;

  const { maxY, ticks, dlPath, dlArea, ulPath, xTicks } = useMemo(() => {
    const rawMax = points.reduce((m, p) => {
      const dl = Number.isFinite(p.down_mbps) ? Math.max(0, p.down_mbps) : 0;
      const ul = Number.isFinite(p.up_mbps) ? Math.max(0, p.up_mbps) : 0;
      return Math.max(m, dl, ul);
    }, 10);
    const target = rawMax * 1.15;
    const rawStep = target / 4;
    const mag = Math.pow(10, Math.floor(Math.log10(Math.max(1, rawStep))));
    const norm = rawStep / mag;
    const step = (norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 5 ? 5 : 10) * mag;
    const cap = Math.max(step * 4, Math.ceil(target / step) * step);
    const yTicks: number[] = [];
    for (let v = 0; v <= cap + 1e-6; v += step) yTicks.push(Math.round(v));

    const n = Math.max(1, points.length - 1);
    const px = (i: number) => (points.length === 1 ? padL + iw / 2 : padL + (i / n) * iw);
    const py = (v: number) => padT + ih - Math.max(0, Math.min(1, (Number.isFinite(v) ? v : 0) / cap)) * ih;

    let dPath = '';
    let uPath = '';
    points.forEach((p, i) => {
      const cmd = i === 0 ? 'M' : 'L';
      dPath += `${cmd}${px(i).toFixed(1)},${py(p.down_mbps).toFixed(1)} `;
      uPath += `${cmd}${px(i).toFixed(1)},${py(p.up_mbps).toFixed(1)} `;
    });
    const area =
      points.length > 1
        ? `${dPath} L${px(points.length - 1).toFixed(1)},${(padT + ih).toFixed(1)} L${px(0).toFixed(1)},${(padT + ih).toFixed(1)} Z`
        : '';

    const xt: { i: number; label: string }[] = [];
    if (points.length > 1) {
      const uniq = Array.from(new Set([0, Math.floor(n * 0.25), Math.floor(n * 0.5), Math.floor(n * 0.75), n]));
      uniq.forEach((i) => {
        const label = new Date(points[i].ts * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });
        xt.push({ i, label });
      });
    }
    return { maxY: cap, ticks: yTicks, dlPath: dPath, dlArea: area, ulPath: uPath, xTicks: xt };
  }, [points, iw, ih]);

  if (points.length === 0) {
    return <div className="flex h-[216px] items-center justify-center font-mono text-xs text-dim">Waiting for telemetry samples…</div>;
  }

  const gridCol = dark ? '#1E222A' : '#E5E7EB';
  const axisCol = dark ? '#6B7280' : '#6B7280';
  const upCol = dark ? '#64748B' : '#94A3B8';
  const n = Math.max(1, points.length - 1);
  const hx = hoverIdx !== null ? padL + (hoverIdx / n) * iw : 0;
  const hp = hoverIdx !== null ? points[hoverIdx] : null;
  const latest = points[points.length - 1];

  return (
    <div className="w-full select-none">
      <svg
        viewBox={`0 0 ${w} ${h}`}
        className="h-[216px] w-full"
        onMouseMove={(e) => {
          const rect = e.currentTarget.getBoundingClientRect();
          const x = ((e.clientX - rect.left) / rect.width) * w;
          const idx = Math.round(((x - padL) / iw) * n);
          if (idx >= 0 && idx < points.length) setHoverIdx(idx);
        }}
        onMouseLeave={() => setHoverIdx(null)}
      >
        {ticks.map((v) => {
          const y = padT + ih - (v / maxY) * ih;
          return (
            <g key={v}>
              <line x1={padL} y1={y} x2={w - padR} y2={y} stroke={gridCol} strokeWidth="1" />
              <text x={padL - 8} y={y + 3.5} textAnchor="end" fontSize="10" fill={axisCol} fontFamily="JetBrains Mono, monospace">
                {v}M
              </text>
            </g>
          );
        })}

        {dlArea && <path d={dlArea} fill="rgba(59,130,246,0.09)" />}
        {ulPath && <path d={ulPath} fill="none" stroke={upCol} strokeWidth="1.5" strokeLinejoin="round" />}
        {dlPath && <path d={dlPath} fill="none" stroke="#3B82F6" strokeWidth="2" strokeLinejoin="round" />}

        {xTicks.map((t) => {
          const x = padL + (t.i / n) * iw;
          return (
            <text key={t.i} x={x} y={h - 6} textAnchor="middle" fontSize="10" fill={axisCol} fontFamily="JetBrains Mono, monospace">
              {t.label}
            </text>
          );
        })}

        {hp && (
          <g>
            <line x1={hx} y1={padT} x2={hx} y2={padT + ih} stroke="#3B82F6" strokeWidth="1" strokeDasharray="3 3" opacity="0.6" />
            <circle cx={hx} cy={padT + ih - Math.max(0, Math.min(1, hp.down_mbps / maxY)) * ih} r="3.5" fill="#3B82F6" />
            <circle cx={hx} cy={padT + ih - Math.max(0, Math.min(1, hp.up_mbps / maxY)) * ih} r="3" fill={upCol} />
          </g>
        )}
      </svg>

      <div className="mt-1 flex items-center justify-between font-mono text-[11px] tabular-nums text-muted">
        <div className="flex items-center gap-4">
          <span className="inline-flex items-center gap-1.5">
            <span className="h-[2px] w-3 bg-cobalt" />
            Download ({(hp ?? latest).down_mbps.toFixed(1)} Mbps)
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="h-[2px] w-3" style={{ background: upCol }} />
            Upload ({(hp ?? latest).up_mbps.toFixed(1)} Mbps)
          </span>
        </div>
        {hp && <span className="text-dim">Latency {hp.lat_ms.toFixed(1)} ms</span>}
      </div>
    </div>
  );
}
