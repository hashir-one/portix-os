import { useEffect, useState } from 'react';
import { Plus, Trash2, GitCompare, RotateCcw, Download, Check } from 'lucide-react';
import { api, fmtBytes } from '../api';
import { Modal } from '../components/Modal';
import type { ACLRule, Config, PortForward, VLAN } from '../types';

export function FirewallView({
  config,
  pending,
  revision,
  initialSub = 'FWD',
  onRefresh,
  onConfigToggle,
}: {
  config: Config;
  pending: boolean;
  revision: number;
  initialSub?: 'INPUT' | 'FWD' | 'NAT' | 'VLAN' | 'DOS';
  onRefresh: () => void;
  onConfigToggle: (patch: Partial<Config>) => void;
}) {
  const [sub, setSub] = useState<'INPUT' | 'FWD' | 'NAT' | 'VLAN' | 'DOS'>(initialSub);
  const [rules, setRules] = useState<ACLRule[]>([]);
  const [vlans, setVLANs] = useState<VLAN[]>([]);
  const [nats, setNATs] = useState<PortForward[]>([]);
  const [diffLines, setDiffLines] = useState<string[] | null>(null);
  const [fwErr, setFwErr] = useState('');
  const [addOpen, setAddOpen] = useState(false);
  const [newRule, setNewRule] = useState<Partial<ACLRule>>({ num: 200, chain: 'FWD', action: 'DROP', proto: 'tcp', src: 'vlan:20', dst: 'vlan:1', dst_port: '', enabled: true, comment: '' });
  const [vlanOpen, setVlanOpen] = useState(false);
  const [newVlan, setNewVlan] = useState<Partial<VLAN>>({ id: 20, name: 'IoT', parent: config.lan_iface || 'eth0', cidr: '192.168.20.1/24', dhcp_start: '192.168.20.100', dhcp_end: '192.168.20.220', isolated: true, rate_mbps: 20, enabled: true });
  const [natOpen, setNatOpen] = useState(false);
  const [newNat, setNewNat] = useState<Partial<PortForward>>({ name: '', proto: 'tcp', ext_port: 8080, int_ip: '', int_port: 80, enabled: true });

  const load = async () => {
    const [r, v, n] = await Promise.all([api.get<ACLRule[]>('/api/acl'), api.get<VLAN[]>('/api/vlans'), api.get<PortForward[]>('/api/nat')]);
    setRules(r || []);
    setVLANs(v || []);
    setNATs(n || []);
  };
  useEffect(() => { void load(); }, []);
  useEffect(() => { setSub(initialSub); }, [initialSub]);

  const toggleRule = async (r: ACLRule) => {
    if (r.locked) return;
    setFwErr('');
    try {
      await api.put(`/api/acl/${r.id}`, { ...r, enabled: !r.enabled });
      await load();
      onRefresh();
    } catch (e) {
      setFwErr(String(e));
    }
  };

  const addRule = async () => {
    setFwErr('');
    try {
      await api.post('/api/acl', newRule);
      setAddOpen(false);
      await load();
      onRefresh();
    } catch (e) {
      setFwErr(String(e));
    }
  };

  const addVLAN = async () => {
    setFwErr('');
    try {
      await api.post('/api/vlans', newVlan);
      setVlanOpen(false);
      await load();
      onRefresh();
    } catch (e) {
      setFwErr(String(e));
    }
  };

  const addNAT = async () => {
    setFwErr('');
    try {
      await api.post('/api/nat', newNat);
      setNatOpen(false);
      await load();
      onRefresh();
    } catch (e) {
      setFwErr(String(e));
    }
  };

  const viewDiff = async () => {
    setFwErr('');
    try {
      const d = await api.get<{ diff: string[] }>('/api/netctl/diff');
      setDiffLines(d.diff);
    } catch (e) {
      setFwErr(String(e));
    }
  };

  const commit = async () => {
    setFwErr('');
    try {
      await api.post('/api/netctl/commit');
      setDiffLines(null);
      await load();
      onRefresh();
    } catch (e) {
      setFwErr(String(e));
    }
  };

  const visibleRules = rules.filter((r) => (sub === 'INPUT' ? r.chain === 'INPUT' : r.chain === 'FWD'));

  return (
    <div className="space-y-3">
      {/* Action toolbar (no duplicate top tabs — parent TabbedShell owns Rules / Port Forwards / VLANs / DoS!) */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-2">
        <div className="flex flex-wrap gap-1">
          {(sub === 'INPUT' || sub === 'FWD') ? (
            [
              ['FWD', 'Forward ACL (PORTIX_FWD)'],
              ['INPUT', 'Inbound (PORTIX_INPUT)'],
            ].map(([k, lbl]) => (
              <button
                key={k}
                type="button"
                onClick={() => setSub(k as typeof sub)}
                className={`rounded-[4px] px-3 py-1.5 text-xs font-medium ${
                  sub === k ? 'bg-elevated text-ink border border-line' : 'text-muted hover:text-ink'
                }`}
              >
                {lbl}
              </button>
            ))
          ) : (
            <span className="px-1 font-mono text-[11px] uppercase text-dim">
              {sub === 'NAT' ? 'NAT & Port Forwards' : sub === 'VLAN' ? '802.1Q VLAN Interfaces' : 'DoS & Perimeter Protection'}
            </span>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {pending && (
            <span className="rounded-[4px] border border-warn/40 bg-warn/10 px-2 py-1 font-mono text-[11px] text-warn">
              Pending Changes
            </span>
          )}
          <button type="button" onClick={viewDiff} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
            <GitCompare className="size-3.5" /> Diff
          </button>
          <button type="button" onClick={commit} className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs text-ok">
            <Check className="size-3.5" /> Commit
          </button>
          <a href="/api/backup/export" className="btn-ghost flex h-8 items-center gap-1.5 px-2.5 text-xs">
            <Download className="size-3.5" /> Backup
          </a>
          {(sub === 'INPUT' || sub === 'FWD') && (
            <button type="button" onClick={() => { setNewRule({ ...newRule, chain: sub }); setAddOpen(true); }} className="btn-cobalt flex h-8 items-center gap-1.5 px-3 text-xs">
              <Plus className="size-3.5" /> Add ACL Rule
            </button>
          )}
          {sub === 'VLAN' && (
            <button type="button" onClick={() => { setNewVlan({ ...newVlan, parent: config.lan_iface || 'eth0' }); setVlanOpen(true); }} className="btn-cobalt flex h-8 items-center gap-1.5 px-3 text-xs">
              <Plus className="size-3.5" /> Add VLAN
            </button>
          )}
          {sub === 'NAT' && (
            <button type="button" onClick={() => setNatOpen(true)} className="btn-cobalt flex h-8 items-center gap-1.5 px-3 text-xs">
              <Plus className="size-3.5" /> Add Forward
            </button>
          )}
        </div>
      </div>

      {fwErr && <div className="rounded border border-bad/40 bg-bad/10 px-3 py-2 text-xs text-bad">{fwErr}</div>}

      {(sub === 'INPUT' || sub === 'FWD') && (
        <div className="card-flat overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-line font-mono text-[10px] uppercase text-dim">
                <th className="py-2.5 pl-3 pr-2 font-medium">#</th>
                <th className="py-2.5 pr-3 font-medium">Enable</th>
                <th className="py-2.5 pr-3 font-medium">Action</th>
                <th className="py-2.5 pr-3 font-medium">Proto</th>
                <th className="py-2.5 pr-3 font-medium">Source</th>
                <th className="py-2.5 pr-3 font-medium">Destination / Port</th>
                <th className="py-2.5 pr-3 font-medium">Hits / Bytes</th>
                <th className="py-2.5 pr-3 font-medium">Comment</th>
                <th className="py-2.5 pr-3 text-right font-medium">Del</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-linesub">
              {visibleRules.map((r) => {
                const badge =
                  r.action === 'ALLOW' ? 'border-ok/40 text-ok bg-ok/10' : r.action === 'LIMIT' ? 'border-warn/40 text-warn bg-warn/10' : 'border-bad/40 text-bad bg-bad/10';
                return (
                  <tr key={r.id} className={r.enabled ? '' : 'opacity-50'}>
                    <td className="py-2.5 pl-3 pr-2 font-mono text-muted tabular-nums">{r.num}</td>
                    <td className="py-2.5 pr-3">
                      <button
                        type="button"
                        disabled={r.locked}
                        onClick={() => toggleRule(r)}
                        className={`rounded border px-2 py-0.5 font-mono text-[10px] ${r.enabled ? 'border-ok/40 text-ok' : 'border-line text-dim'}`}
                      >
                        {r.enabled ? 'ON' : 'OFF'}
                      </button>
                    </td>
                    <td className="py-2.5 pr-3">
                      <span className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${badge}`}>{r.action}</span>
                    </td>
                    <td className="py-2.5 pr-3 font-mono uppercase text-muted">{r.proto}</td>
                    <td className="py-2.5 pr-3 font-mono text-ink">{r.src}</td>
                    <td className="py-2.5 pr-3 font-mono text-ink">
                      {r.dst} {r.dst_port && <span className="text-muted">:{r.dst_port}</span>}
                    </td>
                    <td className="py-2.5 pr-3 font-mono text-muted tabular-nums whitespace-nowrap">
                      {r.hits.toLocaleString()} / {fmtBytes(r.bytes)}
                    </td>
                    <td className="py-2.5 pr-3 text-muted">{r.comment}</td>
                    <td className="py-2.5 pr-3 text-right">
                      {!r.locked && (
                        <button
                          type="button"
                          onClick={async () => { setFwErr(''); try { await api.del(`/api/acl/${r.id}`); await load(); onRefresh(); } catch (e) { setFwErr(String(e)); } }}
                          className="rounded p-1 text-dim hover:text-bad"
                          aria-label={`Delete rule ${r.num}`}
                        >
                          <Trash2 className="size-3.5" />
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {sub === 'VLAN' && (
        <div className="card-flat p-4">
          <div className="mb-3 text-xs font-semibold text-ink">802.1Q VLAN Interfaces</div>
          <div className="divide-y divide-linesub text-xs">
            {vlans.map((v) => (
              <div key={v.id} className="flex flex-wrap items-center justify-between gap-2 py-2.5">
                <div>
                  <span className="font-mono font-semibold text-ink">VLAN {v.id} · {v.name}</span>
                  <span className="ml-3 font-mono text-muted">{v.cidr} ({v.id === 1 ? v.parent : `${v.parent}.${v.id}`})</span>
                </div>
                <div className="flex items-center gap-2">
                  {v.isolated && <span className="rounded border border-warn/40 px-1.5 py-0.5 font-mono text-[10px] text-warn">Isolated</span>}
                  {v.rate_mbps > 0 && <span className="rounded border border-line px-1.5 py-0.5 font-mono text-[10px] text-muted">{v.rate_mbps} Mbps cap</span>}
                  <button
                    type="button"
                    onClick={async () => { setFwErr(''); try { await api.post('/api/vlans', { ...v, enabled: !v.enabled }); await load(); onRefresh(); } catch (e) { setFwErr(String(e)); } }}
                    className={`rounded border px-2 py-0.5 font-mono text-[10px] ${v.enabled ? 'border-ok/40 text-ok' : 'border-line text-dim'}`}
                  >
                    {v.enabled ? 'ENABLED' : 'OFF'}
                  </button>
                  {v.id !== 1 && (
                    <button
                      type="button"
                      onClick={async () => { setFwErr(''); try { await api.del(`/api/vlans/${v.id}`); await load(); onRefresh(); } catch (e) { setFwErr(String(e)); } }}
                      className="rounded p-1 text-dim hover:text-bad"
                      aria-label={`Delete VLAN ${v.id}`}
                    >
                      <Trash2 className="size-3.5" />
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {sub === 'NAT' && (
        <div className="card-flat p-4">
          <div className="mb-2 text-xs font-semibold text-ink">DNAT / Port Forwarding (Dual-NIC GW Mode)</div>
          <div className="divide-y divide-linesub text-xs font-mono">
            {nats.map((pf) => (
              <div key={pf.id} className="flex items-center justify-between py-2.5">
                <div>
                  <span className="font-sans font-medium text-ink">{pf.name}</span>
                  <span className="ml-3 text-muted uppercase">{pf.proto} :{pf.ext_port} → {pf.int_ip}:{pf.int_port}</span>
                </div>
                <button
                  type="button"
                  onClick={async () => { setFwErr(''); try { await api.del(`/api/nat/${pf.id}`); await load(); onRefresh(); } catch (e) { setFwErr(String(e)); } }}
                  className="text-dim hover:text-bad"
                  aria-label={`Delete ${pf.name}`}
                >
                  <Trash2 className="size-3.5" />
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {sub === 'DOS' && (
        <div className="card-flat space-y-3 p-4">
          <div>
            <h2 className="text-sm font-semibold text-ink">DoS Protection & Perimeter Hardening</h2>
            <p className="text-xs text-muted">
              Kernel-level nftables guards protecting the server and routed clients without disrupting Docker bridges.
            </p>
          </div>
          <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2">
            {([
              ['syn_flood_guard', 'SYN Flood Guard', 'Drop excess inbound new TCP SYNs above 40/s (burst 80).'],
              ['icmp_rate_limit', 'ICMP Rate Limit', 'Limit IPv4/IPv6 ping replies to 15 packets/second.'],
              ['bogon_filter', 'WAN Bogon Filter', 'Drop spoofed 0.0.0.0/8, 127/8, 169.254/16, 224/4 on WAN (Gateway modes).'],
              ['quarantine_unknown', 'Quarantine Unknown Devices', 'Block untrusted newly seen MACs until allowed (Gateway modes).'],
            ] as const).map(([key, label, desc]) => {
              const on = Boolean(config[key]);
              return (
                <button
                  key={key}
                  type="button"
                  onClick={() => onConfigToggle({ [key]: !on })}
                  className={`flex items-start justify-between gap-3 rounded-[5px] border p-3 text-left transition-colors ${
                    on ? 'border-ok/40 bg-ok/5' : 'border-line bg-canvas hover:bg-elevated'
                  }`}
                >
                  <div>
                    <div className="text-xs font-semibold text-ink">{label}</div>
                    <div className="mt-0.5 text-[11px] text-muted">{desc}</div>
                  </div>
                  <span className={`shrink-0 rounded border px-1.5 py-0.5 font-mono text-[10px] ${on ? 'border-ok/40 bg-ok/10 text-ok' : 'border-line text-dim'}`}>
                    {on ? 'ON' : 'OFF'}
                  </span>
                </button>
              );
            })}
          </div>
        </div>
      )}

      {/* Bottom Split Strip matching Stitch mockup */}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <div className="card-flat p-3.5">
          <div className="mb-2 flex items-center justify-between font-mono text-[10px] uppercase text-dim">
            <span>802.1Q VLAN Interfaces</span>
            <span>{vlans.filter((v) => v.enabled).length} active</span>
          </div>
          <div className="divide-y divide-linesub font-mono text-xs">
            {vlans.map((v) => (
              <div key={v.id} className="flex items-center justify-between py-1.5">
                <span className="flex items-center gap-2 text-ink">
                  <span className={`size-1.5 rounded-full ${v.enabled ? 'bg-ok' : 'bg-dim'}`} />
                  VLAN {v.id} {v.name} <span className="text-muted">{v.cidr}</span>
                </span>
                <span className="text-[11px] text-dim">{v.isolated ? 'Isolated' : 'Core'}</span>
              </div>
            ))}
          </div>
        </div>

        <div className="card-flat p-3.5">
          <div className="mb-2 flex items-center justify-between font-mono text-[10px] uppercase text-dim">
            <span>Security Engines</span>
            <span className="text-ok">Docker Chain Isolated</span>
          </div>
          <div className="grid grid-cols-2 gap-2 text-xs">
            {[
              ['SYN Flood Guard', config.syn_flood_guard, 'syn_flood_guard'],
              ['ICMP Rate Limit', config.icmp_rate_limit, 'icmp_rate_limit'],
              ['Bogon Filter', config.bogon_filter, 'bogon_filter'],
              ['DNS Ad-Block', config.dns_adblock, 'dns_adblock'],
            ].map(([lbl, on, key]) => (
              <button
                key={key as string}
                type="button"
                onClick={() => onConfigToggle({ [key as string]: !on })}
                className="flex items-center justify-between rounded-[4px] border border-line bg-canvas px-2.5 py-2"
              >
                <span className="text-ink">{lbl}</span>
                <span className={`font-mono text-[10px] ${on ? 'text-ok' : 'text-dim'}`}>{on ? 'ON' : 'OFF'}</span>
              </button>
            ))}
          </div>
        </div>
      </div>

      <div className="flex items-center justify-between border-t border-line pt-2 font-mono text-[11px] text-dim">
        <span>nftables atomic ruleset (table inet portix_netos) · Revision #{revision} · Auto-revert safety armed</span>
        <button type="button" onClick={() => { void load(); onRefresh(); }} className="flex items-center gap-1 hover:text-ink">
          <RotateCcw className="size-3" /> Reload
        </button>
      </div>

      <Modal open={diffLines !== null} title="Pending Policy Diff" onClose={() => setDiffLines(null)}>
        <div className="space-y-1 rounded bg-canvas p-3 font-mono text-xs border border-line">
          {(diffLines || []).map((l, i) => (
            <div key={i} className={l.startsWith('~') ? 'text-warn' : 'text-ok'}>{l}</div>
          ))}
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setDiffLines(null)} className="btn-ghost h-8 px-3 text-xs">Close</button>
          <button type="button" onClick={commit} className="btn-cobalt h-8 px-3 text-xs">Commit Atomically</button>
        </div>
      </Modal>

      <Modal open={addOpen} title="Add Firewall ACL Rule" onClose={() => setAddOpen(false)}>
        <div className="grid grid-cols-2 gap-3 text-xs">
          <label className="text-muted">Rule #
            <input data-osk="num" type="number" value={newRule.num} onChange={(e) => setNewRule({ ...newRule, num: Number(e.target.value) })} className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">Action
            <select value={newRule.action} onChange={(e) => setNewRule({ ...newRule, action: e.target.value as ACLRule['action'] })} className="field-input mt-1 h-8 w-full px-2">
              <option value="ALLOW">ALLOW</option>
              <option value="DROP">DROP</option>
              <option value="LIMIT">LIMIT</option>
            </select>
          </label>
          <label className="text-muted">Protocol
            <select value={newRule.proto} onChange={(e) => setNewRule({ ...newRule, proto: e.target.value })} className="field-input mt-1 h-8 w-full px-2">
              <option value="any">ANY</option>
              <option value="tcp">TCP</option>
              <option value="udp">UDP</option>
              <option value="icmp">ICMP</option>
            </select>
          </label>
          <label className="text-muted">Dest Ports
            <input data-osk="num" value={newRule.dst_port} onChange={(e) => setNewRule({ ...newRule, dst_port: e.target.value })} placeholder="e.g. 22,8443" className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">Source
            <input value={newRule.src} onChange={(e) => setNewRule({ ...newRule, src: e.target.value })} placeholder="vlan:20 or IP/CIDR" className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">Destination
            <input value={newRule.dst} onChange={(e) => setNewRule({ ...newRule, dst: e.target.value })} placeholder="vlan:1 or self" className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="col-span-2 text-muted">Comment
            <input value={newRule.comment} onChange={(e) => setNewRule({ ...newRule, comment: e.target.value })} placeholder="Describe purpose" className="field-input mt-1 h-8 w-full px-2" />
          </label>
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setAddOpen(false)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" onClick={addRule} className="btn-cobalt h-8 px-3 text-xs">Save Rule</button>
        </div>
      </Modal>

      <Modal open={vlanOpen} title="Add 802.1Q VLAN" onClose={() => setVlanOpen(false)}>
        <div className="grid grid-cols-2 gap-3 text-xs">
          <label className="text-muted">VLAN ID (2–4094)
            <input data-osk="num" type="number" min={2} max={4094} value={newVlan.id} onChange={(e) => setNewVlan({ ...newVlan, id: Number(e.target.value) })} className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">Name
            <input value={newVlan.name} onChange={(e) => setNewVlan({ ...newVlan, name: e.target.value })} placeholder="IoT / Guest" className="field-input mt-1 h-8 w-full px-2" />
          </label>
          <label className="text-muted">Parent NIC
            <input value={newVlan.parent} onChange={(e) => setNewVlan({ ...newVlan, parent: e.target.value })} className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">Gateway CIDR
            <input value={newVlan.cidr} onChange={(e) => setNewVlan({ ...newVlan, cidr: e.target.value })} placeholder="192.168.20.1/24" className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">DHCP Start
            <input value={newVlan.dhcp_start} onChange={(e) => setNewVlan({ ...newVlan, dhcp_start: e.target.value })} className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">DHCP End
            <input value={newVlan.dhcp_end} onChange={(e) => setNewVlan({ ...newVlan, dhcp_end: e.target.value })} className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="col-span-2 flex items-center gap-2 text-muted">
            <input type="checkbox" checked={Boolean(newVlan.isolated)} onChange={(e) => setNewVlan({ ...newVlan, isolated: e.target.checked })} />
            Isolate from Core LAN
          </label>
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setVlanOpen(false)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" onClick={addVLAN} className="btn-cobalt h-8 px-3 text-xs">Save VLAN</button>
        </div>
      </Modal>

      <Modal open={natOpen} title="Add NAT Port Forward" onClose={() => setNatOpen(false)}>
        <div className="grid grid-cols-2 gap-3 text-xs">
          <label className="col-span-2 text-muted">Label
            <input value={newNat.name} onChange={(e) => setNewNat({ ...newNat, name: e.target.value })} placeholder="e.g. Game Server" className="field-input mt-1 h-8 w-full px-2" />
          </label>
          <label className="text-muted">Protocol
            <select value={newNat.proto} onChange={(e) => setNewNat({ ...newNat, proto: e.target.value })} className="field-input mt-1 h-8 w-full px-2">
              <option value="tcp">TCP</option>
              <option value="udp">UDP</option>
              <option value="both">TCP + UDP</option>
            </select>
          </label>
          <label className="text-muted">External Port
            <input data-osk="num" type="number" min={1} max={65535} value={newNat.ext_port} onChange={(e) => setNewNat({ ...newNat, ext_port: Number(e.target.value) })} className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">Internal IP
            <input value={newNat.int_ip} onChange={(e) => setNewNat({ ...newNat, int_ip: e.target.value })} placeholder="192.168.1.50" className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
          <label className="text-muted">Internal Port
            <input data-osk="num" type="number" min={1} max={65535} value={newNat.int_port} onChange={(e) => setNewNat({ ...newNat, int_port: Number(e.target.value) })} className="field-input mt-1 h-8 w-full px-2 font-mono" />
          </label>
        </div>
        <div className="mt-4 flex justify-end gap-2">
          <button type="button" onClick={() => setNatOpen(false)} className="btn-ghost h-8 px-3 text-xs">Cancel</button>
          <button type="button" onClick={addNAT} className="btn-cobalt h-8 px-3 text-xs">Save Forward</button>
        </div>
      </Modal>
    </div>
  );
}
