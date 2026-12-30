import { useEffect, useRef, useState } from 'react';
import { Check, Copy, Keyboard, Lock, RefreshCw, Wifi } from 'lucide-react';
import { api, copyText, errText } from '../api';
import { Modal } from './Modal';
import { QRCode } from './QRCode';
import type { AccessURL, WifiOverview } from '../types';

export function SetupWizard({
  open,
  needsSetup,
  isLoopback = true,
  accessURLs,
  primaryIP,
  hostname,
  oskOpen = false,
  onClose,
  onOpenOSK,
  onWifiConnected,
  onSetupComplete,
}: {
  open: boolean;
  needsSetup: boolean;
  isLoopback?: boolean;
  accessURLs: AccessURL[];
  primaryIP: string;
  hostname: string;
  oskOpen?: boolean;
  onClose: () => void;
  onOpenOSK: () => void;
  onWifiConnected: () => void;
  onSetupComplete: () => void;
}) {
  const [step, setStep] = useState(0);
  const [wifi, setWifi] = useState<WifiOverview | null>(null);
  const [scanBusy, setScanBusy] = useState(false);
  const [ssid, setSsid] = useState('');
  const [psk, setPsk] = useState('');
  const [backupPrio, setBackupPrio] = useState(false);
  const [wifiMsg, setWifiMsg] = useState('');
  const [wifiErr, setWifiErr] = useState('');
  const [adminUser, setAdminUser] = useState('admin');
  const [adminPass, setAdminPass] = useState('');
  const [pwErr, setPwErr] = useState('');
  const [pwDone, setPwDone] = useState(!needsSetup);
  const [copied, setCopied] = useState('');
  const [copyErr, setCopyErr] = useState('');
  const [busy, setBusy] = useState(false);

  const reqSeqRef = useRef(0);
  const copyTimerRef = useRef<number | null>(null);
  const prevOpenRef = useRef(false);

  useEffect(() => () => {
    if (copyTimerRef.current) window.clearTimeout(copyTimerRef.current);
  }, []);

  const loadWifi = async (rescan = false) => {
    const seq = ++reqSeqRef.current;
    setScanBusy(true);
    setWifiErr('');
    try {
      const w = await api.get<WifiOverview>(rescan ? '/api/wifi?rescan=1' : '/api/wifi');
      if (seq === reqSeqRef.current) setWifi(w);
    } catch (e) {
      if (seq === reqSeqRef.current) setWifiErr(errText(e));
    } finally {
      if (seq === reqSeqRef.current) setScanBusy(false);
    }
  };

  useEffect(() => {
    if (open && !prevOpenRef.current) {
      setStep(0);
      setPwDone(!needsSetup);
      setSsid('');
      setPsk('');
      setAdminPass('');
      setWifiMsg('');
      setWifiErr('');
      setPwErr('');
      setCopyErr('');
      setCopied('');
      setBusy(false);
      if (isLoopback || !needsSetup) {
        void loadWifi(false);
      }
    }
    prevOpenRef.current = open;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const connectWifi = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const clean = ssid.trim();
    if (!clean) return;
    setBusy(true);
    setWifiErr('');
    setWifiMsg('');
    try {
      await api.post('/api/wifi/connect', {
        ssid: clean,
        password: psk,
        priority: backupPrio ? 50 : 100,
        hidden: false,
        auto_connect: true,
      });
      setWifiMsg(`Connected to ${clean}!`);
      setPsk('');
      await loadWifi(false);
      onWifiConnected();
    } catch (err) {
      setWifiErr(errText(err));
    } finally {
      setBusy(false);
    }
  };

  const savePassword = async (e?: React.FormEvent) => {
    e?.preventDefault();
    setPwErr('');
    if (adminPass.length < 6) {
      setPwErr('Password must be at least 6 characters.');
      return;
    }
    setBusy(true);
    try {
      await api.post('/api/auth/setup', { username: adminUser.trim() || 'admin', password: adminPass });
      setPwDone(true);
      setAdminPass('');
      setStep(2);
      onSetupComplete();
    } catch (err) {
      setPwErr(errText(err));
    } finally {
      setBusy(false);
    }
  };

  const copyURL = async (url: string) => {
    setCopyErr('');
    if (await copyText(url)) {
      setCopied(url);
      if (copyTimerRef.current) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => setCopied(''), 1800);
    } else {
      setCopyErr('Copy failed — select and copy the URL manually.');
    }
  };

  const validIP = primaryIP && /^((25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(25[0-5]|2[0-4]\d|1?\d?\d)$/.test(primaryIP) ? primaryIP : '';
  const proto = window.location.protocol === 'https:' ? 'https' : 'http';
  const port = window.location.port ? `:${window.location.port}` : '';
  const primaryURL =
    accessURLs.find((u) => u.primary)?.url ||
    (validIP ? `${proto}://${validIP}${port || ':8443'}` : `${proto}://${hostname || 'portix-server'}.local${port || ':8443'}`);

  return (
    <Modal open={open} title="PortixOS Setup Wizard" onClose={onClose} width="max-w-xl" oskOffset={oskOpen}>
      <div className="space-y-4 text-xs">
        <div className="flex flex-wrap items-center gap-1.5 border-b border-linesub pb-3">
          {['1. Connect Wi-Fi', '2. Admin Password', '3. Web Access Link'].map((lbl, idx) => (
            <button
              key={lbl}
              type="button"
              aria-current={step === idx ? 'step' : undefined}
              onClick={() => setStep(idx)}
              className={`rounded-[4px] px-2.5 py-1.5 font-mono text-[11px] ${
                step === idx ? 'bg-[#2563EB] text-white' : idx < step ? 'bg-ok/15 text-ok' : 'bg-canvas text-dim hover:text-ink'
              }`}
            >
              {idx < step ? '✓ ' : ''}{lbl}
            </button>
          ))}
        </div>

        {needsSetup && !isLoopback && (
          <div className="rounded-[5px] border border-warn/40 bg-warn/10 px-3 py-2 text-warn">
            First-run Wi-Fi and password setup must be completed on the server&apos;s local console (loopback) for security.
          </div>
        )}

        {step === 0 && (
          <form onSubmit={connectWifi} className="anim-view space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <p className="text-muted">
                {primaryIP && primaryIP !== '—'
                  ? `Already online at ${primaryIP}. Optionally connect Wi-Fi or save a backup hotspot.`
                  : 'Select your Wi-Fi network so you can configure PortixOS from your phone or PC.'}
              </p>
              <button type="button" disabled={scanBusy} onClick={() => void loadWifi(true)} className="btn-ghost flex h-8 items-center gap-1 px-2.5 text-[11px]">
                <RefreshCw className={`size-3 ${scanBusy ? 'animate-spin' : ''}`} /> {scanBusy ? 'Scanning...' : 'Scan'}
              </button>
            </div>

            {wifi?.nearby && wifi.nearby.length > 0 && (
              <div className="max-h-36 space-y-1 overflow-y-auto rounded-[5px] border border-line bg-canvas p-1.5">
                {wifi.nearby.map((n, idx) => (
                  <button
                    key={`${n.ssid}-${n.security}-${idx}`}
                    type="button"
                    onClick={() => setSsid(n.ssid)}
                    className={`flex w-full items-center justify-between gap-2 rounded-[4px] px-2.5 py-1.5 text-left font-mono text-[11px] ${
                      ssid === n.ssid ? 'bg-cobalt/15 text-ink ring-1 ring-cobalt/40' : 'text-muted hover:bg-elevated hover:text-ink'
                    }`}
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <Wifi className={`size-3.5 shrink-0 ${n.in_use ? 'text-ok' : 'text-dim'}`} />
                      <span className="truncate">{n.ssid}</span>
                      {n.in_use && <span className="shrink-0 text-[10px] text-ok">connected</span>}
                    </span>
                    <span className="shrink-0 text-dim">{n.signal_pct}% · {n.security || 'Open'}</span>
                  </button>
                ))}
              </div>
            )}

            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <label className="space-y-1">
                <span className="text-[11px] text-muted">Wi-Fi Name (SSID)</span>
                <input value={ssid} onChange={(e) => setSsid(e.target.value)} placeholder="Wi-Fi Name (SSID)" className="field-input h-9 w-full px-2.5 font-mono text-xs" />
              </label>
              <label className="space-y-1">
                <span className="text-[11px] text-muted">Wi-Fi Password</span>
                <input type="password" autoComplete="new-password" value={psk} onChange={(e) => setPsk(e.target.value)} placeholder="Leave blank for open/saved" className="field-input h-9 w-full px-2.5 font-mono text-xs" />
              </label>
            </div>

            <label className="flex items-center gap-2 text-[11px] text-muted">
              <input type="checkbox" checked={backupPrio} onChange={(e) => setBackupPrio(e.target.checked)} />
              Save as backup failover hotspot (priority 50)
            </label>

            {wifiErr && <div className="rounded border border-bad/40 bg-bad/10 px-2.5 py-1.5 text-bad">{wifiErr}</div>}
            {wifiMsg && <div className="rounded border border-ok/40 bg-ok/10 px-2.5 py-1.5 text-ok">{wifiMsg}</div>}

            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-linesub pt-3">
              <button type="button" onClick={onOpenOSK} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
                <Keyboard className="size-3.5" /> OSK
              </button>
              <div className="flex gap-2">
                {ssid.trim() && (
                  <button type="submit" disabled={busy || (needsSetup && !isLoopback)} className="btn-ghost h-8 px-3 text-xs">
                    {busy ? 'Connecting...' : 'Connect Wi-Fi'}
                  </button>
                )}
                <button type="button" onClick={() => setStep(1)} className="btn-cobalt h-8 px-4 text-xs">
                  {primaryIP && primaryIP !== '—' ? 'Next →' : 'Skip →'}
                </button>
              </div>
            </div>
          </form>
        )}

        {step === 1 && (
          <form onSubmit={savePassword} className="anim-view space-y-3">
            {pwDone ? (
              <div className="flex items-center gap-2 rounded-[5px] border border-ok/40 bg-ok/10 p-3 text-ok">
                <Check className="size-4 shrink-0" />
                <span>Admin password is already configured and protecting Network &amp; Firewall controls.</span>
              </div>
            ) : (
              <>
                <p className="text-muted">Create the password that unlocks NIC switching, firewall rules, Wi-Fi, and Docker controls.</p>
                <label className="block space-y-1">
                  <span className="text-[11px] text-muted">Admin username</span>
                  <input value={adminUser} onChange={(e) => setAdminUser(e.target.value)} autoComplete="username" placeholder="admin" className="field-input h-9 w-full px-3 text-xs" />
                </label>
                <label className="block space-y-1">
                  <span className="text-[11px] text-muted">Password (min 6 characters)</span>
                  <input type="password" value={adminPass} onChange={(e) => setAdminPass(e.target.value)} autoComplete="new-password" placeholder="Password (min 6 characters)" className="field-input h-9 w-full px-3 text-xs" />
                </label>
                {pwErr && <div className="rounded border border-bad/40 bg-bad/10 px-2.5 py-1.5 text-bad">{pwErr}</div>}
              </>
            )}

            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-linesub pt-3">
              <button type="button" onClick={onOpenOSK} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
                <Keyboard className="size-3.5" /> OSK
              </button>
              <div className="flex gap-2">
                <button type="button" onClick={() => setStep(0)} className="btn-ghost h-8 px-3 text-xs">← Back</button>
                {pwDone ? (
                  <button type="button" onClick={() => setStep(2)} className="btn-cobalt h-8 px-4 text-xs">Next →</button>
                ) : (
                  <button type="submit" disabled={busy || !isLoopback} className="btn-cobalt flex h-8 items-center gap-1.5 px-4 text-xs">
                    <Lock className="size-3.5" /> {busy ? 'Saving...' : 'Save Password'}
                  </button>
                )}
              </div>
            </div>
          </form>
        )}

        {step === 2 && (
          <div className="anim-view space-y-4">
            <div className="flex flex-col items-center gap-4 sm:flex-row">
              <div className="shrink-0">
                <QRCode value={primaryURL} size={142} />
              </div>
              <div className="min-w-0 flex-1 space-y-2">
                <h4 className="text-sm font-semibold text-ink">Open PortixOS from your Phone or PC</h4>
                <p className="text-muted">Scan this QR code on the same Wi-Fi/LAN, or open any link below in a browser:</p>
                <div className="space-y-1.5">
                  {(accessURLs.length > 0 ? accessURLs : [{ label: 'LAN', url: primaryURL, primary: true }]).map((u) => (
                    <div key={`${u.label}-${u.url}`} className="flex items-center justify-between gap-2 rounded-[4px] border border-line bg-canvas px-2.5 py-1.5 font-mono text-[11px]">
                      <div className="min-w-0 flex-1">
                        <span className="block text-[10px] uppercase text-dim">{u.label}</span>
                        <span className="block truncate text-ink">{u.url}</span>
                      </div>
                      <button
                        type="button"
                        onClick={() => void copyURL(u.url)}
                        aria-label={`Copy ${u.label} URL`}
                        className="flex h-7 w-7 shrink-0 items-center justify-center rounded text-cobalt hover:bg-elevated"
                      >
                        {copied === u.url ? <Check className="size-3.5 text-ok" /> : <Copy className="size-3.5" />}
                      </button>
                    </div>
                  ))}
                </div>
                {copyErr && <div className="text-[11px] text-bad">{copyErr}</div>}
              </div>
            </div>
            <div className="flex justify-between border-t border-linesub pt-3">
              <button type="button" onClick={() => setStep(1)} className="btn-ghost h-8 px-3 text-xs">← Back</button>
              <button type="button" onClick={onClose} className="btn-cobalt h-8 px-5 text-xs font-medium">Done</button>
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}
