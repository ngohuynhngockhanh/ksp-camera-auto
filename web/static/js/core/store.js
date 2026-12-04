/**
 * Centralized reactive store — fail-closed boot (`role: null`) until /api/config returns.
 */

const initialState = {
  session: {
    role: null,          // null until /api/config resolves -> fail-closed
    redbidaEnabled: false,
    maxReviewHours: 72,
    timeoutSec: parseInt(localStorage.getItem('kspcam-timeout') || '30', 10) || 30,
    theme: localStorage.getItem('kspcam-theme') || 'dark',
  },
  route: {
    hash: '',
    top: 'dashboard',
    sub: '',
    params: [],
  },
  cameras: [],
  nvrHealth: {},
  jobs: {
    active: null,        // { id, kind, title, done, total, phase, items: [] }
    history: [],
    drawerOpen: false,
  },
  shinobi: { status: null, monitors: [] },
  redbida: { catalog: [], values: {}, loaded: false },
  scheduler: { jobs: [], history: [], running: false },
  antiA: null,
  traffic: { iface: '', interfaces: [], snapshot: null, streaming: false },
  system: { metrics: null, bridge: null, rescue: null, eventsStatus: null },
};

const listeners = new Set();

function clonePath(obj, path, val) {
  const parts = path.split('.');
  const copy = { ...obj };
  let cur = copy;
  for (let i = 0; i < parts.length - 1; i++) {
    const k = parts[i];
    cur[k] = Array.isArray(cur[k]) ? [...cur[k]] : { ...(cur[k] || {}) };
    cur = cur[k];
  }
  cur[parts[parts.length - 1]] = val;
  return copy;
}

let state = structuredClone ? structuredClone(initialState) : JSON.parse(JSON.stringify(initialState));

export const store = {
  get(path) {
    if (!path) return state;
    return path.split('.').reduce((acc, k) => (acc == null ? undefined : acc[k]), state);
  },
  set(path, val) {
    const prev = state;
    state = clonePath(state, path, val);
    for (const sub of listeners) {
      const nextSlice = sub.selector(state);
      if (nextSlice !== sub.last) {
        sub.last = nextSlice;
        sub.fn(nextSlice, prev);
      }
    }
  },
  subscribe(selector, fn) {
    const sub = { selector, fn, last: selector(state) };
    listeners.add(sub);
    return () => listeners.delete(sub);
  },
  timeoutSec() {
    const input = document.getElementById('g-timeout');
    const v = parseInt(input && input.value, 10);
    if (v > 0) return v;
    return store.get('session.timeoutSec') || 30;
  },
};
