import { useEffect, useRef, useState } from 'react';
import {
  Activity, ArrowDownUp, ArrowRight, BatteryCharging, Check, Cloud, Copy, Cpu, HardDrive,
  Keyboard, Lock, MemoryStick, Moon, QrCode, RefreshCw, ShieldCheck, Sun, Wand2, Wifi,
} from 'lucide-react';
import { copyText } from '../api';
import { PortixLogo } from '../components/PortixLogo';
import { Modal } from '../components/Modal';
import { QRCode } from '../components/QRCode';
import type { PublicStatusPayload } from '../types';

const MODE_LABELS: Record<string, { label: string; tone: string }> = {
  host: { label: 'Host Only', tone: 'border-line bg-canvas text-muted' },
  'single-nic-gw': { label: 'Single-NIC Gateway', tone: 'border-cobalt/40 bg-cobalt/10 text-cobalt' },
  'dual-nic-gw': { label: 'Dual-NIC Router', tone: 'border-ok/40 bg-ok/10 text-ok' },
};

function isValidIPv4(ip: string): boolean {
  const parts = ip.split('.');
  if (parts.length !== 4) return false;
  return parts.every((p) => /^\d{1,3}$/.test(p) && Number(p) >= 0 && Number(p) <= 255);
}

function MetricBar({
  icon,
  label,
  value,
  sub,
  pct,
  loaded,
  barColor,
}: {
  icon: React.ReactNode;
  label: string;
  value: string;
  sub: string;
  pct: number;
  loaded: boolean;
  barColor: string;
}) {
  const clamped = Number.isFinite(pct) ? Math.max(0, Math.min(100, pct)) : 0;
  return (
    <div className="card-flat p-4">
      <div className="flex items-center justify-between text-xs text-muted">
        <span className="flex items-center gap-1.5">{icon} {label}</span>
        <span className="font-mono text-[11px] tabular-nums text-dim">{loaded ? `${clamped.toFixed(0)}%` : '—'}</span>
      </div>
      <div className="mt-2 font-mono text-2xl font-semibold tabular-nums text-ink">{value}</div>
      <div className="mt-0.5 font-mono text-[11px] text-dim">{sub}</div>
      <div className="mt-3 h-1.5 w-full overflow-hidden rounded-full bg-elevated">
        <div className={`anim-bar h-full rounded-full ${barColor}`} style={{ width: loaded ? `${clamped}%` : '0%' }} />
      </div>
    </div>
  );
}

