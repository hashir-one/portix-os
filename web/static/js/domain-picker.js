/* Reusable zone-locked subdomain picker + live availability checker for Portix. */
window.PortixDomainPicker = (() => {
    let zonePromise = null;
    let styleInjected = false;

    function injectStyles() {
        if (styleInjected) return;
        styleInjected = true;
        const style = document.createElement('style');
        style.textContent = `
            .pdp-wrap { display: flex; flex-direction: column; gap: 6px; }
            .pdp-row { display: flex; align-items: stretch; border: 1px solid var(--border-color); border-radius: var(--radius-sm, 8px); background: var(--glass-input); overflow: hidden; transition: border-color 0.15s ease; }
            .pdp-row:focus-within { border-color: var(--accent-primary); box-shadow: 0 0 0 3px var(--accent-focus-ring); }
            .pdp-row.pdp-ok { border-color: var(--accent-green-border); }
            .pdp-row.pdp-err { border-color: var(--accent-red-border); }
            .pdp-row.pdp-warn { border-color: var(--accent-amber-border); }
            .pdp-input { flex: 1; min-width: 0; border: 0 !important; background: transparent !important; color: var(--text-primary); padding: 9px 12px; font-family: var(--font-mono, monospace); font-size: 0.86rem; outline: none; box-shadow: none !important; }
            .pdp-input:disabled { opacity: 0.55; cursor: not-allowed; }
            .pdp-suffix { display: inline-flex; align-items: center; padding: 0 12px; font-family: var(--font-mono, monospace); font-size: 0.84rem; color: var(--text-accent); background: var(--accent-glow); border-left: 1px solid var(--border-color); white-space: nowrap; user-select: none; }
            .pdp-status { font-size: 0.77rem; display: flex; align-items: center; gap: 6px; min-height: 18px; line-height: 1.35; }
            .pdp-status.ok { color: var(--accent-green-text); }
            .pdp-status.err { color: var(--accent-red-text); }
            .pdp-status.warn { color: var(--accent-amber-text); }
            .pdp-status.idle { color: var(--text-muted); }
            .pdp-apex { display: inline-flex; align-items: center; gap: 6px; font-size: 0.77rem; color: var(--text-secondary); cursor: pointer; }
            .pdp-banner { font-size: 0.78rem; padding: 8px 10px; border-radius: 8px; border: 1px solid var(--accent-amber-border); background: var(--accent-amber-glow); color: var(--accent-amber-text); }
            .pdp-banner a { color: var(--text-accent); text-decoration: underline; }
        `;
        document.head.appendChild(style);
    }

    function esc(s) {
        return String(s ?? '').replace(/[&<>"']/g, ch => ({
            '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
        }[ch]));
    }

    function loadZone(force = false) {
        if (force || !zonePromise) {
            zonePromise = API.get('/domains/zone').then(res => {
                if (res && res.success && res.data) return res.data;
                return { configured: false, zone_name: '' };
            }).catch(() => ({ configured: false, zone_name: '' }));
        }
        return zonePromise;
    }

    function invalidateZone() {
        zonePromise = null;
    }

    function extractPrefix(val, zone) {
        let v = String(val || '').trim().toLowerCase().replace(/\.$/, '');
        if (!v || !zone) return v;
        if (v === zone) return '@';
        const suffix = '.' + zone;
        if (v.endsWith(suffix)) return v.slice(0, -suffix.length);
        return v;
    }

    function mount(target, opts = {}) {
        injectStyles();
        const el = typeof target === 'string' ? document.querySelector(target) : target;
        if (!el) return null;

        let zoneName = '';
        let configured = false;
        let excludeDomain = (opts.excludeDomain || '').toLowerCase();
        const optional = !!opts.optional;
        const allowApex = !!opts.allowApex;
        const placeholder = opts.placeholder || 'subdomain';
        let timer = null;
        let reqSeq = 0;
        let currentFQDN = '';
        let valid = optional;
        let lastStatus = optional ? 'empty' : 'idle';
        let ready = false;

        el.innerHTML = '';
        const wrap = document.createElement('div');
        wrap.className = 'pdp-wrap';

        const banner = document.createElement('div');
        banner.className = 'pdp-banner';
        banner.style.display = 'none';
        banner.innerHTML = 'No Cloudflare zone connected yet. Configure one in <a href="/tunnels">Tunnels → Cloudflare Configuration</a> to enable zone-locked subdomains and live DNS checks.';

        const row = document.createElement('div');
        row.className = 'pdp-row';

        const input = document.createElement('input');
        input.type = 'text';
        input.className = 'pdp-input';
        input.autocomplete = 'off';
        input.spellcheck = false;
        input.placeholder = placeholder;
        if (opts.inputId) input.id = opts.inputId;

        const suffix = document.createElement('span');
        suffix.className = 'pdp-suffix';
        suffix.textContent = '...';
        suffix.style.display = 'none';

        row.appendChild(input);
        row.appendChild(suffix);

        let apexToggle = null;
        let apexLabel = null;
        if (allowApex) {
            apexLabel = document.createElement('label');
            apexLabel.className = 'pdp-apex';
            apexToggle = document.createElement('input');
            apexToggle.type = 'checkbox';
            apexLabel.appendChild(apexToggle);
            const span = document.createElement('span');
            span.textContent = 'Use apex domain (@)';
            apexLabel.appendChild(span);
            apexToggle.addEventListener('change', () => {
                input.disabled = apexToggle.checked;
                if (apexToggle.checked) input.value = '@';
                else if (input.value === '@') input.value = '';
                scheduleCheck(0);
            });
        }

        const statusEl = document.createElement('div');
        statusEl.className = 'pdp-status idle';
        statusEl.textContent = opts.hint || '';

        wrap.appendChild(banner);
        wrap.appendChild(row);
        if (apexLabel) wrap.appendChild(apexLabel);
        wrap.appendChild(statusEl);
        el.appendChild(wrap);

        function emitChange() {
            if (typeof opts.onChange === 'function') {
                opts.onChange({ fqdn: currentFQDN, valid, status: lastStatus, zoneName });
            }
        }

        function setVisual(kind, text) {
            row.classList.remove('pdp-ok', 'pdp-err', 'pdp-warn');
            statusEl.className = 'pdp-status ' + (kind || 'idle');
            if (kind === 'ok') row.classList.add('pdp-ok');
            else if (kind === 'err') row.classList.add('pdp-err');
            else if (kind === 'warn') row.classList.add('pdp-warn');
            statusEl.textContent = text;
        }

        async function runCheck() {
            const raw = input.value.trim().toLowerCase();
            if (!raw) {
                currentFQDN = '';
                valid = optional;
                lastStatus = optional ? 'empty' : 'idle';
                setVisual('idle', optional ? 'Optional — leave blank for local-only access' : (opts.hint || (zoneName ? `Enter a prefix before .${zoneName}` : 'Enter a domain name')));
                emitChange();
                return;
            }

            // If user pasted a full hostname inside zoneName, neatly trim suffix into the prefix box.
            if (zoneName && raw.endsWith('.' + zoneName) && !apexToggle?.checked) {
                const stripped = raw.slice(0, -(zoneName.length + 1));
                if (stripped) input.value = stripped;
            }

            const queryVal = input.value.trim().toLowerCase();
            const mySeq = ++reqSeq;
            setVisual('idle', 'Checking availability…');
            valid = false;
            emitChange();

            const qs = new URLSearchParams({ subdomain: queryVal });
            if (excludeDomain) qs.set('exclude_domain', excludeDomain);
            if (allowApex) qs.set('allow_apex', 'true');

            try {
                const res = await API.get('/domains/check?' + qs.toString());
                if (mySeq !== reqSeq) return;
                if (!res || !res.success || !res.data) {
                    valid = false;
                    lastStatus = 'error';
                    setVisual('err', '✗ Could not verify domain availability');
                    emitChange();
                    return;
                }
                const d = res.data;
                currentFQDN = d.fqdn || '';
                valid = !!d.available;
                lastStatus = d.status || '';
                if (d.status === 'free') {
                    setVisual('ok', `✓ ${d.fqdn} is available`);
                } else if (d.status === 'owned_by_tunnel') {
                    setVisual('ok', `✓ ${d.fqdn} — ${d.reason}`);
                } else if (d.status === 'cf_offline') {
                    setVisual('warn', `! ${d.reason}`);
                } else {
                    setVisual('err', `✗ ${d.reason || 'Unavailable'}`);
                }
            } catch (e) {
                if (mySeq !== reqSeq) return;
                valid = false;
                lastStatus = 'error';
                setVisual('err', '✗ Availability check failed');
            }
            emitChange();
        }

        function scheduleCheck(delay = 350) {
            if (timer) clearTimeout(timer);
            timer = setTimeout(runCheck, delay);
        }

        input.addEventListener('input', () => scheduleCheck(350));

        const initPromise = loadZone().then(info => {
            configured = !!info.configured;
            zoneName = (info.zone_name || '').toLowerCase();
            if (zoneName) {
                suffix.textContent = '.' + zoneName;
                suffix.style.display = 'inline-flex';
                banner.style.display = 'none';
                input.placeholder = opts.placeholder || 'blog';
                if (apexLabel) apexLabel.style.display = 'inline-flex';
            } else {
                suffix.style.display = 'none';
                banner.style.display = 'block';
                input.placeholder = 'app.example.com';
                if (apexLabel) apexLabel.style.display = 'none';
            }
            ready = true;
            if (input.value.trim()) {
                input.value = extractPrefix(input.value, zoneName);
                runCheck();
            } else if (opts.initialValue) {
                setValue(opts.initialValue);
            } else {
                setVisual('idle', optional ? 'Optional — leave blank for local-only access' : (zoneName ? `Enter a prefix before .${zoneName}` : 'Enter a domain name'));
                emitChange();
            }
        });

        function setValue(val, skipCheck = false) {
            const raw = String(val || '').trim();
            if (!raw) {
                input.value = '';
                if (apexToggle) { apexToggle.checked = false; input.disabled = false; }
                currentFQDN = '';
                valid = optional;
                lastStatus = optional ? 'empty' : 'idle';
                setVisual('idle', optional ? 'Optional — leave blank for local-only access' : (zoneName ? `Enter a prefix before .${zoneName}` : ''));
                emitChange();
                return;
            }
            const prefix = extractPrefix(raw, zoneName);
            input.value = prefix;
            if (apexToggle) {
                apexToggle.checked = prefix === '@';
                input.disabled = prefix === '@';
            }
            if (!skipCheck && ready) scheduleCheck(0);
        }

        function setExcludeDomain(dom) {
            excludeDomain = String(dom || '').trim().toLowerCase();
        }

        return {
            ready: initPromise,
            getFQDN: () => {
                if (currentFQDN) return currentFQDN;
                const raw = input.value.trim().toLowerCase();
                if (!raw) return '';
                if (zoneName) {
                    if (raw === '@') return zoneName;
                    if (raw.endsWith('.' + zoneName)) return raw;
                    if (!raw.includes('.')) return raw + '.' + zoneName;
                }
                return raw;
            },
            isValid: () => valid,
            getZone: () => zoneName,
            setValue,
            setExcludeDomain,
            revalidate: () => runCheck(),
            isConfigured: () => configured,
        };
    }

    return { mount, loadZone, invalidateZone };
})();
