import { useCallback, useEffect, useRef, useState } from 'react';
import { AlertTriangle, Check, Network, RefreshCw, RotateCcw, Server, Shield, Wifi } from 'lucide-react';
import { api, errText } from '../api';
import { Modal } from '../components/Modal';
import type { Config, GatewayMode, NICCandidate } from '../types';

const MODES: { id: GatewayMode; title: string; tag: string; desc: string; icon: React.ReactNode }[] = [
  {
    id: 'host',
    title: 'Host Only',
    tag: 'Safe Default',
    desc: 'Hosting server only. No router changes, DHCP stays off, SSH/Panel/Docker always reachable.',
    icon: <Server className="size-4" />,
  },
  {
    id: 'single-nic-gw',
    title: 'Single-NIC Gateway',
    tag: 'Setup 1',
    desc: 'One Ethernet port runs DHCP/DNS & bandwidth shaping. Turn OFF DHCP on your ISP router first.',
    icon: <Network className="size-4" />,
  },
  {
    id: 'dual-nic-gw',
    title: 'Dual-NIC Router',
    tag: 'Setup 2',
    desc: 'Two separate ports: WAN connects to ISP modem, LAN connects to switch/AP. Full NAT + SQM.',
    icon: <Shield className="size-4" />,
  },
];

