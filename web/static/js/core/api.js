/**
 * Unified HTTP / POST-SSE / EventSource client with:
 * - Proxy-safe URL resolution via document.baseURI
 * - Return-hash preservation on 401 -> login redirect
 * - Managed EventSource lifecycle (auto-close on visibilitychange & route leave)
 */
import { buildApiUrl, resolveUrl } from './url.js';

export const RETURN_HASH_KEY = 'kspcam_return_hash';

const activeEventSources = new Set();

function redirectToLogin() {
  if (location.hash && !location.hash.startsWith('#login')) {
    try { sessionStorage.setItem(RETURN_HASH_KEY, location.hash); } catch (_) {}
  }
  location.href = resolveUrl('login');
  throw new Error('unauthorized');
}

async function parseError(res) {
  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch (_) {}
  const msg = (data && data.error) ? data.error : (text || res.statusText || `HTTP ${res.status}`);
  const err = new Error(msg);
  // Expose the HTTP status so views can render calm 403/501 degraded banners.
  err.status = res.status;
  return err;
}

/**
 * Standard JSON / typed API request.
 * @param {string} path
 * @param {RequestInit & { params?: Record<string, any> }} [opts]
 */
export async function request(path, opts = {}) {
  const { params, headers, ...rest } = opts;
  const url = buildApiUrl(path, params);
  const res = await fetch(url, {
    ...rest,
    headers: {
      Accept: 'application/json',
      ...(rest.body && !(rest.body instanceof FormData) ? { 'Content-Type': 'application/json' } : {}),
      ...(headers || {}),
    },
  });
  if (res.status === 401) redirectToLogin();
  if (!res.ok) throw await parseError(res);
  const text = await res.text();
  if (!text) return null;
  try { return JSON.parse(text); } catch (_) { return text; }
}

export const api = {
  get: (path, params, opts) => request(path, { ...opts, method: 'GET', params }),
  post: (path, body, opts) => request(path, {
    ...opts,
    method: 'POST',
    body: body instanceof FormData ? body : JSON.stringify(body ?? {}),
  }),
  del: (path, params, opts) => request(path, { ...opts, method: 'DELETE', params }),

  /** GET a binary body (e.g. /api/snapshot) as a Blob, with the same 401/error handling. */
  async getBlob(path, params, opts = {}) {
    const res = await fetch(buildApiUrl(path, params), { ...opts, method: 'GET' });
    if (res.status === 401) redirectToLogin();
    if (!res.ok) throw await parseError(res);
    return res.blob();
  },

  /**
   * Unified POST SSE reader used by all 5 server SSE endpoints:
   * /api/apply, /api/password, /api/password/restore, /api/scan/try-password, /api/firmware/apply
   */
  async streamPost(path, body, onEvent, opts = {}) {
    const res = await fetch(resolveUrl(path), {
      method: 'POST',
      signal: opts.signal,
      headers: { Accept: 'text/event-stream', 'Content-Type': 'application/json' },
      body: JSON.stringify(body ?? {}),
    });
    if (res.status === 401) redirectToLogin();
    if (!res.ok || !res.body) throw await parseError(res);

    const reader = res.body.getReader();
    const dec = new TextDecoder();
    let buf = '';
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      buf += dec.decode(value, { stream: true });
      let idx;
      while ((idx = buf.indexOf('\n\n')) >= 0) {
        const frame = buf.slice(0, idx);
        buf = buf.slice(idx + 2);
        for (const line of frame.split('\n')) {
          if (!line.startsWith('data:')) continue;
          const raw = line.slice(5).trim();
          if (!raw) continue;
          try {
            onEvent(JSON.parse(raw));
          } catch (_) {
            /* ignore malformed keepalive */
          }
        }
      }
    }
  },

  /**
   * Managed EventSource for GET SSE streams (/api/network/traffic/stream, /api/events/stream).
   * Closes automatically on page backgrounding after `bgGraceMs` and probes /api/config on errors to catch 401.
   */
  openEventSource(path, { params, onMessage, onError, onReconnect, bgGraceMs = 5000 } = {}) {
    let es = null;
    let closed = false;
    let hideTimer = null;
    let hadError = false;

    const connect = () => {
      if (closed) return;
      es = new EventSource(buildApiUrl(path, params));
      es.onmessage = ev => {
        if (hadError && onReconnect) {
          hadError = false;
          onReconnect();
        }
        if (onMessage) onMessage(ev);
      };
      es.onerror = async err => {
        hadError = true;
        if (onError) onError(err);
        try {
          const probe = await fetch(resolveUrl('api/config'), { headers: { Accept: 'application/json' } });
          if (probe.status === 401) {
            handle.close();
            redirectToLogin();
          }
        } catch (_) {}
      };
    };

    const onVis = () => {
      if (document.hidden) {
        hideTimer = setTimeout(() => {
          if (es) { es.close(); es = null; }
        }, bgGraceMs);
      } else {
        clearTimeout(hideTimer);
        hideTimer = null;
        if (!closed && !es) {
          connect();
          if (onReconnect) onReconnect();
        }
      }
    };

    const handle = {
      close() {
        closed = true;
        clearTimeout(hideTimer);
        document.removeEventListener('visibilitychange', onVis);
        if (es) { es.close(); es = null; }
        activeEventSources.delete(handle);
      },
    };

    document.addEventListener('visibilitychange', onVis);
    activeEventSources.add(handle);
    connect();
    return handle;
  },

  closeAllEventSources() {
    for (const h of Array.from(activeEventSources)) h.close();
  },
};
