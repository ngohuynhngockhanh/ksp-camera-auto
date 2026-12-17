/**
 * Live Wall View (#live-wall) — Multi-Camera 1–35 Grid, Eco Mode, Auto-Tour,
 * Fullscreen HD, 1–8x DMSS e-PTZ, LocalAlarm Deterrence & Multi-Monitor Popouts
 * (?mode=wall & ?mode=spot).
 *
 * GPU & Connection Hygiene:
 * 1. DOM cell recycling (fixed 35-cell pool, zero <video> teardown/recreation).
 * 2. Wave connect: max 5 streams connected per 80ms batch.
 * 3. 401/403 auth-lock circuit breaker (stops reconnect storms immediately).
 * 4. document.visibilitychange 20-second hidden-tab teardown + clean focus resume.
 * 5. pruneMseBuffer() live-edge drift trimming keeping MSE latency < 2s.
 * 6. Eco Mode: auto Sub-stream (stream=1) on >=9 cells; Main HD (stream=0) on
 *    fullscreen or e-PTZ zoom > 1.5x.
 * 7. Strictly zero blur filters on video cells, cookie/Bearer auth only
 *    (never query-string auth), and zero secret tokens in localStorage.
 */
import { api } from '../core/api.js';
import { buildApiUrl, resolveUrl } from '../core/url.js';
import { escapeHtml, foldVietnamese, formatDateTime } from '../core/dom.js';
import { createLivePlayer, supportsMse, supportsWebCodecs } from '../components/live-player.js';
import { supportsLiveWs, supportsLiveMjpeg, formatTransportBadge } from '../components/live-preview.js';
import { InutDMSSZoomStage } from '../components/dmss-zoom-stage.js';
import {
  getAlarmAudio,
  classifyEventSeverity,
  getEventMeta,
} from '../components/alarm-audio.js';
import { showToast } from '../components/toast.js';

export const LAYOUT_PRESETS = [1, 4, 6, 8, 9, 13, 16, 25, 35];
const MAX_CELLS = 35;
const WAVE_BATCH_SIZE = 5;
const WAVE_INTERVAL_MS = 80;
const HIDDEN_TEARDOWN_MS = 20000;
const MSE_PRUNE_INTERVAL_MS = 1500;
const MSE_MAX_LATENCY_SEC = 2.0;
const MSE_TARGET_LATENCY_SEC = 0.35;
const MSE_KEEP_BEHIND_SEC = 10.0;
const ECO_LAYOUT_THRESHOLD = 9;
const HD_ZOOM_THRESHOLD = 1.5;
const PREFS_STORAGE_KEY = 'kspcam_live_wall_prefs';
const ORDER_STORAGE_KEY = 'kspcam_live_wall_order';
const TRANSPARENT_GIF = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7';
const CSS_LINK_ID = 'kspcam-live-wall-css';
const AUTH_ERROR_CODES = new Set([
  'unauthorized',
  'forbidden',
  'no_permission',
  'auth_error',
  'invalid_credentials',
]);

const LIVE_WALL_ICON = '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/></svg>';

/**
 * Trim stale MSE buffer behind the playhead and pull live-edge drift strictly
 * under `maxLatencySec` (default 2.0s) so 24/7 Live Wall cells stay low-latency
 * with bounded RAM.
 *
 * @param {HTMLVideoElement|null} video
 * @param {SourceBuffer|null} [sb]
 * @param {{ maxLatencySec?: number, targetLatencySec?: number, keepBehindSec?: number }} [opts]
 * @returns {{ lagSec: number, jumped: boolean, trimmed: boolean }}
 */
export function pruneMseBuffer(video, sb = null, opts = {}) {
  const maxLatencySec = Number.isFinite(opts.maxLatencySec) ? opts.maxLatencySec : MSE_MAX_LATENCY_SEC;
  const targetLatencySec = Number.isFinite(opts.targetLatencySec) ? opts.targetLatencySec : MSE_TARGET_LATENCY_SEC;
  const keepBehindSec = Number.isFinite(opts.keepBehindSec) ? opts.keepBehindSec : MSE_KEEP_BEHIND_SEC;

  if (!video || !video.buffered || video.buffered.length === 0) {
    return { lagSec: 0, jumped: false, trimmed: false };
  }

  const len = video.buffered.length;
  const firstStart = video.buffered.start(0);
  const lastStart = video.buffered.start(len - 1);
  const lastEnd = video.buffered.end(len - 1);
  const cur = video.currentTime;
  const lagSec = Math.max(0, lastEnd - cur);
  let trimmed = false;
  let jumped = false;

  // 1. Prune aged media behind playhead when SourceBuffer is idle.
  if (sb && !sb.updating && (cur - firstStart) > (keepBehindSec + 4)) {
    const cut = cur - keepBehindSec;
    if (cut > firstStart + 0.5) {
      try {
        sb.remove(firstStart, cut);
        trimmed = true;
      } catch (_) {}
    }
  }

  // 2. Keep live-edge latency strictly < 2s.
  if (!video.seeking && lagSec > maxLatencySec) {
    const target = Math.max(lastStart, lastEnd - targetLatencySec);
    if (Number.isFinite(target) && target > cur + 0.1) {
      try {
        video.currentTime = target;
        jumped = true;
      } catch (_) {}
    }
    if (video.playbackRate !== 1) {
      try { video.playbackRate = 1; } catch (_) {}
    }
  } else if (!video.seeking && lagSec > 1.15) {
    if (video.playbackRate !== 1.12) {
      try { video.playbackRate = 1.12; } catch (_) {}
    }
  } else if (lagSec <= 0.55 && video.playbackRate !== 1) {
    try { video.playbackRate = 1; } catch (_) {}
  }

  return { lagSec, jumped, trimmed };
}

function loadWallPrefs() {
  const fallback = { layout: 4, ecoMode: true, tourEnabled: false, tourSec: 20 };
  try {
    const raw = localStorage.getItem(PREFS_STORAGE_KEY);
    if (!raw) return fallback;
    const p = JSON.parse(raw);
    return {
      layout: LAYOUT_PRESETS.includes(Number(p.layout)) ? Number(p.layout) : fallback.layout,
      ecoMode: p.ecoMode !== false,
      tourEnabled: Boolean(p.tourEnabled),
      tourSec: [10, 15, 20, 30, 60, 120].includes(Number(p.tourSec)) ? Number(p.tourSec) : fallback.tourSec,
    };
  } catch (_) {
    return fallback;
  }
}

function saveWallPrefs(p) {
  try {
    localStorage.setItem(PREFS_STORAGE_KEY, JSON.stringify({
      layout: p.layout,
      ecoMode: Boolean(p.ecoMode),
      tourEnabled: Boolean(p.tourEnabled),
      tourSec: p.tourSec,
    }));
  } catch (_) {}
}

function loadSavedOrder() {
  try {
    const raw = localStorage.getItem(ORDER_STORAGE_KEY);
    if (!raw) return [];
    const arr = JSON.parse(raw);
    return Array.isArray(arr) ? arr.filter(x => typeof x === 'string') : [];
  } catch (_) {
    return [];
  }
}

function saveOrder(order) {
  try {
    localStorage.setItem(ORDER_STORAGE_KEY, JSON.stringify(order.slice(0, 600)));
  } catch (_) {}
}

function ensureStylesheetLoaded() {
  if (typeof document === 'undefined') return;
  if (document.getElementById(CSS_LINK_ID)) return;
  const existing = document.querySelector('link[href*="live-wall.css"]');
  if (existing) return;
  const link = document.createElement('link');
  link.id = CSS_LINK_ID;
  link.rel = 'stylesheet';
  link.href = resolveUrl('css/live-wall.css');
  document.head.appendChild(link);
}

function registerServiceWorkerOnce() {
  if (typeof navigator === 'undefined' || !('serviceWorker' in navigator)) return;
  if (window.__kspSwRegistered) return;
  window.__kspSwRegistered = true;
  // Cookie/same-origin PWA Service Worker (strictly cookie/Bearer auth).
  try {
    navigator.serviceWorker.register(resolveUrl('sw.js'), { scope: resolveUrl('./') }).catch(() => {});
  } catch (_) {}
}

function detectPopoutMode() {
  try {
    const params = new URLSearchParams(location.search || '');
    const mode = String(params.get('mode') || '').trim().toLowerCase();
    if (mode === 'wall' || mode === 'spot') return mode;
  } catch (_) {}
  return '';
}

function slotKeyOf(deviceId, channel) {
  return `${deviceId}@@${Number(channel || 0)}`;
}

// ---------- Module State ----------

let rootEl = null;
let initialized = false;
let activeView = false;
let popoutMode = ''; // '' | 'wall' | 'spot'
let prefs = loadWallPrefs();
let layout = prefs.layout;
let ecoMode = prefs.ecoMode;
let tourEnabled = prefs.tourEnabled;
let tourSec = prefs.tourSec;
let tourCountdown = tourSec;
let tourTimer = null;

let currentPage = 0;
let searchText = '';
let vendorFilter = '';
let selectedCellIdx = 0;
let fullscreenCellIdx = -1;
let dragSourceSlotIdx = -1;

let allSlots = [];       // { key, deviceId, channel, name, vendor, host, isNvr }
let orderedKeys = loadSavedOrder();
let filteredSlots = [];
let nvrExpanded = new Set();

const cellPool = [];     // Recycled 35-cell DOM pool
let waveGen = 0;
let waveTimer = null;
let pruneTimer = null;
let hiddenTimer = null;
let suspendedByVisibility = false;

let authBreaker = { tripped: false, status: 0, reason: '' };
let authProbeInFlight = null;

let alarmAudio = null;
let deferredInstallPrompt = null;
let spotState = {
  hold: false,
  activeSlot: null,
  activeEvent: null,
  player: null,
  zoom: null,
  history: [],
  stageEl: null,
  videoEl: null,
  canvasEl: null,
  mjpegEl: null,
  overlayEl: null,
  headerEl: null,
  badgeEl: null,
  titleEl: null,
  subEl: null,
  listEl: null,
  holdBtn: null,
  unsubBroadcast: null,
  unsubEvent: null,
};

// Cached UI references
let ui = {};

// ---------- Auth-Lock Circuit Breaker (401 / 403) ----------

function tripAuthBreaker(status, reason) {
  if (authBreaker.tripped) return;
  authBreaker = {
    tripped: true,
    status: status || 401,
    reason: reason || (status === 403 ? 'Tài khoản không có quyền truy cập luồng.' : 'Phiên đăng nhập đã hết hạn.'),
  };
  cancelWaveConnect();
  stopTourTimer();
  teardownAllCellStreams('auth_locked');
  stopSpotStream();
  alarmAudio?.stopSSE();
  renderAuthBanner();
  updateStatusSummary();
}

function resetAuthBreaker() {
  authBreaker = { tripped: false, status: 0, reason: '' };
  for (const cell of cellPool) {
    cell.authLocked = false;
  }
  alarmAudio?.resetAuthBreaker();
  renderAuthBanner();
}

