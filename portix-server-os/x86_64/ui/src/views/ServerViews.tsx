import { useEffect, useState } from 'react';
import { RefreshCw, Power, RotateCcw, Cloud, KeyRound, ArrowRight, Terminal } from 'lucide-react';
import { api } from '../api';
import { Modal } from '../components/Modal';
import { PortixLogo } from '../components/PortixLogo';
import type { ContainerItem, DBItem, DiskInfo, HealthSummary, HostMetrics, RemoteAccessStatus, ServiceStatus, SiteItem, TunnelInfo, TunnelOverview } from '../types';

export function TunnelsView({ host, health, onRefresh }: { host: HostMetrics; health?: HealthSummary; onRefresh: () => void }) {
  const [ov, setOv] = useState<TunnelOverview | null>(null);
  const [remote, setRemote] = useState<RemoteAccessStatus | null>(null);
  const [tokenModal, setTokenModal] = useState<TunnelInfo | null>(null);
  const [tokenVal, setTokenVal] = useState('');
  const [domainVal, setDomainVal] = useState('');
  const [tokenErr, setTokenErr] = useState('');
  const [logUnit, setLogUnit] = useState<string | null>(null);
  const [logs, setLogs] = useState<string[]>([]);
  const [msg, setMsg] = useState('');

  const load = async () => {
    setOv(await api.get<TunnelOverview>('/api/tunnels'));
    try { setRemote(await api.get<RemoteAccessStatus>('/api/remote')); } catch { /* ignore */ }
  };
  useEffect(() => { void load(); }, []);

  const openLogs = async (unit: string) => {
    setLogUnit(unit);
    const r = await api.get<{ lines: string[] }>(`/api/diag/logs?unit=${encodeURIComponent(unit)}`);
    setLogs(r.lines || []);
  };

  const act = async (id: string, action: string) => {
    setMsg('');
    try {
      await api.post(`/api/tunnels/${id}/${action}`);
      await load();
      onRefresh();
    } catch (e) {
      setMsg(String(e));
    }
  };

  const saveToken = async () => {
    if (!tokenModal || !tokenVal.trim()) return;
    setMsg('');
    setTokenErr('');
    try {
      await api.put(`/api/tunnels/${tokenModal.id}/token`, { token: tokenVal, domain: domainVal });
      setTokenModal(null);
      setTokenVal('');
      setMsg(`Saved & started ${tokenModal.name}.`);
      await load();
      onRefresh();
    } catch (e) {
      setTokenErr(String(e));
    }
  };

  const list = ov?.tunnels || [];
  const connected = list.filter((t) => t.ready).length;

  return (
    <div className="space-y-4">
      {/* PortixOS Server Identity & Health Card (mobile OS UI parity) */}
      <div className="card-flat p-4">
        <div className="flex flex-wrap items-start justify-between gap-3 border-b border-linesub pb-3">
          <div className="flex items-center gap-3">
            <PortixLogo size={38} ready={health ? health.healthy === health.total : false} />
            <div>
              <div className="flex items-center gap-2">
                <h2 className="text-sm font-semibold text-ink">PortixOS Server</h2>
                <span className="rounded border border-line bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-cobalt">v{host.version} · Harrier</span>
                {health && (
                  <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${health.healthy === health.total ? 'border-ok/40 bg-ok/10 text-ok' : 'border-warn/40 bg-warn/10 text-warn'}`}>
                    {health.label}
                  </span>
                )}
              </div>
              <p className="mt-0.5 text-xs text-muted">
                {host.base_os} · Kernel {host.kernel} · Built by Muhammed Hashir M (<a href="https://hashir.one" target="_blank" rel="noreferrer" className="text-cobalt hover:underline">hashir.one</a>)
              </p>
            </div>
          </div>
          <button type="button" onClick={load} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
            <RefreshCw className="size-3.5" /> Refresh
          </button>
        </div>

        <div className="mt-3 grid grid-cols-2 gap-3 font-mono text-xs tabular-nums sm:grid-cols-4 xl:grid-cols-6">
          <div><div className="text-[10px] text-dim">CPU</div><div className="text-ink">{host.cpu_cores}c · {host.cpu_pct.toFixed(0)}%</div></div>
          <div><div className="text-[10px] text-dim">CLOCK</div><div className="text-ink">{host.cpu_mhz > 0 ? `${host.cpu_mhz} MHz` : '—'}</div></div>
          <div><div className="text-[10px] text-dim">TEMP</div><div className="text-ink">{host.temp_c > 0 ? `${host.temp_c}°C` : '—'}</div></div>
          <div><div className="text-[10px] text-dim">RAM / ZRAM</div><div className="text-ink">{(host.mem_used_mb / 1024).toFixed(1)}/{(host.mem_total_mb / 1024).toFixed(1)}G · {(host.zram_mb / 1024).toFixed(1)}G</div></div>
          <div><div className="text-[10px] text-dim">STORAGE</div><div className="text-ink">{host.disk_total_gb > 0 ? `${host.disk_used_gb.toFixed(1)}/${host.disk_total_gb.toFixed(1)}G` : '—'}</div></div>
          <div><div className="text-[10px] text-dim">CLOUDFLARED</div><div className="text-ink">{ov?.installed ? (ov.version || 'Installed') : 'Missing'}</div></div>
        </div>

        <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-[4px] border border-line bg-canvas px-3 py-2 font-mono text-xs">
          <div className="flex flex-wrap items-center gap-2 text-muted">
            <span className="text-ink">WAN</span>
            <ArrowRight className="size-3 text-dim" />
            <span className={`inline-flex items-center gap-1.5 ${connected > 0 ? 'text-ok' : 'text-warn'}`}>
              <Cloud className="size-3.5" /> Cloudflare Edge ({connected}/{list.length || 2} Ready)
            </span>
            <ArrowRight className="size-3 text-dim" />
            <span className="text-ink">{host.hostname} ({host.primary_ip})</span>
          </div>
          <span className="text-[11px] text-dim">Console: http://{host.hostname}.local:8443</span>
        </div>
      </div>

      {msg && <div className="rounded border border-cobalt/40 bg-cobalt/10 px-3 py-2 font-mono text-xs text-cobalt">{msg}</div>}

      {/* Panel & Apps Tunnel Cards */}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        {list.map((t) => {
          const badge = t.ready
            ? 'border-ok/40 bg-ok/10 text-ok'
            : t.active
            ? 'border-warn/40 bg-warn/10 text-warn'
            : 'border-line text-dim';
          return (
            <div key={t.id} className="card-flat space-y-3 p-4">
              <div className="flex items-start justify-between gap-2">
                <div>
                  <div className="flex items-center gap-2">
                    <span className={`size-2 rounded-full ${t.ready ? 'bg-ok' : t.active ? 'bg-warn' : 'bg-dim'}`} />
                    <h3 className="text-sm font-semibold text-ink">{t.name}</h3>
                    <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase ${badge}`}>{t.status}</span>
                  </div>
                  <div className="mt-1 font-mono text-[11px] text-muted">
                    {t.domain || 'No hostname label set'} · {t.unit} · metrics :{t.metrics_port}
                  </div>
                </div>
                <span className="font-mono text-xs text-dim tabular-nums">
                  {t.ready ? `${t.ready_connections} conns · ${t.protocol}` : '0 conns'}
                </span>
              </div>

              <div className="flex flex-wrap gap-2">
                <button
                  type="button"
                  onClick={() => { setTokenModal(t); setDomainVal(t.domain || ''); setTokenVal(''); setTokenErr(''); }}
                  className="btn-cobalt flex h-8 items-center gap-1.5 px-3 text-xs"
                >
                  <KeyRound className="size-3.5" /> {t.configured ? 'Update Token' : 'Configure Token'}
                </button>
                <button type="button" onClick={() => act(t.id, t.active ? 'restart' : 'start')} className="btn-ghost h-8 px-3 text-xs">
                  {t.active ? 'Restart' : 'Start'}
                </button>
                {t.active && (
                  <button type="button" onClick={() => act(t.id, 'stop')} className="h-8 rounded-[4px] border border-bad/40 px-3 text-xs text-bad hover:bg-bad/10">
                    Stop
                  </button>
                )}
                <button type="button" onClick={() => openLogs(t.unit)} className="btn-ghost flex h-8 items-center gap-1.5 px-3 text-xs">
                  <Terminal className="size-3.5" /> Logs
                </button>
              </div>
            </div>
          );
        })}
      </div>

      {/* No-Public-IP Private LAN Access Card (WARP + Tailscale Mesh WireGuard) */}
      {remote && (
        <div className="card-flat space-y-3 p-4">
          <div>
            <h3 className="text-sm font-semibold text-ink">Private Remote Access (No Public IP / CGNAT)</h3>
            <p className="mt-0.5 text-xs text-muted">{remote.cgnat_note}</p>
          </div>
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            <div className="rounded-[5px] border border-line bg-canvas p-3 text-xs">
              <div className="font-semibold text-ink">1. Cloudflare WARP Private CIDR</div>
              <p className="mt-1 text-muted">Reuses your existing tunnel (zero extra RAM). Add this private route in Cloudflare Zero Trust → Tunnels → Private Network:</p>
              <div className="mt-2 rounded border border-line bg-card px-2.5 py-1.5 font-mono text-[11px] text-cobalt">{remote.warp_cidr}</div>
            </div>
            <div className="rounded-[5px] border border-line bg-canvas p-3 text-xs">
              <div className="flex items-center justify-between">
                <span className="font-semibold text-ink">2. Tailscale Mesh (WireGuard over CGNAT)</span>
                <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${remote.tailscale_running ? 'border-ok/40 text-ok' : 'border-line text-dim'}`}>
                  {remote.tailscale_running ? 'RUNNING' : remote.tailscale_found ? 'INSTALLED' : 'NOT INSTALLED'}
                </span>
              </div>
              <p className="mt-1 text-muted">
                {remote.tailscale_running
                  ? `Connected: ${remote.tailscale_ip} (${remote.tailscale_dns_name})`
                  : 'Run once via SSH: tailscale up --advertise-routes=' + remote.warp_cidr + ' --advertise-exit-node'}
              </p>
              {remote.tailscale_auth_url && !remote.tailscale_running && (
                <a href={remote.tailscale_auth_url} target="_blank" rel="noreferrer" className="mt-2 inline-block text-cobalt hover:underline">
                  Open Tailscale Login →
                </a>
              )}
            </div>
          </div>
        </div>
      )}

      <Modal open={tokenModal !== null} title={`Configure ${tokenModal?.name || 'Tunnel'}`} onClose={() => setTokenModal(null)}>
        <div className="space-y-3 text-xs">
          <p className="text-muted">Paste your Cloudflare Zero Trust tunnel token. It is stored in a root-only <span className="font-mono">0600</span> env file — never exposed in process args or API responses.</p>
          <label className="block text-muted">
            Public Hostname (display label)
            <input value={domainVal} onChange={(e) => setDomainVal(e.target.value)} placeholder="e.g. portix.hashir.one" className="field-input mt-1 h-8 w-full px-2.5 font-mono" />
          </label>
          <label className="block text-muted">
            Cloudflare Tunnel Token
            <input type="password" value={tokenVal} onChange={(e) => setTokenVal(e.target.value)} placeholder="eyJhIjoi..." className="field-input mt-1 h-8 w-full px-2.5 font-mono" />
          </label>
          {tokenErr && <div className="rounded border border-bad/40 bg-bad/10 px-2.5 py-1.5 text-xs text-bad">{tokenErr}</div>}
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setTokenModal(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" onClick={saveToken} className="btn-cobalt h-8 px-4 text-xs">Save & Start Tunnel</button>
        </div>
      </Modal>

      <Modal open={logUnit !== null} title={`Tunnel Logs — ${logUnit || ''}`} onClose={() => setLogUnit(null)}>
        <pre className="max-h-[320px] overflow-auto rounded border border-line bg-canvas p-3 font-mono text-[11px] leading-relaxed text-muted">
          {logs.length ? logs.join('\n') : 'No log entries yet.'}
        </pre>
      </Modal>
    </div>
  );
}

export function ServicesView() {
  const [list, setList] = useState<ServiceStatus[]>([]);
  const [err, setErr] = useState('');
  const load = async () => setList((await api.get<ServiceStatus[]>('/api/server/services')) || []);
  useEffect(() => { void load().catch((e) => setErr(String(e))); }, []);

  const act = async (name: string, a: string) => {
    if ((a === 'stop' || a === 'restart') && ['portixosd', 'ssh', 'NetworkManager'].includes(name)) {
      if (!window.confirm(`${a.toUpperCase()} ${name}? This may interrupt your current session.`)) return;
    }
    setErr('');
    try {
      await api.post(`/api/server/services/${encodeURIComponent(name)}/${a}`);
      await load();
    } catch (e) {
      setErr(String(e));
    }
  };

  return (
    <div className="card-flat overflow-x-auto">
      <div className="flex items-center justify-between border-b border-line px-4 py-3">
        <h2 className="text-sm font-semibold text-ink">Systemd Stack Services</h2>
        <button type="button" onClick={load} className="btn-ghost flex h-7 items-center gap-1 px-2 text-xs">
          <RefreshCw className="size-3" /> Refresh
        </button>
      </div>
      {err && <div className="mx-4 mt-3 rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad">{err}</div>}
      <div className="divide-y divide-linesub text-xs">
        {list.map((s) => (
          <div key={s.name} className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
            <div>
              <div className="flex items-center gap-2 font-mono font-medium text-ink">
                <span className={`size-2 rounded-full ${s.active ? 'bg-ok' : 'bg-bad'}`} />
                {s.name}
              </div>
              <div className="text-[11px] text-muted">{s.description}</div>
            </div>
            <div className="flex items-center gap-1.5">
              <button type="button" onClick={() => act(s.name, 'restart')} className="btn-ghost h-7 px-2.5 text-[11px]">Restart</button>
              <button
                type="button"
                onClick={() => act(s.name, s.active ? 'stop' : 'start')}
                className={`h-7 rounded-[4px] border px-2.5 text-[11px] ${s.active ? 'border-bad/40 text-bad hover:bg-bad/10' : 'border-ok/40 text-ok hover:bg-ok/10'}`}
              >
                {s.active ? 'Stop' : 'Start'}
              </button>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

export function DockerView() {
  const [list, setList] = useState<ContainerItem[]>([]);
  const [err, setErr] = useState('');
  const load = async () => setList((await api.get<ContainerItem[]>('/api/server/docker')) || []);
  useEffect(() => { void load().catch((e) => setErr(String(e))); }, []);

  return (
    <div className="card-flat overflow-x-auto">
      <div className="flex items-center justify-between border-b border-line px-4 py-3">
        <div>
          <h2 className="text-sm font-semibold text-ink">Docker Engine (overlay2)</h2>
          <p className="text-[11px] text-muted">Bridges isolated from table inet portix_netos firewall rules.</p>
        </div>
        <button type="button" onClick={load} className="btn-ghost flex h-7 items-center gap-1 px-2 text-xs">
          <RefreshCw className="size-3" /> Refresh
        </button>
      </div>
      {err && <div className="mx-4 mt-3 rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad">{err}</div>}
      <table className="w-full text-left text-xs">
        <thead>
          <tr className="border-b border-line font-mono text-[10px] uppercase text-dim">
            <th className="py-2 pl-4 pr-3 font-medium">Container</th>
            <th className="py-2 pr-3 font-medium">Image</th>
            <th className="py-2 pr-3 font-medium">Status</th>
            <th className="py-2 pr-3 font-medium">Ports</th>
            <th className="py-2 pr-4 text-right font-medium">Actions</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-linesub font-mono">
          {list.map((c) => (
            <tr key={c.id}>
              <td className="py-2.5 pl-4 pr-3 font-medium text-ink">
                <span className={`mr-2 inline-block size-1.5 rounded-full ${c.state === 'running' ? 'bg-ok' : 'bg-dim'}`} />
                {c.name}
              </td>
              <td className="py-2.5 pr-3 text-muted">{c.image}</td>
              <td className="py-2.5 pr-3 text-muted">{c.status}</td>
              <td className="py-2.5 pr-3 text-dim">{c.ports || '—'}</td>
              <td className="py-2.5 pr-4 text-right">
                <div className="inline-flex gap-1.5 font-sans">
                  <button type="button" onClick={async () => { setErr(''); try { await api.post(`/api/server/docker/${c.id}/restart`); await load(); } catch (e) { setErr(String(e)); } }} className="btn-ghost h-7 px-2 text-[11px]">Restart</button>
                  <button type="button" onClick={async () => { setErr(''); try { await api.post(`/api/server/docker/${c.id}/${c.state === 'running' ? 'stop' : 'start'}`); await load(); } catch (e) { setErr(String(e)); } }} className="btn-ghost h-7 px-2 text-[11px]">
                    {c.state === 'running' ? 'Stop' : 'Start'}
                  </button>
                </div>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function SitesDBView() {
  const [sites, setSites] = useState<SiteItem[]>([]);
  const [dbs, setDBs] = useState<DBItem[]>([]);
  useEffect(() => {
    void api.get<SiteItem[]>('/api/server/sites').then((r) => setSites(r || []));
    void api.get<DBItem[]>('/api/server/databases').then((r) => setDBs(r || []));
  }, []);

  return (
    <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
      <div className="card-flat p-4">
        <h2 className="mb-3 text-sm font-semibold text-ink">Websites & PHP-FPM (Nginx)</h2>
        <div className="divide-y divide-linesub text-xs">
          {sites.length === 0 ? (
            <div className="py-4 text-muted">No Nginx sites enabled yet. Add vhosts under /etc/nginx/sites-enabled/.</div>
          ) : (
            sites.map((s) => (
              <div key={s.domain} className="flex items-center justify-between py-2.5">
                <div>
                  <div className="font-medium text-ink">{s.domain}</div>
                  <div className="font-mono text-[10px] text-dim">{s.root}</div>
                </div>
                <span className="rounded border border-line px-2 py-0.5 font-mono text-[10px] text-cobalt">PHP {s.php_version}</span>
              </div>
            ))
          )}
        </div>
      </div>

      <div className="card-flat p-4">
        <h2 className="mb-3 text-sm font-semibold text-ink">Databases (MariaDB + SQLite WAL)</h2>
        <div className="divide-y divide-linesub text-xs font-mono">
          {dbs.map((d) => (
            <div key={d.name} className="flex items-center justify-between py-2.5">
              <span className="text-ink">{d.name}</span>
              <span className="rounded border border-line px-2 py-0.5 text-[10px] text-muted">{d.engine}</span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

export function StoragePowerView({ host, onRefresh }: { host: HostMetrics; onRefresh: () => void }) {
  const [disks, setDisks] = useState<DiskInfo[]>([]);
  const [confirmPower, setConfirmPower] = useState<'reboot' | 'poweroff' | null>(null);
  const [bright, setBright] = useState(host.screen_brightness || 75);
  const [err, setErr] = useState('');
  useEffect(() => { void api.get<DiskInfo[]>('/api/server/disks').then((r) => setDisks(r || [])).catch((e) => setErr(String(e))); }, []);
  useEffect(() => {
    if (typeof host.screen_brightness === 'number' && host.screen_brightness >= 10) {
      setBright(host.screen_brightness);
    }
  }, [host.screen_brightness]);

  const setPower = async (key: string, value: string) => {
    setErr('');
    try {
      await api.post('/api/server/power', { key, value });
      onRefresh();
    } catch (e) {
      setErr(String(e));
    }
  };

  return (
    <div className="space-y-3">
      {err && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad">{err}</div>}
      <div className="card-flat p-4">
        <h2 className="mb-3 text-sm font-semibold text-ink">Physical Drives & SMART Status</h2>
        <div className="divide-y divide-linesub text-xs font-mono">
          {disks.map((d) => (
            <div key={d.path} className="flex items-center justify-between py-2.5">
              <div>
                <span className="text-ink font-semibold">{d.path}</span>
                <span className="ml-2 font-sans text-muted">{d.model}</span>
                <span className="ml-2 text-dim">{d.size_gb.toFixed(1)} GB · {d.transport}</span>
              </div>
              <span className={`rounded border px-2 py-0.5 text-[10px] ${d.smart === 'FAIL' ? 'border-bad/40 text-bad' : d.is_boot ? 'border-cobalt/40 text-cobalt' : 'border-ok/40 text-ok'}`}>
                {d.smart}
              </span>
            </div>
          ))}
        </div>
      </div>

      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <div className="card-flat p-4 space-y-3">
          <h2 className="text-sm font-semibold text-ink">Laptop Lid-Close & Power Profile</h2>
          <div className="grid grid-cols-3 gap-2">
            {(['server', 'ignore', 'suspend'] as const).map((m) => (
              <button
                key={m}
                type="button"
                onClick={() => setPower('lid', m)}
                className={`rounded-[4px] border px-2 py-2 text-xs capitalize ${host.lid_policy === m ? 'border-cobalt bg-cobalt text-white' : 'border-line text-muted hover:text-ink'}`}
              >
                {m === 'server' ? 'Server (LCD Off)' : m}
              </button>
            ))}
          </div>
          <div className="grid grid-cols-3 gap-2">
            {(['eco', 'balanced', 'turbo'] as const).map((m) => (
              <button
                key={m}
                type="button"
                onClick={() => setPower('power', m)}
                className={`rounded-[4px] border px-2 py-2 text-xs capitalize ${host.power_mode === m ? 'border-cobalt bg-cobalt text-white' : 'border-line text-muted hover:text-ink'}`}
              >
                {m}
              </button>
            ))}
          </div>
          <label className="block text-xs text-muted">
            LCD Backlight Brightness ({bright}%)
            <input
              type="range"
              min={10}
              max={100}
              value={bright}
              onChange={(e) => setBright(Number(e.target.value))}
              onMouseUp={() => void setPower('brightness', String(bright))}
              onTouchEnd={() => void setPower('brightness', String(bright))}
              className="mt-1 w-full accent-cobalt"
            />
          </label>
        </div>

        <div className="card-flat p-4 space-y-3">
          <h2 className="text-sm font-semibold text-ink">Battery Health & System Power</h2>
          <div className="font-mono text-xs text-muted tabular-nums">
            {host.battery_pct >= 0
              ? `Charge: ${host.battery_pct}% · Health: ${host.battery_health}% · ${host.ac_online ? 'AC Online' : 'On Battery'}`
              : 'Desktop / AC Power (no battery)'}
          </div>
          <div className="text-xs text-dim">
            Toshiba Satellite A505 tip: press F2 at boot → Power Management for AC power-loss recovery & Wake-on-LAN.
          </div>
          <div className="flex gap-2 pt-2">
            <button type="button" onClick={() => setConfirmPower('reboot')} className="btn-ghost flex h-9 items-center gap-1.5 px-3 text-xs">
              <RotateCcw className="size-3.5" /> Reboot
            </button>
            <button type="button" onClick={() => setConfirmPower('poweroff')} className="flex h-9 items-center gap-1.5 rounded-[4px] border border-bad/40 px-3 text-xs text-bad hover:bg-bad/10">
              <Power className="size-3.5" /> Power Off
            </button>
          </div>
        </div>
      </div>

      <Modal open={confirmPower !== null} title={confirmPower === 'reboot' ? 'Reboot PortixOS Server?' : 'Shut down PortixOS Server?'} onClose={() => setConfirmPower(null)}>
        <p className="text-xs text-muted">Active gateway traffic, containers, and SSH sessions will pause until the server starts again.</p>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setConfirmPower(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button
            type="button"
            onClick={async () => {
              const k = confirmPower!;
              setConfirmPower(null);
              await setPower(k, 'now');
            }}
            className="rounded-[4px] bg-bad px-3 py-1.5 text-xs font-medium text-white"
          >
            Confirm {confirmPower}
          </button>
        </div>
      </Modal>
    </div>
  );
}
