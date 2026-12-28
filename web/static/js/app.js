// Portix — Core App Logic, Mobile Shell & Theme Engine

// HTML-escape helper shared across all templates (XSS-safe text & attribute interpolation)
function escHtml(s) {
    return String(s ?? '').replace(/[&<>"']/g, ch => ({
        '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[ch]));
}

// ============================================================================
// Theme Engine: Dark (Obsidian) / Light (Porcelain) / System + 5 Accents
// ============================================================================
const PORTIX_ACCENTS = [
    { id: 'gold',    label: 'Gold',    swatch: 'linear-gradient(135deg,#e8b84b,#b47808)' },
    { id: 'cyan',    label: 'Cyan',    swatch: 'linear-gradient(135deg,#38bdf8,#0284c7)' },
    { id: 'emerald', label: 'Emerald', swatch: 'linear-gradient(135deg,#34d399,#059669)' },
    { id: 'indigo',  label: 'Indigo',  swatch: 'linear-gradient(135deg,#818cf8,#4f46e5)' },
    { id: 'coral',   label: 'Coral',   swatch: 'linear-gradient(135deg,#fb7185,#e11d48)' },
];

const portixTheme = (() => {
    const sysMq = window.matchMedia ? window.matchMedia('(prefers-color-scheme: light)') : null;

    function resolveTheme(mode) {
        if (mode === 'system') return sysMq && sysMq.matches ? 'light' : 'dark';
        return mode === 'light' ? 'light' : 'dark';
    }

    function getMode() {
        try { return localStorage.getItem('portix-theme') || 'dark'; } catch (e) { return 'dark'; }
    }

    function getAccent() {
        try { return localStorage.getItem('portix-accent') || 'gold'; } catch (e) { return 'gold'; }
    }

    function syncMetaAndControls(mode, resolved, accent) {
        const meta = document.querySelector('meta[name="theme-color"]');
        if (meta) meta.content = resolved === 'light' ? '#f3f5f9' : '#06090f';

        // Update quick sun/moon toggle buttons
        document.querySelectorAll('[data-theme-quick]').forEach(btn => {
            btn.setAttribute('aria-label', resolved === 'light' ? 'Switch to dark mode' : 'Switch to light mode');
            btn.setAttribute('title', resolved === 'light' ? 'Dark mode' : 'Light mode');
            btn.innerHTML = resolved === 'light'
                ? '<i data-lucide="moon" style="width:16px;height:16px;" aria-hidden="true"></i>'
                : '<i data-lucide="sun" style="width:16px;height:16px;" aria-hidden="true"></i>';
        });

        // Update mode pills (dark / light / system)
        document.querySelectorAll('[data-set-theme]').forEach(el => {
            const on = el.dataset.setTheme === mode;
            el.classList.toggle('active', on);
            el.setAttribute('aria-pressed', on ? 'true' : 'false');
        });

        // Update accent swatches
        document.querySelectorAll('[data-set-accent]').forEach(el => {
            const on = el.dataset.setAccent === accent;
            el.classList.toggle('active', on);
            el.setAttribute('aria-pressed', on ? 'true' : 'false');
        });

        // Keep Settings label badge synced if present
        const badge = document.getElementById('appearanceBadge');
        if (badge) badge.textContent = mode + ' · ' + accent;

        if (window.lucide) {
            lucide.createIcons({ nodes: Array.from(document.querySelectorAll('[data-theme-quick]')) });
        }

        // Notify listeners (e.g. xterm cursor color)
        window.dispatchEvent(new CustomEvent('portix:themechange', {
            detail: { mode, resolved, accent }
        }));
    }

    function apply(mode, accent) {
        const m = ['dark', 'light', 'system'].includes(mode) ? mode : 'dark';
        const a = PORTIX_ACCENTS.some(x => x.id === accent) ? accent : 'gold';
        const resolved = resolveTheme(m);
        document.documentElement.dataset.theme = resolved;
        document.documentElement.dataset.themeMode = m;
        document.documentElement.dataset.accent = a;
        syncMetaAndControls(m, resolved, a);
    }

    function setMode(mode) {
        try { localStorage.setItem('portix-theme', mode); } catch (e) {}
        apply(mode, getAccent());
    }

    function setAccent(accent) {
        try { localStorage.setItem('portix-accent', accent); } catch (e) {}
        apply(getMode(), accent);
    }

    function toggleMode() {
        const cur = resolveTheme(getMode());
        setMode(cur === 'light' ? 'dark' : 'light');
    }

    if (sysMq && sysMq.addEventListener) {
        sysMq.addEventListener('change', () => {
            if (getMode() === 'system') apply('system', getAccent());
        });
    }

    return { getMode, getAccent, resolveTheme, setMode, setAccent, toggleMode, sync: () => apply(getMode(), getAccent()) };
})();

// Toast notifications (XSS-safe text rendering)
function showToast(message, type = 'success') {
    const container = document.getElementById('toastContainer');
    if (!container) return;

    const toast = document.createElement('div');
    toast.className = 'toast ' + type;
    toast.setAttribute('role', type === 'error' ? 'alert' : 'status');

    const dot = document.createElement('span');
    dot.className = 'toast-dot';
    dot.setAttribute('aria-hidden', 'true');

    const text = document.createElement('span');
    text.textContent = String(message ?? '');

    toast.appendChild(dot);
    toast.appendChild(text);
    container.appendChild(toast);

    setTimeout(() => toast.remove(), 4500);
}

// Modal controls
function openModal(id) {
    const el = document.getElementById(id);
    if (!el) return;
    el.classList.add('active');
    if (window.lucide) lucide.createIcons({ nodes: [el] });
}

function closeModal(id) {
    const el = document.getElementById(id);
    if (el) el.classList.remove('active');
}

// Mobile More Drawer Sheet
function toggleMoreSheet(force) {
    const sheet = document.getElementById('mobileMoreSheet');
    const backdrop = document.getElementById('mobileMoreBackdrop');
    const btn = document.getElementById('bottomNavMore');
    if (!sheet) return;
    const open = typeof force === 'boolean' ? force : !sheet.classList.contains('open');
    sheet.classList.toggle('open', open);
    if (backdrop) backdrop.classList.toggle('open', open);
    if (btn) btn.setAttribute('aria-expanded', open ? 'true' : 'false');
    document.body.classList.toggle('sheet-open', open);
}

// Legacy alias kept safe
function toggleSidebar(force) {
    const sidebar = document.getElementById('sidebar');
    const backdrop = document.getElementById('sidebarBackdrop');
    if (!sidebar) { toggleMoreSheet(force); return; }
    const open = typeof force === 'boolean' ? force : !sidebar.classList.contains('open');
    sidebar.classList.toggle('open', open);
    if (backdrop) backdrop.classList.toggle('open', open);
}

// Close modals / mobile sheet on Escape
document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
        document.querySelectorAll('.modal-overlay.active').forEach(m => m.classList.remove('active'));
        toggleMoreSheet(false);
    }
});

// Close modals on overlay click
document.addEventListener('click', (e) => {
    if (e.target.classList.contains('modal-overlay')) {
        e.target.classList.remove('active');
    }
});

// Logout
async function logout() {
    await API.post('/auth/logout', {});
    window.location.href = '/login';
}

// Format bytes to human readable
function formatBytes(bytes) {
    if (!bytes || bytes === 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

// Copy helper
function copyToClipboard(text, msg) {
    if (!navigator.clipboard) { showToast('Clipboard unavailable', 'error'); return; }
    navigator.clipboard.writeText(text || '').then(() => showToast(msg || 'Copied to clipboard', 'success'));
}

// Auto-sync mobile topbar title with page <h1> and hydrate theme UI
document.addEventListener('DOMContentLoaded', () => {
    const titleEl = document.getElementById('mobileTopbarTitle');
    const h1 = document.querySelector('.page-header h1');
    if (titleEl && h1 && h1.textContent.trim()) {
        titleEl.textContent = h1.textContent.trim();
    }
    portixTheme.sync();
});