async function probeSessionAuthOnFailure(triggerCode) {
  if (authBreaker.tripped) return true;
  if (authProbeInFlight) return authProbeInFlight;
  authProbeInFlight = fetch(resolveUrl('api/config'), {
    method: 'GET',
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
  })
    .then((res) => {
      if (res.status === 401 || res.status === 403) {
        tripAuthBreaker(res.status, res.status === 401
          ? 'Phiên đăng nhập hết hạn (HTTP 401) — đã kích hoạt cầu chì ngắt tự kết nối lại.'
          : 'Không đủ quyền truy cập (HTTP 403) — đã dừng tự kết nối lại.');
        return true;
      }
      return false;
    })
    .catch(() => false)
    .finally(() => { authProbeInFlight = null; });
  return authProbeInFlight;
}

function renderAuthBanner() {
  if (!ui.authBanner) return;
  if (!authBreaker.tripped) {
    ui.authBanner.hidden = true;
    return;
  }
  ui.authBanner.hidden = false;
  const msgEl = ui.authBanner.querySelector('[data-role="auth-msg"]');
  if (msgEl) {
    msgEl.textContent = authBreaker.reason || 'Phiên đăng nhập không hợp lệ — đã dừng kết nối lại để tránh bão yêu cầu.';
  }
}

// ---------- Wave Connect Engine (Max 5 per 80ms batch) ----------

function cancelWaveConnect() {
  waveGen++;
  if (waveTimer) {
    clearTimeout(waveTimer);
    waveTimer = null;
  }
}

function scheduleWaveConnect(cells) {
  cancelWaveConnect();
  if (authBreaker.tripped || suspendedByVisibility || !cells.length) return;
  const myGen = ++waveGen;
  const queue = cells.slice();
  let cursor = 0;

  function dispatchBatch() {
    if (myGen !== waveGen || authBreaker.tripped || suspendedByVisibility) return;
    const end = Math.min(cursor + WAVE_BATCH_SIZE, queue.length);
    for (let i = cursor; i < end; i++) {
      connectCellStream(queue[i]);
    }
    cursor = end;
    if (cursor < queue.length) {
      waveTimer = setTimeout(dispatchBatch, WAVE_INTERVAL_MS);
    } else {
      waveTimer = null;
    }
  }

  dispatchBatch();
}

// ---------- Eco Mode & Stream Resolution ----------

function resolveDesiredStream(cell) {
  if (!cell) return 1;
  // 1. Fullscreen ALWAYS upgrades to Main HD (stream=0).
  if (fullscreenCellIdx === cell.poolIdx) return 0;
  // 2. e-PTZ zoom > 1.5x auto-upgrades to Main HD (stream=0).
  if (cell.zoom && cell.zoom.getScale() > HD_ZOOM_THRESHOLD) return 0;
  // 3. Explicit per-cell HD pin.
  if (cell.manualStream === 0 || cell.manualStream === 1) return cell.manualStream;
  // 4. Eco Mode: >= 9 cells automatically use Sub-stream (stream=1).
  if (ecoMode && layout >= ECO_LAYOUT_THRESHOLD) return 1;
  // 5. Single-cell mode defaults to Main HD.
  if (layout === 1) return 0;
  // 6. Multi-cell (<9) defaults to SD when Eco ON, HD when Eco OFF.
  return ecoMode ? 1 : 0;
}

function syncCellStreamQuality(cell) {
  if (!cell || !cell.slot || cell.authLocked || authBreaker.tripped) return;
  const desired = resolveDesiredStream(cell);
  if (cell.currentStream === desired) {
    updateCellChrome(cell);
    return;
  }
  cell.currentStream = desired;
  if (cell.player && cell.player.isActive()) {
    cell.player.switchStream(desired);
  } else if (cell.connecting || cell.usingMjpeg) {
    connectCellStream(cell);
  }
  updateCellChrome(cell);
}

// ---------- Recycled 35-Cell Pool ----------

function createRecycledCell(poolIdx) {
  const el = document.createElement('div');
  el.className = 'lw-cell is-empty';
  el.tabIndex = 0;
  el.hidden = true;
  el.draggable = true;
  el.dataset.poolIdx = String(poolIdx);
  el.dataset.slotIdx = String(poolIdx);
  el.dataset.testid = `lw-cell-${poolIdx}`;

  el.innerHTML = `
    <div class="lw-stage">
      <video class="lw-video" autoplay muted playsinline hidden></video>
      <canvas class="lw-canvas" hidden></canvas>
      <img class="lw-mjpeg" alt="" hidden>
    </div>
    <div class="lw-cell-top">
      <div class="lw-cell-title">
        <span class="lw-dot" data-role="dot"></span>
        <span class="lw-cell-name" data-role="name">Ô ${poolIdx + 1}</span>
      </div>
      <div class="lw-cell-badges">
        <span class="lw-pill is-alert" data-role="alert-badge" hidden></span>
        <span class="lw-pill" data-role="stream-badge" hidden>SD</span>
      </div>
    </div>
    <div class="lw-cell-overlay" data-role="overlay">
      <div class="lw-cell-overlay-msg" data-role="overlay-msg">Ô trống</div>
      <button type="button" class="lw-cell-btn" data-action="retry" hidden>Thử lại</button>
    </div>
    <div class="lw-cell-bottom dmss-no-gesture">
      <span class="lw-cell-telemetry" data-role="telemetry"></span>
      <div class="lw-cell-actions">
        <button type="button" class="lw-cell-btn" data-action="quality" title="Chuyển luồng HD/SD">SD</button>
        <button type="button" class="lw-cell-btn" data-action="zoom-in" title="Phóng to e-PTZ (+)">+</button>
        <button type="button" class="lw-cell-btn" data-action="zoom-out" title="Thu nhỏ e-PTZ (-)">−</button>
        <button type="button" class="lw-cell-btn" data-action="audio" title="Bật/tắt tiếng camera">🔇</button>
        <button type="button" class="lw-cell-btn" data-action="talk" title="Đàm thoại 2 chiều (PTT)">🎙️</button>
        <button type="button" class="lw-cell-btn" data-action="spot" title="Đẩy sang Spot Monitor">📺</button>
        <button type="button" class="lw-cell-btn" data-action="fullscreen" title="Toàn màn hình (F)">⛶</button>
      </div>
    </div>
  `;

  const stageEl = el.querySelector('.lw-stage');
  const videoEl = el.querySelector('.lw-video');
  const canvasEl = el.querySelector('.lw-canvas');
  const mjpegEl = el.querySelector('.lw-mjpeg');

  const cell = {
    poolIdx,
    el,
    stageEl,
    videoEl,
    canvasEl,
    mjpegEl,
    dotEl: el.querySelector('[data-role="dot"]'),
    nameEl: el.querySelector('[data-role="name"]'),
    alertBadgeEl: el.querySelector('[data-role="alert-badge"]'),
    streamBadgeEl: el.querySelector('[data-role="stream-badge"]'),
    overlayEl: el.querySelector('[data-role="overlay"]'),
    overlayMsgEl: el.querySelector('[data-role="overlay-msg"]'),
    retryBtn: el.querySelector('[data-action="retry"]'),
    telemetryEl: el.querySelector('[data-role="telemetry"]'),
    qualityBtn: el.querySelector('[data-action="quality"]'),
    audioBtn: el.querySelector('[data-action="audio"]'),
    talkBtn: el.querySelector('[data-action="talk"]'),
    fsBtn: el.querySelector('[data-action="fullscreen"]'),
    slot: null,
    player: null,
    zoom: null,
    currentStream: 1,
    manualStream: null,
    connecting: false,
    usingMjpeg: false,
    authLocked: false,
    talkActive: false,
    lastMeta: null,
    lastStats: null,
    lastLagSec: 0,
    reconnectTimer: null,
    reconnectAttempts: 0,
    alertTimer: null,
  };

  // Dedicated LivePlayer reused across camera bindings (never recreates <video>).
  cell.player = createLivePlayer({
    video: videoEl,
    canvas: canvasEl,
    onMeta(meta) {
      cell.lastMeta = meta;
      if (typeof meta?.stream === 'number') {
        cell.currentStream = meta.stream;
      }
      updateCellChrome(cell);
    },
    onStats(stats) {
      cell.lastStats = stats;
      updateCellChrome(cell);
    },
    onActive() {
      cell.connecting = false;
      cell.usingMjpeg = false;
      cell.reconnectAttempts = 0;
      clearMjpeg(cell);
      setCellOverlay(cell, false, '');
      updateCellChrome(cell);
      cell.zoom?.refreshBounds();
    },
    onFallback(reason) {
      handleCellPlayerFailure(cell, reason, true);
    },
    onEnded(reason) {
      handleCellPlayerFailure(cell, reason, false);
    },
  });

  // Dedicated 1–8x DMSS e-PTZ zoom stage on every cell!
  cell.zoom = InutDMSSZoomStage.create({
    stageEl,
    minScale: 1,
    maxScale: 8,
    doubleTapScales: [1, 2.5, 4.5],
    hdThreshold: HD_ZOOM_THRESHOLD,
    showBuiltInHUD: true,
    doubleClickZoom: layout === 1,
    getMediaEl: () => {
      if (!videoEl.hidden) return videoEl;
      if (!canvasEl.hidden) return canvasEl;
      if (!mjpegEl.hidden) return mjpegEl;
      return videoEl;
    },
    onZoomChange(scale) {
      // Disable HTML5 drag-drop while zoomed so mouse drag pans smoothly!
      cell.el.draggable = scale <= 1.01 && fullscreenCellIdx !== cell.poolIdx;
      updateCellChrome(cell);
    },
    onHDThreshold(aboveHD) {
      if (!cell.slot) return;
      if (aboveHD) {
        if (cell.currentStream !== 0) {
          cell.currentStream = 0;
          if (cell.player.isActive()) cell.player.switchStream(0);
          else if (cell.connecting) connectCellStream(cell);
        }
      } else {
        syncCellStreamQuality(cell);
      }
      updateCellChrome(cell);
    },
    onDoubleClick() {
      toggleCellFullscreen(cell.poolIdx);
    },
  });

  // Focus & Selection
  el.addEventListener('pointerdown', () => {
    selectCell(cell.poolIdx);
  });

  // Drag-and-drop cell swap
  el.addEventListener('dragstart', (ev) => {
    if (!cell.slot || fullscreenCellIdx === cell.poolIdx || (cell.zoom && cell.zoom.getScale() > 1.01)) {
      ev.preventDefault();
      return;
    }
    dragSourceSlotIdx = cell.poolIdx;
    el.classList.add('is-dragging');
    try {
      ev.dataTransfer.effectAllowed = 'move';
      ev.dataTransfer.setData('text/plain', String(cell.poolIdx));
    } catch (_) {}
  });

  el.addEventListener('dragover', (ev) => {
    if (dragSourceSlotIdx < 0 || dragSourceSlotIdx === cell.poolIdx) return;
    ev.preventDefault();
    el.classList.add('is-drag-over');
  });

  el.addEventListener('dragleave', () => {
    el.classList.remove('is-drag-over');
  });

  el.addEventListener('drop', (ev) => {
    ev.preventDefault();
    el.classList.remove('is-drag-over');
    if (dragSourceSlotIdx < 0 || dragSourceSlotIdx === cell.poolIdx) return;
    swapVisibleCells(dragSourceSlotIdx, cell.poolIdx);
    dragSourceSlotIdx = -1;
  });

  el.addEventListener('dragend', () => {
    dragSourceSlotIdx = -1;
    for (const c of cellPool) {
      c.el.classList.remove('is-dragging', 'is-drag-over');
    }
  });

  // Cell action buttons
  el.addEventListener('click', (ev) => {
    const btn = ev.target.closest('[data-action]');
    if (!btn) return;
    ev.stopPropagation();
    const act = btn.dataset.action;
    if (act === 'fullscreen') {
      toggleCellFullscreen(cell.poolIdx);
    } else if (act === 'quality') {
      if (!cell.slot) return;
      cell.manualStream = cell.currentStream === 0 ? 1 : 0;
      syncCellStreamQuality(cell);
    } else if (act === 'zoom-in') {
      cell.zoom?.zoomBy(1.45, undefined, undefined, true);
    } else if (act === 'zoom-out') {
      cell.zoom?.zoomBy(1 / 1.45, undefined, undefined, true);
    } else if (act === 'audio') {
      const nextMuted = !cell.player.isMuted();
      // Only one cell unmuted at a time to prevent echo
      if (!nextMuted) {
        for (const other of cellPool) {
          if (other !== cell) {
            other.player.setMuted(true);
            updateCellChrome(other);
          }
        }
      }
      cell.player.setMuted(nextMuted);
      updateCellChrome(cell);
    } else if (act === 'talk') {
      if (!cell.slot) return;
      cell.talkActive = !cell.talkActive;
      btn.classList.toggle('is-active', cell.talkActive);
      window.dispatchEvent(new CustomEvent('kspcam:talk-toggle', {
        detail: {
          deviceId: cell.slot.deviceId,
          channel: cell.slot.channel,
          name: cell.slot.name,
          active: cell.talkActive,
        },
      }));
      if (typeof window.KSPTalk?.toggle === 'function') {
        window.KSPTalk.toggle(cell.slot.deviceId, cell.slot.channel, cell.talkActive);
      } else if (cell.talkActive) {
        showToast(`Đã gửi tín hiệu đàm thoại PTT tới ${cell.slot.name}`, 'ok');
      }
    } else if (act === 'spot') {
      if (!cell.slot) return;
      alarmAudio?.broadcastSpotFocus(cell.slot.deviceId, cell.slot.channel, cell.slot.name);
      showToast(`Đã đẩy ${cell.slot.name} sang Spot Monitor`, 'ok');
    } else if (act === 'retry') {
      if (!cell.slot) return;
      if (authBreaker.tripped) {
        location.href = resolveUrl('login');
        return;
      }
      cell.authLocked = false;
      cell.reconnectAttempts = 0;
      connectCellStream(cell);
    }
  });

  // MJPEG image error -> auth probe + calm error state
  mjpegEl.addEventListener('error', () => {
    if (!cell.usingMjpeg || !cell.slot) return;
    handleCellPlayerFailure(cell, 'mjpeg_error', false);
  });
  mjpegEl.addEventListener('load', () => {
    if (!cell.usingMjpeg || !cell.slot) return;
    cell.connecting = false;
    setCellOverlay(cell, false, '');
    updateCellChrome(cell);
    cell.zoom?.refreshBounds();
  });

  return cell;
}

