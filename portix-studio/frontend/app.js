/* Portix Studio — Live Wails v2 Frontend (zero external CDN deps) */
const api = () => window.go && window.go.main && window.go.main.App;

const state = {
  devices: [],
  activeDeviceId: 'on5xelte',
  devCat: 'all',
  mobileInfo: null,
  dlStatus: null,
  wizIdx: 0,
  localZip: '',
  usbMode: 'installer',
  usbSource: 'release',
  pcReleases: [],
  selectedPCRelTag: '',
  disks: [],
  selectedDisk: null,
  inspection: null,
  settings: null,
  releases: [],
  logs: []
};

function toast(msg) {
  const el = document.getElementById('toast');
  el.textContent = msg;
  el.classList.remove('hidden');
  clearTimeout(toast._t);
  toast._t = setTimeout(() => el.classList.add('hidden'), 2800);
}

function appendLog(line) {
  state.logs.push(line);
  if (state.logs.length > 500) state.logs.shift();
  const el = document.getElementById('global-log');
  el.textContent = state.logs.join('\n');
  el.scrollTop = el.scrollHeight;
  document.getElementById('log-count').textContent = `(${state.logs.length})`;
}

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

function fmtBytes(b) {
  if (!b || b <= 0) return '0 B';
  if (b >= 1 << 30) return (b / (1 << 30)).toFixed(2) + ' GB';
  if (b >= 1 << 20) return (b / (1 << 20)).toFixed(1) + ' MB';
  if (b >= 1 << 10) return (b / (1 << 10)).toFixed(1) + ' KB';
  return b + ' B';
}

function setProgress(prefix, pct, stage) {
  const p = Math.max(0, Math.min(100, pct || 0));
  document.getElementById(prefix + '-pct').textContent = `${p}%`;
  document.getElementById(prefix + '-stage').textContent = stage || '';
  const bar = document.getElementById(prefix + '-bar');
  bar.style.transform = `scaleX(${p / 100})`;
  bar.classList.toggle('done', p >= 100);
}

// Navigation + keyboard shortcuts 1-6
const tabOrder = ['mobile', 'usb', 'devices', 'releases', 'backups', 'settings'];
function switchTab(id) {
  document.querySelectorAll('.tab-panel').forEach(p => {
    const show = p.id === 'tab-' + id;
    p.classList.toggle('hidden', !show);
    if (show) { p.classList.remove('enter'); void p.offsetWidth; p.classList.add('enter'); }
  });
  document.querySelectorAll('[role="tab"]').forEach(b => b.setAttribute('aria-selected', b.dataset.tab === id ? 'true' : 'false'));
  if (id === 'usb') {
    if (state.disks.length === 0) refreshDisks();
    if (state.pcReleases.length === 0) refreshPCReleases();
  }
  if (id === 'releases' && state.releases.length === 0) refreshReleases();
  if (id === 'backups') refreshBackups();
}
document.querySelectorAll('[role="tab"]').forEach(b => b.addEventListener('click', () => switchTab(b.dataset.tab)));
document.addEventListener('keydown', e => {
  if (['INPUT', 'TEXTAREA', 'SELECT'].includes(document.activeElement.tagName)) return;
  const idx = Number(e.key) - 1;
  if (idx >= 0 && idx < tabOrder.length) switchTab(tabOrder[idx]);
});
document.getElementById('header-mob-pill').addEventListener('click', () => switchTab('mobile'));
document.getElementById('btn-toggle-log').addEventListener('click', () => document.getElementById('log-drawer').classList.toggle('hidden'));
document.getElementById('btn-log-clear').addEventListener('click', () => { state.logs = []; appendLog('Log cleared.'); });
document.querySelectorAll('[data-open-url]').forEach(b => b.addEventListener('click', () => api() && api().OpenPath(b.dataset.openUrl)));

// Phone SVG for Download Mode & Recovery Intercept
function phoneSVG(mode) {
  const up = mode === 'up' ? 'var(--primary)' : 'var(--border)';
  const dn = mode === 'down' ? 'var(--primary)' : 'var(--border)';
  return `<svg width="86" height="142" viewBox="0 0 96 160" fill="none" style="flex-shrink:0" aria-hidden="true">
    <rect x="14" y="6" width="68" height="148" rx="12" fill="var(--content)" stroke="var(--border)" stroke-width="2"/>
    <rect x="20" y="22" width="56" height="110" rx="3" fill="var(--card)" stroke="var(--card-border)" stroke-width="1"/>
    <rect x="40" y="13" width="16" height="3" rx="1.5" fill="var(--border)"/>
    <rect x="37" y="139" width="22" height="8" rx="4" fill="var(--primary)" fill-opacity="0.2" stroke="var(--primary)" stroke-width="1.5"/>
    <rect x="8" y="34" width="6" height="18" rx="2" fill="${up}"/>
    <rect x="8" y="56" width="6" height="18" rx="2" fill="${dn}"/>
    <rect x="82" y="46" width="6" height="20" rx="2" fill="var(--primary)"/>
    <text x="48" y="76" text-anchor="middle" fill="var(--fg)" font-size="12" font-family="monospace">${mode === 'up' ? 'TWRP' : 'ODIN'}</text>
    <text x="48" y="93" text-anchor="middle" fill="var(--muted)" font-size="11" font-family="sans-serif">${mode === 'up' ? 'Vol+' : 'Vol-'}</text>
  </svg>`;
}

// Mobile Probe
async function refreshMobile() {
  if (!api()) return;
  try {
    const [info, dl] = await Promise.all([
      api().ProbeMobile(state.activeDeviceId),
      api().ProbeDownloadMode(state.activeDeviceId)
    ]);
    state.mobileInfo = info;
    state.dlStatus = dl;
    renderMobileStatus();
    renderWizard();
  } catch (e) {
    appendLog('[mobile] Probe error: ' + e);
  }
}

