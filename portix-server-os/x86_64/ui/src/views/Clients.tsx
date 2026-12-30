import { useEffect, useState } from 'react';
import { Activity, Download, Plus, Power, Search, ShieldAlert, Trash2 } from 'lucide-react';
import { api } from '../api';
import { Modal } from '../components/Modal';
import type { Config, ConntrackFlow, Device, VLAN } from '../types';

export function ClientsView({
  devices: rawDevices,
  config,
  onRefresh,
  onConfigToggle,
}: {
  devices: Device[];
  config: Config;
  onRefresh: () => void;
  onConfigToggle: (patch: Partial<Config>) => void;
}) {
  const devices = rawDevices || [];
  const [query, setQuery] = useState('');
  const [vlanFilter, setVlanFilter] = useState('all');
  const [statusFilter, setStatusFilter] = useState('all');
  const [selected, setSelected] = useState<Device | null>(devices[1] || devices[0] || null);
  const [draft, setDraft] = useState<Device | null>(selected);
  const [isNew, setIsNew] = useState(false);
  const [vlans, setVLANs] = useState<VLAN[]>([]);
  const [saving, setSaving] = useState(false);
  const [wolMsg, setWolMsg] = useState('');
  const [wolErr, setWolErr] = useState('');
  const [flowsOpen, setFlowsOpen] = useState(false);
  const [flows, setFlows] = useState<ConntrackFlow[]>([]);

  useEffect(() => {
    void api.get<VLAN[]>('/api/vlans').then((v) => setVLANs(v || [])).catch(() => {});
  }, []);

  useEffect(() => {
    if (isNew) return;
    if (!selected && devices.length > 0) {
      const first = devices[1] || devices[0];
      setSelected(first);
      setDraft({ ...first });
      return;
    }
    if (selected) {
      const fresh = devices.find((d) => d.mac === selected.mac);
      if (fresh) {
        setSelected(fresh);
      } else if (devices.length > 0) {
        setSelected(devices[0]);
        setDraft({ ...devices[0] });
      } else {
        setSelected(null);
        setDraft(null);
      }
    }
  }, [devices, isNew, selected?.mac]);

  const sendWoL = async (mac: string) => {
    setWolMsg('');
    setWolErr('');
    try {
      await api.post(`/api/devices/${encodeURIComponent(mac)}/wol`);
      setWolMsg(`Wake-on-LAN packet sent to ${mac}`);
      setTimeout(() => setWolMsg(''), 3000);
    } catch (e) {
      setWolErr(String(e));
    }
  };

  const openFlows = async (mac: string) => {
    setFlowsOpen(true);
    try {
      const r = await api.get<{ flows: ConntrackFlow[] }>(`/api/devices/${encodeURIComponent(mac)}/flows`);
      setFlows(r.flows || []);
    } catch {
      setFlows([]);
    }
  };

  const pick = (d: Device, createMode = false) => {
    setIsNew(createMode);
    setSelected(d);
    setDraft({ ...d });
    setWolErr('');
    setWolMsg('');
  };

  const filtered = devices.filter((d) => {
    if (query && !`${d.name} ${d.ip} ${d.mac} ${d.vendor}`.toLowerCase().includes(query.toLowerCase())) return false;
    if (vlanFilter !== 'all' && String(d.vlan_id) !== vlanFilter) return false;
    if (statusFilter === 'online' && !d.online) return false;
    if (statusFilter === 'throttled' && d.quota_state !== 'throttled') return false;
    if (statusFilter === 'blocked' && d.quota_state !== 'blocked') return false;
    return true;
  });

  const apply = async () => {
    if (!draft) return;
    setSaving(true);
    setWolErr('');
    setWolMsg('');
    try {
      await api.put(`/api/devices/${encodeURIComponent(draft.mac.trim())}`, { ...draft, mac: draft.mac.trim() });
      setIsNew(false);
      setSelected({ ...draft });
      setWolMsg(`Saved policy for ${draft.name || draft.mac}`);
      setTimeout(() => setWolMsg(''), 2500);
      onRefresh();
    } catch (e) {
      setWolErr(String(e));
    } finally {
      setSaving(false);
    }
  };

  const pauseDevice = async (minutes: number) => {
    if (!draft || draft.is_admin) return;
    setWolErr('');
    setWolMsg('');
    try {
      await api.post(`/api/devices/${encodeURIComponent(draft.mac)}/pause`, { minutes });
      const nextPause = minutes > 0 ? Math.floor(Date.now() / 1000) + minutes * 60 : 0;
      const updated = { ...draft, blocked: false, pause_until: nextPause };
      setDraft(updated);
      setSelected(updated);
      setWolMsg(minutes > 0 ? `Paused ${draft.name} for 1 hour (flows flushed).` : `Resumed ${draft.name}.`);
      onRefresh();
    } catch (e) {
      setWolErr(String(e));
    }
  };

  const exportCSV = () => {
    const csvCell = (val: unknown) => {
      const s = String(val ?? '');
      const safe = /^[=+\-@\t\r]/.test(s) ? `'${s}` : s;
      return `"${safe.replace(/"/g, '""')}"`;
    };
    const hdr = 'Name,MAC,IP,VLAN,DL_Mbps,UL_Mbps,DailyUsedMB,DailyQuotaMB,QoS,State\n';
    const rows = devices.map((d) => [d.name, d.mac, d.ip, d.vlan_id, d.dl_mbps, d.ul_mbps, d.daily_used_mb.toFixed(1), d.daily_quota_mb, d.qos_tier, d.quota_state].map(csvCell).join(',')).join('\n');
    const blob = new Blob([hdr + rows], { type: 'text/csv;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'portix-clients.csv';
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  return (
    <div className="flex flex-col gap-3 xl:flex-row">
      <div className="min-w-0 flex-1 space-y-3">
        {/* Toolbar (single crisp row at 1366px) */}
        <div className="flex flex-wrap items-center gap-1.5">
          <div className="relative flex-1 min-w-[150px]">
            <Search className="pointer-events-none absolute left-2 top-2 size-3.5 text-dim" />
            <input
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="Search host, IP, MAC…"
              className="field-input h-8 w-full pl-7 pr-2 text-xs"
            />
          </div>
          <select value={vlanFilter} onChange={(e) => setVlanFilter(e.target.value)} className="field-input h-8 px-1.5 text-xs">
            <option value="all">All VLANs</option>
            {(vlans.length > 0 ? vlans : [{ id: 1, name: 'Core LAN' } as VLAN]).map((v) => (
              <option key={v.id} value={String(v.id)}>VLAN {v.id}</option>
            ))}
          </select>
          <select value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)} className="field-input h-8 px-1.5 text-xs">
            <option value="all">All</option>
            <option value="online">Online</option>
            <option value="throttled">Throttled</option>
            <option value="blocked">Blocked</option>
          </select>
          <button
            type="button"
            onClick={() => onConfigToggle({ quarantine_unknown: !config.quarantine_unknown })}
            className={`h-8 rounded-[4px] border px-2 font-mono text-[11px] flex items-center gap-1 whitespace-nowrap ${
              config.quarantine_unknown ? 'border-warn bg-warn/10 text-warn' : 'border-line text-muted hover:text-ink'
            }`}
          >
            <ShieldAlert className="size-3.5" />
            Quarantine: {config.quarantine_unknown ? 'ON' : 'OFF'}
          </button>
          <button type="button" onClick={exportCSV} className="btn-ghost flex h-8 items-center gap-1 px-2 text-xs whitespace-nowrap">
            <Download className="size-3.5" /> CSV
          </button>
          <button
            type="button"
            onClick={() =>
              pick({
                mac: '',
                name: '',
                hostname: '',
                vendor: 'Custom',
                ip: '',
                static_ip: true,
                vlan_id: 1,
                dl_mbps: 10,
                ul_mbps: 5,
                burst_mbps: 0,
                qos_tier: 'normal',
                daily_quota_mb: 10240,
                monthly_quota_mb: 0,
                quota_action: 'throttle_1m',
                blocked: false,
                pause_until: 0,
                schedule: '',
                trusted: true,
                is_admin: false,
                online: false,
                live_down_mbps: 0,
                live_up_mbps: 0,
                daily_used_mb: 0,
                monthly_used_mb: 0,
                quota_state: 'ok',
                connections: 0,
                last_seen: 0,
              }, true)
            }
            className="btn-ghost flex h-8 items-center gap-1 px-2 text-xs whitespace-nowrap"
          >
            <Plus className="size-3.5" /> Lease
          </button>
        </div>

        {/* Dense Enterprise Table */}
        <div className="card-flat overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-line font-mono text-[10px] uppercase text-dim">
                <th className="py-2 pl-2.5 pr-1 font-medium">St</th>
                <th className="py-2 pr-2 font-medium">Device / MAC</th>
                <th className="py-2 pr-2 font-medium whitespace-nowrap">IP</th>
                <th className="py-2 pr-2 font-medium whitespace-nowrap">VLAN</th>
                <th className="py-2 pr-2 font-medium whitespace-nowrap">↓ / ↑ Mbps</th>
                <th className="py-2 pr-2 font-medium whitespace-nowrap">Limit / QoS</th>
                <th className="py-2 pr-2.5 font-medium whitespace-nowrap">Daily Quota</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-linesub">
              {filtered.length === 0 && (
                <tr>
                  <td colSpan={7} className="py-8 text-center font-mono text-xs text-dim">
                    No clients yet — click &ldquo;+ Lease&rdquo; to add a static reservation or enable a Gateway mode.
                  </td>
                </tr>
              )}
              {filtered.map((d) => {
                const isSel = selected?.mac === d.mac;
                const dot = d.quota_state === 'blocked' ? 'bg-bad' : d.quota_state === 'throttled' || d.quota_state === 'warn' ? 'bg-warn' : d.online ? 'bg-ok' : 'bg-dim';
                const qPct = d.daily_quota_mb > 0 ? Math.min(100, (d.daily_used_mb / d.daily_quota_mb) * 100) : 0;
                const qBar = qPct >= 95 ? 'bg-bad' : qPct >= 75 ? 'bg-warn' : 'bg-cobalt';
                return (
                  <tr
                    key={d.mac}
                    onClick={() => pick(d)}
                    className={`cursor-pointer ${isSel ? 'bg-elevated' : 'hover:bg-elevated/60'}`}
                  >
                    <td className="py-2 pl-2.5 pr-1">
                      <span className={`inline-block size-2 rounded-full ${dot}`} />
                    </td>
                    <td className="py-2 pr-2">
                      <div className="font-medium text-ink whitespace-nowrap">{d.name || d.hostname || 'Unnamed'}</div>
                      <div className="font-mono text-[10px] text-dim whitespace-nowrap">
                        {d.mac.toUpperCase()}
                      </div>
                    </td>
                    <td className="py-2 pr-2 font-mono tabular-nums whitespace-nowrap">
                      <div className="text-ink text-[11px]">{d.ip}</div>
                      {d.is_admin ? (
                        <span className="rounded bg-cobalt/15 px-1 text-[9px] text-cobalt">ADMIN</span>
                      ) : d.static_ip ? (
                        <span className="rounded border border-line px-1 text-[9px] text-muted">STATIC</span>
                      ) : null}
                    </td>
                    <td className="py-2 pr-2 font-mono text-[11px] text-muted whitespace-nowrap">V{d.vlan_id}</td>
                    <td className="py-2 pr-2 font-mono text-[11px] tabular-nums whitespace-nowrap">
                      <span className="text-ink">{d.live_down_mbps.toFixed(1)}</span>{' '}
                      <span className="text-dim">/ {d.live_up_mbps.toFixed(1)}</span>
                    </td>
                    <td className="py-2 pr-2 font-mono text-[11px] whitespace-nowrap">
                      <div>
                        {d.quota_state === 'blocked' ? (
                          <span className="text-bad">Blocked</span>
                        ) : d.quota_state === 'throttled' ? (
                          <span className="text-warn">Throttled 1M</span>
                        ) : d.dl_mbps > 0 || d.ul_mbps > 0 ? (
                          <span className="text-ink">{d.dl_mbps || '∞'}/{d.ul_mbps || '∞'}M</span>
                        ) : (
                          <span className="text-muted">Unlim</span>
                        )}
                      </div>
                      <div className="text-[9px] capitalize text-dim">{d.qos_tier}</div>
                    </td>
                    <td className="py-2 pr-2.5 min-w-[116px]">
                      <div className="flex justify-between font-mono text-[10px] tabular-nums whitespace-nowrap">
                        <span className={qPct >= 100 ? 'text-bad' : 'text-ink'}>{(d.daily_used_mb / 1024).toFixed(1)}G</span>
                        <span className="text-dim">{d.daily_quota_mb > 0 ? `/ ${(d.daily_quota_mb / 1024).toFixed(0)}G` : '/ ∞'}</span>
                      </div>
                      <div className="mt-1 h-1 w-full rounded bg-canvas">
                        <div className={`h-1 rounded ${qBar}`} style={{ width: `${qPct}%` }} />
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </div>

      {/* Docked Right-Hand Policy Inspector Drawer */}
      {draft && (
        <aside className="card-flat w-full shrink-0 space-y-3.5 p-3.5 xl:w-[292px]">
          <div className="flex items-start justify-between border-b border-linesub pb-3">
            <div className="w-full pr-2">
              <div className="font-mono text-[10px] uppercase text-dim">Client Policy Inspector</div>
              <input
                value={draft.name}
                onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                placeholder="Device name"
                className="field-input mt-1 h-8 w-full px-2 text-sm font-medium"
              />
              {isNew ? (
                <div className="mt-1.5 font-mono text-[10px]">
                  <input
                    value={draft.mac}
                    onChange={(e) => setDraft({ ...draft, mac: e.target.value })}
                    placeholder="MAC e.g. aa:bb:cc:dd:ee:ff"
                    className="field-input h-7 w-full px-2 font-mono text-[11px]"
                  />
                </div>
              ) : (
                <div className="mt-1.5 flex items-center justify-between font-mono text-[10px] text-dim">
                  <span>MAC: {draft.mac.toUpperCase()}</span>
                  <label className="flex items-center gap-1.5 text-muted">
                    <input type="checkbox" checked={draft.static_ip} onChange={(e) => setDraft({ ...draft, static_ip: e.target.checked })} />
                    Static IP
                  </label>
                </div>
              )}
              <div className="mt-2 grid grid-cols-3 gap-1.5">
                <label className="col-span-2 text-[10px] text-muted">
                  IPv4 Address
                  <input
                    value={draft.ip}
                    onChange={(e) => setDraft({ ...draft, ip: e.target.value })}
                    placeholder="192.168.1.50"
                    className="field-input mt-0.5 h-7 w-full px-2 font-mono text-[11px]"
                  />
                </label>
                <label className="text-[10px] text-muted">
                  VLAN
                  <select
                    value={draft.vlan_id}
                    onChange={(e) => setDraft({ ...draft, vlan_id: Number(e.target.value) })}
                    className="field-input mt-0.5 h-7 w-full px-1 font-mono text-[11px]"
                  >
                    {(vlans.length > 0 ? vlans : [{ id: 1, name: 'Core LAN' } as VLAN]).map((v) => (
                      <option key={v.id} value={v.id}>V{v.id}</option>
                    ))}
                  </select>
                </label>
              </div>
            </div>
            <span className="rounded border border-line px-1.5 py-0.5 text-[10px] text-muted">{draft.vendor}</span>
          </div>

          <div className="space-y-2.5">
            <div className="flex items-center justify-between">
              <span className="text-xs font-medium text-ink">Bandwidth Cap</span>
              <span className="font-mono text-[10px] text-dim">HTB / FQ-CoDel</span>
            </div>
            <div className="grid grid-cols-3 gap-2">
              <label className="text-[10px] text-muted">
                DL (Mbps)
                <input
                  data-osk="num"
                  inputMode="numeric"
                  type="number"
                  value={draft.dl_mbps}
                  onChange={(e) => setDraft({ ...draft, dl_mbps: Number(e.target.value) })}
                  className="field-input mt-1 h-8 w-full px-2 font-mono text-xs tabular-nums"
                />
              </label>
              <label className="text-[10px] text-muted">
                UL (Mbps)
                <input
                  data-osk="num"
                  inputMode="numeric"
                  type="number"
                  value={draft.ul_mbps}
                  onChange={(e) => setDraft({ ...draft, ul_mbps: Number(e.target.value) })}
                  className="field-input mt-1 h-8 w-full px-2 font-mono text-xs tabular-nums"
                />
              </label>
              <label className="text-[10px] text-muted">
                Burst
                <input
                  data-osk="num"
                  inputMode="numeric"
                  type="number"
                  value={draft.burst_mbps}
                  onChange={(e) => setDraft({ ...draft, burst_mbps: Number(e.target.value) })}
                  className="field-input mt-1 h-8 w-full px-2 font-mono text-xs tabular-nums"
                />
              </label>
            </div>
            <div className="grid grid-cols-6 gap-1">
              {[1, 5, 15, 25, 50, 0].map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => setDraft({ ...draft, dl_mbps: m, ul_mbps: m === 0 ? 0 : Math.max(1, Math.round(m / 2)) })}
                  className={`rounded-[4px] border py-1 font-mono text-[10px] ${
                    draft.dl_mbps === m ? 'border-cobalt bg-cobalt text-white' : 'border-line text-muted hover:text-ink'
                  }`}
                >
                  {m === 0 ? 'Unl' : `${m}M`}
                </button>
              ))}
            </div>
          </div>

          <div className="space-y-2 border-t border-linesub pt-3">
            <span className="text-xs font-medium text-ink">Data Quota</span>
            <div className="grid grid-cols-2 gap-2">
              <label className="text-[10px] text-muted">
                Daily Limit (GB)
                <input
                  data-osk="num"
                  inputMode="decimal"
                  type="number"
                  min="0"
                  step="0.5"
                  value={Number((draft.daily_quota_mb / 1024).toFixed(2))}
                  onChange={(e) => setDraft({ ...draft, daily_quota_mb: Math.max(0, Math.round(Number(e.target.value || 0) * 1024)) })}
                  className="field-input mt-1 h-8 w-full px-2 font-mono text-xs tabular-nums"
                />
              </label>
              <label className="text-[10px] text-muted">
                Monthly Limit (GB)
                <input
                  data-osk="num"
                  inputMode="decimal"
                  type="number"
                  min="0"
                  step="0.5"
                  value={Number((draft.monthly_quota_mb / 1024).toFixed(2))}
                  onChange={(e) => setDraft({ ...draft, monthly_quota_mb: Math.max(0, Math.round(Number(e.target.value || 0) * 1024)) })}
                  className="field-input mt-1 h-8 w-full px-2 font-mono text-xs tabular-nums"
                />
              </label>
            </div>
            <select
              value={draft.quota_action}
              onChange={(e) => setDraft({ ...draft, quota_action: e.target.value as Device['quota_action'] })}
              className="field-input h-8 w-full px-2 text-xs"
            >
              <option value="throttle_1m">Action: Throttle to 1 Mbps</option>
              <option value="block">Action: Block Internet</option>
              <option value="alert">Action: Alert Only</option>
            </select>
          </div>

          <div className="space-y-2 border-t border-linesub pt-3">
            <span className="text-xs font-medium text-ink">QoS Priority</span>
            <div className="grid grid-cols-4 gap-1">
              {(['high', 'normal', 'low', 'bulk'] as const).map((q) => (
                <button
                  key={q}
                  type="button"
                  onClick={() => setDraft({ ...draft, qos_tier: q })}
                  className={`rounded-[4px] border py-1.5 text-[11px] capitalize ${
                    draft.qos_tier === q ? 'border-cobalt bg-cobalt text-white' : 'border-line text-muted hover:text-ink'
                  }`}
                >
                  {q}
                </button>
              ))}
            </div>
          </div>

          <div className="space-y-2 border-t border-linesub pt-3">
            <span className="text-xs font-medium text-ink">Firewall Access & Schedule</span>
            <div className="grid grid-cols-3 gap-1">
              <button
                type="button"
                onClick={() => setDraft({ ...draft, blocked: false, pause_until: 0 })}
                className={`rounded-[4px] border py-1.5 text-[11px] ${!draft.blocked && draft.pause_until <= Date.now() / 1000 ? 'border-cobalt bg-cobalt text-white' : 'border-line text-muted'}`}
              >
                Allow
              </button>
              <button
                type="button"
                disabled={draft.is_admin}
                onClick={() => void pauseDevice(60)}
                className={`rounded-[4px] border py-1.5 text-[11px] ${!draft.blocked && draft.pause_until > Date.now() / 1000 ? 'border-warn bg-warn/15 text-warn' : 'border-line text-muted'}`}
              >
                Pause 1h
              </button>
              <button
                type="button"
                disabled={draft.is_admin}
                onClick={() => setDraft({ ...draft, blocked: true })}
                className={`rounded-[4px] border py-1.5 text-[11px] ${draft.blocked ? 'border-bad bg-bad/15 text-bad' : 'border-line text-muted'}`}
              >
                Block
              </button>
            </div>
            <label className="block text-[10px] text-muted">
              Block Schedule (HH:MM-HH:MM)
              <input
                value={draft.schedule}
                onChange={(e) => setDraft({ ...draft, schedule: e.target.value })}
                placeholder="e.g. 23:00-06:00"
                className="field-input mt-1 h-8 w-full px-2 font-mono text-xs"
              />
            </label>
          </div>

          <div className="flex items-center gap-1.5 border-t border-linesub pt-3">
            <button type="button" onClick={() => sendWoL(draft.mac)} className="btn-ghost flex h-8 flex-1 items-center justify-center gap-1 text-[11px]">
              <Power className="size-3.5 text-ok" /> Wake-on-LAN
            </button>
            <button type="button" onClick={() => openFlows(draft.mac)} className="btn-ghost flex h-8 flex-1 items-center justify-center gap-1 text-[11px]">
              <Activity className="size-3.5 text-cobalt" /> Live Flows
            </button>
          </div>
          {wolErr && <div className="font-mono text-[10px] text-bad">{wolErr}</div>}
          {wolMsg && <div className="font-mono text-[10px] text-ok">{wolMsg}</div>}

          <div className="flex items-center gap-2 border-t border-linesub pt-3">
            {!isNew && !draft.is_admin && (
              <button
                type="button"
                onClick={async () => {
                  if (!window.confirm(`Delete device "${draft.name || draft.mac}"?`)) return;
                  try {
                    await api.del(`/api/devices/${encodeURIComponent(draft.mac)}`);
                    setSelected(null);
                    setDraft(null);
                    onRefresh();
                  } catch (e) { setWolErr(String(e)); }
                }}
                className="btn-ghost flex h-9 items-center justify-center px-2.5 text-bad hover:bg-bad/10"
                aria-label="Delete device"
              >
                <Trash2 className="size-3.5" />
              </button>
            )}
            <button type="button" onClick={() => { if (isNew) { setIsNew(false); const next = devices[0] || null; setSelected(next); setDraft(next ? { ...next } : null); } else if (selected) { setDraft({ ...selected }); } }} className="btn-ghost h-9 flex-1 text-xs">
              Discard
            </button>
            <button type="button" disabled={saving} onClick={apply} className="btn-cobalt h-9 flex-[2] text-xs">
              {saving ? 'Applying...' : isNew ? 'Save Lease' : 'Apply Policy'}
            </button>
          </div>
        </aside>
      )}

      <Modal open={flowsOpen} title={`Live Connections — ${draft?.name || draft?.ip || ''}`} onClose={() => setFlowsOpen(false)} width="max-w-xl">
        <div className="max-h-[340px] space-y-1.5 overflow-y-auto font-mono text-[11px]">
          {flows.length === 0 ? (
            <div className="py-6 text-center text-dim">No active tracked flows for this device.</div>
          ) : (
            flows.map((f, idx) => (
              <div key={`${f.dst}-${f.dport}-${idx}`} className="flex items-center justify-between gap-2 rounded border border-line bg-canvas px-2.5 py-1.5">
                <div className="min-w-0">
                  <span className="mr-2 uppercase text-cobalt">{f.proto}</span>
                  <span className="text-ink">{f.dst}:{f.dport}</span>
                  <span className="ml-2 text-[10px] text-dim">{f.state} · {(f.bytes / 1024).toFixed(0)} KB</span>
                </div>
                <button
                  type="button"
                  onClick={async () => {
                    try {
                      await api.post('/api/flows/kill', { src: f.src, dst: f.dst });
                      setFlows((cur) => cur.filter((_, j) => j !== idx));
                    } catch (e) {
                      setWolErr(String(e));
                    }
                  }}
                  className="text-dim hover:text-bad"
                  aria-label="Kill flow"
                >
                  <Trash2 className="size-3.5" />
                </button>
              </div>
            ))
          )}
        </div>
      </Modal>
    </div>
  );
}
