import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Activity, AlertTriangle, Cloud, Gauge, Keyboard, Lock, Menu, Moon, Network,
  Settings, Shield, Sun, Users, Wifi, X,
} from 'lucide-react';
import { api, APIError } from './api';
import { OSK } from './components/OSK';
import { Modal } from './components/Modal';
import { PortixLogo } from './components/PortixLogo';
import { TabbedShell } from './components/TabbedShell';
import { SetupWizard } from './components/SetupWizard';
import { ServerHome } from './views/ServerHome';
import { NetworkModeView } from './views/NetworkModeView';
import { GuestAPView } from './views/GuestAPView';
import { ClientsView } from './views/Clients';
import { FirewallView } from './views/Firewall';
import { DNSView, InterfacesView, QoSView, TopologyView } from './views/NetworkViews';
import { DockerView, ServicesView, SitesDBView, StoragePowerView, TunnelsView } from './views/ServerViews';
import { AuditBackupsView, DiagnosticsView, MultiWifiView, SettingsView } from './views/SystemViews';
import { InstallerView } from './views/Installer';
import type { Config, GatewayMode, NICCandidate, OSKLayout, OverviewPayload, PublicStatusPayload } from './types';

// Simplified 8-item navigation split cleanly into SERVER (4) and NETWORK (4)
const NAV = [
  { group: 'SERVER', items: [
    { id: 'status', label: 'Status', icon: Activity },
    { id: 'apps', label: 'Tunnels & Apps', icon: Cloud },
    { id: 'wifi', label: 'Wi-Fi', icon: Wifi },
    { id: 'system', label: 'System', icon: Settings },
  ]},
  { group: 'NETWORK', items: [
    { id: 'clients', label: 'Clients', icon: Users },
    { id: 'mode', label: 'Network Mode', icon: Network },
    { id: 'firewall', label: 'Firewall', icon: Shield },
    { id: 'qos', label: 'Speed & QoS', icon: Gauge },
  ]},
];

const AUTO_RELOCK_MS = 15 * 60 * 1000;

