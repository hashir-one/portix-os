import { useEffect, useState } from 'react';
import { RefreshCw, Power, RotateCcw } from 'lucide-react';
import { api } from '../api';
import { Modal } from '../components/Modal';
import type { ContainerItem, DBItem, DiskInfo, HostMetrics, ServiceStatus, SiteItem } from '../types';

export function ServicesView() {
  const [list, setList] = useState<ServiceStatus[]>([]);
  const load = async () => setList((await api.get<ServiceStatus[]>('/api/server/services')) || []);
  useEffect(() => { void load(); }, []);

  const act = async (name: string, a: string) => {
    await api.post(`/api/server/services/${encodeURIComponent(name)}/${a}`);
    await load();
  };

  return (
    <div className="card-flat overflow-x-auto">
      <div className="flex items-center justify-between border-b border-line px-4 py-3">
        <h2 className="text-sm font-semibold text-ink">Systemd Stack Services</h2>
        <button type="button" onClick={load} className="btn-ghost flex h-7 items-center gap-1 px-2 text-xs">
          <RefreshCw className="size-3" /> Refresh
        </button>
      </div>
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
  const load = async () => setList((await api.get<ContainerItem[]>('/api/server/docker')) || []);
  useEffect(() => { void load(); }, []);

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
                  <button type="button" onClick={async () => { await api.post(`/api/server/docker/${c.id}/restart`); await load(); }} className="btn-ghost h-7 px-2 text-[11px]">Restart</button>
                  <button type="button" onClick={async () => { await api.post(`/api/server/docker/${c.id}/${c.state === 'running' ? 'stop' : 'start'}`); await load(); }} className="btn-ghost h-7 px-2 text-[11px]">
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
  const [bright, setBright] = useState(75);
  useEffect(() => { void api.get<DiskInfo[]>('/api/server/disks').then((r) => setDisks(r || [])); }, []);

  const setPower = async (key: string, value: string) => {
    await api.post('/api/server/power', { key, value });
    onRefresh();
  };

  return (
    <div className="space-y-3">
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
