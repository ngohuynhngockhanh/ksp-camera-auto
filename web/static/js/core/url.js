/**
 * Base-URI safe URL helpers so every asset, fetch, SSE stream, media element,
 * login redirect, and logout link works both at `/` and behind Fleet Proxy
 * (`<base href="/fleet/proxy/{box_id}/kspcam/">`).
 */

/**
 * Resolve a relative path against `document.baseURI` (strips leading slash).
 * @param {string} relPath
 * @returns {string}
 */
export function resolveUrl(relPath) {
  const clean = String(relPath || '').replace(/^\/+/, '');
  return new URL(clean, document.baseURI).toString();
}

/**
 * Append query parameters cleanly to a base-URI resolved path.
 * @param {string} relPath
 * @param {Record<string, string|number|boolean|null|undefined>} [params]
 * @returns {string}
 */
export function buildApiUrl(relPath, params) {
  const u = new URL(resolveUrl(relPath));
  if (params) {
    for (const [k, v] of Object.entries(params)) {
      if (v !== undefined && v !== null && v !== '') {
        u.searchParams.set(k, String(v));
      }
    }
  }
  return u.toString();
}

/**
 * Build a WebSocket URL (`ws:` or `wss:`) resolved against `document.baseURI`.
 * Works identically at `/` and behind Fleet Proxy `<base href="/fleet/proxy/{box_id}/kspcam/">`.
 * @param {string} relPath
 * @param {Record<string, string|number|boolean|null|undefined>} [params]
 * @returns {string}
 */
export function buildWsUrl(relPath, params) {
  const u = new URL(buildApiUrl(relPath, params));
  u.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:';
  return u.toString();
}