export function NetworkModeView({
  config,
  refreshKey = 0,
  onRefresh,
}: {
  config: Config;
  refreshKey?: number;
  onRefresh: () => void;
}) {
  const [nics, setNics] = useState<NICCandidate[]>([]);
  const [mode, setMode] = useState<GatewayMode>(config.mode);
  const [wanIF, setWanIF] = useState(config.wan_iface);
  const [lanIF, setLanIF] = useState(config.lan_iface);
  const [lanCIDR, setLanCIDR] = useState(config.lan_cidr);
  const [upstreamGW, setUpstreamGW] = useState(config.upstream_gw);
  const [dhcpStart, setDhcpStart] = useState(config.dhcp_start);
  const [dhcpEnd, setDhcpEnd] = useState(config.dhcp_end);
  const [probeMsg, setProbeMsg] = useState('');
  const [probeConflict, setProbeConflict] = useState(false);
  const [probeUnavailable, setProbeUnavailable] = useState(false);
  const [probing, setProbing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [resetting, setResetting] = useState(false);
  const [resetErr, setResetErr] = useState('');
  const [errMsg, setErrMsg] = useState('');
  const [okMsg, setOkMsg] = useState('');
  const [resetOpen, setResetOpen] = useState(false);
  const dirtyRef = useRef(false);

  const markDirty = () => {
    dirtyRef.current = true;
    setProbeMsg('');
    setProbeConflict(false);
    setProbeUnavailable(false);
  };

  const loadNics = useCallback(async () => {
    try {
      const list = await api.get<NICCandidate[]>('/api/netctl/nics');
      setNics(list || []);
      // Auto-replace stale eth0 only when user hasn't started editing.
      if (list && list.length > 0 && !dirtyRef.current) {
        setWanIF((cur) => (list.some((n) => n.name === cur) ? cur : list[0].name));
        setLanIF((cur) => {
          if (list.some((n) => n.name === cur)) return cur;
          const second = list.find((n) => n.name !== list[0].name);
          return second ? second.name : list[0].name;
        });
      }
    } catch (e) {
      setErrMsg(`Could not detect NICs: ${errText(e)}`);
    }
  }, []);

  useEffect(() => {
    void loadNics();
  }, [loadNics, refreshKey]);

  // Primitive-keyed sync prevents 5s polling object churn from clobbering edits.
  useEffect(() => {
    if (dirtyRef.current) return;
    setMode(config.mode);
    setWanIF(config.wan_iface);
    setLanIF(config.lan_iface);
    setLanCIDR(config.lan_cidr);
    setUpstreamGW(config.upstream_gw);
    setDhcpStart(config.dhcp_start);
    setDhcpEnd(config.dhcp_end);
  }, [config.mode, config.wan_iface, config.lan_iface, config.lan_cidr, config.upstream_gw, config.dhcp_start, config.dhcp_end]);

  const onSelectLAN = (name: string) => {
    markDirty();
    setLanIF(name);
    const n = nics.find((x) => x.name === name);
    if (n) {
      setLanCIDR(n.suggested_lan_cidr || lanCIDR);
      if (n.gateway) setUpstreamGW(n.gateway);
      setDhcpStart(n.dhcp_start || dhcpStart);
      setDhcpEnd(n.dhcp_end || dhcpEnd);
    }
  };

  const runProbe = async () => {
    setErrMsg('');
    setProbing(true);
    setProbeMsg('Checking LAN for competing DHCP servers...');
    try {
      const probeIF = mode === 'single-nic-gw' ? wanIF : lanIF;
      const res = await api.post<{ conflict: boolean; probe_unavailable?: boolean; detail: string }>(`/api/netctl/probe-dhcp?iface=${encodeURIComponent(probeIF)}`);
      setProbeConflict(res.conflict);
      setProbeUnavailable(Boolean(res.probe_unavailable));
      setProbeMsg(res.detail);
    } catch (e) {
      setProbeMsg('');
      setErrMsg(errText(e));
    } finally {
      setProbing(false);
    }
  };

  const applyMode = async () => {
    setErrMsg('');
    setOkMsg('');
    if (mode === 'dual-nic-gw' && wanIF === lanIF) {
      setErrMsg(`Dual-NIC Router needs two different ports (both WAN and LAN are set to ${wanIF}).`);
      return;
    }
    setBusy(true);
    try {
      await api.post('/api/netctl/mode', {
        mode,
        wan_iface: wanIF,
        lan_iface: mode === 'single-nic-gw' ? wanIF : lanIF,
        lan_cidr: lanCIDR,
        upstream_gw: upstreamGW,
        dhcp_start: dhcpStart,
        dhcp_end: dhcpEnd,
        auto_revert: mode !== 'host',
      });
      setOkMsg(`Switched to ${mode} successfully (${mode === 'dual-nic-gw' ? `WAN ${wanIF} → LAN ${lanIF}` : mode === 'single-nic-gw' ? `NIC ${wanIF}` : 'safe server mode'}).`);
      dirtyRef.current = false;
      onRefresh();
      await loadNics();
    } catch (e) {
      setErrMsg(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const execSafeReset = async () => {
    setResetting(true);
    setResetErr('');
    setErrMsg('');
    try {
      await api.post('/api/netctl/safe-reset');
      setResetOpen(false);
      dirtyRef.current = false;
      setOkMsg('Reverted cleanly to Host Only mode.');
      onRefresh();
      await loadNics();
    } catch (e) {
      setResetErr(errText(e));
      setErrMsg(errText(e));
    } finally {
      setResetting(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-base font-semibold text-ink">Network Mode &amp; NICs</h2>
          <p className="text-xs text-muted">Pick how PortixOS connects to your network and assign real physical ports.</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" onClick={() => void loadNics()} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
            <RefreshCw className="size-3.5" /> Rescan NICs
          </button>
          <button
            type="button"
            onClick={() => { setResetErr(''); setResetOpen(true); }}
            className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs text-bad hover:bg-bad/10"
          >
            <RotateCcw className="size-3.5" /> Safe Reset
          </button>
        </div>
      </div>

      {/* Mode Cards */}
      <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
        {MODES.map((m) => {
          const selected = mode === m.id;
          const active = config.mode === m.id;
          return (
            <button
              key={m.id}
              type="button"
              aria-pressed={selected}
              onClick={() => {
                markDirty();
                setMode(m.id);
                setErrMsg('');
                setOkMsg('');
                if (m.id === 'dual-nic-gw') {
                  const chosenLan = wanIF === lanIF ? (nics.find((n) => n.name !== wanIF)?.name || lanIF) : lanIF;
                  const nic = nics.find((n) => n.name === chosenLan);
                  setLanIF(chosenLan);
                  if (nic) {
                    setLanCIDR(nic.suggested_lan_cidr);
                    setDhcpStart(nic.dhcp_start);
                    setDhcpEnd(nic.dhcp_end);
                  }
                } else if (m.id === 'single-nic-gw') {
                  const nic = nics.find((n) => n.name === wanIF);
                  setLanIF(wanIF);
                  if (nic) {
                    setLanCIDR(nic.suggested_lan_cidr);
                    if (nic.gateway) setUpstreamGW(nic.gateway);
                    setDhcpStart(nic.dhcp_start);
                    setDhcpEnd(nic.dhcp_end);
                  }
                }
              }}
              className={`card-flat card-interactive p-4 text-left ${
                selected ? 'border-cobalt bg-elevated/60 ring-1 ring-cobalt/40' : 'hover:border-muted/50'
              }`}
            >
              <div className="flex items-center justify-between">
                <span className={`flex size-8 items-center justify-center rounded-[4px] ${selected ? 'bg-cobalt text-white' : 'bg-canvas text-muted'}`}>
                  {m.icon}
                </span>
                <div className="flex items-center gap-1.5">
                  {active && (
                    <span className="inline-flex items-center gap-1 rounded border border-ok/40 bg-ok/10 px-1.5 py-0.5 font-mono text-[10px] text-ok">
                      <Check className="size-2.5" /> Active
                    </span>
                  )}
                  <span className="rounded border border-line bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-dim">{m.tag}</span>
                </div>
              </div>
              <div className="mt-3 text-sm font-semibold text-ink">{m.title}</div>
              <p className="mt-1 text-xs leading-relaxed text-muted">{m.desc}</p>
            </button>
          );
        })}
      </div>

      {/* Detected Physical NIC Cards */}
      <div className="card-flat p-4">
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-dim">Detected Physical Interfaces ({nics.length})</h3>
          <span className="font-mono text-[10px] text-dim">Virtual bridges (docker0, veth*, ifb*) filtered out</span>
        </div>
        {nics.length === 0 ? (
          <div className="rounded border border-line bg-canvas p-4 text-center font-mono text-xs text-dim">
            No physical interfaces detected. Click Rescan NICs to retry.
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
            {nics.map((n) => (
              <div key={n.name} className="rounded-[5px] border border-line bg-canvas p-3 font-mono text-xs">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <span className={`size-2 shrink-0 rounded-full ${n.up ? 'dot-live bg-ok text-ok' : 'bg-dim'}`} />
                    <span className="truncate font-semibold text-ink">{n.name}</span>
                    {n.wireless && <Wifi className="size-3 shrink-0 text-cobalt" />}
                  </div>
                  <span className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] ${
                    n.role === 'UNUSED' ? 'border-line text-dim' : 'border-cobalt/40 bg-cobalt/10 text-cobalt'
                  }`}>
                    {n.role}
                  </span>
                </div>
                <div className="mt-1.5 text-[11px] text-muted">{n.ip ? n.cidr : 'No IPv4'} · {n.speed || (n.up ? 'Link Up' : 'No Link')}</div>
                <div className="mt-0.5 text-[10px] text-dim">{n.driver || 'nic'} · {n.mac}</div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Port Assignment & Subnet Config */}
      <div className="card-flat space-y-4 p-4">
        <h3 className="text-xs font-semibold uppercase tracking-wide text-dim">
          {mode === 'host' ? 'Host Mode — Ready to Apply' : mode === 'single-nic-gw' ? 'Single-NIC Port & DHCP Settings' : 'Dual-NIC WAN / LAN Assignment'}
        </h3>

        {mode !== 'host' && (
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <label className="space-y-1 text-xs">
              <span className="text-muted">{mode === 'single-nic-gw' ? 'Gateway NIC (WAN + LAN)' : 'WAN Port (ISP Modem)'}</span>
              <select
                value={wanIF}
                onChange={(e) => {
                  markDirty();
                  setWanIF(e.target.value);
                  if (mode === 'single-nic-gw') onSelectLAN(e.target.value);
                }}
                className="field-input h-9 w-full px-2.5 font-mono text-xs"
              >
                {nics.length === 0 && wanIF && <option value={wanIF}>{wanIF}</option>}
                {nics.map((n) => (
                  <option key={n.name} value={n.name}>
                    {n.name} ({n.ip || 'no IP'}{n.up ? ' · UP' : ' · DOWN'})
                  </option>
                ))}
              </select>
            </label>

            {mode === 'dual-nic-gw' && (
              <label className="space-y-1 text-xs">
                <span className="text-muted">LAN Port (Switch / AP)</span>
                <select
                  value={lanIF}
                  onChange={(e) => onSelectLAN(e.target.value)}
                  className="field-input h-9 w-full px-2.5 font-mono text-xs"
                >
                  {nics.length === 0 && lanIF && <option value={lanIF}>{lanIF}</option>}
                  {nics.map((n) => (
                    <option key={n.name} value={n.name} disabled={n.name === wanIF}>
                      {n.name} ({n.ip || 'no IP'}{n.name === wanIF ? ' · used as WAN' : ''})
                    </option>
                  ))}
                </select>
              </label>
            )}

            <label className="space-y-1 text-xs">
              <span className="text-muted">LAN IP / CIDR</span>
              <input value={lanCIDR} onChange={(e) => { markDirty(); setLanCIDR(e.target.value); }} className="field-input h-9 w-full px-2.5 font-mono text-xs" />
            </label>

            {mode === 'single-nic-gw' && (
              <label className="space-y-1 text-xs">
                <span className="text-muted">Upstream Router Gateway</span>
                <input value={upstreamGW} onChange={(e) => { markDirty(); setUpstreamGW(e.target.value); }} className="field-input h-9 w-full px-2.5 font-mono text-xs" />
              </label>
            )}

            <label className="space-y-1 text-xs">
              <span className="text-muted">DHCP Pool Start</span>
              <input value={dhcpStart} onChange={(e) => { markDirty(); setDhcpStart(e.target.value); }} className="field-input h-9 w-full px-2.5 font-mono text-xs" />
            </label>

            <label className="space-y-1 text-xs">
              <span className="text-muted">DHCP Pool End</span>
              <input value={dhcpEnd} onChange={(e) => { markDirty(); setDhcpEnd(e.target.value); }} className="field-input h-9 w-full px-2.5 font-mono text-xs" />
            </label>
          </div>
        )}

        {probeMsg && (
          <div className={`rounded-[4px] border px-3 py-2 font-mono text-[11px] ${
            probeConflict || probeUnavailable ? 'border-warn/40 bg-warn/10 text-warn' : 'border-ok/40 bg-ok/10 text-ok'
          }`}>
            {probeMsg}
          </div>
        )}
        {errMsg && (
          <div className="anim-banner flex items-start gap-2 rounded-[4px] border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">
            <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
            <span>{errMsg}</span>
          </div>
        )}
        {okMsg && (
          <div className="anim-banner rounded-[4px] border border-ok/40 bg-ok/10 px-3 py-2 text-xs text-ok">
            {okMsg}
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-linesub pt-3">
          <div className="flex flex-wrap items-center gap-2">
            {mode === 'single-nic-gw' && (
              <button type="button" disabled={probing || !wanIF} onClick={() => void runProbe()} className="btn-ghost h-8 px-3 text-xs">
                {probing ? 'Probing...' : 'Check DHCP Conflict'}
              </button>
            )}
            <span className="font-mono text-[10px] text-dim">
              {mode === 'host' ? 'Immediately stops dnsmasq & shaping' : '60-second auto-revert arms automatically'}
            </span>
          </div>
          <button
            type="button"
            disabled={busy}
            onClick={() => void applyMode()}
            className="btn-cobalt h-9 px-5 text-xs font-medium"
          >
            {busy ? 'Switching...' : `Apply ${MODES.find((m) => m.id === mode)?.title || mode}`}
          </button>
        </div>
      </div>

      <Modal open={resetOpen} title="Safe Reset to Host Only Mode?" closeDisabled={resetting} onClose={() => setResetOpen(false)}>
        <p className="text-xs text-muted">
          Stops DHCP &amp; traffic shaping, restores safe forwarding defaults, and keeps SSH (:22), Panel (:8443), and Docker running.
        </p>
        {resetErr && (
          <div className="mt-3 rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad" role="alert">
            {resetErr}
          </div>
        )}
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" disabled={resetting} onClick={() => setResetOpen(false)} className="btn-ghost h-9 px-3 text-xs">Cancel</button>
          <button
            type="button"
            disabled={resetting}
            onClick={() => void execSafeReset()}
            className="btn-danger h-9 px-4 text-xs"
          >
            {resetting ? 'Resetting...' : 'Execute Safe Reset'}
          </button>
        </div>
      </Modal>
    </div>
  );
}
