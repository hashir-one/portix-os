import { useCallback, useEffect, useRef, useState } from 'react';
import {
  LayoutDashboard, Users, Cable, GitFork, Shield, Gauge, Layers, ArrowRightLeft,
  Globe, Server, AppWindow, Box, HardDrive, Wifi, History, Terminal, Settings,
  Keyboard, Sun, Moon, RotateCcw, Cloud,
} from 'lucide-react';
import { api } from './api';
import { OSK } from './components/OSK';
import { Modal } from './components/Modal';
import { OverviewView } from './views/Overview';
import { ClientsView } from './views/Clients';
import { FirewallView } from './views/Firewall';
import { DNSView, InterfacesView, QoSView, TopologyView } from './views/NetworkViews';
import { DockerView, ServicesView, SitesDBView, StoragePowerView, TunnelsView } from './views/ServerViews';
import { AuditBackupsView, DiagnosticsView, MultiWifiView, SettingsView } from './views/SystemViews';
import { InstallerView } from './views/Installer';
import type { Config, GatewayMode, OSKLayout, OverviewPayload } from './types';

const NAV = [
  { group: 'MONITOR', items: [
    { id: 'overview', label: 'Overview', icon: LayoutDashboard },
    { id: 'clients', label: 'Clients & Quotas', icon: Users },
    { id: 'interfaces', label: 'Interfaces', icon: Cable },
    { id: 'topology', label: 'Topology', icon: GitFork },
  ]},
  { group: 'FIREWALL', items: [
    { id: 'firewall', label: 'Firewall ACLs', icon: Shield },
    { id: 'qos', label: 'QoS & Shaping', icon: Gauge },
    { id: 'vlans', label: 'VLANs (802.1Q)', icon: Layers },
    { id: 'nat', label: 'NAT & Ports', icon: ArrowRightLeft },
    { id: 'dns', label: 'DNS Filtering', icon: Globe },
  ]},
  { group: 'SERVER', items: [
    { id: 'tunnels', label: 'Tunnels & Portix', icon: Cloud },
    { id: 'services', label: 'Services & Stack', icon: Server },
    { id: 'sites', label: 'Websites & DBs', icon: AppWindow },
    { id: 'docker', label: 'Docker', icon: Box },
    { id: 'storage', label: 'Storage & Power', icon: HardDrive },
  ]},
  { group: 'SYSTEM', items: [
    { id: 'wifi', label: 'Multi-Wi-Fi', icon: Wifi },
    { id: 'audit', label: 'Audit & Backups', icon: History },
    { id: 'diag', label: 'Diagnostics', icon: Terminal },
    { id: 'settings', label: 'Settings', icon: Settings },
  ]},
];

