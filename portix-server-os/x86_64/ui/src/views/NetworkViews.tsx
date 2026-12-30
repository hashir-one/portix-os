import { useEffect, useState } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import { api, fmtBytes } from '../api';
import type { Config, Device, DNSRule, IFaceStat } from '../types';

export function InterfacesView({ interfaces }: { interfaces: IFaceStat[] }) {
  const list = interfaces || [];
  return (
    <div className="card-flat overflow-x-auto">
      <table className="w-full text-left text-xs">
        <thead>
          <tr className="border-b border-line font-mono text-[10px] uppercase text-dim">
            <th className="py-2.5 pl-4 pr-3 font-medium">Interface</th>
            <th className="py-2.5 pr-3 font-medium">Role</th>
            <th className="py-2.5 pr-3 font-medium">IP / MAC</th>
            <th className="py-2.5 pr-3 font-medium">Link / Duplex</th>
            <th className="py-2.5 pr-3 font-medium">Driver</th>
            <th className="py-2.5 pr-3 font-medium">RX / TX Total</th>
            <th className="py-2.5 pr-4 font-medium">Errors / Drops</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-linesub font-mono">
          {list.map((i) => (
            <tr key={i.name}>
              <td className="py-3 pl-4 pr-3 text-ink font-semibold flex items-center gap-2">
                <span className={`size-2 rounded-full ${i.up ? 'bg-ok' : 'bg-dim'}`} />
                {i.name}
              </td>
              <td className="py-3 pr-3 text-muted">{i.role}</td>
              <td className="py-3 pr-3">
                <div className="text-ink">{i.ip || '—'}</div>
                <div className="text-[10px] text-dim">{i.mac || 'virtual'}</div>
              </td>
              <td className="py-3 pr-3 text-muted">{i.speed} {i.duplex && i.duplex !== '—' ? `· ${i.duplex}` : ''}</td>
              <td className="py-3 pr-3 text-muted">{i.driver || '—'}</td>
              <td className="py-3 pr-3 text-muted tabular-nums whitespace-nowrap">{fmtBytes(i.rx_bytes)} / {fmtBytes(i.tx_bytes)}</td>
              <td className="py-3 pr-4 tabular-nums">
                <span className={i.rx_err + i.tx_err > 0 ? 'text-warn' : 'text-ok'}>{i.rx_err + i.tx_err}</span> / {i.drops}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function TopologyView({ config, clients: rawClients, hostname }: { config: Config; clients: Device[]; hostname: string }) {
  const clients = rawClients || [];
  return (
    <div className="card-flat p-6">
      <div className="mb-4 flex items-center justify-between">
        <div>
          <h2 className="text-sm font-semibold text-ink">Network Topology — {config.mode}</h2>
          <p className="text-xs text-muted">
            {config.mode === 'single-nic-gw'
              ? `Single-NIC DHCP Gateway: ISP Router (${config.upstream_gw}) DHCP OFF -> ${hostname} (${config.lan_ip}) shapes all traffic.`
              : config.mode === 'dual-nic-gw'
              ? `Dual-NIC Inline Router: WAN (${config.wan_iface}) -> NAT + SQM + ACL -> LAN (${config.lan_iface}).`
              : 'Host Only Mode: PortixOS filters inbound traffic to itself (switch to Single-NIC or Dual-NIC GW to shape LAN devices).'}
          </p>
        </div>
      </div>
      <div className="overflow-x-auto rounded border border-line bg-canvas p-6">
        <svg viewBox="0 0 880 280" className="w-full min-w-[640px] max-h-[300px]">
          <line x1="120" y1="140" x2="290" y2="140" stroke="#3B82F6" strokeWidth="2" />
          <line x1="470" y1="140" x2="620" y2="70" stroke="#22C55E" strokeWidth="1.5" />
          <line x1="470" y1="140" x2="620" y2="140" stroke="#3B82F6" strokeWidth="1.5" />
          <line x1="470" y1="140" x2="620" y2="210" stroke="#F59E0B" strokeWidth="1.5" />

          <rect x="20" y="105" width="120" height="70" rx="6" fill="var(--bg-card)" stroke="var(--border-hairline)" />
          <text x="80" y="135" fill="var(--text-primary)" textAnchor="middle" fontSize="12" fontWeight="600">ISP / WAN</text>
          <text x="80" y="155" fill="var(--text-secondary)" textAnchor="middle" fontSize="10" fontFamily="JetBrains Mono">{config.upstream_gw}</text>

          <rect x="280" y="92" width="190" height="96" rx="6" fill="var(--bg-card)" stroke="rgb(var(--accent-cobalt-rgb))" strokeWidth="1.5" />
          <text x="375" y="124" fill="var(--text-primary)" textAnchor="middle" fontSize="13" fontWeight="600">{hostname}</text>
          <text x="375" y="144" fill="rgb(var(--accent-cobalt-rgb))" textAnchor="middle" fontSize="10" fontFamily="JetBrains Mono">{config.mode}</text>
          <text x="375" y="164" fill="var(--text-secondary)" textAnchor="middle" fontSize="10" fontFamily="JetBrains Mono">{config.lan_ip} · {config.global_dl_mbps}/{config.global_ul_mbps}M</text>

          {[
            [620, 42, 'VLAN 1 · Core LAN', `${clients.filter((c) => c.vlan_id === 1).length} ${clients.filter((c) => c.vlan_id === 1).length === 1 ? 'device' : 'devices'}`, 'rgb(var(--accent-ok-rgb))'],
            [620, 112, 'VLAN 20 · IoT', `${clients.filter((c) => c.vlan_id === 20).length} ${clients.filter((c) => c.vlan_id === 20).length === 1 ? 'device' : 'devices'} · Isolated`, 'rgb(var(--accent-cobalt-rgb))'],
            [620, 182, 'VLAN 30 · Guest', `${clients.filter((c) => c.vlan_id === 30).length} ${clients.filter((c) => c.vlan_id === 30).length === 1 ? 'device' : 'devices'} · Capped`, 'rgb(var(--accent-warn-rgb))'],
          ].map(([x, y, t, s, col]) => (
            <g key={String(t)}>
              <rect x={Number(x)} y={Number(y)} width="230" height="56" rx="6" fill="var(--bg-card)" stroke="var(--border-hairline)" />
              <circle cx={Number(x) + 16} cy={Number(y) + 28} r="4" fill={String(col)} />
              <text x={Number(x) + 30} y={Number(y) + 24} fill="var(--text-primary)" fontSize="12" fontWeight="500">{t}</text>
              <text x={Number(x) + 30} y={Number(y) + 42} fill="var(--text-secondary)" fontSize="10" fontFamily="JetBrains Mono">{s}</text>
            </g>
          ))}
        </svg>
      </div>
    </div>
  );
}

export function QoSView({ config, devices: rawDevices, onSave }: { config: Config; devices: Device[]; onSave: (c: Config) => void }) {
  const devices = rawDevices || [];
  const [dl, setDl] = useState(config.global_dl_mbps);
  const [ul, setUl] = useState(config.global_ul_mbps);
  useEffect(() => {
    setDl(config.global_dl_mbps);
    setUl(config.global_ul_mbps);
  }, [config.global_dl_mbps, config.global_ul_mbps]);
  return (
    <div className="space-y-3">
      <div className="card-flat p-4">
        <h2 className="text-sm font-semibold text-ink">Global WAN SQM / HTB Ceiling</h2>
        <p className="text-xs text-muted mt-0.5">Set slightly below ISP line speed to eliminate bufferbloat via FQ-CoDel.</p>
        <div className="mt-4 flex flex-wrap items-end gap-3">
          <label className="text-xs text-muted">
            Download (Mbps)
            <input data-osk="num" type="number" value={dl} onChange={(e) => setDl(Number(e.target.value))} className="field-input mt-1 block h-9 w-32 px-2.5 font-mono" />
          </label>
          <label className="text-xs text-muted">
            Upload (Mbps)
            <input data-osk="num" type="number" value={ul} onChange={(e) => setUl(Number(e.target.value))} className="field-input mt-1 block h-9 w-32 px-2.5 font-mono" />
          </label>
          <button type="button" onClick={() => onSave({ ...config, global_dl_mbps: dl, global_ul_mbps: ul })} className="btn-cobalt h-9 px-4 text-xs">
            Save Global Cap
          </button>
        </div>
      </div>

      <div className="card-flat p-4">
        <h3 className="mb-3 text-xs font-semibold uppercase text-dim font-mono">Per-Device Allocation (HTB Classes)</h3>
        <div className="space-y-2.5">
          {devices.map((d) => {
            const eff = d.dl_mbps > 0 ? d.dl_mbps : dl;
            const pct = Math.min(100, (eff / Math.max(1, dl)) * 100);
            return (
              <div key={d.mac} className="space-y-1">
                <div className="flex justify-between text-xs font-mono">
                  <span className="font-sans text-ink">{d.name} <span className="text-dim">({d.qos_tier})</span></span>
                  <span className="text-muted">{d.dl_mbps > 0 ? `${d.dl_mbps}/${d.ul_mbps} Mbps` : `Shared (${dl}M max)`}</span>
                </div>
                <div className="h-1.5 w-full rounded bg-elevated">
                  <div className={`h-1.5 rounded ${d.quota_state === 'throttled' ? 'bg-warn' : d.blocked ? 'bg-bad' : 'bg-cobalt'}`} style={{ width: `${d.blocked ? 0 : pct}%` }} />
                </div>
              </div>
            );
          })}
        </div>
      </div>
    </div>
  );
}

export function DNSView({ config, onConfigToggle }: { config: Config; onConfigToggle: (patch: Partial<Config>) => void }) {
  const [rules, setRules] = useState<DNSRule[]>([]);
  const [domain, setDomain] = useState('');
  const [note, setNote] = useState('');
  const [adStatus, setAdStatus] = useState<{ entry_count: number; paused: boolean; pause_seconds: number } | null>(null);
  const [updating, setUpdating] = useState(false);
  const [msg, setMsg] = useState('');
  const [errMsg, setErrMsg] = useState('');

  const load = async () => {
    setRules((await api.get<DNSRule[]>('/api/dns')) || []);
    const ab = await api.get<{ status: { entry_count: number; paused: boolean; pause_seconds: number } }>('/api/adblock');
    setAdStatus(ab.status);
  };
  useEffect(() => {
    void load();
    const id = setInterval(() => {
      setAdStatus((cur) => (cur && cur.paused && cur.pause_seconds > 0 ? { ...cur, pause_seconds: cur.pause_seconds - 1, paused: cur.pause_seconds - 1 > 0 } : cur));
    }, 1000);
    return () => clearInterval(id);
  }, []);

  const add = async () => {
    if (!domain.trim()) return;
    setErrMsg('');
    try {
      await api.post('/api/dns', { domain, action: 'block', note, enabled: true });
      setDomain('');
      setNote('');
      await load();
    } catch (e) {
      setErrMsg(String(e));
    }
  };

  const toggleApp = (cat: string) => {
    const cur = config.app_blocks || [];
    const next = cur.includes(cat) ? cur.filter((x) => x !== cat) : [...cur, cat];
    onConfigToggle({ app_blocks: next });
  };

  return (
    <div className="space-y-3">
      <div className="card-flat flex flex-wrap items-center justify-between gap-2 p-4">
        <div>
          <h2 className="text-sm font-semibold text-ink">DNS Filtering, Ad-Block & App Blocker</h2>
          <p className="text-xs text-muted">
            {adStatus ? `${adStatus.entry_count.toLocaleString()} domains in blocklist` : 'Served via dnsmasq on Gateway modes'}
            {adStatus?.paused ? ` · PAUSED (${Math.ceil(adStatus.pause_seconds / 60)}m left)` : ''}
          </p>
        </div>
        <div className="flex flex-wrap gap-1.5">
          <button
            type="button"
            onClick={async () => {
              setErrMsg('');
              try {
                await api.post('/api/adblock/pause', { minutes: adStatus?.paused ? 0 : 10 });
                await load();
              } catch (e) {
                setErrMsg(String(e));
              }
            }}
            className="btn-ghost h-8 px-2.5 text-xs"
          >
            {adStatus?.paused ? 'Resume Ad-Block' : 'Pause 10m'}
          </button>
          <button
            type="button"
            disabled={updating}
            onClick={async () => {
              setUpdating(true);
              setMsg('');
              try {
                setErrMsg('');
                const r = await api.post<{ entry_count: number }>('/api/adblock/update', {});
                setMsg(`Updated blocklist (${r.entry_count.toLocaleString()} domains).`);
                await load();
              } catch (e) {
                setErrMsg(String(e));
              } finally {
                setUpdating(false);
              }
            }}
            className="btn-ghost h-8 px-2.5 text-xs"
          >
            {updating ? 'Updating...' : 'Update List'}
          </button>
          <button
            type="button"
            onClick={() => onConfigToggle({ dns_adblock: !config.dns_adblock })}
            className={`rounded-[4px] border px-3 py-1 font-mono text-xs ${config.dns_adblock ? 'border-ok/40 bg-ok/10 text-ok' : 'border-line text-muted'}`}
          >
            Ad-Block: {config.dns_adblock ? 'ON' : 'OFF'}
          </button>
        </div>
      </div>

      {errMsg && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad">{errMsg}</div>}
      {/* One-Tap App / Category Blocking & SafeSearch */}
      <div className="card-flat space-y-2.5 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-dim">One-Tap App Blocking & SafeSearch</h3>
          <button
            type="button"
            onClick={() => onConfigToggle({ safe_search: !config.safe_search })}
            className={`rounded-[4px] border px-2.5 py-1 font-mono text-[11px] ${config.safe_search ? 'border-ok/40 bg-ok/10 text-ok' : 'border-line text-muted'}`}
          >
            SafeSearch: {config.safe_search ? 'ON' : 'OFF'}
          </button>
        </div>
        <div className="flex flex-wrap gap-2">
          {[
            ['youtube', 'YouTube'],
            ['social', 'Social (IG / TikTok / X)'],
            ['gaming', 'Gaming Stores'],
            ['adult', 'Adult Filter'],
          ].map(([key, label]) => {
            const on = (config.app_blocks || []).includes(key);
            return (
              <button
                key={key}
                type="button"
                onClick={() => toggleApp(key)}
                className={`rounded-[4px] border px-3 py-1.5 text-xs font-medium ${
                  on ? 'border-bad/50 bg-bad/15 text-bad' : 'border-line bg-canvas text-muted hover:text-ink'
                }`}
              >
                {on ? 'Blocked · ' : ''}{label}
              </button>
            );
          })}
        </div>
        {msg && <div className="font-mono text-[11px] text-ok">{msg}</div>}
      </div>

      <div className="card-flat p-4 space-y-3">
        <div className="flex flex-wrap gap-2">
          <input value={domain} onChange={(e) => setDomain(e.target.value)} placeholder="Domain to block (e.g. ads.example.com)" className="field-input h-8 flex-1 min-w-[220px] px-2.5 font-mono text-xs" />
          <input value={note} onChange={(e) => setNote(e.target.value)} placeholder="Note (optional)" className="field-input h-8 w-44 px-2.5 text-xs" />
          <button type="button" onClick={add} className="btn-cobalt flex h-8 items-center gap-1 px-3 text-xs">
            <Plus className="size-3.5" /> Block Domain
          </button>
        </div>
        <div className="divide-y divide-linesub text-xs font-mono">
          {rules.map((r) => (
            <div key={r.domain} className="flex items-center justify-between py-2">
              <div>
                <span className="text-ink">{r.domain}</span>
                {r.note && <span className="ml-2 font-sans text-muted">{r.note}</span>}
              </div>
              <button type="button" onClick={async () => { setErrMsg(''); try { await api.del(`/api/dns/${encodeURIComponent(r.domain)}`); await load(); } catch (e) { setErrMsg(String(e)); } }} className="text-dim hover:text-bad" aria-label={`Remove ${r.domain}`}>
                <Trash2 className="size-3.5" />
              </button>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
