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

let ctx = null;
let fullOsdMode = false;
let fullOsdState = null;
let osdCoordMaxX = 704;
let osdCoordMaxY = 576;
let privacyState = null;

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

function clearPrivacyWrap() {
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

function normalizeZone(z, canvasW, canvasH) {
  const x = clampInt(z?.x, 0, Math.max(0, canvasW - 1), 0);
  const y = clampInt(z?.y, 0, Math.max(0, canvasH - 1), 0);
  const w = clampInt(z?.w, 0, canvasW - x, 0);
  const h = clampInt(z?.h, 0, canvasH - y, 0);
  return { x, y, w, h };
}

function renderPrivacyPreviewHtml(state) {
  const { enabled, canvasW, canvasH, zones } = state;
  const boxes = zones.map((z, idx) => {
    const nz = normalizeZone(z, canvasW, canvasH);
    if (nz.w <= 0 || nz.h <= 0) return '';
    const left = ((nz.x / canvasW) * 100).toFixed(2);
    const top = ((nz.y / canvasH) * 100).toFixed(2);
    const width = ((nz.w / canvasW) * 100).toFixed(2);
    const height = ((nz.h / canvasH) * 100).toFixed(2);
    return `<div style="position:absolute;left:${left}%;top:${top}%;width:${width}%;height:${height}%;background:${enabled ? 'rgba(56,189,248,0.34)' : 'rgba(148,163,184,0.22)'};border:1px solid ${enabled ? 'var(--accent)' : 'var(--muted)'};display:flex;align-items:center;justify-content:center;font-size:0.72rem;font-weight:700;color:var(--text);pointer-events:none;box-sizing:border-box">${idx + 1}</div>`;
  }).join('');
  return `
    <div id="ce-pm-preview" style="position:relative;width:100%;max-width:260px;aspect-ratio:${canvasW}/${canvasH};border:1px solid var(--border);border-radius:var(--radius-sm);background:var(--log-bg,var(--surface-2));overflow:hidden">
      ${boxes || '<div style="position:absolute;inset:0;display:flex;align-items:center;justify-content:center;font-size:0.75rem;color:var(--muted)">Chưa có vùng che</div>'}
      <span style="position:absolute;right:4px;bottom:2px;font-size:0.65rem;font-family:var(--font-mono);color:var(--muted)">${canvasW}×${canvasH}</span>
    </div>
  `;
}

function renderPrivacyMask(tile, pm) {
  const wrap = ensurePrivacyWrap();
  if (!wrap) return;
  if (pm && pm.supported === false) {
    privacyState = null;
    wrap.innerHTML = '';
    return;
  }

  const canvasW = clampInt(pm?.canvasW, 64, 8192, 704);
  const canvasH = clampInt(pm?.canvasH, 64, 8192, 576);
  const maxZones = clampInt(pm?.maxZones, 1, 8, 4);
  const rawZones = Array.isArray(pm?.zones) ? pm.zones : [];
  privacyState = {
    enabled: !!pm?.enabled,
    canvasW,
    canvasH,
    maxZones,
    zones: rawZones.slice(0, maxZones).map(z => normalizeZone(z, canvasW, canvasH)),
  };

  const renderInner = () => {
    const st = privacyState;
    const rows = st.zones.length
      ? st.zones.map((z, i) => `
          <tr data-pm-row="${i}">
            <td class="mono"><b>#${i + 1}</b></td>
            <td><input type="number" class="pm-coord" data-pm-idx="${i}" data-pm-field="x" min="0" max="${st.canvasW}" value="${z.x}" aria-label="Vùng ${i + 1} X"></td>
            <td><input type="number" class="pm-coord" data-pm-idx="${i}" data-pm-field="y" min="0" max="${st.canvasH}" value="${z.y}" aria-label="Vùng ${i + 1} Y"></td>
            <td><input type="number" class="pm-coord" data-pm-idx="${i}" data-pm-field="w" min="0" max="${st.canvasW}" value="${z.w}" aria-label="Vùng ${i + 1} Rộng"></td>
            <td><input type="number" class="pm-coord" data-pm-idx="${i}" data-pm-field="h" min="0" max="${st.canvasH}" value="${z.h}" aria-label="Vùng ${i + 1} Cao"></td>
            <td><button type="button" class="btn btn-xs btn-ghost" data-pm-del="${i}" title="Xóa vùng ${i + 1}">✕</button></td>
          </tr>`).join('')
      : `<tr><td colspan="6" class="empty-hint">Chưa có vùng che riêng tư. Bấm "+ Thêm vùng" để tạo (tối đa ${st.maxZones} vùng).</td></tr>`;

    wrap.innerHTML = `
      <section class="pf-group" data-testid="hik-privacy-mask">
        <header class="pf-group-head">
          <h4 class="pf-group-title">Che vùng riêng tư (Privacy Mask)</h4>
          <span class="pf-group-badge">${st.zones.length}/${st.maxZones} vùng · ${st.canvasW}×${st.canvasH}</span>
        </header>
        <div class="pf-group-body">
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ce-pm-enable">
              <input type="checkbox" id="ce-pm-enable" data-testid="hik-pm-enable" ${st.enabled ? 'checked' : ''}>
              <span class="pf-toggle-label">Bật che vùng riêng tư trên hình</span>
            </label>
          </div>
          <div class="pf-row pf-row-wide" style="display:flex;flex-wrap:wrap;gap:12px;align-items:flex-start">
            <div style="flex:1 1 320px;min-width:0">
              <div class="table-wrap">
                <table class="mini-table privacy-mask-table">
                  <thead>
                    <tr><th>Vùng</th><th>X</th><th>Y</th><th>Rộng (W)</th><th>Cao (H)</th><th></th></tr>
                  </thead>
                  <tbody>${rows}</tbody>
                </table>
              </div>
              <div class="row section-gap" style="align-items:center;gap:8px;flex-wrap:wrap">
                <button type="button" class="btn btn-secondary btn-sm" id="ce-pm-add" data-testid="hik-pm-add" ${st.zones.length >= st.maxZones ? 'disabled' : ''}>+ Thêm vùng</button>
                <span class="muted" style="font-size:0.78rem">Hệ tọa độ chuẩn <code>${st.canvasW}×${st.canvasH}</code> (X+W ≤ ${st.canvasW}, Y+H ≤ ${st.canvasH}).</span>
              </div>
            </div>
            <div style="flex:0 1 260px;min-width:180px">
              <div class="muted" style="font-size:0.75rem;margin-bottom:4px">Xem trước bố cục vùng che</div>
              <div id="ce-pm-preview-host">${renderPrivacyPreviewHtml(st)}</div>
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

    $('ce-pm-enable')?.addEventListener('change', ev => {
      privacyState.enabled = ev.currentTarget.checked;
      const host = $('ce-pm-preview-host');
      if (host) host.innerHTML = renderPrivacyPreviewHtml(privacyState);
    });

    wrap.querySelectorAll('.pm-coord').forEach(inp => {
      inp.addEventListener('input', () => {
        const idx = parseInt(inp.dataset.pmIdx, 10);
        const field = inp.dataset.pmField;
        if (!privacyState.zones[idx]) return;
        const maxVal = (field === 'x' || field === 'w') ? privacyState.canvasW : privacyState.canvasH;
        privacyState.zones[idx][field] = clampInt(inp.value, 0, maxVal, 0);
        const host = $('ce-pm-preview-host');
        if (host) host.innerHTML = renderPrivacyPreviewHtml(privacyState);
      });
    });

    wrap.querySelectorAll('[data-pm-del]').forEach(btn => {
      btn.addEventListener('click', () => {
        const idx = parseInt(btn.dataset.pmDel, 10);
        privacyState.zones.splice(idx, 1);
        renderInner();
      });
    });

    $('ce-pm-add')?.addEventListener('click', () => {
      if (privacyState.zones.length >= privacyState.maxZones) return;
      const idx = privacyState.zones.length;
      const w = Math.max(64, Math.round(privacyState.canvasW * 0.22));
      const h = Math.max(48, Math.round(privacyState.canvasH * 0.2));
      const x = Math.min(privacyState.canvasW - w, Math.round(privacyState.canvasW * 0.07) + idx * Math.round(privacyState.canvasW * 0.14));
      const y = Math.min(privacyState.canvasH - h, Math.round(privacyState.canvasH * 0.08) + idx * Math.round(privacyState.canvasH * 0.12));
      privacyState.zones.push({ x: Math.max(0, x), y: Math.max(0, y), w, h });
      renderInner();
    });

    $('ce-pm-save')?.addEventListener('click', () => onSavePrivacyMask(tile));
  };

  renderInner();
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
    if (res && res.privacyMask) {
      renderPrivacyMask(tile, res.privacyMask);
    }
    setPmMsg(`Đã lưu che vùng riêng tư (${enabled ? 'BẬT' : 'TẮT'}, ${zones.length} vùng).`, 'ok');
    showToast('Đã lưu che vùng riêng tư.', 'ok');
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
  fullOsdMode = false;
  fullOsdState = null;
  privacyState = null;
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
