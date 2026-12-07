/**
 * Camera Detail — Chỉnh màu tab (#ce-panel-picture):
 * Supports Dahua/KBVision, Raysharp, Hikvision/EZVIZ (CCDParamCfg / ISAPI /
 * legacy VideoEffect fallback), Seetong/Topsee (TCP 8091 Capture/ISP),
 * TVT/Secuvision (NVMS-9000 XML + ONVIF Imaging), and Xiongmai/XMEye
 * (AVEnc.VideoColor + IPC Camera.Param/ParamEx) with curated "Cơ bản" (lite)
 * and full generic editors. Every field gets a section-scoped unique DOM id.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { isSuiteVendor, isAuthorityErr, isDegradedErr } from '../../core/vendors.js';

const $ = id => document.getElementById(id);

const DAHUA_ENUMS = {
  WhiteBalance: ['Disable', 'Auto', 'Custom', 'Sunny', 'Cloudy', 'Home', 'Office', 'Night'],
  Rotate90: [['0', 'Không xoay'], ['1', 'Xoay 90° thuận'], ['2', 'Xoay 90° ngược']],
  DayNightColor: [['0', 'Luôn màu'], ['1', 'Tự chuyển theo độ sáng'], ['2', 'Luôn đen trắng']],
  AntiFlicker: [['0', 'Ngoài trời'], ['1', 'Chống nhấp nháy 50Hz'], ['2', 'Chống nhấp nháy 60Hz']],
  ExposureMode: [['0', 'Tự động'], ['1', 'Ưu tiên Gain'], ['2', 'Ưu tiên phơi sáng'], ['4', 'Thủ công']],
  SwitchMode: [['0', 'Luôn ban ngày'], ['1', 'Theo độ sáng'], ['2', 'Theo giờ'], ['3', 'Luôn ban đêm'], ['4', 'Luôn ban ngày phụ']],
};

const HIK_ENUMS = {
  DayNightColor: [['0', 'Luôn màu (Ban ngày)'], ['1', 'Tự động'], ['2', 'Đen trắng (Ban đêm)']],
  WDREnable: [['0', 'Tắt'], ['1', 'Bật'], ['2', 'Tự động']],
  BacklightMode: [['0', 'Tắt'], ['1', 'Trên'], ['2', 'Dưới'], ['3', 'Trái'], ['4', 'Phải'], ['5', 'Giữa']],
  AntiFlicker: [['0', '50Hz'], ['1', '60Hz']],
  WhiteBalance: [
    ['1', 'AWB1'],
    ['13', 'Tự động'],
    ['5', 'Trong nhà'],
    ['4', 'Ngoài trời'],
    ['6', 'Đèn huỳnh quang'],
    ['14', 'Đèn sợi đốt'],
    ['15', 'Ánh sáng ấm'],
    ['16', 'Tự nhiên'],
    ['3', 'Khóa WB'],
    ['0', 'Thủ công (MWB)'],
  ],
  NoiseReduceMode: [['0', 'Tắt'], ['1', 'Bình thường'], ['2', 'Chuyên gia']],
  ExposureMode: [['1', 'Tự động'], ['0', 'Thủ công']],
};

const HIK_EXTRA_LABELS = {
  WhiteBalance: { 2: 'AWB2', 7: 'Đèn natri' },
  BacklightMode: { 6: 'Tùy chỉnh' },
  DayNightColor: { 3: 'Theo lịch' },
};

const SEETONG_STRING_ENUMS = {
  DayNightColor: [
    ['Auto', 'Tự động (Auto)'],
    ['Color', 'Luôn màu (Color)'],
    ['BlackWhite', 'Đen trắng (B&W)'],
    ['Day', 'Ban ngày (Day)'],
    ['Night', 'Ban đêm (Night)'],
  ],
  BacklightMode: [
    ['Off', 'Tắt (Off)'],
    ['Open', 'Bật (Open)'],
    ['On', 'Bật (On)'],
    ['Auto', 'Tự động (Auto)'],
    ['Low', 'Thấp'],
    ['Middle', 'Trung bình'],
    ['High', 'Cao'],
  ],
  AntiFlicker: [
    ['50Hz', '50Hz'],
    ['60Hz', '60Hz'],
    ['50', '50Hz'],
    ['60', '60Hz'],
    ['Outdoor', 'Ngoài trời'],
  ],
  WhiteBalance: [
    ['Auto', 'Tự động (Auto)'],
    ['Manual', 'Thủ công (Manual)'],
    ['Indoor', 'Trong nhà'],
    ['Outdoor', 'Ngoài trời'],
  ],
  WDREnable: [
    ['Off', 'Tắt (Off)'],
    ['On', 'Bật (On)'],
    ['Auto', 'Tự động (Auto)'],
  ],
  NoiseReduceMode: [
    ['Off', 'Tắt (Off)'],
    ['Auto', 'Tự động (Auto)'],
    ['Manual', 'Thủ công (Manual)'],
    ['Normal', 'Bình thường'],
  ],
  ExposureMode: [
    ['Auto', 'Tự động (Auto)'],
    ['Manual', 'Thủ công (Manual)'],
  ],
};

const HIK_NUMERIC_ENUM_KEYS = new Set(Object.keys(HIK_ENUMS));
const HIK_BOOL_KEYS = new Set(['Flip', 'Mirror', 'HLC', 'SmartIR']);

const COLOR_SLIDERS = [
  ['Brightness', 'Độ sáng (Brightness)'],
  ['Contrast', 'Tương phản (Contrast)'],
  ['Saturation', 'Bão hòa màu (Saturation)'],
  ['Sharpness', 'Độ sắc nét (Sharpness)'],
  ['Hue', 'Tông màu (Hue)'],
];

const HIK_PRESETS = [
  {
    id: 'standard',
    label: 'Tiêu chuẩn',
    title: 'Tiêu chuẩn (50 / 50 / 50 / 50 / 50)',
    color: { Brightness: 50, Contrast: 50, Saturation: 50, Sharpness: 50, Hue: 50 },
    options: {},
  },
  {
    id: 'soft',
    label: 'Mềm mại',
    title: 'Mềm mại (giảm nhẹ tương phản & bão hòa)',
    color: { Brightness: 50, Contrast: 42, Saturation: 35, Sharpness: 42, Hue: 50 },
    options: {},
  },
  {
    id: 'vivid',
    label: 'Sống động',
    title: 'Sống động (tăng tương phản, bão hòa & sắc nét)',
    color: { Brightness: 52, Contrast: 62, Saturation: 65, Sharpness: 68, Hue: 50 },
    options: {},
  },
  {
    id: 'bida',
    label: 'Bida chống chói',
    title: 'Bida chống chói (giảm sáng + WDR 50 + HLC)',
    color: { Brightness: 25, Contrast: 52, Saturation: 52, Sharpness: 55, Hue: 50 },
    options: { WDREnable: 1, WideDynamicRange: 50, HLC: true },
  },
  {
    id: 'reset',
    label: 'Đặt mặc định',
    title: 'Đặt về mặc định (giữ nguyên hướng Lật / Gắn trần)',
    isReset: true,
    color: { Brightness: 50, Contrast: 50, Saturation: 50, Sharpness: 50, Hue: 50 },
    options: { WDREnable: 0, DayNightColor: 1, BacklightMode: 0, NoiseReduceMode: 1, NoiseReduceLevel: 50 },
  },
];

const ROTATE90_OPTIONS = [['0', 'Không xoay'], ['1', 'Xoay 90° thuận'], ['2', 'Xoay 90° ngược']];

let ctx = null;
let payload = null;
let mode = 'lite';
let refreshTimer = null;

function parseBool(v) {
  if (typeof v === 'boolean') return v;
  if (typeof v === 'number') return v !== 0;
  if (typeof v === 'string') {
    const s = v.trim().toLowerCase();
    return s === 'true' || s === '1' || s === 'yes' || s === 'on';
  }
  return false;
}

function parseNum(v, def = 0) {
  if (typeof v === 'number' && Number.isFinite(v)) return v;
  if (typeof v === 'string' && v.trim() !== '') {
    const n = Number(v);
    if (Number.isFinite(n)) return n;
  }
  return def;
}

function clampNum(v, min, max) {
  const n = parseNum(v, min);
  if (n < min) return min;
  if (n > max) return max;
  return n;
}

function resolveColorMax(color = {}, caps = {}) {
  const capVal = caps && (caps.colorMax ?? caps.ColorMax);
  const parsed = parseNum(capVal, NaN);
  if (Number.isFinite(parsed) && parsed > 0) return parsed;
  const vals = Object.values(color || {}).map(v => parseNum(v, NaN)).filter(Number.isFinite);
  if (vals.some(v => v > 100)) return 255;
  return 100;
}

function isTVT() {
  return (ctx?.cam?.()?.vendor || '').toLowerCase() === 'tvt';
}

function isXiongmai() {
  return (ctx?.cam?.()?.vendor || '').toLowerCase() === 'xiongmai';
}

function usesDegradedPictureNotice() {
  const v = (ctx?.cam?.()?.vendor || '').toLowerCase();
  return v === 'tvt' || v === 'xiongmai' || isSuiteVendor(v);
}

function isAuthorityDeniedErr(err) {
  if (isAuthorityErr(err)) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return m.includes('ret=107');
}

function isUnsupportedPictureErr(err) {
  if (Number(err?.status || 0) === 501) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return (
    m.includes('unsupported capability') ||
    m.includes('not implemented') ||
    m.includes('501') ||
    m.includes('ret=607') ||
    m.includes('does not exist') ||
    m.includes('không hỗ trợ')
  );
}

function isHikvisionPicture(color = {}, options = {}) {
  const vendor = (ctx?.cam?.()?.vendor || '').toLowerCase();
  if (
    vendor === 'hikvision' ||
    vendor === 'ezviz' ||
    vendor === 'seetong' ||
    vendor === 'tvt' ||
    vendor === 'xiongmai' ||
    vendor === 'tiandy' ||
    vendor === 'uniview' ||
    vendor === 'tplink' ||
    vendor === 'onvif'
  ) return true;
  if (vendor === 'dahua' || vendor === 'raysharp') return false;
  return (
    'WDREnable' in options ||
    'NoiseReduceMode' in options ||
    'NoiseReduceLevel' in options ||
    'DayNightSensitivity' in options ||
    'DayNightFilterTime' in options ||
    'HLC' in options ||
    'SmartIR' in options ||
    'Sharpness' in color
  );
}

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

function clearRefreshTimer() {
  if (refreshTimer) {
    clearTimeout(refreshTimer);
    refreshTimer = null;
  }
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

function buildSelectOptions(enumDef, value, extraMap) {
  const opts = enumDef.map(o => (Array.isArray(o) ? o : [o, o]));
  const strVal = value === undefined || value === null ? '' : String(value);
  const hasMatch = opts.some(([v]) => v === strVal);
  const list = hasMatch || strVal === ''
    ? opts
    : [...opts, [strVal, (extraMap && extraMap[strVal]) || `Khác (${strVal})`]];
  return list.map(([v, label]) =>
    `<option value="${escapeHtml(v)}" ${strVal === v ? 'selected' : ''}>${escapeHtml(label)}</option>`
  ).join('');
}

function pictureFieldRow(fullKey, leafKey, value, section, idPrefix, isHik = false, customLabel = null) {
  const id = fieldId(idPrefix, fullKey);
  const isNonNumericStr = typeof value === 'string' && value.trim() !== '' && Number.isNaN(Number(value));
  const useStrEnum = isHik && isNonNumericStr && Boolean(SEETONG_STRING_ENUMS[leafKey]);
  const enums = useStrEnum ? SEETONG_STRING_ENUMS : (isHik ? HIK_ENUMS : DAHUA_ENUMS);
  const enumDef = enums[leafKey];
  const labelText = customLabel || leafKey;
  let input;
  if (typeof value === 'boolean') {
    input = `<input type="checkbox" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="bool" ${parseBool(value) ? 'checked' : ''}>`;
  } else if (enumDef) {
    const typeAttr = (!useStrEnum && isHik && HIK_NUMERIC_ENUM_KEYS.has(leafKey)) ? ' data-pf-type="number"' : '';
    const extraMap = (!useStrEnum && isHik) ? HIK_EXTRA_LABELS[leafKey] : null;
    input = `<select id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}"${typeAttr}>` +
      buildSelectOptions(enumDef, value, extraMap) +
      '</select>';
  } else if (isHik && HIK_BOOL_KEYS.has(leafKey)) {
    input = `<input type="checkbox" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="bool" ${parseBool(value) ? 'checked' : ''}>`;
  } else if (typeof value === 'number') {
    input = `<input type="number" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="number" value="${value}">`;
  } else {
    input = `<input type="text" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="string" value="${escapeHtml(String(value == null ? '' : value))}">`;
  }
  return `<div class="field field-sm pf-row"><label for="${id}">${escapeHtml(labelText)}</label>${input}</div>`;
}

function pictureRangeRow(fullKey, label, value, section, max, idPrefix, opts = {}) {
  const id = fieldId(idPrefix, fullKey);
  const min = opts.min ?? 0;
  const clamped = clampNum(value, min, max);
  const wideCls = opts.wide === false ? '' : ' pf-row-wide';
  const depAttr = opts.dep ? ` data-pf-dep="${escapeHtml(opts.dep)}"` : '';
  return `<div class="field field-sm pf-row${wideCls}"${depAttr}>
    <label for="${id}">${escapeHtml(label)}</label>
    <div class="range-row">
      <input type="range" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="number" min="${min}" max="${max}" value="${clamped}">
      <output class="pf-range-out" for="${id}">${clamped}</output>
    </div>
  </div>`;
}

function pictureToggleRow(fullKey, label, value, section, idPrefix) {
  const id = fieldId(idPrefix, fullKey);
  const checked = parseBool(value);
  return `<div class="pf-row">
    <label class="pf-toggle-row" for="${id}">
      <input type="checkbox" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="bool" ${checked ? 'checked' : ''}>
      <span class="pf-toggle-label">${escapeHtml(label)}</span>
    </label>
  </div>`;
}

function pictureNumberRow(fullKey, label, value, section, idPrefix, min, max, unit) {
  const id = fieldId(idPrefix, fullKey);
  const clamped = clampNum(value, min, max);
  return `<div class="field field-sm pf-row">
    <label for="${id}">${escapeHtml(label)}</label>
    <div class="pf-num-unit">
      <input type="number" id="${id}" data-pf-key="${escapeHtml(fullKey)}" data-pf-section="${section}" data-pf-type="number" min="${min}" max="${max}" step="1" value="${clamped}">
      ${unit ? `<span class="pf-unit">${escapeHtml(unit)}</span>` : ''}
    </div>
  </div>`;
}

function renderGroup(title, bodyHtml, badge = '') {
  if (!bodyHtml) return '';
  return `<section class="pf-group">
    <header class="pf-group-head">
      <h4 class="pf-group-title">${escapeHtml(title)}</h4>
      ${badge ? `<span class="pf-group-badge">${escapeHtml(badge)}</span>` : ''}
    </header>
    <div class="pf-group-body">${bodyHtml}</div>
  </section>`;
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

function syncFlip180Ui() {
  const btn = $('pf-lite-flip180');
  const flipEl = $('pf-lite-Flip');
  const mirrorEl = $('pf-lite-Mirror');
  if (!btn || !flipEl || !mirrorEl) return;
  const flipOn = flipEl.checked;
  const mirrorOn = mirrorEl.checked;
  const both = flipOn && mirrorOn;
  const partial = flipOn !== mirrorOn;
  btn.classList.toggle('is-active', both);
  btn.setAttribute('aria-pressed', both ? 'true' : 'false');
  const stateEl = $('pf-lite-flip180-state');
  const pillEl = $('pf-lite-flip180-pill');
  if (stateEl) {
    if (both) stateEl.textContent = 'Đang bật Lật dọc + Lật ngang (180°)';
    else if (partial) stateEl.textContent = 'Đang lật 1 chiều — bấm để đồng bộ 180°';
    else stateEl.textContent = 'Hướng bình thường (bấm để lật 180°)';
  }
  if (pillEl) {
    if (both) pillEl.textContent = 'BẬT';
    else if (partial) pillEl.textContent = '1 CHIỀU';
    else pillEl.textContent = 'TẮT';
  }
}

function syncDependentRows() {
  const liteBody = $('ce-picture-lite-body');
  if (!liteBody) return;
  liteBody.querySelectorAll('.pf-row[data-pf-dep]').forEach(row => {
    const depKey = row.dataset.pfDep;
    const ctrl = liteBody.querySelector(`[data-pf-key="${depKey}"]`);
    if (!ctrl) return;
    row.classList.toggle('is-dimmed', String(ctrl.value) === '0');
  });
}

function renderHikPresetsBar() {
  const btns = HIK_PRESETS.map(p => {
    const cls = p.isReset ? 'pf-preset-btn pf-preset-reset' : 'pf-preset-btn';
    return `<button type="button" class="${cls}" data-pf-preset="${escapeHtml(p.id)}" title="${escapeHtml(p.title)}">${escapeHtml(p.label)}</button>`;
  }).join('');
  return `<div class="pf-presets" role="group" aria-label="Mẫu màu nhanh">
    <div class="pf-presets-head">
      <span class="pf-presets-title">Mẫu màu nhanh</span>
      <span class="pf-presets-hint">1 chạm điền thông số — bấm Lưu để áp dụng</span>
    </div>
    <div class="pf-presets-list">${btns}</div>
  </div>`;
}

function renderHikLiteFields(options = {}, color = {}, colorMax = 100) {
  let html = '';

  // 1. Màu sắc cơ bản (always rendered whenever color keys exist, NEVER hidden when options is non-empty)
  let colorSliders = '';
  for (const [k, label] of COLOR_SLIDERS) {
    if (k in color) {
      colorSliders += pictureRangeRow(k, label, parseNum(color[k], Math.round(colorMax / 2)), 'color', colorMax, 'lite');
    }
  }
  if (colorSliders) {
    html += renderHikPresetsBar();
    html += renderGroup('Màu sắc cơ bản', colorSliders, `0–${colorMax}`);
  }

  // 2. Hướng hình (Gắn trần)
  let orientHtml = '';
  const hasFlip = 'Flip' in options;
  const hasMirror = 'Mirror' in options;
  if (hasFlip && hasMirror) {
    const both = parseBool(options.Flip) && parseBool(options.Mirror);
    const partial = parseBool(options.Flip) !== parseBool(options.Mirror);
    const stateText = both
      ? 'Đang bật Lật dọc + Lật ngang (180°)'
      : partial
        ? 'Đang lật 1 chiều — bấm để đồng bộ 180°'
        : 'Hướng bình thường (bấm để lật 180°)';
    const pillText = both ? 'BẬT' : (partial ? '1 CHIỀU' : 'TẮT');
    orientHtml += `<div class="pf-row pf-row-wide">
      <button type="button" class="pf-flip180-btn ${both ? 'is-active' : ''}" id="pf-lite-flip180" aria-pressed="${both ? 'true' : 'false'}">
        <span class="pf-flip180-icon" aria-hidden="true">⇅</span>
        <span class="pf-flip180-text">
          <strong>Lật 180° (Gắn trần)</strong>
          <small id="pf-lite-flip180-state">${escapeHtml(stateText)}</small>
        </span>
        <span class="pf-flip180-pill" id="pf-lite-flip180-pill">${escapeHtml(pillText)}</span>
      </button>
    </div>`;
  }
  if (hasFlip) orientHtml += pictureToggleRow('Flip', 'Lật dọc (Flip)', options.Flip, 'options', 'lite');
  if (hasMirror) orientHtml += pictureToggleRow('Mirror', 'Lật ngang (Mirror)', options.Mirror, 'options', 'lite');
  if ('Rotate90' in options) orientHtml += renderRotateStepper(options.Rotate90);
  if (orientHtml) html += renderGroup('Hướng hình (Gắn trần)', orientHtml);

  // 3. Ngày/Đêm & Chống ngược sáng (WDR/BLC)
  let dnWdrHtml = '';
  if ('DayNightColor' in options) {
    dnWdrHtml += pictureFieldRow('DayNightColor', 'DayNightColor', options.DayNightColor, 'options', 'lite', true, 'Chế độ Ngày/Đêm');
  }
  if ('DayNightFilterTime' in options) {
    dnWdrHtml += pictureNumberRow('DayNightFilterTime', 'Trễ chuyển Ngày/Đêm', options.DayNightFilterTime, 'options', 'lite', 0, 120, 'giây');
  }
  if ('DayNightSensitivity' in options) {
    dnWdrHtml += pictureRangeRow('DayNightSensitivity', 'Độ nhạy Ngày/Đêm (0–7)', options.DayNightSensitivity, 'options', 7, 'lite', { wide: false });
  }
  if ('WDREnable' in options) {
    dnWdrHtml += typeof options.WDREnable === 'boolean'
      ? pictureToggleRow('WDREnable', 'Chống ngược sáng (WDR)', options.WDREnable, 'options', 'lite')
      : pictureFieldRow('WDREnable', 'WDREnable', options.WDREnable, 'options', 'lite', true, 'Chống ngược sáng (WDR)');
  }
  if ('WideDynamicRange' in options) {
    dnWdrHtml += pictureRangeRow('WideDynamicRange', 'Mức WDR (0–100)', options.WideDynamicRange, 'options', 100, 'lite', { wide: false, dep: 'WDREnable' });
  }
  if ('BacklightMode' in options) {
    dnWdrHtml += typeof options.BacklightMode === 'boolean'
      ? pictureToggleRow('BacklightMode', 'Bù sáng ngược (BLC)', options.BacklightMode, 'options', 'lite')
      : pictureFieldRow('BacklightMode', 'BacklightMode', options.BacklightMode, 'options', 'lite', true, 'Bù sáng ngược (BLC)');
  } else if ('Backlight' in options) {
    dnWdrHtml += typeof options.Backlight === 'boolean'
      ? pictureToggleRow('Backlight', 'Bù sáng ngược (BLC)', options.Backlight, 'options', 'lite')
      : pictureRangeRow('Backlight', 'Bù sáng ngược (BLC)', parseNum(options.Backlight, 0), 'options', 100, 'lite', { wide: false });
  }
  if ('BacklightLevel' in options) {
    dnWdrHtml += pictureRangeRow('BacklightLevel', 'Mức BLC (0–15)', options.BacklightLevel, 'options', 15, 'lite', { wide: false, dep: 'BacklightMode' });
  }
  if ('HLC' in options) {
    dnWdrHtml += pictureToggleRow('HLC', 'Chống chói đèn (HLC)', options.HLC, 'options', 'lite');
  }
  if ('SmartIR' in options) {
    dnWdrHtml += pictureToggleRow('SmartIR', 'Hồng ngoại thông minh (SmartIR)', options.SmartIR, 'options', 'lite');
  }
  if (dnWdrHtml) html += renderGroup('Ngày/Đêm & Chống ngược sáng (WDR/BLC)', dnWdrHtml);

  // 4. Chất lượng ảnh & Ánh sáng
  let qualityHtml = '';
  if ('AntiFlicker' in options) {
    qualityHtml += pictureFieldRow('AntiFlicker', 'AntiFlicker', options.AntiFlicker, 'options', 'lite', true, 'Chống nhấp nháy');
  }
  if ('WhiteBalance' in options) {
    qualityHtml += pictureFieldRow('WhiteBalance', 'WhiteBalance', options.WhiteBalance, 'options', 'lite', true, 'Cân bằng trắng');
  }
  if ('NoiseReduceMode' in options) {
    qualityHtml += pictureFieldRow('NoiseReduceMode', 'NoiseReduceMode', options.NoiseReduceMode, 'options', 'lite', true, 'Khử nhiễu (DNR)');
  }
  if ('NoiseReduceLevel' in options) {
    qualityHtml += pictureRangeRow('NoiseReduceLevel', 'Mức khử nhiễu (0–100)', options.NoiseReduceLevel, 'options', 100, 'lite', { wide: false, dep: 'NoiseReduceMode' });
  }
  if ('ExposureMode' in options) {
    qualityHtml += pictureFieldRow('ExposureMode', 'ExposureMode', options.ExposureMode, 'options', 'lite', true, 'Phơi sáng');
  }
  if ('GainLevel' in options) {
    qualityHtml += pictureRangeRow('GainLevel', 'Độ lợi / Gain (0–100)', options.GainLevel, 'options', 100, 'lite', { wide: false });
  }
  if (qualityHtml) html += renderGroup('Chất lượng ảnh & Ánh sáng', qualityHtml);

  return html || '<p class="muted">Camera không trả về thông số hình ảnh nào.</p>';
}

function renderDahuaLiteFields(options = {}, color = {}, colorMax = 100) {
  let colorSliders = '';
  for (const [k, label] of COLOR_SLIDERS) {
    if (k in color) {
      colorSliders += pictureRangeRow(k, label, parseNum(color[k], Math.round(colorMax / 2)), 'color', colorMax, 'lite');
    }
  }
  if (!Object.keys(options || {}).length) {
    return colorSliders ? `<div class="pf-section-body">${colorSliders}</div>` : '';
  }
  let backlight = '';
  if ('Backlight' in options) backlight += pictureRangeRow('Backlight', 'Bù ngược sáng (BLC)', parseNum(options.Backlight, 0), 'options', 100, 'lite');
  if ('GlareInhibition' in options) backlight += pictureRangeRow('GlareInhibition', 'Chống chói (HLC)', parseNum(options.GlareInhibition, 0), 'options', 100, 'lite');
  if ('WideDynamicRange' in options) backlight += pictureRangeRow('WideDynamicRange', 'Dải tương phản rộng (WDR)', parseNum(options.WideDynamicRange, 0), 'options', 100, 'lite');
  return '<div class="pf-section-body">' +
    colorSliders +
    pictureFieldRow('WhiteBalance', 'WhiteBalance', options.WhiteBalance, 'options', 'lite', false) +
    pictureFieldRow('Flip', 'Flip', parseBool(options.Flip), 'options', 'lite', false) +
    renderRotateStepper(options.Rotate90) +
    pictureFieldRow('DayNightColor', 'DayNightColor', options.DayNightColor, 'options', 'lite', false) +
    pictureFieldRow('ExposureMode', 'ExposureMode', options.ExposureMode, 'options', 'lite', false) +
    backlight +
    '</div>';
}

function renderLiteFields(options = {}, color = {}, caps = {}) {
  const colorMax = resolveColorMax(color, caps);
  if (isHikvisionPicture(color, options)) {
    return renderHikLiteFields(options, color, colorMax);
  }
  return renderDahuaLiteFields(options, color, colorMax);
}

function renderObjectFields(obj, pathPrefix, skipKeys, section, idPrefix, isHik = false) {
  let html = '';
  for (const [k, v] of Object.entries(obj || {})) {
    if (skipKeys && skipKeys.includes(k)) continue;
    const fullKey = pathPrefix ? `${pathPrefix}.${k}` : k;
    if (Array.isArray(v)) continue;
    if (v !== null && typeof v === 'object') {
      const inner = renderObjectFields(v, fullKey, null, section, idPrefix, isHik);
      if (inner) html += `<div class="pf-subgroup"><div class="pf-subgroup-title">${escapeHtml(k)}</div>${inner}</div>`;
    } else {
      html += pictureFieldRow(fullKey, k, v, section, idPrefix, isHik);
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
  const isDisabledCap = val => val === 'false' || val === false;
  const lockIfFalse = (leafKey, ...capAliases) => {
    const hitKey = [leafKey, ...capAliases].find(k => isDisabledCap(caps[k]));
    if (!hitKey) return;
    panel.querySelectorAll(`[data-pf-key="${leafKey}"], [data-pf-key$=".${leafKey}"]`).forEach(el => {
      el.disabled = true;
      const row = el.closest('.pf-row');
      if (row) row.title = 'Camera này báo không hỗ trợ trường này (caps.' + hitKey + ')';
    });
  };
  lockIfFalse('Flip', 'hasFlip');
  lockIfFalse('Mirror', 'hasFlip');
  lockIfFalse('Rotate90', 'Rotation', 'hasRotation');
  lockIfFalse('Rotation', 'Rotate90', 'hasRotation');
  lockIfFalse('DayNightColor', 'DayNight');
  lockIfFalse('WDREnable', 'WDR', 'hasWDR');
  lockIfFalse('WideDynamicRange', 'WDR', 'hasWDR');
  lockIfFalse('BacklightMode', 'BackLight');
  lockIfFalse('Backlight', 'BackLight');
  lockIfFalse('NoiseReduceLevel', 'NoiseReduceMode');
  lockIfFalse('LDC', 'hasLDC');
  [
    'AntiFlicker',
    'NoiseReduceMode', 'HLC', 'SmartIR', 'ExposureMode', 'Sharpness',
  ].forEach(k => lockIfFalse(k));
  if (caps.WhiteBalance === '0' || isDisabledCap(caps.WhiteBalance)) {
    panel.querySelectorAll('[data-pf-key="WhiteBalance"], [data-pf-key$=".WhiteBalance"]').forEach(el => { el.disabled = true; });
  }
  panel.querySelectorAll('.pf-stepper [data-pf-key="Rotate90"]').forEach(hidden => {
    if (hidden.disabled) hidden.closest('.pf-stepper')?.querySelectorAll('button').forEach(b => { b.disabled = true; });
  });
  const flip180 = $('pf-lite-flip180');
  if (flip180 && (isDisabledCap(caps.Flip) || isDisabledCap(caps.Mirror) || isDisabledCap(caps.hasFlip))) {
    flip180.disabled = true;
    flip180.title = 'Camera báo không hỗ trợ Lật/Mirror';
  }
  const body = $('ce-picture-body');
  if (isDisabledCap(caps.SetColor)) body?.querySelector('.pf-section-color')?.classList.add('pf-section-disabled');
  if (isDisabledCap(caps.NightOptions)) body?.querySelector('.pf-section-night')?.classList.add('pf-section-disabled');
}

function setControlValue(el, rawValue) {
  if (!el || el.disabled) return;
  if (el.dataset.pfType === 'bool') {
    el.checked = parseBool(rawValue);
    return;
  }
  if (el.tagName === 'SELECT') {
    const strVal = String(rawValue);
    if (Array.from(el.options).some(o => o.value === strVal)) {
      el.value = strVal;
    }
    return;
  }
  let v = rawValue;
  if (el.type === 'range' || el.type === 'number') {
    const min = el.min !== '' ? Number(el.min) : -Infinity;
    const max = el.max !== '' ? Number(el.max) : Infinity;
    v = clampNum(v, min, max);
  }
  el.value = String(v);
  if (el.type === 'range') {
    const out = el.parentElement?.querySelector('.pf-range-out');
    if (out) out.textContent = String(v);
  }
}

function applyPreset(presetId) {
  if (!payload) return;
  const preset = HIK_PRESETS.find(p => p.id === presetId);
  const liteBody = $('ce-picture-lite-body');
  if (!preset || !liteBody) return;

  const colorMax = resolveColorMax(payload.color, payload.caps);
  const scaleColor = v => (colorMax === 100 ? v : Math.round((v * colorMax) / 100));

  // Color sliders
  for (const [k, v] of Object.entries(preset.color || {})) {
    const el = liteBody.querySelector(`[data-pf-section="color"][data-pf-key="${k}"]`);
    if (el) setControlValue(el, scaleColor(v));
  }
  // Options — NEVER touch Flip or Mirror (explicitly preserved on Reset & all presets)
  for (const [k, v] of Object.entries(preset.options || {})) {
    if (k === 'Flip' || k === 'Mirror') continue;
    const el = liteBody.querySelector(`[data-pf-section="options"][data-pf-key="${k}"]`);
    if (el) setControlValue(el, v);
  }

  liteBody.querySelectorAll('[data-pf-preset]').forEach(btn => {
    btn.classList.toggle('is-active', btn.dataset.pfPreset === presetId);
  });
  syncFlip180Ui();
  syncDependentRows();

  if (preset.isReset) {
    setMsg('Đã điền thông số mặc định (giữ nguyên hướng Lật / Gắn trần) — bấm "Lưu chỉnh màu" để áp dụng.', 'info');
  } else {
    setMsg(`Đã điền mẫu "${preset.label}" — bấm "Lưu chỉnh màu" để áp dụng lên camera.`, 'info');
  }
}

function isUnchanged(orig, value, pfType) {
  if (pfType === 'bool') {
    return orig !== undefined && parseBool(orig) === Boolean(value);
  }
  if (pfType === 'number') {
    const oNum = parseNum(orig, NaN);
    const vNum = parseNum(value, NaN);
    if (!Number.isNaN(oNum) && !Number.isNaN(vNum)) return oNum === vNum;
  }
  return String(orig) === String(value);
}

function collectChanges() {
  const color = {};
  const options = {};
  const containerId = mode === 'lite' ? 'ce-picture-lite-body' : 'ce-picture-body';
  document.querySelectorAll(`#${containerId} [data-pf-key]`).forEach(el => {
    if (el.disabled) return;
    const key = el.dataset.pfKey;
    const section = el.dataset.pfSection;
    const pfType = el.dataset.pfType;
    let value;
    if (el.tagName === 'SELECT') {
      if (pfType === 'number') {
        value = Number(el.value);
        if (Number.isNaN(value)) value = el.value;
      } else {
        value = el.value;
      }
    } else if (pfType === 'bool') {
      value = el.checked;
    } else if (pfType === 'number') {
      value = parseFloat(el.value);
      if (Number.isNaN(value)) return;
      if (el.min !== '' && value < Number(el.min)) value = Number(el.min);
      if (el.max !== '' && value > Number(el.max)) value = Number(el.max);
    } else {
      value = el.value;
    }
    const orig = getNested(section === 'color' ? payload.color : payload.options, key);
    if (isUnchanged(orig, value, pfType)) return;
    setNested(section === 'color' ? color : options, key, value);
  });
  return { color, options };
}

function renderAll(info) {
  const body = $('ce-picture-body');
  const liteBody = $('ce-picture-lite-body');
  if (!body || !liteBody) return;

  const color = info.color || {};
  const options = info.options || {};
  const caps = info.caps || {};
  const capsError = info.capsError || '';

  payload = {
    config: info.config,
    color,
    options,
    caps,
    capsError,
  };

  const isHik = isHikvisionPicture(color, options);
  const capsHint = capsError
    ? `<p class="muted">Không đọc được thông tin hỗ trợ (caps): ${escapeHtml(capsError)} — mọi trường vẫn hiện, camera có thể bỏ qua trường không hỗ trợ khi lưu.</p>`
    : '';

  liteBody.innerHTML = renderLiteFields(options, color, caps);
  wireRotateStepper();
  syncFlip180Ui();
  syncDependentRows();

  body.innerHTML = capsHint +
    collapsibleSection('Màu sắc', renderObjectFields(color, '', null, 'color', 'full-color', isHik), 'pf-section-color', true) +
    collapsibleSection('Ảnh chung', renderObjectFields(options, '', ['NightOptions', 'NormalOptions'], 'options', 'full-opt', isHik), 'pf-section-options', true) +
    collapsibleSection('Ban đêm (NightOptions)', renderObjectFields(options.NightOptions, 'NightOptions', null, 'options', 'full-night', isHik), 'pf-section-night', false) +
    collapsibleSection('Ban ngày phụ (NormalOptions)', renderObjectFields(options.NormalOptions, 'NormalOptions', null, 'options', 'full-normal', isHik), 'pf-section-normal', false);
  if (!body.innerHTML) body.innerHTML = '<p class="muted">Camera không trả về trường nào.</p>';
  applyCapsDisabling(caps);
}

export function reset() {
  clearRefreshTimer();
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
    renderAll(info || {});
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    body.innerHTML = '';
    if (usesDegradedPictureNotice() && isAuthorityDeniedErr(e)) {
      liteBody.innerHTML = `<div class="ivms-warn-banner" data-testid="picture-authority-notice"><span aria-hidden="true">🔒</span><div><b>Chỉnh màu &amp; Hình ảnh:</b> Tài khoản hiện tại không đủ quyền quản trị cho mục này.</div></div>`;
      setMsg('');
      return;
    }
    if (usesDegradedPictureNotice() && (isUnsupportedPictureErr(e) || isDegradedErr(e))) {
      liteBody.innerHTML = `<div class="ivms-warn-banner" data-testid="picture-unsupported-notice"><span aria-hidden="true">ℹ️</span><div><b>Chỉnh màu &amp; Hình ảnh:</b> Kênh này chưa có camera kết nối hoặc thiết bị không mở bảng chỉnh màu cho kênh đang chọn.</div></div>`;
      setMsg('');
      return;
    }
    liteBody.innerHTML = '';
    setMsg('Lỗi tải: ' + e.message, 'err');
  }
}

function schedulePreviewRefresh(tile) {
  clearRefreshTimer();
  refreshTimer = setTimeout(() => {
    refreshTimer = null;
    if (ctx && ctx.tile === tile) ctx.refreshPreview?.();
  }, 400);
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
    const reqBody = {
      id: tile.camId,
      channel: tile.channel,
      color,
      options,
      timeoutSeconds: store.timeoutSec(),
    };
    if (payload.config !== undefined) reqBody.config = payload.config;
    const res = await api.post('api/picture', reqBody);
    if (!ctx || ctx.tile !== tile) return;
    showToast('Đã lưu chỉnh màu.', 'ok');
    if (res && (res.color || res.options)) {
      renderAll({
        config: res.config !== undefined ? res.config : payload.config,
        color: res.color || {},
        options: res.options || {},
        caps: res.caps || payload.caps || {},
        capsError: payload.capsError || '',
      });
      setMsg('Đã lưu chỉnh màu thành công.', 'ok');
    } else {
      setMsg('Đã lưu. Đang tải lại để xác nhận...', 'ok');
      await load(tile);
    }
    schedulePreviewRefresh(tile);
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

  $('ce-picture-lite-body')?.addEventListener('click', ev => {
    const presetBtn = ev.target.closest('[data-pf-preset]');
    if (presetBtn) {
      applyPreset(presetBtn.dataset.pfPreset);
      return;
    }
    const flip180 = ev.target.closest('#pf-lite-flip180');
    if (flip180 && !flip180.disabled) {
      const flipEl = $('pf-lite-Flip');
      const mirrorEl = $('pf-lite-Mirror');
      if (flipEl && mirrorEl) {
        const next = !(flipEl.checked && mirrorEl.checked);
        if (!flipEl.disabled) flipEl.checked = next;
        if (!mirrorEl.disabled) mirrorEl.checked = next;
        syncFlip180Ui();
      }
    }
  });

  $('ce-panel-picture')?.addEventListener('input', ev => {
    const target = ev.target;
    if (target.type === 'range') {
      const out = target.parentElement?.querySelector('.pf-range-out');
      if (out) out.textContent = target.value;
    }
    if (target.closest('#ce-picture-lite-body') && target.hasAttribute('data-pf-key')) {
      $('ce-picture-lite-body')?.querySelectorAll('[data-pf-preset].is-active').forEach(b => b.classList.remove('is-active'));
    }
  });

  $('ce-picture-lite-body')?.addEventListener('change', ev => {
    const target = ev.target;
    const key = target.dataset?.pfKey;
    if (key === 'Flip' || key === 'Mirror') syncFlip180Ui();
    if (key === 'WDREnable' || key === 'BacklightMode' || key === 'NoiseReduceMode') syncDependentRows();
    if (key) {
      $('ce-picture-lite-body')?.querySelectorAll('[data-pf-preset].is-active').forEach(b => b.classList.remove('is-active'));
    }
  });

  $('ce-picture-save')?.addEventListener('click', onSave);
}