function ensureCellPool() {
  if (cellPool.length >= MAX_CELLS) return;
  for (let i = cellPool.length; i < MAX_CELLS; i++) {
    const c = createRecycledCell(i);
    cellPool.push(c);
    ui.grid?.appendChild(c.el);
  }
}

function clearMjpeg(cell) {
  if (!cell.mjpegEl) return;
  cell.mjpegEl.src = TRANSPARENT_GIF;
  cell.mjpegEl.removeAttribute('src');
  cell.mjpegEl.hidden = true;
}

function setCellOverlay(cell, visible, msg, allowRetry = false) {
  if (!cell.overlayEl) return;
  cell.overlayEl.hidden = !visible;
  if (cell.overlayMsgEl) cell.overlayMsgEl.textContent = msg || '';
  if (cell.retryBtn) cell.retryBtn.hidden = !allowRetry;
}

function teardownCellStream(cell, reason = '') {
  if (cell.reconnectTimer) {
    clearTimeout(cell.reconnectTimer);
    cell.reconnectTimer = null;
  }
  cell.connecting = false;
  cell.usingMjpeg = false;
  cell.lastMeta = null;
  cell.lastStats = null;
  cell.lastLagSec = 0;
  cell.player?.stop();
  clearMjpeg(cell);
  if (reason === 'auth_locked') {
    cell.el.classList.add('is-auth-locked');
    setCellOverlay(cell, true, 'Khóa xác thực (401/403)', true);
  } else if (reason === 'visibility_sleep') {
    setCellOverlay(cell, true, 'Tạm nghỉ nền (tự nối lại khi mở tab)', false);
  }
  updateCellChrome(cell);
}

function teardownAllCellStreams(reason = '') {
  for (const cell of cellPool) {
    if (cell.slot || cell.connecting || cell.player?.isActive() || cell.usingMjpeg) {
      teardownCellStream(cell, reason);
    }
  }
}

function connectCellStream(cell) {
  if (!cell || !cell.slot || cell.el.hidden) return;
  if (authBreaker.tripped || cell.authLocked || suspendedByVisibility) return;

  if (cell.reconnectTimer) {
    clearTimeout(cell.reconnectTimer);
    cell.reconnectTimer = null;
  }

  const slot = cell.slot;
  const desiredStream = resolveDesiredStream(cell);
  cell.currentStream = desiredStream;
  cell.connecting = true;
  cell.el.classList.remove('is-auth-locked');
  setCellOverlay(cell, true, `Đang kết nối ${desiredStream === 0 ? 'HD' : 'SD'}…`, false);
  updateCellChrome(cell);

  const canWs = (!slot.vendor || supportsLiveWs(slot.vendor)) && (supportsMse() || supportsWebCodecs());
  if (canWs) {
    cell.usingMjpeg = false;
    clearMjpeg(cell);
    cell.player.start({
      id: slot.deviceId,
      channel: slot.channel,
      stream: desiredStream,
      mode: 'fmp4',
    });
  } else if (!slot.vendor || supportsLiveMjpeg(slot.vendor)) {
    startCellMjpegFallback(cell);
  } else {
    cell.connecting = false;
    setCellOverlay(cell, true, `Hãng ${slot.vendor} chỉ hỗ trợ Snapshot`, false);
    updateCellChrome(cell);
  }
}

function startCellMjpegFallback(cell) {
  if (!cell.slot || authBreaker.tripped || cell.authLocked) return;
  cell.player.stop();
  cell.usingMjpeg = true;
  cell.videoEl.hidden = true;
  cell.canvasEl.hidden = true;
  cell.mjpegEl.hidden = false;
  cell.mjpegEl.src = buildApiUrl('api/live', {
    id: cell.slot.deviceId,
    channel: cell.slot.channel,
    fps: layout >= 9 ? 3 : 6,
    _r: Date.now(),
  });
  updateCellChrome(cell);
}

async function handleCellPlayerFailure(cell, reason, canTryMjpeg) {
  cell.connecting = false;
  if (!cell.slot || cell.el.hidden || suspendedByVisibility) return;

  // Immediate per-camera auth lock (zero retries to prevent camera lockout)
  if (AUTH_ERROR_CODES.has(reason)) {
    cell.authLocked = true;
    teardownCellStream(cell, 'auth_locked');
    setCellOverlay(cell, true, 'Sai mật khẩu / không có quyền — đã dừng thử lại', true);
    await probeSessionAuthOnFailure(reason);
    return;
  }

  // Probe session auth on early WS disconnect (detects 401/403 HTTP upgrade refusal)
  if (reason === 'ws_error' || reason === 'ws_closed' || reason === 'mjpeg_error') {
    const locked = await probeSessionAuthOnFailure(reason);
    if (locked || authBreaker.tripped) return;
  }

  // Try MJPEG fallback once for Dahua/Hik/Tiandy when MSE/WS unsupported
  if (canTryMjpeg && !cell.usingMjpeg && cell.slot && supportsLiveMjpeg(cell.slot.vendor)
      && (reason === 'no_mse' || reason === 'no_mse_or_webcodecs' || reason === 'unsupported_codec')) {
    startCellMjpegFallback(cell);
    return;
  }

  clearMjpeg(cell);
  const msgMap = {
    too_many_streams: 'Đạt giới hạn luồng đồng thời trên box',
    too_many_viewers: 'Đạt giới hạn người xem đồng thời',
    channel_offline: 'Kênh camera ngoại tuyến',
    connect_timeout: 'Hết thời gian chờ kết nối',
    session_timeout: 'Phiên luồng hết giờ — đang nối lại…',
    unsupported_codec: 'Codec chưa hỗ trợ trên trình duyệt',
  };
  const label = msgMap[reason] || 'Mất kết nối luồng trực tiếp';

  // Bounded exponential backoff (max 3 auto-retries; never retries when auth-locked)
  if (reason === 'session_timeout' || (cell.reconnectAttempts < 3 && reason !== 'too_many_streams' && reason !== 'unsupported_codec')) {
    cell.reconnectAttempts++;
    const delayMs = reason === 'session_timeout' ? 800 : Math.min(12000, 2000 * Math.pow(2, cell.reconnectAttempts - 1));
    setCellOverlay(cell, true, `${label} (thử lại ${Math.round(delayMs / 1000)}s)`, true);
    cell.reconnectTimer = setTimeout(() => {
      cell.reconnectTimer = null;
      if (activeView && !suspendedByVisibility && !authBreaker.tripped && !cell.authLocked && !cell.el.hidden) {
        connectCellStream(cell);
      }
    }, delayMs);
  } else {
    setCellOverlay(cell, true, label, true);
  }
  updateCellChrome(cell);
}

