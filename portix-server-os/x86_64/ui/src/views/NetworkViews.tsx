import { useEffect, useRef, useState } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import { api, errText, fmtBytes } from '../api';
import type { Config, Device, DNSRule, IFaceStat, VLAN } from '../types';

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
          {list.length === 0 && (
            <tr>
              <td colSpan={7} className="py-8 text-center text-xs text-dim">
                No network interfaces reported yet.
              </td>
            </tr>
          )}
          {list.map((i) => (
            <tr key={i.name}>
              <td className="flex items-center gap-2 whitespace-nowrap py-3 pl-4 pr-3 font-semibold text-ink">
                <span className={`size-2 shrink-0 rounded-full ${i.up ? 'bg-ok' : 'bg-dim'}`} />
                {i.name}
              </td>
              <td className="whitespace-nowrap py-3 pr-3 text-muted">{i.role}</td>
              <td className="whitespace-nowrap py-3 pr-3">
                <div className="text-ink">{i.ip || '—'}</div>
                <div className="text-[10px] text-dim">{i.mac || 'virtual'}</div>
              </td>
              <td className="whitespace-nowrap py-3 pr-3 text-muted">{i.speed || '—'} {i.duplex && i.duplex !== '—' ? `· ${i.duplex}` : ''}</td>
              <td className="whitespace-nowrap py-3 pr-3 text-muted">{i.driver || '—'}</td>
              <td className="whitespace-nowrap py-3 pr-3 tabular-nums text-muted">{fmtBytes(i.rx_bytes)} / {fmtBytes(i.tx_bytes)}</td>
              <td className="whitespace-nowrap py-3 pr-4 tabular-nums">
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
  const [vlans, setVlans] = useState<VLAN[]>([]);
  const [vlanErr, setVlanErr] = useState('');

  useEffect(() => {
    void api.get<VLAN[]>('/api/vlans')
      .then((v) => { setVlans(v || []); setVlanErr(''); })
      .catch((e) => setVlanErr(errText(e)));
  }, []);

  const displayVLANs = vlans.length > 0 ? vlans : [
    { id: 1, name: 'Core LAN', parent: config.lan_iface, cidr: config.lan_cidr, dhcp_start: '', dhcp_end: '', isolated: false, rate_mbps: 0, enabled: true },
  ];
  const nodeCount = displayVLANs.length;
  const height = Math.max(240, nodeCount * 74 + 44);
  const midY = height / 2;
  const palette = ['rgb(var(--accent-ok-rgb))', 'rgb(var(--accent-cobalt-rgb))', 'rgb(var(--accent-warn-rgb))'];

  return (
    <div className="card-flat p-4 sm:p-6">
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-sm font-semibold text-ink">Network Topology — {config.mode}</h2>
          <p className="text-xs text-muted">
            {config.mode === 'single-nic-gw'
              ? `Single-NIC DHCP Gateway: ISP Router (${config.upstream_gw || 'auto'}) DHCP OFF → ${hostname} (${config.lan_ip || 'LAN'}) shapes all traffic.`
              : config.mode === 'dual-nic-gw'
              ? `Dual-NIC Inline Router: WAN (${config.wan_iface || '—'}) → NAT + SQM + ACL → LAN (${config.lan_iface || '—'}).`
              : 'Host Only Mode: PortixOS filters inbound traffic to itself (switch to Single-NIC or Dual-NIC GW to shape LAN devices).'}
          </p>
        </div>
      </div>
      {vlanErr && <div className="mb-3 rounded border border-warn/40 bg-warn/10 px-3 py-2 text-xs text-warn">VLAN data unavailable: {vlanErr}</div>}
      <div className="overflow-x-auto rounded border border-line bg-canvas p-3 sm:p-6">
        <svg viewBox={`0 0 880 ${height}`} className="w-full min-w-[600px] max-h-[380px]" role="img" aria-label={`Network topology diagram for ${hostname} in ${config.mode} mode`}>
          <line x1="140" y1={midY} x2="280" y2={midY} stroke="rgb(var(--accent-cobalt-rgb))" strokeWidth="2" />
          {displayVLANs.map((v, idx) => {
            const boxY = 26 + idx * 74;
            const cy = boxY + 28;
            const col = palette[idx % palette.length];
            const cnt = clients.filter((c) => c.vlan_id === v.id).length;
            const flags = [
              `${cnt} ${cnt === 1 ? 'device' : 'devices'}`,
              v.isolated ? 'Isolated' : 'Core',
              v.rate_mbps > 0 ? `${v.rate_mbps}M cap` : '',
              !v.enabled ? 'OFF' : '',
            ].filter(Boolean).join(' · ');
            return (
              <g key={v.id}>
                <line x1="470" y1={midY} x2="610" y2={cy} stroke={col} strokeWidth="1.5" opacity={v.enabled ? 1 : 0.45} />
                <rect x="610" y={boxY} width="246" height="56" rx="6" fill="var(--bg-card)" stroke="var(--border-hairline)" />
                <circle cx="626" cy={cy} r="4" fill={col} />
                <text x="640" y={boxY + 24} fill="var(--text-primary)" fontSize="12" fontWeight="500">
                  VLAN {v.id} · {v.name}
                </text>
                <text x="640" y={boxY + 42} fill="var(--text-secondary)" fontSize="10" fontFamily="JetBrains Mono">
                  {flags}
                </text>
              </g>
            );
          })}

          <rect x="20" y={midY - 35} width="120" height="70" rx="6" fill="var(--bg-card)" stroke="var(--border-hairline)" />
          <text x="80" y={midY - 5} fill="var(--text-primary)" textAnchor="middle" fontSize="12" fontWeight="600">ISP / WAN</text>
          <text x="80" y={midY + 15} fill="var(--text-secondary)" textAnchor="middle" fontSize="10" fontFamily="JetBrains Mono">
            {config.upstream_gw || config.wan_iface || 'auto'}
          </text>

          <rect x="280" y={midY - 48} width="190" height="96" rx="6" fill="var(--bg-card)" stroke="rgb(var(--accent-cobalt-rgb))" strokeWidth="1.5" />
          <text x="375" y={midY - 16} fill="var(--text-primary)" textAnchor="middle" fontSize="13" fontWeight="600">{hostname}</text>
          <text x="375" y={midY + 4} fill="rgb(var(--accent-cobalt-rgb))" textAnchor="middle" fontSize="10" fontFamily="JetBrains Mono">{config.mode}</text>
          <text x="375" y={midY + 24} fill="var(--text-secondary)" textAnchor="middle" fontSize="10" fontFamily="JetBrains Mono">
            {config.lan_ip || '—'} · {config.global_dl_mbps}/{config.global_ul_mbps}M
          </text>
        </svg>
      </div>
    </div>
  );
}

export function QoSView({ config, devices: rawDevices, onSave }: { config: Config; devices: Device[]; onSave: (c: Config) => Promise<void> | void }) {
  const devices = rawDevices || [];
  const [dl, setDl] = useState(config.global_dl_mbps);
  const [ul, setUl] = useState(config.global_ul_mbps);
  const [saving, setSaving] = useState(false);
  const [okMsg, setOkMsg] = useState('');
  const [errMsg, setErrMsg] = useState('');

  useEffect(() => {
    setDl(config.global_dl_mbps);
    setUl(config.global_ul_mbps);
  }, [config.global_dl_mbps, config.global_ul_mbps]);

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setOkMsg('');
    setErrMsg('');
    if (!Number.isFinite(dl) || !Number.isFinite(ul) || dl < 1 || ul < 1 || dl > 100000 || ul > 100000) {
      setErrMsg('Download and upload ceilings must be between 1 and 100,000 Mbps.');
      return;
    }
    setSaving(true);
    try {
      await onSave({ ...config, global_dl_mbps: Math.round(dl), global_ul_mbps: Math.round(ul) });
      setOkMsg(`Saved global ceiling (${Math.round(dl)} / ${Math.round(ul)} Mbps).`);
    } catch (ex) {
      setErrMsg(errText(ex));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="space-y-3">
      <form className="card-flat p-4" onSubmit={(e) => void handleSave(e)}>
        <h2 className="text-sm font-semibold text-ink">Global WAN SQM / HTB Ceiling</h2>
        <p className="mt-0.5 text-xs text-muted">Set slightly below ISP line speed to eliminate bufferbloat via FQ-CoDel.</p>
        <div className="mt-4 flex flex-wrap items-end gap-3">
          <label className="text-xs text-muted">
            Download (Mbps)
            <input
              data-osk="num"
              inputMode="numeric"
              type="number"
              min={1}
              max={100000}
              value={dl}
              onChange={(e) => setDl(Number(e.target.value))}
              className="field-input mt-1 block h-9 w-32 px-2.5 font-mono"
            />
          </label>
          <label className="text-xs text-muted">
            Upload (Mbps)
            <input
              data-osk="num"
              inputMode="numeric"
              type="number"
              min={1}
              max={100000}
              value={ul}
              onChange={(e) => setUl(Number(e.target.value))}
              className="field-input mt-1 block h-9 w-32 px-2.5 font-mono"
            />
          </label>
          <button type="submit" disabled={saving} className="btn-cobalt h-9 px-4 text-xs">
            {saving ? 'Saving...' : 'Save Global Cap'}
          </button>
        </div>
        {errMsg && <div className="mt-3 rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{errMsg}</div>}
        {okMsg && <div className="mt-3 rounded border border-ok/40 bg-ok/10 px-3 py-2 text-xs text-ok">{okMsg}</div>}
      </form>

      <div className="card-flat p-4">
        <h3 className="mb-3 font-mono text-xs font-semibold uppercase text-dim">Per-Device Allocation (HTB Classes)</h3>
        {devices.length === 0 ? (
          <div className="py-4 text-center font-mono text-xs text-dim">No clients registered yet.</div>
        ) : (
          <div className="space-y-2.5">
            {devices.map((d) => {
              const eff = d.dl_mbps > 0 ? d.dl_mbps : dl;
              const pct = Math.min(100, (eff / Math.max(1, dl)) * 100);
              return (
                <div key={d.mac} className="space-y-1">
                  <div className="flex flex-wrap justify-between gap-1 font-mono text-xs">
                    <span className="font-sans text-ink">{d.name || d.mac} <span className="text-dim">({d.qos_tier})</span></span>
                    <span className="text-muted">{d.dl_mbps > 0 ? `${d.dl_mbps}/${d.ul_mbps} Mbps` : `Shared (${dl}M max)`}</span>
                  </div>
                  <div className="h-1.5 w-full rounded bg-elevated">
                    <div className={`h-1.5 rounded ${d.quota_state === 'throttled' ? 'bg-warn' : d.blocked ? 'bg-bad' : 'bg-cobalt'}`} style={{ width: `${d.blocked ? 0 : pct}%` }} />
                  </div>
                </div>
              );
            })}
          </div>
        )}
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
  const [pausing, setPausing] = useState(false);
  const [adding, setAdding] = useState(false);
  const [msg, setMsg] = useState('');
  const [errMsg, setErrMsg] = useState('');
  const resyncRef = useRef(false);

  const load = async () => {
    try {
      const [rs, ab] = await Promise.all([
        api.get<DNSRule[]>('/api/dns'),
        api.get<{ status: { entry_count: number; paused: boolean; pause_seconds: number } }>('/api/adblock'),
      ]);
      setRules(rs || []);
      setAdStatus(ab.status);
      resyncRef.current = false;
    } catch (e) {
      setErrMsg(errText(e));
    }
  };

  useEffect(() => {
    void load();
    const id = setInterval(() => {
      setAdStatus((cur) => {
        if (!cur || !cur.paused) return cur;
        const next = Math.max(0, cur.pause_seconds - 1);
        if (next === 0 && !resyncRef.current) {
          resyncRef.current = true;
          void load();
        }
        return { ...cur, pause_seconds: next, paused: next > 0 };
      });
    }, 1000);
    return () => clearInterval(id);
  }, []);

  const add = async (e: React.FormEvent) => {
    e.preventDefault();
    const clean = domain.trim();
    if (!clean) return;
    setAdding(true);
    setMsg('');
    setErrMsg('');
    try {
      await api.post('/api/dns', { domain: clean, action: 'block', note: note.trim(), enabled: true });
      setDomain('');
      setNote('');
      setMsg(`Blocked ${clean}.`);
      await load();
    } catch (ex) {
      setErrMsg(errText(ex));
    } finally {
      setAdding(false);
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
          <h2 className="text-sm font-semibold text-ink">DNS Filtering, Ad-Block &amp; App Blocker</h2>
          <p className="text-xs text-muted">
            {adStatus ? `${adStatus.entry_count.toLocaleString()} domains in blocklist` : 'Served via dnsmasq on Gateway modes'}
            {adStatus?.paused ? ` · PAUSED (${Math.ceil(adStatus.pause_seconds / 60)}m left)` : ''}
          </p>
        </div>
        <div className="flex flex-wrap gap-1.5">
          <button
            type="button"
            disabled={pausing}
            onClick={async () => {
              setPausing(true);
              setErrMsg('');
              setMsg('');
              try {
                await api.post('/api/adblock/pause', { minutes: adStatus?.paused ? 0 : 10 });
                setMsg(adStatus?.paused ? 'Ad-Block resumed.' : 'Ad-Block paused for 10 minutes.');
                await load();
              } catch (e) {
                setErrMsg(errText(e));
              } finally {
                setPausing(false);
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
              setErrMsg('');
              try {
                const r = await api.post<{ entry_count: number }>('/api/adblock/update', {});
                setMsg(`Updated blocklist (${r.entry_count.toLocaleString()} domains).`);
                await load();
              } catch (e) {
                setErrMsg(errText(e));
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
            className={`h-8 rounded-[4px] border px-3 font-mono text-xs ${config.dns_adblock ? 'border-ok/40 bg-ok/10 text-ok' : 'border-line text-muted'}`}
          >
            Ad-Block: {config.dns_adblock ? 'ON' : 'OFF'}
          </button>
        </div>
      </div>

      {errMsg && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{errMsg}</div>}
      {msg && <div className="rounded border border-ok/40 bg-ok/10 px-3 py-2 text-xs text-ok">{msg}</div>}

      {/* One-Tap App / Category Blocking & SafeSearch */}
      <div className="card-flat space-y-2.5 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-dim">One-Tap App Blocking &amp; SafeSearch</h3>
          <button
            type="button"
            onClick={() => onConfigToggle({ safe_search: !config.safe_search })}
            className={`h-8 rounded-[4px] border px-2.5 font-mono text-[11px] ${config.safe_search ? 'border-ok/40 bg-ok/10 text-ok' : 'border-line text-muted'}`}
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
                aria-pressed={on}
                onClick={() => toggleApp(key)}
                className={`h-8 rounded-[4px] border px-3 text-xs font-medium ${
                  on ? 'border-bad/50 bg-bad/15 text-bad' : 'border-line bg-canvas text-muted hover:text-ink'
                }`}
              >
                {on ? 'Blocked · ' : ''}{label}
              </button>
            );
          })}
        </div>
      </div>

      <div className="card-flat space-y-3 p-4">
        <form className="flex flex-wrap gap-2" onSubmit={(e) => void add(e)}>
          <input
            value={domain}
            onChange={(e) => setDomain(e.target.value)}
            placeholder="Domain to block (e.g. ads.example.com)"
            aria-label="Domain to block"
            className="field-input h-8 min-w-[200px] flex-1 px-2.5 font-mono text-xs"
          />
          <input
            value={note}
            onChange={(e) => setNote(e.target.value)}
            placeholder="Note (optional)"
            aria-label="Block rule note"
            className="field-input h-8 w-full px-2.5 text-xs sm:w-44"
          />
          <button type="submit" disabled={adding || !domain.trim()} className="btn-cobalt flex h-8 items-center gap-1 px-3 text-xs">
            <Plus className="size-3.5" /> {adding ? 'Adding...' : 'Block Domain'}
          </button>
        </form>
        <div className="divide-y divide-linesub font-mono text-xs">
          {rules.length === 0 && (
            <div className="py-4 text-center text-dim">No custom DNS rules yet.</div>
          )}
          {rules.map((r) => (
            <div key={r.domain} className="flex items-center justify-between gap-2 py-2">
              <div className="min-w-0">
                <span className={`rounded border px-1 py-0.5 text-[9px] uppercase mr-2 ${r.action === 'allow' ? 'border-ok/40 bg-ok/10 text-ok' : 'border-bad/40 bg-bad/10 text-bad'}`}>
                  {r.action || 'block'}
                </span>
                <span className="break-all text-ink">{r.domain}</span>
                {r.note && <span className="ml-2 font-sans text-muted">{r.note}</span>}
              </div>
              <button
                type="button"
                onClick={async () => {
                  setErrMsg('');
                  setMsg('');
                  try {
                    await api.del(`/api/dns/${encodeURIComponent(r.domain)}`);
                    await load();
                  } catch (e) {
                    setErrMsg(errText(e));
                  }
                }}
                className="flex h-8 w-8 shrink-0 items-center justify-center rounded text-dim hover:bg-bad/10 hover:text-bad"
                aria-label={`Remove ${r.domain}`}
              >
                <Trash2 className="size-3.5" />
              </button>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
