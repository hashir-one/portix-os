import { useEffect, useRef, useState } from 'react';
import { Wifi, Trash2, ArrowUp, ArrowDown, Download, Terminal, RotateCcw, RefreshCw } from 'lucide-react';
import { api, errText, fmtTime } from '../api';
import { Modal } from '../components/Modal';
import type { AlertsConfig, AuditEntry, Config, HostMetrics, Revision, WifiOverview, WifiProfile } from '../types';

export function MultiWifiView({ config, onConfigToggle }: { config: Config; onConfigToggle: (p: Partial<Config>) => void }) {
  const [ov, setOv] = useState<WifiOverview | null>(null);
  const [ssid, setSSID] = useState('');
  const [psk, setPSK] = useState('');
  const [prio, setPrio] = useState(80);
  const [hidden, setHidden] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [prioBusy, setPrioBusy] = useState<string | null>(null);
  const [confirmForget, setConfirmForget] = useState<WifiProfile | null>(null);
  const [forgetting, setForgetting] = useState(false);
  const [msg, setMsg] = useState('');
  const [errMsg, setErrMsg] = useState('');

  const load = async (rescan = false) => {
    if (rescan) setScanning(true);
    try {
      setOv(await api.get<WifiOverview>(rescan ? '/api/wifi?rescan=1' : '/api/wifi'));
      setErrMsg('');
    } catch (e) {
      setErrMsg(errText(e));
    } finally {
      if (rescan) setScanning(false);
    }
  };
  useEffect(() => { void load(); }, []);

  const connect = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleanSSID = ssid.trim();
    if (!cleanSSID) {
      setErrMsg('Enter or select a Wi-Fi SSID.');
      return;
    }
    setConnecting(true);
    setErrMsg('');
    setMsg('Connecting & saving profile...');
    try {
      await api.post('/api/wifi/connect', {
        ssid: cleanSSID,
        password: psk,
        priority: Math.max(0, Math.min(999, Math.round(prio) || 0)),
        hidden,
        auto_connect: true,
      });
      setMsg(`Saved & connected ${cleanSSID} (priority ${Math.max(0, Math.min(999, Math.round(prio) || 0))}).`);
      setPSK('');
      await load();
    } catch (ex) {
      setMsg('');
      setErrMsg(errText(ex));
    } finally {
      setConnecting(false);
    }
  };

  const adjustPrio = async (w: WifiProfile, delta: number) => {
    if (prioBusy !== null) return;
    setPrioBusy(w.name);
    setErrMsg('');
    try {
      const next = Math.max(0, Math.min(999, w.priority + delta));
      await api.post('/api/wifi/priority', { name: w.name, priority: next, auto_connect: w.auto_connect });
      await load();
    } catch (e) {
      setErrMsg(errText(e));
    } finally {
      setPrioBusy(null);
    }
  };

  const doForget = async () => {
    if (!confirmForget) return;
    setForgetting(true);
    setErrMsg('');
    try {
      await api.del(`/api/wifi/${encodeURIComponent(confirmForget.name)}`);
      setMsg(`Forgot "${confirmForget.ssid}".`);
      setConfirmForget(null);
      await load();
    } catch (e) {
      setErrMsg(errText(e));
      setConfirmForget(null);
    } finally {
      setForgetting(false);
    }
  };

  return (
    <div className="space-y-3">
      <div className="card-flat flex flex-wrap items-center justify-between gap-2 p-4">
        <div>
          <h2 className="text-sm font-semibold text-ink">Multi-Wi-Fi Priority &amp; Auto-Failover (NetworkManager)</h2>
          <p className="text-xs text-muted">
            Adapter: <span className="font-mono text-ink">{ov?.iface || '—'}</span> ({ov?.driver || 'unknown'}) · Active:{' '}
            <span className="font-mono text-ok">{ov?.connected || 'Disconnected'}</span>
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" disabled={scanning} onClick={() => void load(true)} className="btn-ghost h-8 px-2.5 text-xs">
            {scanning ? 'Scanning...' : 'Scan Wi-Fi'}
          </button>
          <button
            type="button"
            onClick={() => onConfigToggle({ wifi_inet_failover: !config.wifi_inet_failover })}
            className={`h-8 rounded-[4px] border px-3 font-mono text-xs ${config.wifi_inet_failover ? 'border-ok/40 bg-ok/10 text-ok' : 'border-line text-muted'}`}
          >
            Internet-Dead Failover: {config.wifi_inet_failover ? 'ON' : 'OFF'}
          </button>
        </div>
      </div>

      {errMsg && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{errMsg}</div>}
      {msg && <div className="rounded border border-ok/40 bg-ok/10 px-3 py-2 font-mono text-xs text-ok">{msg}</div>}

      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <div className="card-flat p-4">
          <h3 className="mb-3 font-mono text-[10px] uppercase text-dim">Saved Networks (Highest Priority First)</h3>
          <div className="divide-y divide-linesub text-xs">
            {(ov?.saved || []).length === 0 && (
              <div className="py-4 text-center font-mono text-dim">No saved Wi-Fi networks yet.</div>
            )}
            {(ov?.saved || []).map((w) => (
              <div key={w.name} className="flex flex-wrap items-center justify-between gap-2 py-2.5">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2 font-medium text-ink">
                    <span className={`size-1.5 shrink-0 rounded-full ${w.active ? 'bg-ok' : w.in_range ? 'bg-cobalt' : 'bg-dim'}`} />
                    <span className="truncate">{w.ssid}</span>
                    <span className="rounded border border-line px-1 font-mono text-[10px] text-muted">prio {w.priority}</span>
                    {w.active && <span className="rounded bg-ok/15 px-1 font-mono text-[9px] text-ok">ACTIVE</span>}
                  </div>
                  <div className="font-mono text-[10px] text-dim">
                    {w.in_range ? `In range (${w.signal_pct}%)` : 'Out of range'} · Auto-connect {w.auto_connect ? 'ON' : 'OFF'}
                  </div>
                </div>
                <div className="flex items-center gap-1">
                  <button
                    type="button"
                    disabled={prioBusy !== null}
                    onClick={() => void adjustPrio(w, 10)}
                    className="btn-ghost flex h-8 w-8 items-center justify-center"
                    aria-label={`Increase priority of ${w.ssid}`}
                  >
                    <ArrowUp className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    disabled={prioBusy !== null || w.priority <= 0}
                    onClick={() => void adjustPrio(w, -10)}
                    className="btn-ghost flex h-8 w-8 items-center justify-center"
                    aria-label={`Decrease priority of ${w.ssid}`}
                  >
                    <ArrowDown className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => setConfirmForget(w)}
                    className="btn-ghost flex h-8 w-8 items-center justify-center hover:text-bad"
                    aria-label={`Forget ${w.ssid}`}
                  >
                    <Trash2 className="size-3.5" />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </div>

        <div className="card-flat space-y-3 p-4">
          <h3 className="font-mono text-[10px] uppercase text-dim">Add / Connect Wi-Fi Network</h3>
          <form className="space-y-2 text-xs" onSubmit={(e) => void connect(e)}>
            <input value={ssid} onChange={(e) => setSSID(e.target.value)} placeholder="SSID (or pick from nearby list below)" aria-label="Wi-Fi SSID" maxLength={32} className="field-input h-8 w-full px-2.5" />
            <input
              type="password"
              autoComplete="new-password"
              value={psk}
              onChange={(e) => setPSK(e.target.value)}
              placeholder="WPA2/WPA3 Password (8–63 chars, blank for Open)"
              aria-label="Wi-Fi Password"
              className="field-input h-8 w-full px-2.5"
            />
            <div className="flex flex-wrap items-center gap-3">
              <label className="flex items-center gap-1.5 text-muted">
                Priority
                <input data-osk="num" inputMode="numeric" type="number" min={0} max={999} value={prio} onChange={(e) => setPrio(Number(e.target.value))} className="field-input h-8 w-20 px-2 font-mono" />
              </label>
              <label className="flex items-center gap-1.5 text-muted">
                <input type="checkbox" checked={hidden} onChange={(e) => setHidden(e.target.checked)} />
                Hidden SSID
              </label>
              <button type="submit" disabled={connecting} className="btn-cobalt ml-auto h-8 px-3">
                {connecting ? 'Connecting...' : 'Save & Connect'}
              </button>
            </div>
          </form>

          <div className="border-t border-linesub pt-3">
            <div className="mb-2 font-mono text-[10px] uppercase text-dim">Nearby Access Points</div>
            <div className="divide-y divide-linesub text-xs">
              {(ov?.nearby || []).length === 0 && (
                <div className="py-3 text-center font-mono text-dim">No nearby access points found. Click Scan Wi-Fi.</div>
              )}
              {(ov?.nearby || []).map((n) => (
                <button
                  key={n.ssid}
                  type="button"
                  onClick={() => { setSSID(n.ssid); setPSK(''); setErrMsg(''); }}
                  className="flex min-h-9 w-full items-center justify-between gap-2 rounded px-2 py-2 text-left hover:bg-elevated"
                >
                  <span className="flex min-w-0 items-center gap-2 text-ink">
                    <Wifi className="size-3.5 shrink-0 text-muted" />
                    <span className="truncate">{n.ssid}</span>
                    {n.saved && <span className="shrink-0 rounded border border-cobalt/40 px-1 font-mono text-[9px] text-cobalt">SAVED</span>}
                  </span>
                  <span className="shrink-0 font-mono text-[11px] text-muted">{n.security} · {n.signal_pct}%</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      </div>

      <Modal open={confirmForget !== null} title={`Forget Wi-Fi "${confirmForget?.ssid || ''}"?`} closeDisabled={forgetting} onClose={() => setConfirmForget(null)}>
        <p className="text-xs text-muted">
          {confirmForget?.active
            ? 'This is your ACTIVE Wi-Fi connection. Removing it may immediately disconnect this server from your network.'
            : 'Remove this saved Wi-Fi profile and its password from NetworkManager?'}
        </p>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" disabled={forgetting} onClick={() => setConfirmForget(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" disabled={forgetting} onClick={() => void doForget()} className="btn-danger h-8 px-3 text-xs">
            {forgetting ? 'Removing...' : 'Forget Network'}
          </button>
        </div>
      </Modal>
    </div>
  );
}

export function AuditBackupsView({ onRefresh }: { onRefresh: () => void }) {
  const [audit, setAudit] = useState<AuditEntry[]>([]);
  const [revs, setRevs] = useState<Revision[]>([]);
  const [err, setErr] = useState('');
  const [confirmRev, setConfirmRev] = useState<Revision | null>(null);
  const [restoring, setRestoring] = useState(false);

  const load = async () => {
    try {
      const [a, r] = await Promise.all([api.get<AuditEntry[]>('/api/audit'), api.get<Revision[]>('/api/revisions')]);
      setAudit(a || []);
      setRevs(r || []);
      setErr('');
    } catch (e) {
      setErr(errText(e));
    }
  };
  useEffect(() => { void load(); }, []);

  const restore = async () => {
    if (!confirmRev) return;
    setRestoring(true);
    setErr('');
    try {
      await api.post(`/api/revisions/${confirmRev.id}/rollback`);
      setConfirmRev(null);
      await load();
      onRefresh();
    } catch (e) {
      setErr(errText(e));
      setConfirmRev(null);
    } finally {
      setRestoring(false);
    }
  };

  return (
    <div className="space-y-3">
      {err && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{err}</div>}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <div className="card-flat p-4">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <h2 className="text-sm font-semibold text-ink">Configuration Revisions &amp; Rollback</h2>
            <a href="/api/backup/export" className="btn-ghost flex h-8 items-center gap-1 px-2.5 text-xs">
              <Download className="size-3" /> Export JSON
            </a>
          </div>
          <div className="divide-y divide-linesub text-xs">
            {revs.length === 0 && (
              <div className="py-4 text-center font-mono text-dim">No configuration revisions yet.</div>
            )}
            {revs.map((r) => (
              <div key={r.id} className="flex flex-wrap items-center justify-between gap-2 py-2.5">
                <div className="min-w-0">
                  <div className="font-medium text-ink">Revision #{r.id} — {r.summary}</div>
                  <div className="font-mono text-[10px] text-dim">{new Date(r.ts * 1000).toLocaleString()}</div>
                </div>
                <button
                  type="button"
                  onClick={() => setConfirmRev(r)}
                  className="btn-ghost flex h-8 items-center gap-1 px-2.5 text-[11px]"
                >
                  <RotateCcw className="size-3" /> Restore
                </button>
              </div>
            ))}
          </div>
        </div>

        <div className="card-flat p-4">
          <h2 className="mb-3 text-sm font-semibold text-ink">Security &amp; Audit Trail</h2>
          <div className="max-h-[420px] space-y-2 overflow-y-auto text-xs">
            {audit.length === 0 && (
              <div className="py-4 text-center font-mono text-dim">No audit events recorded yet.</div>
            )}
            {audit.map((a) => (
              <div key={a.id} className="flex flex-wrap items-start gap-2 border-b border-linesub pb-2">
                <span className="whitespace-nowrap font-mono text-[10px] text-dim">{fmtTime(a.ts)}</span>
                <span className="rounded border border-line bg-elevated px-1.5 font-mono text-[10px] text-ink">{a.category}</span>
                <span className="text-muted break-words">{a.message}</span>
              </div>
            ))}
          </div>
        </div>
      </div>

      <Modal open={confirmRev !== null} title={`Restore Revision #${confirmRev?.id ?? ''}?`} closeDisabled={restoring} onClose={() => setConfirmRev(null)}>
        <p className="text-xs text-muted">
          Revert network mode, firewall ACLs, VLANs, DNS rules, and Guest AP settings to <span className="font-medium text-ink">{confirmRev?.summary}</span>?
        </p>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" disabled={restoring} onClick={() => setConfirmRev(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" disabled={restoring} onClick={() => void restore()} className="btn-danger h-8 px-3 text-xs">
            {restoring ? 'Restoring...' : 'Restore Revision'}
          </button>
        </div>
      </Modal>
    </div>
  );
}

export function DiagnosticsView() {
  const [tool, setTool] = useState('ping');
  const [target, setTarget] = useState('1.1.1.1');
  const [out, setOut] = useState('');
  const [running, setRunning] = useState(false);
  const [logs, setLogs] = useState<string[]>([]);
  const [logsErr, setLogsErr] = useState('');
  const [unit, setUnit] = useState('system');

  const loadLogs = async (u: string) => {
    try {
      const r = await api.get<{ lines: string[] }>(`/api/diag/logs?unit=${encodeURIComponent(u)}`);
      setLogs(r.lines || []);
      setLogsErr('');
    } catch (e) {
      setLogsErr(errText(e));
      setLogs([]);
    }
  };

  useEffect(() => {
    void loadLogs(unit);
  }, [unit]);

  const run = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!target.trim() || running) return;
    setRunning(true);
    setOut('Running...');
    try {
      const r = await api.post<{ output: string }>('/api/diag/run', { tool, target: target.trim() });
      setOut(r.output);
    } catch (ex) {
      setOut(`Error: ${errText(ex)}`);
    } finally {
      setRunning(false);
    }
  };

  return (
    <div className="space-y-3">
      <div className="card-flat space-y-3 p-4">
        <form className="flex flex-wrap items-center gap-2" onSubmit={(e) => void run(e)}>
          <select value={tool} onChange={(e) => setTool(e.target.value)} aria-label="Diagnostic tool" className="field-input h-8 px-2 text-xs">
            <option value="ping">Ping</option>
            <option value="mtr">MTR Trace</option>
            <option value="dns">DNS Lookup</option>
            <option value="port">TCP Port Test</option>
          </select>
          <input
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            placeholder={tool === 'port' ? '1.1.1.1:443 or [::1]:443' : '1.1.1.1 or cloudflare.com'}
            aria-label="Diagnostic target"
            className="field-input h-8 min-w-[190px] flex-1 px-2.5 font-mono text-xs"
          />
          <button type="submit" disabled={running} className="btn-cobalt flex h-8 items-center gap-1 px-3 text-xs">
            <Terminal className="size-3.5" /> {running ? 'Running...' : 'Run'}
          </button>
        </form>
        {out && <pre className="overflow-x-auto rounded border border-line bg-canvas p-3 font-mono text-[11px] text-ink">{out}</pre>}
      </div>

      <div className="card-flat p-4">
        <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-ink">System Journal Logs</h2>
          <div className="flex items-center gap-2">
            <button type="button" onClick={() => void loadLogs(unit)} className="btn-ghost flex h-8 items-center gap-1 px-2.5 text-xs">
              <RefreshCw className="size-3" /> Refresh
            </button>
            <select value={unit} onChange={(e) => setUnit(e.target.value)} aria-label="Journal unit" className="field-input h-8 px-2 text-xs">
              <option value="system">All System</option>
              <option value="portixosd">portixosd</option>
              <option value="portix-panel-tunnel">portix-panel-tunnel</option>
              <option value="portix-apps-tunnel">portix-apps-tunnel</option>
              <option value="NetworkManager">NetworkManager</option>
              <option value="docker">docker</option>
              <option value="nginx">nginx</option>
              <option value="php8.2-fpm">php8.2-fpm</option>
              <option value="mariadb">mariadb</option>
              <option value="ssh">ssh</option>
              <option value="fail2ban">fail2ban</option>
              <option value="chrony">chrony</option>
            </select>
          </div>
        </div>
        {logsErr && <div className="mb-2 rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{logsErr}</div>}
        <pre className="max-h-[340px] overflow-auto rounded border border-line bg-canvas p-3 font-mono text-[11px] leading-relaxed text-muted">
          {logs.length > 0 ? logs.join('\n') : logsErr ? 'Failed to fetch logs.' : 'No log lines available for this unit.'}
        </pre>
      </div>
    </div>
  );
}

export function SettingsView({ host, onRefresh, onOpenWizard }: { host: HostMetrics; onRefresh: () => void; onOpenWizard?: () => void }) {
  const [hn, setHN] = useState(host.hostname);
  const hnDirtyRef = useRef(false);
  const [hnSaving, setHnSaving] = useState(false);
  const [hnMsg, setHnMsg] = useState('');
  const [hnErr, setHnErr] = useState('');

  const [alerts, setAlerts] = useState<AlertsConfig | null>(null);
  const [alertsLoadErr, setAlertsLoadErr] = useState('');
  const [alertsDirty, setAlertsDirty] = useState(false);
  const [alertBusy, setAlertBusy] = useState(false);
  const [alertMsg, setAlertMsg] = useState('');
  const [alertErr, setAlertErr] = useState('');
  const [confirmClear, setConfirmClear] = useState<'discord' | 'telegram' | null>(null);

  useEffect(() => {
    if (!hnDirtyRef.current) setHN(host.hostname);
  }, [host.hostname]);

  const loadAlerts = async () => {
    try {
      setAlerts(await api.get<AlertsConfig>('/api/alerts'));
      setAlertsLoadErr('');
      setAlertsDirty(false);
    } catch (e) {
      setAlertsLoadErr(errText(e));
    }
  };
  useEffect(() => { void loadAlerts(); }, []);

  const patchAlerts = (patch: Partial<AlertsConfig>) => {
    setAlertsDirty(true);
    setAlerts((cur) => (cur ? { ...cur, ...patch } : cur));
  };

  const saveHostname = async (e: React.FormEvent) => {
    e.preventDefault();
    setHnMsg('');
    setHnErr('');
    setHnSaving(true);
    try {
      await api.post('/api/server/power', { key: 'hostname', value: hn.trim() });
      hnDirtyRef.current = false;
      setHnMsg('Hostname updated.');
      onRefresh();
    } catch (ex) {
      setHnErr(errText(ex));
    } finally {
      setHnSaving(false);
    }
  };

  const saveAlerts = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!alerts) return;
    setAlertBusy(true);
    setAlertMsg('');
    setAlertErr('');
    try {
      const saved = await api.put<AlertsConfig>('/api/alerts', alerts);
      setAlerts(saved);
      setAlertsDirty(false);
      setAlertMsg('Alert webhooks saved (secrets masked).');
    } catch (ex) {
      setAlertErr(errText(ex));
    } finally {
      setAlertBusy(false);
    }
  };

  const clearSecret = async (which: 'discord' | 'telegram') => {
    if (!alerts) return;
    setAlertBusy(true);
    setAlertMsg('');
    setAlertErr('');
    try {
      // Only clear the targeted secret without silently committing unrelated unsaved edits.
      const fresh = await api.get<AlertsConfig>('/api/alerts');
      const payload =
        which === 'discord'
          ? { ...fresh, discord_webhook: '', clear_discord: true }
          : { ...fresh, telegram_token: '', clear_telegram: true };
      const saved = await api.put<AlertsConfig>('/api/alerts', payload);
      setAlerts((cur) =>
        cur
          ? which === 'discord'
            ? { ...cur, has_discord: saved.has_discord, discord_webhook: '' }
            : { ...cur, has_telegram: saved.has_telegram, telegram_token: '' }
          : saved
      );
      setConfirmClear(null);
      setAlertMsg(which === 'discord' ? 'Discord webhook cleared.' : 'Telegram token cleared.');
    } catch (ex) {
      setAlertErr(errText(ex));
      setConfirmClear(null);
    } finally {
      setAlertBusy(false);
    }
  };

  return (
    <div className="max-w-2xl space-y-4">
      <div className="card-flat space-y-4 p-4 sm:p-5">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-ink">Server Identity &amp; System Settings</h2>
            <p className="text-xs text-muted">PortixOS {host.version || '1.0.0-alpha.7'} &ldquo;Kestrel&rdquo; · {host.base_os} · Kernel {host.kernel} · hashir.one</p>
          </div>
          {onOpenWizard && (
            <button type="button" onClick={onOpenWizard} className="btn-ghost h-8 px-3 text-xs text-cobalt">
              Open Setup Wizard
            </button>
          )}
        </div>
        <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => void saveHostname(e)}>
          <label className="min-w-[180px] flex-1 text-xs text-muted">
            Hostname
            <input
              value={hn}
              onChange={(e) => { hnDirtyRef.current = true; setHN(e.target.value); setHnErr(''); setHnMsg(''); }}
              maxLength={63}
              className="field-input mt-1 h-9 w-full px-2.5 font-mono text-xs"
            />
          </label>
          <button type="submit" disabled={hnSaving} className="btn-cobalt h-9 px-4 text-xs">
            {hnSaving ? 'Saving...' : 'Save'}
          </button>
        </form>
        {hnErr && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{hnErr}</div>}
        {hnMsg && <div className="rounded border border-ok/40 bg-ok/10 px-3 py-2 text-xs text-ok">{hnMsg}</div>}
      </div>

      {alertsLoadErr && (
        <div className="card-flat flex flex-wrap items-center justify-between gap-2 border-bad/40 p-4 text-xs text-bad">
          <span>Failed to load alert settings: {alertsLoadErr}</span>
          <button type="button" onClick={() => void loadAlerts()} className="btn-ghost h-8 px-3 text-xs">Retry</button>
        </div>
      )}

      {/* Telegram & Discord Webhook Alerts */}
      {alerts && (
        <form className="card-flat space-y-3 p-4 sm:p-5" onSubmit={(e) => void saveAlerts(e)}>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-semibold text-ink">Telegram &amp; Discord Alerts</h3>
              <p className="text-xs text-muted">Real-time phone notifications for WAN drops, new devices, guest logins, quotas, tunnels, and battery UPS events.</p>
            </div>
            <label className="flex items-center gap-2 font-mono text-xs text-ink">
              <input type="checkbox" checked={alerts.enabled} onChange={(e) => patchAlerts({ enabled: e.target.checked })} />
              {alerts.enabled ? 'ON' : 'OFF'}
            </label>
          </div>

          <div className="grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2">
            <div className="space-y-1 sm:col-span-2">
              <div className="flex items-center justify-between">
                <label htmlFor="alert-discord-webhook" className="text-muted">
                  Discord Webhook URL {alerts.has_discord && <span className="text-ok">(saved)</span>}
                </label>
                {alerts.has_discord && (
                  <button
                    type="button"
                    disabled={alertBusy}
                    onClick={() => setConfirmClear('discord')}
                    className="h-7 px-1 text-[11px] text-bad hover:underline"
                  >
                    Clear
                  </button>
                )}
              </div>
              <input
                id="alert-discord-webhook"
                type="password"
                autoComplete="new-password"
                value={alerts.discord_webhook || ''}
                onChange={(e) => patchAlerts({ discord_webhook: e.target.value })}
                placeholder="https://discord.com/api/webhooks/..."
                className="field-input h-8 w-full px-2.5 font-mono text-xs"
              />
            </div>

            <div className="space-y-1">
              <div className="flex items-center justify-between">
                <label htmlFor="alert-telegram-token" className="text-muted">
                  Telegram Bot Token {alerts.has_telegram && <span className="text-ok">(saved)</span>}
                </label>
                {alerts.has_telegram && (
                  <button
                    type="button"
                    disabled={alertBusy}
                    onClick={() => setConfirmClear('telegram')}
                    className="h-7 px-1 text-[11px] text-bad hover:underline"
                  >
                    Clear
                  </button>
                )}
              </div>
              <input
                id="alert-telegram-token"
                type="password"
                autoComplete="new-password"
                value={alerts.telegram_token || ''}
                onChange={(e) => patchAlerts({ telegram_token: e.target.value })}
                placeholder="123456:ABC-..."
                className="field-input h-8 w-full px-2.5 font-mono text-xs"
              />
            </div>

            <div className="space-y-1">
              <label htmlFor="alert-telegram-chat" className="block text-muted">Telegram Chat ID</label>
              <input
                id="alert-telegram-chat"
                value={alerts.telegram_chat_id || ''}
                onChange={(e) => patchAlerts({ telegram_chat_id: e.target.value })}
                placeholder="e.g. 987654321"
                className="field-input h-8 w-full px-2.5 font-mono text-xs"
              />
            </div>
          </div>

          <div className="flex flex-wrap gap-3 text-xs text-muted">
            {([
              ['on_isp', 'ISP Outage'],
              ['on_new_device', 'New Device'],
              ['on_quota', 'Quota Hit'],
              ['on_guest', 'Guest Wi-Fi'],
              ['on_battery', 'Battery UPS'],
              ['on_tunnel', 'Tunnel Down'],
            ] as const).map(([k, lbl]) => (
              <label key={k} className="flex items-center gap-1.5">
                <input type="checkbox" checked={alerts[k]} onChange={(e) => patchAlerts({ [k]: e.target.checked })} />
                {lbl}
              </label>
            ))}
          </div>

          {alertsDirty && (
            <div className="rounded border border-warn/40 bg-warn/10 px-3 py-1.5 text-[11px] text-warn">
              Unsaved changes — click Save Alerts before sending a test alert so it uses your latest settings.
            </div>
          )}
          {alertErr && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{alertErr}</div>}
          {alertMsg && <div className="rounded border border-ok/40 bg-ok/10 px-3 py-2 text-xs text-ok">{alertMsg}</div>}

          <div className="flex flex-wrap justify-end gap-2 border-t border-linesub pt-3">
            <button
              type="button"
              disabled={alertBusy}
              onClick={async () => {
                setAlertBusy(true);
                setAlertMsg('');
                setAlertErr('');
                try {
                  await api.post('/api/alerts/test');
                  setAlertMsg(alertsDirty ? 'Test alert dispatched using previously saved settings.' : 'Test alert dispatched!');
                } catch (e) {
                  setAlertErr(errText(e));
                } finally {
                  setAlertBusy(false);
                }
              }}
              className="btn-ghost h-8 px-3 text-xs"
            >
              Send Test Alert
            </button>
            <button type="submit" disabled={alertBusy} className="btn-cobalt h-8 px-4 text-xs">
              {alertBusy ? 'Saving...' : 'Save Alerts'}
            </button>
          </div>
        </form>
      )}

      <Modal
        open={confirmClear !== null}
        title={confirmClear === 'discord' ? 'Clear Saved Discord Webhook?' : 'Clear Saved Telegram Token?'}
        closeDisabled={alertBusy}
        onClose={() => setConfirmClear(null)}
      >
        <p className="text-xs text-muted">
          The saved {confirmClear === 'discord' ? 'Discord webhook URL' : 'Telegram bot token'} will be permanently deleted from PortixOS.
        </p>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" disabled={alertBusy} onClick={() => setConfirmClear(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" disabled={alertBusy} onClick={() => confirmClear && void clearSecret(confirmClear)} className="btn-danger h-8 px-3 text-xs">
            {alertBusy ? 'Clearing...' : 'Clear Secret'}
          </button>
        </div>
      </Modal>
    </div>
  );
}
