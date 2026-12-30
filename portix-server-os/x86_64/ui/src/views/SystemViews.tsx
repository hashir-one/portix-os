import { useEffect, useState } from 'react';
import { Wifi, Trash2, ArrowUp, ArrowDown, Download, Terminal, RotateCcw } from 'lucide-react';
import { api, fmtTime } from '../api';
import type { AlertsConfig, AuditEntry, Config, HostMetrics, Revision, WifiOverview } from '../types';

export function MultiWifiView({ config, onConfigToggle }: { config: Config; onConfigToggle: (p: Partial<Config>) => void }) {
  const [ov, setOv] = useState<WifiOverview | null>(null);
  const [ssid, setSSID] = useState('');
  const [psk, setPSK] = useState('');
  const [prio, setPrio] = useState(80);
  const [hidden, setHidden] = useState(false);
  const [msg, setMsg] = useState('');

  const load = async (rescan = false) => setOv(await api.get<WifiOverview>(rescan ? '/api/wifi?rescan=1' : '/api/wifi'));
  useEffect(() => { void load(); }, []);

  const connect = async () => {
    if (!ssid.trim()) return;
    setMsg('Connecting & saving profile...');
    try {
      await api.post('/api/wifi/connect', { ssid, password: psk, priority: prio, hidden, auto_connect: true });
      setMsg(`Saved & connected ${ssid} (priority ${prio}).`);
      setPSK('');
      await load();
    } catch (e) {
      setMsg(String(e));
    }
  };

  return (
    <div className="space-y-3">
      <div className="card-flat flex flex-wrap items-center justify-between gap-2 p-4">
        <div>
          <h2 className="text-sm font-semibold text-ink">Multi-Wi-Fi Priority & Auto-Failover (NetworkManager)</h2>
          <p className="text-xs text-muted">
            Adapter: <span className="font-mono text-ink">{ov?.iface || '—'}</span> ({ov?.driver || 'unknown'}) · Active:{' '}
            <span className="font-mono text-ok">{ov?.connected || 'Disconnected'}</span>
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" onClick={() => void load(true).catch((e) => setMsg(String(e)))} className="btn-ghost h-8 px-2.5 text-xs">
            Scan Wi-Fi
          </button>
          <button
            type="button"
            onClick={() => onConfigToggle({ wifi_inet_failover: !config.wifi_inet_failover })}
            className={`rounded-[4px] border px-3 py-1.5 font-mono text-xs ${config.wifi_inet_failover ? 'border-ok/40 bg-ok/10 text-ok' : 'border-line text-muted'}`}
          >
            Internet-Dead Failover: {config.wifi_inet_failover ? 'ON' : 'OFF'}
          </button>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <div className="card-flat p-4">
          <h3 className="mb-3 font-mono text-[10px] uppercase text-dim">Saved Networks (Highest Priority First)</h3>
          <div className="divide-y divide-linesub text-xs">
            {(ov?.saved || []).map((w) => (
              <div key={w.name} className="flex items-center justify-between gap-2 py-2.5">
                <div>
                  <div className="flex items-center gap-2 font-medium text-ink">
                    <span className={`size-1.5 rounded-full ${w.active ? 'bg-ok' : w.in_range ? 'bg-cobalt' : 'bg-dim'}`} />
                    {w.ssid}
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
                    onClick={async () => { try { await api.post('/api/wifi/priority', { name: w.name, priority: w.priority + 10, auto_connect: w.auto_connect }); await load(); } catch (e) { setMsg(String(e)); } }}
                    className="btn-ghost p-1"
                    aria-label="Increase priority"
                  >
                    <ArrowUp className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={async () => { try { await api.post('/api/wifi/priority', { name: w.name, priority: Math.max(1, w.priority - 10), auto_connect: w.auto_connect }); await load(); } catch (e) { setMsg(String(e)); } }}
                    className="btn-ghost p-1"
                    aria-label="Decrease priority"
                  >
                    <ArrowDown className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={async () => {
                      if (w.active && !window.confirm(`Forget active Wi-Fi "${w.ssid}"? You may lose connectivity.`)) return;
                      try {
                        await api.del(`/api/wifi/${encodeURIComponent(w.name)}`);
                        await load();
                      } catch (e) { setMsg(String(e)); }
                    }}
                    className="btn-ghost p-1 hover:text-bad"
                    aria-label={`Forget ${w.ssid}`}
                  >
                    <Trash2 className="size-3.5" />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </div>

        <div className="card-flat p-4 space-y-3">
          <h3 className="font-mono text-[10px] uppercase text-dim">Add / Connect Wi-Fi Network</h3>
          <div className="space-y-2 text-xs">
            <input value={ssid} onChange={(e) => setSSID(e.target.value)} placeholder="SSID (or pick from nearby list below)" className="field-input h-8 w-full px-2.5" />
            <input type="password" value={psk} onChange={(e) => setPSK(e.target.value)} placeholder="WPA2/WPA3 Password (blank for Open)" className="field-input h-8 w-full px-2.5" />
            <div className="flex items-center gap-3">
              <label className="flex items-center gap-1.5 text-muted">
                Priority
                <input data-osk="num" type="number" value={prio} onChange={(e) => setPrio(Number(e.target.value))} className="field-input h-8 w-20 px-2 font-mono" />
              </label>
              <label className="flex items-center gap-1.5 text-muted">
                <input type="checkbox" checked={hidden} onChange={(e) => setHidden(e.target.checked)} />
                Hidden SSID
              </label>
              <button type="button" onClick={connect} className="btn-cobalt ml-auto h-8 px-3">Save & Connect</button>
            </div>
            {msg && <div className="font-mono text-[11px] text-cobalt">{msg}</div>}
          </div>

          <div className="border-t border-linesub pt-3">
            <div className="mb-2 font-mono text-[10px] uppercase text-dim">Nearby Access Points</div>
            <div className="divide-y divide-linesub text-xs">
              {(ov?.nearby || []).map((n) => (
                <button
                  key={n.ssid}
                  type="button"
                  onClick={() => { setSSID(n.ssid); setPSK(''); }}
                  className="flex w-full items-center justify-between py-2 text-left hover:bg-elevated px-1 rounded"
                >
                  <span className="flex items-center gap-2 text-ink">
                    <Wifi className="size-3.5 text-muted" /> {n.ssid}
                    {n.saved && <span className="rounded border border-cobalt/40 px-1 font-mono text-[9px] text-cobalt">SAVED</span>}
                  </span>
                  <span className="font-mono text-[11px] text-muted">{n.security} · {n.signal_pct}%</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

export function AuditBackupsView({ onRefresh }: { onRefresh: () => void }) {
  const [audit, setAudit] = useState<AuditEntry[]>([]);
  const [revs, setRevs] = useState<Revision[]>([]);
  const [err, setErr] = useState('');
  const load = async () => {
    const [a, r] = await Promise.all([api.get<AuditEntry[]>('/api/audit'), api.get<Revision[]>('/api/revisions')]);
    setAudit(a || []);
    setRevs(r || []);
  };
  useEffect(() => { void load().catch((e) => setErr(String(e))); }, []);

  return (
    <div className="space-y-3">
      {err && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad">{err}</div>}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
      <div className="card-flat p-4">
        <div className="mb-3 flex items-center justify-between">
          <h2 className="text-sm font-semibold text-ink">Configuration Revisions & Rollback</h2>
          <a href="/api/backup/export" className="btn-ghost flex h-7 items-center gap-1 px-2 text-xs">
            <Download className="size-3" /> Export JSON
          </a>
        </div>
        <div className="divide-y divide-linesub text-xs">
          {revs.map((r) => (
            <div key={r.id} className="flex items-center justify-between py-2.5">
              <div>
                <div className="font-medium text-ink">Revision #{r.id} — {r.summary}</div>
                <div className="font-mono text-[10px] text-dim">{new Date(r.ts * 1000).toLocaleString()}</div>
              </div>
              <button
                type="button"
                onClick={async () => { setErr(''); try { await api.post(`/api/revisions/${r.id}/rollback`); await load(); onRefresh(); } catch (e) { setErr(String(e)); } }}
                className="btn-ghost flex h-7 items-center gap-1 px-2 text-[11px]"
              >
                <RotateCcw className="size-3" /> Restore
              </button>
            </div>
          ))}
        </div>
      </div>

      <div className="card-flat p-4">
        <h2 className="mb-3 text-sm font-semibold text-ink">Security & Audit Trail</h2>
        <div className="max-h-[420px] space-y-2 overflow-y-auto text-xs">
          {audit.map((a) => (
            <div key={a.id} className="flex items-start gap-2 border-b border-linesub pb-2">
              <span className="font-mono text-[10px] text-dim whitespace-nowrap">{fmtTime(a.ts)}</span>
              <span className="rounded border border-line bg-elevated px-1.5 font-mono text-[10px] text-ink">{a.category}</span>
              <span className="text-muted">{a.message}</span>
            </div>
          ))}
        </div>
      </div>
      </div>
    </div>
  );
}

export function DiagnosticsView() {
  const [tool, setTool] = useState('ping');
  const [target, setTarget] = useState('1.1.1.1');
  const [out, setOut] = useState('');
  const [logs, setLogs] = useState<string[]>([]);
  const [unit, setUnit] = useState('system');

  useEffect(() => {
    void api.get<{ lines: string[] }>(`/api/diag/logs?unit=${encodeURIComponent(unit)}`).then((r) => setLogs(r.lines || []));
  }, [unit]);

  const run = async () => {
    setOut('Running...');
    try {
      const r = await api.post<{ output: string }>('/api/diag/run', { tool, target });
      setOut(r.output);
    } catch (e) {
      setOut(String(e));
    }
  };

  return (
    <div className="space-y-3">
      <div className="card-flat p-4 space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <select value={tool} onChange={(e) => setTool(e.target.value)} className="field-input h-8 px-2 text-xs">
            <option value="ping">Ping</option>
            <option value="mtr">MTR Trace</option>
            <option value="dns">DNS Lookup</option>
            <option value="port">TCP Port Test</option>
          </select>
          <input value={target} onChange={(e) => setTarget(e.target.value)} placeholder={tool === 'port' ? '1.1.1.1:443 or host:port' : '1.1.1.1 or cloudflare.com'} className="field-input h-8 flex-1 min-w-[200px] px-2.5 font-mono text-xs" />
          <button type="button" onClick={run} className="btn-cobalt flex h-8 items-center gap-1 px-3 text-xs">
            <Terminal className="size-3.5" /> Run
          </button>
        </div>
        {out && <pre className="overflow-x-auto rounded border border-line bg-canvas p-3 font-mono text-[11px] text-ink">{out}</pre>}
      </div>

      <div className="card-flat p-4">
        <div className="mb-2 flex items-center justify-between">
          <h2 className="text-sm font-semibold text-ink">System Journal Logs</h2>
          <select value={unit} onChange={(e) => setUnit(e.target.value)} className="field-input h-7 px-2 text-xs">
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
        <pre className="max-h-[340px] overflow-auto rounded border border-line bg-canvas p-3 font-mono text-[11px] leading-relaxed text-muted">
          {logs.join('\n')}
        </pre>
      </div>
    </div>
  );
}

export function SettingsView({ host, onRefresh, onOpenWizard }: { host: HostMetrics; onRefresh: () => void; onOpenWizard?: () => void }) {
  const [hn, setHN] = useState(host.hostname);
  const [msg, setMsg] = useState('');
  const [alerts, setAlerts] = useState<AlertsConfig | null>(null);
  const [alertMsg, setAlertMsg] = useState('');
  const [alertErr, setAlertErr] = useState('');

  useEffect(() => {
    void api.get<AlertsConfig>('/api/alerts').then(setAlerts).catch(() => {});
  }, []);

  const saveAlerts = async () => {
    if (!alerts) return;
    setAlertMsg('');
    setAlertErr('');
    try {
      const saved = await api.put<AlertsConfig>('/api/alerts', alerts);
      setAlerts(saved);
      setAlertMsg('Alert webhooks saved (secrets masked).');
    } catch (e) {
      setAlertErr(String(e));
    }
  };

  return (
    <div className="max-w-2xl space-y-4">
      <div className="card-flat space-y-4 p-5">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-ink">Server Identity & System Settings</h2>
            <p className="text-xs text-muted">PortixOS 2.0 "Harrier" · {host.base_os} · Kernel {host.kernel} · hashir.one</p>
          </div>
          {onOpenWizard && (
            <button type="button" onClick={onOpenWizard} className="btn-ghost h-8 px-3 text-xs text-cobalt">
              Open Setup Wizard
            </button>
          )}
        </div>
        <div className="flex items-end gap-2">
          <label className="flex-1 text-xs text-muted">
            Hostname
            <input value={hn} onChange={(e) => setHN(e.target.value)} className="field-input mt-1 h-9 w-full px-2.5 font-mono text-xs" />
          </label>
          <button
            type="button"
            onClick={async () => {
              setMsg('');
              try {
                await api.post('/api/server/power', { key: 'hostname', value: hn });
                setMsg('Hostname updated.');
                onRefresh();
              } catch (e) {
                setMsg(String(e));
              }
            }}
            className="btn-cobalt h-9 px-4 text-xs"
          >
            Save
          </button>
        </div>
        {msg && <div className="text-xs text-ok">{msg}</div>}
      </div>

      {/* Telegram & Discord Webhook Alerts */}
      {alerts && (
        <div className="card-flat space-y-3 p-5">
          <div className="flex items-center justify-between">
            <div>
              <h3 className="text-sm font-semibold text-ink">Telegram & Discord Alerts</h3>
              <p className="text-xs text-muted">Real-time phone notifications for WAN drops, new devices, guest logins, quotas, and battery UPS events.</p>
            </div>
            <label className="flex items-center gap-2 font-mono text-xs text-ink">
              <input type="checkbox" checked={alerts.enabled} onChange={(e) => setAlerts({ ...alerts, enabled: e.target.checked })} />
              {alerts.enabled ? 'ON' : 'OFF'}
            </label>
          </div>

          <div className="grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2">
            <label className="space-y-1 sm:col-span-2">
              <div className="flex items-center justify-between">
                <span className="text-muted">Discord Webhook URL {alerts.has_discord && <span className="text-ok">(saved)</span>}</span>
                {alerts.has_discord && (
                  <button
                    type="button"
                    onClick={async () => {
                      const saved = await api.put<AlertsConfig>('/api/alerts', { ...alerts, discord_webhook: '', clear_discord: true });
                      setAlerts(saved);
                      setAlertMsg('Discord webhook cleared.');
                    }}
                    className="text-[10px] text-bad hover:underline"
                  >
                    Clear
                  </button>
                )}
              </div>
              <input type="password" value={alerts.discord_webhook || ''} onChange={(e) => setAlerts({ ...alerts, discord_webhook: e.target.value })} placeholder="https://discord.com/api/webhooks/..." className="field-input h-8 w-full px-2.5 font-mono text-xs" />
            </label>
            <label className="space-y-1">
              <div className="flex items-center justify-between">
                <span className="text-muted">Telegram Bot Token {alerts.has_telegram && <span className="text-ok">(saved)</span>}</span>
                {alerts.has_telegram && (
                  <button
                    type="button"
                    onClick={async () => {
                      const saved = await api.put<AlertsConfig>('/api/alerts', { ...alerts, telegram_token: '', clear_telegram: true });
                      setAlerts(saved);
                      setAlertMsg('Telegram token cleared.');
                    }}
                    className="text-[10px] text-bad hover:underline"
                  >
                    Clear
                  </button>
                )}
              </div>
              <input type="password" value={alerts.telegram_token || ''} onChange={(e) => setAlerts({ ...alerts, telegram_token: e.target.value })} placeholder="123456:ABC-..." className="field-input h-8 w-full px-2.5 font-mono text-xs" />
            </label>
            <label className="space-y-1">
              <span className="text-muted">Telegram Chat ID</span>
              <input value={alerts.telegram_chat_id || ''} onChange={(e) => setAlerts({ ...alerts, telegram_chat_id: e.target.value })} placeholder="e.g. 987654321" className="field-input h-8 w-full px-2.5 font-mono text-xs" />
            </label>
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
                <input type="checkbox" checked={alerts[k]} onChange={(e) => setAlerts({ ...alerts, [k]: e.target.checked })} />
                {lbl}
              </label>
            ))}
          </div>

          {alertErr && <div className="text-xs text-bad">{alertErr}</div>}
          {alertMsg && <div className="text-xs text-ok">{alertMsg}</div>}
          <div className="flex justify-end gap-2 border-t border-linesub pt-3">
            <button
              type="button"
              onClick={async () => {
                setAlertMsg('');
                setAlertErr('');
                try {
                  await api.post('/api/alerts/test');
                  setAlertMsg('Test alert dispatched!');
                } catch (e) {
                  setAlertErr(String(e));
                }
              }}
              className="btn-ghost h-8 px-3 text-xs"
            >
              Send Test Alert
            </button>
            <button type="button" onClick={saveAlerts} className="btn-cobalt h-8 px-4 text-xs">
              Save Alerts
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
