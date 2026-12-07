/**
 * Camera Detail — AI & Sự kiện tab (#ce-panel-ai):
 * - Raysharp: Preserves existing Raysharp AI workspace 100% (capabilities
 *   table, rule editor, Alarm Linkage, Event Push webhook, live SSE event feed,
 *   and Raysharp Raw RPC console).
 * - Hikvision / EZVIZ (Port 8000): Motion Detection (22×18 interactive drag grid,
 *   sensitivity 0–5, full-screen toggle, 24/7 schedule, 5 alarm linkages via
 *   GET/POST api/motion) + 5-event System Exceptions table (GET/POST api/exceptions).
 * - Dahua / KBVision / Imou (DVRIP :37777): Motion Detection 18×22 grid (396
 *   cells) + 5 System Exceptions + Smart Motion Detection (SMD 4.0 — Người / Xe /
 *   Thú cưng) via GET/POST api/smd (hidden gracefully when unsupported).
 * - Seetong / Topsee (TCP :8091): Motion Detection dynamic grid (4×3 or 22×18)
 *   + sensitivity via GET/POST api/motion, gracefully hiding unsupported SMD 4.0
 *   and Exception Alarm tables.
 * - TVT / Secuvision (NVMS-9000 XML + ONVIF), Xiongmai / XMEye (Sofia/CGI),
 *   Tiandy, Uniview / Uniarch (LAPI UMD/SMD), TP-Link VIGI / Tapo, & Generic ONVIF:
 *   Motion grid + SMD (Human / Vehicle / Pet) + System Exceptions, with calm
 *   degraded-mode banners on HTTP 403/501.
 * - Raysharp / Advantech: Preserves the full Raysharp AI / Event Push / SSE /
 *   Raw API workspace and augments it with Motion / SMD / Exceptions cards.
 */
import { api } from '../../core/api.js';
import { buildApiUrl } from '../../core/url.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { isAuthorityErr, isDegradedErr, degradedBannerHtml } from '../../core/vendors.js';

const $ = id => document.getElementById(id);
const DEFAULT_LINKAGE_KEYS = ['record', 'buzzer', 'email', 'push'];
const MAX_FEED_ITEMS = 50;

const MOTION_ROWS = 18;
const MOTION_COLS = 22;
const MOTION_TOTAL_CELLS = MOTION_ROWS * MOTION_COLS;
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

const EXCEPTION_LABELS = {
  diskFull: 'Ổ đầy',
  diskError: 'Lỗi thẻ / ổ cứng',
  nicBroken: 'Mất mạng',
  ipConflict: 'Trùng IP',
  illAccess: 'Đăng nhập sai',
};
const EXCEPTION_ORDER = ['diskFull', 'diskError', 'nicBroken', 'ipConflict', 'illAccess'];

const SMD_SENS_OPTIONS = [
  ['Low', 'Thấp (Low)'],
  ['Middle', 'Trung bình (Middle)'],
  ['High', 'Cao (High)'],
];

let ctx = null;
let eventStream = null;
let liveEvents = [];
let hikMotionState = null;
let hikExceptionsState = null;
let dahuaSmdState = null;
let cleanupMotionDrag = null;
let motionSnapGen = 0;
let lastMotionSnapTs = 0;
let motionBgPrefs = null;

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

function isMotionVendor() {
  return isHikvision() || isDahua() || isSeetong() || isTVT() || isXiongmai() || isTiandy() || isUniview() || isTPLink() || isONVIF();
}

function supportsSmd() {
  return isDahua() || isTVT() || isXiongmai() || isTiandy() || isUniview() || isTPLink() || isRaysharp();
}

function isAuthorityDeniedErr(err) {
  if (isAuthorityErr(err)) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return m.includes('ret=107');
}

function renderAuthorityNotice(hostId, label, testId) {
  const host = $(hostId);
  if (!host) return;
  host.innerHTML = `<div class="ivms-warn-banner section-gap" data-testid="${escapeHtml(testId)}">
    <span aria-hidden="true">🔒</span>
    <div><b>${escapeHtml(label)}:</b> Tài khoản hiện tại không đủ quyền quản trị cho mục này.</div>
  </div>`;
}