function updateCellChrome(cell) {
  if (!cell) return;
  const hasSlot = Boolean(cell.slot);
  cell.el.classList.toggle('is-empty', !hasSlot);
  cell.el.classList.toggle('is-selected', selectedCellIdx === cell.poolIdx);

  if (!hasSlot) {
    if (cell.nameEl) cell.nameEl.textContent = `Ô ${cell.poolIdx + 1}`;
    if (cell.dotEl) cell.dotEl.className = 'lw-dot';
    if (cell.streamBadgeEl) cell.streamBadgeEl.hidden = true;
    if (cell.telemetryEl) cell.telemetryEl.textContent = '';
    return;
  }

  if (cell.nameEl) cell.nameEl.textContent = cell.slot.name;

  const isLive = cell.player?.isActive() || (cell.usingMjpeg && !cell.connecting);
  if (cell.dotEl) {
    cell.dotEl.className = 'lw-dot ' + (
      (authBreaker.tripped || cell.authLocked) ? 'is-locked'
        : isLive ? 'is-live'
          : cell.connecting ? 'is-connecting'
            : 'is-error'
    );
  }

  const isHD = cell.currentStream === 0;
  const zoomScale = cell.zoom ? cell.zoom.getScale() : 1;
  if (cell.streamBadgeEl) {
    cell.streamBadgeEl.hidden = false;
    cell.streamBadgeEl.className = `lw-pill ${isHD ? 'is-hd' : 'is-sd'}`;
    cell.streamBadgeEl.textContent = zoomScale > 1.05
      ? `${isHD ? 'HD' : 'SD'} ${zoomScale.toFixed(1)}×`
      : (isHD ? 'HD' : 'SD');
  }

  if (cell.qualityBtn) {
    cell.qualityBtn.textContent = isHD ? 'HD' : 'SD';
    cell.qualityBtn.classList.toggle('is-active', isHD);
  }
  if (cell.audioBtn) {
    const muted = cell.player ? cell.player.isMuted() : true;
    cell.audioBtn.textContent = muted ? '🔇' : '🔊';
    cell.audioBtn.classList.toggle('is-active', !muted);
  }
  if (cell.fsBtn) {
    const isFs = fullscreenCellIdx === cell.poolIdx;
    cell.fsBtn.textContent = isFs ? '⤢' : '⛶';
    cell.fsBtn.classList.toggle('is-active', isFs);
  }

  if (cell.telemetryEl) {
    if (!isLive) {
      cell.telemetryEl.textContent = cell.slot.host || '';
    } else if (cell.usingMjpeg) {
      cell.telemetryEl.textContent = 'MJPEG';
    } else {
      const parts = [];
      if (cell.lastMeta?.codec) parts.push(cell.lastMeta.codec);
      const fps = cell.lastStats?.fps > 0 ? Math.round(cell.lastStats.fps) : (cell.lastMeta?.fps || 0);
      if (fps > 0) parts.push(`${fps}fps`);
      if (cell.lastStats?.kbps > 0) parts.push(`${Math.round(cell.lastStats.kbps)}k`);
      if (cell.lastLagSec > 0) parts.push(`${cell.lastLagSec.toFixed(1)}s`);
      const badge = formatTransportBadge(cell.lastMeta?.transport);
      if (badge) parts.push(badge);
      cell.telemetryEl.textContent = parts.join(' · ') || 'WS fMP4';
    }
  }
}

// ---------- Grid Layout, Pagination & Recycling Bind ----------

function computeFilteredSlots() {
  const q = foldVietnamese(searchText.trim().toLowerCase());
  const v = vendorFilter.trim().toLowerCase();

  // Order slots according to persisted drag-and-drop sequence
  const slotByKey = new Map(allSlots.map(s => [s.key, s]));
  const ordered = [];
  const seen = new Set();
  for (const k of orderedKeys) {
    const s = slotByKey.get(k);
    if (s && !seen.has(k)) {
      ordered.push(s);
      seen.add(k);
    }
  }
  for (const s of allSlots) {
    if (!seen.has(s.key)) {
      ordered.push(s);
      seen.add(s.key);
    }
  }

  filteredSlots = ordered.filter((s) => {
    if (v && s.vendor !== v) return false;
    if (!q) return true;
    const hay = foldVietnamese(`${s.name} ${s.host} ${s.vendor} ${s.deviceId}`.toLowerCase());
    return hay.includes(q);
  });
}

function totalPages() {
  return Math.max(1, Math.ceil(filteredSlots.length / layout));
}

function bindVisibleCells() {
  ensureCellPool();
  computeFilteredSlots();

  const pages = totalPages();
  if (currentPage >= pages) currentPage = Math.max(0, pages - 1);
  if (currentPage < 0) currentPage = 0;

  if (ui.grid) {
    ui.grid.dataset.layout = String(layout);
    ui.grid.dataset.density = layout >= 25 ? 'dense' : (layout >= 13 ? 'compact' : 'normal');
  }

  const start = currentPage * layout;
  const toConnect = [];

  for (let i = 0; i < MAX_CELLS; i++) {
    const cell = cellPool[i];
    if (i >= layout) {
      if (fullscreenCellIdx === i) exitCellFullscreen();
      if (cell.slot || cell.connecting || cell.player?.isActive() || cell.usingMjpeg) {
        teardownCellStream(cell);
      }
      cell.slot = null;
      cell.manualStream = null;
      cell.authLocked = false;
      cell.zoom?.reset(false);
      cell.el.hidden = true;
      continue;
    }

    cell.el.hidden = false;
    cell.el.dataset.slotIdx = String(i);
    cell.zoom?.setOptions({ doubleClickZoom: layout === 1 || fullscreenCellIdx === i });

    const nextSlot = filteredSlots[start + i] || null;
    const sameSlot = Boolean(nextSlot && cell.slot && cell.slot.key === nextSlot.key);

    if (!nextSlot) {
      if (cell.slot || cell.connecting || cell.player?.isActive() || cell.usingMjpeg) {
        teardownCellStream(cell);
      }
      cell.slot = null;
      cell.manualStream = null;
      cell.authLocked = false;
      cell.zoom?.reset(false);
      setCellOverlay(cell, true, 'Ô trống', false);
      updateCellChrome(cell);
      continue;
    }

    if (sameSlot) {
      cell.slot = nextSlot;
      const alive = cell.player?.isActive() || cell.connecting || cell.usingMjpeg;
      if (alive) {
        syncCellStreamQuality(cell);
      } else if (!cell.authLocked && !authBreaker.tripped && !suspendedByVisibility) {
        toConnect.push(cell);
      }
      updateCellChrome(cell);
    } else {
      teardownCellStream(cell);
      cell.slot = nextSlot;
      cell.manualStream = null;
      cell.authLocked = false;
      cell.reconnectAttempts = 0;
      cell.zoom?.reset(false);
      updateCellChrome(cell);
      if (!authBreaker.tripped && !suspendedByVisibility) {
        toConnect.push(cell);
      }
    }
  }

  if (selectedCellIdx >= layout) selectedCellIdx = 0;
  selectCell(selectedCellIdx);
  renderPager();
  updateStatusSummary();

  if (toConnect.length) {
    scheduleWaveConnect(toConnect);
  } else {
    cancelWaveConnect();
  }
}

function setLayout(nextLayout) {
  if (!LAYOUT_PRESETS.includes(nextLayout)) return;
  if (fullscreenCellIdx >= 0) exitCellFullscreen();
  layout = nextLayout;
  prefs.layout = layout;
  saveWallPrefs(prefs);
  renderLayoutBar();
  bindVisibleCells();
}

function goToPage(pageIdx) {
  const pages = totalPages();
  const clamped = ((pageIdx % pages) + pages) % pages;
  if (clamped === currentPage) return;
  if (fullscreenCellIdx >= 0) exitCellFullscreen();
  currentPage = clamped;
  bindVisibleCells();
}

function selectCell(poolIdx) {
  if (poolIdx < 0 || poolIdx >= layout) return;
  selectedCellIdx = poolIdx;
  for (let i = 0; i < layout && i < cellPool.length; i++) {
    cellPool[i].el.classList.toggle('is-selected', i === selectedCellIdx);
  }
}

function swapVisibleCells(idxA, idxB) {
  const start = currentPage * layout;
  const slotA = filteredSlots[start + idxA];
  const slotB = filteredSlots[start + idxB];
  if (!slotA || !slotB || slotA.key === slotB.key) return;

  // Ensure orderedKeys contains all current slot keys
  const existing = new Set(orderedKeys);
  for (const s of allSlots) {
    if (!existing.has(s.key)) {
      orderedKeys.push(s.key);
      existing.add(s.key);
    }
  }
  const posA = orderedKeys.indexOf(slotA.key);
  const posB = orderedKeys.indexOf(slotB.key);
  if (posA >= 0 && posB >= 0) {
    orderedKeys[posA] = slotB.key;
    orderedKeys[posB] = slotA.key;
    saveOrder(orderedKeys);
  }
  bindVisibleCells();
  showToast(`Đã hoán đổi ${slotA.name} ↔ ${slotB.name}`, 'ok');
}

// ---------- Fullscreen (Double-Click / F Key -> Auto Main HD stream=0) ----------

function toggleCellFullscreen(poolIdx) {
  if (poolIdx < 0 || poolIdx >= cellPool.length) return;
  const cell = cellPool[poolIdx];
  if (!cell || !cell.slot) return;

  if (fullscreenCellIdx === poolIdx) {
    exitCellFullscreen();
    return;
  }
  if (fullscreenCellIdx >= 0) {
    exitCellFullscreen();
  }

  fullscreenCellIdx = poolIdx;
  selectCell(poolIdx);
  cell.el.classList.add('is-fullscreen');
  cell.el.draggable = false;
  cell.zoom?.setOptions({ doubleClickZoom: true });

  // Auto-upgrade to Main HD (stream=0) on fullscreen!
  syncCellStreamQuality(cell);

  if (typeof cell.el.requestFullscreen === 'function') {
    cell.el.requestFullscreen().catch(() => {
      // Fallback gracefully to CSS .is-fullscreen pseudo-fullscreen (iOS Safari / iframe)
    });
  }
  setTimeout(() => cell.zoom?.refreshBounds(), 60);
  updateCellChrome(cell);
}

function exitCellFullscreen() {
  if (fullscreenCellIdx < 0) return;
  const prevIdx = fullscreenCellIdx;
  fullscreenCellIdx = -1;
  const cell = cellPool[prevIdx];
  if (document.fullscreenElement) {
    document.exitFullscreen().catch(() => {});
  }
  if (cell) {
    cell.el.classList.remove('is-fullscreen');
    cell.el.draggable = !cell.zoom || cell.zoom.getScale() <= 1.01;
    cell.zoom?.setOptions({ doubleClickZoom: layout === 1 });
    // Revert back to Eco Mode sub-stream if applicable
    syncCellStreamQuality(cell);
    setTimeout(() => cell.zoom?.refreshBounds(), 60);
    updateCellChrome(cell);
  }
}

// ---------- Auto-Tour Cycle ----------

function isTourPausedByInteraction() {
  if (!activeView || document.hidden || authBreaker.tripped) return true;
  if (fullscreenCellIdx >= 0 || dragSourceSlotIdx >= 0) return true;
  for (let i = 0; i < layout && i < cellPool.length; i++) {
    if (cellPool[i].zoom && cellPool[i].zoom.getScale() > 1.05) return true;
  }
  return false;
}

function startTourTimer() {
  stopTourTimer();
  if (!tourEnabled) {
    updateStatusSummary();
    return;
  }
  tourCountdown = tourSec;
  tourTimer = setInterval(() => {
    if (!tourEnabled) {
      stopTourTimer();
      return;
    }
    if (isTourPausedByInteraction() || totalPages() <= 1) {
      updateStatusSummary();
      return;
    }
    tourCountdown--;
    if (tourCountdown <= 0) {
      tourCountdown = tourSec;
      goToPage(currentPage + 1);
    }
    updateStatusSummary();
  }, 1000);
  updateStatusSummary();
}

function stopTourTimer() {
  if (tourTimer) {
    clearInterval(tourTimer);
    tourTimer = null;
  }
}