export default function App() {
  const isInstallerRoute = window.location.pathname.startsWith('/installer');
  const [dark, setDark] = useState(() => localStorage.getItem('portix_theme') !== 'light');
  const [tab, setTab] = useState('overview');
  const [showInstaller, setShowInstaller] = useState(isInstallerRoute);
  const [data, setData] = useState<OverviewPayload | null>(null);
  const [modeModal, setModeModal] = useState<GatewayMode | null>(null);
  const [resetOpen, setResetOpen] = useState(false);
  const [probeMsg, setProbeMsg] = useState('');
  const [authState, setAuthState] = useState<{ checked: boolean; authed: boolean; needsSetup: boolean }>({ checked: false, authed: false, needsSetup: false });
  const [loginUser, setLoginUser] = useState('admin');
  const [loginPass, setLoginPass] = useState('');
  const [loginErr, setLoginErr] = useState('');

  // Global touchpad On-Screen Keyboard state
  const [oskOpen, setOskOpen] = useState(false);
  const [oskLayout, setOskLayout] = useState<OSKLayout>('qwerty');
  const [oskLabel, setOskLabel] = useState('Keyboard');
  const [oskPW, setOskPW] = useState(false);
  const [oskShowPW, setOskShowPW] = useState(false);
  const activeInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
    localStorage.setItem('portix_theme', dark ? 'dark' : 'light');
  }, [dark]);

  // Auto-bind OSK layout to whichever input the user taps with the A505 touchpad
  useEffect(() => {
    const onFocus = (e: FocusEvent) => {
      const t = e.target;
      if (t instanceof HTMLInputElement && t.type !== 'checkbox' && t.type !== 'radio' && t.type !== 'range') {
        activeInputRef.current = t;
        const mode = t.dataset.osk === 'num' || t.type === 'number' || t.inputMode === 'numeric' ? 'num' : 'qwerty';
        setOskLayout(mode);
        setOskPW(t.type === 'password');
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
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
    if (key === 'Enter') {
      el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
      return;
    }
    const start = el.selectionStart ?? el.value.length;
    const end = el.selectionEnd ?? el.value.length;
    if (key === 'ArrowLeft') {
      const p = Math.max(0, start - 1);
      el.setSelectionRange?.(p, p);
      return;
    }
    if (key === 'ArrowRight') {
      const p = Math.min(el.value.length, end + 1);
      el.setSelectionRange?.(p, p);
      return;
    }
    let next = el.value;
    let caret = start;
    if (key === 'Backspace') {
      if (start !== end) {
        next = el.value.slice(0, start) + el.value.slice(end);
        caret = start;
      } else if (start > 0) {
        next = el.value.slice(0, start - 1) + el.value.slice(end);
        caret = start - 1;
      }
    } else {
      next = el.value.slice(0, start) + key + el.value.slice(end);
      caret = start + key.length;
    }
    setter?.call(el, next);
    el.dispatchEvent(new Event('input', { bubbles: true }));
    try { el.setSelectionRange(caret, caret); } catch { /* number inputs reject selectionRange */ }
  };

  const togglePWVisibility = () => {
    const el = activeInputRef.current;
    if (!el) return;
    const next = !oskShowPW;
    setOskShowPW(next);
    el.type = next ? 'text' : 'password';
  };

  const refresh = useCallback(async () => {
    try {
      const d = await api.get<OverviewPayload>('/api/overview');
      setData(d);
    } catch (e) {
      if (String(e).includes('authentication required') || String(e).includes('401')) {
        setAuthState((prev) => ({ ...prev, checked: true, authed: false }));
      }
    }
  }, []);

  useEffect(() => {
    void api.get<{ needs_setup: boolean; authenticated: boolean }>('/api/auth/status').then((s) => {
      setAuthState({ checked: true, authed: s.authenticated, needsSetup: s.needs_setup });
      if (s.authenticated) void refresh();
    });
  }, [refresh]);

  useEffect(() => {
    if (!authState.authed || showInstaller) return;
    const id = setInterval(() => void refresh(), 5000);
    return () => clearInterval(id);
  }, [authState.authed, showInstaller, refresh]);

  const updateConfig = async (patch: Partial<Config>) => {
    if (!data) return;
    await api.put('/api/config', { ...data.config, ...patch });
    await refresh();
  };

  const openModeModal = async (m: GatewayMode) => {
    setModeModal(m);
    setProbeMsg('');
    if (m === 'single-nic-gw' && data) {
      const p = await api.post<{ detail: string; conflict: boolean }>(`/api/netctl/probe-dhcp?iface=${encodeURIComponent(data.config.lan_iface)}`);
      setProbeMsg(p.detail);
    }
  };

  const applyMode = async () => {
    if (!modeModal) return;
    await api.post('/api/netctl/mode', { mode: modeModal, auto_revert: modeModal !== 'host' });
    setModeModal(null);
    await refresh();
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
        <InstallerView oskOpen={oskOpen} onOpenOSK={() => setOskOpen((v) => !v)} onDone={() => { setShowInstaller(false); void refresh(); }} />
        {oskNode}
      </div>
    );
  }

  if (authState.checked && !authState.authed) {
    const submitAuth = async () => {
      setLoginErr('');
      try {
        await api.post(authState.needsSetup ? '/api/auth/setup' : '/api/auth/login', { username: loginUser, password: loginPass });
        setAuthState({ checked: true, authed: true, needsSetup: false });
        void refresh();
      } catch (e) {
        setLoginErr(String(e));
      }
    };
    return (
      <div className="flex min-h-screen items-center justify-center bg-canvas p-4">
        <div className="card-flat w-full max-w-sm space-y-4 p-6">
          <div className="flex items-center gap-2.5">
            <div className="flex size-8 items-center justify-center rounded-[4px] bg-cobalt font-mono text-sm font-bold text-white">P</div>
            <div>
              <h1 className="text-base font-semibold text-ink">PortixOS Server</h1>
              <p className="text-xs text-muted">{authState.needsSetup ? 'Create admin account' : 'Sign in to continue'}</p>
            </div>
          </div>
          <input value={loginUser} onChange={(e) => setLoginUser(e.target.value)} placeholder="Username" className="field-input h-9 w-full px-3 text-xs" />
          <input type="password" value={loginPass} onChange={(e) => setLoginPass(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && void submitAuth()} placeholder="Password" className="field-input h-9 w-full px-3 text-xs" />
          {loginErr && <div className="text-xs text-bad">{loginErr}</div>}
          <div className="flex gap-2">
            <button type="button" onClick={() => setOskOpen((v) => !v)} className="btn-ghost h-9 px-3" aria-label="On-screen keyboard">
              <Keyboard className="size-4" />
            </button>
            <button type="button" onClick={submitAuth} className="btn-cobalt h-9 flex-1 text-xs">
              {authState.needsSetup ? 'Create Admin' : 'Sign In'}
            </button>
          </div>
        </div>
        {oskNode}
      </div>
    );
  }

  return (
    <div className={`flex min-h-screen bg-canvas text-ink ${oskOpen ? 'pb-64' : ''}`}>
      {/* Fixed 198px Swiss Graphite Left Rail */}
      <aside className="hidden w-[198px] shrink-0 flex-col justify-between border-r border-line bg-rail lg:flex">
        <div className="p-3">
          <div className="flex items-center justify-between border-b border-line px-1.5 pb-3 pt-1">
            <div className="flex items-center gap-2">
              <div className="flex size-7 items-center justify-center rounded-[4px] bg-cobalt font-mono text-xs font-bold text-white">P</div>
              <div>
                <div className="text-sm font-semibold leading-tight text-ink">PortixOS</div>
                <div className="font-mono text-[10px] text-dim">Server</div>
              </div>
            </div>
            <span className="rounded border border-line bg-canvas px-1.5 py-0.5 font-mono text-[9px] text-muted">
              {data?.host.hostname || 'host'}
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
                        className={`relative flex w-full items-center gap-2.5 rounded-[4px] px-2.5 py-1.5 text-left text-xs ${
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
        <div className="flex items-center justify-between border-t border-line px-4 py-2.5 font-mono text-[10px] text-dim">
          <span>by hashir.one</span>
          <span>{data?.host.version || 'v1.0'}</span>
        </div>
      </aside>

      {/* Main Column */}
      <div className="flex min-w-0 flex-1 flex-col">
        {/* Slim 48px Top Header Bar with Mode Selector + OSK + Safe Reset */}
        <header className="flex h-12 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-line bg-rail px-4">
          <div className="flex items-center gap-1 rounded-[4px] border border-line bg-canvas p-0.5">
            {([
              ['host', 'Host Only'],
              ['single-nic-gw', 'Single-NIC GW'],
              ['dual-nic-gw', 'Dual-NIC GW'],
            ] as const).map(([m, lbl]) => {
              const active = data?.config.mode === m;
              return (
                <button
                  key={m}
                  type="button"
                  onClick={() => !active && void openModeModal(m)}
                  className={`rounded-[3px] px-2.5 py-1 text-[11px] font-medium ${
                    active ? 'bg-cobalt text-white' : 'text-muted hover:text-ink'
                  }`}
                >
                  {lbl}
                </button>
              );
            })}
          </div>

          <div className="flex items-center gap-2">
            {data && (
              <>
                <span className="hidden items-center gap-1.5 rounded-[4px] border border-line bg-canvas px-2 py-1 font-mono text-[11px] text-muted sm:inline-flex">
                  <span className="size-1.5 rounded-full bg-ok" />
                  {data.host.primary_iface} {data.host.primary_ip}
                </span>
                <span className="hidden items-center gap-1.5 rounded-[4px] border border-line bg-canvas px-2 py-1 font-mono text-[11px] text-muted xl:inline-flex">
                  Wi-Fi: {data.wifi.connected || 'Off'}
                </span>
              </>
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
              onClick={() => setResetOpen(true)}
              className="btn-ghost flex h-7 items-center gap-1 px-2 text-xs text-bad/90 hover:text-bad"
            >
              <RotateCcw className="size-3" /> Safe Reset
            </button>
          </div>
        </header>

        {/* Auto-revert Safety Banner */}
        {data?.revert_active && (
          <div className="flex items-center justify-between border-b border-warn/40 bg-warn/10 px-4 py-2 text-xs text-warn">
            <span className="font-mono">Gateway mode changed — auto-reverting in {data.revert_seconds}s unless confirmed!</span>
            <button type="button" onClick={async () => { await api.post('/api/netctl/confirm'); await refresh(); }} className="btn-cobalt h-7 px-3 text-xs">
              Keep Changes
            </button>
          </div>
        )}

        {/* Active View Canvas */}
        <main className="flex-1 overflow-y-auto p-4">
          {!data ? (
            <div className="py-12 text-center font-mono text-xs text-muted">Loading PortixOS Server telemetry...</div>
          ) : tab === 'overview' ? (
            <OverviewView data={data} dark={dark} onNav={setTab} onPause={async (m, min) => { await api.post(`/api/devices/${encodeURIComponent(m)}/pause`, { minutes: min }); await refresh(); }} />
          ) : tab === 'clients' ? (
            <ClientsView devices={data.clients} config={data.config} onRefresh={refresh} onConfigToggle={updateConfig} />
          ) : tab === 'interfaces' ? (
            <InterfacesView interfaces={data.interfaces} />
          ) : tab === 'topology' ? (
            <TopologyView config={data.config} clients={data.clients} hostname={data.host.hostname} />
          ) : tab === 'firewall' ? (
            <FirewallView config={data.config} pending={data.pending} revision={data.revision} initialSub="FWD" onRefresh={refresh} onConfigToggle={updateConfig} />
          ) : tab === 'vlans' ? (
            <FirewallView config={data.config} pending={data.pending} revision={data.revision} initialSub="VLAN" onRefresh={refresh} onConfigToggle={updateConfig} />
          ) : tab === 'nat' ? (
            <FirewallView config={data.config} pending={data.pending} revision={data.revision} initialSub="NAT" onRefresh={refresh} onConfigToggle={updateConfig} />
          ) : tab === 'qos' ? (
            <QoSView config={data.config} devices={data.clients} onSave={async (c) => { await api.put('/api/config', c); await api.post('/api/netctl/commit'); await refresh(); }} />
          ) : tab === 'dns' ? (
            <DNSView config={data.config} onConfigToggle={updateConfig} />
          ) : tab === 'tunnels' ? (
            <TunnelsView host={data.host} health={data.health} onRefresh={refresh} />
          ) : tab === 'services' ? (
            <ServicesView />
          ) : tab === 'sites' ? (
            <SitesDBView />
          ) : tab === 'docker' ? (
            <DockerView />
          ) : tab === 'storage' ? (
            <StoragePowerView host={data.host} onRefresh={refresh} />
          ) : tab === 'wifi' ? (
            <MultiWifiView config={data.config} onConfigToggle={updateConfig} />
          ) : tab === 'audit' ? (
            <AuditBackupsView onRefresh={refresh} />
          ) : tab === 'diag' ? (
            <DiagnosticsView />
          ) : (
            <SettingsView host={data.host} onRefresh={refresh} />
          )}
        </main>
      </div>

      {/* Mode Switch Modal */}
      <Modal open={modeModal !== null} title={`Switch Gateway Mode → ${modeModal}`} onClose={() => setModeModal(null)}>
        <div className="space-y-3 text-xs text-muted">
          {modeModal === 'single-nic-gw' && (
            <p>
              <strong className="text-ink">Setup 1 (Single-NIC DHCP Gateway):</strong> Turn <strong className="text-ink">OFF</strong> DHCP on your ISP router ({data?.config.upstream_gw}). PortixOS serves DHCP/DNS on {data?.config.lan_iface} and shapes every connected device.
            </p>
          )}
          {modeModal === 'dual-nic-gw' && (
            <p>
              <strong className="text-ink">Setup 2 (Dual-NIC Inline Router):</strong> Connect WAN ({data?.config.wan_iface}) to your ISP modem and LAN ({data?.config.lan_iface}) to your switch/AP. Full NAT + SQM + VLAN isolation with zero hairpin overhead.
            </p>
          )}
          {modeModal === 'host' && (
            <p>Returns to safe server-only mode. Stops dnsmasq DHCP & clears traffic shaping qdiscs while preserving SSH, Panel, and Docker.</p>
          )}
          {probeMsg && <div className="rounded border border-line bg-canvas p-2.5 font-mono text-[11px] text-cobalt">{probeMsg}</div>}
          <p className="font-mono text-[10px] text-dim">60-second auto-revert rollback timer arms automatically when enabling Gateway modes.</p>
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setModeModal(null)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" onClick={applyMode} className="btn-cobalt h-8 px-4 text-xs">Switch Mode</button>
        </div>
      </Modal>

      {/* Safe Reset Modal */}
      <Modal open={resetOpen} title="Safe Reset to Host Only Mode?" onClose={() => setResetOpen(false)}>
        <p className="text-xs text-muted">Immediately stops DHCP/shaping, clears gateway forwarding restrictions, and keeps SSH (:22), Panel (:8443), and Docker running.</p>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setResetOpen(false)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button
            type="button"
            onClick={async () => { await api.post('/api/netctl/safe-reset'); setResetOpen(false); await refresh(); }}
            className="rounded-[4px] bg-bad px-3 py-1.5 text-xs font-medium text-white"
          >
            Execute Safe Reset
          </button>
        </div>
      </Modal>

      {oskNode}
    </div>
  );
}