export function ServerHome({
  status,
  dark,
  oskOpen,
  unlocked,
  onToggleTheme,
  onToggleOSK,
  onRefresh,
  onUnlock,
  onOpenWizard,
  onEnterAdmin,
}: {
  status: PublicStatusPayload | null;
  dark: boolean;
  oskOpen: boolean;
  unlocked: boolean;
  onToggleTheme: () => void;
  onToggleOSK: () => void;
  onRefresh: () => void;
  onUnlock: () => void;
  onOpenWizard?: () => void;
  onEnterAdmin?: (tab: string) => void;
}) {
  const [qrOpen, setQrOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const [copyErr, setCopyErr] = useState('');
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
    };
  }, []);

  const allHealthy = status ? status.health.healthy === status.health.total : false;
  const modeInfo = MODE_LABELS[status?.mode || 'host'] || MODE_LABELS.host;
  const memPct = status && status.mem_total_mb > 0 ? (status.mem_used_mb / status.mem_total_mb) * 100 : 0;
  const diskPct = status && status.disk_total_gb > 0 ? (status.disk_used_gb / status.disk_total_gb) * 100 : 0;
  const tunnels = status?.tunnels || [];
  const connectedCount = tunnels.filter((t) => t.ready).length;
  const services = status?.services || [];
  const validIP = status?.primary_ip && isValidIPv4(status.primary_ip) ? status.primary_ip : '';
  const proto = typeof window !== 'undefined' && window.location.protocol === 'https:' ? 'https' : 'http';
  const primaryURL =
    status?.access_urls?.find((u) => u.primary)?.url ||
    (validIP ? `${proto}://${validIP}:8443` : `${proto}://${status?.hostname || 'portix-server'}.local:8443`);
  const secondaryURLs = (status?.access_urls || []).filter((u) => !u.primary && u.url !== primaryURL);

  const copyAccess = async (url = primaryURL) => {
    setCopyErr('');
    if (await copyText(url)) {
      setCopied(true);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => setCopied(false), 1600);
    } else {
      setCopyErr('Copy failed');
    }
  };

  const body = (
    <div className="mx-auto w-full max-w-[1060px] space-y-3.5 px-3 sm:px-5 py-4">
      {/* Hero Server Status Card */}
      <div className="anim-view card-flat flex flex-wrap items-center justify-between gap-4 p-4">
        <div className="flex min-w-0 items-center gap-3.5">
          <PortixLogo size={46} ready={allHealthy} />
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="truncate text-lg font-semibold tracking-tight text-ink">
                {status?.hostname || 'PortixOS Server'}
              </h1>
              <span className="rounded border border-line bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-dim">
                v{status?.version || '1.0.0-alpha.7'} · {status?.codename || 'Kestrel'}
              </span>
              <span
                className={`inline-flex items-center gap-1.5 rounded border px-2 py-0.5 font-mono text-[11px] font-medium ${
                  allHealthy ? 'border-ok/40 bg-ok/10 text-ok' : 'border-warn/40 bg-warn/10 text-warn'
                }`}
              >
                <span className={`dot-live size-1.5 rounded-full ${allHealthy ? 'bg-ok text-ok' : 'bg-warn text-warn'}`} />
                {status?.health.label || 'Checking...'}
              </span>
            </div>
            <p className="mt-1 font-mono text-xs text-muted">
              {status ? `${status.base_os} · Up ${status.uptime} · ${status.primary_iface || 'net'} ${status.primary_ip || 'offline'}` : 'Loading server health...'}
            </p>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <span className={`rounded-[4px] border px-2.5 py-1 font-mono text-[11px] ${modeInfo.tone}`}>
            {modeInfo.label}
          </span>
          <button
            type="button"
            onClick={onRefresh}
            className="btn-ghost flex h-8 w-8 items-center justify-center"
            aria-label="Refresh status"
          >
            <RefreshCw className="size-3.5" />
          </button>
          {!unlocked && (
            <button
              type="button"
              onClick={onUnlock}
              className="btn-cobalt flex h-8 items-center gap-1.5 px-3.5 text-xs font-medium"
            >
              <Lock className="size-3.5" /> Unlock Network &amp; Admin
            </button>
          )}
        </div>
      </div>

      {/* Web Access Link + WAN Watchdog Compact Strip */}
      {status && (
        <div className="anim-stagger-1 card-flat flex flex-wrap items-center justify-between gap-2.5 px-4 py-2.5 text-xs">
          <div className="min-w-0 flex-1 space-y-1.5">
            <div className="flex flex-wrap items-center gap-2 font-mono text-[11px]">
              <span className="text-dim">Open from Phone/PC:</span>
              <span className="break-all rounded border border-line bg-canvas px-2 py-0.5 text-ink">{primaryURL}</span>
              <button type="button" onClick={() => void copyAccess(primaryURL)} className="btn-ghost flex h-8 items-center gap-1 px-2.5 text-[11px]">
                {copied ? <Check className="size-3 text-ok" /> : <Copy className="size-3" />}
                {copied ? 'Copied' : copyErr || 'Copy'}
              </button>
              <button type="button" onClick={() => setQrOpen(true)} className="btn-ghost flex h-8 items-center gap-1 px-2.5 text-[11px]">
                <QrCode className="size-3" /> QR
              </button>
              {onOpenWizard && (
                <button type="button" onClick={onOpenWizard} className="flex h-8 items-center gap-1 rounded-[4px] border border-cobalt/40 bg-cobalt/10 px-2.5 text-[11px] text-cobalt hover:bg-cobalt/20">
                  <Wand2 className="size-3" /> Setup Wizard
                </button>
              )}
            </div>
            {secondaryURLs.length > 0 && (
              <div className="flex flex-wrap items-center gap-2 font-mono text-[10px] text-dim">
                <span>Also reachable:</span>
                {secondaryURLs.map((u) => (
                  <button
                    key={u.url}
                    type="button"
                    title={u.url}
                    onClick={() => void copyAccess(u.url)}
                    className="max-w-full rounded border border-line bg-canvas px-2 py-0.5 text-left text-muted hover:text-ink"
                  >
                    <span className="text-dim">{u.label}:</span>{' '}
                    <span className="break-words text-ink">{u.url}</span>
                  </button>
                ))}
              </div>
            )}
          </div>
          {status.watchdog && (
            <div className="flex flex-wrap items-center gap-2">
              {status.watchdog.failover_active && (
                <span className="rounded border border-warn/40 bg-warn/10 px-2 py-0.5 font-mono text-[10px] text-warn">
                  FAILOVER · {status.watchdog.backup_iface || 'backup'}
                </span>
              )}
              <div className={`flex items-center gap-1.5 font-mono text-[11px] ${
                status.watchdog.status === 'online' ? 'text-ok' : status.watchdog.status === 'checking' ? 'text-dim' : 'text-bad'
              }`}>
                <Activity className="size-3.5" />
                {status.watchdog.status === 'online'
                  ? `WAN OK · ${status.watchdog.internet_ms.toFixed(1)} ms`
                  : status.watchdog.status === 'isp_down'
                  ? 'Modem OK · ISP Down'
                  : status.watchdog.status === 'modem_down'
                  ? 'Modem Unreachable'
                  : 'WAN Checking...'}
              </div>
            </div>
          )}
        </div>
      )}

      {/* Quick Connection Chips */}
      {status && (
        <div className="anim-stagger-1 grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div className="card-flat px-3.5 py-2.5">
            <div className="font-mono text-[10px] uppercase tracking-wide text-dim">Server IP</div>
            <div className="mt-0.5 truncate font-mono text-sm font-medium text-ink tabular-nums">
              {status.primary_ip || 'Not assigned'}
            </div>
          </div>
          <div className="card-flat px-3.5 py-2.5">
            <div className="flex items-center gap-1 font-mono text-[10px] uppercase tracking-wide text-dim">
              <Wifi className="size-3" /> Wi-Fi
            </div>
            <div className="mt-0.5 truncate font-mono text-sm font-medium text-ink">
              {status.wifi_connected ? 'Connected' : 'Disconnected'}
            </div>
          </div>
          <div className="card-flat px-3.5 py-2.5">
            <div className="flex items-center gap-1 font-mono text-[10px] uppercase tracking-wide text-dim">
              <BatteryCharging className="size-3" /> Power &amp; Lid
            </div>
            <div className="mt-0.5 font-mono text-sm font-medium text-ink tabular-nums">
              {status.ac_online ? 'AC' : 'BAT'}{status.battery_pct >= 0 ? ` ${status.battery_pct}%` : ''} · <span className="uppercase text-muted">{status.lid_policy}</span>
            </div>
          </div>
          <div className="card-flat px-3.5 py-2.5">
            <div className="flex items-center gap-1 font-mono text-[10px] uppercase tracking-wide text-dim">
              <ArrowDownUp className="size-3" /> Live Traffic
            </div>
            <div className="mt-0.5 flex flex-wrap items-baseline gap-x-1.5 font-mono text-sm font-medium tabular-nums text-ink">
              <span className="whitespace-nowrap">{status.down_mbps.toFixed(1)} ↓</span>
              <span className="whitespace-nowrap text-muted">{status.up_mbps.toFixed(1)} ↑ Mbps</span>
            </div>
          </div>
        </div>
      )}

      {/* Cloudflare Tunnels */}
      <div className="anim-stagger-2 space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
          <div className="flex flex-wrap items-center gap-2 text-xs font-medium text-ink">
            <Cloud className="size-4 text-cobalt" />
            <span>Cloudflare Tunnels</span>
            <span className="font-mono text-[11px] text-dim">
              WAN <ArrowRight className="inline size-3" /> Edge ({connectedCount}/{tunnels.length || 2} Ready) <ArrowRight className="inline size-3" /> {status?.hostname || 'server'}
            </span>
          </div>
          {unlocked && onEnterAdmin && (
            <button type="button" onClick={() => onEnterAdmin('apps')} className="h-8 text-xs text-cobalt hover:underline">
              Manage Tunnels →
            </button>
          )}
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          {tunnels.length === 0 ? (
            <div className="card-flat p-4 font-mono text-xs text-dim sm:col-span-2">
              No tunnels configured yet. Unlock admin to paste Panel or Apps tunnel tokens.
            </div>
          ) : (
            tunnels.map((t) => (
              <div key={t.id} className="card-flat card-interactive flex items-center justify-between gap-2 p-4">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className={`${t.ready ? 'dot-live bg-ok text-ok' : t.status === 'connecting' ? 'dot-live bg-warn text-warn' : 'bg-dim'} size-2 shrink-0 rounded-full`} />
                    <span className="text-sm font-semibold text-ink">{t.name}</span>
                    <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase ${
                      t.ready ? 'border-ok/40 bg-ok/10 text-ok' : t.status === 'connecting' ? 'border-warn/40 bg-warn/10 text-warn' : 'border-line text-dim'
                    }`}>
                      {t.status}
                    </span>
                  </div>
                  <div className="mt-1 truncate font-mono text-xs text-muted">{t.domain || 'domain not set'}</div>
                </div>
                <div className="shrink-0 text-right font-mono text-xs tabular-nums">
                  <div className="text-ink">{t.ready ? `${t.ready_connections} conns` : '—'}</div>
                  <div className="text-[10px] uppercase text-dim">{t.protocol || 'quic'}</div>
                </div>
              </div>
            ))
          )}
        </div>
      </div>

      {/* 4 Hardware Resource Bars */}
      <div className="anim-stagger-3 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <MetricBar
          icon={<Cpu className="size-3.5 text-cobalt" />}
          label="CPU"
          value={status ? `${status.cpu_pct.toFixed(0)}%` : '—'}
          sub={status ? `${status.cpu_cores} cores · ${status.cpu_mhz > 0 ? `${(status.cpu_mhz / 1000).toFixed(2)} GHz` : '—'}${status.temp_c > 0 ? ` · ${status.temp_c}°C` : ''}` : '—'}
          pct={status?.cpu_pct || 0}
          loaded={Boolean(status)}
          barColor={(status?.cpu_pct || 0) > 85 ? 'bg-bad' : 'bg-cobalt'}
        />
        <MetricBar
          icon={<MemoryStick className="size-3.5 text-ok" />}
          label="Memory"
          value={status ? `${(status.mem_used_mb / 1024).toFixed(1)}G` : '—'}
          sub={status ? `of ${(status.mem_total_mb / 1024).toFixed(1)}G · ZRAM ${(status.zram_mb / 1024).toFixed(1)}G` : '—'}
          pct={memPct}
          loaded={Boolean(status)}
          barColor={memPct > 88 ? 'bg-warn' : 'bg-ok'}
        />
        <MetricBar
          icon={<HardDrive className="size-3.5 text-muted" />}
          label="Storage"
          value={status && status.disk_total_gb > 0 ? `${status.disk_used_gb.toFixed(1)}G` : '—'}
          sub={status && status.disk_total_gb > 0 ? `${(status.disk_total_gb - status.disk_used_gb).toFixed(1)}G free of ${status.disk_total_gb.toFixed(1)}G` : '—'}
          pct={diskPct}
          loaded={Boolean(status && status.disk_total_gb > 0)}
          barColor={diskPct > 88 ? 'bg-bad' : 'bg-cobalt'}
        />
        <MetricBar
          icon={<ShieldCheck className="size-3.5 text-ok" />}
          label="Services"
          value={status ? `${status.health.healthy}/${status.health.total}` : '—'}
          sub={status ? (allHealthy ? 'All core services running' : 'Check degraded services below') : '—'}
          pct={status && status.health.total > 0 ? (status.health.healthy / status.health.total) * 100 : 0}
          loaded={Boolean(status && status.health.total > 0)}
          barColor={allHealthy ? 'bg-ok' : 'bg-warn'}
        />
      </div>

      {/* Core Services Status Strip */}
      <div className="anim-stagger-3 card-flat p-3.5">
        <div className="mb-2 flex items-center justify-between">
          <h2 className="text-xs font-semibold uppercase tracking-wide text-dim">Core Services</h2>
          {unlocked && onEnterAdmin && (
            <button type="button" onClick={() => onEnterAdmin('apps')} className="h-8 text-xs text-cobalt hover:underline">
              Controls →
            </button>
          )}
        </div>
        <div className="flex flex-wrap gap-2">
          {services.length === 0 ? (
            <span className="font-mono text-xs text-dim">Waiting for service status...</span>
          ) : (
            services.map((s) => (
              <span
                key={s.name}
                className={`inline-flex items-center gap-1.5 rounded-[4px] border px-2.5 py-1 font-mono text-[11px] ${
                  s.active ? 'border-ok/30 bg-ok/5 text-ink' : 'border-line bg-canvas text-dim'
                }`}
              >
                <span className={`size-1.5 rounded-full ${s.active ? 'bg-ok' : 'bg-dim'}`} />
                {s.name}
              </span>
            ))
          )}
        </div>
      </div>

      {/* Unlock Network & Admin CTA */}
      {!unlocked && (
        <div className="card-flat flex flex-wrap items-center justify-between gap-4 border-cobalt/30 bg-rail p-4">
          <div className="flex items-start gap-3">
            <div className="flex size-9 shrink-0 items-center justify-center rounded-[5px] bg-cobalt/15 text-cobalt">
              <Lock className="size-4" />
            </div>
            <div>
              <h3 className="text-sm font-semibold text-ink">Network &amp; Admin Controls are Locked</h3>
              <p className="mt-0.5 text-xs text-muted">
                Enter your password to switch NIC / Gateway modes, manage Wi-Fi, Guest AP, clients, firewall rules, Docker, and power settings.
              </p>
            </div>
          </div>
          <button
            type="button"
            onClick={onUnlock}
            className="btn-cobalt flex h-9 items-center gap-2 px-4 text-xs font-medium"
          >
            <Lock className="size-3.5" /> Enter Password to Unlock
          </button>
        </div>
      )}

      <Modal open={qrOpen} title="Scan to Open PortixOS on Phone" onClose={() => setQrOpen(false)} width="max-w-sm">
        <div className="flex flex-col items-center gap-3 text-center text-xs">
          <QRCode value={primaryURL} size={172} />
          <div className="break-all font-mono text-ink">{primaryURL}</div>
          {secondaryURLs.length > 0 && (
            <div className="w-full space-y-1 border-t border-linesub pt-2 font-mono text-[10px] text-dim">
              {secondaryURLs.map((u) => (
                <div key={u.url} className="break-all">{u.label}: <span className="text-muted">{u.url}</span></div>
              ))}
            </div>
          )}
          <p className="text-muted">Connect your phone to the same Wi-Fi or LAN and scan with your camera.</p>
          <button type="button" onClick={() => void copyAccess(primaryURL)} className="btn-cobalt h-9 px-4 text-xs">
            {copied ? 'Copied Link!' : copyErr || 'Copy Access Link'}
          </button>
        </div>
      </Modal>
    </div>
  );

  if (unlocked) {
    return body;
  }

  return (
    <div className={`flex min-h-screen flex-col bg-canvas text-ink ${oskOpen ? 'pb-72' : ''}`}>
      <header className="flex min-h-12 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-line bg-rail px-3 sm:px-5 py-1.5">
        <div className="flex items-center gap-2">
          <PortixLogo size={26} />
          <span className="text-sm font-semibold text-ink">PortixOS</span>
          <span className="font-mono text-[10px] text-dim">Server Status</span>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={onToggleOSK}
            className={`flex h-8 items-center gap-1.5 rounded-[4px] border px-2.5 text-xs ${
              oskOpen ? 'border-cobalt bg-cobalt/15 text-cobalt' : 'border-line text-muted hover:text-ink'
            }`}
            aria-label="Toggle On-Screen Keyboard"
          >
            <Keyboard className="size-3.5" />
            <span className="hidden sm:inline">OSK</span>
          </button>
          <button
            type="button"
            onClick={onToggleTheme}
            className="btn-ghost flex h-8 w-8 items-center justify-center"
            aria-label="Toggle theme"
          >
            {dark ? <Sun className="size-3.5" /> : <Moon className="size-3.5" />}
          </button>
          <button
            type="button"
            onClick={onUnlock}
            className="btn-cobalt flex h-8 items-center gap-1.5 px-3 text-xs font-medium"
          >
            <Lock className="size-3" /> Unlock
          </button>
        </div>
      </header>
      <main className="flex-1 overflow-y-auto">{body}</main>
      <footer className="border-t border-line bg-rail py-2.5 text-center font-mono text-[10px] text-dim">
        PortixOS Server · by Muhammed Hashir M (<a href="https://hashir.one" target="_blank" rel="noreferrer" className="text-cobalt hover:underline">hashir.one</a>) · Read-only status view
      </footer>
    </div>
  );
}
