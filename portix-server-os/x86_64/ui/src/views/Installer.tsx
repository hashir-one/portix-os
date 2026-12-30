import { useEffect, useRef, useState } from 'react';
import { Check, HardDrive, Shield, Server, Keyboard as KbdIcon, Copy } from 'lucide-react';
import { api, copyText } from '../api';
import { PortixLogo } from '../components/PortixLogo';
import type { DiskInfo, GatewayMode } from '../types';

const STEPS = ['Welcome', 'Identity', 'Gateway Mode', 'Target Disk', 'Review', 'Install'];

export function InstallerView({ oskOpen, onOpenOSK, onDone }: { oskOpen: boolean; onOpenOSK: () => void; onDone: () => void }) {
  const [step, setStep] = useState(0);
  const [disks, setDisks] = useState<DiskInfo[]>([]);
  const [selectedDisk, setSelectedDisk] = useState('');
  const [scheme, setScheme] = useState<'mbr' | 'gpt'>('mbr');
  const [hostname, setHostname] = useState('portix-server');
  const [password, setPassword] = useState('');
  const [timezone, setTimezone] = useState('Asia/Kolkata');
  const [profile, setProfile] = useState<'full' | 'minimal'>('full');
  const [lid, setLid] = useState<'server' | 'ignore' | 'suspend'>('server');
  const [gwMode, setGwMode] = useState<GatewayMode>('host');
  const [pct, setPct] = useState(0);
  const [phase, setPhase] = useState('');
  const [stage, setStage] = useState('Ready');
  const [logs, setLogs] = useState<string[]>([]);
  const [elapsed, setElapsed] = useState(0);
  const [copied, setCopied] = useState(false);
  const [err, setErr] = useState('');
  const [done, setDone] = useState(false);
  const logEndRef = useRef<HTMLDivElement | null>(null);
  const startRef = useRef<number>(0);

  useEffect(() => {
    void api.get<DiskInfo[]>('/api/installer/disks').then((list) => {
      const ds = list || [];
      setDisks(ds);
      const first = ds.find((d) => !d.is_boot);
      if (first) setSelectedDisk(first.path);
    });
    // Recover an in-progress installation cleanly if /installer is reloaded mid-wipe!
    void api.get<{ running: boolean; pct: number; phase?: string; stage: string; error: string; logs: string[]; done: boolean }>('/api/installer/status').then((st) => {
      if (st.running || (st.pct > 0 && !st.done)) {
        setPct(st.pct);
        if (st.phase) setPhase(st.phase);
        setStage(st.stage || 'Installing...');
        setLogs(st.logs || []);
        setErr(st.error || '');
        setDone(false);
        startRef.current = Date.now();
        setStep(5);
      }
    }).catch(() => {});
  }, []);

  useEffect(() => {
    if (step !== 5 || done) return;
    if (!startRef.current) startRef.current = Date.now();
    const t = setInterval(async () => {
      try {
        const st = await api.get<{ pct: number; phase?: string; stage: string; error: string; logs: string[]; done: boolean }>('/api/installer/status');
        setPct(st.pct);
        if (st.phase) setPhase(st.phase);
        setStage(st.stage);
        setLogs(st.logs || []);
        setElapsed(Math.floor((Date.now() - startRef.current) / 1000));
        if (st.error) setErr(st.error);
        if (st.done) setDone(true);
      } catch { /* retry next tick */ }
    }, 600);
    return () => clearInterval(t);
  }, [step, done]);

  useEffect(() => {
    logEndRef.current?.scrollIntoView({ behavior: 'auto', block: 'end' });
  }, [logs.length]);

  const startInstall = async () => {
    setErr('');
    setDone(false);
    setLogs([]);
    setPct(0);
    setPhase('unmount');
    setElapsed(0);
    startRef.current = Date.now();
    setStage('Starting installer...');
    try {
      await api.post('/api/installer/start', { disk: selectedDisk, scheme, hostname, password, timezone, profile, lid, gw_mode: gwMode });
      setStep(5);
    } catch (e) {
      const msg = String(e);
      if (msg.toLowerCase().includes('already running')) {
        // Attach to running install instead of faking a failure!
        setStep(5);
        return;
      }
      setErr(msg);
      setStage('Failed to start');
      setDone(true);
      setStep(5);
    }
  };

  return (
    <div className={`flex min-h-screen justify-center bg-canvas px-6 ${oskOpen ? 'items-start pt-4' : 'items-center py-6'}`}>
      <div className={`card-flat flex w-full max-w-[980px] overflow-hidden shadow-2xl ${oskOpen ? 'min-h-[430px]' : 'min-h-[540px]'}`}>
        {/* Left Step Rail */}
        <aside className="w-[216px] shrink-0 border-r border-line bg-rail p-5 flex flex-col justify-between">
          <div>
            <div className="flex items-center gap-2.5 pb-4 border-b border-line">
              <PortixLogo size={30} />
              <div>
                <div className="text-sm font-semibold text-ink">PortixOS</div>
                <div className="font-mono text-[10px] text-dim">Server Installer</div>
              </div>
            </div>
            <div className="mt-4 space-y-1">
              {STEPS.map((s, i) => (
                <div
                  key={s}
                  className={`flex items-center gap-2.5 rounded-[4px] px-2.5 py-2 text-xs ${
                    i === step ? 'bg-elevated text-ink font-medium' : i < step ? 'text-ok' : 'text-dim'
                  }`}
                >
                  <span className={`flex size-4 items-center justify-center rounded-full border font-mono text-[10px] ${
                    i < step ? 'border-ok bg-ok/15 text-ok' : i === step ? 'border-cobalt text-cobalt' : 'border-line text-dim'
                  }`}>
                    {i < step ? <Check className="size-2.5" /> : i + 1}
                  </span>
                  {s}
                </div>
              ))}
            </div>
          </div>
          <div className="space-y-2 border-t border-line pt-3">
            <button type="button" onClick={onOpenOSK} className="btn-ghost flex h-8 w-full items-center justify-center gap-1.5 text-xs">
              <KbdIcon className="size-3.5" /> On-Screen Keyboard
            </button>
            <div className="font-mono text-[10px] text-dim">Debian 12 LTS · BIOS/UEFI</div>
          </div>
        </aside>

        {/* Main Content */}
        <main className="flex flex-1 flex-col justify-between p-6">
          <div className="space-y-4">
            {step === 0 && (
              <div className="space-y-4">
                <h1 className="text-xl font-semibold text-ink">Install PortixOS Server</h1>
                <p className="text-sm text-muted max-w-xl">
                  All-in-one Hosting Server, Home Firewall & Bandwidth Controller built on Debian 12 (systemd, NetworkManager, nftables, Docker, Nginx, PHP, MariaDB).
                </p>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3 pt-2">
                  {[
                    [Server, 'All-in-One Stack', 'Docker, Nginx, PHP-FPM, MariaDB & Tunnels built in.'],
                    [Shield, 'Firewall & Quotas', 'Single-NIC or Dual-NIC GW with per-device Mbps caps & GB quotas.'],
                    [HardDrive, 'Legacy + UEFI', 'Dual GRUB2 boots Toshiba A505 BIOS/MBR & modern UEFI.'],
                  ].map(([Icon, t, d]) => {
                    const Ic = Icon as typeof Server;
                    return (
                      <div key={String(t)} className="rounded-[6px] border border-line bg-canvas p-3.5">
                        <Ic className="size-4 text-cobalt" />
                        <div className="mt-2 text-xs font-semibold text-ink">{t as string}</div>
                        <div className="mt-1 text-[11px] text-muted">{d as string}</div>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            {step === 1 && (
              <div className="space-y-3 max-w-md">
                <h2 className="text-lg font-semibold text-ink">Server Identity & Security</h2>
                <label className="block text-xs text-muted">Hostname
                  <input value={hostname} onChange={(e) => setHostname(e.target.value)} className="field-input mt-1 h-9 w-full px-3 font-mono text-xs" />
                </label>
                <label className="block text-xs text-muted">Root / SSH Password (blank keeps default &apos;portixos&apos;)
                  <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} className="field-input mt-1 h-9 w-full px-3 text-xs" />
                </label>
                <label className="block text-xs text-muted">Timezone
                  <select value={timezone} onChange={(e) => setTimezone(e.target.value)} className="field-input mt-1 h-9 w-full px-3 text-xs">
                    <option value="Asia/Kolkata">Asia/Kolkata</option>
                    <option value="UTC">UTC</option>
                    <option value="Europe/London">Europe/London</option>
                    <option value="America/New_York">America/New_York</option>
                  </select>
                </label>
              </div>
            )}

            {step === 2 && (
              <div className="space-y-4">
                <h2 className="text-lg font-semibold text-ink">Default Mode, Profile & Lid Care</h2>
                <div className="grid grid-cols-3 gap-2">
                  {([
                    ['host', 'Host Only', 'Server only (safe default)'],
                    ['single-nic-gw', 'Single-NIC GW', '1 port DHCP gateway'],
                    ['dual-nic-gw', 'Dual-NIC GW', 'WAN + LAN router'],
                  ] as const).map(([m, t, s]) => (
                    <button key={m} type="button" onClick={() => setGwMode(m)} className={`rounded-[6px] border p-3 text-left ${gwMode === m ? 'border-cobalt bg-cobalt/10' : 'border-line bg-canvas'}`}>
                      <div className="text-xs font-semibold text-ink">{t}</div>
                      <div className="mt-1 text-[11px] text-muted">{s}</div>
                    </button>
                  ))}
                </div>
                <div className="grid grid-cols-2 gap-2">
                  <button type="button" onClick={() => setProfile('full')} className={`rounded-[6px] border p-3 text-left text-xs ${profile === 'full' ? 'border-cobalt bg-cobalt/10' : 'border-line bg-canvas'}`}>
                    <div className="font-semibold text-ink">Full Hosting + NetOS</div>
                    <div className="text-[11px] text-muted">Docker, Nginx, PHP, MariaDB & Firewall</div>
                  </button>
                  <button type="button" onClick={() => setProfile('minimal')} className={`rounded-[6px] border p-3 text-left text-xs ${profile === 'minimal' ? 'border-cobalt bg-cobalt/10' : 'border-line bg-canvas'}`}>
                    <div className="font-semibold text-ink">Minimal Gateway</div>
                    <div className="text-[11px] text-muted">Firewall, NetOS, SSH & Panel only</div>
                  </button>
                </div>
                <div className="grid grid-cols-3 gap-2">
                  {(['server', 'ignore', 'suspend'] as const).map((l) => (
                    <button key={l} type="button" onClick={() => setLid(l)} className={`rounded-[4px] border py-2 text-xs capitalize ${lid === l ? 'border-cobalt bg-cobalt text-white' : 'border-line text-muted'}`}>
                      Lid: {l === 'server' ? 'Server (LCD Off)' : l}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {step === 3 && (
              <div className="space-y-3">
                <h2 className="text-lg font-semibold text-ink">Select Target Disk</h2>
                <div className="space-y-2">
                  {disks.map((d) => (
                    <button
                      key={d.path}
                      type="button"
                      disabled={d.is_boot}
                      onClick={() => setSelectedDisk(d.path)}
                      className={`flex w-full items-center justify-between rounded-[6px] border p-3 text-left text-xs ${
                        d.is_boot ? 'opacity-45 border-line bg-canvas cursor-not-allowed' : selectedDisk === d.path ? 'border-cobalt bg-cobalt/10' : 'border-line bg-canvas'
                      }`}
                    >
                      <div>
                        <span className="font-mono font-semibold text-ink">{d.path}</span>
                        <span className="ml-2 text-muted">{d.model}</span>
                        <span className="ml-2 font-mono text-dim">{d.size_gb.toFixed(1)} GB · {d.transport}</span>
                      </div>
                      <span className="font-mono text-[10px]">{d.is_boot ? 'LOCKED · BOOT' : selectedDisk === d.path ? 'SELECTED' : d.smart}</span>
                    </button>
                  ))}
                </div>
                <div className="grid grid-cols-2 gap-2 pt-2">
                  <button type="button" onClick={() => setScheme('mbr')} className={`rounded-[4px] border py-2 text-xs ${scheme === 'mbr' ? 'border-cobalt bg-cobalt/10 text-cobalt' : 'border-line text-muted'}`}>
                    MBR (Recommended for Legacy BIOS / A505)
                  </button>
                  <button type="button" onClick={() => setScheme('gpt')} className={`rounded-[4px] border py-2 text-xs ${scheme === 'gpt' ? 'border-cobalt bg-cobalt/10 text-cobalt' : 'border-line text-muted'}`}>
                    GPT (UEFI + bios_grub fallback)
                  </button>
                </div>
              </div>
            )}

            {step === 4 && (
              <div className="space-y-3">
                <h2 className="text-lg font-semibold text-ink">Review & Confirm</h2>
                <div className="divide-y divide-linesub rounded-[6px] border border-line bg-canvas px-4 text-xs font-mono">
                  {[
                    ['Target Disk', selectedDisk],
                    ['Partition Table', scheme.toUpperCase()],
                    ['Hostname', hostname],
                    ['Timezone', timezone],
                    ['Profile', profile],
                    ['Default Gateway Mode', gwMode],
                    ['Lid Policy', lid],
                  ].map(([k, v]) => (
                    <div key={k} className="flex justify-between py-2.5">
                      <span className="font-sans text-muted">{k}</span>
                      <span className="text-ink">{v}</span>
                    </div>
                  ))}
                </div>
                <p className="text-xs text-warn">All existing data on {selectedDisk} will be permanently erased.</p>
              </div>
            )}

            {step === 5 && (
              <div className="space-y-3">
                <div className="flex items-center justify-between gap-2">
                  <h2 className="text-lg font-semibold text-ink">{done ? (err ? 'Installation Failed' : 'Installation Complete!') : 'Installing PortixOS Server...'}</h2>
                  <span className="font-mono text-xs text-dim tabular-nums">
                    {Math.floor(elapsed / 60)}:{String(elapsed % 60).padStart(2, '0')} elapsed
                  </span>
                </div>
                <div className="flex flex-wrap gap-1.5 font-mono text-[10px]">
                  {[
                    ['unmount', 'Prepare'],
                    ['partition', 'Partition'],
                    ['format', 'Format'],
                    ['extract', 'Extract OS'],
                    ['configure', 'Configure'],
                    ['bootloader', 'GRUB2'],
                    ['finalize', 'Sync'],
                  ].map(([k, lbl], idx, arr) => {
                    const order = arr.map((x) => x[0]);
                    const curIdx = done && !err ? arr.length : order.indexOf(phase);
                    const isDone = curIdx > idx;
                    const isAct = curIdx === idx && !done;
                    return (
                      <span
                        key={k}
                        className={`rounded border px-2 py-0.5 ${
                          isDone ? 'border-ok/40 bg-ok/10 text-ok' : isAct ? 'border-cobalt bg-cobalt/15 text-cobalt' : 'border-line text-dim'
                        }`}
                      >
                        {isDone ? '✓ ' : isAct ? '● ' : ''}{lbl}
                      </span>
                    );
                  })}
                </div>
                <div className="flex justify-between font-mono text-xs tabular-nums">
                  <span className="text-muted truncate pr-2">{stage}</span>
                  <span className="text-cobalt shrink-0">{pct}%</span>
                </div>
                <div className="h-2 w-full rounded bg-elevated">
                  <div className="h-2 rounded bg-cobalt transition-all" style={{ width: `${pct}%` }} />
                </div>
                {err && <div className="rounded border border-bad/40 bg-bad/10 p-2.5 text-xs text-bad">{err}</div>}
                <div className="space-y-1">
                  <div className="flex items-center justify-between font-mono text-[10px] text-dim">
                    <span>INSTALLATION LOG ({logs.length} lines · idle I/O priority keeps mouse smooth)</span>
                    <button
                      type="button"
                      onClick={async () => {
                        if (await copyText(logs.join('\n'))) {
                          setCopied(true);
                          setTimeout(() => setCopied(false), 1500);
                        }
                      }}
                      className="inline-flex items-center gap-1 hover:text-ink"
                    >
                      <Copy className="size-3" /> {copied ? 'Copied' : 'Copy Log'}
                    </button>
                  </div>
                  <div className="h-[220px] overflow-auto rounded border border-line bg-canvas p-3 font-mono text-[11px] leading-relaxed text-muted">
                    {logs.length === 0 ? (
                      <span className="text-dim">Waiting for installer output…</span>
                    ) : (
                      logs.map((l, i) => <div key={i} className={l.includes('[ERROR]') ? 'text-bad' : l.includes('[DONE]') ? 'text-ok' : ''}>{l}</div>)
                    )}
                    <div ref={logEndRef} />
                  </div>
                </div>
              </div>
            )}
          </div>

          <div className="flex items-center justify-between border-t border-line pt-4">
            {step > 0 && step < 5 ? (
              <button type="button" onClick={() => setStep(step - 1)} className="btn-ghost h-9 px-4 text-xs">Back</button>
            ) : (
              <button type="button" onClick={onDone} className="text-xs text-muted hover:text-ink">Open Live Console</button>
            )}
            {step < 4 && (
              <button type="button" onClick={() => setStep(step + 1)} className="btn-cobalt h-9 px-5 text-xs">Continue</button>
            )}
            {step === 4 && (
              <button type="button" disabled={!selectedDisk} onClick={startInstall} className="rounded-[4px] bg-bad px-5 py-2 text-xs font-medium text-white">Erase & Install</button>
            )}
            {step === 5 && done && (
              <div className="flex items-center gap-2">
                {!err && (
                  <button type="button" onClick={() => void api.post('/api/server/power', { key: 'reboot', value: '' })} className="btn-cobalt h-9 px-5 text-xs">Reboot Now</button>
                )}
                <button type="button" onClick={onDone} className="btn-ghost h-9 px-4 text-xs">Open Console</button>
              </div>
            )}
          </div>
        </main>
      </div>
    </div>
  );
}