function renderMobileStatus() {
  const info = state.mobileInfo || {};
  const dl = state.dlStatus || {};
  const pill = document.getElementById('header-mob-pill');
  const pTxt = document.getElementById('header-mob-text');

  let connText = info.state || 'none';
  if (info.state === 'recovery') { connText = 'TWRP Recovery'; pill.className = 'pill pill-success'; pTxt.textContent = `${info.model || 'Phone'} • TWRP`; }
  else if (info.state === 'portixos') { connText = 'PortixOS Live'; pill.className = 'pill pill-primary'; pTxt.textContent = 'PortixOS • 172.16.42.1'; }
  else if (info.state === 'android') { connText = 'Android OS (ADB)'; pill.className = 'pill pill-warning'; pTxt.textContent = `${info.model || 'Phone'} • ADB`; }
  else if (dl.found) { connText = `Download Mode (${dl.driver_kind})`; pill.className = 'pill pill-primary'; pTxt.textContent = `Download Mode • ${dl.driver_kind}`; }
  else { connText = 'Disconnected'; pill.className = 'pill pill-error'; pTxt.textContent = 'No phone detected'; }

  document.getElementById('mob-st-conn').textContent = connText;
  document.getElementById('mob-st-model').textContent = info.found ? `${info.device || info.model || '?'} ${info.supported ? '✓' : '✗'}` : '—';
  document.getElementById('mob-st-batt').textContent = info.battery_pct > 0 ? `${info.battery_pct}%` : '—';
  document.getElementById('mob-st-data').textContent = info.state === 'recovery' ? (info.data_mounted ? `${info.data_free_mb} MB free` : (info.data_encrypted ? 'Encrypted' : 'Unmounted')) : '—';
  document.getElementById('fast-note').textContent = info.notes || 'Connect SM-G570F in TWRP recovery mode.';
  document.getElementById('btn-mob-adb-dl').classList.toggle('hidden', !!document.getElementById('tool-adb').dataset.ready);
}