function toggleTour() {
  tourEnabled = !tourEnabled;
  prefs.tourEnabled = tourEnabled;
  saveWallPrefs(prefs);
  if (tourEnabled) startTourTimer();
  else stopTourTimer();
  renderToolbarStates();
}

// ---------- MSE Live-Edge Prune Loop (<2s latency) ----------

function startMsePruneLoop() {
  if (pruneTimer) return;
  pruneTimer = setInterval(() => {
    if (!activeView || document.hidden) return;
    for (let i = 0; i < layout && i < cellPool.length; i++) {
      const cell = cellPool[i];
      if (!cell || cell.el.hidden || !cell.player?.isActive() || cell.player.activeMode() !== 'fmp4') continue;
      const res = pruneMseBuffer(cell.videoEl, null, {
        maxLatencySec: MSE_MAX_LATENCY_SEC,
        targetLatencySec: MSE_TARGET_LATENCY_SEC,
        keepBehindSec: MSE_KEEP_BEHIND_SEC,
      });
      cell.lastLagSec = res.lagSec;
      if (res.jumped) {
        cell.player.requestKeyFrame();
      }
      updateCellChrome(cell);
    }
    if (popoutMode === 'spot' && spotState.player?.isActive() && spotState.player.activeMode() === 'fmp4') {
      const res = pruneMseBuffer(spotState.videoEl, null, {
        maxLatencySec: MSE_MAX_LATENCY_SEC,
        targetLatencySec: MSE_TARGET_LATENCY_SEC,
        keepBehindSec: MSE_KEEP_BEHIND_SEC,
      });
      if (res.jumped) spotState.player.requestKeyFrame();
    }
  }, MSE_PRUNE_INTERVAL_MS);
}

function stopMsePruneLoop() {
  if (pruneTimer) {
    clearInterval(pruneTimer);
    pruneTimer = null;
  }
}

// ---------- Visibility 20-Second Hidden-Tab Teardown + Clean Resume ----------

function onVisibilityChange() {
  if (!activeView) return;
  if (document.hidden) {
    if (hiddenTimer) clearTimeout(hiddenTimer);
    hiddenTimer = setTimeout(() => {
      hiddenTimer = null;
      if (!document.hidden || !activeView) return;
      suspendedByVisibility = true;
      cancelWaveConnect();
      teardownAllCellStreams('visibility_sleep');
      if (popoutMode === 'spot') stopSpotStream();
      updateStatusSummary();
    }, HIDDEN_TEARDOWN_MS);
  } else {
    if (hiddenTimer) {
      clearTimeout(hiddenTimer);
      hiddenTimer = null;
    }
    if (suspendedByVisibility) {
      suspendedByVisibility = false;
      if (popoutMode === 'spot') {
        if (spotState.activeSlot) connectSpotSlot(spotState.activeSlot);
      } else {
        const toResume = [];
        for (let i = 0; i < layout && i < cellPool.length; i++) {
          const cell = cellPool[i];
          if (cell.slot && !cell.authLocked && !authBreaker.tripped) {
            toResume.push(cell);
          }
        }
        scheduleWaveConnect(toResume);
      }
      updateStatusSummary();
    } else {
      // Returned within 20s: snap live-edge latency immediately < 2s
      for (let i = 0; i < layout && i < cellPool.length; i++) {
        const cell = cellPool[i];
        if (cell.player?.isActive()) {
          pruneMseBuffer(cell.videoEl, null, { maxLatencySec: 1.0, targetLatencySec: MSE_TARGET_LATENCY_SEC });
          cell.player.catchup();
        }
      }
      if (popoutMode === 'spot' && spotState.player?.isActive()) {
        pruneMseBuffer(spotState.videoEl, null, { maxLatencySec: 1.0, targetLatencySec: MSE_TARGET_LATENCY_SEC });
        spotState.player.catchup();
      }
    }
  }
}

// ---------- Camera Inventory Loading (200+ cameras + background NVR expand) ----------

async function loadCameraSlots() {
  try {
    let devices = window.__kspCamerasBridge?.getCameras?.();
    if (!Array.isArray(devices) || !devices.length) {
      devices = await api.get('api/cameras');
    }
    if (!Array.isArray(devices)) devices = [];

    const nextSlots = [];
    const nvrs = [];
    for (const d of devices) {
      if (!d || !d.id) continue;
      const baseName = d.name || d.host || d.id;
      const vendor = String(d.vendor || '').toLowerCase();
      if (d.isNvr) {
        nvrs.push(d);
        nextSlots.push({
          key: slotKeyOf(d.id, 0),
          deviceId: d.id,
          channel: 0,
          name: `${baseName} · CH1`,
          vendor,
          host: d.host || '',
          isNvr: true,
        });
      } else {
        const ch = Math.max(0, Number(d.nvrChannel > 0 ? d.nvrChannel - 1 : 0));
        nextSlots.push({
          key: slotKeyOf(d.id, ch),
          deviceId: d.id,
          channel: ch,
          name: d.channelName ? `${baseName} · ${d.channelName}` : baseName,
          vendor,
          host: d.host || '',
          isNvr: false,
        });
      }
    }

    allSlots = nextSlots;
    populateVendorFilter();
    if (popoutMode === 'spot') {
      if (!spotState.activeSlot && allSlots.length) {
        connectSpotSlot(allSlots[0]);
      }
    } else {
      bindVisibleCells();
    }

    // Background-expand NVR channels without blocking initial wall paint
    if (nvrs.length) {
      expandNvrChannelsAsync(nvrs);
    }
  } catch (err) {
    if (err?.status === 401 || err?.status === 403) {
      tripAuthBreaker(err.status);
      return;
    }
    showToast(`Không tải được danh sách camera: ${err?.message || 'lỗi mạng'}`, 'err');
  }
}

async function expandNvrChannelsAsync(nvrs) {
  let addedAny = false;
  const existingKeys = new Set(allSlots.map(s => s.key));

  for (const nvr of nvrs) {
    if (nvrExpanded.has(nvr.id) || authBreaker.tripped) continue;
    nvrExpanded.add(nvr.id);
    try {
      const res = await api.get('api/nvr/channels', { id: nvr.id, timeoutSeconds: 10 });
      const chs = Array.isArray(res?.channels) ? res.channels.filter(c => c.enable !== false) : [];
      const baseName = nvr.name || nvr.host || nvr.id;
      const vendor = String(nvr.vendor || '').toLowerCase();
      for (const chObj of chs) {
        const chIdx = Math.max(0, Number(chObj.channel || 0));
        const key = slotKeyOf(nvr.id, chIdx);
        const label = `${baseName} · CH${chIdx + 1}${chObj.name ? ' · ' + chObj.name : ''}`;
        if (existingKeys.has(key)) {
          const found = allSlots.find(s => s.key === key);
          if (found) found.name = label;
        } else {
          existingKeys.add(key);
          allSlots.push({
            key,
            deviceId: nvr.id,
            channel: chIdx,
            name: label,
            vendor,
            host: nvr.host || '',
            isNvr: true,
          });
          addedAny = true;
        }
      }
    } catch (_) {
      /* ignore unreachable NVR channel list */
    }
  }

  if (addedAny && activeView && popoutMode !== 'spot') {
    bindVisibleCells();
  }
}

function populateVendorFilter() {
  if (!ui.vendorSelect) return;
  const prev = ui.vendorSelect.value;
  const vendors = Array.from(new Set(allSlots.map(s => s.vendor).filter(Boolean))).sort();
  ui.vendorSelect.innerHTML = '<option value="">Tất cả hãng</option>' +
    vendors.map(v => `<option value="${escapeHtml(v)}">${escapeHtml(v.toUpperCase())}</option>`).join('');
  if (vendors.includes(prev)) ui.vendorSelect.value = prev;
}

// ---------- SSE Alert Integration & Cell Highlighting ----------

function handleIncomingAlert(ev, severity) {
  if (!ev || !activeView) return;
  const devId = ev.device_id || ev.deviceId || '';
  const ch0 = Math.max(0, Number(ev.channel || 1) - 1);
  const meta = getEventMeta(ev);

  // Highlight matching cell on Live Wall
  for (let i = 0; i < layout && i < cellPool.length; i++) {
    const cell = cellPool[i];
    if (!cell.slot) continue;
    if (cell.slot.deviceId === devId && (ev.channel === 0 || cell.slot.channel === ch0)) {
      cell.el.classList.add('is-alerting');
      if (cell.alertBadgeEl) {
        cell.alertBadgeEl.hidden = false;
        cell.alertBadgeEl.textContent = `${meta.icon} ${meta.label}`;
      }
      if (cell.alertTimer) clearTimeout(cell.alertTimer);
      cell.alertTimer = setTimeout(() => {
        cell.alertTimer = null;
        cell.el.classList.remove('is-alerting');
        if (cell.alertBadgeEl) cell.alertBadgeEl.hidden = true;
      }, 12000);
    }
  }

  if (popoutMode === 'spot') {
    handleSpotIncomingMessage({
      type: 'spot_alert',
      severity,
      event: ev,
      deviceId: devId,
      channel: ch0,
      ts: Date.now(),
    });
  }
}

function jumpToCamera(deviceId, channel = 0) {
  if (!deviceId) return;
  if (popoutMode === 'spot') {
    const slot = findOrBuildSlot(deviceId, channel);
    connectSpotSlot(slot);
    return;
  }
  const targetKey = slotKeyOf(deviceId, channel);
  computeFilteredSlots();
  let idx = filteredSlots.findIndex(s => s.key === targetKey);
  if (idx < 0) {
    idx = filteredSlots.findIndex(s => s.deviceId === deviceId);
  }
  if (idx < 0 && (searchText || vendorFilter)) {
    searchText = '';
    vendorFilter = '';
    if (ui.searchInput) ui.searchInput.value = '';
    if (ui.vendorSelect) ui.vendorSelect.value = '';
    computeFilteredSlots();
    idx = filteredSlots.findIndex(s => s.key === targetKey || s.deviceId === deviceId);
  }
  if (idx < 0) return;
  currentPage = Math.floor(idx / layout);
  const localIdx = idx % layout;
  bindVisibleCells();
  selectCell(localIdx);
  if (layout > 1) {
    toggleCellFullscreen(localIdx);
  }
}

async function triggerCameraDeterrence(deviceId, channel = 0) {
  if (!deviceId) return;
  try {
    await api.post('api/deterrence', {
      deviceId,
      channel,
      target: 'speaker',
      enable: true,
      pulseMs: 2500,
    });
    showToast('Đã kích hoạt còi/đèn răn đe trên camera.', 'ok');
  } catch (err) {
    showToast(`Không kích hoạt được răn đe: ${err?.message || 'lỗi'}`, 'err');
  }
}

// ---------- Spot Monitor Mode (?mode=spot) ----------

function findOrBuildSlot(deviceId, channel = 0, fallbackName = '') {
  const exact = allSlots.find(s => s.deviceId === deviceId && s.channel === channel);
  if (exact) return exact;
  const byDev = allSlots.find(s => s.deviceId === deviceId);
  if (byDev) return { ...byDev, channel, key: slotKeyOf(deviceId, channel) };
  return {
    key: slotKeyOf(deviceId, channel),
    deviceId,
    channel,
    name: fallbackName || deviceId,
    vendor: '',
    host: '',
    isNvr: false,
  };
}

