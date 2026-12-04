/**
 * Camera Detail — PTZ tab (#ce-panel-ptz):
 * Press-and-hold [data-ptz] buttons with safe pointer capture, speed slider
 * readout, Arrow/WASD keyboard shortcuts (ignoring inputs & open dialogs), and
 * guaranteed stop on tab leave / hashchange.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';

const $ = id => document.getElementById(id);
const KEY_MAP = {
  ArrowUp: 'Up', KeyW: 'Up', w: 'Up', W: 'Up',
  ArrowDown: 'Down', KeyS: 'Down', s: 'Down', S: 'Down',
  ArrowLeft: 'Left', KeyA: 'Left', a: 'Left', A: 'Left',
  ArrowRight: 'Right', KeyD: 'Right', d: 'Right', D: 'Right',
};

let ctx = null;
let activeCode = null;

function setMsg(text, cls) {
  const el = $('ce-ptz-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

async function sendPtz(code, start) {
  const tile = ctx && ctx.tile;
  if (!tile) return;
  try {
    await api.post('api/ptz', {
      id: tile.camId,
      channel: tile.channel,
      code,
      speed: parseInt($('ce-ptz-speed')?.value, 10) || 5,
      start,
      timeoutSeconds: store.timeoutSec(),
    });
    if (start) setMsg('');
  } catch (e) {
    if (start) setMsg(`Lỗi PTZ: ${e.message} (camera này có cơ cấu PTZ không?)`, 'err');
  }
}

function start(code) {
  if (!code || activeCode) return;
  activeCode = code;
  sendPtz(code, true);
}

export function stop() {
  if (!activeCode) return;
  const code = activeCode;
  activeCode = null;
  sendPtz(code, false);
}

function isEditableTarget(target) {
  if (!target) return false;
  return ['INPUT', 'TEXTAREA', 'SELECT'].includes(target.tagName) || !!target.isContentEditable;
}

function isDetailPtzActive() {
  const detailEl = $('camera-detail');
  return !!(ctx && ctx.tile && ctx.activeTab === 'ptz' && detailEl && !detailEl.hidden && !document.querySelector('dialog[open]'));
}

export function init(detailCtx) {
  ctx = detailCtx;
  const panel = $('ce-panel-ptz');
  if (panel) {
    panel.addEventListener('pointerdown', ev => {
      const btn = ev.target.closest('[data-ptz]');
      if (!btn) return;
      ev.preventDefault();
      try { btn.setPointerCapture?.(ev.pointerId); } catch (_) {}
      start(btn.dataset.ptz);
    });
    panel.addEventListener('pointerup', stop);
    panel.addEventListener('pointercancel', stop);
    panel.addEventListener('pointerleave', stop);
  }

  const speed = $('ce-ptz-speed');
  const speedOut = $('ce-ptz-speed-out');
  speed?.addEventListener('input', () => {
    if (speedOut) speedOut.textContent = speed.value;
  });

  window.addEventListener('hashchange', stop);
  window.addEventListener('keydown', ev => {
    if (isEditableTarget(ev.target) || !isDetailPtzActive()) return;
    const code = KEY_MAP[ev.code] || KEY_MAP[ev.key];
    if (code && !ev.repeat) {
      ev.preventDefault();
      start(code);
    }
  });
  window.addEventListener('keyup', ev => {
    if (isEditableTarget(ev.target) || !isDetailPtzActive()) return;
    const code = KEY_MAP[ev.code] || KEY_MAP[ev.key];
    if (code) stop();
  });
}
