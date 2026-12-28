import { useState } from 'react';
import { Pause, Play, Shield, ArrowDownUp, Users, HardDrive, Cloud, ArrowRight } from 'lucide-react';
import { ThroughputChart } from '../components/Charts';
import { fmtTime } from '../api';
import type { OverviewPayload } from '../types';

export function OverviewView({
  data,
  dark,
  onNav,
  onPause,
}: {
  data: OverviewPayload;
  dark: boolean;
  onNav: (tab: string) => void;
  onPause: (mac: string, minutes: number) => void;
}) {
  const { host, client_counts, config, health, tunnels } = data;
  const clients = data.clients || [];
  const interfaces = data.interfaces || [];
  const audit = data.audit || [];
  const series = data.series || [];
  const tunnelList = tunnels?.tunnels || [];
  const connectedTunnels = tunnelList.filter((t) => t.ready).length;
  const [range, setRange] = useState<'15m' | '1h' | '24h'>('1h');
  const sliced = range === '15m' ? series.slice(-15) : range === '1h' ? series.slice(-60) : series;
  const top = [...clients].sort((a, b) => b.live_down_mbps + b.live_up_mbps - (a.live_down_mbps + a.live_up_mbps)).slice(0, 5);
  const dailyPct = Math.min(100, (host.daily_total_gb / 100) * 100);

  return (
    <div className="space-y-4">
      {/* PortixOS Server Health & Cloudflare Tunnel Strip (parity with mobile HUD) */}
      <div className="card-flat flex flex-wrap items-center justify-between gap-3 px-4 py-2.5">
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <span className={`inline-flex items-center gap-1.5 rounded-[4px] border px-2 py-0.5 font-mono text-[11px] ${
            health && health.healthy === health.total
              ? 'border-ok/40 bg-ok/10 text-ok'
              : 'border-warn/40 bg-warn/10 text-warn'
          }`}>
            <span className={`size-1.5 rounded-full ${health && health.healthy === health.total ? 'bg-ok' : 'bg-warn'}`} />
            {health?.label || 'READY'}
          </span>

          <div className="hidden items-center gap-1.5 font-mono text-[11px] text-muted md:flex">
            <Cloud className={`size-3.5 ${connectedTunnels > 0 ? 'text-cobalt' : 'text-dim'}`} />
            <span>WAN</span>
            <ArrowRight className="size-3 text-dim" />
            <span className={connectedTunnels > 0 ? 'text-ink' : 'text-dim'}>
              CF Tunnel ({connectedTunnels}/{tunnelList.length || 2})
            </span>
            <ArrowRight className="size-3 text-dim" />
            <span className="text-ink">{host.hostname}</span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px]">
            {tunnelList.map((t) => (
              <span
                key={t.id}
                className={`rounded border px-1.5 py-0.5 ${
                  t.ready ? 'border-ok/40 text-ok' : t.active ? 'border-warn/40 text-warn' : 'border-line text-dim'
                }`}
              >
                {t.id.toUpperCase()}: {t.ready ? `${t.ready_connections}c` : t.status}
              </span>
            ))}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-3 font-mono text-[11px] tabular-nums text-muted">
          {host.cpu_mhz > 0 && <span>{(host.cpu_mhz / 1000).toFixed(2)} GHz</span>}
          {host.disk_total_gb > 0 && <span>Disk {host.disk_used_gb.toFixed(1)}/{host.disk_total_gb.toFixed(1)}G</span>}
          {host.zram_mb > 0 && <span>ZRAM {(host.zram_mb / 1024).toFixed(1)}G</span>}
          <span className="text-dim">Up {host.uptime}</span>
          <button type="button" onClick={() => onNav('tunnels')} className="text-cobalt hover:underline">
            Tunnels & Info
          </button>
        </div>
      </div>
      {/* KPI Row */}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <div className="card-flat p-3.5">
          <div className="flex items-center justify-between text-xs text-muted">
            <span>WAN Throughput</span>
            <ArrowDownUp className="size-3.5 text-dim" />
          </div>
          <div className="mt-2 flex items-baseline gap-2 font-mono tabular-nums">
            <span className="text-xl font-semibold text-ink">{host.down_mbps.toFixed(1)}</span>
            <span className="text-xs text-muted">Mbps ↓</span>
            <span className="ml-auto text-xs text-muted">{host.up_mbps.toFixed(1)} ↑</span>
          </div>
        </div>

        <div className="card-flat p-3.5">
          <div className="flex items-center justify-between text-xs text-muted">
            <span>Active Clients</span>
            <Users className="size-3.5 text-dim" />
          </div>
          <div className="mt-2 flex items-baseline gap-3 font-mono tabular-nums">
            <span className="text-xl font-semibold text-ink">{client_counts.online}</span>
            <span className="text-xs text-muted">online</span>
            <span className="text-xs text-warn">{client_counts.throttled} throttled</span>
            <span className="text-xs text-bad">{client_counts.blocked} blocked</span>
          </div>
        </div>

        <div className="card-flat p-3.5">
          <div className="flex items-center justify-between text-xs text-muted">
            <span>Daily Data Used</span>
            <HardDrive className="size-3.5 text-dim" />
          </div>
          <div className="mt-2 flex items-baseline justify-between font-mono tabular-nums">
            <span className="text-xl font-semibold text-ink">{host.daily_total_gb.toFixed(1)} GB</span>
            <span className="text-xs text-muted">of 100 GB</span>
          </div>
          <div className="mt-2 h-1 w-full rounded bg-elevated">
            <div className="h-1 rounded bg-cobalt" style={{ width: `${dailyPct}%` }} />
          </div>
        </div>

        <div className="card-flat p-3.5">
          <div className="flex items-center justify-between text-xs text-muted">
            <span>Firewall Drops</span>
            <Shield className="size-3.5 text-dim" />
          </div>
          <div className="mt-2 flex items-baseline justify-between font-mono tabular-nums">
            <span className="text-xl font-semibold text-ink">{host.firewall_drops.toLocaleString()}</span>
            <span className="flex items-center gap-1.5 text-xs text-ok">
              <span className="size-1.5 rounded-full bg-ok" /> 0 errors
            </span>
          </div>
        </div>
      </div>

      {/* Main Chart + Interfaces */}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-12">
        <div className="card-flat p-4 xl:col-span-8">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2.5">
              <h2 className="text-sm font-semibold text-ink">Live Throughput & Latency</h2>
              <span className="rounded-[4px] border border-line bg-elevated px-2 py-0.5 font-mono text-[11px] text-cobalt">
                {config.sqm_enabled ? `FQ-CoDel SQM ${config.global_dl_mbps}/${config.global_ul_mbps}M` : 'SQM Off'}
              </span>
            </div>
            <div className="flex items-center gap-3">
              <span className="font-mono text-xs text-muted tabular-nums">
                Avg latency <span className="text-ink">{host.latency_ms.toFixed(1)} ms</span>
              </span>
              <div className="flex rounded-[4px] border border-line bg-canvas p-0.5 font-mono text-[10px]">
                {(['15m', '1h', '24h'] as const).map((r) => (
                  <button
                    key={r}
                    type="button"
                    onClick={() => setRange(r)}
                    className={`rounded-[3px] px-1.5 py-0.5 ${range === r ? 'bg-elevated text-ink' : 'text-dim hover:text-ink'}`}
                  >
                    {r}
                  </button>
                ))}
              </div>
            </div>
          </div>
          <ThroughputChart points={sliced} dark={dark} />
        </div>

        <div className="card-flat p-4 xl:col-span-4">
          <div className="mb-3 flex items-center justify-between">
            <h2 className="text-sm font-semibold text-ink">Interfaces & Link Status</h2>
            <button type="button" onClick={() => onNav('interfaces')} className="text-xs text-cobalt hover:underline">
              Details
            </button>
          </div>
          <div className="divide-y divide-linesub font-mono text-xs">
            {interfaces.map((i) => (
              <div key={i.name} className="flex items-center justify-between py-2.5">
                <div className="flex items-center gap-2">
                  <span className={`size-1.5 rounded-full ${i.up ? 'bg-ok' : 'bg-dim'}`} />
                  <span className="font-medium text-ink">{i.name}</span>
                  <span className="text-[10px] text-dim">{i.role}</span>
                </div>
                <div className="text-right">
                  <div className={i.up ? 'text-muted' : 'text-dim'}>{i.speed || (i.up ? 'Up' : 'Down')}</div>
                  {i.rx_err + i.tx_err > 0 && <div className="text-[10px] text-warn">{i.rx_err + i.tx_err} err</div>}
                </div>
              </div>
            ))}
          </div>
          <div className="mt-3 grid grid-cols-3 gap-2 border-t border-linesub pt-3 font-mono text-[11px] tabular-nums">
            <div>
              <div className="text-dim">CPU</div>
              <div className="text-ink">{host.cpu_pct.toFixed(0)}% · {host.temp_c}°C</div>
            </div>
            <div>
              <div className="text-dim">RAM</div>
              <div className="text-ink">{(host.mem_used_mb / 1024).toFixed(1)}/{(host.mem_total_mb / 1024).toFixed(1)}G</div>
            </div>
            <div>
              <div className="text-dim">LID</div>
              <div className="text-ink uppercase">{host.lid_policy}</div>
            </div>
          </div>
        </div>
      </div>

      {/* Top Talkers + Audit Log */}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-12">
        <div className="card-flat p-4 xl:col-span-6">
          <div className="mb-3 flex items-center justify-between">
            <h2 className="text-sm font-semibold text-ink">Top Bandwidth Consumers</h2>
            <button type="button" onClick={() => onNav('clients')} className="text-xs text-cobalt hover:underline">
              View all {client_counts.total}
            </button>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead>
                <tr className="border-b border-linesub font-mono text-[10px] uppercase text-dim">
                  <th className="py-1.5 pr-2 font-medium">Name</th>
                  <th className="py-1.5 pr-2 font-medium">IP</th>
                  <th className="py-1.5 pr-2 font-medium whitespace-nowrap">↓ / ↑ Mbps</th>
                  <th className="py-1.5 pr-2 font-medium">Quota</th>
                  <th className="py-1.5 text-right font-medium">Act</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-linesub">
                {top.length === 0 && (
                  <tr>
                    <td colSpan={5} className="py-6 text-center font-mono text-[11px] text-dim">
                      No LAN clients yet — switch to Single-NIC or Dual-NIC GW mode to manage devices.
                    </td>
                  </tr>
                )}
                {top.map((d) => {
                  const pct = d.daily_quota_mb > 0 ? Math.min(100, (d.daily_used_mb / d.daily_quota_mb) * 100) : 0;
                  const bar = pct >= 95 ? 'bg-bad' : pct >= 75 ? 'bg-warn' : 'bg-cobalt';
                  return (
                    <tr key={d.mac}>
                      <td className="py-2 pr-2 font-medium text-ink">{d.name || d.hostname || d.mac}</td>
                      <td className="py-2 pr-2 font-mono text-muted tabular-nums whitespace-nowrap">{d.ip}</td>
                      <td className="py-2 pr-2 font-mono tabular-nums whitespace-nowrap">
                        <span className={d.quota_state === 'throttled' ? 'text-warn' : 'text-ink'}>
                          {d.live_down_mbps.toFixed(1)}
                        </span>{' '}
                        <span className="text-dim">/ {d.live_up_mbps.toFixed(1)}</span>
                      </td>
                      <td className="py-2 pr-2 w-24">
                        <div className="h-1.5 w-full rounded bg-elevated">
                          <div className={`h-1.5 rounded ${bar}`} style={{ width: `${pct}%` }} />
                        </div>
                      </td>
                      <td className="py-2 text-right">
                        {!d.is_admin && (
                          <button
                            type="button"
                            onClick={() => onPause(d.mac, d.blocked || d.pause_until > Date.now() / 1000 ? 0 : 60)}
                            className="rounded p-1 text-muted hover:bg-elevated hover:text-ink"
                            aria-label={d.blocked ? `Resume ${d.name}` : `Pause ${d.name}`}
                          >
                            {d.blocked || d.pause_until > Date.now() / 1000 ? <Play className="size-3.5" /> : <Pause className="size-3.5" />}
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>

        <div className="card-flat p-4 xl:col-span-6">
          <div className="mb-3 flex items-center justify-between">
            <h2 className="text-sm font-semibold text-ink">Recent Firewall & Config Audit Log</h2>
            <button type="button" onClick={() => onNav('audit')} className="text-xs text-cobalt hover:underline">
              Full log
            </button>
          </div>
          <div className="divide-y divide-linesub text-xs">
            {(audit || []).slice(0, 6).map((a) => {
              const dot =
                a.category === 'DROP' ? 'bg-bad' : a.category === 'LIMIT' || a.category === 'QUOTA' ? 'bg-warn' : a.category === 'ALLOW' ? 'bg-ok' : 'bg-cobalt';
              return (
                <div key={a.id} className="flex items-start gap-2.5 py-2">
                  <span className="font-mono text-[11px] text-dim tabular-nums whitespace-nowrap">{fmtTime(a.ts)}</span>
                  <span className="inline-flex shrink-0 items-center gap-1 rounded border border-line bg-elevated px-1.5 py-0.5 font-mono text-[10px] text-ink">
                    <span className={`size-1.5 rounded-full ${dot}`} />
                    {a.category}
                  </span>
                  <span className="text-muted leading-snug">{a.message}</span>
                </div>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
