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
  const [addOpen, setAddOpen] = useState(false);
  const [newRule, setNewRule] = useState<Partial<ACLRule>>({ num: 200, chain: 'FWD', action: 'DROP', proto: 'tcp', src: 'vlan:20', dst: 'vlan:1', dst_port: '', enabled: true, comment: '' });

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
    await api.put(`/api/acl/${r.id}`, { ...r, enabled: !r.enabled });
    await load();
    onRefresh();
  };

  const addRule = async () => {
    await api.post('/api/acl', newRule);
    setAddOpen(false);
    await load();
    onRefresh();
  };

  const viewDiff = async () => {
    const d = await api.get<{ diff: string[] }>('/api/netctl/diff');
    setDiffLines(d.diff);
  };

  const commit = async () => {
    await api.post('/api/netctl/commit');
    setDiffLines(null);
    await load();
    onRefresh();
  };

  const visibleRules = rules.filter((r) => (sub === 'INPUT' ? r.chain === 'INPUT' : r.chain === 'FWD'));

  return (
    <div className="space-y-3">
      {/* Sub-navigation bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-2">
        <div className="flex flex-wrap gap-1">
          {[
            ['INPUT', 'Inbound (PORTIX_INPUT)'],
            ['FWD', 'Forward ACL (PORTIX_FWD)'],
            ['NAT', 'NAT & Port Forward'],
            ['VLAN', 'VLANs (802.1Q)'],
            ['DOS', 'DoS Protection'],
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
          ))}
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
        </div>
      </div>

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
                          onClick={async () => { await api.del(`/api/acl/${r.id}`); await load(); onRefresh(); }}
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
                    onClick={async () => { await api.post('/api/vlans', { ...v, enabled: !v.enabled }); await load(); onRefresh(); }}
                    className={`rounded border px-2 py-0.5 font-mono text-[10px] ${v.enabled ? 'border-ok/40 text-ok' : 'border-line text-dim'}`}
                  >
                    {v.enabled ? 'ENABLED' : 'OFF'}
                  </button>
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
                  onClick={async () => { await api.del(`/api/nat/${pf.id}`); await load(); }}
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
        <button type="button" onClick={() => onRefresh()} className="flex items-center gap-1 hover:text-ink">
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
    </div>
  );
}
