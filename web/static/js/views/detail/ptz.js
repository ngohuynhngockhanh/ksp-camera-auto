/**
 * Camera Detail — PTZ tab (#ce-panel-ptz):
 * Press-and-hold [data-ptz] buttons with safe pointer capture, vendor-aware
 * speed slider clamp (1–7 for Hikvision/EZVIZ, 1–8 for others), Arrow/WASD
 * keyboard shortcuts (ignoring inputs & open dialogs), guaranteed stop on tab
 * leave / hashchange, and PTZ Presets (1–32: GotoPreset / SetPreset / ClearPreset).
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';

const $ = id => document.getElementById(id);
const KEY_MAP = {
  ArrowUp: 'Up', KeyW: 'Up', w: 'Up', W: 'Up',
  ArrowDown: 'Down', KeyS: 'Down', s: 'Down', S: 'Down',
  ArrowLeft: 'Left', KeyA: 'Left', a: 'Left', A: 'Left',
  ArrowRight: 'Right', KeyD: 'Right', d: 'Right', D: 'Right',
};

const QUICK_PRESET_COUNT = 8;
const MAX_PRESETS = 32;

const PRESET_ACTION_LABELS = {
  GotoPreset: 'Đã gọi điểm đặt sẵn',
  SetPreset: 'Đã lưu vị trí vào điểm đặt sẵn',
  ClearPreset: 'Đã xóa điểm đặt sẵn',
};

let ctx = null;
let activeCode = null;
let selectedPreset = 1;

function isHikvision() {
  const v = (ctx?.cam?.()?.vendor || '').toLowerCase();
  return v === 'hikvision' || v === 'ezviz';
}

function maxSpeedForVendor() {
  return isHikvision() ? 7 : 8;
}

function clampInt(v, min, max, fallback = min) {
  const n = parseInt(v, 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function setMsg(text, cls) {
  const el = $('ce-ptz-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function syncSpeedBounds() {
  const speed = $('ce-ptz-speed');
  const speedOut = $('ce-ptz-speed-out');
  if (!speed) return;
  const max = maxSpeedForVendor();
  speed.max = String(max);
  const clamped = clampInt(speed.value, 1, max, Math.min(5, max));
  if (String(clamped) !== speed.value) speed.value = String(clamped);
  if (speedOut) speedOut.textContent = String(clamped);
  const label = document.querySelector('label[for="ce-ptz-speed"]');
  if (label) label.textContent = `Tốc độ (1–${max})`;
}

function syncPresetSelection(num) {
  selectedPreset = clampInt(num, 1, MAX_PRESETS, 1);
  const input = $('ce-ptz-preset-num');
  if (input) input.value = String(selectedPreset);
  const container = $('ce-ptz-presets');
  if (!container) return;
  container.querySelectorAll('.ptz-preset-btn[data-ptz-preset]').forEach(btn => {
    const n = parseInt(btn.dataset.ptzPreset, 10);
    const active = n === selectedPreset;
    btn.classList.toggle('is-active', active);
    btn.setAttribute('aria-pressed', active ? 'true' : 'false');
  });
}

async function runPresetAction(code, btn) {
  const tile = ctx && ctx.tile;
  if (!tile) return;
  stop();
  const input = $('ce-ptz-preset-num');
  const presetNum = clampInt(input?.value ?? selectedPreset, 1, MAX_PRESETS, 1);
  syncPresetSelection(presetNum);

  if (btn) setBusy(btn, true, 'Đang gửi...');
  setMsg('');
  try {
    await api.post('api/ptz', {
      id: tile.camId,
      channel: tile.channel,
      code,
      speed: presetNum,
      preset: presetNum,
      start: true,
      timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    const text = `${PRESET_ACTION_LABELS[code] || code} #${presetNum}.`;
    setMsg(text, 'ok');
    showToast(text, 'ok');
    if (code === 'GotoPreset') {
      ctx.refreshPreview?.();
    }
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setMsg(`Lỗi điểm đặt sẵn #${presetNum}: ${e.message}`, 'err');
    showToast(`Lỗi PTZ Preset #${presetNum}: ${e.message}`, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

function ensurePresetsUi() {
  const panel = $('ce-panel-ptz');
  if (!panel || $('ce-ptz-presets')) return;

  const quickButtons = Array.from({ length: QUICK_PRESET_COUNT }, (_, i) => {
    const n = i + 1;
    const active = n === selectedPreset;
    return `<button type="button" class="ptz-preset-btn${active ? ' is-active' : ''}" data-ptz-preset="${n}" data-testid="ptz-preset-btn-${n}" aria-pressed="${active ? 'true' : 'false'}" title="Chọn điểm #${n} (nhấp đúp để gọi ngay)">${n}</button>`;
  }).join('');

  const section = document.createElement('section');
  section.className = 'pf-group ptz-presets-section section-gap';
  section.id = 'ce-ptz-presets';
  section.dataset.testid = 'ptz-presets';
  section.innerHTML = `
    <header class="pf-group-head">
      <h4 class="pf-group-title">Điểm đặt sẵn (PTZ Presets)</h4>
      <span class="pf-group-badge">1–${MAX_PRESETS}</span>
    </header>
    <div class="pf-group-body">
      <div class="pf-row pf-row-wide">
        <div class="ptz-preset-grid" role="group" aria-label="Chọn nhanh điểm đặt sẵn 1 đến ${QUICK_PRESET_COUNT}">
          ${quickButtons}
        </div>
      </div>
      <div class="pf-row pf-row-wide">
        <div class="row" style="align-items:flex-end;gap:8px;flex-wrap:wrap">
          <div class="field field-sm" style="margin-bottom:0;max-width:130px">
            <label for="ce-ptz-preset-num">Số điểm (1–${MAX_PRESETS})</label>
            <input type="number" id="ce-ptz-preset-num" data-testid="ptz-preset-num" min="1" max="${MAX_PRESETS}" step="1" value="${selectedPreset}">
          </div>
          <button type="button" class="btn btn-primary btn-sm" data-ptz-preset-action="GotoPreset" data-testid="ptz-preset-goto">Gọi (GotoPreset)</button>
          <button type="button" class="btn btn-secondary btn-sm" data-ptz-preset-action="SetPreset" data-testid="ptz-preset-set">Lưu vị trí (SetPreset)</button>
          <button type="button" class="btn btn-ghost btn-sm" data-ptz-preset-action="ClearPreset" data-testid="ptz-preset-clear">Xóa (ClearPreset)</button>
        </div>
        <p class="muted" style="margin-top:6px;font-size:0.78rem">Chọn điểm 1–${MAX_PRESETS} rồi bấm <b>Gọi</b>, <b>Lưu vị trí</b> hoặc <b>Xóa</b> (nhấp đúp nút 1–${QUICK_PRESET_COUNT} để gọi nhanh).</p>
      </div>
    </div>
  `;

  panel.appendChild(section);

  section.addEventListener('click', ev => {
    const numBtn = ev.target.closest('[data-ptz-preset]');
    if (numBtn) {
      syncPresetSelection(numBtn.dataset.ptzPreset);
      return;
    }
    const actBtn = ev.target.closest('[data-ptz-preset-action]');
    if (actBtn) {
      runPresetAction(actBtn.dataset.ptzPresetAction, actBtn);
    }
  });

  section.addEventListener('dblclick', ev => {
    const numBtn = ev.target.closest('[data-ptz-preset]');
    if (!numBtn) return;
    syncPresetSelection(numBtn.dataset.ptzPreset);
    runPresetAction('GotoPreset', section.querySelector('[data-ptz-preset-action="GotoPreset"]'));
  });

  $('ce-ptz-preset-num')?.addEventListener('input', ev => {
    const raw = parseInt(ev.currentTarget.value, 10);
    if (Number.isFinite(raw) && raw >= 1 && raw <= MAX_PRESETS) {
      selectedPreset = raw;
      section.querySelectorAll('.ptz-preset-btn[data-ptz-preset]').forEach(btn => {
        const n = parseInt(btn.dataset.ptzPreset, 10);
        const active = n === selectedPreset;
        btn.classList.toggle('is-active', active);
        btn.setAttribute('aria-pressed', active ? 'true' : 'false');
      });
    }
  });

  $('ce-ptz-preset-num')?.addEventListener('change', ev => {
    syncPresetSelection(ev.currentTarget.value);
  });
}

async function sendPtz(code, start) {
  const tile = ctx && ctx.tile;
  if (!tile) return;
  const maxSpd = maxSpeedForVendor();
  const speed = clampInt($('ce-ptz-speed')?.value, 1, maxSpd, Math.min(5, maxSpd));
  try {
    await api.post('api/ptz', {
      id: tile.camId,
      channel: tile.channel,
      code,
      speed,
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

export function load() {
  ensurePresetsUi();
  syncSpeedBounds();
  syncPresetSelection(selectedPreset);
  setMsg('');
}

export function reset() {
  stop();
  selectedPreset = 1;
  syncPresetSelection(1);
  syncSpeedBounds();
  setMsg('');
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
    ensurePresetsUi();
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

    if (typeof MutationObserver === 'function') {
      const obs = new MutationObserver(() => {
        if (!panel.hidden) {
          ensurePresetsUi();
          syncSpeedBounds();
        }
      });
      obs.observe(panel, { attributes: true, attributeFilter: ['hidden'] });
    }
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
