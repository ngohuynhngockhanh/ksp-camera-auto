/**
 * Camera Detail — PTZ tab (#ce-panel-ptz):
 * Press-and-hold [data-ptz] buttons with safe pointer capture, vendor-aware
 * speed slider clamp (1–7 for Hikvision/EZVIZ, 1–8 for Dahua/KBVision/Imou,
 * TVT/Secuvision, Xiongmai/XMEye & others), Arrow/WASD keyboard shortcuts
 * (ignoring inputs & open dialogs), guaranteed stop on tab leave / hashchange,
 * dynamic PTZ Presets (1–32 Hikvision, 1–255 TVT/Xiongmai/Raysharp/Uniview/TP-Link/ONVIF,
 * 1–256 Tiandy, 1–300 Dahua with GET /api/ptz/presets + /api/capabilities refinement),
 * and SmartTrack / LensMask via GET/POST /api/ptz/imou-extras (Dahua/Imou, TVT,
 * TP-Link Tapo/VIGI, Uniview, Raysharp, Tiandy; never called on Xiongmai/ONVIF).
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import {
  isSuiteVendor,
  isDegradedErr,
  isAuthorityErr,
  degradedBannerHtml,
} from '../../core/vendors.js';

const $ = id => document.getElementById(id);
const KEY_MAP = {
  ArrowUp: 'Up', KeyW: 'Up', w: 'Up', W: 'Up',
  ArrowDown: 'Down', KeyS: 'Down', s: 'Down', S: 'Down',
  ArrowLeft: 'Left', KeyA: 'Left', a: 'Left', A: 'Left',
  ArrowRight: 'Right', KeyD: 'Right', d: 'Right', D: 'Right',
};

const QUICK_PRESET_COUNT = 8;

const PRESET_ACTION_LABELS = {
  GotoPreset: 'Đã gọi điểm đặt sẵn',
  SetPreset: 'Đã lưu vị trí vào điểm đặt sẵn',
  ClearPreset: 'Đã xóa điểm đặt sẵn',
};

let ctx = null;
let activeCode = null;
let selectedPreset = 1;
let currentMaxSpeed = 8;
let currentMaxPresets = 32;
let presetsSupported = true;
let imouExtrasState = null;

function vendorLower() {
  return (ctx?.cam?.()?.vendor || '').toLowerCase();
}

function isHikvision() {
  const v = vendorLower();
  return v === 'hikvision' || v === 'ezviz';
}

function isDahua() {
  const v = vendorLower();
  return v === 'dahua' || v === 'kbvision' || v === 'imou';
}

function isSeetong() {
  return vendorLower() === 'seetong';
}

function isTVT() {
  return vendorLower() === 'tvt';
}

function isXiongmai() {
  return vendorLower() === 'xiongmai';
}

function isTiandy() {
  return vendorLower() === 'tiandy';
}

function isRaysharp() {
  return vendorLower() === 'raysharp';
}

function isUniview() {
  return vendorLower() === 'uniview';
}

function isTPLink() {
  return vendorLower() === 'tplink';
}

function isONVIF() {
  return vendorLower() === 'onvif';
}

function supportsPresetListing() {
  return isHikvision() || isDahua() || isTVT() || isXiongmai() || isSuiteVendor(vendorLower());
}

function supportsOptionalImouExtras() {
  return isTVT() || isTPLink() || isUniview() || isRaysharp() || isTiandy();
}

function syncPresetsVisibility(show) {
  presetsSupported = !!show;
  const sec = $('ce-ptz-presets');
  if (sec) sec.hidden = !presetsSupported;
}

function syncVendorButtons() {
  const panel = $('ce-panel-ptz');
  if (!panel) return;
  const hideFocus = isSeetong();
  panel.querySelectorAll('[data-ptz="FocusFar"], [data-ptz="FocusNear"]').forEach(btn => {
    btn.hidden = hideFocus;
  });
}

function defaultMaxSpeed() {
  return isHikvision() ? 7 : 8;
}

function defaultMaxPresets() {
  if (isDahua()) return 300;
  if (isTiandy()) return 256;
  if (isTVT() || isXiongmai() || isRaysharp() || isUniview() || isTPLink() || isONVIF()) return 255;
  return 32;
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

function setImouMsg(text, cls) {
  const el = $('ptz-imou-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function syncSpeedBounds() {
  const speed = $('ce-ptz-speed');
  const speedOut = $('ce-ptz-speed-out');
  if (!speed) return;
  const max = currentMaxSpeed;
  speed.max = String(max);
  const clamped = clampInt(speed.value, 1, max, Math.min(5, max));
  if (String(clamped) !== speed.value) speed.value = String(clamped);
  if (speedOut) speedOut.textContent = String(clamped);
  const label = document.querySelector('label[for="ce-ptz-speed"]');
  if (label) label.textContent = `Tốc độ (1–${max})`;
}

function syncPresetBounds() {
  const max = currentMaxPresets;
  const badge = $('ce-ptz-presets-badge');
  if (badge) badge.textContent = `1–${max}`;
  const label = $('ce-ptz-preset-num-label');
  if (label) label.textContent = `Số điểm (1–${max})`;
  const input = $('ce-ptz-preset-num');
  if (input) input.max = String(max);
  const hint = $('ce-ptz-presets-hint');
  if (hint) {
    hint.innerHTML = `Chọn điểm 1–${max} rồi bấm <b>Gọi</b>, <b>Lưu vị trí</b> hoặc <b>Xóa</b> (nhấp đúp nút 1–${QUICK_PRESET_COUNT} để gọi nhanh).`;
  }
  syncPresetSelection(selectedPreset);
}

function syncPresetSelection(num) {
  selectedPreset = clampInt(num, 1, currentMaxPresets, 1);
  const input = $('ce-ptz-preset-num');
  if (input) input.value = String(selectedPreset);
  const container = $('ce-ptz-presets');
  if (!container) return;
  container.querySelectorAll('[data-ptz-preset]').forEach(btn => {
    const n = parseInt(btn.dataset.ptzPreset, 10);
    const active = n === selectedPreset;
    btn.classList.toggle('is-active', active);
    btn.setAttribute('aria-pressed', active ? 'true' : 'false');
  });
}

function renderSavedPresets(list) {
  const host = $('ce-ptz-saved-presets');
  if (!host) return;
  const presets = Array.isArray(list)
    ? list.filter(p => p && Number(p.index) >= 1 && Number(p.index) <= currentMaxPresets)
    : [];
  if (!presets.length) {
    host.innerHTML = '';
    host.hidden = true;
    return;
  }
  host.hidden = false;
  host.innerHTML = `
    <div class="muted" style="font-size:0.75rem;margin-bottom:5px">Điểm đặt sẵn đã lưu trên thiết bị (${presets.length}):</div>
    <div class="chip-list">
      ${presets.map(p => {
        const idx = clampInt(p.index, 1, currentMaxPresets, 1);
        const name = p.name ? ` · ${escapeHtml(p.name)}` : '';
        const active = idx === selectedPreset;
        return `<button type="button" class="chip chip-btn${active ? ' is-active' : ''}" data-ptz-preset="${idx}" data-testid="ptz-saved-preset-${idx}" aria-pressed="${active ? 'true' : 'false'}" title="Chọn điểm #${idx} (nhấp đúp để gọi ngay)">#${idx}${name}</button>`;
      }).join('')}
    </div>
  `;
}

async function refreshSavedPresets(tile) {
  if (!tile || !supportsPresetListing()) return;
  try {
    const res = await api.get('api/ptz/presets', {
      id: tile.camId,
      channel: tile.channel,
      timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    const list = Array.isArray(res) ? res : (Array.isArray(res?.presets) ? res.presets : []);
    renderSavedPresets(list);
  } catch (_) {
    if (!ctx || ctx.tile !== tile) return;
    renderSavedPresets([]);
  }
}

async function runPresetAction(code, btn) {
  const tile = ctx && ctx.tile;
  if (!tile) return;
  stop();
  const input = $('ce-ptz-preset-num');
  const presetNum = clampInt(input?.value ?? selectedPreset, 1, currentMaxPresets, 1);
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
    } else if (code === 'SetPreset' || code === 'ClearPreset') {
      refreshSavedPresets(tile);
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
      <span class="pf-group-badge" id="ce-ptz-presets-badge" data-testid="ptz-presets-range">1–${currentMaxPresets}</span>
    </header>
    <div class="pf-group-body">
      <div class="pf-row pf-row-wide">
        <div class="ptz-preset-grid" role="group" aria-label="Chọn nhanh điểm đặt sẵn 1 đến ${QUICK_PRESET_COUNT}">
          ${quickButtons}
        </div>
      </div>
      <div class="pf-row pf-row-wide" id="ce-ptz-saved-presets" data-testid="ptz-saved-presets" hidden></div>
      <div class="pf-row pf-row-wide">
        <div class="row" style="align-items:flex-end;gap:8px;flex-wrap:wrap">
          <div class="field field-sm" style="margin-bottom:0;max-width:140px">
            <label for="ce-ptz-preset-num" id="ce-ptz-preset-num-label">Số điểm (1–${currentMaxPresets})</label>
            <input type="number" id="ce-ptz-preset-num" data-testid="ptz-preset-num" min="1" max="${currentMaxPresets}" step="1" value="${selectedPreset}">
          </div>
          <button type="button" class="btn btn-primary btn-sm" data-ptz-preset-action="GotoPreset" data-testid="ptz-preset-goto">Gọi (GotoPreset)</button>
          <button type="button" class="btn btn-secondary btn-sm" data-ptz-preset-action="SetPreset" data-testid="ptz-preset-set">Lưu vị trí (SetPreset)</button>
          <button type="button" class="btn btn-ghost btn-sm" data-ptz-preset-action="ClearPreset" data-testid="ptz-preset-clear">Xóa (ClearPreset)</button>
        </div>
        <p class="muted" id="ce-ptz-presets-hint" style="margin-top:6px;font-size:0.78rem">Chọn điểm 1–${currentMaxPresets} rồi bấm <b>Gọi</b>, <b>Lưu vị trí</b> hoặc <b>Xóa</b> (nhấp đúp nút 1–${QUICK_PRESET_COUNT} để gọi nhanh).</p>
      </div>
    </div>
  `;

  panel.appendChild(section);

  const imouHost = document.createElement('div');
  imouHost.id = 'ce-ptz-imou-extras';
  imouHost.className = 'section-gap';
  panel.appendChild(imouHost);

  const degradedHost = document.createElement('div');
  degradedHost.id = 'ce-ptz-degraded';
  degradedHost.className = 'section-gap';
  panel.appendChild(degradedHost);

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
    if (Number.isFinite(raw) && raw >= 1 && raw <= currentMaxPresets) {
      selectedPreset = raw;
      section.querySelectorAll('[data-ptz-preset]').forEach(btn => {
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

function renderImouExtras(tile, data) {
  const host = $('ce-ptz-imou-extras');
  if (!host) return;
  const supTrack = !!(data && (data.supportedSmartTrack ?? data.smartTrackSupported));
  const supLens = !!(data && (data.supportedLensMask ?? data.lensMaskSupported));
  if (!supTrack && !supLens) {
    imouExtrasState = null;
    host.innerHTML = '';
    return;
  }

  imouExtrasState = {
    supportedSmartTrack: supTrack,
    supportedLensMask: supLens,
    smartTrack: !!data.smartTrack,
    lensMask: !!data.lensMask,
  };

  const trackRow = supTrack
    ? `<div class="pf-row">
        <label class="pf-toggle-row" for="ptz-imou-smarttrack">
          <input type="checkbox" id="ptz-imou-smarttrack" data-testid="ptz-imou-smarttrack" ${imouExtrasState.smartTrack ? 'checked' : ''}>
          <span class="pf-toggle-label">🎯 Theo dõi thông minh (SmartTrack)</span>
        </label>
      </div>`
    : '';

  const lensRow = supLens
    ? `<div class="pf-row">
        <label class="pf-toggle-row" for="ptz-imou-lensmask">
          <input type="checkbox" id="ptz-imou-lensmask" data-testid="ptz-imou-lensmask" ${imouExtrasState.lensMask ? 'checked' : ''}>
          <span class="pf-toggle-label">🙈 Che ống kính riêng tư (LensMask)</span>
        </label>
      </div>`
    : '';

  const tvt = isTVT();
  const tplink = isTPLink();
  const uniview = isUniview();
  const raysharp = isRaysharp();
  const tiandy = isTiandy();
  const titleText = tplink
    ? 'Riêng tư & Tự động bám theo (TP-Link Tapo / VIGI)'
    : (uniview
      ? 'Tự động bám theo (Uniview Auto-Tracking)'
      : (raysharp
        ? 'Theo dõi & Riêng tư (Raysharp PTZ)'
        : (tiandy
          ? 'Theo dõi thông minh (Tiandy SmartTrack)'
          : (tvt ? 'Theo dõi thông minh (TVT SmartTrack)' : 'Tính năng mở rộng Imou PTZ'))));
  const badgeText = tplink
    ? 'Tapo / VIGI'
    : (uniview
      ? 'Uniview PTZ'
      : (raysharp
        ? 'Raysharp PTZ'
        : (tiandy ? 'Tiandy PTZ' : (tvt ? 'TVT SmartTrack' : 'Imou Smart'))));
  const saveLabel = tplink || raysharp
    ? 'Lưu cấu hình PTZ'
    : (uniview
      ? 'Lưu Auto-Tracking'
      : ((tvt || tiandy) ? 'Lưu SmartTrack' : 'Lưu Imou PTZ'));
  const hintText = tplink
    ? 'Tự động bám theo (target_track) xoay camera theo chuyển động; Chế độ riêng tư (lens_mask) gập ống kính che hình.'
    : (uniview
      ? 'Tự động xoay camera PTZ Uniview/Uniarch bám theo đối tượng chuyển động.'
      : (raysharp
        ? 'Bật AutoHumanTrace để bám theo người hoặc kích hoạt chế độ che riêng tư ống kính.'
        : (tiandy
          ? 'Điều khiển chế độ bám theo đối tượng / riêng tư nếu mẫu camera Tiandy hỗ trợ.'
          : (tvt
            ? 'SmartTrack tự động điều khiển camera PTZ TVT bám theo đối tượng chuyển động.'
            : 'SmartTrack tự động xoay camera bám theo đối tượng chuyển động; LensMask gập ống kính vào chế độ riêng tư.'))));

  host.innerHTML = `
    <section class="pf-group" data-testid="ptz-imou-extras">
      <header class="pf-group-head">
        <h4 class="pf-group-title">${escapeHtml(titleText)}</h4>
        <span class="pf-group-badge">${escapeHtml(badgeText)}</span>
      </header>
      <div class="pf-group-body">
        ${trackRow}
        ${lensRow}
        <p class="muted pf-row pf-row-wide" style="font-size:0.78rem">${escapeHtml(hintText)}</p>
      </div>
      <div class="ivms-card-foot">
        <button type="button" class="btn btn-primary btn-sm" id="ptz-imou-save" data-testid="detail-save-imou-extras">${escapeHtml(saveLabel)}</button>
        <span class="msg" id="ptz-imou-msg" style="margin:0"></span>
      </div>
    </section>
  `;

  $('ptz-imou-save')?.addEventListener('click', () => onSaveImouExtras(tile));
}

async function onSaveImouExtras(tile) {
  if (!ctx || ctx.tile !== tile || !imouExtrasState) return;
  const btn = $('ptz-imou-save');
  const payload = {
    id: tile.camId,
    channel: tile.channel,
    timeoutSeconds: store.timeoutSec(),
  };
  if (imouExtrasState.supportedSmartTrack) {
    payload.smartTrack = !!$('ptz-imou-smarttrack')?.checked;
  }
  if (imouExtrasState.supportedLensMask) {
    payload.lensMask = !!$('ptz-imou-lensmask')?.checked;
  }
  setBusy(btn, true, 'Đang lưu...');
  setImouMsg('');
  try {
    const res = await api.post('api/ptz/imou-extras', payload);
    if (!ctx || ctx.tile !== tile) return;
    const next = (res && (res.imouExtras || res.extras || res)) || {};
    renderImouExtras(tile, {
      supportedSmartTrack: next.supportedSmartTrack ?? next.smartTrackSupported ?? imouExtrasState.supportedSmartTrack,
      supportedLensMask: next.supportedLensMask ?? next.lensMaskSupported ?? imouExtrasState.supportedLensMask,
      smartTrack: next.smartTrack !== undefined ? !!next.smartTrack : !!payload.smartTrack,
      lensMask: next.lensMask !== undefined ? !!next.lensMask : !!payload.lensMask,
    });
    const okText = isDahua() ? 'Đã lưu cấu hình Imou PTZ.' : 'Đã lưu cấu hình PTZ mở rộng.';
    setImouMsg(okText, 'ok');
    showToast(okText, 'ok');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    const errPrefix = isDahua() ? 'Lỗi lưu Imou PTZ: ' : 'Lỗi lưu cấu hình PTZ mở rộng: ';
    if (isDegradedErr(e)) {
      setImouMsg(isAuthorityErr(e) ? 'Tài khoản không đủ quyền thay đổi mục này (HTTP 403).' : 'Thiết bị không hỗ trợ thay đổi mục này (HTTP 501).', 'warn');
    } else {
      setImouMsg(errPrefix + e.message, 'err');
      showToast(errPrefix + e.message, 'err');
    }
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function sendPtz(code, start) {
  const tile = ctx && ctx.tile;
  if (!tile) return;
  const maxSpd = currentMaxSpeed;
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
    if (start) {
      if (isDegradedErr(e)) {
        setMsg(isAuthorityErr(e) ? 'Tài khoản không đủ quyền điều khiển PTZ (HTTP 403).' : 'Camera không có cơ cấu PTZ hoặc không hỗ trợ lệnh này (HTTP 501).', 'warn');
      } else {
        setMsg(`Lỗi PTZ: ${e.message} (camera này có cơ cấu PTZ không?)`, 'err');
      }
    }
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

export async function load(tileArg) {
  const tile = tileArg || (ctx && ctx.tile);
  currentMaxSpeed = defaultMaxSpeed();
  currentMaxPresets = defaultMaxPresets();
  imouExtrasState = null;

  ensurePresetsUi();
  syncVendorButtons();
  syncSpeedBounds();
  syncPresetBounds();
  renderSavedPresets([]);
  if ($('ce-ptz-imou-extras')) $('ce-ptz-imou-extras').innerHTML = '';
  if ($('ce-ptz-degraded')) $('ce-ptz-degraded').innerHTML = '';
  setMsg('');

  if (isSeetong()) {
    syncPresetsVisibility(false);
    if (!tile) return;
    try {
      const cap = await api.get('api/capabilities', { id: tile.camId, timeoutSeconds: store.timeoutSec() });
      if (!ctx || ctx.tile !== tile) return;
      if (cap && typeof cap === 'object' && cap.supported !== false) {
        if (Number(cap.maxPTZSpeed) >= 1 && Number(cap.maxPTZSpeed) <= 16) {
          currentMaxSpeed = Number(cap.maxPTZSpeed);
          syncSpeedBounds();
        }
        if (cap.ptzSupported !== false && Number(cap.maxPresets) >= 1 && Number(cap.maxPresets) <= 300) {
          currentMaxPresets = Number(cap.maxPresets);
          syncPresetBounds();
          syncPresetsVisibility(true);
        }
      }
    } catch (_) { /* keep directional PTZ controls ready without presets */ }
    return;
  }

  syncPresetsVisibility(true);
  if (!tile || !supportsPresetListing()) return;

  const params = {
    id: tile.camId,
    channel: tile.channel,
    timeoutSeconds: store.timeoutSec(),
  };

  const reqs = [
    api.get('api/capabilities', { id: tile.camId, timeoutSeconds: store.timeoutSec() }),
    api.get('api/ptz/presets', params),
  ];
  if (isDahua()) {
    reqs.push(api.get('api/ptz/imou-extras', params));
  }

  const [capRes, presetsRes, dahuaImouRes] = await Promise.allSettled(reqs);
  if (!ctx || ctx.tile !== tile) return;

  let cap = null;
  if (capRes.status === 'fulfilled' && capRes.value && typeof capRes.value === 'object') {
    cap = capRes.value;
    if (Number(cap.maxPTZSpeed) >= 1 && Number(cap.maxPTZSpeed) <= 16) {
      currentMaxSpeed = Number(cap.maxPTZSpeed);
      syncSpeedBounds();
    }
    if (Number(cap.maxPresets) >= 1 && Number(cap.maxPresets) <= 300) {
      currentMaxPresets = Number(cap.maxPresets);
      syncPresetBounds();
    } else if (cap.maxPresets === 0) {
      syncPresetsVisibility(false);
    }
  }

  if (presetsRes.status === 'fulfilled' && presetsRes.value) {
    if (presetsRes.value.supported === false) {
      syncPresetsVisibility(false);
    } else {
      const list = Array.isArray(presetsRes.value)
        ? presetsRes.value
        : (Array.isArray(presetsRes.value.presets) ? presetsRes.value.presets : []);
      renderSavedPresets(list);
    }
  } else if (presetsRes.status === 'rejected' && isDegradedErr(presetsRes.reason)) {
    const authDenied = isAuthorityErr(presetsRes.reason);
    if (!authDenied) syncPresetsVisibility(false);
    const degradedEl = $('ce-ptz-degraded');
    if (degradedEl) {
      degradedEl.innerHTML = degradedBannerHtml('PTZ & Điểm đặt sẵn', authDenied ? 'authority' : 'unsupported', 'ptz-degraded-notice');
    }
  } else if (cap && cap.ptzSupported === false) {
    syncPresetsVisibility(false);
    const degradedEl = $('ce-ptz-degraded');
    if (degradedEl) {
      degradedEl.innerHTML = degradedBannerHtml('PTZ & Điểm đặt sẵn', 'unsupported', 'ptz-degraded-notice');
    }
  }

  if (dahuaImouRes && dahuaImouRes.status === 'fulfilled' && dahuaImouRes.value && typeof dahuaImouRes.value === 'object') {
    renderImouExtras(tile, dahuaImouRes.value);
  } else if (supportsOptionalImouExtras() && (cap?.supportsImouSmartTrack !== false || cap?.supportsImouLensMask === true)) {
    // Optional SmartTrack / LensMask via /api/ptz/imou-extras (NEVER called on Xiongmai/ONVIF or when capabilities reports false).
    try {
      const extras = await api.get('api/ptz/imou-extras', params);
      if (!ctx || ctx.tile !== tile) return;
      if (extras && typeof extras === 'object') {
        renderImouExtras(tile, extras);
      }
    } catch (_) { /* optional extras; hide cleanly on 403/501 */ }
  }
}

export function reset() {
  stop();
  selectedPreset = 1;
  currentMaxSpeed = defaultMaxSpeed();
  currentMaxPresets = defaultMaxPresets();
  imouExtrasState = null;
  syncVendorButtons();
  syncPresetsVisibility(!isSeetong());
  syncSpeedBounds();
  syncPresetBounds();
  renderSavedPresets([]);
  if ($('ce-ptz-imou-extras')) $('ce-ptz-imou-extras').innerHTML = '';
  if ($('ce-ptz-degraded')) $('ce-ptz-degraded').innerHTML = '';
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
          syncVendorButtons();
          syncPresetsVisibility(presetsSupported);
          syncSpeedBounds();
          syncPresetBounds();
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