function stopSpotStream() {
  spotState.player?.stop();
  if (spotState.mjpegEl) {
    spotState.mjpegEl.src = TRANSPARENT_GIF;
    spotState.mjpegEl.removeAttribute('src');
    spotState.mjpegEl.hidden = true;
  }
}

function connectSpotSlot(slot) {
  if (!slot || authBreaker.tripped || suspendedByVisibility) return;
  spotState.activeSlot = slot;
  stopSpotStream();
  spotState.zoom?.reset(false);
  if (spotState.overlayEl) {
    spotState.overlayEl.hidden = false;
    spotState.overlayEl.textContent = `Đang mở luồng HD: ${slot.name}…`;
  }
  if (spotState.titleEl && !spotState.activeEvent) {
    spotState.titleEl.textContent = slot.name;
  }
  spotState.player?.start({
    id: slot.deviceId,
    channel: slot.channel,
    stream: 0, // Spot Monitor always streams Main HD (stream=0)
    mode: 'fmp4',
  });
}

function handleSpotIncomingMessage(msg) {
  if (!msg || !msg.deviceId) return;
  const ev = msg.event || {};
  const severity = msg.severity || classifyEventSeverity(ev);
  const isManual = msg.type === 'spot_focus';
  if (!isManual && severity === 'info') return;

  const entry = {
    id: ev.id || `spot-${msg.ts || Date.now()}`,
    deviceId: msg.deviceId,
    channel: Number(msg.channel || 0),
    severity,
    event: ev,
    ts: msg.ts || Date.now(),
  };

  // Deduplicate identical event IDs received via both SSE and BroadcastChannel
  if (spotState.history.some(h => h.id === entry.id)) return;
  spotState.history.unshift(entry);
  if (spotState.history.length > 20) spotState.history.length = 20;
  renderSpotHistory();

  if (spotState.hold && !isManual) {
    showToast(`Có cảnh báo mới từ ${ev.device_name || msg.deviceId} (đang khóa giữ hình)`, 'warn');
    return;
  }

  activateSpotEntry(entry);
}

function activateSpotEntry(entry) {
  const ev = entry.event || {};
  const meta = getEventMeta(ev);
  const slot = findOrBuildSlot(entry.deviceId, entry.channel, ev.device_name || ev.deviceName || entry.deviceId);
  spotState.activeEvent = entry;

  if (spotState.headerEl) {
    spotState.headerEl.classList.toggle('is-critical', entry.severity === 'critical');
  }
  if (spotState.badgeEl) {
    spotState.badgeEl.textContent = entry.event?.event_type === 'spot_focus'
      ? '📺 SPOT FOCUS'
      : `${meta.icon} ${meta.label.toUpperCase()}`;
  }
  if (spotState.titleEl) {
    spotState.titleEl.textContent = slot.name;
  }
  if (spotState.subEl) {
    const t = formatDateTime(ev.timestamp || entry.ts, true);
    const sum = ev.summary || (ev.metadata?.plate_raw ? `Biển số ${ev.metadata.plate_raw}` : '');
    spotState.subEl.textContent = sum ? `${t} · ${sum}` : t;
  }

  connectSpotSlot(slot);
  renderSpotHistory();
}

function renderSpotHistory() {
  if (!spotState.listEl) return;
  if (!spotState.history.length) {
    spotState.listEl.innerHTML = '<div class="muted" style="padding:12px;font-size:12px;">Đang lắng nghe cảnh báo SSE &amp; BroadcastChannel…</div>';
    return;
  }
  spotState.listEl.innerHTML = spotState.history.map((item, idx) => {
    const meta = getEventMeta(item.event);
    const camName = item.event?.device_name || item.event?.deviceName || item.deviceId;
    const isAct = spotState.activeEvent && spotState.activeEvent.id === item.id;
    return `<button type="button" class="lw-spot-item ${item.severity === 'critical' ? 'is-critical' : ''} ${isAct ? 'is-active' : ''}" data-spot-idx="${idx}">
      <div class="lw-spot-item-top">
        <span>${meta.icon} ${escapeHtml(meta.label)}</span>
        <span>${escapeHtml(formatDateTime(item.ts, true))}</span>
      </div>
      <div class="lw-spot-item-sub">${escapeHtml(camName)}${item.event?.summary ? ' · ' + escapeHtml(item.event.summary) : ''}</div>
    </button>`;
  }).join('');
}

function buildSpotMonitorUI(container) {
  const spotEl = document.createElement('div');
  spotEl.className = 'lw-spot-shell';
  spotEl.dataset.testid = 'lw-spot-shell';
  spotEl.innerHTML = `
    <header class="lw-spot-header" data-role="spot-header">
      <div class="lw-spot-headline">
        <span class="lw-spot-badge" data-role="spot-badge">📺 SPOT MONITOR</span>
        <div style="min-width:0;">
          <div class="lw-spot-title" data-role="spot-title">Đang chờ cảnh báo ưu tiên…</div>
          <div class="lw-spot-sub" data-role="spot-sub">Tự động nhảy luồng Main HD khi phát hiện sự kiện khẩn cấp</div>
        </div>
      </div>
      <div class="lw-toolbar-group">
        <button type="button" class="lw-btn" data-spot-action="hold" title="Giữ nguyên camera hiện tại">🔓 Tự nhảy</button>
        <button type="button" class="lw-btn" data-spot-action="mute" title="Bật/tắt còi & giọng đọc">🔊 Âm thanh</button>
        <button type="button" class="lw-btn" data-spot-action="silence" title="Tắt còi đang kêu">🔕 Tắt còi</button>
        <button type="button" class="lw-btn is-danger" data-spot-action="deter" title="Kích hoạt răn đe camera">🚨 Răn đe</button>
        <button type="button" class="lw-btn" data-spot-action="wall" title="Chuyển sang chế độ Tường trực tiếp">⊞ Video Wall</button>
      </div>
    </header>
    <div class="lw-spot-body">
      <div class="lw-spot-stage-wrap">
        <div class="lw-stage" data-role="spot-stage">
          <video class="lw-video" autoplay muted playsinline hidden></video>
          <canvas class="lw-canvas" hidden></canvas>
          <img class="lw-mjpeg" alt="" hidden>
        </div>
        <div class="lw-cell-overlay" data-role="spot-overlay">Đang chờ sự kiện hoặc chọn camera…</div>
      </div>
      <aside class="lw-spot-rail">
        <div class="lw-spot-rail-head">
          <span>Cảnh báo gần nhất</span>
          <button type="button" class="lw-cell-btn" data-spot-action="clear">Xóa</button>
        </div>
        <div class="lw-spot-list" data-role="spot-list"></div>
      </aside>
    </div>
  `;
  container.appendChild(spotEl);

  spotState.headerEl = spotEl.querySelector('[data-role="spot-header"]');
  spotState.badgeEl = spotEl.querySelector('[data-role="spot-badge"]');
  spotState.titleEl = spotEl.querySelector('[data-role="spot-title"]');
  spotState.subEl = spotEl.querySelector('[data-role="spot-sub"]');
  spotState.stageEl = spotEl.querySelector('[data-role="spot-stage"]');
  spotState.videoEl = spotState.stageEl.querySelector('.lw-video');
  spotState.canvasEl = spotState.stageEl.querySelector('.lw-canvas');
  spotState.mjpegEl = spotState.stageEl.querySelector('.lw-mjpeg');
  spotState.overlayEl = spotEl.querySelector('[data-role="spot-overlay"]');
  spotState.listEl = spotEl.querySelector('[data-role="spot-list"]');
  spotState.holdBtn = spotEl.querySelector('[data-spot-action="hold"]');

  spotState.player = createLivePlayer({
    video: spotState.videoEl,
    canvas: spotState.canvasEl,
    onActive() {
      if (spotState.overlayEl) spotState.overlayEl.hidden = true;
      spotState.zoom?.refreshBounds();
    },
    onFallback(reason) {
      if (spotState.activeSlot && supportsLiveMjpeg(spotState.activeSlot.vendor)) {
        spotState.videoEl.hidden = true;
        spotState.canvasEl.hidden = true;
        spotState.mjpegEl.hidden = false;
        spotState.mjpegEl.src = buildApiUrl('api/live', {
          id: spotState.activeSlot.deviceId,
          channel: spotState.activeSlot.channel,
          fps: 8,
          _r: Date.now(),
        });
        if (spotState.overlayEl) spotState.overlayEl.hidden = true;
        return;
      }
      if (spotState.overlayEl) {
        spotState.overlayEl.hidden = false;
        spotState.overlayEl.textContent = `Không mở được luồng Spot (${reason || 'lỗi'})`;
      }
      probeSessionAuthOnFailure(reason);
    },
    onEnded(reason) {
      if (reason === 'session_timeout' && spotState.activeSlot && !authBreaker.tripped) {
        connectSpotSlot(spotState.activeSlot);
      }
    },
  });

  spotState.zoom = InutDMSSZoomStage.create({
    stageEl: spotState.stageEl,
    minScale: 1,
    maxScale: 8,
    doubleTapScales: [1, 2.5, 4.5],
    hdThreshold: HD_ZOOM_THRESHOLD,
    showBuiltInHUD: true,
    doubleClickZoom: true,
  });

  spotEl.addEventListener('click', (ev) => {
    const itemBtn = ev.target.closest('[data-spot-idx]');
    if (itemBtn) {
      const idx = parseInt(itemBtn.dataset.spotIdx, 10);
      if (spotState.history[idx]) activateSpotEntry(spotState.history[idx]);
      return;
    }
    const actBtn = ev.target.closest('[data-spot-action]');
    if (!actBtn) return;
    const act = actBtn.dataset.spotAction;
    if (act === 'hold') {
      spotState.hold = !spotState.hold;
      actBtn.classList.toggle('is-warn', spotState.hold);
      actBtn.textContent = spotState.hold ? '🔒 Đang giữ hình' : '🔓 Tự nhảy';
    } else if (act === 'mute') {
      const st = alarmAudio?.toggleMute();
      actBtn.textContent = st?.muted ? '🔇 Đã tắt tiếng' : '🔊 Âm thanh';
      actBtn.classList.toggle('is-warn', Boolean(st?.muted));
    } else if (act === 'silence') {
      alarmAudio?.stopSound();
    } else if (act === 'deter') {
      if (spotState.activeSlot) {
        triggerCameraDeterrence(spotState.activeSlot.deviceId, spotState.activeSlot.channel);
      }
    } else if (act === 'clear') {
      spotState.history = [];
      renderSpotHistory();
    } else if (act === 'wall') {
      location.href = resolveUrl('?mode=wall#live-wall');
    }
  });

  renderSpotHistory();
}

// ---------- UI Rendering & Controls ----------

function renderLayoutBar() {
  if (!ui.layoutBar) return;
  ui.layoutBar.querySelectorAll('.lw-layout-btn').forEach((btn) => {
    const n = Number(btn.dataset.layout);
    btn.classList.toggle('is-active', n === layout);
    btn.setAttribute('aria-pressed', n === layout ? 'true' : 'false');
  });
}