function clampInt(v, min, max, fallback = min) {
  const n = parseInt(v, 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function setMsg(text, cls) {
  const el = $('ce-ai-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function setScopedMsg(id, text, cls) {
  const el = $(id);
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function detachMotionDrag() {
  if (cleanupMotionDrag) {
    cleanupMotionDrag();
    cleanupMotionDrag = null;
  }
}

export function close() {
  if (eventStream) { eventStream.close(); eventStream = null; }
  detachMotionDrag();
}

export function reset() {
  close();
  liveEvents = [];
  hikMotionState = null;
  hikExceptionsState = null;
  dahuaSmdState = null;
  motionBgPrefs = null;
  setMsg('');
  if ($('ce-ai-body')) $('ce-ai-body').innerHTML = '';
}

/* ---------- Hikvision / EZVIZ & Dahua Motion Detection, SMD 4.0 & Exceptions ---------- */

function nextMotionSnapTs() {
  const now = Date.now();
  lastMotionSnapTs = now > lastMotionSnapTs ? now : lastMotionSnapTs + 1;
  return lastMotionSnapTs;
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

function formatMotionRatioBadge(w, h) {
  return `${formatAspectRatioLabel(w, h)} · ${Math.round(w)}×${Math.round(h)}`;
}

function resolveMotionSeedDims(tile, data) {
  if (
    motionBgPrefs &&
    motionBgPrefs.camId === tile.camId &&
    motionBgPrefs.channel === tile.channel &&
    motionBgPrefs.naturalWidth > 0 &&
    motionBgPrefs.naturalHeight > 0
  ) {
    return { w: motionBgPrefs.naturalWidth, h: motionBgPrefs.naturalHeight, exact: true };
  }
  const dev = ctx?.cam?.() || null;
  const candidates = [
    [tile?.width, tile?.height],
    [data?.width, data?.height],
    [dev?.width, dev?.height],
  ];
  for (const [rw, rh] of candidates) {
    const w = Number(rw);
    const h = Number(rh);
    if (Number.isFinite(w) && Number.isFinite(h) && w > 0 && h > 0) {
      return { w: Math.round(w), h: Math.round(h), exact: true };
    }
  }
  return { w: 16, h: 9, exact: false };
}

function resolveMotionGridDims(rawGrid) {
  if (Array.isArray(rawGrid) && rawGrid.length > 0 && Array.isArray(rawGrid[0]) && rawGrid[0].length > 0) {
    return {
      rows: clampInt(rawGrid.length, 1, 32, MOTION_ROWS),
      cols: clampInt(rawGrid[0].length, 1, 32, MOTION_COLS),
    };
  }
  return { rows: MOTION_ROWS, cols: MOTION_COLS };
}

function normalizeMotionGrid(rawGrid, fullScreen) {
  const { rows, cols } = resolveMotionGridDims(rawGrid);
  const hasGrid = Array.isArray(rawGrid) && rawGrid.length > 0;
  const grid = [];
  for (let r = 0; r < rows; r++) {
    const row = [];
    const srcRow = hasGrid && Array.isArray(rawGrid[r]) ? rawGrid[r] : null;
    for (let c = 0; c < cols; c++) {
      row.push(hasGrid ? !!(srcRow && srcRow[c]) : !!fullScreen);
    }
    grid.push(row);
  }
  return grid;
}

function countActiveCells(grid) {
  let n = 0;
  for (let r = 0; r < grid.length; r++) {
    const row = grid[r];
    if (!Array.isArray(row)) continue;
    for (let c = 0; c < row.length; c++) {
      if (row[c]) n++;
    }
  }
  return n;
}

function renderHikMotion(tile, data) {
  const host = $('hik-motion-host');
  if (!host) return;
  detachMotionDrag();

  const grid = normalizeMotionGrid(data?.grid, !!data?.fullScreen);
  const rows = grid.length || MOTION_ROWS;
  const cols = (grid[0] && grid[0].length) || MOTION_COLS;
  const totalCells = rows * cols;
  const cellCount = countActiveCells(grid);
  const sensMax = Number(data?.sensitivityMax) > 0
    ? clampInt(data.sensitivityMax, 1, 100, 5)
    : (Number(data?.sensitivity) > 5 ? 100 : 5);
  hikMotionState = {
    enabled: !!data?.enabled,
    sensitivity: clampInt(data?.sensitivity, 0, sensMax, sensMax > 5 ? 50 : 3),
    sensMax,
    rows,
    cols,
    totalCells,
    fullScreen: !!data?.fullScreen || cellCount === totalCells,
    grid,
    recordTrigger: !!data?.recordTrigger,
    notifyCenter: !!data?.notifyCenter,
    audibleWarning: !!data?.audibleWarning,
    monitorWarning: !!data?.monitorWarning,
    emailWarning: !!data?.emailWarning,
    schedule24x7: data?.schedule24x7 !== undefined ? !!data.schedule24x7 : true,
  };

  const cellsHtml = [];
  for (let r = 0; r < rows; r++) {
    for (let c = 0; c < cols; c++) {
      const on = grid[r][c];
      cellsHtml.push(
        `<div class="motion-cell${on ? ' is-active' : ''}" data-r="${r}" data-c="${c}" role="gridcell" aria-selected="${on ? 'true' : 'false'}"></div>`,
      );
    }
  }
  const gridInlineStyle = ` style="grid-template-columns:repeat(${cols},minmax(0,1fr));grid-template-rows:repeat(${rows},minmax(0,1fr))"`;
  const seedDims = resolveMotionSeedDims(tile, data);
  const seedAspect = `${seedDims.w} / ${seedDims.h}`;
  const seedRatioLabel = formatAspectRatioLabel(seedDims.w, seedDims.h);
  const initialRatioText = seedDims.exact ? formatMotionRatioBadge(seedDims.w, seedDims.h) : seedRatioLabel;
  let bgHidden = !!(
    motionBgPrefs &&
    motionBgPrefs.camId === tile.camId &&
    motionBgPrefs.channel === tile.channel &&
    motionBgPrefs.hidden
  );
  const sensHint = sensMax > 5
    ? `0 = Thấp nhất · ${Math.round(sensMax / 2)} = Trung bình · ${sensMax} = Nhạy nhất`
    : '0 = Thấp nhất · 3 = Trung bình · 5 = Nhạy nhất';
  const headingTitle = isSeetong()
    ? `Phát hiện chuyển động (Motion Detection — K${tile.channel + 1})`
    : `1. Phát hiện chuyển động (Motion Detection — K${tile.channel + 1})`;

  host.innerHTML = `
    <section class="pf-group" data-testid="hik-motion-section">
      <header class="pf-group-head">
        <h4 class="pf-group-title">${escapeHtml(headingTitle)}</h4>
        <span class="badge ${hikMotionState.enabled ? 'ok' : ''}" id="hik-md-status-badge">${hikMotionState.enabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row">
          <label class="pf-toggle-row" for="hik-md-enabled">
            <input type="checkbox" id="hik-md-enabled" data-testid="hik-md-enabled" ${hikMotionState.enabled ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật phát hiện chuyển động</span>
          </label>
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="hik-md-sched247">
            <input type="checkbox" id="hik-md-sched247" data-testid="hik-md-sched247" ${hikMotionState.schedule24x7 ? 'checked' : ''}>
            <span class="pf-toggle-label">Lịch kích hoạt 24/7 (cả tuần)</span>
          </label>
        </div>
        <div class="field field-sm pf-row pf-row-wide">
          <label for="hik-md-sens">Độ nhạy chuyển động (0–${sensMax})</label>
          <div class="range-row">
            <input type="range" id="hik-md-sens" data-testid="hik-md-sens" min="0" max="${sensMax}" step="1" value="${hikMotionState.sensitivity}">
            <output class="pf-range-out" id="hik-md-sens-out" for="hik-md-sens">${hikMotionState.sensitivity}</output>
          </div>
          <span class="muted" style="font-size:0.75rem">${sensHint}</span>
        </div>

        <div class="pf-row pf-row-wide">
          <div class="ai-section-head motion-grid-head">
            <span style="font-size:0.84rem;font-weight:600">Vùng phát hiện (Lưới ${cols}×${rows} — nhấn/kéo để vẽ vùng)</span>
            <div class="motion-grid-badges">
              <span class="badge motion-ratio-badge" id="hik-md-ratio" data-testid="hik-md-ratio">${escapeHtml(initialRatioText)}</span>
              <span class="badge info" id="hik-md-cell-count">${cellCount} / ${totalCells} ô</span>
            </div>
          </div>
          <div class="row motion-toolbar">
            <button type="button" class="btn btn-sm btn-secondary${hikMotionState.fullScreen ? ' is-active' : ''}" id="hik-md-fullscreen" data-testid="hik-md-fullscreen" aria-pressed="${hikMotionState.fullScreen ? 'true' : 'false'}">Toàn màn hình</button>
            <button type="button" class="btn btn-sm btn-ghost" id="hik-md-select-all" data-testid="hik-md-select-all">Chọn hết</button>
            <button type="button" class="btn btn-sm btn-ghost" id="hik-md-clear-all" data-testid="hik-md-clear-all">Xóa hết</button>
            <span class="motion-toolbar-sep" aria-hidden="true"></span>
            <button type="button" class="btn btn-sm btn-ghost" id="hik-md-snap-refresh" data-testid="hik-md-snap-refresh">Chụp lại ảnh nền</button>
            <button type="button" class="btn btn-sm btn-ghost${bgHidden ? '' : ' is-active'}" id="hik-md-bg-toggle" data-testid="hik-md-bg-toggle" aria-pressed="${bgHidden ? 'false' : 'true'}" title="${bgHidden ? 'Hiện lại ảnh nền camera' : 'Ẩn ảnh nền để xem lưới thuần'}">Ảnh nền</button>
          </div>
          <div class="motion-grid-wrap">
            <div class="motion-grid-stage is-bg-loading${bgHidden ? ' is-bg-hidden' : ''}" id="hik-md-stage" data-testid="hik-md-stage" style="aspect-ratio:${seedAspect}">
              <img class="motion-grid-bg" id="hik-md-bg" data-testid="hik-md-bg" alt="Ảnh nền camera để căn vùng chuyển động" draggable="false">
              <div class="motion-grid" id="hik-md-grid" data-testid="hik-md-grid" role="grid" aria-label="Lưới phát hiện chuyển động ${cols}x${rows}"${gridInlineStyle}>
                ${cellsHtml.join('')}
              </div>
              <span class="motion-grid-loading-pill" aria-hidden="true">Đang chụp ảnh nền…</span>
            </div>
            <div class="motion-grid-hint" id="hik-md-bg-hint" data-testid="hik-md-bg-hint" role="status" aria-live="polite"></div>
          </div>
        </div>

        <div class="pf-row pf-row-wide">
          <div style="font-size:0.84rem;font-weight:600;margin-bottom:6px">Liên kết hành động khi có chuyển động</div>
          <div class="ai-linkage-grid">
            <label class="pf-toggle-row" for="hik-md-record">
              <input type="checkbox" id="hik-md-record" data-testid="hik-md-record" ${hikMotionState.recordTrigger ? 'checked' : ''}>
              <span class="pf-toggle-label">Ghi thẻ nhớ / ổ cứng</span>
            </label>
            <label class="pf-toggle-row" for="hik-md-notify">
              <input type="checkbox" id="hik-md-notify" data-testid="hik-md-notify" ${hikMotionState.notifyCenter ? 'checked' : ''}>
              <span class="pf-toggle-label">Đẩy trung tâm / App</span>
            </label>
            <label class="pf-toggle-row" for="hik-md-audible">
              <input type="checkbox" id="hik-md-audible" data-testid="hik-md-audible" ${hikMotionState.audibleWarning ? 'checked' : ''}>
              <span class="pf-toggle-label">Còi / Tiếng bíp</span>
            </label>
            <label class="pf-toggle-row" for="hik-md-monitor">
              <input type="checkbox" id="hik-md-monitor" data-testid="hik-md-monitor" ${hikMotionState.monitorWarning ? 'checked' : ''}>
              <span class="pf-toggle-label">Cảnh báo màn hình</span>
            </label>
            <label class="pf-toggle-row" for="hik-md-email">
              <input type="checkbox" id="hik-md-email" data-testid="hik-md-email" ${hikMotionState.emailWarning ? 'checked' : ''}>
              <span class="pf-toggle-label">Gửi Email</span>
            </label>
          </div>
        </div>

        <div class="pf-row pf-row-wide">
          <div class="msg" id="hik-md-msg"></div>
          <div class="row" style="margin-top:8px">
            <button type="button" class="btn btn-primary" id="hik-md-save" data-testid="detail-save-motion">Lưu phát hiện chuyển động</button>
          </div>
        </div>
      </div>
    </section>
  `;

  const stageEl = $('hik-md-stage');
  const bgImg = $('hik-md-bg');
  const ratioEl = $('hik-md-ratio');
  const bgHintEl = $('hik-md-bg-hint');
  const refreshBtn = $('hik-md-snap-refresh');
  const bgToggleBtn = $('hik-md-bg-toggle');
  const gridEl = $('hik-md-grid');
  const countEl = $('hik-md-cell-count');
  const fsBtn = $('hik-md-fullscreen');

  let activeSnapGen = 0;

  const onBgLoad = () => {
    if (activeSnapGen !== motionSnapGen || !ctx || ctx.tile !== tile || !stageEl?.isConnected) return;
    stageEl.classList.remove('is-bg-loading', 'is-bg-error');
    if (refreshBtn && refreshBtn.isConnected) setBusy(refreshBtn, false);
    const nw = bgImg?.naturalWidth || 0;
    const nh = bgImg?.naturalHeight || 0;
    if (nw > 0 && nh > 0) {
      stageEl.style.aspectRatio = `${nw} / ${nh}`;
      stageEl.classList.add('has-bg');
      motionBgPrefs = {
        camId: tile.camId,
        channel: tile.channel,
        hidden: bgHidden,
        naturalWidth: nw,
        naturalHeight: nh,
      };
      if (ratioEl) ratioEl.textContent = formatMotionRatioBadge(nw, nh);
      if (bgHintEl) bgHintEl.textContent = '';
    } else {
      stageEl.classList.remove('has-bg');
      stageEl.classList.add('is-bg-error');
      if (bgHintEl) bgHintEl.textContent = 'Chưa tải được ảnh nền — vẫn có thể vẽ lưới bình thường';
    }
  };

  const onBgError = () => {
    if (activeSnapGen !== motionSnapGen || !ctx || ctx.tile !== tile || !stageEl?.isConnected) return;
    stageEl.classList.remove('is-bg-loading', 'has-bg');
    stageEl.classList.add('is-bg-error');
    if (refreshBtn && refreshBtn.isConnected) setBusy(refreshBtn, false);
    if (bgHintEl) bgHintEl.textContent = 'Chưa tải được ảnh nền — vẫn có thể vẽ lưới bình thường';
  };

  const loadMotionSnapshot = (forceRefresh = false) => {
    if (!bgImg || !stageEl || !stageEl.isConnected) return;
    activeSnapGen = ++motionSnapGen;
    stageEl.classList.add('is-bg-loading');
    stageEl.classList.remove('is-bg-error');
    if (bgHintEl) bgHintEl.textContent = '';
    if (forceRefresh && refreshBtn) {
      setBusy(refreshBtn, true, 'Đang chụp...');
    }
    const ts = nextMotionSnapTs();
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

  const syncGridCounters = () => {
    const cnt = countActiveCells(hikMotionState.grid);
    hikMotionState.fullScreen = cnt === hikMotionState.totalCells;
    if (countEl) countEl.textContent = `${cnt} / ${hikMotionState.totalCells} ô`;
    if (fsBtn) {
      fsBtn.classList.toggle('is-active', hikMotionState.fullScreen);
      fsBtn.setAttribute('aria-pressed', hikMotionState.fullScreen ? 'true' : 'false');
    }
  };

  const applyCell = (cellEl, value) => {
    if (!cellEl || !cellEl.classList.contains('motion-cell')) return;
    const r = parseInt(cellEl.dataset.r, 10);
    const c = parseInt(cellEl.dataset.c, 10);
    if (!Number.isFinite(r) || !Number.isFinite(c) || !hikMotionState.grid[r]) return;
    if (hikMotionState.grid[r][c] === value) return;
    hikMotionState.grid[r][c] = value;
    cellEl.classList.toggle('is-active', value);
    cellEl.setAttribute('aria-selected', value ? 'true' : 'false');
    syncGridCounters();
  };

  const setAllCells = value => {
    for (let r = 0; r < hikMotionState.rows; r++) {
      for (let c = 0; c < hikMotionState.cols; c++) {
        hikMotionState.grid[r][c] = value;
      }
    }
    gridEl?.querySelectorAll('.motion-cell').forEach(cell => {
      cell.classList.toggle('is-active', value);
      cell.setAttribute('aria-selected', value ? 'true' : 'false');
    });
    syncGridCounters();
  };

  let dragging = false;
  let paintVal = true;

  const onPointerDown = ev => {
    const cell = ev.target.closest('.motion-cell');
    if (!cell || !gridEl?.contains(cell)) return;
    ev.preventDefault();
    const r = parseInt(cell.dataset.r, 10);
    const c = parseInt(cell.dataset.c, 10);
    paintVal = !hikMotionState.grid[r]?.[c];
    dragging = true;
    applyCell(cell, paintVal);
  };

  const onPointerMove = ev => {
    if (!dragging) return;
    const hit = document.elementFromPoint(ev.clientX, ev.clientY);
    const cell = hit && hit.closest ? hit.closest('.motion-cell') : null;
    if (cell && gridEl?.contains(cell)) {
      applyCell(cell, paintVal);
    }
  };

  const stopDrag = () => { dragging = false; };

  gridEl?.addEventListener('pointerdown', onPointerDown);
  window.addEventListener('pointermove', onPointerMove);
  window.addEventListener('pointerup', stopDrag);
  window.addEventListener('pointercancel', stopDrag);
  cleanupMotionDrag = () => {
    motionSnapGen++;
    gridEl?.removeEventListener('pointerdown', onPointerDown);
    window.removeEventListener('pointermove', onPointerMove);
    window.removeEventListener('pointerup', stopDrag);
    window.removeEventListener('pointercancel', stopDrag);
    bgImg?.removeEventListener('load', onBgLoad);
    bgImg?.removeEventListener('error', onBgError);
  };

  $('hik-md-enabled')?.addEventListener('change', ev => {
    const on = ev.currentTarget.checked;
    const badge = $('hik-md-status-badge');
    if (badge) {
      badge.textContent = on ? 'Đang BẬT' : 'Đang TẮT';
      badge.className = 'badge' + (on ? ' ok' : '');
    }
  });

  $('hik-md-sens')?.addEventListener('input', ev => {
    const out = $('hik-md-sens-out');
    if (out) out.textContent = ev.currentTarget.value;
  });

  $('hik-md-fullscreen')?.addEventListener('click', () => setAllCells(true));
  $('hik-md-select-all')?.addEventListener('click', () => setAllCells(true));
  $('hik-md-clear-all')?.addEventListener('click', () => setAllCells(false));

  refreshBtn?.addEventListener('click', () => loadMotionSnapshot(true));
  bgToggleBtn?.addEventListener('click', () => {
    bgHidden = !bgHidden;
    stageEl?.classList.toggle('is-bg-hidden', bgHidden);
    bgToggleBtn.setAttribute('aria-pressed', bgHidden ? 'false' : 'true');
    bgToggleBtn.classList.toggle('is-active', !bgHidden);
    bgToggleBtn.title = bgHidden ? 'Hiện lại ảnh nền camera' : 'Ẩn ảnh nền để xem lưới thuần';
    motionBgPrefs = {
      camId: tile.camId,
      channel: tile.channel,
      hidden: bgHidden,
      naturalWidth: motionBgPrefs?.camId === tile.camId && motionBgPrefs?.channel === tile.channel ? motionBgPrefs.naturalWidth : 0,
      naturalHeight: motionBgPrefs?.camId === tile.camId && motionBgPrefs?.channel === tile.channel ? motionBgPrefs.naturalHeight : 0,
    };
  });

  $('hik-md-save')?.addEventListener('click', () => onSaveHikMotion(tile));

  loadMotionSnapshot(false);
}

async function onSaveHikMotion(tile) {
  if (!ctx || ctx.tile !== tile || !hikMotionState) return;
  const btn = $('hik-md-save');
  const cellCount = countActiveCells(hikMotionState.grid);
  const fullScreen = cellCount === hikMotionState.totalCells;

  const body = {
    id: tile.camId,
    channel: tile.channel,
    enabled: !!$('hik-md-enabled')?.checked,
    sensitivity: clampInt($('hik-md-sens')?.value, 0, hikMotionState.sensMax, 3),
    fullScreen,
    grid: hikMotionState.grid.map(row => row.map(Boolean)),
    recordTrigger: !!$('hik-md-record')?.checked,
    notifyCenter: !!$('hik-md-notify')?.checked,
    audibleWarning: !!$('hik-md-audible')?.checked,
    monitorWarning: !!$('hik-md-monitor')?.checked,
    emailWarning: !!$('hik-md-email')?.checked,
    schedule24x7: !!$('hik-md-sched247')?.checked,
    timeoutSeconds: store.timeoutSec(),
  };

  setBusy(btn, true, 'Đang lưu...');
  setScopedMsg('hik-md-msg', '');
  try {
    const res = await api.post('api/motion', body);
    if (!ctx || ctx.tile !== tile) return;
    if (res && res.motion) {
      renderHikMotion(tile, res.motion);
    }
    setScopedMsg('hik-md-msg', `Đã lưu cấu hình phát hiện chuyển động (${body.enabled ? 'BẬT' : 'TẮT'}, độ nhạy ${body.sensitivity}, ${cellCount} ô).`, 'ok');
    showToast('Đã lưu phát hiện chuyển động.', 'ok');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setScopedMsg('hik-md-msg', 'Lỗi lưu chuyển động: ' + e.message, 'err');
    showToast('Lỗi lưu chuyển động: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

/* ---------- Dahua Smart Motion Detection (SMD 4.0) ---------- */

function normalizeSmdSensitivity(raw) {
  const s = String(raw || '').toLowerCase();
  if (s === 'low') return 'Low';
  if (s === 'high') return 'High';
  return 'Middle';
}

function renderDahuaSmd(tile, data) {
  const host = $('dahua-smd-host');
  if (!host) return;
  if (!data || data.supported === false) {
    dahuaSmdState = null;
    host.innerHTML = '';
    return;
  }

  dahuaSmdState = {
    enabled: data.enabled !== undefined ? !!data.enabled : !!data.enable,
    sensitivity: normalizeSmdSensitivity(data.sensitivity),
    human: !!data.human,
    vehicle: !!data.vehicle,
    animal: !!data.animal,
  };

  const sensOpts = SMD_SENS_OPTIONS.map(([val, label]) =>
    `<option value="${escapeHtml(val)}" ${val === dahuaSmdState.sensitivity ? 'selected' : ''}>${escapeHtml(label)}</option>`
  ).join('');

  const tvt = isTVT();
  const xm = isXiongmai();
  const tiandy = isTiandy();
  const uniview = isUniview();
  const tplink = isTPLink();
  const raysharp = isRaysharp();
  const smdTitle = tvt
    ? 'Phát hiện thông minh (TVT SMD — Người / Xe / Xe máy)'
    : (xm
      ? 'Phát hiện thông minh (XMEye SMD / PEA — Người / Xe)'
      : (tiandy
        ? 'Phát hiện thông minh (Tiandy AI — Người / Xe)'
        : (uniview
          ? 'Phát hiện thông minh (Uniview UMD / SMD — Người / Xe)'
          : (tplink
            ? 'Phát hiện thông minh (TP-Link SMD — Người / Xe / Thú cưng)'
            : (raysharp
              ? 'Phát hiện thông minh (Raysharp SMD — Người / Xe)'
              : 'Smart Motion Detection (SMD 4.0 — Người / Xe / Thú cưng)')))));
  const smdEnableLabel = tvt
    ? 'Bật TVT ObjectFilter / SMD (lọc báo động theo đối tượng)'
    : (xm
      ? 'Bật XMEye SMD / PEA (nhận diện Người / Xe)'
      : (uniview
        ? 'Bật Uniview Ultra Motion Detection (lọc Người / Xe)'
        : (tplink
          ? 'Bật TP-Link Smart Detection (nhận diện Người / Xe / Thú cưng)'
          : (tiandy
            ? 'Bật Tiandy AI Human / Smart Detection'
            : (raysharp
              ? 'Bật Raysharp SMD (lọc Người / Xe)'
              : 'Bật SMD 4.0 (lọc báo động giả theo đối tượng AI)')))));
  const thirdObjLabel = tvt ? '🏍️ Xe máy / Khác (Motor)' : '🐾 Thú cưng (Animal)';

  host.innerHTML = `
    <section class="pf-group section-gap" data-testid="dahua-smd-section">
      <header class="pf-group-head">
        <h4 class="pf-group-title">${escapeHtml(smdTitle)}</h4>
        <span class="badge ${dahuaSmdState.enabled ? 'ok' : ''}" id="dahua-smd-badge" data-testid="smd-status-badge">${dahuaSmdState.enabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row">
          <label class="pf-toggle-row" for="smd-enabled">
            <input type="checkbox" id="smd-enabled" data-testid="smd-enabled" ${dahuaSmdState.enabled ? 'checked' : ''}>
            <span class="pf-toggle-label">${escapeHtml(smdEnableLabel)}</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-smd-dep="1">
          <label for="smd-sensitivity">Độ nhạy SMD</label>
          <select id="smd-sensitivity" data-testid="smd-sensitivity">${sensOpts}</select>
        </div>
        <div class="pf-row pf-row-wide" data-smd-dep="1">
          <div style="font-size:0.84rem;font-weight:600;margin-bottom:6px">Đối tượng nhận diện kích hoạt báo động</div>
          <div class="ai-linkage-grid">
            <label class="pf-toggle-row" for="smd-human">
              <input type="checkbox" id="smd-human" data-testid="smd-human" ${dahuaSmdState.human ? 'checked' : ''}>
              <span class="pf-toggle-label">🚶 Người (Human)</span>
            </label>
            <label class="pf-toggle-row" for="smd-vehicle">
              <input type="checkbox" id="smd-vehicle" data-testid="smd-vehicle" ${dahuaSmdState.vehicle ? 'checked' : ''}>
              <span class="pf-toggle-label">🚗 Xe cộ (Vehicle)</span>
            </label>
            <label class="pf-toggle-row" for="smd-animal">
              <input type="checkbox" id="smd-animal" data-testid="smd-animal" ${dahuaSmdState.animal ? 'checked' : ''}>
              <span class="pf-toggle-label">${escapeHtml(thirdObjLabel)}</span>
            </label>
          </div>
        </div>
        <div class="pf-row pf-row-wide">
          <div class="msg" id="dahua-smd-msg"></div>
          <div class="row" style="margin-top:8px">
            <button type="button" class="btn btn-primary" id="dahua-smd-save" data-testid="detail-save-smd">Lưu cấu hình SMD</button>
          </div>
        </div>
      </div>
    </section>
  `;

  const syncDim = () => {
    const on = !!$('smd-enabled')?.checked;
    const badge = $('dahua-smd-badge');
    if (badge) {
      badge.textContent = on ? 'Đang BẬT' : 'Đang TẮT';
      badge.className = 'badge' + (on ? ' ok' : '');
    }
    host.querySelectorAll('[data-smd-dep]').forEach(el => el.classList.toggle('is-dimmed', !on));
  };
  syncDim();
  $('smd-enabled')?.addEventListener('change', syncDim);
  $('dahua-smd-save')?.addEventListener('click', () => onSaveDahuaSmd(tile));
}

async function onSaveDahuaSmd(tile) {
  if (!ctx || ctx.tile !== tile || !dahuaSmdState) return;
  const btn = $('dahua-smd-save');
  const body = {
    id: tile.camId,
    channel: tile.channel,
    enabled: !!$('smd-enabled')?.checked,
    sensitivity: $('smd-sensitivity')?.value || 'Middle',
    human: !!$('smd-human')?.checked,
    vehicle: !!$('smd-vehicle')?.checked,
    animal: !!$('smd-animal')?.checked,
    timeoutSeconds: store.timeoutSec(),
  };

  setBusy(btn, true, 'Đang lưu...');
  setScopedMsg('dahua-smd-msg', '');
  try {
    const res = await api.post('api/smd', body);
    if (!ctx || ctx.tile !== tile) return;
    const next = (res && (res.smd || (typeof res.enabled === 'boolean' || typeof res.enable === 'boolean' ? res : null))) || body;
    renderDahuaSmd(tile, { ...next, supported: true });
    setScopedMsg('dahua-smd-msg', `Đã lưu SMD 4.0 (${body.enabled ? 'BẬT' : 'TẮT'} · độ nhạy ${body.sensitivity}).`, 'ok');
    showToast('Đã lưu cấu hình SMD 4.0.', 'ok');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setScopedMsg('dahua-smd-msg', 'Lỗi lưu SMD 4.0: ' + e.message, 'err');
    showToast('Lỗi lưu SMD 4.0: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

/* ---------- 5 System Exception Linkages ---------- */

function normalizeExceptionItems(rawItems) {
  const byKey = new Map();
  if (Array.isArray(rawItems)) {
    for (const item of rawItems) {
      if (item && item.key) byKey.set(item.key, item);
    }
  }
  const orderedKeys = [...EXCEPTION_ORDER];
  for (const k of byKey.keys()) {
    if (!orderedKeys.includes(k)) orderedKeys.push(k);
  }
  return orderedKeys.map(key => {
    const src = byKey.get(key) || {};
    return {
      key,
      label: EXCEPTION_LABELS[key] || src.label || key,
      rawLabel: src.label || EXCEPTION_LABELS[key] || key,
      monitorWarning: !!src.monitorWarning,
      audibleWarning: !!src.audibleWarning,
      notifyCenter: !!src.notifyCenter,
      alarmOut: !!src.alarmOut,
      email: !!src.email,
    };
  });
}

function renderHikExceptions(tile, data) {
  const host = $('hik-exceptions-host');
  if (!host) return;
  if (!data || data.supported === false || (Array.isArray(data.items) && data.items.length === 0 && isSeetong())) {
    hikExceptionsState = null;
    host.innerHTML = '';
    return;
  }

  hikExceptionsState = normalizeExceptionItems(data?.items);

  const rowsHtml = hikExceptionsState.map((item, idx) => `
    <tr data-exc-key="${escapeHtml(item.key)}">
      <td><strong>${escapeHtml(item.label)}</strong></td>
      <td style="text-align:center"><input type="checkbox" class="exc-cb" data-exc-idx="${idx}" data-exc-field="audibleWarning" aria-label="${escapeHtml(item.label)} — Âm báo" ${item.audibleWarning ? 'checked' : ''}></td>
      <td style="text-align:center"><input type="checkbox" class="exc-cb" data-exc-idx="${idx}" data-exc-field="notifyCenter" aria-label="${escapeHtml(item.label)} — Đẩy trung tâm" ${item.notifyCenter ? 'checked' : ''}></td>
      <td style="text-align:center"><input type="checkbox" class="exc-cb" data-exc-idx="${idx}" data-exc-field="monitorWarning" aria-label="${escapeHtml(item.label)} — Màn hình" ${item.monitorWarning ? 'checked' : ''}></td>
      <td style="text-align:center"><input type="checkbox" class="exc-cb" data-exc-idx="${idx}" data-exc-field="email" aria-label="${escapeHtml(item.label)} — Email" ${item.email ? 'checked' : ''}></td>
    </tr>
  `).join('');

  const authBadge = data?.authorityLimited
    ? '<span class="badge warn" data-testid="exc-authority-limited">🔒 Giới hạn quyền</span>'
    : '';

  host.innerHTML = `
    <section class="pf-group section-gap" data-testid="hik-exceptions-section">
      <header class="pf-group-head">
        <h4 class="pf-group-title">2. Cảnh báo Ngoại lệ hệ thống (Exceptions)</h4>
        <div class="row" style="gap:6px;margin:0">${authBadge}<span class="pf-group-badge">${hikExceptionsState.length} sự kiện</span></div>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide">
          <p class="muted" style="margin-bottom:8px;font-size:0.8rem">Chọn hành động cảnh báo khi thiết bị gặp sự cố lưu trữ, mạng hoặc đăng nhập trái phép.</p>
          <div class="table-wrap">
            <table class="mini-table exceptions-table">
              <thead>
                <tr>
                  <th>Sự kiện ngoại lệ</th>
                  <th style="text-align:center">Âm báo</th>
                  <th style="text-align:center">Đẩy trung tâm</th>
                  <th style="text-align:center">Màn hình</th>
                  <th style="text-align:center">Email</th>
                </tr>
              </thead>
              <tbody>${rowsHtml}</tbody>
            </table>
          </div>
        </div>
        <div class="pf-row pf-row-wide">
          <div class="msg" id="hik-exc-msg"></div>
          <div class="row" style="margin-top:8px">
            <button type="button" class="btn btn-primary" id="hik-exc-save" data-testid="detail-save-exceptions">Lưu cảnh báo ngoại lệ</button>
          </div>
        </div>
      </div>
    </section>
  `;

  $('hik-exc-save')?.addEventListener('click', () => onSaveHikExceptions(tile));
}

async function onSaveHikExceptions(tile) {
  if (!ctx || ctx.tile !== tile || !hikExceptionsState) return;
  const host = $('hik-exceptions-host');
  const btn = $('hik-exc-save');

  const items = hikExceptionsState.map(it => ({
    key: it.key,
    label: it.rawLabel,
    monitorWarning: it.monitorWarning,
    audibleWarning: it.audibleWarning,
    notifyCenter: it.notifyCenter,
    alarmOut: it.alarmOut,
    email: it.email,
  }));

  host?.querySelectorAll('.exc-cb').forEach(cb => {
    const idx = parseInt(cb.dataset.excIdx, 10);
    const field = cb.dataset.excField;
    if (items[idx] && field in items[idx]) {
      items[idx][field] = cb.checked;
    }
  });

  setBusy(btn, true, 'Đang lưu...');
  setScopedMsg('hik-exc-msg', '');
  try {
    const res = await api.post('api/exceptions', {
      id: tile.camId,
      items,
      timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    if (res && res.exceptions) {
      renderHikExceptions(tile, res.exceptions);
    }
    setScopedMsg('hik-exc-msg', 'Đã lưu cấu hình cảnh báo ngoại lệ.', 'ok');
    showToast('Đã lưu cảnh báo ngoại lệ.', 'ok');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setScopedMsg('hik-exc-msg', 'Lỗi lưu cảnh báo ngoại lệ: ' + e.message, 'err');
    showToast('Lỗi lưu cảnh báo ngoại lệ: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function loadMotionEvents(tile) {
  const body = $('ce-ai-body');
  if (!tile || !body) return;
  const timeoutSeconds = store.timeoutSec();
  const dahua = isDahua();
  const seetong = isSeetong();
  const tvt = isTVT();
  const xm = isXiongmai();
  const tiandy = isTiandy();
  const uniview = isUniview();
  const tplink = isTPLink();
  const onvif = isONVIF();
  const gracefulVendor = tvt || xm || tiandy || uniview || tplink || onvif;
  const hasSmd = supportsSmd();

  const [motionRes, excRes, smdRes] = await Promise.allSettled([
    api.get('api/motion', { id: tile.camId, channel: tile.channel, timeoutSeconds }),
    seetong ? Promise.resolve({ supported: false }) : api.get('api/exceptions', { id: tile.camId, timeoutSeconds }),
    hasSmd ? api.get('api/smd', { id: tile.camId, channel: tile.channel, timeoutSeconds }) : Promise.resolve({ supported: false }),
  ]);
  if (!ctx || ctx.tile !== tile) return;

  body.innerHTML = '<div id="hik-motion-host"></div><div id="dahua-smd-host"></div><div id="hik-exceptions-host"></div>';

  let renderedCount = 0;

  if (motionRes.status === 'fulfilled' && motionRes.value && typeof motionRes.value === 'object' && motionRes.value.supported !== false) {
    renderHikMotion(tile, motionRes.value);
    renderedCount++;
  } else if (gracefulVendor && motionRes.status === 'rejected' && isAuthorityDeniedErr(motionRes.reason)) {
    renderAuthorityNotice('hik-motion-host', 'Phát hiện chuyển động (Motion Detection)', 'motion-authority-notice');
    renderedCount++;
  } else if (!dahua && !seetong && !gracefulVendor) {
    const reason = motionRes.status === 'rejected' ? motionRes.reason?.message : 'không có dữ liệu';
    $('hik-motion-host').innerHTML = `<p class="msg warn">Không đọc được cấu hình phát hiện chuyển động: ${escapeHtml(reason || 'chưa hỗ trợ')}.</p>`;
  }

  if (hasSmd && smdRes && smdRes.status === 'fulfilled' && smdRes.value && typeof smdRes.value === 'object' && smdRes.value.supported !== false) {
    renderDahuaSmd(tile, smdRes.value);
    renderedCount++;
  } else if (gracefulVendor && smdRes && smdRes.status === 'rejected' && isAuthorityDeniedErr(smdRes.reason)) {
    renderAuthorityNotice('dahua-smd-host', 'Phát hiện thông minh (SMD)', 'smd-authority-notice');
    renderedCount++;
  }

  if (!seetong && excRes.status === 'fulfilled' && excRes.value && typeof excRes.value === 'object' && excRes.value.supported !== false) {
    renderHikExceptions(tile, excRes.value);
    renderedCount++;
  } else if (gracefulVendor && excRes.status === 'rejected' && isAuthorityDeniedErr(excRes.reason)) {
    renderAuthorityNotice('hik-exceptions-host', 'Cảnh báo Ngoại lệ (Exceptions)', 'exceptions-authority-notice');
    renderedCount++;
  } else if (!dahua && !seetong && !gracefulVendor) {
    const reason = excRes.status === 'rejected' ? excRes.reason?.message : 'không có dữ liệu';
    $('hik-exceptions-host').innerHTML = `<p class="msg warn section-gap">Không đọc được cấu hình cảnh báo ngoại lệ: ${escapeHtml(reason || 'chưa hỗ trợ')}.</p>`;
  }

  if (onvif && renderedCount === 0) {
    const authErr = (motionRes.status === 'rejected' && isAuthorityDeniedErr(motionRes.reason)) ||
      (excRes.status === 'rejected' && isAuthorityDeniedErr(excRes.reason));
    $('hik-motion-host').innerHTML = degradedBannerHtml('Chuyển động & Sự kiện ONVIF', authErr ? 'authority' : 'unsupported', 'ai-degraded-notice');
  } else if ((dahua || gracefulVendor) && renderedCount === 0) {
    $('hik-motion-host').innerHTML = degradedBannerHtml('Chuyển động, SMD & Ngoại lệ', 'unsupported', 'ai-degraded-notice');
  } else if (seetong && renderedCount === 0) {
    $('hik-motion-host').innerHTML = '<p class="muted">Thiết bị Seetong này chưa bật hoặc không hỗ trợ cấu hình phát hiện chuyển động.</p>';
  }
}

/* ---------- Raysharp AI & Live SSE Workspace (Preserved 100%) ---------- */

function renderEventRows(events) {
  const tbody = $('ce-ai-events-tbody');
  if (!tbody) return;
  if (!events.length) {
    tbody.innerHTML = '<tr><td colspan="4" class="empty-hint">Chưa có sự kiện AI nào được ghi nhận.</td></tr>';
    return;
  }
  tbody.innerHTML = events.map(ev => {
    const ts = ev.timestamp || ev.received_at || ev.receivedAt || '';
    const ch = ev.channel || 1;
    const chKey = ev.channel_key || ev.channelKey || '';
    const type = ev.event_type || ev.eventType || 'event';
    const sub = ev.raw_sub_type || ev.rawSubType || '';
    return `<tr>
      <td><code>${escapeHtml(ts)}</code></td>
      <td>K${escapeHtml(String(ch))}${chKey ? ` (${escapeHtml(chKey)})` : ''}</td>
      <td><b>${escapeHtml(type)}</b>${sub ? ` <span class="muted">(${escapeHtml(sub)})</span>` : ''}</td>
      <td>${escapeHtml(ev.source || '')}</td>
    </tr>`;
  }).join('');
}

function openLiveEventStream(tile) {
  close();
  const setStatus = (text, cls) => {
    const badge = $('ai-stream-status');
    if (badge) { badge.textContent = text; badge.className = 'badge' + (cls ? ' ' + cls : ''); }
  };
  setStatus('🟢 Live SSE', 'ok');
  eventStream = api.openEventSource('api/events/stream', {
    onMessage: ev => {
      if (!ctx || ctx.tile !== tile) return;
      try {
        const item = JSON.parse(ev.data);
        const devId = item.device_id || item.deviceId || '';
        if (devId && devId !== tile.camId) return;
        if (item.id && liveEvents.some(x => x.id === item.id)) return;
        liveEvents = [item, ...liveEvents].slice(0, MAX_FEED_ITEMS);
        renderEventRows(liveEvents);
        const totalEl = $('ai-total-events');
        if (totalEl) totalEl.textContent = String((parseInt(totalEl.textContent, 10) || 0) + 1);
      } catch (_) {}
    },
    onError: () => setStatus('🟡 Kết nối lại...', 'warn'),
    onReconnect: async () => {
      setStatus('🟢 Live SSE', 'ok');
      try {
        const res = await api.get('api/events/list', { device_id: tile.camId, limit: 20 });
        if (!ctx || ctx.tile !== tile) return;
        liveEvents = (res && res.events) || [];
        renderEventRows(liveEvents);
      } catch (_) {}
    },
  });
}

function renderLinkageFields(data) {
  const obj = (data && typeof data === 'object') ? data : {};
  const bools = Object.entries(obj).filter(([, v]) => typeof v === 'boolean');
  const entries = bools.length ? bools : DEFAULT_LINKAGE_KEYS.map(k => [k, !!obj[k]]);
  return entries.map(([k, v]) => `
    <label class="checkbox-row compact">
      <input type="checkbox" class="ai-linkage-cb" data-linkage-key="${escapeHtml(k)}" ${v ? 'checked' : ''}>
      <span>${escapeHtml(k)}</span>
    </label>`).join('');
}

async function openAbilityEditor(tile, ability) {
  const ed = $('ce-ai-ability-editor');
  if (!ed) return;
  ed.innerHTML = '<span class="spinner"></span>';
  try {
    const params = { id: tile.camId, channel: tile.channel, ability };
    const [setRes, linkRes] = await Promise.all([
      api.get('api/ai/setting', params),
      api.get('api/ai/linkage', params).catch(() => ({ data: {} })),
    ]);
    if (!ctx || ctx.tile !== tile) return;
    const data = (setRes && setRes.data) || {};
    const rng = (setRes && setRes.range) || {};
    const linkData = (linkRes && linkRes.data) || {};
    const sens = data.sensitivity != null ? Number(data.sensitivity) : 60;
    const minSens = Number(rng.sensitivity?.min ?? 1) || 1;
    const maxSens = Number(rng.sensitivity?.max ?? 100) || 100;

    ed.innerHTML = `
      <fieldset class="ce-vid-stream" data-testid="ai-ability-editor">
        <legend>Cấu hình AI: ${escapeHtml(ability)} (Kênh K${tile.channel + 1})</legend>
        <div class="row">
          <label class="checkbox-row"><input type="checkbox" id="ai-ed-switch" ${data.switch ? 'checked' : ''}> Bật thuật toán (${escapeHtml(ability)})</label>
          <div class="field field-sm" style="flex:1 1 200px">
            <label for="ai-ed-sens">Độ nhạy (${minSens}–${maxSens})</label>
            <div class="range-row">
              <input type="range" id="ai-ed-sens" min="${minSens}" max="${maxSens}" value="${sens}">
              <output class="range-readout" id="ai-ed-sens-out" for="ai-ed-sens">${sens}</output>
            </div>
          </div>
          <button class="btn btn-primary" type="button" id="ai-ed-save">Lưu cấu hình AI</button>
        </div>
        <div class="section-gap">
          <div class="card-sub"><strong>Liên kết báo động (Alarm Linkage)</strong></div>
          <div class="ai-linkage-grid" id="ai-linkage-fields">${renderLinkageFields(linkData)}</div>
          <button class="btn btn-secondary btn-sm" type="button" id="ai-linkage-save">Lưu liên kết báo động</button>
        </div>
        <details class="section-gap">
          <summary class="muted">Xem toàn bộ JSON thông số (${escapeHtml(ability)})</summary>
          <pre class="ai-raw-out">${escapeHtml(JSON.stringify({ setting: data, range: rng, linkage: linkData }, null, 2))}</pre>
        </details>
      </fieldset>`;

    const sensInput = $('ai-ed-sens');
    sensInput?.addEventListener('input', () => {
      if ($('ai-ed-sens-out')) $('ai-ed-sens-out').textContent = sensInput.value;
    });

    $('ai-ed-save')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      setBusy(btn, true, 'Đang lưu...');
      try {
        await api.post('api/ai/setting', {
          id: tile.camId, channel: tile.channel, ability,
          changes: { switch: $('ai-ed-switch').checked, sensitivity: parseInt(sensInput.value, 10) || 60 },
          timeoutSeconds: store.timeoutSec(),
        });
        setMsg(`Đã lưu cấu hình AI ${ability}.`, 'ok');
        showToast(`Đã lưu AI ${ability}.`, 'ok');
        await load(tile);
      } catch (e) { setMsg('Lỗi lưu AI: ' + e.message, 'err'); }
      finally { setBusy(btn, false); }
    });

    $('ai-linkage-save')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      const changes = {};
      ed.querySelectorAll('.ai-linkage-cb').forEach(cb => { changes[cb.dataset.linkageKey] = cb.checked; });
      setBusy(btn, true, 'Đang lưu...');
      try {
        await api.post('api/ai/linkage', {
          id: tile.camId, channel: tile.channel, ability, changes, timeoutSeconds: store.timeoutSec(),
        });
        setMsg(`Đã lưu liên kết báo động cho ${ability}.`, 'ok');
        showToast('Đã lưu liên kết báo động.', 'ok');
      } catch (e) { setMsg('Lỗi lưu liên kết: ' + e.message, 'err'); }
      finally { setBusy(btn, false); }
    });
  } catch (e) {
    if (ctx && ctx.tile === tile) ed.innerHTML = `<p class="msg err">Lỗi đọc cấu hình ${escapeHtml(ability)}: ${escapeHtml(e.message)}</p>`;
  }
}

function wireWorkspaceEvents(body, tile) {
  body.querySelectorAll('[data-ai-ability]').forEach(btn =>
    btn.addEventListener('click', () => openAbilityEditor(tile, btn.dataset.aiAbility)));

  $('ai-push-save')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const targetHost = $('ai-push-host').value.trim();
    if (!targetHost) { setMsg('Cần nhập Target Host cho Event Push.', 'err'); return; }
    setBusy(btn, true, 'Đang lưu...');
    try {
      await api.post('api/ai/event-push', {
        id: tile.camId, enable: $('ai-push-enable').checked, targetHost,
        targetPort: parseInt($('ai-push-port').value, 10) || 2028,
        targetPath: $('ai-push-path').value.trim() || 'api/events/webhook/raysharp',
        timeoutSeconds: store.timeoutSec(),
      });
      setMsg('Đã cấu hình Webhook Event Push.', 'ok');
      showToast('Đã lưu cấu hình Event Push.', 'ok');
    } catch (e) { setMsg('Lỗi cấu hình Event Push: ' + e.message, 'err'); }
    finally { setBusy(btn, false); }
  });

  $('ce-ai-poll-now')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      await api.post('api/events/poll', {});
      const fresh = await api.get('api/events/list', { device_id: tile.camId, limit: 20 });
      if (ctx && ctx.tile === tile) { liveEvents = (fresh && fresh.events) || []; renderEventRows(liveEvents); }
    } catch (e) { setMsg('Lỗi quét sự kiện: ' + e.message, 'err'); }
    finally { btn.disabled = false; }
  });

  $('ce-ai-raw-send')?.addEventListener('click', async () => {
    const outEl = $('ce-ai-raw-out');
    outEl.hidden = false;
    outEl.textContent = 'Đang gửi...';
    try {
      const res = await api.post('api/raysharp/raw', {
        id: tile.camId,
        path: $('ce-ai-raw-path').value.trim(),
        data: JSON.parse($('ce-ai-raw-data').value.trim() || '{}'),
        timeoutSeconds: store.timeoutSec(),
      });
      outEl.textContent = JSON.stringify(res, null, 2);
    } catch (e) { outEl.textContent = 'Lỗi: ' + e.message; }
  });
}

export async function load(tile) {
  const body = $('ce-ai-body');
  if (!tile || !body) return;
  close();
  hikMotionState = null;
  hikExceptionsState = null;
  dahuaSmdState = null;
  body.innerHTML = '<span class="spinner"></span>';
  setMsg('');
  try {
    if (isMotionVendor()) {
      await loadMotionEvents(tile);
      return;
    }

    const [capRes, evRes] = await Promise.all([
      api.get('api/ai/capabilities', { id: tile.camId }),
      api.get('api/events/list', { device_id: tile.camId, limit: 20 }),
    ]);
    if (!ctx || ctx.tile !== tile) return;

    const chans = (capRes && capRes.channels) || [];
    const chObj = chans.find(c => c.channel === tile.channel) || chans[0];
    const abilities = (chObj && chObj.abilities) || [];
    liveEvents = (evRes && evRes.events) || [];
    const st = (evRes && evRes.status) || {};
    const totalEvents = st.total_events ?? st.totalEvents ?? liveEvents.length;
    const mqttOn = !!(st.mqtt_connected ?? st.mqttConnected);
    const mqttBroker = st.mqtt_broker || st.mqttBroker || '127.0.0.1:12369';
    const mqttPub = st.mqtt_published ?? st.mqttPublished ?? 0;

    const abHtml = abilities.length
      ? `<div class="table-wrap"><table class="mini-table"><thead><tr><th>Nhóm</th><th>Thuật toán</th><th>Trạng thái</th><th>Mutex</th><th>Thao tác</th></tr></thead><tbody>${
        abilities.map(ab => `<tr>
          <td>${escapeHtml(ab.category || '')}</td>
          <td><code>${escapeHtml(ab.ability)}</code></td>
          <td>${ab.enabled ? '<span class="badge ok">Đang BẬT</span>' : '<span class="badge">Tắt</span>'}</td>
          <td class="muted">${(ab.mutualAbility && ab.mutualAbility.length) ? escapeHtml(ab.mutualAbility.join(', ')) : '—'}</td>
          <td><button class="btn btn-sm btn-secondary" type="button" data-ai-ability="${escapeHtml(ab.ability)}">Cấu hình</button></td>
        </tr>`).join('')
      }</tbody></table></div>`
      : '<p class="muted">Không có thuật toán AI nào khả dụng trên kênh này.</p>';

    body.innerHTML = `
      <div class="card-title">1. Thuật toán AI trên K${tile.channel + 1} (${escapeHtml((chObj && chObj.channelKey) || ('CH' + (tile.channel + 1)))})</div>
      <p class="card-sub">Bấm Cấu hình để bật/tắt, chỉnh độ nhạy và liên kết báo động.</p>
      ${abHtml}
      <div id="ce-ai-ability-editor" class="section-gap"></div>

      <div class="card-title section-gap">2. Đẩy Webhook Event Push về KSP-Cam</div>
      <div class="form-grid" data-testid="ai-event-push-form">
        <div class="field field-sm"><label for="ai-push-host">Target Host (IP KSP-Cam)</label><input id="ai-push-host" value="${escapeHtml(location.hostname || '127.0.0.1')}"></div>
        <div class="field field-sm"><label for="ai-push-port">Target Port</label><input id="ai-push-port" type="number" min="1" max="65535" value="${parseInt(location.port, 10) || 2028}"></div>
        <div class="field field-sm"><label for="ai-push-path">Target Path</label><input id="ai-push-path" value="api/events/webhook/raysharp"></div>
      </div>
      <div class="row section-gap">
        <label class="checkbox-row"><input type="checkbox" id="ai-push-enable" checked> Bật đẩy sự kiện HTTP Webhook</label>
        <button class="btn btn-secondary btn-sm" type="button" id="ai-push-save">Lưu Event Push</button>
      </div>

      <div class="card-title section-gap">3. Luồng Sự kiện AI Thời gian thực &amp; MQTT</div>
      <div class="ai-section-head">
        <div class="row">
          <span class="badge" id="ai-stream-status">Đang kết nối...</span>
          <span class="badge info">Tổng: <span id="ai-total-events">${escapeHtml(String(totalEvents))}</span></span>
          <span class="badge ${mqttOn ? 'ok' : ''}">MQTT: ${escapeHtml(mqttBroker)} (${escapeHtml(String(mqttPub))})</span>
        </div>
        <button class="btn btn-sm btn-primary" type="button" id="ce-ai-poll-now">🔄 Quét Event/Check Ngay</button>
      </div>
      <div class="table-wrap"><table class="mini-table">
        <thead><tr><th>Thời gian</th><th>Kênh</th><th>Loại sự kiện</th><th>Nguồn</th></tr></thead>
        <tbody id="ce-ai-events-tbody"></tbody>
      </table></div>

      <div class="card-title section-gap">4. Gọi Trực Tiếp Raysharp Raw API (/API/*)</div>
      <div class="row">
        <div class="field field-grow"><label for="ce-ai-raw-path">Đường dẫn API</label><input id="ce-ai-raw-path" value="AI/Model/Get" placeholder="AI/FDGroup/GetId"></div>
        <div class="field field-grow"><label for="ce-ai-raw-data">JSON Data</label><input id="ce-ai-raw-data" value="{}"></div>
        <button class="btn btn-secondary" type="button" id="ce-ai-raw-send">Gửi RPC</button>
      </div>
      <pre id="ce-ai-raw-out" class="ai-raw-out" hidden></pre>
      <div id="hik-motion-host" class="section-gap"></div>
      <div id="dahua-smd-host"></div>
      <div id="hik-exceptions-host"></div>`;

    renderEventRows(liveEvents);
    openLiveEventStream(tile);
    wireWorkspaceEvents(body, tile);

    // Optional Raysharp Motion / SMD / Exceptions cards (best-effort; silently hidden on 404/501)
    const timeoutSeconds = store.timeoutSec();
    const [motionRes, smdRes, excRes] = await Promise.allSettled([
      api.get('api/motion', { id: tile.camId, channel: tile.channel, timeoutSeconds }),
      api.get('api/smd', { id: tile.camId, channel: tile.channel, timeoutSeconds }),
      api.get('api/exceptions', { id: tile.camId, timeoutSeconds }),
    ]);
    if (!ctx || ctx.tile !== tile) return;
    if (motionRes.status === 'fulfilled' && motionRes.value && typeof motionRes.value === 'object' && motionRes.value.supported !== false && ('enabled' in motionRes.value || 'sensitivity' in motionRes.value)) {
      renderHikMotion(tile, motionRes.value);
    }
    if (smdRes.status === 'fulfilled' && smdRes.value && typeof smdRes.value === 'object' && smdRes.value.supported !== false && ('enabled' in smdRes.value || 'human' in smdRes.value)) {
      renderDahuaSmd(tile, smdRes.value);
    }
    if (excRes.status === 'fulfilled' && excRes.value && typeof excRes.value === 'object' && excRes.value.supported !== false && Array.isArray(excRes.value.exceptions)) {
      renderHikExceptions(tile, excRes.value);
    }
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    if (isRaysharp() && isDegradedErr(e)) {
      await loadMotionEvents(tile);
      return;
    }
    body.innerHTML = '';
    setMsg('Lỗi tải AI: ' + e.message, 'err');
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
}
