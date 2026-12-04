/**
 * Hash Router with legacy alias normalization, strict viewer role lock, and
 * guaranteed view hide/cleanup hooks on every navigation.
 */
import { api } from './api.js';
import { store } from './store.js';

export const HASH_ALIASES = {
  bulk: 'cameras/bulk',
  results: 'cameras/results',
  import: 'shinobi/import',
  'cameras/nvr': 'nvr',
  'cameras/devices': 'nvr',
  'cameras/scheduler': 'automation/scheduler',
  'cameras/anti-a': 'automation/anti-a',
  'cameras/traffic': 'automation/traffic',
};

const views = new Map();
let activeView = null;

export function registerView(topKey, lifecycle) {
  views.set(topKey, lifecycle);
}

/**
 * Parse raw location.hash into canonical `{ hash, top, sub, params }`.
 * Preserves legacy `#cameras/devices/nvr-storage` deep-link expansion.
 */
export function parseRoute(rawHash) {
  let clean = String(rawHash || '').replace(/^#/, '').replace(/^\/+/, '');
  if (!clean) clean = 'dashboard';

  if (clean === 'cameras/devices/nvr-storage') {
    const nvrs = (store.get('cameras') || []).filter(c => c.isNvr);
    if (nvrs.length > 0) {
      clean = `cameras/cam/${encodeURIComponent(nvrs[0].id)}/maint`;
    } else {
      clean = 'nvr';
    }
  } else if (HASH_ALIASES[clean]) {
    clean = HASH_ALIASES[clean];
  } else {
    for (const [alias, target] of Object.entries(HASH_ALIASES)) {
      if (clean.startsWith(alias + '/')) {
        clean = target + clean.slice(alias.length);
        break;
      }
    }
  }

  const parts = clean.split('/').filter(Boolean);
  let top = parts[0] || 'dashboard';
  let sub = parts[1] || '';
  const params = parts.slice(2).map(decodeURIComponent);

  // Strict fail-closed viewer lock: only `#review[/cam/ch]` permitted
  const role = store.get('session.role');
  if (role === 'viewer' && top !== 'review') {
    top = 'review';
    sub = '';
    clean = 'review';
  }
  if (top === 'redbida' && !store.get('session.redbidaEnabled')) {
    top = 'dashboard';
    sub = '';
    clean = 'dashboard';
  }

  return { hash: clean, top, sub, params };
}

export function navigate(hash) {
  const clean = String(hash || '').replace(/^#/, '');
  if (location.hash !== '#' + clean) {
    location.hash = '#' + clean;
  } else {
    dispatchRoute();
  }
}

export async function dispatchRoute() {
  const parsed = parseRoute(location.hash);
  const prevTop = activeView;
  if (prevTop && prevTop !== parsed.top) {
    api.closeAllEventSources();
    const prevCtrl = views.get(prevTop);
    if (prevCtrl && typeof prevCtrl.hide === 'function') {
      try { await prevCtrl.hide(); } catch (_) {}
    }
  }
  store.set('route', parsed);
  activeView = parsed.top;
  const ctrl = views.get(parsed.top);
  if (ctrl) {
    if (!ctrl._mounted && typeof ctrl.mount === 'function') {
      ctrl._mounted = true;
      await ctrl.mount();
    }
    if (typeof ctrl.show === 'function') {
      await ctrl.show(parsed);
    }
  }
}

export function startRouter() {
  window.addEventListener('hashchange', () => { dispatchRoute(); });
  dispatchRoute();
}
