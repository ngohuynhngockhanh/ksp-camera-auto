/**
 * Camera Detail — Tên & OSD tab (#ce-panel-osd):
 * - Hikvision / EZVIZ (Port 8000): Full OSD (Channel Name + coords, Date/Time
 *   format/12h/weekday/coords, EZVIZ Logo Watermark toggle when supported) via
 *   GET/POST api/osd-config, plus 4-Zone Privacy Mask via GET/POST api/privacy-mask.
 * - Dahua / KBVision / Imou (DVRIP :37777): Full OSD Position/Format + Digital
 *   Watermark (watermarkEnabled, watermarkText) via GET/POST api/osd-config +
 *   4-Zone Privacy Mask via GET/POST api/privacy-mask, with graceful fallback to
 *   legacy GET api/channel-info + POST api/channel-name + POST api/osd.
 * - Seetong / Topsee (TCP :8091): Full Time/Title OSD via GET/POST
 *   api/osd-config + 4-Zone Privacy Mask (704×576 normalized) via GET/POST
 *   api/privacy-mask, hiding unsupported Hikvision logo & Dahua watermark.
 * - TVT / Secuvision (NVMS-9000 XML + ONVIF), Xiongmai / XMEye (Sofia/CGI),
 *   Tiandy, Raysharp, Uniview / Uniarch, TP-Link VIGI / Tapo, & Generic ONVIF:
 *   Full OSD (pos, time format, watermark/logo when supported) via GET/POST
 *   api/osd-config + Privacy Mask via GET/POST api/privacy-mask (gracefully
 *   handled on HTTP 403/501).
 */
import { api } from '../../core/api.js';
import { buildApiUrl } from '../../core/url.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { isSuiteVendor, isAuthorityErr, isDegradedErr, degradedBannerHtml } from '../../core/vendors.js';

const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);

const OSD_DATE_FORMATS = [
  [0, 'YYYY-MM-DD (Năm-Tháng-Ngày)'],
  [1, 'MM-DD-YYYY (Tháng-Ngày-Năm)'],
  [2, 'YYYY年MM月DD日'],
  [3, 'MM月DD日YYYY年'],
  [4, 'DD-MM-YYYY (Ngày-Tháng-Năm)'],
  [5, 'DD/MM/YYYY'],
  [6, 'MM/DD/YYYY'],
  [7, 'YYYY/MM/DD'],
];

const OSD_ATTRIB_OPTIONS = [
  [1, 'Trong suốt, nhấp nháy'],
  [2, 'Trong suốt, không nhấp nháy'],
  [3, 'Nền đục, nhấp nháy'],
  [4, 'Nền đục, không nhấp nháy'],
];

const COMMON_ASPECT_RATIOS = [
  [16, 9],
  [4, 3],
  [5, 4],
  [16, 10],
  [3, 2],
  [1, 1],
  [9, 16],
  [3, 4],
  [4, 5],
  [2, 3],
  [21, 9],
  [32, 9],
];

let ctx = null;
let fullOsdMode = false;
let fullOsdState = null;
let osdCoordMaxX = 704;
let osdCoordMaxY = 576;
let privacyState = null;
let cleanupPrivacyDrag = null;
let postSaveSnapTimer = null;
let privacySnapGen = 0;
let lastPrivacySnapTs = 0;
let privacyBgPrefs = null;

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

function supportsFullOsd() {
  return isHikvision() || isDahua() || isSeetong() || isTVT() || isXiongmai() || isSuiteVendor(vendorLower());
}

function usesDegradedOsdNotice() {
  return isTVT() || isXiongmai() || isSuiteVendor(vendorLower());
}

function isAuthorityDeniedErr(err) {
  if (isAuthorityErr(err)) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return m.includes('ret=107');
}