// 6-Step Clean Unrooted Wizard
const wizSteps = [
  {
    label: 'Check', title: 'Step 1 — Verify Stock SM-G570F (Zero Root Needed)',
    sub: 'Confirms model, battery, and OEM Unlock over ADB before entering Download Mode.',
    body: () => {
      const i = state.mobileInfo || {};
      return `<div style="display:flex;flex-direction:column;gap:12px;">
        <div class="callout ${i.supported ? 'success' : 'warning'}">${esc(i.notes || 'Connect your clean stock SM-G570F via USB with USB Debugging enabled (or skip straight to Step 2 if already in Download Mode).')}</div>
        <div class="flex-row">
          <button id="wiz-dl-adb" class="btn" type="button">Download Google ADB</button>
          <button id="wiz-check-now" class="btn" type="button">Re-check Phone</button>
          ${i.state === 'portixos' ? `<button id="wiz-open-panel" class="btn btn-primary" type="button">Open Rescue Panel</button>` : ''}
        </div>
        <label class="check-row"><input type="checkbox" id="chk-frp-ok" /> I removed my Google account (prevents FRP lockout)</label>
        <label class="check-row"><input type="checkbox" id="chk-oem-ok" /> I enabled Developer Options → OEM Unlock &amp; USB Debugging</label>
      </div>`;
    }
  },
  {
    label: 'Gate', title: 'Step 2 — Enter Download Mode & Lock Check',
    sub: 'Hard-stops before flashing if Samsung RMM/KG State is Prenormal or FRP/OEM is locked.',
    body: () => {
      const dl = state.dlStatus || {};
      return `<div class="combo-row">${phoneSVG('down')}
        <div style="flex:1;display:flex;flex-direction:column;gap:10px;">
          <div>Power off completely, hold <span class="mono">Vol Down + Home + Power</span>, then press <span class="mono">Vol Up</span>.</div>
          <div class="callout ${dl.found ? 'success' : 'primary'}">${dl.found ? `Detected <strong>${esc(dl.friendly_name || dl.instance_id)}</strong> — Driver: <span class="mono">${esc(dl.driver_service || dl.driver_kind)}</span>` : 'Waiting for Samsung Download Mode (VID 04e8 : PID 685d)…'}</div>
          <div class="callout warning">Confirm on the phone screen: <strong>FRP LOCK: OFF</strong>, <strong>OEM LOCK: OFF</strong>, and <strong>no RMM/KG State: Prenormal</strong>. If Prenormal appears, connect Wi-Fi on stock Android and wait up to 168 hours before retrying.</div>
        </div>
      </div>`;
    }
  },
  {
    label: 'Driver', title: 'Step 3 — Download Mode Driver & Read-Only PIT Check',
    sub: 'Tests your USB cable & verifies the RECOVERY partition before writing a single byte.',
    body: () => {
      const dl = state.dlStatus || {};
      return `<div style="display:flex;flex-direction:column;gap:12px;">
        <div class="grid-2">
          <div class="callout ${dl.driver_kind === 'winusb' ? 'success' : ''}" style="display:flex;flex-direction:column;gap:8px;">
            <strong>Option A — Heimdall (MIT Open-Source)</strong>
            <div style="color:var(--muted);">${dl.heimdall_ready ? 'Heimdall ready.' : 'Downloads verified Heimdall 1.4.0 portable suite.'} Requires <strong>WinUSB</strong> driver (use Zadig for <span class="mono">04e8:685d</span>).</div>
            <div class="flex-row">
              <button id="wiz-dl-heimdall" class="btn" type="button">${dl.heimdall_ready ? 'Heimdall Ready ✓' : 'Install Heimdall'}</button>
              <button id="wiz-pit-check" class="btn" type="button">Run Safe PIT Check</button>
            </div>
          </div>
          <div class="callout" style="display:flex;flex-direction:column;gap:8px;">
            <strong>Option B — Bring-Your-Own Odin3</strong>
            <div style="color:var(--muted);">Keeps Samsung's USB driver untouched. Packs verified official TWRP into <span class="mono">twrp.tar</span> (zero leaked binaries bundled).</div>
            <button id="wiz-pack-tar" class="btn" type="button">Download &amp; Pack TWRP .tar</button>
          </div>
        </div>
        <div id="wiz-step3-out" class="callout hidden"></div>
      </div>`;
    }
  },
  {
    label: 'TWRP', title: 'Step 4 — Flash TWRP (--no-reboot) & Intercept Boot',
    sub: 'Stops stock Android from silently overwriting TWRP on the first reboot.',
    body: () => `<div class="combo-row">${phoneSVG('up')}
      <div style="flex:1;display:flex;flex-direction:column;gap:10px;">
        <div class="flex-row">
          <button id="wiz-flash-twrp" class="btn btn-primary" type="button">Flash Official TWRP (--no-reboot)</button>
          <button id="wiz-flash-twrp-local" class="btn" type="button">Local TWRP .img…</button>
          <button id="wiz-check-twrp" class="btn" type="button">Check TWRP Connected</button>
        </div>
        <div class="callout warning">
          <strong>CRITICAL:</strong> Right after flashing finishes, hold <span class="mono">Vol Down + Home + Power</span> until screen goes black, then <strong>immediately</strong> switch to <span class="mono">Vol Up + Home + Power</span> until TWRP opens.
        </div>
        <div style="font-size:11.5px;color:var(--muted);">Using Odin3? Load <span class="mono">on5xelte-twrp.tar</span> in <strong>AP</strong>, <strong>UNCHECK Auto-Reboot</strong>, click Start, then use the button combo above.</div>
      </div>
    </div>`
  },
  {
    label: 'Backup', title: 'Step 5 — Mandatory PC Backup & Oreo /data Check',
    sub: 'Saves EFS (IMEI/radio), BOOT, and RECOVERY to your PC before touching internal storage.',
    body: () => {
      const i = state.mobileInfo || {};
      return `<div style="display:flex;flex-direction:column;gap:12px;">
        <div class="flex-row">
          <button id="wiz-do-backup" class="btn btn-primary" type="button">Backup EFS + BOOT + RECOVERY to PC</button>
          <button id="wiz-recheck-data" class="btn" type="button">Re-check /data Mount</button>
        </div>
        <div class="callout ${i.state === 'recovery' && i.data_mounted ? 'success' : 'warning'}">
          ${i.state !== 'recovery' ? 'Boot into TWRP recovery first (Step 4).' : (i.data_mounted ? `/data mounted cleanly (${i.data_free_mb} MB free) — ready for PortixOS!` : '/data is encrypted or unmounted. AFTER backing up EFS above, tap <strong>Wipe → Format Data → yes</strong> inside TWRP. (No no-verity zip needed since PortixOS replaces BOOT next.)')}
        </div>
      </div>`;
    }
  },
  {
    label: 'Install', title: 'Step 6 — Flash PortixOS & Boot',
    sub: 'Double SHA-256 verifies the ZIP (PC + TWRP), copies stock mx140.bin from /system, and reboots.',
    body: () => `<div style="display:flex;flex-direction:column;gap:12px;">
      <div class="callout success">${state.localZip ? `Ready to flash local ZIP: <span class="mono">${esc(state.localZip)}</span>` : `Ready to install latest verified <strong>PortixOS</strong> onto <span class="mono">SM-G570F</span>. Rescue USB panel will come up at <span class="mono">http://172.16.42.1:8443</span> (default SSH <span class="mono">root / portixos</span>).`}</div>
      <div class="flex-row">
        <button id="wiz-flash-os" class="btn btn-primary" type="button">Install PortixOS Now</button>
        <button id="wiz-pick-local" class="btn" type="button">Pick Local ZIP…</button>
      </div>
    </div>`
  }
];

function renderWizard() {
  document.getElementById('wiz-stepper').innerHTML = wizSteps.map((s, i) => {
    const done = i < state.wizIdx, cur = i === state.wizIdx;
    const line = i < wizSteps.length - 1 ? `<span class="step-line ${done ? 'done' : ''}"></span>` : '';
    return `<li class="step-item"><button type="button" data-step="${i}" class="step-btn ${cur ? 'cur' : ''} ${done ? 'done' : ''}"><span class="step-dot mono">${done ? '✓' : i + 1}</span><span>${s.label}</span></button>${line}</li>`;
  }).join('');
  document.querySelectorAll('.step-btn').forEach(b => b.addEventListener('click', () => { state.wizIdx = Number(b.dataset.step); renderWizard(); }));

  const st = wizSteps[state.wizIdx];
  document.getElementById('wiz-card').innerHTML = `<div class="card-head"><h2>${st.title}</h2><p>${st.sub}</p></div>${st.body()}`;
  document.getElementById('wiz-prev').disabled = state.wizIdx === 0;
  document.getElementById('wiz-next').textContent = state.wizIdx === wizSteps.length - 1 ? 'Done' : 'Continue';

  const errEl = document.getElementById('mob-err-clean');
  const bind = (id, fn) => { const el = document.getElementById(id); if (el) el.addEventListener('click', async () => { errEl.textContent = ''; try { await fn(); } catch (e) { errEl.textContent = String(e); toast(String(e)); } }); };
  bind('wiz-dl-adb', async () => { const p = await api().InstallADB(); toast('ADB installed: ' + p); refreshOverview(); refreshMobile(); });
  bind('wiz-open-panel', async () => { const u = (state.mobileInfo && state.mobileInfo.portix_url) || 'http://172.16.42.1:8443'; await api().OpenPath(u); });
  bind('wiz-check-now', refreshMobile);
  bind('wiz-check-twrp', refreshMobile);
  bind('wiz-recheck-data', refreshMobile);
  bind('wiz-dl-heimdall', async () => { const p = await api().InstallHeimdall(); toast('Heimdall ready'); appendLog('Heimdall installed: ' + p); refreshOverview(); refreshMobile(); });
  bind('wiz-pit-check', async () => {
    const res = await api().CheckPIT(state.activeDeviceId);
    const out = document.getElementById('wiz-step3-out');
    out.classList.remove('hidden');
    out.className = 'callout ' + (res.ok ? 'success' : 'error');
    out.textContent = res.ok ? `PIT OK — partition ${res.partition} verified!` : 'RECOVERY partition missing in PIT output.';
  });
  bind('wiz-pack-tar', async () => {
    const p = await api().ExportTWRPTar(state.activeDeviceId);
    const out = document.getElementById('wiz-step3-out');
    out.classList.remove('hidden');
    out.className = 'callout success';
    out.textContent = 'Odin3 .tar ready at: ' + p;
    toast('Packed Odin3 .tar');
  });
  bind('wiz-flash-twrp', async () => { await api().FlashTWRPHeimdall(state.activeDeviceId, ''); toast('TWRP flashed (--no-reboot)!'); });
  bind('wiz-flash-twrp-local', async () => {
    const p = await api().PickLocalFile('Select TWRP recovery image', '*.img');
    if (p) { await api().FlashTWRPHeimdall(state.activeDeviceId, p); toast('Local TWRP flashed (--no-reboot)!'); }
  });
  bind('wiz-do-backup', async () => { const dir = await api().BackupMobile(state.activeDeviceId); toast('Backup saved!'); appendLog('Saved backup: ' + dir); refreshBackups(); });
  bind('wiz-flash-os', async () => { await api().FlashMobile(state.activeDeviceId, state.localZip, true); toast('PortixOS flashed!'); });
  bind('wiz-pick-local', async () => { const p = await api().PickLocalFile('Select PortixOS TWRP ZIP', '*.zip'); if (p) { state.localZip = p; toast('Selected ' + p); renderWizard(); } });
}

document.getElementById('wiz-prev').addEventListener('click', () => { if (state.wizIdx > 0) { state.wizIdx--; renderWizard(); } });
document.getElementById('wiz-next').addEventListener('click', () => { if (state.wizIdx < wizSteps.length - 1) { state.wizIdx++; renderWizard(); } });
document.getElementById('btn-mob-refresh').addEventListener('click', refreshMobile);
document.getElementById('mob-mode-clean').addEventListener('click', () => {
  document.getElementById('mob-mode-clean').classList.add('active');
  document.getElementById('mob-mode-fast').classList.remove('active');
  document.getElementById('clean-wizard').classList.remove('hidden');
  document.getElementById('fast-panel').classList.add('hidden');
});
document.getElementById('mob-mode-fast').addEventListener('click', () => {
  document.getElementById('mob-mode-fast').classList.add('active');
  document.getElementById('mob-mode-clean').classList.remove('active');
  document.getElementById('fast-panel').classList.remove('hidden');
  document.getElementById('clean-wizard').classList.add('hidden');
});
document.getElementById('btn-mob-adb-dl').addEventListener('click', async () => { await api().InstallADB(); refreshOverview(); refreshMobile(); });
document.getElementById('btn-mob-reboot-twrp').addEventListener('click', async () => { try { await api().RebootToRecovery(state.activeDeviceId); toast('Rebooting to TWRP…'); } catch (e) { toast(String(e)); } });
document.getElementById('btn-mob-pick-zip').addEventListener('click', async () => {
  const p = await api().PickLocalFile('Select PortixOS TWRP ZIP', '*.zip');
  if (p) { state.localZip = p; document.getElementById('fast-zip-label').innerHTML = `Local ZIP: <span class="mono">${esc(p)}</span>`; }
});
document.getElementById('btn-fast-backup').addEventListener('click', async () => {
  try { const dir = await api().BackupMobile(state.activeDeviceId); toast('Saved to ' + dir); refreshBackups(); } catch (e) { toast(String(e)); }
});
document.getElementById('btn-fast-flash').addEventListener('click', async () => {
  try { await api().FlashMobile(state.activeDeviceId, state.localZip, document.getElementById('chk-mob-reboot').checked); toast('PortixOS installed!'); } catch (e) { toast(String(e)); }
});

// USB Burner
function renderPartitionBar() {
  const bar = document.getElementById('usb-part-bar');
  const meta = document.getElementById('usb-layout-meta');
  const scheme = document.getElementById('usb-scheme').value;
  document.getElementById('usb-seed-box').classList.toggle('hidden', state.usbMode !== 'portable');
  if (state.usbMode === 'portable') {
    meta.textContent = scheme === 'gpt' ? 'GPT • UEFI Only' : 'MBR Active 0x80 • Legacy BIOS + UEFI';
    bar.innerHTML = `<div class="part-seg mono" style="width:22%;background:color-mix(in srgb,var(--chart-1) 24%,transparent);border-right:1px solid var(--border)">P1 BOOT 512M</div>
      <div class="part-seg mono" style="width:78%;background:color-mix(in srgb,var(--chart-2) 22%,transparent)">P2 PORTIX_DATA (ext4 • auto-expands)</div>`;
  } else if (state.inspection && state.inspection.is_windows_iso && state.inspection.has_large_wim) {
    meta.textContent = 'NTFS + UEFI:NTFS (planned v1.1)';
    bar.innerHTML = `<div class="part-seg mono" style="width:86%;background:color-mix(in srgb,var(--chart-4) 22%,transparent);border-right:1px solid var(--border)">P1 NTFS — Windows Setup</div>
      <div class="part-seg mono" style="width:14%;background:color-mix(in srgb,var(--chart-1) 24%,transparent)">EFI</div>`;
  } else {
    meta.textContent = scheme === 'gpt' ? 'GPT • UEFI Only' : 'MBR Active 0x80 • LBA 2048';
    bar.innerHTML = `<div class="part-seg mono" style="width:28%;background:color-mix(in srgb,var(--chart-1) 24%,transparent);border-right:1px solid var(--border)">Installer Image</div>
      <div class="part-seg mono" style="width:72%;background:var(--content);color:var(--muted)">Unallocated</div>`;
  }
}

function getActivePCAsset() {
  const rel = state.pcReleases.find(r => r.tag_name === state.selectedPCRelTag) || state.pcReleases[0];
  if (!rel) return null;
  const asset = state.usbMode === 'portable' ? rel.portable_asset : rel.matched_asset;
  if (!asset) return null;
  return {
    rel,
    asset,
    sumsURL: rel.sums_asset ? rel.sums_asset.browser_download_url : ''
  };
}

function updateUSBReleaseCard() {
  const sel = document.getElementById('usb-rel-select');
  const txt = document.getElementById('usb-rel-text');
  const pill = document.getElementById('usb-rel-pill');
  const dlBtn = document.getElementById('btn-usb-rel-dl');
  const isRel = state.usbSource === 'release';
  document.getElementById('usb-src-release').classList.toggle('hidden', !isRel);
  document.getElementById('usb-src-local').classList.toggle('hidden', isRel);
  document.getElementById('usb-src-rel-btn').classList.toggle('active', isRel);
  document.getElementById('usb-src-loc-btn').classList.toggle('active', !isRel);
  if (!isRel) {
    updateUSBButton();
    return;
  }
  const pick = getActivePCAsset();
  if (!pick) {
    const want = state.usbMode === 'portable' ? 'Portable OS (.img.xz)' : 'Installer ISO (.iso)';
    txt.innerHTML = state.pcReleases.length === 0
      ? `No <span class="mono">pc-x86_64</span> release loaded yet. Click <strong>Refresh</strong> or switch to <strong>Local File</strong>.`
      : `Selected release has no <strong>${esc(want)}</strong> asset.`;
    pill.textContent = 'Missing';
    pill.className = 'pill pill-warning mono';
    dlBtn.disabled = true;
    dlBtn.textContent = 'Pre-download';
    updateUSBButton();
    return;
  }
  const { rel, asset } = pick;
  if (sel && sel.value !== rel.tag_name) sel.value = rel.tag_name;
  const kind = state.usbMode === 'portable' ? 'Portable OS' : 'Installer ISO';
  txt.innerHTML = `<strong>${esc(kind)}:</strong> <span class="mono">${esc(asset.name)}</span> • <span class="tabular">${fmtBytes(asset.size)}</span>`;
  if (asset.cached && asset.cached_path) {
    pill.textContent = 'Cached ✓';
    pill.className = 'pill pill-success mono';
    dlBtn.disabled = false;
    dlBtn.textContent = 'Re-inspect';
    if (document.getElementById('usb-img-path').value !== asset.cached_path) {
      document.getElementById('usb-img-path').value = asset.cached_path;
      inspectSelectedImage(asset.cached_path, true);
    }
  } else {
    pill.textContent = 'Remote';
    pill.className = 'pill pill-primary mono';
    dlBtn.disabled = false;
    dlBtn.textContent = 'Pre-download';
  }
  updateUSBButton();
}

async function refreshPCReleases() {
  if (!api()) return;
  const sel = document.getElementById('usb-rel-select');
  const txt = document.getElementById('usb-rel-text');
  try {
    sel.innerHTML = `<option value="">Loading PortixOS PC releases…</option>`;
    const list = (await api().ListProfileReleases('pc-x86_64')) || [];
    state.pcReleases = list;
    if (list.length === 0) {
      sel.innerHTML = `<option value="">No releases found</option>`;
      state.selectedPCRelTag = '';
    } else {
      const def = list.find(r => !String(r.name || '').includes('[Superseded')) || list[0];
      if (!state.selectedPCRelTag || !list.some(r => r.tag_name === state.selectedPCRelTag)) {
        state.selectedPCRelTag = def.tag_name;
      }
      sel.innerHTML = list.map(r => {
        const sup = String(r.name || '').includes('[Superseded');
        const label = r.tag_name + (r.tag_name === def.tag_name ? ' — Latest' : (sup ? ' — Superseded' : ''));
        return `<option value="${esc(r.tag_name)}">${esc(label)}</option>`;
      }).join('');
      sel.value = state.selectedPCRelTag;
    }
    updateUSBReleaseCard();
  } catch (e) {
    sel.innerHTML = `<option value="">Failed to load releases</option>`;
    txt.innerHTML = `<span style="color:var(--error);">${esc(e)}</span>`;
    updateUSBButton();
  }
}

function updateUSBButton() {
  const btn = document.getElementById('btn-usb-burn');
  if (!state.selectedDisk) { btn.disabled = true; btn.textContent = 'No Safe USB Drive Selected'; return; }
  if (state.usbSource === 'release') {
    const pick = getActivePCAsset();
    if (!pick) { btn.disabled = true; btn.textContent = 'Select a PC Release First'; return; }
    btn.disabled = false;
    btn.textContent = pick.asset.cached
      ? `Write to Disk ${state.selectedDisk.number} (${state.selectedDisk.friendly_name})`
      : `Download & Write to Disk ${state.selectedDisk.number}`;
    return;
  }
  const path = document.getElementById('usb-img-path').value.trim();
  if (!path) { btn.disabled = true; btn.textContent = 'Choose an Image File First'; return; }
  btn.disabled = false;
  btn.textContent = `Write to Disk ${state.selectedDisk.number} (${state.selectedDisk.friendly_name})`;
}

async function refreshDisks() {
  if (!api()) return;
  try {
    state.disks = (await api().ListUSBDisks()) || [];
    const allowed = state.disks.filter(d => d.allowed);
    const blocked = state.disks.filter(d => !d.allowed);
    if (!state.selectedDisk || !allowed.find(d => d.number === state.selectedDisk.number)) {
      state.selectedDisk = allowed[0] || null;
    }
    document.getElementById('usb-allowed-list').innerHTML = allowed.length === 0
      ? `<div class="callout">No removable USB drive detected. Plug in a pendrive and click <strong>Rescan Drives</strong>.</div>`
      : allowed.map(d => `<button type="button" data-disk="${d.number}" class="drive-btn ${state.selectedDisk && state.selectedDisk.number === d.number ? 'selected' : ''}">
          <div><div style="font-weight:600;">${esc(d.friendly_name)}</div><div class="mono tabular" style="font-size:11.5px;color:var(--muted);">Disk ${d.number} • ${(d.drive_letters || []).join(',') || 'no letter'} • ${fmtBytes(d.size_bytes)}</div></div>
          <span class="pill pill-success">USB</span></button>`).join('');
    document.querySelectorAll('.drive-btn').forEach(b => b.addEventListener('click', () => {
      state.selectedDisk = allowed.find(x => x.number === Number(b.dataset.disk));
      refreshDisks();
    }));
    document.getElementById('usb-blocked-list').innerHTML = blocked.map(d =>
      `<div class="drive-blocked"><span class="mono">Disk ${d.number} • ${esc(d.friendly_name)} (${fmtBytes(d.size_bytes)})</span><span style="color:var(--error);">${esc(d.block_reason)}</span></div>`
    ).join('');
    updateUSBButton();
  } catch (e) {
    document.getElementById('usb-err').textContent = String(e);
  }
}

async function inspectSelectedImage(path, keepMode) {
  if (!path || !api()) return;
  try {
    const ins = await api().InspectImage(path);
    state.inspection = ins;
    const pill = document.getElementById('usb-inspect-pill');
    const txt = document.getElementById('usb-inspect-text');
    const box = document.getElementById('usb-inspect-box');
    txt.innerHTML = `<strong>${esc(ins.boot_summary)}</strong>${ins.notes ? ' — ' + esc(ins.notes) : ''}`;
    if (ins.recommended_mode === 'uefi_ntfs_v11') {
      pill.textContent = 'UEFI:NTFS v1.1'; pill.className = 'pill pill-warning mono'; box.className = 'callout warning flex-between';
    } else if (ins.recommended_mode === 'portable_mbr') {
      pill.textContent = 'Portable MBR'; pill.className = 'pill pill-success mono'; box.className = 'callout success flex-between';
      if (!keepMode) setUSBMode('portable');
    } else {
      pill.textContent = ins.compression !== 'none' ? ins.compression.toUpperCase() + ' DD' : 'DD Raw';
      pill.className = 'pill pill-primary mono'; box.className = 'callout primary flex-between';
    }
    renderPartitionBar();
    updateUSBButton();
  } catch (e) {
    document.getElementById('usb-err').textContent = String(e);
  }
}

function setUSBMode(mode) {
  state.usbMode = mode;
  document.getElementById('usb-mode-inst').classList.toggle('active', mode === 'installer');
  document.getElementById('usb-mode-port').classList.toggle('active', mode === 'portable');
  renderPartitionBar();
  updateUSBReleaseCard();
}
function setUSBSource(src) {
  state.usbSource = src;
  updateUSBReleaseCard();
  if (src === 'release' && state.pcReleases.length === 0) refreshPCReleases();
}
document.getElementById('usb-src-rel-btn').addEventListener('click', () => setUSBSource('release'));
document.getElementById('usb-src-loc-btn').addEventListener('click', () => setUSBSource('local'));
document.getElementById('usb-rel-select').addEventListener('change', e => {
  state.selectedPCRelTag = e.target.value;
  updateUSBReleaseCard();
});
document.getElementById('btn-usb-rel-refresh').addEventListener('click', refreshPCReleases);
document.getElementById('btn-usb-rel-dl').addEventListener('click', async () => {
  const pick = getActivePCAsset();
  if (!pick) return;
  document.getElementById('usb-err').textContent = '';
  const btn = document.getElementById('btn-usb-rel-dl');
  btn.disabled = true;
  try {
    const p = await api().EnsureReleaseAsset('hashir-one/portix-os', pick.rel.tag_name, pick.asset.name, pick.asset.browser_download_url, pick.sumsURL, 'usb:progress');
    pick.asset.cached = true;
    pick.asset.cached_path = p;
    document.getElementById('usb-img-path').value = p;
    await inspectSelectedImage(p, true);
    updateUSBReleaseCard();
    toast('Ready: ' + pick.asset.name);
  } catch (e) {
    document.getElementById('usb-err').textContent = String(e);
    toast('Download failed: ' + e);
  } finally {
    btn.disabled = false;
  }
});
document.getElementById('usb-mode-inst').addEventListener('click', () => setUSBMode('installer'));
document.getElementById('usb-mode-port').addEventListener('click', () => setUSBMode('portable'));
document.getElementById('usb-scheme').addEventListener('change', renderPartitionBar);
document.getElementById('btn-usb-rescan').addEventListener('click', refreshDisks);
document.getElementById('btn-usb-pick').addEventListener('click', async () => {
  const p = await api().PickLocalFile('Select ISO or Disk Image', '*.iso;*.img;*.gz;*.xz');
  if (p) { document.getElementById('usb-img-path').value = p; await inspectSelectedImage(p); }
});
document.getElementById('usb-img-path').addEventListener('change', e => inspectSelectedImage(e.target.value.trim()));

// AlertDialog for USB burn
const dlg = document.getElementById('burn-modal');
const dlgIn = document.getElementById('dlg-input');
const dlgGo = document.getElementById('dlg-confirm');
document.getElementById('btn-usb-burn').addEventListener('click', () => {
  if (!state.selectedDisk) return;
  const pick = state.usbSource === 'release' ? getActivePCAsset() : null;
  const imgNote = pick ? ` — ${pick.asset.name} (${pick.rel.tag_name})` : '';
  document.getElementById('dlg-drive').textContent = `Disk ${state.selectedDisk.number} — ${state.selectedDisk.friendly_name} (${fmtBytes(state.selectedDisk.size_bytes)})${imgNote}`;
  dlgIn.value = ''; dlgGo.disabled = true; dlg.classList.remove('hidden'); dlgIn.focus();
});
document.getElementById('dlg-cancel').addEventListener('click', () => dlg.classList.add('hidden'));
dlgIn.addEventListener('input', () => { dlgGo.disabled = dlgIn.value.trim().toUpperCase() !== 'FLASH'; });
dlgGo.addEventListener('click', async () => {
  dlg.classList.add('hidden');
  document.getElementById('usb-err').textContent = '';
  try {
    let imagePath = document.getElementById('usb-img-path').value.trim();
    if (state.usbSource === 'release') {
      const pick = getActivePCAsset();
      if (!pick) throw new Error('No PortixOS PC release selected');
      imagePath = await api().EnsureReleaseAsset('hashir-one/portix-os', pick.rel.tag_name, pick.asset.name, pick.asset.browser_download_url, pick.sumsURL, 'usb:progress');
      pick.asset.cached = true;
      pick.asset.cached_path = imagePath;
      document.getElementById('usb-img-path').value = imagePath;
      await inspectSelectedImage(imagePath, true);
      updateUSBReleaseCard();
    }
    await api().StartUSBBurn({
      disk_number: state.selectedDisk.number,
      expected_unique_id: state.selectedDisk.unique_id,
      expected_size: state.selectedDisk.size_bytes,
      image_path: imagePath,
      mode: state.usbMode,
      scheme: document.getElementById('usb-scheme').value,
      clear_mbr_gpt: document.getElementById('chk-clear-gpt').checked,
      old_bios_quirk: document.getElementById('chk-old-bios').checked,
      verify_sha256: document.getElementById('chk-verify-usb').checked,
      quick_bad_block: document.getElementById('chk-badblock').checked,
      eject_after: document.getElementById('chk-eject').checked,
      seed_hostname: state.usbMode === 'portable' ? document.getElementById('seed-host').value.trim() : '',
      seed_wifi_ssid: state.usbMode === 'portable' ? document.getElementById('seed-ssid').value.trim() : '',
      seed_wifi_psk: state.usbMode === 'portable' ? document.getElementById('seed-psk').value : ''
    });
    toast('USB write complete!');
  } catch (e) {
    document.getElementById('usb-err').textContent = String(e);
    toast('USB burn failed — check Activity Log');
  }
});

// Devices Registry
function renderDevices() {
  const list = state.devCat === 'all' ? state.devices : state.devices.filter(d => d.category === state.devCat);
  document.getElementById('dev-grid').innerHTML = list.map(d => {
    const pCls = d.status === 'stable' ? 'pill-success' : (d.status === 'coming_soon' ? 'pill-warning' : 'pill-primary');
    return `<div class="card" style="display:flex;flex-direction:column;justify-content:space-between;gap:12px;">
      <div>
        <div class="flex-between"><span class="pill ${pCls}">${esc(d.status)}</span><span class="mono" style="font-size:11px;color:var(--muted);">${esc(d.id)}</span></div>
        <h3 style="margin:10px 0 4px;font-size:14px;">${esc(d.name)}</h3>
        <div style="font-size:11.5px;color:var(--muted);">${esc(d.subtitle || d.folder || d.repo)}</div>
      </div>
      <div class="flex-row">
        <button class="btn open-prof" data-id="${esc(d.id)}" data-meth="${esc(d.flash_method)}" type="button" style="flex:1;">Open</button>
        ${d.custom ? `<button class="btn btn-danger del-prof" data-id="${esc(d.id)}" type="button">Delete</button>` : ''}
      </div>
    </div>`;
  }).join('');
  document.querySelectorAll('.open-prof').forEach(b => b.addEventListener('click', () => {
    if (b.dataset.meth === 'twrp_adb') { state.activeDeviceId = b.dataset.id; switchTab('mobile'); refreshMobile(); }
    else { switchTab('usb'); }
  }));
  document.querySelectorAll('.del-prof').forEach(b => b.addEventListener('click', async () => {
    state.devices = await api().DeleteCustomDevice(b.dataset.id); renderDevices();
  }));
}
document.querySelectorAll('#dev-filter .seg-btn').forEach(b => b.addEventListener('click', () => {
  state.devCat = b.dataset.cat;
  document.querySelectorAll('#dev-filter .seg-btn').forEach(x => x.classList.toggle('active', x.dataset.cat === state.devCat));
  renderDevices();
}));
document.getElementById('btn-dev-sync').addEventListener('click', async () => {
  try { state.devices = await api().SyncCatalog(); renderDevices(); toast('Catalog synced'); } catch (e) { toast('Sync failed: ' + e); }
});
document.getElementById('btn-dev-add-open').addEventListener('click', () => document.getElementById('dev-add-card').classList.toggle('hidden'));
document.getElementById('btn-dev-add-cancel').addEventListener('click', () => document.getElementById('dev-add-card').classList.add('hidden'));
document.getElementById('btn-dev-add-save').addEventListener('click', async () => {
  document.getElementById('dev-add-err').textContent = '';
  try {
    const cat = document.getElementById('new-cat').value;
    state.devices = await api().AddCustomDevice({
      id: document.getElementById('new-id').value.trim(),
      name: document.getElementById('new-name').value.trim(),
      repo: document.getElementById('new-repo').value.trim(),
      category: cat,
      flash_method: cat === 'mobile' ? 'twrp_adb' : 'usb_dual',
      asset_glob: document.getElementById('new-glob').value.trim(),
      matchers: document.getElementById('new-match').value.split(',').map(s => s.trim()).filter(Boolean)
    });
    document.getElementById('dev-add-card').classList.add('hidden');
    renderDevices(); toast('Custom device saved');
  } catch (e) {
    document.getElementById('dev-add-err').textContent = String(e);
  }
});

// Releases
async function refreshReleases() {
  if (!api()) return;
  try {
    state.releases = (await api().ListReleases('hashir-one/portix-os')) || [];
    renderReleases();
  } catch (e) {
    document.getElementById('rel-tbody').innerHTML = `<tr><td colspan="5" style="color:var(--error);">${esc(e)}</td></tr>`;
  }
}
function renderReleases() {
  const q = document.getElementById('rel-search').value.toLowerCase();
  const rows = [];
  for (const r of state.releases) {
    const sumsURL = r.sums_asset ? r.sums_asset.browser_download_url : '';
    for (const a of (r.assets || [])) {
      if (q && !a.name.toLowerCase().includes(q) && !r.tag_name.toLowerCase().includes(q)) continue;
      const low = a.name.toLowerCase();
      const isUSBImg = /\.(iso|img|img\.gz|img\.xz)$/i.test(low);
      const isZip = low.endsWith('-twrp.zip');
      const useBtn = isUSBImg
        ? `<button class="btn-link use-usb-asset" data-tag="${esc(r.tag_name)}" data-name="${esc(a.name)}" data-url="${esc(a.browser_download_url)}" data-sums="${esc(sumsURL)}" type="button" style="margin-right:8px;">Use in Burner</button>`
        : (isZip ? `<button class="btn-link use-mob-asset" data-tag="${esc(r.tag_name)}" data-name="${esc(a.name)}" data-url="${esc(a.browser_download_url)}" data-sums="${esc(sumsURL)}" type="button" style="margin-right:8px;">Use in Mobile</button>` : '');
      rows.push(`<tr>
        <td class="mono">${esc(a.name)}</td>
        <td class="mono" style="color:var(--muted);">${esc(r.tag_name)}</td>
        <td class="right mono tabular">${fmtBytes(a.size)}</td>
        <td><span class="pill ${a.cached ? 'pill-success' : ''}">${a.cached ? 'Cached' : 'Remote'}</span></td>
        <td class="right">${useBtn}<button class="btn-link dl-asset" data-tag="${esc(r.tag_name)}" data-name="${esc(a.name)}" data-url="${esc(a.browser_download_url)}" data-sums="${esc(sumsURL)}" type="button">${a.cached ? 'Re-verify' : 'Download'}</button></td>
      </tr>`);
    }
  }
  document.getElementById('rel-tbody').innerHTML = rows.length ? rows.join('') : `<tr><td colspan="5" style="color:var(--muted);">No matching release assets.</td></tr>`;
  document.querySelectorAll('.dl-asset').forEach(b => b.addEventListener('click', async () => {
    document.getElementById('rel-prog-wrap').classList.remove('hidden');
    try {
      await api().DownloadReleaseAsset('hashir-one/portix-os', b.dataset.tag, b.dataset.name, b.dataset.url, b.dataset.sums);
      toast('Verified ' + b.dataset.name);
      await refreshReleases();
    } catch (e) { toast('Download failed: ' + e); }
    finally { document.getElementById('rel-prog-wrap').classList.add('hidden'); }
  }));
  document.querySelectorAll('.use-usb-asset').forEach(b => b.addEventListener('click', async () => {
    document.getElementById('rel-prog-wrap').classList.remove('hidden');
    try {
      const p = await api().EnsureReleaseAsset('hashir-one/portix-os', b.dataset.tag, b.dataset.name, b.dataset.url, b.dataset.sums, 'release:progress');
      setUSBSource('local');
      document.getElementById('usb-img-path').value = p;
      setUSBMode(b.dataset.name.toLowerCase().includes('portable') ? 'portable' : 'installer');
      await inspectSelectedImage(p, true);
      switchTab('usb');
      toast('Loaded into USB Burner: ' + b.dataset.name);
    } catch (e) { toast('Failed: ' + e); }
    finally { document.getElementById('rel-prog-wrap').classList.add('hidden'); }
  }));
  document.querySelectorAll('.use-mob-asset').forEach(b => b.addEventListener('click', async () => {
    document.getElementById('rel-prog-wrap').classList.remove('hidden');
    try {
      const p = await api().EnsureReleaseAsset('hashir-one/portix-os', b.dataset.tag, b.dataset.name, b.dataset.url, b.dataset.sums, 'release:progress');
      state.localZip = p;
      document.getElementById('fast-zip-label').innerHTML = `Release ZIP: <span class="mono">${esc(b.dataset.name)}</span> (${esc(b.dataset.tag)})`;
      switchTab('mobile');
      renderWizard();
      toast('Loaded into Flash Mobile: ' + b.dataset.name);
    } catch (e) { toast('Failed: ' + e); }
    finally { document.getElementById('rel-prog-wrap').classList.add('hidden'); }
  }));
}
document.getElementById('rel-search').addEventListener('input', renderReleases);
document.getElementById('btn-rel-refresh').addEventListener('click', refreshReleases);

// Backups
async function refreshBackups() {
  if (!api()) return;
  const list = (await api().ListBackups()) || [];
  document.getElementById('bk-tbody').innerHTML = list.length === 0
    ? `<tr><td colspan="5" style="color:var(--muted);">No backups yet. Create one from Flash Mobile → Step 5.</td></tr>`
    : list.map(b => `<tr>
        <td class="mono">${esc(b.name)}</td>
        <td class="mono" style="color:var(--muted);">${esc((b.files || []).join(', '))}</td>
        <td class="right mono tabular">${fmtBytes(b.total_bytes)}</td>
        <td><span class="pill ${b.has_sha256 ? 'pill-success' : ''}">${b.has_sha256 ? 'SHA-256' : 'Raw'}</span></td>
        <td class="right"><button class="btn-link bk-guide" type="button">Restore Guide</button></td>
      </tr>`).join('');
  document.querySelectorAll('.bk-guide').forEach(b => b.addEventListener('click', () => document.getElementById('restore-guide').classList.toggle('hidden')));
}
document.getElementById('btn-bk-refresh').addEventListener('click', refreshBackups);
document.getElementById('btn-bk-open').addEventListener('click', () => state.settings && api().OpenPath(state.settings.backup_dir));

// Settings
document.getElementById('btn-set-save').addEventListener('click', async () => {
  try {
    await api().SaveSettings({
      catalog_url: document.getElementById('set-cat-url').value.trim(),
      verify_sha256: document.getElementById('set-verify').checked,
      auto_check_updates: document.getElementById('set-autocheck').checked
    });
    document.getElementById('set-msg').textContent = 'Saved ✓';
    setTimeout(() => document.getElementById('set-msg').textContent = '', 1800);
  } catch (e) { toast(String(e)); }
});

// Boot
async function refreshOverview() {
  if (!api()) return;
  const ov = await api().GetOverview();
  state.settings = ov.settings;
  document.getElementById('rail-ver').textContent = ov.version;
  document.getElementById('rail-cat').textContent = ov.catalog_src;
  document.getElementById('set-cat-url').value = ov.settings.catalog_url;
  document.getElementById('set-verify').checked = ov.settings.verify_sha256;
  document.getElementById('set-autocheck').checked = ov.settings.auto_check_updates;
  const adbEl = document.getElementById('tool-adb');
  adbEl.textContent = 'ADB: ' + (ov.adb_path || 'not installed');
  adbEl.dataset.ready = ov.adb_path ? '1' : '';
  document.getElementById('tool-heimdall').textContent = 'Heimdall: ' + (ov.heimdall_path || 'not installed');
  document.getElementById('tool-writer').textContent = 'DiskWriter: ' + (ov.diskwriter || 'bundled alongside exe');
  document.getElementById('tool-cache').textContent = 'Cache: ' + ov.settings.cache_dir;
  state.logs = ov.logs || [];
  document.getElementById('global-log').textContent = state.logs.join('\n');
  document.getElementById('log-count').textContent = `(${state.logs.length})`;
}

window.addEventListener('DOMContentLoaded', async () => {
  renderPartitionBar();
  renderWizard();
  if (window.runtime && window.runtime.EventsOn) {
    window.runtime.EventsOn('studio:log', appendLog);
    window.runtime.EventsOn('mobile:progress', p => setProgress('mob-prog', p.pct, p.stage));
    window.runtime.EventsOn('usb:progress', p => setProgress('usb-prog', p.pct, p.stage));
    window.runtime.EventsOn('release:progress', p => setProgress('rel-prog', p.pct, p.stage));
    window.runtime.EventsOn('catalog:updated', async () => {
      if (api()) {
        state.devices = await api().ListDevices();
        renderDevices();
        const ov = await api().GetOverview();
        document.getElementById('rail-cat').textContent = ov.catalog_src;
      }
    });
  }
  if (api()) {
    await refreshOverview();
    state.devices = await api().ListDevices();
    renderDevices();
    refreshMobile();
  }
});
