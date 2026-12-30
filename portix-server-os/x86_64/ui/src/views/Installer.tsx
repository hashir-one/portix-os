import { useCallback, useEffect, useRef, useState } from 'react';
import { Check, HardDrive, Shield, Server, Keyboard as KbdIcon, Copy, RefreshCw, AlertTriangle } from 'lucide-react';
import { api, copyText, errText } from '../api';
import { Modal } from '../components/Modal';
import { PortixLogo } from '../components/PortixLogo';
import type { DiskInfo, GatewayMode } from '../types';

const STEPS = ['Welcome', 'Identity', 'Gateway Mode', 'Target Disk', 'Review', 'Install'];

const TIMEZONES = [
  'UTC',
  'Asia/Kolkata',
  'Asia/Dubai',
  'Asia/Singapore',
  'Asia/Tokyo',
  'Europe/London',
  'Europe/Berlin',
  'Europe/Paris',
  'America/New_York',
  'America/Chicago',
  'America/Los_Angeles',
  'Australia/Sydney',
];

const KEYMAPS = [
  ['us', 'US English (QWERTY)'],
  ['gb', 'UK English'],
  ['de', 'German (QWERTZ)'],
  ['fr', 'French (AZERTY)'],
  ['es', 'Spanish'],
  ['in', 'Indian English'],
] as const;

const HOSTNAME_RE = /^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$/;

interface InstallerStatus {
  running: boolean;
  pct: number;
  phase?: string;
  stage: string;
  error: string;
  logs: string[];
  done: boolean;
}