function clampInt(v, min, max, fallback = min) {
  const n = parseInt(v, 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function setMsg(text, cls) {
  const el = $('ce-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function setPmMsg(text, cls) {
  const el = $('ce-pm-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function ensurePrivacyWrap() {
  let wrap = $('ce-hik-privacy-wrap');
  if (!wrap) {
    const panel = $('ce-panel-osd');
    if (!panel) return null;
    wrap = document.createElement('div');
    wrap.id = 'ce-hik-privacy-wrap';
    wrap.className = 'section-gap';
    panel.appendChild(wrap);
  }
  return wrap;
}

function detachPrivacyDrag() {
  if (postSaveSnapTimer) {
    clearTimeout(postSaveSnapTimer);
    postSaveSnapTimer = null;
  }
  if (cleanupPrivacyDrag) {
    cleanupPrivacyDrag();
    cleanupPrivacyDrag = null;
  }
}

function clearPrivacyWrap() {
  detachPrivacyDrag();
  const wrap = $('ce-hik-privacy-wrap');
  if (wrap) wrap.innerHTML = '';
}

function buildSelectOpts(list, current) {
  const cur = Number.isFinite(Number(current)) ? Number(current) : list[0][0];
  const opts = [...list];
  if (!opts.some(([v]) => v === cur)) opts.push([cur, `Kiểu ${cur}`]);
  return opts
    .map(([v, label]) => `<option value="${v}" ${v === cur ? 'selected' : ''}>${escapeHtml(label)}</option>`)
    .join('');
}

function renderFullOsd(osd) {
  const nameInput = $('ce-name');
  const osdFields = $('ce-osd-fields');
  const osdHint = $('ce-osd-hint');
  if (!nameInput || !osdFields || !osdHint) return;

  fullOsdMode = true;
  fullOsdState = osd || {};
  nameInput.value = fullOsdState.channelName || '';
  osdHint.textContent = '';

  const dahua = isDahua();
  const rawMaxX = Number(fullOsdState.canvasW) > 0
    ? Number(fullOsdState.canvasW)
    : ((Number(fullOsdState.nameX) > 704 || Number(fullOsdState.osdX) > 704) ? 8192 : 704);
  const rawMaxY = Number(fullOsdState.canvasH) > 0
    ? Number(fullOsdState.canvasH)
    : ((Number(fullOsdState.nameY) > 576 || Number(fullOsdState.osdY) > 576) ? 8192 : 576);
  osdCoordMaxX = rawMaxX;
  osdCoordMaxY = rawMaxY;

  const showName = !!fullOsdState.showName;
  const nameX = clampInt(fullOsdState.nameX, 0, osdCoordMaxX, 0);
  const nameY = clampInt(fullOsdState.nameY, 0, osdCoordMaxY, 0);
  const showDateTime = !!fullOsdState.showDateTime;
  const osdX = clampInt(fullOsdState.osdX, 0, osdCoordMaxX, 0);
  const osdY = clampInt(fullOsdState.osdY, 0, osdCoordMaxY, 0);
  const osdType = clampInt(fullOsdState.osdType, 0, 15, 0);
  const showWeek = !!fullOsdState.showWeek;
  const hour12 = !!fullOsdState.hour12;
  const osdAttrib = clampInt(fullOsdState.osdAttrib, 1, 4, 4);
  const logo = fullOsdState.logoOverlay || {};

  const showWatermark = isSeetong()
    ? fullOsdState.watermarkSupported === true
    : (fullOsdState.watermarkSupported === false
      ? false
      : (dahua || fullOsdState.watermarkSupported === true || fullOsdState.watermarkEnabled !== undefined || Boolean(fullOsdState.watermarkText)));
  const wmEnabled = !!fullOsdState.watermarkEnabled;
  const wmText = fullOsdState.watermarkText || '';

  const logoTitle = isTVT()
    ? 'Logo Watermark (TVT)'
    : ((isXiongmai() || isSuiteVendor(vendorLower())) ? 'Logo Watermark' : 'Logo Watermark "EZVIZ"');
  const logoLabel = (isTVT() || isXiongmai() || isSuiteVendor(vendorLower()))
    ? 'Hiện Logo Watermark trên hình'
    : 'Hiện Logo Watermark "EZVIZ" trên hình';
  const logoHint = (isTVT() || isXiongmai() || isSuiteVendor(vendorLower()))
    ? 'Tắt tùy chọn này để ẩn logo watermark góc màn hình.'
    : 'Tắt tùy chọn này để xóa chữ/logo EZVIZ góc màn hình.';

  const logoSection = logo.supported ? `
    <section class="pf-group" data-testid="hik-osd-logo">
      <header class="pf-group-head">
        <h4 class="pf-group-title">${escapeHtml(logoTitle)}</h4>
        <span class="pf-group-badge" id="ce-hik-logo-badge">${logo.enabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide">
          <label class="pf-toggle-row" for="ce-hik-logo-enable">
            <input type="checkbox" id="ce-hik-logo-enable" data-testid="hik-logo-enable" ${logo.enabled ? 'checked' : ''}>
            <span class="pf-toggle-label">${escapeHtml(logoLabel)}</span>
          </label>
          <p class="muted" style="margin-top:6px;font-size:0.78rem">
            ${escapeHtml(logoHint)}${
              (logo.width || logo.height)
                ? ` Vị trí hiện tại: X=${clampInt(logo.x, 0, 4096, 0)}, Y=${clampInt(logo.y, 0, 4096, 0)} (${clampInt(logo.width, 0, 4096, 0)}×${clampInt(logo.height, 0, 4096, 0)}).`
                : ''
            }
          </p>
        </div>
      </div>
    </section>
  ` : '';

  const watermarkSection = showWatermark ? `
    <section class="pf-group" data-testid="dahua-osd-watermark">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Watermark chống giả mạo (Video Watermark)</h4>
        <span class="pf-group-badge" id="ce-wm-badge">${wmEnabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row">
          <label class="pf-toggle-row" for="ce-wm-enable">
            <input type="checkbox" id="ce-wm-enable" data-testid="osd-watermark-enable" ${wmEnabled ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật Watermark kỹ thuật số chống chỉnh sửa video</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-osd-dep="watermark">
          <label for="ce-wm-text">Chuỗi Watermark (tối đa 64 ký tự)</label>
          <input type="text" id="ce-wm-text" data-testid="osd-watermark-text" maxlength="64" value="${escapeHtml(wmText)}" placeholder="DigitalCCTV">
        </div>
      </div>
    </section>
  ` : '';

  const coordBadge = `Tọa độ ${osdCoordMaxX}×${osdCoordMaxY}`;

  osdFields.innerHTML = `
    <section class="pf-group" data-testid="hik-osd-name">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Hiển thị Tên kênh</h4>
        <span class="pf-group-badge">${coordBadge}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide">
          <label class="pf-toggle-row" for="ce-hik-show-name">
            <input type="checkbox" id="ce-hik-show-name" data-testid="hik-show-name" ${showName ? 'checked' : ''}>
            <span class="pf-toggle-label">Hiện Tên kênh trên hình</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-osd-dep="name">
          <label for="ce-hik-name-x">Vị trí X (0–${osdCoordMaxX})</label>
          <div class="pf-num-unit">
            <input type="number" id="ce-hik-name-x" data-testid="hik-name-x" min="0" max="${osdCoordMaxX}" step="1" value="${nameX}">
            <span class="pf-unit">px</span>
          </div>
        </div>
        <div class="field field-sm pf-row" data-osd-dep="name">
          <label for="ce-hik-name-y">Vị trí Y (0–${osdCoordMaxY})</label>
          <div class="pf-num-unit">
            <input type="number" id="ce-hik-name-y" data-testid="hik-name-y" min="0" max="${osdCoordMaxY}" step="1" value="${nameY}">
            <span class="pf-unit">px</span>
          </div>
        </div>
      </div>
    </section>

    <section class="pf-group" data-testid="hik-osd-datetime">
      <header class="pf-group-head">
        <h4 class="pf-group-title">OSD Ngày giờ</h4>
        <span class="pf-group-badge">${coordBadge}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide">
          <label class="pf-toggle-row" for="ce-hik-show-dt">
            <input type="checkbox" id="ce-hik-show-dt" data-testid="hik-show-datetime" ${showDateTime ? 'checked' : ''}>
            <span class="pf-toggle-label">Hiện Ngày giờ trên hình</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-osd-dep="dt">
          <label for="ce-hik-osd-type">Định dạng ngày</label>
          <select id="ce-hik-osd-type" data-testid="hik-osd-type">
            ${buildSelectOpts(OSD_DATE_FORMATS, osdType)}
          </select>
        </div>
        <div class="field field-sm pf-row" data-osd-dep="dt">
          <label for="ce-hik-osd-attrib">Kiểu nền OSD</label>
          <select id="ce-hik-osd-attrib" data-testid="hik-osd-attrib">
            ${buildSelectOpts(OSD_ATTRIB_OPTIONS, osdAttrib)}
          </select>
        </div>
        <div class="pf-row" data-osd-dep="dt">
          <label class="pf-toggle-row" for="ce-hik-show-week">
            <input type="checkbox" id="ce-hik-show-week" data-testid="hik-show-week" ${showWeek ? 'checked' : ''}>
            <span class="pf-toggle-label">Hiện thứ trong tuần</span>
          </label>
        </div>
        <div class="pf-row" data-osd-dep="dt">
          <label class="pf-toggle-row" for="ce-hik-hour12">
            <input type="checkbox" id="ce-hik-hour12" data-testid="hik-hour12" ${hour12 ? 'checked' : ''}>
            <span class="pf-toggle-label">Định dạng 12 giờ (AM/PM)</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-osd-dep="dt">
          <label for="ce-hik-osd-x">Vị trí X (0–${osdCoordMaxX})</label>
          <div class="pf-num-unit">
            <input type="number" id="ce-hik-osd-x" data-testid="hik-osd-x" min="0" max="${osdCoordMaxX}" step="1" value="${osdX}">
            <span class="pf-unit">px</span>
          </div>
        </div>
        <div class="field field-sm pf-row" data-osd-dep="dt">
          <label for="ce-hik-osd-y">Vị trí Y (0–${osdCoordMaxY})</label>
          <div class="pf-num-unit">
            <input type="number" id="ce-hik-osd-y" data-testid="hik-osd-y" min="0" max="${osdCoordMaxY}" step="1" value="${osdY}">
            <span class="pf-unit">px</span>
          </div>
        </div>
      </div>
    </section>

    ${watermarkSection}
    ${logoSection}
  `;

  const syncOsdDimming = () => {
    const nameOn = !!$('ce-hik-show-name')?.checked;
    const dtOn = !!$('ce-hik-show-dt')?.checked;
    const wmOn = !!$('ce-wm-enable')?.checked;
    osdFields.querySelectorAll('[data-osd-dep="name"]').forEach(el => el.classList.toggle('is-dimmed', !nameOn));
    osdFields.querySelectorAll('[data-osd-dep="dt"]').forEach(el => el.classList.toggle('is-dimmed', !dtOn));
    osdFields.querySelectorAll('[data-osd-dep="watermark"]').forEach(el => el.classList.toggle('is-dimmed', !wmOn));
  };
  syncOsdDimming();
  $('ce-hik-show-name')?.addEventListener('change', syncOsdDimming);
  $('ce-hik-show-dt')?.addEventListener('change', syncOsdDimming);
  $('ce-wm-enable')?.addEventListener('change', ev => {
    const badge = $('ce-wm-badge');
    if (badge) badge.textContent = ev.currentTarget.checked ? 'Đang BẬT' : 'Đang TẮT';
    syncOsdDimming();
  });
  $('ce-hik-logo-enable')?.addEventListener('change', ev => {
    const badge = $('ce-hik-logo-badge');
    if (badge) badge.textContent = ev.currentTarget.checked ? 'Đang BẬT' : 'Đang TẮT';
  });
}

function nextPrivacySnapTs() {
  const now = Date.now();
  lastPrivacySnapTs = now > lastPrivacySnapTs ? now : lastPrivacySnapTs + 1;
  return lastPrivacySnapTs;
}

function gcdInt(a, b) {
  let x = Math.abs(Math.round(a));
  let y = Math.abs(Math.round(b));
  while (y !== 0) {
    const t = x % y;
    x = y;
    y = t;
  }
  return x || 1;
}

function formatAspectRatioLabel(w, h) {
  if (!(w > 0) || !(h > 0)) return '16:9';
  const actual = w / h;
  let best = null;
  let bestErr = Infinity;
  for (const [rw, rh] of COMMON_ASPECT_RATIOS) {
    const target = rw / rh;
    const err = Math.abs(actual - target) / target;
    if (err <= 0.025 && err < bestErr) {
      bestErr = err;
      best = `${rw}:${rh}`;
    }
  }
  if (best) return best;
  const g = gcdInt(w, h);
  return `${Math.round(w / g)}:${Math.round(h / g)}`;
}

function formatPrivacyRatioBadge(w, h) {
  return `${formatAspectRatioLabel(w, h)} · ${Math.round(w)}×${Math.round(h)}`;
}

function resolvePrivacySeedDims(tile, pm, canvasW, canvasH) {
  if (
    privacyBgPrefs &&
    privacyBgPrefs.camId === tile.camId &&
    privacyBgPrefs.channel === tile.channel &&
    privacyBgPrefs.naturalWidth > 0 &&
    privacyBgPrefs.naturalHeight > 0
  ) {
    return { w: privacyBgPrefs.naturalWidth, h: privacyBgPrefs.naturalHeight, exact: true };
  }
  const dev = ctx?.cam?.() || null;
  const candidates = [
    [tile?.width, tile?.height],
    [pm?.width, pm?.height],
    [dev?.width, dev?.height],
  ];
  for (const [rw, rh] of candidates) {
    const w = Number(rw);
    const h = Number(rh);
    if (Number.isFinite(w) && Number.isFinite(h) && w > 0 && h > 0) {
      return { w: Math.round(w), h: Math.round(h), exact: true };
    }
  }
  if (canvasW > 0 && canvasH > 0) {
    return { w: canvasW, h: canvasH, exact: false };
  }
  return { w: 16, h: 9, exact: false };
}

function minZoneSize(canvasW, canvasH) {
  return {
    minW: Math.min(canvasW, Math.max(16, Math.round(canvasW * 0.03))),
    minH: Math.min(canvasH, Math.max(16, Math.round(canvasH * 0.03))),
  };
}

function clampFloat(v, min, max) {
  if (!Number.isFinite(v)) return min;
  return Math.max(min, Math.min(max, v));
}

function normalizeZone(z, canvasW, canvasH) {
  const x = clampInt(z?.x, 0, Math.max(0, canvasW - 1), 0);
  const y = clampInt(z?.y, 0, Math.max(0, canvasH - 1), 0);
  const w = clampInt(z?.w, 0, canvasW - x, 0);
  const h = clampInt(z?.h, 0, canvasH - y, 0);
  return { x, y, w, h };
}

function rectOverlapArea(a, b) {
  const ox = Math.max(0, Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x));
  const oy = Math.max(0, Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y));
  return ox * oy;
}

function pickSmartDefaultZone(state) {
  const { canvasW, canvasH, zones } = state;
  const { minW, minH } = minZoneSize(canvasW, canvasH);
  const w = Math.min(canvasW, Math.max(minW, Math.round(canvasW * 0.22)));
  const h = Math.min(canvasH, Math.max(minH, Math.round(canvasH * 0.20)));
  const maxX = Math.max(0, canvasW - w);
  const maxY = Math.max(0, canvasH - h);
  const slots = [
    [0.08, 0.10],
    [0.68, 0.10],
    [0.08, 0.68],
    [0.68, 0.68],
    [0.39, 0.10],
    [0.39, 0.68],
    [0.39, 0.40],
    [0.20, 0.28],
    [0.54, 0.36],
  ];
  let best = null;
  let bestOverlap = Infinity;
  for (const [fx, fy] of slots) {
    const cand = {
      x: clampInt(Math.round(canvasW * fx), 0, maxX, 0),
      y: clampInt(Math.round(canvasH * fy), 0, maxY, 0),
      w,
      h,
    };
    let overlap = 0;
    for (const z of zones) {
      overlap += rectOverlapArea(cand, normalizeZone(z, canvasW, canvasH));
    }
    if (overlap === 0) return cand;
    if (overlap < bestOverlap) {
      bestOverlap = overlap;
      best = cand;
    }
  }
  const idx = zones.length;
  return best || {
    x: clampInt(Math.round(canvasW * 0.07) + idx * Math.round(canvasW * 0.12), 0, maxX, 0),
    y: clampInt(Math.round(canvasH * 0.08) + idx * Math.round(canvasH * 0.10), 0, maxY, 0),
    w,
    h,
  };
}

function applyBoxGeometry(boxEl, zone, canvasW, canvasH, idx) {
  if (!boxEl) return;
  const nz = normalizeZone(zone, canvasW, canvasH);
  const visible = nz.w > 0 && nz.h > 0;
  boxEl.hidden = !visible;
  if (!visible) return;
  boxEl.style.left = `${((nz.x / canvasW) * 100).toFixed(3)}%`;
  boxEl.style.top = `${((nz.y / canvasH) * 100).toFixed(3)}%`;
  boxEl.style.width = `${((nz.w / canvasW) * 100).toFixed(3)}%`;
  boxEl.style.height = `${((nz.h / canvasH) * 100).toFixed(3)}%`;
  boxEl.setAttribute('aria-label', `Vùng che #${idx + 1}: X=${nz.x}, Y=${nz.y}, ${nz.w}×${nz.h}`);
}

function renderPrivacyOverlayHtml(state) {
  const { canvasW, canvasH, zones, maxZones } = state;
  const boxes = zones.map((z, i) => {
    const nz = normalizeZone(z, canvasW, canvasH);
    const hiddenAttr = (nz.w <= 0 || nz.h <= 0) ? ' hidden' : '';
    const left = ((nz.x / canvasW) * 100).toFixed(3);
    const top = ((nz.y / canvasH) * 100).toFixed(3);
    const width = ((nz.w / canvasW) * 100).toFixed(3);
    const height = ((nz.h / canvasH) * 100).toFixed(3);
    return `
      <div class="pm-box" data-zone-idx="${i}" data-testid="hik-pm-box-${i}" style="left:${left}%;top:${top}%;width:${width}%;height:${height}%" aria-label="Vùng che #${i + 1}: X=${nz.x}, Y=${nz.y}, ${nz.w}×${nz.h}"${hiddenAttr}>
        <div class="pm-box-bar">
          <span class="pm-box-label">#${i + 1}</span>
          <button type="button" class="pm-box-del" data-pm-del="${i}" data-testid="hik-pm-box-del-${i}" title="Xóa vùng ${i + 1}" aria-label="Xóa vùng ${i + 1}">✕</button>
        </div>
        <span class="pm-handle pm-handle-nw" data-handle="nw" data-testid="hik-pm-handle-${i}-nw" aria-label="Chỉnh góc trên trái vùng ${i + 1}"></span>
        <span class="pm-handle pm-handle-ne" data-handle="ne" data-testid="hik-pm-handle-${i}-ne" aria-label="Chỉnh góc trên phải vùng ${i + 1}"></span>
        <span class="pm-handle pm-handle-sw" data-handle="sw" data-testid="hik-pm-handle-${i}-sw" aria-label="Chỉnh góc dưới trái vùng ${i + 1}"></span>
        <span class="pm-handle pm-handle-se" data-handle="se" data-testid="hik-pm-handle-${i}-se" aria-label="Chỉnh góc dưới phải vùng ${i + 1}"></span>
      </div>`;
  }).join('');

  const emptyHint = zones.length
    ? ''
    : `<div class="pm-empty-hint" aria-hidden="true">Kéo trên ảnh để vẽ vùng che (tối đa ${maxZones} vùng)</div>`;

  return `${boxes}${emptyHint}<div class="pm-draft-box" id="ce-pm-draft" data-testid="hik-pm-draft" hidden></div>`;
}

function renderPrivacyTableRowsHtml(state) {
  const { canvasW, canvasH, zones, maxZones } = state;
  if (!zones.length) {
    return `<tr><td colspan="6" class="empty-hint">Chưa có vùng che riêng tư. Kéo trực tiếp trên ảnh hoặc bấm "+ Thêm vùng" để tạo (tối đa ${maxZones} vùng).</td></tr>`;
  }
  return zones.map((z, i) => `
    <tr data-pm-row="${i}">
      <td class="mono"><b>#${i + 1}</b></td>
      <td><input type="number" class="pm-coord pm-x" data-pm-idx="${i}" data-pm-field="x" min="0" max="${canvasW}" value="${z.x}" aria-label="Vùng ${i + 1} X"></td>
      <td><input type="number" class="pm-coord pm-y" data-pm-idx="${i}" data-pm-field="y" min="0" max="${canvasH}" value="${z.y}" aria-label="Vùng ${i + 1} Y"></td>
      <td><input type="number" class="pm-coord pm-w" data-pm-idx="${i}" data-pm-field="w" min="0" max="${canvasW}" value="${z.w}" aria-label="Vùng ${i + 1} Rộng"></td>
      <td><input type="number" class="pm-coord pm-h" data-pm-idx="${i}" data-pm-field="h" min="0" max="${canvasH}" value="${z.h}" aria-label="Vùng ${i + 1} Cao"></td>
      <td><button type="button" class="btn btn-xs btn-ghost pm-del" data-pm-del="${i}" title="Xóa vùng ${i + 1}" aria-label="Xóa vùng ${i + 1}">✕</button></td>
    </tr>`).join('');
}

function renderPrivacyMask(tile, pm, opts = {}) {
  const wrap = ensurePrivacyWrap();
  if (!wrap) return;
  detachPrivacyDrag();
  if (pm && pm.supported === false) {
    privacyState = null;
    wrap.innerHTML = '';
    return;
  }

  const canvasW = clampInt(pm?.canvasW, 64, 65535, 704);
  const canvasH = clampInt(pm?.canvasH, 64, 65535, 576);
  const maxZones = clampInt(pm?.maxZones, 1, 16, 4);
  const rawZones = Array.isArray(pm?.zones) ? pm.zones : [];
  privacyState = {
    enabled: !!pm?.enabled,
    canvasW,
    canvasH,
    maxZones,
    zones: rawZones.slice(0, maxZones).map(z => normalizeZone(z, canvasW, canvasH)),
  };

  const st = privacyState;
  const seedDims = resolvePrivacySeedDims(tile, pm, canvasW, canvasH);
  const seedAspect = `${seedDims.w} / ${seedDims.h}`;
  const initialRatioText = seedDims.exact
    ? formatPrivacyRatioBadge(seedDims.w, seedDims.h)
    : formatAspectRatioLabel(seedDims.w, seedDims.h);
  let bgHidden = !!(
    privacyBgPrefs &&
    privacyBgPrefs.camId === tile.camId &&
    privacyBgPrefs.channel === tile.channel &&
    privacyBgPrefs.hidden
  );

  wrap.innerHTML = `
    <section class="pf-group" data-testid="hik-privacy-mask">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Che vùng riêng tư (Privacy Mask)</h4>
        <div class="pm-head-badges">
          <span class="badge ${st.enabled ? 'ok' : ''}" id="ce-pm-status-badge">${st.enabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
          <span class="pf-group-badge" id="ce-pm-count-badge">${st.zones.length}/${st.maxZones} vùng · ${st.canvasW}×${st.canvasH}</span>
        </div>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide">
          <label class="pf-toggle-row" for="ce-pm-enable">
            <input type="checkbox" id="ce-pm-enable" data-testid="hik-pm-enable" ${st.enabled ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật che vùng riêng tư trên hình</span>
          </label>
        </div>

        <div class="pf-row pf-row-wide pm-editor-stack">
          <div class="pm-stage-block">
            <div class="ai-section-head pm-stage-head">
              <span class="pm-stage-title">Bố cục vùng che trực quan</span>
              <div class="pm-stage-badges">
                <span class="badge pm-ratio-badge" id="ce-pm-ratio" data-testid="hik-pm-ratio">${escapeHtml(initialRatioText)}</span>
              </div>
            </div>
            <div class="row pm-toolbar">
              <button type="button" class="btn btn-secondary btn-sm" id="ce-pm-add" data-testid="hik-pm-add" ${st.zones.length >= st.maxZones ? 'disabled' : ''}>+ Thêm vùng</button>
              <span class="pm-toolbar-sep" aria-hidden="true"></span>
              <button type="button" class="btn btn-sm btn-ghost" id="ce-pm-snap-refresh" data-testid="hik-pm-snap-refresh">Chụp lại ảnh nền</button>
              <button type="button" class="btn btn-sm btn-ghost${bgHidden ? '' : ' is-active'}" id="ce-pm-bg-toggle" data-testid="hik-pm-bg-toggle" aria-pressed="${bgHidden ? 'false' : 'true'}" title="${bgHidden ? 'Hiện lại ảnh nền camera' : 'Ẩn ảnh nền để xem khung thuần'}">Ảnh nền</button>
            </div>
            <p class="pm-stage-instructions">Kéo thả để di chuyển · Kéo 4 góc để chỉnh kích thước · Kéo trên vùng trống để vẽ thêm vùng che</p>
            <div class="pm-stage-wrap" id="ce-pm-preview-host">
              <div class="pm-stage is-bg-loading${bgHidden ? ' is-bg-hidden' : ''}${st.enabled ? '' : ' is-mask-disabled'}" id="ce-pm-preview" data-testid="hik-pm-preview" style="aspect-ratio:${seedAspect}">
                <img class="pm-stage-bg" id="ce-pm-bg" data-testid="hik-pm-bg" alt="Ảnh nền camera để căn vùng che riêng tư" draggable="false">
                <div class="pm-overlay${st.zones.length >= st.maxZones ? ' is-max-zones' : ''}" id="ce-pm-overlay" data-testid="hik-pm-overlay">
                  ${renderPrivacyOverlayHtml(st)}
                </div>
                <span class="pm-loading-pill" aria-hidden="true">Đang chụp ảnh nền…</span>
              </div>
              <div class="pm-bg-hint" id="ce-pm-bg-hint" data-testid="hik-pm-bg-hint" role="status" aria-live="polite"></div>
            </div>
          </div>

          <div class="pm-table-block">
            <div class="table-wrap pm-table-wrap">
              <table class="mini-table privacy-mask-table">
                <thead>
                  <tr><th>Vùng</th><th>X</th><th>Y</th><th>Rộng (W)</th><th>Cao (H)</th><th></th></tr>
                </thead>
                <tbody id="ce-pm-tbody">${renderPrivacyTableRowsHtml(st)}</tbody>
              </table>
            </div>
            <p class="muted pm-coord-note">Hệ tọa độ chuẩn <code>${st.canvasW}×${st.canvasH}</code> (X+W ≤ ${st.canvasW}, Y+H ≤ ${st.canvasH}).</p>
          </div>
        </div>

        <div class="pf-row pf-row-wide">
          <div class="msg" id="ce-pm-msg"></div>
          <div class="row" style="margin-top:8px">
            <button type="button" class="btn btn-primary btn-sm" id="ce-pm-save" data-testid="detail-save-privacy-mask">Lưu che vùng riêng tư</button>
          </div>
        </div>
      </div>
    </section>
  `;

  const stageEl = $('ce-pm-preview');
  const bgImg = $('ce-pm-bg');
  const overlayEl = $('ce-pm-overlay');
  const tbodyEl = $('ce-pm-tbody');
  const ratioEl = $('ce-pm-ratio');
  const bgHintEl = $('ce-pm-bg-hint');
  const countBadgeEl = $('ce-pm-count-badge');
  const statusBadgeEl = $('ce-pm-status-badge');
  const addBtn = $('ce-pm-add');
  const refreshBtn = $('ce-pm-snap-refresh');
  const bgToggleBtn = $('ce-pm-bg-toggle');

  let activeSnapGen = 0;

  const setMaskEnabled = nextEnabled => {
    st.enabled = !!nextEnabled;
    const chk = $('ce-pm-enable');
    if (chk && chk.checked !== st.enabled) chk.checked = st.enabled;
    stageEl?.classList.toggle('is-mask-disabled', !st.enabled);
    if (statusBadgeEl) {
      statusBadgeEl.textContent = st.enabled ? 'Đang BẬT' : 'Đang TẮT';
      statusBadgeEl.className = 'badge' + (st.enabled ? ' ok' : '');
    }
  };

  const syncMetaControls = () => {
    if (countBadgeEl) {
      countBadgeEl.textContent = `${st.zones.length}/${st.maxZones} vùng · ${st.canvasW}×${st.canvasH}`;
    }
    if (addBtn) {
      addBtn.disabled = st.zones.length >= st.maxZones;
    }
    if (overlayEl) {
      overlayEl.classList.toggle('is-max-zones', st.zones.length >= st.maxZones);
    }
  };

  const syncZonesUI = () => {
    if (overlayEl) overlayEl.innerHTML = renderPrivacyOverlayHtml(st);
    if (tbodyEl) tbodyEl.innerHTML = renderPrivacyTableRowsHtml(st);
    syncMetaControls();
  };

  const syncRowInputs = (idx, zone) => {
    const row = tbodyEl?.querySelector(`tr[data-pm-row="${idx}"]`);
    if (!row) return;
    const pairs = [
      ['.pm-x', zone.x],
      ['.pm-y', zone.y],
      ['.pm-w', zone.w],
      ['.pm-h', zone.h],
    ];
    for (const [sel, val] of pairs) {
      const inp = row.querySelector(sel);
      if (inp && String(inp.value) !== String(val)) {
        inp.value = String(val);
      }
    }
  };

  const setActiveRowHighlight = idx => {
    tbodyEl?.querySelectorAll('tr.is-active-row').forEach(tr => tr.classList.remove('is-active-row'));
    if (idx != null && idx >= 0) {
      tbodyEl?.querySelector(`tr[data-pm-row="${idx}"]`)?.classList.add('is-active-row');
    }
  };

  const deleteZone = idx => {
    if (!Number.isFinite(idx) || idx < 0 || idx >= st.zones.length) return;
    st.zones.splice(idx, 1);
    syncZonesUI();
  };

  const onBgLoad = () => {
    if (activeSnapGen !== privacySnapGen || !ctx || ctx.tile !== tile || !stageEl?.isConnected) return;
    stageEl.classList.remove('is-bg-loading', 'is-bg-error');
    if (refreshBtn && refreshBtn.isConnected) setBusy(refreshBtn, false);
    const nw = bgImg?.naturalWidth || 0;
    const nh = bgImg?.naturalHeight || 0;
    if (nw > 0 && nh > 0) {
      stageEl.style.aspectRatio = `${nw} / ${nh}`;
      stageEl.classList.add('has-bg');
      privacyBgPrefs = {
        camId: tile.camId,
        channel: tile.channel,
        hidden: bgHidden,
        naturalWidth: nw,
        naturalHeight: nh,
      };
      if (ratioEl) ratioEl.textContent = formatPrivacyRatioBadge(nw, nh);
      if (bgHintEl) bgHintEl.textContent = '';
    } else {
      stageEl.classList.remove('has-bg');
      stageEl.classList.add('is-bg-error');
      if (bgHintEl) bgHintEl.textContent = 'Chưa tải được ảnh nền — vẫn có thể kéo thả và chỉnh vùng che bình thường';
    }
  };

  const onBgError = () => {
    if (activeSnapGen !== privacySnapGen || !ctx || ctx.tile !== tile || !stageEl?.isConnected) return;
    stageEl.classList.remove('is-bg-loading', 'has-bg');
    stageEl.classList.add('is-bg-error');
    if (refreshBtn && refreshBtn.isConnected) setBusy(refreshBtn, false);
    if (bgHintEl) bgHintEl.textContent = 'Chưa tải được ảnh nền — vẫn có thể kéo thả và chỉnh vùng che bình thường';
  };

  const loadPrivacySnapshot = (forceRefresh = false, snapOpts = {}) => {
    if (postSaveSnapTimer) {
      clearTimeout(postSaveSnapTimer);
      postSaveSnapTimer = null;
    }
    if (!bgImg || !stageEl || !stageEl.isConnected) return;
    activeSnapGen = ++privacySnapGen;
    stageEl.classList.add('is-bg-loading');
    stageEl.classList.remove('is-bg-error');
    if (bgHintEl) bgHintEl.textContent = '';
    if (forceRefresh && !snapOpts.silent && refreshBtn) {
      setBusy(refreshBtn, true, 'Đang chụp...');
    }
    const ts = nextPrivacySnapTs();
    const params = {
      id: tile.camId,
      channel: tile.channel,
      stream: tile.stream ?? 0,
      timeoutSeconds: store.timeoutSec(),
      _t: ts,
    };
    if (forceRefresh) params._r = ts;
    bgImg.src = buildApiUrl('api/snapshot', params);
  };

  bgImg?.addEventListener('load', onBgLoad);
  bgImg?.addEventListener('error', onBgError);

  /* ---------- Interactive Pointer Drag / Resize / Draw-to-Create ---------- */
  let drag = null;

  const endDrag = (commit, ev) => {
    if (!drag) return;
    const cur = drag;
    drag = null;

    if (cur.pointerId !== undefined) {
      try { overlayEl?.releasePointerCapture?.(cur.pointerId); } catch (_) { /* noop */ }
    }
    overlayEl?.classList.remove('is-interacting', 'is-moving', 'is-resizing', 'is-drawing');
    if (cur.boxEl) cur.boxEl.classList.remove('is-dragging');
    setActiveRowHighlight(-1);

    if (cur.mode === 'draw') {
      const draftEl = $('ce-pm-draft');
      if (draftEl) {
        draftEl.hidden = true;
        draftEl.classList.remove('is-too-small');
      }
      if (commit && cur.draft && st.zones.length < st.maxZones) {
        const { minW, minH } = minZoneSize(st.canvasW, st.canvasH);
        if (cur.draft.w >= minW && cur.draft.h >= minH) {
          st.zones.push(normalizeZone(cur.draft, st.canvasW, st.canvasH));
          if (!st.enabled) setMaskEnabled(true);
          syncZonesUI();
        }
      }
    } else if (cur.mode === 'move' || cur.mode === 'resize') {
      if (ev && !commit && cur.orig && st.zones[cur.idx]) {
        st.zones[cur.idx] = { ...cur.orig };
        applyBoxGeometry(cur.boxEl, cur.orig, st.canvasW, st.canvasH, cur.idx);
        syncRowInputs(cur.idx, cur.orig);
      }
    }
  };

  const onOverlayPointerDown = ev => {
    if (!overlayEl || !ctx || ctx.tile !== tile || !stageEl?.isConnected) return;
    if (drag) return;
    if (ev.pointerType === 'mouse' && ev.button !== 0) return;
    if (ev.target.closest('.pm-box-del')) return;

    const rect = overlayEl.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return;

    const handleEl = ev.target.closest('.pm-handle');
    const boxEl = ev.target.closest('.pm-box');

    if (handleEl && boxEl && overlayEl.contains(boxEl)) {
      const idx = parseInt(boxEl.dataset.zoneIdx, 10);
      if (!Number.isFinite(idx) || !st.zones[idx]) return;
      ev.preventDefault();
      const orig = normalizeZone(st.zones[idx], st.canvasW, st.canvasH);
      st.zones[idx] = { ...orig };
      drag = {
        mode: 'resize',
        handle: handleEl.dataset.handle || 'se',
        idx,
        boxEl,
        orig,
        rect,
        startClientX: ev.clientX,
        startClientY: ev.clientY,
        pointerId: ev.pointerId,
      };
      boxEl.classList.add('is-dragging');
      overlayEl.classList.add('is-interacting', 'is-resizing');
      setActiveRowHighlight(idx);
      try { overlayEl.setPointerCapture?.(ev.pointerId); } catch (_) { /* synthetic events */ }
      return;
    }

    if (boxEl && overlayEl.contains(boxEl)) {
      const idx = parseInt(boxEl.dataset.zoneIdx, 10);
      if (!Number.isFinite(idx) || !st.zones[idx]) return;
      ev.preventDefault();
      const orig = normalizeZone(st.zones[idx], st.canvasW, st.canvasH);
      st.zones[idx] = { ...orig };
      drag = {
        mode: 'move',
        idx,
        boxEl,
        orig,
        rect,
        startClientX: ev.clientX,
        startClientY: ev.clientY,
        pointerId: ev.pointerId,
      };
      boxEl.classList.add('is-dragging');
      overlayEl.classList.add('is-interacting', 'is-moving');
      setActiveRowHighlight(idx);
      try { overlayEl.setPointerCapture?.(ev.pointerId); } catch (_) { /* synthetic events */ }
      return;
    }

    // Empty stage background -> draw-to-create a new zone if capacity permits
    if (st.zones.length >= st.maxZones) return;
    ev.preventDefault();
    const startX = clampFloat(((ev.clientX - rect.left) / rect.width) * st.canvasW, 0, st.canvasW);
    const startY = clampFloat(((ev.clientY - rect.top) / rect.height) * st.canvasH, 0, st.canvasH);
    drag = {
      mode: 'draw',
      startX,
      startY,
      draft: null,
      pointerId: ev.pointerId,
    };
    overlayEl.classList.add('is-interacting', 'is-drawing');
    try { overlayEl.setPointerCapture?.(ev.pointerId); } catch (_) { /* synthetic events */ }
  };

  const onWindowPointerMove = ev => {
    if (!drag) return;
    if (!ctx || ctx.tile !== tile || !stageEl?.isConnected) {
      endDrag(false);
      return;
    }
    if (drag.pointerId !== undefined && ev.pointerId !== undefined && ev.pointerId !== drag.pointerId) return;

    if (drag.mode === 'move') {
      const dx = ((ev.clientX - drag.startClientX) / drag.rect.width) * st.canvasW;
      const dy = ((ev.clientY - drag.startClientY) / drag.rect.height) * st.canvasH;
      const nx = clampInt(Math.round(drag.orig.x + dx), 0, Math.max(0, st.canvasW - drag.orig.w), drag.orig.x);
      const ny = clampInt(Math.round(drag.orig.y + dy), 0, Math.max(0, st.canvasH - drag.orig.h), drag.orig.y);
      const next = { x: nx, y: ny, w: drag.orig.w, h: drag.orig.h };
      st.zones[drag.idx] = next;
      applyBoxGeometry(drag.boxEl, next, st.canvasW, st.canvasH, drag.idx);
      syncRowInputs(drag.idx, next);
      return;
    }

    if (drag.mode === 'resize') {
      const dx = ((ev.clientX - drag.startClientX) / drag.rect.width) * st.canvasW;
      const dy = ((ev.clientY - drag.startClientY) / drag.rect.height) * st.canvasH;
      const origLeft = drag.orig.x;
      const origTop = drag.orig.y;
      const origRight = drag.orig.x + drag.orig.w;
      const origBottom = drag.orig.y + drag.orig.h;
      const { minW, minH } = minZoneSize(st.canvasW, st.canvasH);

      let left = origLeft;
      let top = origTop;
      let right = origRight;
      let bottom = origBottom;

      if (drag.handle.includes('w')) {
        left = clampInt(Math.round(origLeft + dx), 0, Math.max(0, origRight - minW), origLeft);
      }
      if (drag.handle.includes('e')) {
        right = clampInt(Math.round(origRight + dx), Math.min(st.canvasW, origLeft + minW), st.canvasW, origRight);
      }
      if (drag.handle.includes('n')) {
        top = clampInt(Math.round(origTop + dy), 0, Math.max(0, origBottom - minH), origTop);
      }
      if (drag.handle.includes('s')) {
        bottom = clampInt(Math.round(origBottom + dy), Math.min(st.canvasH, origTop + minH), st.canvasH, origBottom);
      }

      const next = {
        x: left,
        y: top,
        w: Math.max(1, right - left),
        h: Math.max(1, bottom - top),
      };
      st.zones[drag.idx] = next;
      applyBoxGeometry(drag.boxEl, next, st.canvasW, st.canvasH, drag.idx);
      syncRowInputs(drag.idx, next);
      return;
    }

    if (drag.mode === 'draw') {
      const rect = overlayEl?.getBoundingClientRect();
      if (!rect || rect.width <= 0 || rect.height <= 0) return;
      const curX = clampFloat(((ev.clientX - rect.left) / rect.width) * st.canvasW, 0, st.canvasW);
      const curY = clampFloat(((ev.clientY - rect.top) / rect.height) * st.canvasH, 0, st.canvasH);
      const x1 = clampInt(Math.round(Math.min(drag.startX, curX)), 0, Math.max(0, st.canvasW - 1), 0);
      const y1 = clampInt(Math.round(Math.min(drag.startY, curY)), 0, Math.max(0, st.canvasH - 1), 0);
      const x2 = clampInt(Math.round(Math.max(drag.startX, curX)), 0, st.canvasW, x1);
      const y2 = clampInt(Math.round(Math.max(drag.startY, curY)), 0, st.canvasH, y1);
      const w = Math.min(st.canvasW - x1, Math.max(0, x2 - x1));
      const h = Math.min(st.canvasH - y1, Math.max(0, y2 - y1));
      drag.draft = { x: x1, y: y1, w, h };

      const draftEl = $('ce-pm-draft');
      if (draftEl) {
        const { minW, minH } = minZoneSize(st.canvasW, st.canvasH);
        const ready = w >= minW && h >= minH;
        draftEl.hidden = (w <= 0 || h <= 0);
        draftEl.classList.toggle('is-too-small', !ready);
        draftEl.style.left = `${((x1 / st.canvasW) * 100).toFixed(3)}%`;
        draftEl.style.top = `${((y1 / st.canvasH) * 100).toFixed(3)}%`;
        draftEl.style.width = `${((w / st.canvasW) * 100).toFixed(3)}%`;
        draftEl.style.height = `${((h / st.canvasH) * 100).toFixed(3)}%`;
        draftEl.textContent = ready ? `+#${st.zones.length + 1}` : '';
      }
    }
  };

  const onWindowPointerUp = ev => {
    if (!drag) return;
    if (drag.pointerId !== undefined && ev.pointerId !== undefined && ev.pointerId !== drag.pointerId) return;
    endDrag(true, ev);
  };

  const onWindowPointerCancel = ev => {
    if (!drag) return;
    if (drag.pointerId !== undefined && ev.pointerId !== undefined && ev.pointerId !== drag.pointerId) return;
    endDrag(false, ev);
  };

  overlayEl?.addEventListener('pointerdown', onOverlayPointerDown);
  overlayEl?.addEventListener('click', ev => {
    const delBtn = ev.target.closest('.pm-box-del');
    if (!delBtn || !overlayEl.contains(delBtn)) return;
    ev.stopPropagation();
    deleteZone(parseInt(delBtn.dataset.pmDel, 10));
  });
  window.addEventListener('pointermove', onWindowPointerMove);
  window.addEventListener('pointerup', onWindowPointerUp);
  window.addEventListener('pointercancel', onWindowPointerCancel);

  cleanupPrivacyDrag = () => {
    privacySnapGen++;
    endDrag(false);
    overlayEl?.removeEventListener('pointerdown', onOverlayPointerDown);
    window.removeEventListener('pointermove', onWindowPointerMove);
    window.removeEventListener('pointerup', onWindowPointerUp);
    window.removeEventListener('pointercancel', onWindowPointerCancel);
    bgImg?.removeEventListener('load', onBgLoad);
    bgImg?.removeEventListener('error', onBgError);
  };

  /* ---------- Controls & 2-Way Table Sync (Zero Snapshot Refetch) ---------- */
  $('ce-pm-enable')?.addEventListener('change', ev => {
    setMaskEnabled(ev.currentTarget.checked);
  });

  tbodyEl?.addEventListener('input', ev => {
    const inp = ev.target.closest('.pm-coord');
    if (!inp) return;
    const idx = parseInt(inp.dataset.pmIdx, 10);
    const field = inp.dataset.pmField;
    if (!Number.isFinite(idx) || !st.zones[idx] || !field) return;
    const maxVal = (field === 'x' || field === 'w') ? st.canvasW : st.canvasH;
    st.zones[idx][field] = clampInt(inp.value, 0, maxVal, 0);
    const boxEl = overlayEl?.querySelector(`.pm-box[data-zone-idx="${idx}"]`);
    applyBoxGeometry(boxEl, st.zones[idx], st.canvasW, st.canvasH, idx);
  });

  tbodyEl?.addEventListener('change', ev => {
    const inp = ev.target.closest('.pm-coord');
    if (!inp) return;
    const idx = parseInt(inp.dataset.pmIdx, 10);
    if (!Number.isFinite(idx) || !st.zones[idx]) return;
    st.zones[idx] = normalizeZone(st.zones[idx], st.canvasW, st.canvasH);
    syncRowInputs(idx, st.zones[idx]);
    const boxEl = overlayEl?.querySelector(`.pm-box[data-zone-idx="${idx}"]`);
    applyBoxGeometry(boxEl, st.zones[idx], st.canvasW, st.canvasH, idx);
  });

  tbodyEl?.addEventListener('focusin', ev => {
    const row = ev.target.closest('tr[data-pm-row]');
    if (!row) return;
    const idx = parseInt(row.dataset.pmRow, 10);
    overlayEl?.querySelectorAll('.pm-box.is-focused').forEach(b => b.classList.remove('is-focused'));
    overlayEl?.querySelector(`.pm-box[data-zone-idx="${idx}"]`)?.classList.add('is-focused');
  });

  tbodyEl?.addEventListener('focusout', () => {
    overlayEl?.querySelectorAll('.pm-box.is-focused').forEach(b => b.classList.remove('is-focused'));
  });

  tbodyEl?.addEventListener('click', ev => {
    const delBtn = ev.target.closest('[data-pm-del]');
    if (!delBtn || !tbodyEl.contains(delBtn)) return;
    deleteZone(parseInt(delBtn.dataset.pmDel, 10));
  });

  addBtn?.addEventListener('click', () => {
    if (st.zones.length >= st.maxZones) return;
    st.zones.push(pickSmartDefaultZone(st));
    if (!st.enabled) setMaskEnabled(true);
    syncZonesUI();
  });

  refreshBtn?.addEventListener('click', () => loadPrivacySnapshot(true));

  bgToggleBtn?.addEventListener('click', () => {
    bgHidden = !bgHidden;
    stageEl?.classList.toggle('is-bg-hidden', bgHidden);
    bgToggleBtn.setAttribute('aria-pressed', bgHidden ? 'false' : 'true');
    bgToggleBtn.classList.toggle('is-active', !bgHidden);
    bgToggleBtn.title = bgHidden ? 'Hiện lại ảnh nền camera' : 'Ẩn ảnh nền để xem khung thuần';
    privacyBgPrefs = {
      camId: tile.camId,
      channel: tile.channel,
      hidden: bgHidden,
      naturalWidth: privacyBgPrefs?.camId === tile.camId && privacyBgPrefs?.channel === tile.channel ? privacyBgPrefs.naturalWidth : 0,
      naturalHeight: privacyBgPrefs?.camId === tile.camId && privacyBgPrefs?.channel === tile.channel ? privacyBgPrefs.naturalHeight : 0,
    };
  });

  $('ce-pm-save')?.addEventListener('click', () => onSavePrivacyMask(tile));

  const deferForceSnapMs = Number(opts?.deferForceSnapMs) || 0;
  if (deferForceSnapMs > 0) {
    postSaveSnapTimer = setTimeout(() => {
      postSaveSnapTimer = null;
      if (!ctx || ctx.tile !== tile || !stageEl?.isConnected) return;
      loadPrivacySnapshot(true, { silent: true });
    }, deferForceSnapMs);
  } else {
    loadPrivacySnapshot(false);
  }
}

async function onSavePrivacyMask(tile) {
  if (!ctx || ctx.tile !== tile || !privacyState) return;
  const btn = $('ce-pm-save');
  const { canvasW, canvasH, enabled } = privacyState;
  const zones = privacyState.zones
    .map(z => normalizeZone(z, canvasW, canvasH))
    .filter(z => z.w > 0 && z.h > 0);

  setBusy(btn, true, 'Đang lưu...');
  setPmMsg('');
  try {
    const res = await api.post('api/privacy-mask', {
      id: tile.camId,
      channel: tile.channel,
      enabled,
      zones,
      timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    const saved = res?.privacyMask || res?.mask || null;
    if (saved) {
      renderPrivacyMask(tile, saved, { deferForceSnapMs: 450 });
    }
    const effEnabled = saved ? !!saved.enabled : enabled;
    const effCount = saved && Array.isArray(saved.zones) ? saved.zones.length : zones.length;
    if (enabled && zones.length > 0 && saved && effCount === 0) {
      setPmMsg('Camera không giữ lại vùng che riêng tư vừa lưu (đọc lại 0 vùng).', 'err');
      showToast('Camera không áp dụng được vùng che riêng tư.', 'err');
    } else {
      setPmMsg(`Đã lưu che vùng riêng tư (${effEnabled ? 'BẬT' : 'TẮT'}, ${effCount} vùng).`, 'ok');
      showToast('Đã lưu che vùng riêng tư.', 'ok');
    }
    ctx.refreshPreview?.();
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setPmMsg('Lỗi lưu che vùng riêng tư: ' + e.message, 'err');
    showToast('Lỗi lưu che vùng riêng tư: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function loadLegacyOsd(tile) {
  const nameInput = $('ce-name');
  const osdFields = $('ce-osd-fields');
  const osdHint = $('ce-osd-hint');
  if (!nameInput || !osdFields || !osdHint) return;
  fullOsdMode = false;
  fullOsdState = null;
  const info = await api.get('api/channel-info', {
    id: tile.camId, channel: tile.channel, timeoutSeconds: store.timeoutSec(),
  });
  if (!ctx || ctx.tile !== tile) return;
  nameInput.value = info.name || '';
  if (info.osdSupported) {
    const lines = (info.osdLines && info.osdLines.length) ? info.osdLines : ['', '', '', ''];
    const osdEnabled = info.osdEnabled || [];
    osdFields.innerHTML = lines.map((line, i) => {
      const on = i < osdEnabled.length ? osdEnabled[i] : !!line;
      return `<div class="field field-sm ce-osd-row">
        <label for="ce-osd-line-${i}">Dòng OSD ${i + 1}</label>
        <div class="ce-osd-controls">
          <input class="ce-osd-line" id="ce-osd-line-${i}" value="${escapeHtml(line || '')}">
          <label class="checkbox-row" title="Hiện trên hình">
            <input type="checkbox" class="ce-osd-enable" ${on ? 'checked' : ''}><span class="muted">Hiện</span>
          </label>
        </div>
      </div>`;
    }).join('');
  } else {
    osdHint.textContent = 'Camera này không hỗ trợ (hoặc chưa xác minh) chỉnh OSD qua API — xem docs/GOTCHAS.md.';
  }
}

export function reset() {
  detachPrivacyDrag();
  fullOsdMode = false;
  fullOsdState = null;
  privacyState = null;
  privacyBgPrefs = null;
  osdCoordMaxX = 704;
  osdCoordMaxY = 576;
  setMsg('');
  if ($('ce-name')) $('ce-name').value = '';
  if ($('ce-osd-fields')) $('ce-osd-fields').innerHTML = '';
  if ($('ce-osd-hint')) $('ce-osd-hint').textContent = '';
  clearPrivacyWrap();
}

export async function load(tile) {
  if (!tile) return;
  const nameInput = $('ce-name');
  const osdFields = $('ce-osd-fields');
  const osdHint = $('ce-osd-hint');
  if (!nameInput || !osdFields || !osdHint) return;
  fullOsdMode = false;
  fullOsdState = null;
  privacyState = null;
  nameInput.value = '';
  osdFields.innerHTML = '';
  osdHint.textContent = '';
  clearPrivacyWrap();
  setMsg('Đang tải...');

  try {
    if (supportsFullOsd()) {
      const params = { id: tile.camId, channel: tile.channel, timeoutSeconds: store.timeoutSec() };
      const [osdRes, pmRes] = await Promise.allSettled([
        api.get('api/osd-config', params),
        api.get('api/privacy-mask', params),
      ]);
      if (!ctx || ctx.tile !== tile) return;

      if (osdRes.status === 'fulfilled' && osdRes.value && typeof osdRes.value === 'object' && osdRes.value.supported !== false) {
        renderFullOsd(osdRes.value);
        if (pmRes.status === 'fulfilled' && pmRes.value && typeof pmRes.value === 'object' && pmRes.value.supported !== false) {
          renderPrivacyMask(tile, pmRes.value);
        } else if (usesDegradedOsdNotice() && pmRes.status === 'rejected' && isDegradedErr(pmRes.reason)) {
          const wrap = ensurePrivacyWrap();
          if (wrap) {
            const authDenied = isAuthorityDeniedErr(pmRes.reason);
            wrap.innerHTML = authDenied
              ? `<div class="ivms-warn-banner" data-testid="pm-authority-notice"><span aria-hidden="true">🔒</span><div><b>Che vùng riêng tư (Privacy Mask):</b> Tài khoản hiện tại không đủ quyền quản trị cho mục này.</div></div>`
              : degradedBannerHtml('Che vùng riêng tư (Privacy Mask)', 'unsupported', 'pm-unsupported-notice');
          }
        } else if (isHikvision()) {
          const wrap = ensurePrivacyWrap();
          if (wrap) {
            wrap.innerHTML = '<p class="muted" style="font-size:0.82rem">Che vùng riêng tư (Privacy Mask) chưa khả dụng trên camera này.</p>';
          }
        }
        setMsg('');
        return;
      }

      if (usesDegradedOsdNotice() && osdRes.status === 'rejected' && isAuthorityDeniedErr(osdRes.reason)) {
        osdFields.innerHTML = `<div class="ivms-warn-banner" data-testid="osd-authority-notice"><span aria-hidden="true">🔒</span><div><b>Cấu hình OSD:</b> Tài khoản hiện tại không đủ quyền quản trị cho mục này.</div></div>`;
        setMsg('');
        return;
      }

      // Graceful fallback when /api/osd-config returns 404/501 or is unavailable
      try {
        await loadLegacyOsd(tile);
      } catch (legacyErr) {
        if (!ctx || ctx.tile !== tile) return;
        if (usesDegradedOsdNotice() && (isDegradedErr(legacyErr) || (osdRes.status === 'rejected' && isDegradedErr(osdRes.reason)))) {
          osdFields.innerHTML = degradedBannerHtml('Cấu hình OSD', isAuthorityDeniedErr(legacyErr) ? 'authority' : 'unsupported', 'osd-degraded-notice');
          setMsg('');
          return;
        }
        throw legacyErr;
      }
      if (!ctx || ctx.tile !== tile) return;
      if (pmRes.status === 'fulfilled' && pmRes.value && typeof pmRes.value === 'object' && pmRes.value.supported !== false) {
        renderPrivacyMask(tile, pmRes.value);
      } else if (usesDegradedOsdNotice() && pmRes.status === 'rejected' && isDegradedErr(pmRes.reason)) {
        const wrap = ensurePrivacyWrap();
        if (wrap) {
          const authDenied = isAuthorityDeniedErr(pmRes.reason);
          wrap.innerHTML = degradedBannerHtml('Che vùng riêng tư (Privacy Mask)', authDenied ? 'authority' : 'unsupported', authDenied ? 'pm-authority-notice' : 'pm-unsupported-notice');
        }
      }
      setMsg('');
      return;
    }

    await loadLegacyOsd(tile);
    if (!ctx || ctx.tile !== tile) return;
    setMsg('');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setMsg('Lỗi tải: ' + e.message, 'err');
  }
}

async function onSave() {
  const tile = ctx && ctx.tile;
  if (!tile) return;
  const btn = $('ce-save');
  setBusy(btn, true, 'Đang lưu...');
  setMsg('');
  try {
    const timeoutSeconds = store.timeoutSec();
    if (fullOsdMode) {
      const req = {
        id: tile.camId,
        channel: tile.channel,
        channelName: $('ce-name')?.value ?? '',
        showName: !!$('ce-hik-show-name')?.checked,
        nameX: clampInt($('ce-hik-name-x')?.value, 0, osdCoordMaxX, 0),
        nameY: clampInt($('ce-hik-name-y')?.value, 0, osdCoordMaxY, 0),
        showDateTime: !!$('ce-hik-show-dt')?.checked,
        osdX: clampInt($('ce-hik-osd-x')?.value, 0, osdCoordMaxX, 0),
        osdY: clampInt($('ce-hik-osd-y')?.value, 0, osdCoordMaxY, 0),
        osdType: clampInt($('ce-hik-osd-type')?.value, 0, 15, 0),
        showWeek: !!$('ce-hik-show-week')?.checked,
        hour12: !!$('ce-hik-hour12')?.checked,
        osdAttrib: clampInt($('ce-hik-osd-attrib')?.value, 1, 4, 4),
        timeoutSeconds,
      };
      if (fullOsdState?.logoOverlay?.supported && $('ce-hik-logo-enable')) {
        req.logoOverlayEnabled = $('ce-hik-logo-enable').checked;
      }
      if ($('ce-wm-enable')) {
        req.watermarkEnabled = !!$('ce-wm-enable').checked;
      }
      if ($('ce-wm-text')) {
        req.watermarkText = ($('ce-wm-text').value || '').trim();
      }
      const res = await api.post('api/osd-config', req);
      if (!ctx || ctx.tile !== tile) return;
      if (res && res.osd) renderFullOsd(res.osd);
      setMsg('Đã lưu tên kênh & cấu hình OSD xuống camera.', 'ok');
      showToast('Đã lưu OSD xuống camera.', 'ok');
      const cache = bridge().getProbeCache?.();
      if (cache) delete cache[tile.camId];
      ctx.refreshPreview?.();
      return;
    }

    const name = $('ce-name').value;
    const lines = Array.from(document.querySelectorAll('.ce-osd-line')).map(el => el.value);
    const enabled = Array.from(document.querySelectorAll('.ce-osd-enable')).map(el => el.checked);
    await api.post('api/channel-name', { id: tile.camId, channel: tile.channel, name, timeoutSeconds });
    if (lines.length) {
      const res = await api.post('api/osd', { id: tile.camId, channel: tile.channel, lines, enabled, timeoutSeconds });
      setMsg(`Đã lưu tên. OSD: áp dụng ${res.appliedLines}/${lines.length} dòng.`, 'ok');
    } else {
      setMsg('Đã lưu tên.', 'ok');
    }
    showToast('Đã lưu xuống camera.', 'ok');
    const cache = bridge().getProbeCache?.();
    if (cache) delete cache[tile.camId];
  } catch (e) {
    setMsg('Lỗi: ' + e.message, 'err');
    showToast('Lỗi lưu: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
  $('ce-save')?.addEventListener('click', onSave);
}
