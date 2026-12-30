import { useEffect, useState } from 'react';
import { Check, Copy, Keyboard, Lock, RefreshCw, Wifi } from 'lucide-react';
import { api, copyText } from '../api';
import { Modal } from './Modal';
import { QRCode } from './QRCode';
import type { AccessURL, WifiOverview } from '../types';

export function SetupWizard({
  open,
  needsSetup,
  accessURLs,
  primaryIP,
  hostname,
  onClose,
  onOpenOSK,
  onWifiConnected,
  onSetupComplete,
}: {
  open: boolean;
  needsSetup: boolean;
  accessURLs: AccessURL[];
  primaryIP: string;
  hostname: string;
  onClose: () => void;
  onOpenOSK: () => void;
  onWifiConnected: () => void;
  onSetupComplete: () => void;
}) {
  const [step, setStep] = useState(0);
  const [wifi, setWifi] = useState<WifiOverview | null>(null);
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
  const [busy, setBusy] = useState(false);

  const loadWifi = async () => {
    setWifiErr('');
    try {
      const w = await api.get<WifiOverview>('/api/wifi');
      setWifi(w);
    } catch (e) {
      setWifiErr(String(e).replace(/^Error:\s*/i, ''));
    }
  };

  useEffect(() => {
    if (!open) return;
    setStep(0);
    setPwDone(!needsSetup);
    setWifiMsg('');
    setWifiErr('');
    setPwErr('');
    void loadWifi();
    // Only reset wizard state when modal transitions open — never reset mid-wizard when needsSetup updates!
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const connectWifi = async () => {
    if (!ssid.trim()) return;
    setBusy(true);
    setWifiErr('');
    setWifiMsg('');
    try {
      await api.post('/api/wifi/connect', {
        ssid: ssid.trim(),
        password: psk,
        priority: backupPrio ? 50 : 100,
        hidden: false,
        auto_connect: true,
      });
      setWifiMsg(`Connected to ${ssid.trim()}!`);
      setPsk('');
      await loadWifi();
      onWifiConnected();
    } catch (e) {
      setWifiErr(String(e).replace(/^Error:\s*/i, ''));
    } finally {
      setBusy(false);
    }
  };

  const savePassword = async () => {
    setPwErr('');
    if (adminPass.length < 6) {
      setPwErr('Password must be at least 6 characters.');
      return;
    }
    setBusy(true);
    try {
      await api.post('/api/auth/setup', { username: adminUser || 'admin', password: adminPass });
      setPwDone(true);
      setAdminPass('');
      onSetupComplete();
      setStep(2);
    } catch (e) {
      setPwErr(String(e).replace(/^Error:\s*/i, ''));
    } finally {
      setBusy(false);
    }
  };

  const copyURL = async (url: string) => {
    if (await copyText(url)) {
      setCopied(url);
      setTimeout(() => setCopied(''), 1800);
    }
  };

  const validIP = primaryIP && /^\d{1,3}(\.\d{1,3}){3}$/.test(primaryIP) ? primaryIP : '';
  const primaryURL =
    accessURLs.find((u) => u.primary)?.url ||
    (validIP ? `http://${validIP}:8443` : `http://${hostname || 'portix-server'}.local:8443`);

  return (
    <Modal open={open} title="PortixOS Setup Wizard" onClose={onClose} width="max-w-xl">
      <div className="space-y-4 text-xs">
        {/* Step Indicator */}
        <div className="flex items-center gap-2 border-b border-linesub pb-3">
          {['1. Connect Wi-Fi', '2. Admin Password', '3. Web Access Link'].map((lbl, idx) => (
            <button
              key={lbl}
              type="button"
              onClick={() => setStep(idx)}
              className={`rounded-[4px] px-2.5 py-1 font-mono text-[11px] ${
                step === idx ? 'bg-cobalt text-white' : idx < step ? 'bg-ok/15 text-ok' : 'bg-canvas text-dim'
              }`}
            >
              {idx < step ? '✓ ' : ''}{lbl}
            </button>
          ))}
        </div>

        {/* Step 1: Wi-Fi / Network */}
        {step === 0 && (
          <div className="anim-view space-y-3">
            <div className="flex items-center justify-between">
              <p className="text-muted">
                {primaryIP && primaryIP !== '—'
                  ? `Already online at ${primaryIP}. Optionally connect Wi-Fi or save a backup hotspot.`
                  : 'Select your Wi-Fi network so you can configure PortixOS from your phone or PC.'}
              </p>
              <button type="button" onClick={loadWifi} className="btn-ghost flex h-7 items-center gap-1 px-2 text-[11px]">
                <RefreshCw className="size-3" /> Scan
              </button>
            </div>

            {wifi?.nearby && wifi.nearby.length > 0 && (
              <div className="max-h-36 space-y-1 overflow-y-auto rounded-[5px] border border-line bg-canvas p-1.5">
                {wifi.nearby.map((n) => (
                  <button
                    key={n.ssid}
                    type="button"
                    onClick={() => setSsid(n.ssid)}
                    className={`flex w-full items-center justify-between rounded-[4px] px-2.5 py-1.5 text-left font-mono text-[11px] ${
                      ssid === n.ssid ? 'bg-cobalt/15 text-ink ring-1 ring-cobalt/40' : 'text-muted hover:bg-elevated hover:text-ink'
                    }`}
                  >
                    <span className="flex items-center gap-2">
                      <Wifi className={`size-3.5 ${n.in_use ? 'text-ok' : 'text-dim'}`} />
                      {n.ssid}
                      {n.in_use && <span className="text-[10px] text-ok">connected</span>}
                    </span>
                    <span className="text-dim">{n.signal_pct}% · {n.security || 'Open'}</span>
                  </button>
                ))}
              </div>
            )}

            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              <input value={ssid} onChange={(e) => setSsid(e.target.value)} placeholder="Wi-Fi Name (SSID)" className="field-input h-9 px-2.5 font-mono text-xs" />
              <input type="password" value={psk} onChange={(e) => setPsk(e.target.value)} placeholder="Wi-Fi Password" className="field-input h-9 px-2.5 font-mono text-xs" />
            </div>

            <label className="flex items-center gap-2 text-[11px] text-muted">
              <input type="checkbox" checked={backupPrio} onChange={(e) => setBackupPrio(e.target.checked)} />
              Save as backup failover hotspot (priority 50)
            </label>

            {wifiErr && <div className="rounded border border-bad/40 bg-bad/10 px-2.5 py-1.5 text-bad">{wifiErr}</div>}
            {wifiMsg && <div className="rounded border border-ok/40 bg-ok/10 px-2.5 py-1.5 text-ok">{wifiMsg}</div>}

            <div className="flex items-center justify-between border-t border-linesub pt-3">
              <button type="button" onClick={onOpenOSK} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
                <Keyboard className="size-3.5" /> OSK
              </button>
              <div className="flex gap-2">
                {ssid && (
                  <button type="button" disabled={busy} onClick={connectWifi} className="btn-ghost h-8 px-3 text-xs">
                    {busy ? 'Connecting...' : 'Connect Wi-Fi'}
                  </button>
                )}
                <button type="button" onClick={() => setStep(1)} className="btn-cobalt h-8 px-4 text-xs">
                  {primaryIP && primaryIP !== '—' ? 'Next →' : 'Skip →'}
                </button>
              </div>
            </div>
          </div>
        )}

        {/* Step 2: Admin Password */}
        {step === 1 && (
          <div className="anim-view space-y-3">
            {pwDone ? (
              <div className="flex items-center gap-2 rounded-[5px] border border-ok/40 bg-ok/10 p-3 text-ok">
                <Check className="size-4" />
                <span>Admin password is already configured and protecting Network & Firewall controls.</span>
              </div>
            ) : (
              <>
                <p className="text-muted">Create the password that unlocks NIC switching, firewall rules, Wi-Fi, and Docker controls.</p>
                <input value={adminUser} onChange={(e) => setAdminUser(e.target.value)} placeholder="Admin username" className="field-input h-9 w-full px-3 text-xs" />
                <input type="password" value={adminPass} onChange={(e) => setAdminPass(e.target.value)} placeholder="Password (min 6 characters)" className="field-input h-9 w-full px-3 text-xs" />
                {pwErr && <div className="text-bad">{pwErr}</div>}
              </>
            )}

            <div className="flex items-center justify-between border-t border-linesub pt-3">
              <button type="button" onClick={onOpenOSK} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
                <Keyboard className="size-3.5" /> OSK
              </button>
              <div className="flex gap-2">
                <button type="button" onClick={() => setStep(0)} className="btn-ghost h-8 px-3 text-xs">← Back</button>
                {pwDone ? (
                  <button type="button" onClick={() => setStep(2)} className="btn-cobalt h-8 px-4 text-xs">Next →</button>
                ) : (
                  <button type="button" disabled={busy} onClick={savePassword} className="btn-cobalt flex h-8 items-center gap-1.5 px-4 text-xs">
                    <Lock className="size-3.5" /> Save Password
                  </button>
                )}
              </div>
            </div>
          </div>
        )}

        {/* Step 3: Access Link & QR */}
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
                    <div key={u.url} className="flex items-center justify-between gap-2 rounded-[4px] border border-line bg-canvas px-2.5 py-1.5 font-mono text-[11px]">
                      <div className="min-w-0">
                        <span className="mr-2 text-[10px] uppercase text-dim">{u.label}</span>
                        <span className="truncate text-ink">{u.url}</span>
                      </div>
                      <button type="button" onClick={() => copyURL(u.url)} className="shrink-0 text-cobalt hover:underline">
                        {copied === u.url ? <Check className="size-3.5 text-ok" /> : <Copy className="size-3.5" />}
                      </button>
                    </div>
                  ))}
                </div>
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