function renderToolbarStates() {
  if (ui.ecoBtn) {
    const ecoActiveNow = ecoMode && layout >= ECO_LAYOUT_THRESHOLD;
    ui.ecoBtn.classList.toggle('is-ok', ecoMode);
    ui.ecoBtn.textContent = ecoActiveNow ? '🌿 Eco: SD' : (ecoMode ? '🌿 Eco: Bật' : '⚡ HD Toàn lưới');
    ui.ecoBtn.setAttribute('aria-pressed', ecoMode ? 'true' : 'false');
  }
  if (ui.tourBtn) {
    ui.tourBtn.classList.toggle('is-active', tourEnabled);
    ui.tourBtn.textContent = tourEnabled ? '⏸ Dừng Tour' : '▶ Auto-Tour';
    ui.tourBtn.setAttribute('aria-pressed', tourEnabled ? 'true' : 'false');
  }
  if (ui.tourSelect) {
    ui.tourSelect.value = String(tourSec);
  }
  const aState = alarmAudio?.getState();
  if (ui.muteBtn && aState) {
    ui.muteBtn.classList.toggle('is-warn', aState.muted || aState.quiet);
    ui.muteBtn.textContent = aState.muted ? '🔇 Còi: Tắt' : (aState.quiet ? '🌙 Yên lặng' : '🔊 Còi & TTS');
  }
  if (ui.ttsBtn && aState) {
    ui.ttsBtn.classList.toggle('is-active', aState.ttsEnabled && !aState.muted);
    ui.ttsBtn.textContent = aState.ttsEnabled ? '🗣️ TTS: Bật' : '🗣️ TTS: Tắt';
  }
  if (ui.pwaBtn) {
    ui.pwaBtn.hidden = !deferredInstallPrompt;
  }
}

function renderPager() {
  if (!ui.pager) return;
  const pages = totalPages();
  const total = filteredSlots.length;
  const startItem = total ? (currentPage * layout + 1) : 0;
  const endItem = Math.min(total, (currentPage + 1) * layout);

  if (ui.pageInfo) {
    ui.pageInfo.textContent = `${startItem}–${endItem} / ${total} camera · Trang ${currentPage + 1}/${pages}`;
  }
  if (ui.prevBtn) ui.prevBtn.disabled = pages <= 1;
  if (ui.nextBtn) ui.nextBtn.disabled = pages <= 1;

  // Smart page pills (handles 200+ cameras cleanly with windowed pills + direct jump select)
  if (ui.pagePills) {
    const maxButtons = 7;
    let first = Math.max(0, currentPage - 3);
    let last = Math.min(pages - 1, first + maxButtons - 1);
    first = Math.max(0, last - maxButtons + 1);
    const html = [];
    for (let p = first; p <= last; p++) {
      html.push(`<button type="button" class="lw-page-pill ${p === currentPage ? 'is-active' : ''}" data-page="${p}">${p + 1}</button>`);
    }
    ui.pagePills.innerHTML = html.join('');
  }
  if (ui.pageJump) {
    ui.pageJump.hidden = pages <= 1;
    if (ui.pageJump.options.length !== pages) {
      const optsHtml = [];
      for (let p = 0; p < pages; p++) {
        optsHtml.push(`<option value="${p}">Trang ${p + 1}</option>`);
      }
      ui.pageJump.innerHTML = optsHtml.join('');
    }
    ui.pageJump.value = String(currentPage);
  }
}

function updateStatusSummary() {
  if (!ui.metaStrip) return;
  let liveCount = 0;
  for (let i = 0; i < layout && i < cellPool.length; i++) {
    const c = cellPool[i];
    if (c.player?.isActive() || (c.usingMjpeg && !c.connecting)) liveCount++;
  }
  const chips = [];
  chips.push(`<span class="lw-chip">Đang phát: ${liveCount}/${Math.min(layout, filteredSlots.length)}</span>`);
  if (ecoMode && layout >= ECO_LAYOUT_THRESHOLD) {
    chips.push('<span class="lw-chip is-eco">Eco Mode: Sub-stream SD (≥9 ô)</span>');
  }
  if (tourEnabled && totalPages() > 1) {
    const paused = isTourPausedByInteraction();
    chips.push(`<span class="lw-chip is-tour">${paused ? 'Tour tạm dừng' : `Tour: ${tourCountdown}s`}</span>`);
  }
  if (suspendedByVisibility) {
    chips.push('<span class="lw-chip">Đang nghỉ nền (tiết kiệm băng thông)</span>');
  }
  if (authBreaker.tripped) {
    chips.push(`<span class="lw-chip" style="border-color:#ef4444;color:#fecaca;">Cầu chì xác thực (${authBreaker.status})</span>`);
  }
  ui.metaStrip.innerHTML = chips.join('');
}

function buildMainWallUI(container) {
  const shell = document.createElement('div');
  shell.className = 'lw-shell';
  shell.dataset.testid = 'lw-shell';

  const layoutBtnsHtml = LAYOUT_PRESETS.map((n, idx) =>
    `<button type="button" class="lw-layout-btn ${n === layout ? 'is-active' : ''}" data-layout="${n}" data-testid="lw-layout-${n}" title="Lưới ${n} ô (phím ${idx + 1})">${n}</button>`
  ).join('');

  shell.innerHTML = `
    <div class="lw-toolbar" data-testid="lw-toolbar">
      <div class="lw-layout-bar" data-role="layout-bar" role="group" aria-label="Bố cục lưới camera">
        ${layoutBtnsHtml}
      </div>
      <div class="lw-toolbar-sep"></div>
      <div class="lw-toolbar-group">
        <button type="button" class="lw-btn" data-role="eco-btn" data-testid="lw-eco-btn" title="Tự động chuyển luồng phụ SD khi lưới từ 9 ô trở lên">🌿 Eco</button>
        <button type="button" class="lw-btn" data-role="tour-btn" data-testid="lw-tour-btn" title="Tự động xoay trang (Space)">▶ Auto-Tour</button>
        <select class="lw-select" data-role="tour-sec" aria-label="Chu kỳ xoay trang">
          <option value="10">10 giây</option>
          <option value="15">15 giây</option>
          <option value="20">20 giây</option>
          <option value="30">30 giây</option>
          <option value="60">60 giây</option>
          <option value="120">2 phút</option>
        </select>
      </div>
      <div class="lw-toolbar-sep"></div>
      <div class="lw-toolbar-group">
        <input type="search" class="lw-search" data-role="search" placeholder="Lọc tên / IP camera…" autocomplete="off">
        <select class="lw-select" data-role="vendor" aria-label="Lọc theo hãng">
          <option value="">Tất cả hãng</option>
        </select>
      </div>
      <div class="lw-toolbar-spacer"></div>
      <div class="lw-toolbar-group">
        <button type="button" class="lw-btn" data-role="mute-btn" data-testid="lw-mute-btn" title="Bật/tắt còi và đọc giọng nói cảnh báo (M)">🔊 Còi &amp; TTS</button>
        <button type="button" class="lw-btn" data-role="tts-btn" title="Bật/tắt giọng đọc tiếng Việt">🗣️ TTS</button>
        <button type="button" class="lw-btn" data-role="test-alarm-btn" title="Thử còi cảnh báo &amp; giọng đọc vi-VN">🚨 Thử còi</button>
        <button type="button" class="lw-btn" data-role="popout-wall-btn" title="Mở cửa sổ Video Wall toàn màn hình cho TV phụ">🖥️ Video Wall</button>
        <button type="button" class="lw-btn" data-role="popout-spot-btn" title="Mở cửa sổ Spot Monitor tự nhảy theo cảnh báo">📺 Spot</button>
        <button type="button" class="lw-btn is-ok" data-role="pwa-install-btn" hidden>📲 Cài PWA</button>
        <button type="button" class="lw-btn" data-role="refresh-btn" title="Tải lại danh sách &amp; nối lại luồng">↻</button>
      </div>
    </div>

    <div class="lw-banner is-danger" data-role="auth-banner" hidden>
      <span data-role="auth-msg">Phiên đăng nhập đã hết hạn (401/403). Đã dừng tự động kết nối lại.</span>
      <div class="lw-toolbar-group">
        <button type="button" class="lw-btn is-danger" data-role="auth-relogin">Đăng nhập lại</button>
      </div>
    </div>

    <div class="lw-subbar">
      <div class="lw-pager" data-role="pager">
        <button type="button" class="lw-page-pill" data-role="prev-page" title="Trang trước (←)">◀</button>
        <div class="lw-pager" data-role="page-pills"></div>
        <button type="button" class="lw-page-pill" data-role="next-page" title="Trang sau (→)">▶</button>
        <select class="lw-select" data-role="page-jump" aria-label="Nhảy nhanh tới trang" style="height:26px;"></select>
        <span data-role="page-info" style="margin-left:4px;">0/0 camera</span>
      </div>
      <div class="lw-meta-strip" data-role="meta-strip"></div>
    </div>

    <div class="lw-grid-wrap">
      <div class="lw-grid" data-role="grid" data-layout="${layout}" data-testid="lw-grid"></div>
    </div>
  `;

  container.appendChild(shell);

  ui = {
    shell,
    layoutBar: shell.querySelector('[data-role="layout-bar"]'),
    ecoBtn: shell.querySelector('[data-role="eco-btn"]'),
    tourBtn: shell.querySelector('[data-role="tour-btn"]'),
    tourSelect: shell.querySelector('[data-role="tour-sec"]'),
    searchInput: shell.querySelector('[data-role="search"]'),
    vendorSelect: shell.querySelector('[data-role="vendor"]'),
    muteBtn: shell.querySelector('[data-role="mute-btn"]'),
    ttsBtn: shell.querySelector('[data-role="tts-btn"]'),
    testAlarmBtn: shell.querySelector('[data-role="test-alarm-btn"]'),
    popoutWallBtn: shell.querySelector('[data-role="popout-wall-btn"]'),
    popoutSpotBtn: shell.querySelector('[data-role="popout-spot-btn"]'),
    pwaBtn: shell.querySelector('[data-role="pwa-install-btn"]'),
    refreshBtn: shell.querySelector('[data-role="refresh-btn"]'),
    authBanner: shell.querySelector('[data-role="auth-banner"]'),
    authReloginBtn: shell.querySelector('[data-role="auth-relogin"]'),
    pager: shell.querySelector('[data-role="pager"]'),
    prevBtn: shell.querySelector('[data-role="prev-page"]'),
    nextBtn: shell.querySelector('[data-role="next-page"]'),
    pagePills: shell.querySelector('[data-role="page-pills"]'),
    pageJump: shell.querySelector('[data-role="page-jump"]'),
    pageInfo: shell.querySelector('[data-role="page-info"]'),
    metaStrip: shell.querySelector('[data-role="meta-strip"]'),
    grid: shell.querySelector('[data-role="grid"]'),
  };

  // Wire toolbar interactions
  ui.layoutBar.addEventListener('click', (ev) => {
    const btn = ev.target.closest('[data-layout]');
    if (!btn) return;
    setLayout(Number(btn.dataset.layout));
  });

  ui.ecoBtn.addEventListener('click', () => {
    ecoMode = !ecoMode;
    prefs.ecoMode = ecoMode;
    saveWallPrefs(prefs);
    renderToolbarStates();
    for (let i = 0; i < layout && i < cellPool.length; i++) {
      syncCellStreamQuality(cellPool[i]);
    }
    updateStatusSummary();
  });

  ui.tourBtn.addEventListener('click', toggleTour);
  ui.tourSelect.addEventListener('change', () => {
    const val = parseInt(ui.tourSelect.value, 10);
    if (val >= 5) {
      tourSec = val;
      prefs.tourSec = tourSec;
      saveWallPrefs(prefs);
      if (tourEnabled) startTourTimer();
    }
  });

  ui.searchInput.addEventListener('input', () => {
    searchText = ui.searchInput.value || '';
    currentPage = 0;
    bindVisibleCells();
  });

  ui.vendorSelect.addEventListener('change', () => {
    vendorFilter = ui.vendorSelect.value || '';
    currentPage = 0;
    bindVisibleCells();
  });

  ui.prevBtn.addEventListener('click', () => goToPage(currentPage - 1));
  ui.nextBtn.addEventListener('click', () => goToPage(currentPage + 1));
  ui.pagePills.addEventListener('click', (ev) => {
    const btn = ev.target.closest('[data-page]');
    if (!btn) return;
    goToPage(parseInt(btn.dataset.page, 10));
  });
  ui.pageJump.addEventListener('change', () => {
    goToPage(parseInt(ui.pageJump.value, 10) || 0);
  });

  ui.muteBtn.addEventListener('click', () => {
    alarmAudio?.unlockAudio();
    alarmAudio?.toggleMute();
    renderToolbarStates();
  });

  ui.ttsBtn.addEventListener('click', () => {
    alarmAudio?.unlockAudio();
    const cur = alarmAudio?.getState();
    alarmAudio?.setPrefs({ ttsEnabled: !cur?.ttsEnabled });
    renderToolbarStates();
  });

  ui.testAlarmBtn.addEventListener('click', async () => {
    await alarmAudio?.unlockAudio();
    const demoSlot = cellPool[selectedCellIdx]?.slot || allSlots[0];
    alarmAudio?.handleEvent({
      id: `test-${Date.now()}`,
      device_id: demoSlot?.deviceId || 'demo',
      device_name: demoSlot?.name || 'Camera Cổng Chính',
      channel: (demoSlot?.channel || 0) + 1,
      event_type: 'intrusion',
      summary: 'Kiểm tra còi hú LocalAlarm & giọng đọc tiếng Việt',
      timestamp: new Date().toISOString(),
    }, { broadcast: true, showPopup: true, onJump: jumpToCamera, onDeterrence: triggerCameraDeterrence });
  });

  ui.popoutWallBtn.addEventListener('click', () => {
    window.open(resolveUrl('?mode=wall#live-wall'), 'kspcam_video_wall', 'noopener,width=1440,height=900');
  });

  ui.popoutSpotBtn.addEventListener('click', () => {
    window.open(resolveUrl('?mode=spot#live-wall'), 'kspcam_spot_monitor', 'noopener,width=1180,height=760');
  });

  ui.pwaBtn.addEventListener('click', async () => {
    if (!deferredInstallPrompt) return;
    try {
      deferredInstallPrompt.prompt();
      await deferredInstallPrompt.userChoice;
    } catch (_) {}
    deferredInstallPrompt = null;
    renderToolbarStates();
  });

  ui.refreshBtn.addEventListener('click', () => {
    resetAuthBreaker();
    loadCameraSlots();
  });

  ui.authReloginBtn.addEventListener('click', () => {
    try { sessionStorage.setItem('kspcam_return_hash', '#live-wall'); } catch (_) {}
    location.href = resolveUrl('login');
  });

  renderLayoutBar();
  renderToolbarStates();
}

