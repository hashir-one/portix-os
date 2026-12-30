import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, Radio, RefreshCw, Shield, X, AlertTriangle } from 'lucide-react';
import { api, errText } from '../api';
import { Modal } from '../components/Modal';
import type { APCapability, GuestConfig, GuestSession, NICCandidate } from '../types';

export function GuestAPView() {
  const [cfg, setCfg] = useState<GuestConfig | null>(null);
  const [cap, setCap] = useState<APCapability | null>(null);
  const [nics, setNics] = useState<NICCandidate[]>([]);
  const [sessions, setSessions] = useState<GuestSession[]>([]);
  const [dirty, setDirty] = useState(false);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const [actingId, setActingId] = useState<number | null>(null);
  const [confirmAct, setConfirmAct] = useState<{ session: GuestSession; action: 'deny' | 'kick' } | null>(null);
  const dirtyRef = useRef(false);

  const patchCfg = (patch: Partial<GuestConfig>) => {
    dirtyRef.current = true;
    setDirty(true);
    setCfg((cur) => (cur ? { ...cur, ...patch } : cur));
  };

  const load = useCallback(async (syncConfig = true) => {
    try {
      const r = await api.get<{ config: GuestConfig; capability: APCapability; sessions: GuestSession[] }>('/api/guest');
      if (syncConfig) {
        setCfg(r.config);
        dirtyRef.current = false;
        setDirty(false);
      }
      setCap(r.capability);
      setSessions(r.sessions || []);
      setErr('');
      if (syncConfig) {
        api.get<NICCandidate[]>('/api/netctl/nics').then((n) => setNics(n || [])).catch(() => {});
      }
    } catch (e) {
      setErr(errText(e));
    }
  }, []);

  useEffect(() => {
    void load(true);
    const id = setInterval(() => void load(false), 5000);
    return () => clearInterval(id);
  }, [load]);

  const save = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (!cfg) return;
    if (cfg.enabled && !cfg.ssid.trim()) {
      setErr('Guest SSID cannot be empty when Guest AP is enabled.');
      return;
    }
    setBusy(true);
    setErr('');
    setMsg('');
    try {
      const clean = { ...cfg, ssid: cfg.ssid.trim(), iface: cfg.iface.trim() };
      await api.put('/api/guest/config', clean);
      dirtyRef.current = false;
      setDirty(false);
      setMsg(clean.enabled ? `Guest AP "${clean.ssid}" saved & captive portal active on :8088.` : 'Guest AP disabled.');
      await load(true);
    } catch (ex) {
      setErr(errText(ex));
    } finally {
      setBusy(false);
    }
  };

  const act = async (id: number, action: 'approve' | 'deny' | 'kick') => {
    setActingId(id);
    setErr('');
    try {
      await api.post(`/api/guest/${id}/${action}`);
      setConfirmAct(null);
      await load(false);
    } catch (e) {
      setErr(errText(e));
      setConfirmAct(null);
    } finally {
      setActingId(null);
    }
  };

  if (!cfg) {
    if (err) {
      return (
        <div className="card-flat space-y-3 border-bad/40 p-5 text-xs">
          <div className="font-semibold text-bad">Failed to load Guest AP settings</div>
          <div className="font-mono text-muted">{err}</div>
          <button type="button" onClick={() => void load(true)} className="btn-cobalt flex h-8 items-center gap-1.5 px-3 text-xs">
            <RefreshCw className="size-3.5" /> Retry
          </button>
        </div>
      );
    }
    return <div className="py-6 font-mono text-xs text-muted">Loading Guest AP settings...</div>;
  }

  const pending = sessions.filter((s) => s.status === 'pending');
  const active = sessions.filter((s) => s.status === 'active');

  return (
    <div className="space-y-4">
      {/* Hardware AP Capability Banner */}
      {cap && (
        <div className={`card-flat flex flex-wrap items-start gap-2.5 p-3.5 text-xs ${
          cap.supported ? 'border-ok/30 bg-ok/5 text-ink' : 'border-warn/40 bg-warn/10 text-warn'
        }`}>
          <Radio className="mt-0.5 size-4 shrink-0 text-cobalt" />
          <div className="min-w-0 flex-1">
            <div className="font-medium">
              Wi-Fi Hardware Check ({cap.iface || 'none'} · {cap.driver || 'unknown'}) — {cap.supported ? (cap.concurrent_sta_ap ? 'STA + AP Supported' : 'AP Mode Supported (Single-Mode)') : 'AP Mode Not Advertised'}
            </div>
            <div className="mt-0.5 text-muted">{cap.message}</div>
          </div>
          <button
            type="button"
            onClick={() => void load(!dirtyRef.current)}
            className="btn-ghost flex h-8 items-center gap-1 px-2.5 text-[11px]"
          >
            <RefreshCw className="size-3" /> {dirty ? 'Refresh Log' : 'Refresh'}
          </button>
        </div>
      )}

      {cfg.enabled && cap && cap.supported && !cap.concurrent_sta_ap && (
        <div className="flex items-start gap-2 rounded-[5px] border border-warn/40 bg-warn/10 px-3.5 py-2.5 text-xs text-warn">
          <AlertTriangle className="mt-0.5 size-4 shrink-0" />
          <span>
            This Wi-Fi adapter does not support concurrent STA + AP mode. Enabling Guest AP will disconnect any client Wi-Fi connection on <strong className="font-mono">{cfg.iface}</strong>.
          </span>
        </div>
      )}

      {/* Pending Approvals */}
      {pending.length > 0 && (
        <div className="card-flat space-y-2 border-warn/40 p-4">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-warn">Waiting for Approval ({pending.length})</h3>
          {pending.map((g) => (
            <div key={g.id} className="flex flex-wrap items-center justify-between gap-2 rounded-[4px] border border-line bg-canvas p-2.5 text-xs">
              <div className="min-w-0">
                <div className="font-semibold text-ink">{g.name} <span className="font-mono text-[11px] text-dim">· {g.ip}</span></div>
                <div className="text-muted break-words">Reason: {g.reason}</div>
              </div>
              <div className="flex gap-1.5">
                <button
                  type="button"
                  disabled={actingId === g.id}
                  onClick={() => void act(g.id, 'approve')}
                  className="btn-cobalt flex h-8 items-center gap-1 px-3 text-xs"
                >
                  <Check className="size-3" /> {actingId === g.id ? '...' : 'Approve'}
                </button>
                <button
                  type="button"
                  disabled={actingId === g.id}
                  onClick={() => setConfirmAct({ session: g, action: 'deny' })}
                  className="btn-ghost flex h-8 items-center gap-1 px-3 text-xs text-bad"
                >
                  <X className="size-3" /> Deny
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      {/* AP & Captive Portal Settings */}
      <form className="card-flat space-y-4 p-4" onSubmit={(e) => void save(e)}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="flex items-center gap-2 text-sm font-semibold text-ink">
              <Shield className="size-4 text-cobalt" /> Guest Open Wi-Fi AP &amp; Captive Portal
            </h3>
            <p className="text-xs text-muted">
              Isolated <span className="font-mono">{cfg.subnet_cidr || '192.168.77.0/24'}</span> subnet (ap_isolate=1). Guests enter Name + Reason on port :8088 — never see your LAN or :8443 admin.
            </p>
          </div>
          <label className="flex items-center gap-2 font-mono text-xs text-ink">
            <input type="checkbox" checked={cfg.enabled} onChange={(e) => patchCfg({ enabled: e.target.checked })} />
            {cfg.enabled ? 'ENABLED' : 'DISABLED'}
          </label>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
          <label className="space-y-1 text-xs">
            <span className="text-muted">Open Guest SSID</span>
            <input value={cfg.ssid} maxLength={32} onChange={(e) => patchCfg({ ssid: e.target.value })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Wi-Fi Interface</span>
            {nics.some((n) => n.wireless) ? (
              <select value={cfg.iface} onChange={(e) => patchCfg({ iface: e.target.value })} className="field-input h-8 w-full px-2 font-mono text-xs">
                {!nics.some((n) => n.name === cfg.iface) && cfg.iface && <option value={cfg.iface}>{cfg.iface}</option>}
                {nics.filter((n) => n.wireless).map((n) => (
                  <option key={n.name} value={n.name}>{n.name}{n.driver ? ` (${n.driver})` : ''}</option>
                ))}
              </select>
            ) : (
              <input value={cfg.iface} maxLength={15} onChange={(e) => patchCfg({ iface: e.target.value })} className="field-input h-8 w-full px-2 font-mono text-xs" />
            )}
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Approval Mode</span>
            <select value={cfg.approval_mode} onChange={(e) => patchCfg({ approval_mode: e.target.value as GuestConfig['approval_mode'] })} className="field-input h-8 w-full px-2 text-xs">
              <option value="instant">Instant Access (log + allow)</option>
              <option value="manual">Ask Before Allowing</option>
            </select>
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Session Duration (min)</span>
            <input data-osk="num" inputMode="numeric" type="number" min={5} max={10080} value={cfg.default_mins} onChange={(e) => patchCfg({ default_mins: Math.max(0, Number(e.target.value) || 0) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Download Cap (Mbps, 0 = ∞)</span>
            <input data-osk="num" inputMode="numeric" type="number" min={0} max={1000} value={cfg.default_dl_mbps} onChange={(e) => patchCfg({ default_dl_mbps: Math.max(0, Number(e.target.value) || 0) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Upload Cap (Mbps, 0 = ∞)</span>
            <input data-osk="num" inputMode="numeric" type="number" min={0} max={1000} value={cfg.default_ul_mbps} onChange={(e) => patchCfg({ default_ul_mbps: Math.max(0, Number(e.target.value) || 0) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="space-y-1 text-xs">
            <span className="text-muted">Data Cap (MB, 0 = ∞)</span>
            <input data-osk="num" inputMode="numeric" type="number" min={0} max={1024000} value={cfg.default_quota_mb} onChange={(e) => patchCfg({ default_quota_mb: Math.max(0, Number(e.target.value) || 0) })} className="field-input h-8 w-full px-2 font-mono text-xs" />
          </label>
          <label className="flex items-end pb-1.5 text-xs text-muted">
            <input type="checkbox" checked={cfg.isolate_clients} onChange={(e) => patchCfg({ isolate_clients: e.target.checked })} className="mr-2" />
            Isolate guests (ap_isolate=1)
          </label>
        </div>

        {err && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{err}</div>}
        {msg && <div className="rounded border border-ok/40 bg-ok/10 px-3 py-2 text-xs text-ok">{msg}</div>}

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-linesub pt-3">
          <span className="font-mono text-[10px] text-dim">
            Portal address: http://{cfg.gateway_ip || '192.168.77.1'}:8088{dirty ? ' · unsaved changes' : ''}
          </span>
          <div className="flex items-center gap-2">
            {dirty && (
              <button type="button" onClick={() => void load(true)} className="btn-ghost h-8 px-3 text-xs">
                Discard
              </button>
            )}
            <button type="submit" disabled={busy} className="btn-cobalt h-8 px-4 text-xs">
              {busy ? 'Applying...' : 'Save Guest AP Policy'}
            </button>
          </div>
        </div>
      </form>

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
                  <td className="py-2 pr-3 font-medium text-ink whitespace-nowrap">{g.name}</td>
                  <td className="py-2 pr-3 text-muted">{g.reason}</td>
                  <td className="py-2 pr-3 font-mono text-[11px] text-dim whitespace-nowrap">{g.ip} · {g.mac}</td>
                  <td className="py-2 pr-3 font-mono text-[11px] tabular-nums text-muted whitespace-nowrap">
                    {(g.used_bytes / (1024 * 1024)).toFixed(1)} / {g.quota_mb > 0 ? `${g.quota_mb} MB` : '∞'}
                  </td>
                  <td className="py-2 pr-3">
                    <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase ${
                      g.status === 'active' ? 'border-ok/40 bg-ok/10 text-ok' :
                      g.status === 'pending' ? 'border-warn/40 bg-warn/10 text-warn' : 'border-line text-dim'
                    }`}>{g.status}</span>
                  </td>
                  <td className="py-2 text-right">
                    {g.status === 'active' && (
                      <button
                        type="button"
                        disabled={actingId === g.id}
                        onClick={() => setConfirmAct({ session: g, action: 'kick' })}
                        className="h-8 rounded border border-bad/40 px-2.5 text-[11px] text-bad hover:bg-bad/10 disabled:opacity-50"
                      >
                        Kick
                      </button>
                    )}
                    {g.status === 'pending' && (
                      <button
                        type="button"
                        disabled={actingId === g.id}
                        onClick={() => void act(g.id, 'approve')}
                        className="h-8 rounded border border-cobalt/40 px-2.5 text-[11px] text-cobalt hover:bg-cobalt/10 disabled:opacity-50"
                      >
                        Approve
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      <Modal
        open={confirmAct !== null}
        title={confirmAct?.action === 'kick' ? 'Disconnect Guest Session?' : 'Deny Guest Request?'}
        closeDisabled={actingId !== null}
        onClose={() => setConfirmAct(null)}
      >
        <p className="text-xs text-muted">
          {confirmAct?.action === 'kick'
            ? `Immediately revoke Internet access for ${confirmAct.session.name} (${confirmAct.session.ip})?`
            : `Deny Wi-Fi access request from ${confirmAct?.session.name} (${confirmAct?.session.ip})?`}
        </p>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" disabled={actingId !== null} onClick={() => setConfirmAct(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button
            type="button"
            disabled={actingId !== null}
            onClick={() => confirmAct && void act(confirmAct.session.id, confirmAct.action)}
            className="btn-danger h-8 px-3 text-xs"
          >
            {actingId !== null ? 'Working...' : confirmAct?.action === 'kick' ? 'Kick Guest' : 'Deny'}
          </button>
        </div>
      </Modal>
    </div>
  );
}