export function InstallerView({ oskOpen, onOpenOSK, onDone }: { oskOpen: boolean; onOpenOSK: () => void; onDone: () => void }) {
  const [step, setStep] = useState(0);
  const [disks, setDisks] = useState<DiskInfo[]>([]);
  const [disksLoading, setDisksLoading] = useState(true);
  const [disksErr, setDisksErr] = useState('');
  const [selectedDisk, setSelectedDisk] = useState('');
  const [scheme, setScheme] = useState<'mbr' | 'gpt'>('mbr');
  const [hostname, setHostname] = useState('portix-server');
  const [password, setPassword] = useState('');
  const [passwordConfirm, setPasswordConfirm] = useState('');
  const [keymap, setKeymap] = useState('us');
  const [timezone, setTimezone] = useState('Asia/Kolkata');
  const [profile, setProfile] = useState<'full' | 'minimal'>('full');
  const [lid, setLid] = useState<'server' | 'ignore' | 'suspend'>('server');
  const [gwMode, setGwMode] = useState<GatewayMode>('host');
  const [identityErr, setIdentityErr] = useState('');
  const [starting, setStarting] = useState(false);
  const [pct, setPct] = useState(0);
  const [phase, setPhase] = useState('');
  const [stage, setStage] = useState('Ready');
  const [logs, setLogs] = useState<string[]>([]);
  const [elapsed, setElapsed] = useState(0);
  const [copied, setCopied] = useState(false);
  const [copyErr, setCopyErr] = useState('');
  const [err, setErr] = useState('');
  const [done, setDone] = useState(false);
  const [confirmReboot, setConfirmReboot] = useState(false);
  const [rebooting, setRebooting] = useState(false);
  const [rebootErr, setRebootErr] = useState('');
  const [rebootSent, setRebootSent] = useState(false);
  const [confirmLeave, setConfirmLeave] = useState(false);

  const logBoxRef = useRef<HTMLDivElement | null>(null);
  const stickBottomRef = useRef(true);
  const startRef = useRef<number>(0);
  const copyTimerRef = useRef<number | null>(null);

  const loadDisks = useCallback(async () => {
    setDisksLoading(true);
    setDisksErr('');
    try {
      const list = await api.get<DiskInfo[]>('/api/installer/disks');
      const ds = list || [];
      setDisks(ds);
      setSelectedDisk((cur) => {
        if (cur && ds.some((d) => d.path === cur && !d.is_boot)) return cur;
        return ds.find((d) => !d.is_boot)?.path || '';
      });
    } catch (e) {
      setDisksErr(errText(e));
    } finally {
      setDisksLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadDisks();
    // Recover an in-progress installation cleanly if /installer is reloaded mid-wipe.
    void api.get<InstallerStatus>('/api/installer/status').then((st) => {
      if (st.running || (st.pct > 0 && !st.done)) {
        setPct(st.pct);
        if (st.phase) setPhase(st.phase);
        setStage(st.stage || 'Installing...');
        setLogs(st.logs || []);
        setErr(st.error || '');
        setDone(Boolean(st.done));
        startRef.current = Date.now();
        setStep(5);
      }
    }).catch(() => {});
    return () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    };
  }, [loadDisks]);

  // Chained setTimeout polling prevents overlapping requests on slow I/O.
  useEffect(() => {
    if (step !== 5 || done) return;
    if (!startRef.current) startRef.current = Date.now();
    let cancelled = false;
    let timer: number | null = null;
    const poll = async () => {
      try {
        const st = await api.get<InstallerStatus>('/api/installer/status');
        if (cancelled) return;
        setPct(Math.max(0, Math.min(100, st.pct || 0)));
        if (st.phase) setPhase(st.phase);
        setStage(st.stage || '');
        setLogs(st.logs || []);
        setElapsed(Math.floor((Date.now() - startRef.current) / 1000));
        if (st.error) setErr(st.error);
        if (st.done) {
          setDone(true);
          return;
        }
      } catch { /* retry next tick */ }
      if (!cancelled) {
        timer = window.setTimeout(() => void poll(), 600);
      }
    };
    timer = window.setTimeout(() => void poll(), 400);
    return () => {
      cancelled = true;
      if (timer !== null) window.clearTimeout(timer);
    };
  }, [step, done]);

  // Sticky auto-scroll that keeps following past the 400-line log ring buffer cap.
  const lastLog = logs.length > 0 ? logs[logs.length - 1] : '';
  useEffect(() => {
    const el = logBoxRef.current;
    if (el && stickBottomRef.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [logs.length, lastLog]);

  const validateIdentity = () => {
    const hn = hostname.trim();
    if (!HOSTNAME_RE.test(hn)) {
      setIdentityErr('Hostname must be 1–63 characters (letters, digits, hyphens; cannot start or end with a hyphen).');
      return false;
    }
    if (/[\r\n\0]/.test(password)) {
      setIdentityErr('Password cannot contain line breaks or control characters.');
      return false;
    }
    if (password && password.length < 8) {
      setIdentityErr('Password must be at least 8 characters (or leave blank to keep console-only until set).');
      return false;
    }
    if (password !== passwordConfirm) {
      setIdentityErr('Password confirmation does not match.');
      return false;
    }
    setHostname(hn);
    setIdentityErr('');
    return true;
  };

  const handleNext = () => {
    if (step === 1 && !validateIdentity()) return;
    if (step === 3 && !selectedDisk) return;
    setStep((s) => Math.min(4, s + 1));
  };

  const startInstall = async () => {
    if (starting || !selectedDisk) return;
    setStarting(true);
    setErr('');
    setDone(false);
    setLogs([]);
    setPct(0);
    setPhase('unmount');
    setElapsed(0);
    setRebootSent(false);
    setRebootErr('');
    stickBottomRef.current = true;
    startRef.current = Date.now();
    setStage('Starting installer...');
    try {
      await api.post('/api/installer/start', {
        disk: selectedDisk,
        scheme,
        hostname: hostname.trim(),
        password,
        keymap,
        timezone,
        profile,
        lid,
        gw_mode: gwMode,
      });
      setStep(5);
    } catch (e) {
      const msg = errText(e);
      if (msg.toLowerCase().includes('already running')) {
        setStep(5);
        return;
      }
      setErr(msg);
      setStage('Failed to start');
      setDone(true);
      setStep(5);
    } finally {
      setStarting(false);
    }
  };

  const doReboot = async () => {
    setRebooting(true);
    setRebootErr('');
    try {
      await api.post('/api/installer/reboot');
      setRebootSent(true);
      setConfirmReboot(false);
    } catch (e) {
      setRebootErr(errText(e));
    } finally {
      setRebooting(false);
    }
  };

  const handleLeaveConsole = () => {
    if (step === 5 && !done) {
      setConfirmLeave(true);
      return;
    }
    onDone();
  };

  return (
    <div className={`flex min-h-screen justify-center bg-canvas px-3 sm:px-6 ${oskOpen ? 'items-start pt-3 pb-72' : 'items-center py-4 sm:py-6'}`}>
      <div className={`card-flat flex w-full max-w-[980px] flex-col md:flex-row overflow-hidden shadow-2xl ${oskOpen ? 'min-h-[430px]' : 'min-h-[540px]'}`}>
        {/* Step Rail (horizontal compact strip on mobile, left rail on desktop) */}
        <aside className="flex w-full shrink-0 flex-col justify-between border-b border-line bg-rail p-4 md:w-[220px] md:border-b-0 md:border-r md:p-5">
          <div>
            <div className="flex items-center justify-between gap-2 pb-3 border-b border-line md:justify-start md:pb-4">
              <div className="flex items-center gap-2.5">
                <PortixLogo size={30} />
                <div>
                  <div className="text-sm font-semibold text-ink">PortixOS</div>
                  <div className="font-mono text-[10px] text-dim">Server Installer</div>
                </div>
              </div>
              <button
                type="button"
                onClick={onOpenOSK}
                className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs md:hidden"
                aria-label="Toggle On-Screen Keyboard"
              >
                <KbdIcon className="size-3.5" /> OSK
              </button>
            </div>
            <div className="mt-3 flex gap-1 overflow-x-auto pb-1 md:mt-4 md:flex-col md:space-y-1 md:overflow-visible md:pb-0">
              {STEPS.map((s, i) => (
                <div
                  key={s}
                  aria-current={i === step ? 'step' : undefined}
                  className={`flex shrink-0 items-center gap-2 rounded-[4px] px-2.5 py-2 text-xs whitespace-nowrap ${
                    i === step ? 'bg-elevated text-ink font-medium' : i < step ? 'text-ok' : 'text-dim'
                  }`}
                >
                  <span className={`flex size-4 shrink-0 items-center justify-center rounded-full border font-mono text-[10px] ${
                    i < step ? 'border-ok bg-ok/15 text-ok' : i === step ? 'border-cobalt text-cobalt' : 'border-line text-dim'
                  }`}>
                    {i < step ? <Check className="size-2.5" /> : i + 1}
                  </span>
                  {s}
                </div>
              ))}
            </div>
          </div>
          <div className="hidden space-y-2 border-t border-line pt-3 md:block">
            <button type="button" onClick={onOpenOSK} className="btn-ghost flex h-9 w-full items-center justify-center gap-1.5 text-xs">
              <KbdIcon className="size-3.5" /> On-Screen Keyboard
            </button>
            <div className="font-mono text-[10px] text-dim">Debian 12 LTS · BIOS/UEFI</div>
          </div>
        </aside>

        {/* Main Content */}
        <main className="flex min-w-0 flex-1 flex-col justify-between p-4 sm:p-6">
          <div className="space-y-4">
            {step === 0 && (
              <div className="space-y-4">
                <h1 className="text-xl font-semibold text-ink">Install PortixOS Server</h1>
                <p className="max-w-xl text-sm text-muted">
                  All-in-one Hosting Server, Home Firewall &amp; Bandwidth Controller built on Debian 12 (systemd, NetworkManager, nftables, Docker, Nginx, PHP, MariaDB).
                </p>
                <div className="grid grid-cols-1 gap-3 pt-2 sm:grid-cols-3">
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
              <form
                className="max-w-md space-y-3"
                onSubmit={(e) => {
                  e.preventDefault();
                  handleNext();
                }}
              >
                <h2 className="text-lg font-semibold text-ink">Server Identity &amp; Security</h2>
                <label className="block text-xs text-muted">Hostname
                  <input
                    value={hostname}
                    onChange={(e) => { setHostname(e.target.value); setIdentityErr(''); }}
                    maxLength={63}
                    autoComplete="off"
                    className="field-input mt-1 h-9 w-full px-3 font-mono text-xs"
                  />
                </label>
                <label className="block text-xs text-muted">Root / SSH Password (min 8 chars; blank locks SSH password login)
                  <input
                    type="password"
                    value={password}
                    onChange={(e) => { setPassword(e.target.value); setIdentityErr(''); }}
                    autoComplete="new-password"
                    placeholder="Recommended: 8+ characters"
                    className="field-input mt-1 h-9 w-full px-3 text-xs"
                  />
                </label>
                <label className="block text-xs text-muted">Confirm Password
                  <input
                    type="password"
                    value={passwordConfirm}
                    onChange={(e) => { setPasswordConfirm(e.target.value); setIdentityErr(''); }}
                    autoComplete="new-password"
                    placeholder="Re-enter password"
                    className="field-input mt-1 h-9 w-full px-3 text-xs"
                  />
                </label>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="block text-xs text-muted">Timezone
                    <select value={timezone} onChange={(e) => setTimezone(e.target.value)} className="field-input mt-1 h-9 w-full px-3 text-xs">
                      {TIMEZONES.map((tz) => (
                        <option key={tz} value={tz}>{tz}</option>
                      ))}
                    </select>
                  </label>
                  <label className="block text-xs text-muted">Keyboard Layout
                    <select value={keymap} onChange={(e) => setKeymap(e.target.value)} className="field-input mt-1 h-9 w-full px-3 text-xs">
                      {KEYMAPS.map(([code, label]) => (
                        <option key={code} value={code}>{label}</option>
                      ))}
                    </select>
                  </label>
                </div>
                {identityErr && (
                  <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">
                    {identityErr}
                  </div>
                )}
              </form>
            )}

            {step === 2 && (
              <div className="space-y-4">
                <h2 className="text-lg font-semibold text-ink">Default Mode, Profile &amp; Lid Care</h2>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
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
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <button type="button" onClick={() => setProfile('full')} className={`rounded-[6px] border p-3 text-left text-xs ${profile === 'full' ? 'border-cobalt bg-cobalt/10' : 'border-line bg-canvas'}`}>
                    <div className="font-semibold text-ink">Full Hosting + NetOS</div>
                    <div className="text-[11px] text-muted">Docker, Nginx, PHP, MariaDB &amp; Firewall</div>
                  </button>
                  <button type="button" onClick={() => setProfile('minimal')} className={`rounded-[6px] border p-3 text-left text-xs ${profile === 'minimal' ? 'border-cobalt bg-cobalt/10' : 'border-line bg-canvas'}`}>
                    <div className="font-semibold text-ink">Minimal Gateway</div>
                    <div className="text-[11px] text-muted">Firewall, NetOS, SSH &amp; Panel only</div>
                  </button>
                </div>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                  {(['server', 'ignore', 'suspend'] as const).map((l) => (
                    <button
                      key={l}
                      type="button"
                      onClick={() => setLid(l)}
                      className={`h-9 rounded-[4px] border px-3 text-xs capitalize ${lid === l ? 'border-cobalt bg-cobalt text-white' : 'border-line text-muted hover:text-ink'}`}
                    >
                      Lid: {l === 'server' ? 'Server (LCD Off)' : l}
                    </button>
                  ))}
                </div>
              </div>
            )}

            {step === 3 && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <h2 className="text-lg font-semibold text-ink">Select Target Disk</h2>
                  <button type="button" onClick={() => void loadDisks()} disabled={disksLoading} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
                    <RefreshCw className={`size-3.5 ${disksLoading ? 'animate-spin' : ''}`} /> Reload Disks
                  </button>
                </div>
                {disksErr && (
                  <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">
                    Failed to list disks: {disksErr}
                  </div>
                )}
                <div className="space-y-2">
                  {disksLoading ? (
                    <div className="rounded-[6px] border border-line bg-canvas p-4 text-center font-mono text-xs text-dim">
                      Scanning storage devices...
                    </div>
                  ) : disks.length === 0 ? (
                    <div className="rounded-[6px] border border-line bg-canvas p-4 text-center text-xs text-muted">
                      No target disks detected. Attach a drive and click Reload Disks.
                    </div>
                  ) : (
                    disks.map((d) => (
                      <button
                        key={d.path}
                        type="button"
                        disabled={d.is_boot}
                        onClick={() => setSelectedDisk(d.path)}
                        className={`flex w-full flex-wrap items-center justify-between gap-2 rounded-[6px] border p-3 text-left text-xs ${
                          d.is_boot ? 'opacity-45 border-line bg-canvas cursor-not-allowed' : selectedDisk === d.path ? 'border-cobalt bg-cobalt/10' : 'border-line bg-canvas hover:border-muted/60'
                        }`}
                      >
                        <div className="min-w-0">
                          <span className="font-mono font-semibold text-ink">{d.path}</span>
                          <span className="ml-2 text-muted">{d.model}</span>
                          <span className="ml-2 font-mono text-dim">{d.size_gb.toFixed(1)} GB · {d.transport}</span>
                        </div>
                        <span className="shrink-0 font-mono text-[10px]">{d.is_boot ? 'LOCKED · BOOT' : selectedDisk === d.path ? 'SELECTED' : d.smart}</span>
                      </button>
                    ))
                  )}
                </div>
                <div className="grid grid-cols-1 gap-2 pt-2 sm:grid-cols-2">
                  <button type="button" onClick={() => setScheme('mbr')} className={`min-h-9 rounded-[4px] border px-3 py-2 text-xs ${scheme === 'mbr' ? 'border-cobalt bg-cobalt/10 text-cobalt font-medium' : 'border-line text-muted'}`}>
                    MBR (Recommended for Legacy BIOS / A505)
                  </button>
                  <button type="button" onClick={() => setScheme('gpt')} className={`min-h-9 rounded-[4px] border px-3 py-2 text-xs ${scheme === 'gpt' ? 'border-cobalt bg-cobalt/10 text-cobalt font-medium' : 'border-line text-muted'}`}>
                    GPT (UEFI + bios_grub fallback)
                  </button>
                </div>
              </div>
            )}

            {step === 4 && (
              <div className="space-y-3">
                <h2 className="text-lg font-semibold text-ink">Review &amp; Confirm</h2>
                <div className="divide-y divide-linesub rounded-[6px] border border-line bg-canvas px-4 text-xs font-mono">
                  {[
                    ['Target Disk', selectedDisk],
                    ['Partition Table', scheme.toUpperCase()],
                    ['Hostname', hostname],
                    ['Root Password', password ? 'Custom password set' : 'Locked (set via Setup Wizard / console)'],
                    ['Timezone', timezone],
                    ['Keyboard Layout', keymap.toUpperCase()],
                    ['Profile', profile],
                    ['Default Gateway Mode', gwMode],
                    ['Lid Policy', lid],
                  ].map(([k, v]) => (
                    <div key={k} className="flex flex-wrap justify-between gap-2 py-2.5">
                      <span className="font-sans text-muted">{k}</span>
                      <span className="text-ink break-all">{v}</span>
                    </div>
                  ))}
                </div>
                <p className="flex items-start gap-2 rounded border border-warn/40 bg-warn/10 px-3 py-2 text-xs text-warn">
                  <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                  <span>All existing data on <strong>{selectedDisk}</strong> will be permanently erased.</span>
                </p>
              </div>
            )}

            {step === 5 && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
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
                  <span className="truncate pr-2 text-muted">{stage}</span>
                  <span className={`shrink-0 ${err ? 'text-bad' : done ? 'text-ok' : 'text-cobalt'}`}>{pct}%</span>
                </div>
                <div className="h-2 w-full rounded bg-elevated">
                  <div
                    className={`h-2 rounded transition-all ${err ? 'bg-bad' : done ? 'bg-ok' : 'bg-cobalt'}`}
                    style={{ width: `${pct}%` }}
                  />
                </div>
                {err && <div className="rounded border border-bad/40 bg-bad/10 p-2.5 text-xs text-bad" role="alert">{err}</div>}
                {rebootSent && (
                  <div className="rounded border border-ok/40 bg-ok/10 p-2.5 text-xs text-ok">
                    Reboot command sent. Remove the installation USB/ISO when the screen goes dark.
                  </div>
                )}
                {rebootErr && (
                  <div className="rounded border border-bad/40 bg-bad/10 p-2.5 text-xs text-bad" role="alert">
                    Reboot failed: {rebootErr}
                  </div>
                )}
                <div className="space-y-1">
                  <div className="flex flex-wrap items-center justify-between gap-2 font-mono text-[10px] text-dim">
                    <span>INSTALLATION LOG ({logs.length} lines · idle I/O priority keeps mouse smooth)</span>
                    <button
                      type="button"
                      onClick={async () => {
                        setCopyErr('');
                        if (await copyText(logs.join('\n'))) {
                          setCopied(true);
                          if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
                          copyTimerRef.current = window.setTimeout(() => setCopied(false), 1500);
                        } else {
                          setCopyErr('Clipboard unavailable');
                        }
                      }}
                      className="inline-flex h-8 items-center gap-1 rounded px-2 hover:text-ink"
                    >
                      <Copy className="size-3" /> {copied ? 'Copied' : copyErr || 'Copy Log'}
                    </button>
                  </div>
                  <div
                    ref={logBoxRef}
                    onScroll={(e) => {
                      const el = e.currentTarget;
                      stickBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
                    }}
                    className="h-[220px] overflow-auto rounded border border-line bg-canvas p-3 font-mono text-[11px] leading-relaxed text-muted"
                  >
                    {logs.length === 0 ? (
                      <span className="text-dim">Waiting for installer output…</span>
                    ) : (
                      logs.map((l, i) => (
                        <div
                          key={i}
                          className={
                            l.includes('[ERROR]') || l.includes('[ERR]')
                              ? 'text-bad'
                              : l.includes('[DONE]')
                              ? 'text-ok'
                              : ''
                          }
                        >
                          {l}
                        </div>
                      ))
                    )}
                  </div>
                </div>
              </div>
            )}
          </div>

          <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-line pt-4">
            {step > 0 && step < 5 ? (
              <button type="button" onClick={() => setStep(step - 1)} className="btn-ghost h-9 px-4 text-xs">Back</button>
            ) : step === 5 && done && err ? (
              <button type="button" onClick={() => { setErr(''); setStep(4); }} className="btn-ghost h-9 px-4 text-xs">Back to Review</button>
            ) : (
              <button type="button" onClick={handleLeaveConsole} className="h-9 px-2 text-xs text-muted hover:text-ink">Open Live Console</button>
            )}
            {step < 4 && (
              <button
                type="button"
                disabled={step === 3 && !selectedDisk}
                onClick={handleNext}
                className="btn-cobalt h-9 px-5 text-xs"
              >
                Continue
              </button>
            )}
            {step === 4 && (
              <button
                type="button"
                disabled={!selectedDisk || starting}
                onClick={() => void startInstall()}
                className="btn-danger h-9 px-5 text-xs"
              >
                {starting ? 'Starting...' : 'Erase & Install'}
              </button>
            )}
            {step === 5 && done && (
              <div className="flex flex-wrap items-center gap-2">
                {err ? (
                  <button
                    type="button"
                    disabled={starting || !selectedDisk}
                    onClick={() => void startInstall()}
                    className="btn-cobalt h-9 px-5 text-xs"
                  >
                    {starting ? 'Retrying...' : 'Retry Install'}
                  </button>
                ) : (
                  <button
                    type="button"
                    disabled={rebooting || rebootSent}
                    onClick={() => { setRebootErr(''); setConfirmReboot(true); }}
                    className="btn-cobalt h-9 px-5 text-xs"
                  >
                    {rebootSent ? 'Rebooting...' : 'Reboot Now'}
                  </button>
                )}
                <button type="button" onClick={handleLeaveConsole} className="btn-ghost h-9 px-4 text-xs">Open Console</button>
              </div>
            )}
          </div>
        </main>
      </div>

      <Modal open={confirmReboot} title="Reboot Into Installed PortixOS?" closeDisabled={rebooting} onClose={() => setConfirmReboot(false)}>
        <p className="text-xs text-muted">
          The live installer will restart now. Remove the USB drive or unmount the ISO so the computer boots from <span className="font-mono text-ink">{selectedDisk}</span>.
        </p>
        {rebootErr && <div className="mt-3 rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">{rebootErr}</div>}
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" disabled={rebooting} onClick={() => setConfirmReboot(false)} className="btn-ghost h-9 px-3 text-xs">Cancel</button>
          <button type="button" disabled={rebooting} onClick={() => void doReboot()} className="btn-cobalt h-9 px-4 text-xs">
            {rebooting ? 'Rebooting...' : 'Confirm Reboot'}
          </button>
        </div>
      </Modal>

      <Modal open={confirmLeave} title="Leave Installer While Running?" onClose={() => setConfirmLeave(false)}>
        <p className="text-xs text-muted">
          Installation is still running in the background. You can reopen it at <span className="font-mono text-ink">/installer</span> until it completes.
        </p>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setConfirmLeave(false)} className="btn-ghost h-9 px-3 text-xs">Stay Here</button>
          <button type="button" onClick={() => { setConfirmLeave(false); onDone(); }} className="btn-cobalt h-9 px-4 text-xs">Open Console</button>
        </div>
      </Modal>
    </div>
  );
}
