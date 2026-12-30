// Portix — Dashboard Logic (Android-Native Telemetry)

let prevNetSample = null;

function escDash(s) {
    return String(s ?? '').replace(/[&<>"']/g, ch => ({
        '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[ch]));
}

async function loadDashboard() {
    const data = await API.get('/dashboard/stats');
    if (!data.success) return;

    const s = data.data;

    // CPU (honest label: cpufreq scaling % on Android since SELinux blocks /proc/stat)
    const cpuPct = (s.cpu && typeof s.cpu.usage_total === 'number' ? s.cpu.usage_total : 0);
    document.getElementById('cpuValue').textContent = cpuPct.toFixed(1) + '%';
    document.getElementById('cpuBar').style.width = Math.min(100, cpuPct) + '%';
    const cpuLbl = document.getElementById('cpuLabel');
    const cpuSub = document.getElementById('cpuSub');
    if (s.cpu && s.cpu.usage_source === 'cpufreq') {
        if (cpuLbl) cpuLbl.textContent = 'CPU Clock';
        if (cpuSub) cpuSub.textContent = 'Avg clock / max freq (SELinux safe)';
    } else if (s.cpu && s.cpu.usage_source === 'proc') {
        if (cpuLbl) cpuLbl.textContent = 'CPU Usage';
        if (cpuSub) cpuSub.textContent = 'Live /proc/stat utilization';
    }

    // RAM
    const ramPct = (s.memory && typeof s.memory.used_percent === 'number' ? s.memory.used_percent : 0);
    document.getElementById('ramValue').textContent = ramPct.toFixed(1) + '%';
    document.getElementById('ramBar').style.width = Math.min(100, ramPct) + '%';
    const ramSub = document.getElementById('ramSub');
    if (ramSub && s.memory && s.memory.total > 0) {
        ramSub.textContent = formatBytes(s.memory.used) + ' of ' + formatBytes(s.memory.total);
    }

    // Storage
    if (s.disk && s.disk.length > 0) {
        const rootDisk = s.disk.find(d => d.mountpoint === '/') || s.disk[0];
        const diskPct = rootDisk.used_percent || 0;
        document.getElementById('diskValue').textContent = diskPct.toFixed(1) + '%';
        document.getElementById('diskBar').style.width = Math.min(100, diskPct) + '%';
        const diskSub = document.getElementById('diskSub');
        if (diskSub) {
            diskSub.textContent = formatBytes(rootDisk.free) + ' free of ' + formatBytes(rootDisk.total);
        }
    }

    // Network I/O + live throughput delta
    const tx = (s.network && s.network.bytes_sent) || 0;
    const rx = (s.network && s.network.bytes_recv) || 0;
    document.getElementById('networkValue').textContent = '↑ ' + formatBytes(tx) + '  ↓ ' + formatBytes(rx);
    const now = Date.now();
    const netSub = document.getElementById('netSub');
    const netBar = document.getElementById('networkBar');
    if (prevNetSample && now > prevNetSample.at) {
        const dt = (now - prevNetSample.at) / 1000;
        const txRate = Math.max(0, (tx - prevNetSample.tx) / dt);
        const rxRate = Math.max(0, (rx - prevNetSample.rx) / dt);
        const totalRate = txRate + rxRate;
        if (netSub) netSub.textContent = '↑ ' + formatBytes(txRate) + '/s  ↓ ' + formatBytes(rxRate) + '/s';
        // Log-ish bar capped at 10 MB/s so idle isn't stuck at 55%
        const pct = totalRate <= 0 ? 4 : Math.min(100, Math.max(8, (totalRate / (2 * 1024 * 1024)) * 100));
        if (netBar) netBar.style.width = pct.toFixed(1) + '%';
    } else if (netSub) {
        netSub.textContent = (tx > 0 || rx > 0) ? 'Since boot (TrafficStats)' : 'No network counters';
        if (netBar) netBar.style.width = (tx > 0 || rx > 0) ? '15%' : '0%';
    }
    prevNetSample = { tx, rx, at: now };

    // Header live chip
    const chip = document.getElementById('hostLiveChip');
    if (chip) {
        const parts = [];
        if (s.hostname) parts.push(s.hostname);
        if (s.battery_temp_c > 0) parts.push(s.battery_temp_c.toFixed(1) + '°C');
        if (s.battery_level > 0) parts.push(s.battery_level + '%');
        if (s.uptime) parts.push('Up ' + s.uptime);
        chip.textContent = parts.join(' • ') || 'Live';
    }

    // System info
    document.getElementById('sysHostname').textContent = s.hostname || '--';
    document.getElementById('sysPlatform').textContent = s.os_pretty_name || s.platform || s.os || '--';
    document.getElementById('sysKernel').textContent = s.kernel || '--';
    document.getElementById('sysUptime').textContent = s.uptime || '--';
    document.getElementById('sysCPU').textContent = (s.cpu && s.cpu.model) ? s.cpu.model : ('-- (' + ((s.cpu && s.cpu.threads) || 0) + ' cores)');

    const batRow = document.getElementById('sysBatteryRow');
    if (batRow && (s.battery_level > 0 || s.battery_temp_c > 0)) {
        batRow.style.display = '';
        const chg = s.charging ? ('Charging (' + (s.plugged_type || 'Power') + ')') : 'Discharging';
        document.getElementById('sysBattery').textContent =
            s.battery_level + '% • ' + s.battery_temp_c.toFixed(1) + '°C • ' + chg;
    }

    const loadText = s.load_average.load1.toFixed(2) + ' / ' + s.load_average.load5.toFixed(2) + ' / ' + s.load_average.load15.toFixed(2);
    document.getElementById('sysLoad').textContent = s.load_note ? (loadText + ' (' + s.load_note + ')') : loadText;
    document.getElementById('sysRAM').textContent = formatBytes(s.memory.used) + ' / ' + formatBytes(s.memory.total);
    document.getElementById('sysSwap').textContent = formatBytes(s.memory.swap_used) + ' / ' + formatBytes(s.memory.swap_total);
}

async function loadServices() {
    const data = await API.get('/dashboard/services');
    const grid = document.getElementById('servicesGrid');

    if (!data.success || !data.data || data.data.length === 0) {
        grid.innerHTML = '<div class="empty-state" style="grid-column:1/-1;"><p>No services detected</p></div>';
        return;
    }

    grid.innerHTML = data.data.map(svc => `
        <div class="service-item">
            <div class="service-dot ${svc.running ? 'running' : 'stopped'}"></div>
            <span class="service-name">${escDash(svc.name)}</span>
            <span class="service-status">${escDash(svc.status)}</span>
        </div>
    `).join('');
}

async function loadTunnelStatus() {
    const data = await API.get('/tunnels/status');
    if (!data.success) return;

    const s = data.data;
    const updateBadge = (id, running) => {
        const el = document.getElementById(id);
        if (!el) return;
        el.className = 'badge ' + (running ? 'badge-success' : 'badge-danger');
        el.textContent = running ? 'Connected' : 'Disconnected';
    };

    updateBadge('panelTunnelBadge', s.panel_tunnel.running);
    updateBadge('appsTunnelBadge', s.apps_tunnel.running);
}

// Initialize dashboard
loadDashboard();
loadServices();
loadTunnelStatus();

// Auto-refresh
setInterval(loadDashboard, 5000);
setInterval(loadServices, 15000);
setInterval(loadTunnelStatus, 10000);
