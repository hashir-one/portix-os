export class APIError extends Error {
  status: number;
  detail?: string;
  constructor(message: string, status: number, detail?: string) {
    super(message);
    this.name = 'APIError';
    this.status = status;
    this.detail = detail;
  }
}

async function req<T>(path: string, init?: RequestInit, timeoutMs = 20000): Promise<T> {
  const { headers, signal, ...rest } = init || {};
  const mergedHeaders: Record<string, string> = { ...(headers as Record<string, string> | undefined) };
  if (rest.body !== undefined && !Object.keys(mergedHeaders).some((k) => k.toLowerCase() === 'content-type')) {
    mergedHeaders['Content-Type'] = 'application/json';
  }
  const ctrl = signal ? null : new AbortController();
  const timer = ctrl ? window.setTimeout(() => ctrl.abort(), timeoutMs) : null;
  let res: Response;
  try {
    res = await fetch(path, {
      credentials: 'same-origin',
      signal: signal || ctrl?.signal,
      ...rest,
      headers: mergedHeaders,
    });
  } finally {
    if (timer !== null) window.clearTimeout(timer);
  }
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    let detail: string | undefined;
    try {
      const data = await res.json();
      if (data?.error) msg = String(data.error);
      if (data?.detail) detail = String(data.detail);
    } catch { /* ignore */ }
    throw new APIError(detail && detail !== msg ? `${msg} (${detail})` : msg, res.status, detail);
  }
  if (res.status === 204) return undefined as T;
  const ct = res.headers.get('content-type') || '';
  if (!ct.includes('application/json')) {
    throw new APIError('Unexpected non-JSON response from server', res.status);
  }
  return res.json() as Promise<T>;
}

export const api = {
  get: <T>(path: string, opts?: { signal?: AbortSignal; timeoutMs?: number }) =>
    req<T>(path, { signal: opts?.signal }, opts?.timeoutMs),
  post: <T>(path: string, body?: unknown, opts?: { timeoutMs?: number }) =>
    req<T>(path, { method: 'POST', body: body !== undefined ? JSON.stringify(body) : undefined }, opts?.timeoutMs),
  put: <T>(path: string, body: unknown, opts?: { timeoutMs?: number }) =>
    req<T>(path, { method: 'PUT', body: JSON.stringify(body) }, opts?.timeoutMs),
  del: <T>(path: string) => req<T>(path, { method: 'DELETE' }),
};

export function errText(e: unknown): string {
  if (e instanceof Error && e.name === 'AbortError') return 'Request timed out — please retry.';
  return String(e).replace(/^(APIError|Error):\s*/i, '');
}

export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch { /* fall through to textarea fallback */ }
  const prevFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.left = '-9999px';
    ta.style.top = '0';
    ta.setAttribute('readonly', '');
    document.body.appendChild(ta);
    ta.focus();
    ta.select();
    ta.setSelectionRange(0, text.length);
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    prevFocus?.focus?.();
    return ok;
  } catch {
    prevFocus?.focus?.();
    return false;
  }
}

export function fmtBytes(b: number): string {
  if (!Number.isFinite(b) || b <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let i = 0;
  let v = b;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  if (i === 0) return `${Math.round(v)} B`;
  const rounded = Number(v.toFixed(v >= 10 ? 1 : 2));
  if (rounded >= 1024 && i < units.length - 1) {
    return `1.00 ${units[i + 1]}`;
  }
  return `${rounded.toFixed(rounded >= 10 ? 1 : 2)} ${units[i]}`;
}

export function fmtTime(ts: number): string {
  if (!Number.isFinite(ts) || ts <= 0) return '—';
  const d = new Date(ts * 1000);
  if (Number.isNaN(d.getTime())) return '—';
  return d.toLocaleTimeString([], { hour12: false });
}