export default function App() {
  const isInstallerRoute = window.location.pathname.startsWith('/installer');
  const [dark, setDark] = useState(() => localStorage.getItem('portix-theme') !== 'light');
  const [showInstaller, setShowInstaller] = useState(isInstallerRoute);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  // Tier 1 (public read-only Server Status)
  const [pubStatus, setPubStatus] = useState<PublicStatusPayload | null>(null);
  // Tier 2 (password-gated Network & Admin Console)
  const [unlocked, setUnlocked] = useState(false);
  const [needsSetup, setNeedsSetup] = useState(false);
  const [isDemo, setIsDemo] = useState(false);
  const [unlockOpen, setUnlockOpen] = useState(false);
  const [loginUser, setLoginUser] = useState('admin');
  const [loginPass, setLoginPass] = useState('');
  const [loginErr, setLoginErr] = useState('');

  const [tab, setTab] = useState('status');
  const [appsSub, setAppsSub] = useState<'tunnels' | 'sites' | 'docker' | 'services'>('tunnels');
  const [wifiSub, setWifiSub] = useState<'wifi' | 'guest'>('wifi');
  const [fwSub, setFwSub] = useState<'FWD' | 'NAT' | 'VLAN' | 'DOS' | 'DNS' | 'IFACE' | 'TOPO'>('FWD');
  const [sysSub, setSysSub] = useState<'storage' | 'diag' | 'audit' | 'settings'>('storage');
  const [wizardOpen, setWizardOpen] = useState(false);
  const wizardAutoRef = useRef(false);
  const [data, setData] = useState<OverviewPayload | null>(null);
  const [modeRefreshKey, setModeRefreshKey] = useState(0);

  // Quick Top-Bar Network Mode Switch Alert Modal
  const [modeModal, setModeModal] = useState<GatewayMode | null>(null);
  const [modalNICs, setModalNICs] = useState<NICCandidate[]>([]);
  const [modalWAN, setModalWAN] = useState('');
  const [modalLAN, setModalLAN] = useState('');
  const [modalCIDR, setModalCIDR] = useState('');
  const [modalGW, setModalGW] = useState('');
  const [modalStart, setModalStart] = useState('');
  const [modalEnd, setModalEnd] = useState('');
  const [modalProbe, setModalProbe] = useState('');
  const [modalErr, setModalErr] = useState('');
  const [modalBusy, setModalBusy] = useState(false);

  // Global touchpad On-Screen Keyboard state
  const [oskOpen, setOskOpen] = useState(false);
  const [oskLayout, setOskLayout] = useState<OSKLayout>('qwerty');
  const [oskLabel, setOskLabel] = useState('Keyboard');
  const [oskPW, setOskPW] = useState(false);
  const [oskShowPW, setOskShowPW] = useState(false);
  const activeInputRef = useRef<HTMLInputElement | null>(null);
  const idleTimerRef = useRef<number | null>(null);

  const configRef = useRef<Config | null>(null);
  useEffect(() => { configRef.current = data?.config || null; }, [data?.config]);

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
    localStorage.setItem('portix-theme', dark ? 'dark' : 'light');
  }, [dark]);

  // Auto-bind OSK layout to whichever input the user taps
  useEffect(() => {
    const onFocus = (e: FocusEvent) => {
      const t = e.target;
      if (t instanceof HTMLInputElement && t.type !== 'checkbox' && t.type !== 'radio' && t.type !== 'range') {
        activeInputRef.current = t;
        const mode = t.dataset.osk === 'num' || t.type === 'number' || t.inputMode === 'numeric' ? 'num' : 'qwerty';
        setOskLayout(mode);
        setOskPW(t.type === 'password' || t.dataset.oskPw === '1');
        setOskShowPW(t.type === 'text' && t.dataset.oskPw === '1');
        setOskLabel(t.placeholder || t.name || 'Input');
        if (oskOpen) {
          setTimeout(() => t.scrollIntoView({ block: 'center', behavior: 'smooth' }), 60);
        }
      }
    };
    window.addEventListener('focusin', onFocus);
    return () => window.removeEventListener('focusin', onFocus);
  }, [oskOpen]);

  const injectOSKKey = (key: string) => {
    const el = activeInputRef.current;
    if (!el) return;
    el.focus();
    const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')?.set;
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    if (key === 'ArrowLeft') { el.setSelectionRange?.(Math.max(0, start - 1), Math.max(0, start - 1)); return; }
    if (key === 'ArrowRight') { el.setSelectionRange?.(Math.min(el.value.length, end + 1), Math.min(el.value.length, end + 1)); return; }
    let next = el.value;
    let caret = start;
    if (key === 'Backspace') {
      if (start !== end) { next = el.value.slice(0, start) + el.value.slice(end); caret = start; }
      else if (start > 0) { next = el.value.slice(0, start - 1) + el.value.slice(end); caret = start - 1; }
    } else {
      next = el.value.slice(0, start) + key + el.value.slice(end);
      caret = start + key.length;
    }
    setter?.call(el, next);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    try { el.setSelectionRange(caret, caret); } catch { /* ignore */ }
  };

  const togglePWVisibility = () => {
    const el = activeInputRef.current;
    if (!el) return;
    if (!el.dataset.oskPw && el.type === 'password') el.dataset.oskPw = '1';
    const next = el.type === 'password';
    setOskShowPW(next);
    el.type = next ? 'text' : 'password';
  };

  const fetchPublicStatus = useCallback(async () => {
    try {
      const s = await api.get<PublicStatusPayload>('/api/status/public');
      setPubStatus(s);
    } catch { /* ignore transient poll errors */ }
  }, []);

  const refresh = useCallback(async () => {
    await fetchPublicStatus();
    if (!unlocked) return;
    try {
      const d = await api.get<OverviewPayload>('/api/overview');
      setData(d);
    } catch (e) {
      if (e instanceof APIError && e.status === 401) {
        setUnlocked(false);
        setData(null);
      }
    }
  }, [fetchPublicStatus, unlocked]);

  const lockConsole = useCallback(async () => {
    try { await api.post('/api/auth/logout'); } catch { /* ignore */ }
    setUnlocked(false);
    setData(null);
    setTab('status');
    setUnlockOpen(false);
    setLoginPass('');
    void fetchPublicStatus();
  }, [fetchPublicStatus]);

  // Initial load: ALWAYS land cleanly on Tier 1 Server Status (no password wall!)
  useEffect(() => {
    void fetchPublicStatus();
    void api.get<{ needs_setup: boolean; authenticated: boolean; demo: boolean }>('/api/auth/status').then((s) => {
      setNeedsSetup(s.needs_setup);
      setIsDemo(s.demo);
      if (s.needs_setup && !wizardAutoRef.current && !isInstallerRoute) {
        wizardAutoRef.current = true;
        setWizardOpen(true);
      }
      // In demo mode, intentionally start locked on Tier 1 so users preview both flows!
      if (!s.demo && s.authenticated) {
        setUnlocked(true);
      }
    }).catch(() => {});
  }, [fetchPublicStatus]);

  // Poll Tier 1 every 5s (and Tier 2 overview when unlocked)
  useEffect(() => {
    if (showInstaller) return;
    if (unlocked) void refresh();
    const id = setInterval(() => {
      void (unlocked ? refresh() : fetchPublicStatus());
    }, 5000);
    return () => clearInterval(id);
  }, [unlocked, showInstaller, refresh, fetchPublicStatus]);

  // 15-minute idle auto-relock timer while unlocked
  useEffect(() => {
    if (!unlocked) return;
    const resetTimer = () => {
      if (idleTimerRef.current) window.clearTimeout(idleTimerRef.current);
      idleTimerRef.current = window.setTimeout(() => void lockConsole(), AUTO_RELOCK_MS);
    };
    resetTimer();
    const events = ['pointerdown', 'keydown', 'scroll'];
    events.forEach((ev) => window.addEventListener(ev, resetTimer, { passive: true }));
    return () => {
      if (idleTimerRef.current) window.clearTimeout(idleTimerRef.current);
      events.forEach((ev) => window.removeEventListener(ev, resetTimer));
    };
  }, [unlocked, lockConsole]);

  const updateConfig = async (patch: Partial<Config>) => {
    const cur = configRef.current;
    if (!cur) return;
    const next = { ...cur, ...patch };
    configRef.current = next;
    try {
      await api.put('/api/config', next);
      await refresh();
    } catch (e) {
      console.error('Failed updating config:', e);
      await refresh();
    }
  };

  const openTopModeAlert = async (target: GatewayMode) => {
    setModeModal(target);
    setModalErr('');
    setModalProbe('');
    try {
      const list = await api.get<NICCandidate[]>('/api/netctl/nics');
      setModalNICs(list || []);
      const curWan = list.find((n) => n.name === data?.config.wan_iface)?.name || list[0]?.name || data?.config.wan_iface || '';
      let curLan = list.find((n) => n.name === data?.config.lan_iface)?.name || curWan;
      if (target === 'dual-nic-gw' && curLan === curWan) {
        curLan = list.find((n) => n.name !== curWan)?.name || curWan;
      } else if (target === 'single-nic-gw') {
        curLan = curWan;
      }
      setModalWAN(curWan);
      setModalLAN(curLan);
      const lanObj = list.find((n) => n.name === curLan);
      setModalCIDR(lanObj?.suggested_lan_cidr || data?.config.lan_cidr || '192.168.1.2/24');
      setModalGW(lanObj?.gateway || data?.config.upstream_gw || '192.168.1.1');
      setModalStart(lanObj?.dhcp_start || data?.config.dhcp_start || '192.168.1.100');
      setModalEnd(lanObj?.dhcp_end || data?.config.dhcp_end || '192.168.1.220');
      if (target === 'single-nic-gw' && curLan) {
        const p = await api.post<{ detail: string }>(`/api/netctl/probe-dhcp?iface=${encodeURIComponent(curLan)}`);
        setModalProbe(p.detail);
      }
    } catch (e) {
      setModalErr(String(e).replace(/^Error:\s*/i, ''));
    }
  };

  const confirmTopModeSwitch = async () => {
    if (!modeModal) return;
    setModalErr('');
    if (modeModal === 'dual-nic-gw' && modalWAN === modalLAN) {
      setModalErr(`Dual-NIC Router requires two different ports (both set to ${modalWAN}).`);
      return;
    }
    setModalBusy(true);
    try {
      await api.post('/api/netctl/mode', {
        mode: modeModal,
        wan_iface: modalWAN,
        lan_iface: modeModal === 'single-nic-gw' ? modalWAN : modalLAN,
        lan_cidr: modalCIDR,
        upstream_gw: modalGW,
        dhcp_start: modalStart,
        dhcp_end: modalEnd,
        auto_revert: modeModal !== 'host',
      });
      setModeModal(null);
      setModeRefreshKey((k) => k + 1);
      await refresh();
    } catch (e) {
      setModalErr(String(e).replace(/^Error:\s*/i, ''));
    } finally {
      setModalBusy(false);
    }
  };

  const submitUnlock = async () => {
    setLoginErr('');
    try {
      await api.post(needsSetup ? '/api/auth/setup' : '/api/auth/login', { username: loginUser, password: loginPass });
      setNeedsSetup(false);
      setUnlocked(true);
      setUnlockOpen(false);
      setLoginPass('');
      setTab('mode');
      void refresh();
    } catch (e) {
      setLoginErr(String(e).replace(/^Error:\s*/i, ''));
    }
  };

  const oskNode = (
    <OSK
      visible={oskOpen}
      layout={oskLayout}
      label={oskLabel}
      isPassword={oskPW}
      showPW={oskShowPW}
      onTogglePW={togglePWVisibility}
      onLayoutChange={setOskLayout}
      onKey={injectOSKKey}
      onClose={() => setOskOpen(false)}
    />
  );

  if (showInstaller) {
    return (
      <div className={oskOpen ? 'pb-56' : ''}>
        <InstallerView oskOpen={oskOpen} onOpenOSK={() => setOskOpen((v) => !v)} onDone={() => { setShowInstaller(false); void fetchPublicStatus(); }} />
        {oskNode}
      </div>
    );
  }

  // Tier 1: Clean, password-free Server Status screen
  if (!unlocked) {
    return (
      <>
        <ServerHome
          status={pubStatus}
          dark={dark}
          oskOpen={oskOpen}
          unlocked={false}
          onToggleTheme={() => setDark((d) => !d)}
          onToggleOSK={() => setOskOpen((v) => !v)}
          onRefresh={() => void fetchPublicStatus()}
          onUnlock={() => { setLoginErr(''); setUnlockOpen(true); }}
          onOpenWizard={() => setWizardOpen(true)}
        />

        <SetupWizard
          open={wizardOpen}
          needsSetup={needsSetup}
          accessURLs={pubStatus?.access_urls || []}
          primaryIP={pubStatus?.primary_ip || ''}
          hostname={pubStatus?.hostname || 'portix-server'}
          onClose={() => setWizardOpen(false)}
          onOpenOSK={() => setOskOpen((v) => !v)}
          onWifiConnected={() => {
            void fetchPublicStatus();
          }}
          onSetupComplete={() => {
            setNeedsSetup(false);
            setUnlocked(true);
            void fetchPublicStatus();
            void refresh();
          }}
        />

        <Modal
          open={unlockOpen}
          title={needsSetup ? 'Create Admin Password' : 'Unlock Network & Admin'}
          onClose={() => setUnlockOpen(false)}
        >
          <div className="space-y-3">
            <p className="text-xs text-muted">
              {needsSetup
                ? 'Set a password (min 6 chars) to protect NIC mode switching, firewall, clients, and power controls.'
                : 'Enter your admin password to unlock Network Mode, Clients, Firewall, Wi-Fi, and Server controls.'}
            </p>
            <input
              value={loginUser}
              onChange={(e) => setLoginUser(e.target.value)}
              placeholder="Username"
              className="field-input h-9 w-full px-3 text-xs"
            />
            <input
              type="password"
              value={loginPass}
              onChange={(e) => setLoginPass(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && void submitUnlock()}
              placeholder="Password"
              className="field-input h-9 w-full px-3 text-xs"
              autoFocus
            />
            {isDemo && (
              <div className="rounded border border-line bg-canvas px-2.5 py-1.5 font-mono text-[10px] text-dim">
                Demo preview password: <span className="text-cobalt">portixos</span>
              </div>
            )}
            {loginErr && <div className="text-xs text-bad">{loginErr}</div>}
            <div className="flex gap-2 pt-1">
              <button
                type="button"
                onClick={() => setOskOpen((v) => !v)}
                className="btn-ghost flex h-9 items-center gap-1.5 px-3 text-xs"
              >
                <Keyboard className="size-4" /> OSK
              </button>
              <button type="button" onClick={submitUnlock} className="btn-cobalt h-9 flex-1 text-xs font-medium">
                {needsSetup ? 'Create Password & Unlock' : 'Unlock'}
              </button>
            </div>
          </div>
        </Modal>

        {oskNode}
      </>
    );
  }

  // Tier 2: Unlocked Simplified 8-Item Console (4 SERVER + 4 NETWORK)
  return (
    <div className={`flex min-h-screen bg-canvas text-ink ${oskOpen ? 'pb-64' : ''}`}>
      <aside className="hidden w-[198px] shrink-0 flex-col justify-between border-r border-line bg-rail lg:flex">
        <div className="p-3">
          <div className="flex items-center justify-between border-b border-line px-1.5 pb-3 pt-1">
            <div className="flex min-w-0 items-center gap-2">
              <PortixLogo size={28} />
              <div className="min-w-0">
                <div className="text-sm font-semibold leading-tight text-ink">PortixOS</div>
                <div className="truncate font-mono text-[10px] text-dim">{data?.host.hostname || pubStatus?.hostname || 'server'}</div>
              </div>
            </div>
            <span className="shrink-0 rounded border border-ok/30 bg-ok/10 px-1.5 py-0.5 font-mono text-[9px] text-ok">
              ON
            </span>
          </div>

          <nav className="mt-3 space-y-4">
            {NAV.map((sec) => (
              <div key={sec.group}>
                <div className="px-2 pb-1 font-mono text-[10px] tracking-wide text-dim">{sec.group}</div>
                <div className="space-y-0.5">
                  {sec.items.map((item) => {
                    const Ic = item.icon;
                    const active = tab === item.id;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        onClick={() => setTab(item.id)}
                        className={`relative flex w-full items-center gap-2.5 rounded-[4px] px-2.5 py-2 text-left text-xs ${
                          active ? 'bg-elevated font-medium text-ink' : 'text-muted hover:bg-elevated/60 hover:text-ink'
                        }`}
                      >
                        {active && <span className="absolute left-0 top-1.5 bottom-1.5 w-[2px] rounded bg-cobalt" />}
                        <Ic className={`size-3.5 ${active ? 'text-cobalt' : 'text-dim'}`} />
                        {item.label}
                      </button>
                    );
                  })}
                </div>
              </div>
            ))}
          </nav>
        </div>

        <div className="space-y-2 border-t border-line p-3">
          <button
            type="button"
            onClick={lockConsole}
            className="btn-ghost flex h-8 w-full items-center justify-center gap-1.5 text-xs"
          >
            <Lock className="size-3.5" /> Lock Console
          </button>
          <div className="space-y-0.5 px-1 font-mono text-[10px] text-dim">
            <div className="flex items-center justify-between">
              <span>hashir.one</span>
              <span>{pubStatus?.codename || 'Harrier'}</span>
            </div>
            <div className="truncate opacity-80">v{data?.host.version || pubStatus?.version || '2.0.0'}</div>
          </div>
        </div>
      </aside>

      {mobileNavOpen && (
        <div className="fixed inset-0 z-50 flex lg:hidden" role="dialog" aria-modal="true" aria-label="Navigation menu">
          <div className="fixed inset-0 bg-black/60" onClick={() => setMobileNavOpen(false)} />
          <aside className="relative z-10 flex w-[230px] flex-col justify-between border-r border-line bg-rail p-3 shadow-xl">
            <div>
              <div className="flex items-center justify-between border-b border-line px-1.5 pb-3 pt-1">
                <div className="flex items-center gap-2">
                  <PortixLogo size={26} />
                  <span className="text-sm font-semibold text-ink">PortixOS</span>
                </div>
                <button type="button" onClick={() => setMobileNavOpen(false)} className="rounded p-1 text-muted hover:text-ink" aria-label="Close navigation">
                  <X className="size-4" />
                </button>
              </div>
              <nav className="mt-3 space-y-4">
                {NAV.map((sec) => (
                  <div key={sec.group}>
                    <div className="px-2 pb-1 font-mono text-[10px] tracking-wide text-dim">{sec.group}</div>
                    <div className="space-y-0.5">
                      {sec.items.map((item) => {
                        const Ic = item.icon;
                        const active = tab === item.id;
                        return (
                          <button
                            key={item.id}
                            type="button"
                            onClick={() => { setTab(item.id); setMobileNavOpen(false); }}
                            className={`relative flex w-full items-center gap-2.5 rounded-[4px] px-2.5 py-2 text-left text-xs ${
                              active ? 'bg-elevated font-medium text-ink' : 'text-muted hover:bg-elevated/60 hover:text-ink'
                            }`}
                          >
                            {active && <span className="absolute left-0 top-1.5 bottom-1.5 w-[2px] rounded bg-cobalt" />}
                            <Ic className={`size-3.5 ${active ? 'text-cobalt' : 'text-dim'}`} />
                            {item.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                ))}
              </nav>
            </div>
            <button type="button" onClick={() => { setMobileNavOpen(false); void lockConsole(); }} className="btn-ghost flex h-8 w-full items-center justify-center gap-1.5 text-xs">
              <Lock className="size-3.5" /> Lock Console
            </button>
          </aside>
        </div>
      )}

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex min-h-12 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-line bg-rail px-4 py-1.5">
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setMobileNavOpen(true)}
              className="btn-ghost flex h-8 w-8 items-center justify-center lg:hidden"
              aria-label="Open navigation menu"
            >
              <Menu className="size-4" />
            </button>
          {/* Quick Mode Switcher triggers inline confirmation alert with NIC selector */}
          <div className="flex items-center gap-1 rounded-[4px] border border-line bg-canvas p-0.5" role="group" aria-label="Network mode switcher">
            {([
              ['host', 'Host Only'],
              ['single-nic-gw', 'Single-NIC'],
              ['dual-nic-gw', 'Dual-NIC'],
            ] as const).map(([m, lbl]) => {
              const active = (data?.config.mode || pubStatus?.mode) === m;
              return (
                <button
                  key={m}
                  type="button"
                  onClick={() => (active ? setTab('mode') : void openTopModeAlert(m))}
                  className={`rounded-[3px] px-2.5 py-1 text-[11px] font-medium transition-colors active:scale-[0.98] ${
                    active ? 'bg-cobalt text-white shadow-sm' : 'text-muted hover:bg-elevated/60 hover:text-ink'
                  }`}
                >
                  {lbl}
                </button>
              );
            })}
          </div>
          </div>

          <div className="flex items-center gap-2">
            {data && (
              <span className="hidden items-center gap-1.5 rounded-[4px] border border-line bg-canvas px-2 py-1 font-mono text-[11px] text-muted sm:inline-flex">
                <span className="dot-live size-1.5 rounded-full bg-ok text-ok" />
                {data.host.primary_iface} {data.host.primary_ip}
              </span>
            )}
            <button
              type="button"
              onClick={() => setOskOpen((v) => !v)}
              className={`flex h-7 items-center gap-1.5 rounded-[4px] border px-2 text-xs ${
                oskOpen ? 'border-cobalt bg-cobalt/15 text-cobalt' : 'border-line text-muted hover:text-ink'
              }`}
              aria-label="Toggle On-Screen Keyboard"
            >
              <Keyboard className="size-3.5" />
              <span className="hidden sm:inline">OSK</span>
            </button>
            <button
              type="button"
              onClick={() => setDark((d) => !d)}
              className="btn-ghost flex h-7 w-7 items-center justify-center"
              aria-label="Toggle theme"
            >
              {dark ? <Sun className="size-3.5" /> : <Moon className="size-3.5" />}
            </button>
            <button
              type="button"
              onClick={lockConsole}
              className="btn-ghost flex h-7 items-center gap-1 px-2.5 text-xs"
            >
              <Lock className="size-3" /> Lock
            </button>
          </div>
        </header>

        {data?.revert_active && (
          <div className="anim-banner flex items-center justify-between gap-2 border-b border-warn/40 bg-warn/10 px-4 py-2 text-xs text-warn">
            <span className="font-mono">Gateway mode changed — auto-reverting in {data.revert_seconds}s unless confirmed!</span>
            <button type="button" onClick={async () => { await api.post('/api/netctl/confirm'); await refresh(); }} className="btn-cobalt h-7 shrink-0 px-3 text-xs">
              Keep Changes
            </button>
          </div>
        )}

        <main className="flex-1 overflow-y-auto p-4">
          <div key={tab} className="anim-view">
          {!data ? (
            <div className="py-12 text-center font-mono text-xs text-muted">Loading admin workspace...</div>
          ) : tab === 'status' ? (
            <ServerHome
              status={pubStatus}
              dark={dark}
              oskOpen={oskOpen}
              unlocked={true}
              onToggleTheme={() => setDark((d) => !d)}
              onToggleOSK={() => setOskOpen((v) => !v)}
              onRefresh={() => void refresh()}
              onUnlock={() => {}}
              onOpenWizard={() => setWizardOpen(true)}
              onEnterAdmin={(t) => setTab(t)}
            />
          ) : tab === 'apps' ? (
            <TabbedShell
              tabs={[
                { id: 'tunnels', label: 'Tunnels' },
                { id: 'sites', label: 'Websites & DBs' },
                { id: 'docker', label: 'Docker' },
                { id: 'services', label: 'Services' },
              ]}
              active={appsSub}
              onChange={setAppsSub}
            >
              {appsSub === 'tunnels' && <TunnelsView host={data.host} health={data.health} onRefresh={refresh} />}
              {appsSub === 'sites' && <SitesDBView />}
              {appsSub === 'docker' && <DockerView />}
              {appsSub === 'services' && <ServicesView />}
            </TabbedShell>
          ) : tab === 'wifi' ? (
            <TabbedShell
              tabs={[
                { id: 'wifi', label: 'Multi-Wi-Fi' },
                { id: 'guest', label: 'Guest AP Portal' },
              ]}
              active={wifiSub}
              onChange={setWifiSub}
            >
              {wifiSub === 'wifi' && <MultiWifiView config={data.config} onConfigToggle={updateConfig} />}
              {wifiSub === 'guest' && <GuestAPView />}
            </TabbedShell>
          ) : tab === 'system' ? (
            <TabbedShell
              tabs={[
                { id: 'storage', label: 'Storage & Power' },
                { id: 'diag', label: 'Diagnostics' },
                { id: 'audit', label: 'Backups & Audit' },
                { id: 'settings', label: 'Settings' },
              ]}
              active={sysSub}
              onChange={setSysSub}
            >
              {sysSub === 'storage' && <StoragePowerView host={data.host} onRefresh={refresh} />}
              {sysSub === 'diag' && <DiagnosticsView />}
              {sysSub === 'audit' && <AuditBackupsView onRefresh={refresh} />}
              {sysSub === 'settings' && <SettingsView host={data.host} onRefresh={refresh} onOpenWizard={() => setWizardOpen(true)} />}
            </TabbedShell>
          ) : tab === 'clients' ? (
            <ClientsView devices={data.clients} config={data.config} onRefresh={refresh} onConfigToggle={updateConfig} />
          ) : tab === 'mode' ? (
            <NetworkModeView
              config={data.config}
              refreshKey={modeRefreshKey}
              onRefresh={refresh}
            />
          ) : tab === 'firewall' ? (
            <TabbedShell
              tabs={[
                { id: 'FWD', label: 'Rules' },
                { id: 'NAT', label: 'Port Forwards' },
                { id: 'VLAN', label: 'VLANs' },
                { id: 'DOS', label: 'DoS Protection' },
                { id: 'DNS', label: 'DNS Filter' },
                { id: 'IFACE', label: 'Interfaces' },
                { id: 'TOPO', label: 'Topology' },
              ]}
              active={fwSub}
              onChange={setFwSub}
            >
              {(fwSub === 'FWD' || fwSub === 'NAT' || fwSub === 'VLAN' || fwSub === 'DOS') && (
                <FirewallView config={data.config} pending={data.pending} revision={data.revision} initialSub={fwSub} onRefresh={refresh} onConfigToggle={updateConfig} />
              )}
              {fwSub === 'DNS' && <DNSView config={data.config} onConfigToggle={updateConfig} />}
              {fwSub === 'IFACE' && <InterfacesView interfaces={data.interfaces} />}
              {fwSub === 'TOPO' && <TopologyView config={data.config} clients={data.clients} hostname={data.host.hostname} />}
            </TabbedShell>
          ) : (
            <QoSView config={data.config} devices={data.clients} onSave={async (c) => { await api.put('/api/config', c); await api.post('/api/netctl/commit'); await refresh(); }} />
          )}
          </div>
        </main>
      </div>

      {/* Top-Bar Quick Network Mode Switch Confirmation Alert */}
      <Modal
        open={modeModal !== null}
        title={`Switch Network Mode → ${modeModal === 'host' ? 'Host Only' : modeModal === 'single-nic-gw' ? 'Single-NIC Gateway' : 'Dual-NIC Router'}`}
        onClose={() => setModeModal(null)}
      >
        <div className="space-y-3 text-xs">
          <p className="text-muted">
            {modeModal === 'host' && 'Returns safely to hosting-only mode. Stops dnsmasq DHCP and clears traffic shaping while keeping SSH, Panel, and Docker running.'}
            {modeModal === 'single-nic-gw' && 'One Ethernet port runs DHCP/DNS and bandwidth shaping. Turn OFF DHCP on your ISP router before switching.'}
            {modeModal === 'dual-nic-gw' && 'Assign separate WAN (ISP modem) and LAN (switch/AP) ports for full NAT + SQM + VLAN isolation.'}
          </p>

          {modeModal && modeModal !== 'host' && modalNICs.length > 0 && (
            <div className="grid grid-cols-1 gap-2.5 rounded-[5px] border border-line bg-canvas p-3 sm:grid-cols-2">
              <label className="space-y-1">
                <span className="text-[11px] text-muted">{modeModal === 'single-nic-gw' ? 'Gateway NIC' : 'WAN Port'}</span>
                <select
                  value={modalWAN}
                  onChange={(e) => {
                    const nextW = e.target.value;
                    setModalWAN(nextW);
                    if (modeModal === 'single-nic-gw') {
                      setModalLAN(nextW);
                      const n = modalNICs.find((x) => x.name === nextW);
                      if (n) {
                        setModalCIDR(n.suggested_lan_cidr);
                        if (n.gateway) setModalGW(n.gateway);
                        setModalStart(n.dhcp_start);
                        setModalEnd(n.dhcp_end);
                      }
                    }
                  }}
                  className="field-input h-8 w-full px-2 font-mono text-[11px]"
                >
                  {modalNICs.map((n) => (
                    <option key={n.name} value={n.name}>{n.name} ({n.ip || 'no IP'})</option>
                  ))}
                </select>
              </label>

              {modeModal === 'dual-nic-gw' && (
                <label className="space-y-1">
                  <span className="text-[11px] text-muted">LAN Port</span>
                  <select
                    value={modalLAN}
                    onChange={(e) => {
                      const nextL = e.target.value;
                      setModalLAN(nextL);
                      const n = modalNICs.find((x) => x.name === nextL);
                      if (n) {
                        setModalCIDR(n.suggested_lan_cidr);
                        setModalStart(n.dhcp_start);
                        setModalEnd(n.dhcp_end);
                      }
                    }}
                    className="field-input h-8 w-full px-2 font-mono text-[11px]"
                  >
                    {modalNICs.map((n) => (
                      <option key={n.name} value={n.name} disabled={n.name === modalWAN}>
                        {n.name} ({n.ip || 'no IP'}{n.name === modalWAN ? ' · WAN' : ''})
                      </option>
                    ))}
                  </select>
                </label>
              )}

              <div className="font-mono text-[10px] text-dim sm:col-span-2">
                LAN Subnet: <span className="text-ink">{modalCIDR}</span> · DHCP: <span className="text-ink">{modalStart}–{modalEnd}</span>
              </div>
            </div>
          )}

          {modalProbe && (
            <div className="anim-banner rounded-[4px] border border-cobalt/40 bg-cobalt/10 px-3 py-2 font-mono text-[11px] text-cobalt">
              {modalProbe}
            </div>
          )}
          {modalErr && (
            <div className="anim-banner flex items-start gap-2 rounded-[4px] border border-bad/40 bg-bad/10 px-3 py-2 text-bad">
              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
              <span>{modalErr}</span>
            </div>
          )}

          {modeModal !== 'host' && (
            <p className="font-mono text-[10px] text-dim">
              A 60-second auto-revert safety timer arms automatically after switching.
            </p>
          )}

          <div className="flex items-center justify-between border-t border-linesub pt-3">
            <button type="button" onClick={() => { setModeModal(null); setTab('mode'); }} className="text-xs text-cobalt hover:underline">
              Full NIC Settings →
            </button>
            <div className="flex gap-2">
              <button type="button" onClick={() => setModeModal(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
              <button type="button" disabled={modalBusy} onClick={confirmTopModeSwitch} className="btn-cobalt h-8 px-4 text-xs">
                {modalBusy ? 'Switching...' : 'Switch Mode'}
              </button>
            </div>
          </div>
        </div>
      </Modal>

      <SetupWizard
        open={wizardOpen}
        needsSetup={needsSetup}
        accessURLs={pubStatus?.access_urls || []}
        primaryIP={pubStatus?.primary_ip || ''}
        hostname={pubStatus?.hostname || 'portix-server'}
        onClose={() => setWizardOpen(false)}
        onOpenOSK={() => setOskOpen((v) => !v)}
        onWifiConnected={() => {
          void fetchPublicStatus();
        }}
        onSetupComplete={() => {
          setNeedsSetup(false);
          void refresh();
        }}
      />

      {oskNode}
    </div>
  );
}
