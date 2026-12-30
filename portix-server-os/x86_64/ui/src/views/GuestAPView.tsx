import { useCallback, useEffect, useState } from 'react';
import { Check, Radio, RefreshCw, Shield, X } from 'lucide-react';
import { api } from '../api';
import type { APCapability, GuestConfig, GuestSession, NICCandidate } from '../types';

export function GuestAPView() {
  const [cfg, setCfg] = useState<GuestConfig | null>(null);
  const [cap, setCap] = useState<APCapability | null>(null);
  const [nics, setNics] = useState<NICCandidate[]>([]);
  const [sessions, setSessions] = useState<GuestSession[]>([]);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);

  const load = useCallback(async (syncConfig = true) => {
    try {
      const r = await api.get<{ config: GuestConfig; capability: APCapability; sessions: GuestSession[] }>('/api/guest');
      if (syncConfig) setCfg(r.config);
      setCap(r.capability);
      setSessions(r.sessions || []);
      if (syncConfig) {
        api.get<NICCandidate[]>('/api/netctl/nics').then((n) => setNics(n || [])).catch(() => {});
      }
    } catch (e) {
      setErr(String(e));
    }
  }, []);

  useEffect(() => {
    void load(true);
    const id = setInterval(() => void load(false), 5000);
    return () => clearInterval(id);
  }, [load]);

  const save = async () => {
    if (!cfg) return;
    setBusy(true);
    setErr('');
    setMsg('');
    try {
      await api.put('/api/guest/config', cfg);
      setMsg(cfg.enabled ? `Guest AP "${cfg.ssid}" saved & captive portal active on :8088.` : 'Guest AP disabled.');
      await load();
    } catch (e) {
      setErr(String(e));
    } finally {
      setBusy(false);
    }
  };

  const act = async (id: number, action: 'approve' | 'deny' | 'kick') => {
    setBusy(true);
    setErr('');
    try {
      await api.post(`/api/guest/${id}/${action}`);
      await load(false);
    } catch (e) {
      setErr(String(e));
    } finally {
      setBusy(false);
    }
  };

  if (!cfg) return <div className="py-6 font-mono text-xs text-muted">Loading Guest AP settings...</div>;

  const pending = sessions.filter((s) => s.status === 'pending');
  const active = sessions.filter((s) => s.status === 'active');

  return (
    <div className="space-y-4">
      {/* Hardware AP Capability Banner */}
      {cap && (
        <div className={`card-flat flex items-start gap-2.5 p-3.5 text-xs ${
          cap.supported ? 'border-ok/30 bg-ok/5 text-ink' : 'border-warn/40 bg-warn/10 text-warn'
        }`}>
          <Radio className="mt-0.5 size-4 shrink-0 text-cobalt" />
          <div className="flex-1">
            <div className="font-medium">
              Wi-Fi Hardware Check ({cap.iface || 'none'} · {cap.driver || 'unknown'}) — {cap.supported ? (cap.concurrent_sta_ap ? 'STA + AP Supported' : 'AP Mode Supported (Single-Mode)') : 'AP Mode Not Advertised'}
            </div>
            <div className="mt-0.5 text-muted">{cap.message}</div>
          </div>
          <button type="button" onClick={() => void load(true)} className="btn-ghost flex h-7 items-center gap-1 px-2 text-[11px]">
            <RefreshCw className="size-3" /> Refresh
          </button>
        </div>
      )}

      {/* Pending Approvals */}
      {pending.length > 0 && (
        <div className="card-flat space-y-2 border-warn/40 p-4">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-warn">Waiting for Approval ({pending.length})</h3>
          {pending.map((g) => (
            <div key={g.id} className="flex flex-wrap items-center justify-between gap-2 rounded-[4px] border border-line bg-canvas p-2.5 text-xs">
              <div>
                <div className="font-semibold text-ink">{g.name} <span className="font-mono text-[11px] text-dim">· {g.ip}</span></div>
                <div className="text-muted">Reason: {g.reason}</div>
              </div>
              <div className="flex gap-1.5">
                <button type="button" onClick={() => act(g.id, 'approve')} className="btn-cobalt flex h-7 items-center gap-1 px-2.5 text-[11px]">
                  <Check className="size-3" /> Approve
                </button>
                <button type="button" onClick={() => act(g.id, 'deny')} className="btn-ghost flex h-7 items-center gap-1 px-2.5 text-[11px] text-bad">
                  <X className="size-3" /> Deny
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      {/* AP & Captive Portal Settings */}
      <div className="card-flat space-y-4 p-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="flex items-center gap-2 text-sm font-semibold text-ink">
              <Shield className="size-4 text-cobalt" /> Guest Open Wi-Fi AP & Captive Portal
            </h3>
            <p className="text-xs text-muted">Isolated 192.168.77.x subnet (ap_isolate=1). Guests enter Name + Reason on port :8088 — never see your LAN or :8443 admin.</p>
          </div>
          <label className="flex items-center gap-2 font-mono text-xs text-ink">
            <input type="checkbox" checked={cfg.enabled} onChange={(e) => setCfg({ ...cfg, enabled: e.target.checked })} />
            {cfg.enabled ? 'ENABLED' : 'DISABLED'}
          </label>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <label className="space-y-1 text-xs">
            <span className="text-muted">Open Guest SSID</span>
            <input value={cfg.ssid} onChange={(e) => setCfg({ ...cfg, ssid: e.target.value })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Wi-Fi Interface</span>
            {nics.some((n) => n.wireless) ? (
              <select value={cfg.iface} onChange={(e) => setCfg({ ...cfg, iface: e.target.value })} className="field-input h-8 w-full px-2 font-mono text-xs">
                {!nics.some((n) => n.name === cfg.iface) && cfg.iface && <option value={cfg.iface}>{cfg.iface}</option>}
                {nics.filter((n) => n.wireless).map((n) => (
                  <option key={n.name} value={n.name}>{n.name}{n.driver ? ` (${n.driver})` : ''}</option>
                ))}
              </select>
            ) : (
              <input value={cfg.iface} onChange={(e) => setCfg({ ...cfg, iface: e.target.value })} className="field-input h-8 w-full px-2 font-mono text-xs" />
            )}
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Approval Mode</span>
            <select value={cfg.approval_mode} onChange={(e) => setCfg({ ...cfg, approval_mode: e.target.value as GuestConfig['approval_mode'] })} className="field-input h-8 w-full px-2 text-xs">
              <option value="instant">Instant Access (log + allow)</option>
              <option value="manual">Ask Before Allowing</option>
            </select>
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Session Duration (min)</span>
            <input type="number" value={cfg.default_mins} onChange={(e) => setCfg({ ...cfg, default_mins: Number(e.target.value) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Download Cap (Mbps)</span>
            <input type="number" value={cfg.default_dl_mbps} onChange={(e) => setCfg({ ...cfg, default_dl_mbps: Number(e.target.value) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Upload Cap (Mbps)</span>
            <input type="number" value={cfg.default_ul_mbps} onChange={(e) => setCfg({ ...cfg, default_ul_mbps: Number(e.target.value) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Data Cap (MB)</span>
            <input type="number" value={cfg.default_quota_mb} onChange={(e) => setCfg({ ...cfg, default_quota_mb: Number(e.target.value) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="flex items-end pb-1.5 text-xs text-muted">
            <input type="checkbox" checked={cfg.isolate_clients} onChange={(e) => setCfg({ ...cfg, isolate_clients: e.target.checked })} className="mr-2" />
            Isolate guests (ap_isolate=1)
          </label>
        </div>

        {err && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad">{err}</div>}
        {msg && <div className="rounded border border-ok/40 bg-ok/10 px-3 py-2 text-xs text-ok">{msg}</div>}

        <div className="flex items-center justify-between border-t border-linesub pt-3">
          <span className="font-mono text-[10px] text-dim">Portal address: http://{cfg.gateway_ip || '192.168.77.1'}:8088</span>
          <button type="button" disabled={busy} onClick={save} className="btn-cobalt h-8 px-4 text-xs">
            {busy ? 'Applying...' : 'Save Guest AP Policy'}
          </button>
        </div>
      </div>

      {/* Active & Historical Guest Log */}
      <div className="card-flat p-4">
        <h3 className="mb-2.5 text-xs font-semibold uppercase tracking-wide text-dim">
          Guest Access Log ({active.length} active · {sessions.length} total)
        </h3>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-linesub font-mono text-[10px] uppercase text-dim">
                <th className="py-1.5 pr-3">Name</th>
                <th className="py-1.5 pr-3">Reason</th>
                <th className="py-1.5 pr-3">IP / MAC</th>
                <th className="py-1.5 pr-3">Used</th>
                <th className="py-1.5 pr-3">Status</th>
                <th className="py-1.5 text-right">Act</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-linesub">
              {sessions.length === 0 && (
                <tr><td colSpan={6} className="py-5 text-center font-mono text-[11px] text-dim">No guest sessions yet.</td></tr>
              )}
              {sessions.map((g) => (
                <tr key={g.id}>
                  <td className="py-2 pr-3 font-medium text-ink">{g.name}</td>
                  <td className="py-2 pr-3 text-muted">{g.reason}</td>
                  <td className="py-2 pr-3 font-mono text-[11px] text-dim">{g.ip} · {g.mac}</td>
                  <td className="py-2 pr-3 font-mono text-[11px] tabular-nums text-muted">{(g.used_bytes / (1024 * 1024)).toFixed(0)} / {g.quota_mb} MB</td>
                  <td className="py-2 pr-3">
                    <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase ${
                      g.status === 'active' ? 'border-ok/40 bg-ok/10 text-ok' :
                      g.status === 'pending' ? 'border-warn/40 bg-warn/10 text-warn' : 'border-line text-dim'
                    }`}>{g.status}</span>
                  </td>
                  <td className="py-2 text-right">
                    {g.status === 'active' && (
                      <button type="button" onClick={() => act(g.id, 'kick')} className="rounded border border-bad/40 px-2 py-0.5 text-[10px] text-bad hover:bg-bad/10">Kick</button>
                    )}
                    {g.status === 'pending' && (
                      <button type="button" onClick={() => act(g.id, 'approve')} className="rounded border border-cobalt/40 px-2 py-0.5 text-[10px] text-cobalt hover:bg-cobalt/10">Approve</button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
