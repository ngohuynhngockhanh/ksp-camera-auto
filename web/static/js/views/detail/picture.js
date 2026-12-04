/**
 * Camera Detail — Chỉnh màu tab (#ce-panel-picture):
 * Dahua/Raysharp VideoColor + VideoInOptions with curated "Cơ bản" (lite) and
 * full generic editors. Every field gets a section-scoped unique DOM id.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';

const $ = id => document.getElementById(id);

const PICTURE_ENUMS = {
  WhiteBalance: ['Disable', 'Auto', 'Custom', 'Sunny', 'Cloudy', 'Home', 'Office', 'Night'],
  Rotate90: [['0', 'Không xoay'], ['1', 'Xoay 90° thuận'], ['2', 'Xoay 90° ngược']],
  DayNightColor: [['0', 'Luôn màu'], ['1', 'Tự chuyển theo độ sáng'], ['2', 'Luôn đen trắng']],
  AntiFlicker: [['0', 'Ngoài trời'], ['1', 'Chống nhấp nháy 50Hz'], ['2', 'Chống nhấp nháy 60Hz']],
  ExposureMode: [['0', 'Tự động'], ['1', 'Ưu tiên Gain'], ['2', 'Ưu tiên phơi sáng'], ['4', 'Thủ công']],
  SwitchMode: [['0', 'Luôn ban ngày'], ['1', 'Theo độ sáng'], ['2', 'Theo giờ'], ['3', 'Luôn ban đêm'], ['4', 'Luôn ban ngày phụ']],
};

const ROTATE90_OPTIONS = [['0', 'Không xoay'], ['1', 'Xoay 90° thuận'], ['2', 'Xoay 90° ngược']];

let ctx = null;
let payload = null;
let mode = 'lite';

const toNum = (v, def) => (typeof v === 'number' ? v : def);

function getNested(obj, path) {
  return path.split('.').reduce((o, k) => (o && typeof o === 'object' ? o[k] : undefined), obj);
}

function setNested(obj, path, value) {
  const parts = path.split('.');
  let cur = obj;
  for (let i = 0; i < parts.length - 1; i++) {
    cur[parts[i]] = cur[parts[i]] || {};
    cur = cur[parts[i]];
  }
  cur[parts[parts.length - 1]] = value;
}

function setMsg(text, cls) {
  const el = $('ce-picture-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function switchMode(next) {
  mode = next === 'full' ? 'full' : 'lite';
  document.querySelectorAll('#ce-picture-mode-tabs .tab-btn').forEach(b =>
    b.classList.toggle('active', b.dataset.pfMode === mode));
  if ($('ce-picture-lite-body')) $('ce-picture-lite-body').hidden = mode !== 'lite';
  if ($('ce-picture-body')) $('ce-picture-body').hidden = mode !== 'full';
  if ($('ce-picture-full-hint')) $('ce-picture-full-hint').hidden = mode !== 'full';
}

function fieldId(idPrefix, fullKey) {
  return `pf-${idPrefix}-${fullKey.replace(/[^a-zA-Z0-9_-]/g, '-')}`;
}

function pictureFieldRow(fullKey, leafKey, value, section, idPrefix) {
  const id = fieldId(idPrefix, fullKey);
  const enumDef = PICTURE_ENUMS[leafKey];
  let input;
  if (enumDef) {
    const opts = enumDef.map(o => (Array.isArray(o) ? o : [o, o]));
    input = `<select id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}">` +
      opts.map(([v, label]) => `<option value="${escapeHtml(v)}" ${String(value) === v ? 'selected' : ''}>${escapeHtml(label)}</option>`).join('') +
      '</select>';
  } else if (typeof value === 'boolean') {
    input = `<input type="checkbox" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="bool" ${value ? 'checked' : ''}>`;
  } else if (typeof value === 'number') {
    input = `<input type="number" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="number" value="${value}">`;
  } else {
    input = `<input type="text" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="string" value="${escapeHtml(String(value == null ? '' : value))}">`;
  }
  return `<div class="field field-sm pf-row"><label for="${id}">${escapeHtml(leafKey)}</label>${input}</div>`;
}

function pictureRangeRow(fullKey, label, value, section, max, idPrefix) {
  const id = fieldId(idPrefix, fullKey);
  return `<div class="field field-sm pf-row" style="flex-basis:100%">
    <label for="${id}">${escapeHtml(label)}</label>
    <div class="range-row">
      <input type="range" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="number" min="0" max="${max}" value="${value}">
      <output class="pf-range-out" for="${id}">${value}</output>
    </div>
  </div>`;
}

function renderRotateStepper(value) {
  let idx = ROTATE90_OPTIONS.findIndex(([v]) => v === String(value));
  if (idx < 0) idx = 0;
  return `<div class="field field-sm pf-row">
    <label>Xoay ảnh</label>
    <div class="pf-stepper">
      <button type="button" class="pf-stepper-btn" data-pf-rotate-prev aria-label="Xoay trước">&lt;</button>
      <span class="pf-stepper-label" id="pf-rotate-label">${escapeHtml(ROTATE90_OPTIONS[idx][1])}</span>
      <button type="button" class="pf-stepper-btn" data-pf-rotate-next aria-label="Xoay sau">&gt;</button>
      <input type="hidden" id="pf-lite-Rotate90" data-pf-key="Rotate90" data-pf-section="options" value="${ROTATE90_OPTIONS[idx][0]}">
    </div>
  </div>`;
}

function wireRotateStepper() {
  const hidden = $('pf-lite-Rotate90');
  const label = $('pf-rotate-label');
  const prev = document.querySelector('[data-pf-rotate-prev]');
  const next = document.querySelector('[data-pf-rotate-next]');
  if (!hidden || !prev || !next) return;
  const step = delta => {
    let idx = ROTATE90_OPTIONS.findIndex(([v]) => v === hidden.value);
    idx = (idx + delta + ROTATE90_OPTIONS.length) % ROTATE90_OPTIONS.length;
    hidden.value = ROTATE90_OPTIONS[idx][0];
    if (label) label.textContent = ROTATE90_OPTIONS[idx][1];
  };
  prev.addEventListener('click', () => step(-1));
  next.addEventListener('click', () => step(1));
}

function renderLiteFields(options = {}, color = {}) {
  if (!Object.keys(options || {}).length && Object.keys(color || {}).length) {
    const labels = [
      ['Brightness', 'Độ sáng (Brightness)'],
      ['Contrast', 'Tương phản (Contrast)'],
      ['Saturation', 'Bão hòa màu (Saturation)'],
      ['Hue', 'Sắc độ (Hue)'],
    ];
    let sliders = '';
    for (const [k, label] of labels) {
      if (k in color) {
        sliders += pictureRangeRow(k, label, toNum(color[k], 128), 'color', 255, 'lite');
      }
    }
    if (sliders) return `<div class="pf-section-body">${sliders}</div>`;
  }
  let backlight = '';
  if ('Backlight' in options) backlight += pictureRangeRow('Backlight', 'Bù ngược sáng (BLC)', toNum(options.Backlight, 0), 'options', 100, 'lite');
  if ('GlareInhibition' in options) backlight += pictureRangeRow('GlareInhibition', 'Chống chói (HLC)', toNum(options.GlareInhibition, 0), 'options', 100, 'lite');
  if ('WideDynamicRange' in options) backlight += pictureRangeRow('WideDynamicRange', 'Dải tương phản rộng (WDR)', toNum(options.WideDynamicRange, 0), 'options', 100, 'lite');
  return '<div class="pf-section-body">' +
    pictureFieldRow('WhiteBalance', 'WhiteBalance', options.WhiteBalance, 'options', 'lite') +
    pictureFieldRow('Flip', 'Flip', !!options.Flip, 'options', 'lite') +
    renderRotateStepper(options.Rotate90) +
    pictureFieldRow('DayNightColor', 'DayNightColor', options.DayNightColor, 'options', 'lite') +
    pictureFieldRow('ExposureMode', 'ExposureMode', options.ExposureMode, 'options', 'lite') +
    backlight +
    '</div>';
}

function renderObjectFields(obj, pathPrefix, skipKeys, section, idPrefix) {
  let html = '';
  for (const [k, v] of Object.entries(obj || {})) {
    if (skipKeys && skipKeys.includes(k)) continue;
    const fullKey = pathPrefix ? `${pathPrefix}.${k}` : k;
    if (Array.isArray(v)) continue;
    if (v !== null && typeof v === 'object') {
      const inner = renderObjectFields(v, fullKey, null, section, idPrefix);
      if (inner) html += `<div class="pf-subgroup"><div class="pf-subgroup-title">${escapeHtml(k)}</div>${inner}</div>`;
    } else {
      html += pictureFieldRow(fullKey, k, v, section, idPrefix);
    }
  }
  return html;
}

function collapsibleSection(title, innerHtml, extraClass, openByDefault) {
  if (!innerHtml) return '';
  return `<details class="pf-section ${extraClass || ''}" ${openByDefault ? 'open' : ''}>
    <summary>${escapeHtml(title)}</summary>
    <div class="pf-section-body">${innerHtml}</div>
  </details>`;
}

function applyCapsDisabling(caps) {
  if (!caps) return;
  const panel = $('ce-panel-picture');
  if (!panel) return;
  const lockIfFalse = leafKey => {
    if (caps[leafKey] !== 'false') return;
    panel.querySelectorAll(`[data-pf-key="${leafKey}"], [data-pf-key$=".${leafKey}"]`).forEach(el => {
      el.disabled = true;
      const row = el.closest('.pf-row');
      if (row) row.title = 'Camera này báo không hỗ trợ trường này (caps.' + leafKey + ')';
    });
  };
  ['Flip', 'Mirror', 'Rotate90', 'DayNightColor'].forEach(lockIfFalse);
  if (caps.WhiteBalance === '0') {
    panel.querySelectorAll('[data-pf-key="WhiteBalance"], [data-pf-key$=".WhiteBalance"]').forEach(el => { el.disabled = true; });
  }
  panel.querySelectorAll('.pf-stepper [data-pf-key="Rotate90"]').forEach(hidden => {
    if (hidden.disabled) hidden.closest('.pf-stepper')?.querySelectorAll('button').forEach(b => { b.disabled = true; });
  });
  const body = $('ce-picture-body');
  if (caps.SetColor === 'false') body?.querySelector('.pf-section-color')?.classList.add('pf-section-disabled');
  if (caps.NightOptions === 'false') body?.querySelector('.pf-section-night')?.classList.add('pf-section-disabled');
}

function collectChanges() {
  const color = {};
  const options = {};
  const containerId = mode === 'lite' ? 'ce-picture-lite-body' : 'ce-picture-body';
  document.querySelectorAll(`#${containerId} [data-pf-key]`).forEach(el => {
    if (el.disabled) return;
    const key = el.dataset.pfKey;
    const section = el.dataset.pfSection;
    let value;
    if (el.tagName === 'SELECT') value = el.value;
    else if (el.dataset.pfType === 'bool') value = el.checked;
    else if (el.dataset.pfType === 'number') {
      value = parseFloat(el.value);
      if (Number.isNaN(value)) return;
    } else value = el.value;
    const orig = getNested(section === 'color' ? payload.color : payload.options, key);
    if (String(orig) === String(value)) return;
    setNested(section === 'color' ? color : options, key, value);
  });
  return { color, options };
}

export function reset() {
  payload = null;
  setMsg('');
  if ($('ce-picture-body')) $('ce-picture-body').innerHTML = '';
  if ($('ce-picture-lite-body')) $('ce-picture-lite-body').innerHTML = '';
  switchMode('lite');
}

export async function load(tile) {
  const body = $('ce-picture-body');
  const liteBody = $('ce-picture-lite-body');
  if (!tile || !body || !liteBody) return;
  body.innerHTML = '<span class="muted">Đang tải...</span>';
  liteBody.innerHTML = '<span class="muted">Đang tải...</span>';
  setMsg('');
  try {
    const info = await api.get('api/picture', {
      id: tile.camId, channel: tile.channel, timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    payload = { color: info.color || {}, options: info.options || {} };
    const capsHint = info.capsError
      ? `<p class="muted">Không đọc được thông tin hỗ trợ (caps): ${escapeHtml(info.capsError)} — mọi trường vẫn hiện, camera có thể bỏ qua trường không hỗ trợ khi lưu.</p>`
      : '';
    const options = info.options || {};
    liteBody.innerHTML = renderLiteFields(options, info.color || {});
    wireRotateStepper();
    body.innerHTML = capsHint +
      collapsibleSection('Màu sắc', renderObjectFields(info.color, '', null, 'color', 'full-color'), 'pf-section-color', true) +
      collapsibleSection('Ảnh chung', renderObjectFields(options, '', ['NightOptions', 'NormalOptions'], 'options', 'full-opt'), 'pf-section-options', true) +
      collapsibleSection('Ban đêm (NightOptions)', renderObjectFields(options.NightOptions, 'NightOptions', null, 'options', 'full-night'), 'pf-section-night', false) +
      collapsibleSection('Ban ngày phụ (NormalOptions)', renderObjectFields(options.NormalOptions, 'NormalOptions', null, 'options', 'full-normal'), 'pf-section-normal', false);
    if (!body.innerHTML) body.innerHTML = '<p class="muted">Camera không trả về trường nào.</p>';
    applyCapsDisabling(info.caps);
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    body.innerHTML = '';
    liteBody.innerHTML = '';
    setMsg('Lỗi tải: ' + e.message, 'err');
  }
}

async function onSave() {
  const tile = ctx && ctx.tile;
  if (!tile || !payload) return;
  const btn = $('ce-picture-save');
  const { color, options } = collectChanges();
  if (!Object.keys(color).length && !Object.keys(options).length) {
    setMsg('Không có thay đổi nào để lưu.');
    return;
  }
  setBusy(btn, true, 'Đang lưu...');
  setMsg('');
  try {
    const res = await api.post('api/picture', {
      id: tile.camId, channel: tile.channel, color, options, timeoutSeconds: store.timeoutSec(),
    });
    payload = { color: res.color || {}, options: res.options || {} };
    setMsg('Đã lưu. Đang tải lại để xác nhận...', 'ok');
    showToast('Đã lưu chỉnh màu.', 'ok');
    await load(tile);
  } catch (e) {
    setMsg('Lỗi: ' + e.message, 'err');
    showToast('Lỗi lưu chỉnh màu: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
  $('ce-picture-mode-tabs')?.addEventListener('click', ev => {
    const btn = ev.target.closest('.tab-btn');
    if (btn) switchMode(btn.dataset.pfMode);
  });
  $('ce-picture-lite-body')?.addEventListener('input', ev => {
    if (ev.target.type !== 'range') return;
    const out = ev.target.parentElement?.querySelector('.pf-range-out');
    if (out) out.textContent = ev.target.value;
  });
  $('ce-picture-save')?.addEventListener('click', onSave);
}