// ---------- Keyboard Shortcuts (1–9, F, Escape, Arrows, Space, M) ----------

function onKeyDown(ev) {
  if (!activeView) return;
  const tag = (ev.target && ev.target.tagName) ? ev.target.tagName.toUpperCase() : '';
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || ev.target?.isContentEditable) return;
  if (ev.ctrlKey || ev.metaKey || ev.altKey) return;

  if (popoutMode !== 'spot' && ev.key >= '1' && ev.key <= '9') {
    const idx = parseInt(ev.key, 10) - 1;
    if (LAYOUT_PRESETS[idx] !== undefined) {
      ev.preventDefault();
      setLayout(LAYOUT_PRESETS[idx]);
    }
    return;
  }

  if (ev.key === 'f' || ev.key === 'F') {
    if (popoutMode !== 'spot') {
      ev.preventDefault();
      toggleCellFullscreen(selectedCellIdx);
    }
    return;
  }

  if (ev.key === 'Escape') {
    if (fullscreenCellIdx >= 0) {
      ev.preventDefault();
      exitCellFullscreen();
    } else if (cellPool[selectedCellIdx]?.zoom?.getScale() > 1.01) {
      ev.preventDefault();
      cellPool[selectedCellIdx].zoom.reset(true);
    }
    return;
  }

  if (ev.key === 'ArrowLeft' || ev.key === 'PageUp') {
    if (popoutMode !== 'spot' && totalPages() > 1) {
      ev.preventDefault();
      goToPage(currentPage - 1);
    }
    return;
  }

  if (ev.key === 'ArrowRight' || ev.key === 'PageDown') {
    if (popoutMode !== 'spot' && totalPages() > 1) {
      ev.preventDefault();
      goToPage(currentPage + 1);
    }
    return;
  }

  if (ev.key === ' ') {
    if (popoutMode !== 'spot' && totalPages() > 1) {
      ev.preventDefault();
      toggleTour();
    }
    return;
  }

  if (ev.key === 'm' || ev.key === 'M') {
    ev.preventDefault();
    alarmAudio?.toggleMute();
    renderToolbarStates();
  }
}

function onFullscreenChange() {
  if (!document.fullscreenElement && fullscreenCellIdx >= 0) {
    // Sync state when user exits native fullscreen via browser ESC
    const cell = cellPool[fullscreenCellIdx];
    if (cell && cell.el.classList.contains('is-fullscreen')) {
      exitCellFullscreen();
    }
  }
}

// ---------- Lifecycle: init / show / hide / register ----------

export function initLiveWallView() {
  if (initialized) return;
  rootEl = document.getElementById('view-live-wall');
  if (!rootEl) return;

  ensureStylesheetLoaded();
  registerServiceWorkerOnce();

  initialized = true;
  popoutMode = detectPopoutMode();
  if (popoutMode) {
    document.body.classList.add('lw-popout-mode', `lw-mode-${popoutMode}`);
  }

  alarmAudio = getAlarmAudio({
    onJumpToCamera: jumpToCamera,
    onDeterrence: triggerCameraDeterrence,
    onAuthLock: (status) => tripAuthBreaker(status),
  });
  alarmAudio.onStateChange(() => renderToolbarStates());
  spotState.unsubEvent = alarmAudio.onEvent((ev, sev) => handleIncomingAlert(ev, sev));
  spotState.unsubBroadcast = alarmAudio.subscribeSpotChannel((msg) => {
    if (popoutMode === 'spot') handleSpotIncomingMessage(msg);
  });

  rootEl.innerHTML = '';
  buildMainWallUI(rootEl);
  buildSpotMonitorUI(rootEl);
  ensureCellPool();

  document.addEventListener('visibilitychange', onVisibilityChange);
  document.addEventListener('keydown', onKeyDown);
  document.addEventListener('fullscreenchange', onFullscreenChange);

  window.addEventListener('beforeinstallprompt', (ev) => {
    ev.preventDefault();
    deferredInstallPrompt = ev;
    renderToolbarStates();
  });
  window.addEventListener('appinstalled', () => {
    deferredInstallPrompt = null;
    renderToolbarStates();
    showToast('Đã cài đặt ứng dụng PWA thành công.', 'ok');
  });
}

export function showLiveWallView(params = []) {
  if (!initialized) initLiveWallView();
  if (!rootEl) return;

  activeView = true;
  suspendedByVisibility = false;

  // Support deep link layout or camera (#live-wall/16)
  if (Array.isArray(params) && params[0]) {
    const requestedLayout = parseInt(params[0], 10);
    if (LAYOUT_PRESETS.includes(requestedLayout) && requestedLayout !== layout) {
      layout = requestedLayout;
      renderLayoutBar();
    }
  }

  if (!authBreaker.tripped) {
    alarmAudio?.startSSE({
      broadcast: popoutMode !== 'spot',
      showPopup: popoutMode !== 'spot',
      onJump: jumpToCamera,
      onDeterrence: triggerCameraDeterrence,
    });
  }

  startMsePruneLoop();
  if (tourEnabled && popoutMode !== 'spot') startTourTimer();

  loadCameraSlots();
}

export function hideLiveWallView() {
  if (!activeView) return;
  activeView = false;
  if (hiddenTimer) {
    clearTimeout(hiddenTimer);
    hiddenTimer = null;
  }
  cancelWaveConnect();
  stopTourTimer();
  stopMsePruneLoop();
  if (fullscreenCellIdx >= 0) exitCellFullscreen();
  teardownAllCellStreams();
  stopSpotStream();
  alarmAudio?.stopSSE();
}

export function registerLiveWallView() {
  if (typeof window === 'undefined') return false;
  const reg = window.KSPModules?.registerView;
  if (typeof reg !== 'function') return false;
  if (window.KSPModules?.views?.['live-wall']) return true;

  reg('live-wall', {
    title: 'Tường trực tiếp',
    allowViewer: true,
    navItem: {
      group: 'Vận hành',
      label: 'Tường trực tiếp',
      short: 'Live Wall',
      icon: LIVE_WALL_ICON,
      bottom: true,
    },
    show: (params) => showLiveWallView(params),
    hide: () => hideLiveWallView(),
  });

  // Auto-route popout windows (?mode=wall or ?mode=spot) directly to #live-wall
  const mode = detectPopoutMode();
  if (mode) {
    ensureStylesheetLoaded();
    document.body.classList.add('lw-popout-mode', `lw-mode-${mode}`);
    if (!location.hash || location.hash === '#dashboard') {
      location.hash = '#live-wall';
    }
  }
  return true;
}

// Self-register cleanly regardless of script load order
if (typeof window !== 'undefined') {
  window.__kspLiveWall = {
    init: initLiveWallView,
    show: showLiveWallView,
    hide: hideLiveWallView,
    setLayout,
    pruneMseBuffer,
    LAYOUT_PRESETS,
  };
  if (!registerLiveWallView()) {
    window.addEventListener('DOMContentLoaded', () => {
      if (!registerLiveWallView()) {
        window.addEventListener('load', () => registerLiveWallView(), { once: true });
      }
    }, { once: true });
  }
}

export default {
  initLiveWallView,
  showLiveWallView,
  hideLiveWallView,
  registerLiveWallView,
  pruneMseBuffer,
  LAYOUT_PRESETS,
};
