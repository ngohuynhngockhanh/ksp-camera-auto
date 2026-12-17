/**
 * Review v2 Non-Invasive Upgrade Module (hooks cleanly into #view-review):
 * 1. 7-Day Calendar Strip with recording & AI event indicators
 * 2. Event-Aware Smart Fast-Forward (1x inside [start-3s, end+6s], 4x outside)
 * 3. Frame-by-Frame Stepping (-1f / +1f + ',' / '.' shortcuts)
 * 4. 4-Channel 2x2 Synchronized Playback (300ms master clock, >0.65s drift resync)
 * 5. 6-Part Forensic Evidence .zip & 2x2 Grid MP4 Export Modals
 */
import { api, RETURN_HASH_KEY } from '../core/api.js';
import { buildApiUrl, resolveUrl } from '../core/url.js';
import { escapeHtml, setBusy } from '../core/dom.js';
import { showToast } from '../components/toast.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';

const SMART_PRE_MS = 3000;
const SMART_POST_MS = 6000;
const SMART_FAST_RATE = 4;
const DEFAULT_FRAME_SEC = 1 / 25;
const QUAD_MASTER_TICK_MS = 300;
const QUAD_DRIFT_RESYNC_SEC = 0.65;
const QUAD_RESYNC_COOLDOWN_MS = 1500;
const DAY_NAMES_VI = ['CN', 'T2', 'T3', 'T4', 'T5', 'T6', 'T7'];

const $ = (id) => document.getElementById(id);
const pad2 = (n) => String(n).padStart(2, '0');
const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));

const fmtDate = (d) => `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
const fmtHMS = (sec) => {
  const s = clamp(Math.floor(sec), 0, 86399);
  const hh = Math.floor(s / 3600);
  const mm = Math.floor((s % 3600) / 60);
  const ss = s % 60;
  return `${pad2(hh)}:${pad2(mm)}:${pad2(ss)}`;
};
const fmtParam = (d) => `${fmtDate(d)}T${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
const parseHMS = (str) => {
  const m = /^(\d{1,2}):(\d{2})(?::(\d{2}))?$/.exec(String(str || '').trim());
  if (!m) return null;
  const h = Number(m[1]), mi = Number(m[2]), s = Number(m[3] || 0);
  if (h > 23 || mi > 59 || s > 59) return null;
  return h * 3600 + mi * 60 + s;
};

function isAdmin() {
  const role = window.__kspCore?.store?.get('session.role') || window.__kspBootState?.role;
  return role === 'admin';
}

function parseSelectedCam() {
  const val = $('rv-cam')?.value || '';
  const ch = Math.max(0, parseInt($('rv-channel')?.value, 10) || 0);
  if (!val) return null;
  const [id, chPart] = val.split('@@');
  const cams = window._rvCams || [];
  const found = cams.find(c => c.id === id && Number(c.reviewChannel || 0) === (Number(chPart) || 0))
    || cams.find(c => c.id === id);
  return {
    id,
    channel: ch,
    name: found?.reviewLabel || found?.name || found?.host || id,
  };
}

function getAllReviewCams() {
  if (Array.isArray(window._rvCams) && window._rvCams.length) return window._rvCams;
  const fallback = window.__kspCamerasBridge?.getCameras?.() || [];
  return fallback.map(c => ({ ...c, reviewChannel: 0 }));
}

function parseVideoClipStartMs(videoEl) {
  const raw = videoEl?.currentSrc || videoEl?.src || '';
  if (!raw) return null;
  try {
    const u = new URL(raw, document.baseURI);
    const s = u.searchParams.get('start');
    if (!s) return null;
    const ms = new Date(s.replace(' ', 'T')).getTime();
    return Number.isFinite(ms) ? ms : null;
  } catch (_) {
    return null;
  }
}

function parseVideoClipEndMs(videoEl) {
  const raw = videoEl?.currentSrc || videoEl?.src || '';
  if (!raw) return null;
  try {
    const u = new URL(raw, document.baseURI);
    const e = u.searchParams.get('end');
    if (!e) return null;
    const ms = new Date(e.replace(' ', 'T')).getTime();
    return Number.isFinite(ms) ? ms : null;
  } catch (_) {
    return null;
  }
}

/* ---------- Module State ---------- */
const st = {
  mounted: false,
  selectedDay: fmtDate(new Date()),
  calCache: new Map(), // key -> { recDays: Set, evDays: Set, at: number }
  smartFF: false,
  smartIntervals: [],  // sorted merged [startMs, endMs]
  smartLoadedKey: '',
  smartTimer: null,
  frameStepSec: DEFAULT_FRAME_SEC,
  lastMediaTime: null,
  mode: 'single',      // 'single' | 'quad'
  quad: {
    date: fmtDate(new Date()),
    curSec: Math.max(0, new Date().getHours() * 3600 + new Date().getMinutes() * 60 - 300),
    chunkStartSec: 0,
    chunkDurSec: 60,
    speed: 1,
    playing: false,
    gen: 0,
    anchorWallMs: 0,
    advancing: false,
    timer: null,
    hideTimer: null,
    slots: [null, null, null, null], // { camId, channel, videoEl, selectEl, statusEl, msgEl, muteBtn, lastResyncMs, active }
  },
  privacyMasks: [],
};

/* ---------- 1. 7-Day Calendar Strip ---------- */

function build7DayStrip() {
  const quickEl = $('rv-quick');
  if (!quickEl || $('rv2-cal-strip')) return;

  const strip = document.createElement('div');
  strip.id = 'rv2-cal-strip';
  strip.className = 'rv2-cal-strip';
  strip.setAttribute('role', 'group');
  strip.setAttribute('aria-label', 'Lịch 7 ngày gần nhất');
  quickEl.insertAdjacentElement('afterend', strip);

  render7DayStrip();
}

function getLast7Days() {
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const out = [];
  for (let i = 6; i >= 0; i--) {
    const d = new Date(today.getTime() - i * 86400e3);
    out.push({
      iso: fmtDate(d),
      dayName: i === 0 ? 'Hôm nay' : DAY_NAMES_VI[d.getDay()],
      shortDate: `${pad2(d.getDate())}/${pad2(d.getMonth() + 1)}`,
    });
  }
  return out;
}

function render7DayStrip() {
  const strip = $('rv2-cal-strip');
  if (!strip) return;
  const cam = parseSelectedCam();
  const key = cam ? `${cam.id}|${cam.channel}` : '';
  const cached = st.calCache.get(key);
  const recDays = cached?.recDays || new Set();
  const evDays = cached?.evDays || new Set();
  const days = getLast7Days();

  strip.innerHTML = days.map(d => {
    const active = d.iso === st.selectedDay;
    const hasRec = recDays.has(d.iso);
    const hasEv = evDays.has(d.iso);
    return `
      <button type="button" class="rv2-cal-day ${active ? 'active' : ''}" data-rv2-day="${d.iso}" title="Xem ngày ${d.shortDate}${hasRec ? ' (có bản ghi)' : ''}${hasEv ? ' (có sự kiện AI)' : ''}">
        <span>${escapeHtml(d.dayName)}</span>
        <span class="tabular-nums">${escapeHtml(d.shortDate)}</span>
        <span class="rv2-cal-dots">
          ${hasRec ? '<span class="rv2-dot-rec" aria-label="Có bản ghi"></span>' : ''}
          ${hasEv ? '<span class="rv2-dot-ev" aria-label="Có sự kiện"></span>' : ''}
        </span>
      </button>
    `;
  }).join('');

  strip.querySelectorAll('[data-rv2-day]').forEach(btn => {
    btn.addEventListener('click', () => {
      const iso = btn.dataset.rv2Day;
      st.selectedDay = iso;
      st.quad.date = iso;
      const qDate = $('rv2-quad-date');
      if (qDate) qDate.value = iso;
      render7DayStrip();

      if (st.mode === 'quad') {
        if (st.quad.playing) syncPlayQuadAt(st.quad.curSec);
        return;
      }
      const dateInput = $('rv-date');
      const loadBtn = $('rv-load-day');
      if (dateInput && loadBtn) {
        dateInput.value = iso;
        loadBtn.click();
      }
    });
  });
}

async function refresh7DayAvailability(force = false) {
  const cam = parseSelectedCam();
  if (!cam) return;
  const key = `${cam.id}|${cam.channel}`;
  const prev = st.calCache.get(key);
  if (!force && prev && Date.now() - prev.at < 60000) {
    render7DayStrip();
    return;
  }

  const end = new Date();
  const start = new Date(end.getTime() - 7 * 86400e3);
  const recDays = new Set();
  const evDays = new Set();

  const [recRes, evRes] = await Promise.all([
    api.get('api/recordings', {
      id: cam.id,
      channel: cam.channel,
      start: fmtParam(start),
      end: fmtParam(end),
      timeoutSeconds: 15,
    }).catch(() => null),
    api.get('api/events/search', {
      deviceId: cam.id,
      from: Math.floor(start.getTime() / 1000),
      to: Math.floor(end.getTime() / 1000),
      limit: 200,
    }).catch(() => null),
  ]);

  for (const r of (recRes?.recordings || [])) {
    const day = String(r.startTime || '').slice(0, 10);
    if (day) recDays.add(day);
    if (Array.isArray(r.events) && r.events.length && day) evDays.add(day);
  }
  const evItems = Array.isArray(evRes) ? evRes : (evRes?.items || evRes?.events || []);
  for (const ev of evItems) {
    const ts = ev.ts_unix ? ev.ts_unix * 1000 : new Date(ev.ts_iso || ev.ts || 0).getTime();
    if (Number.isFinite(ts) && ts > 0) evDays.add(fmtDate(new Date(ts)));
  }

  st.calCache.set(key, { recDays, evDays, at: Date.now() });
  render7DayStrip();
}

/* ---------- 2. Smart Fast-Forward (1x in [start-3s, end+6s] / 4x outside) & Frame Step (-1f/+1f) ---------- */

function mergeIntervals(raw) {
  if (!raw.length) return [];
  const sorted = raw.slice().sort((a, b) => a[0] - b[0]);
  const out = [sorted[0].slice()];
  for (let i = 1; i < sorted.length; i++) {
    const cur = sorted[i];
    const last = out[out.length - 1];
    if (cur[0] <= last[1]) last[1] = Math.max(last[1], cur[1]);
    else out.push(cur.slice());
  }
  return out;
}

function isWallMsInEvent(wallMs) {
  let lo = 0, hi = st.smartIntervals.length - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const iv = st.smartIntervals[mid];
    if (wallMs < iv[0]) hi = mid - 1;
    else if (wallMs > iv[1]) lo = mid + 1;
    else return true;
  }
  return false;
}

async function ensureSmartEventsLoaded(clipStartMs, clipEndMs) {
  const cam = parseSelectedCam();
  if (!cam || !clipStartMs) return;
  const endMs = clipEndMs && clipEndMs > clipStartMs ? clipEndMs : clipStartMs + 600e3;
  const winKey = `${cam.id}|${cam.channel}|${Math.floor(clipStartMs / 60000)}|${Math.ceil(endMs / 60000)}`;
  if (st.smartLoadedKey === winKey) return;
  st.smartLoadedKey = winKey;

  const intervals = [];
  const fromUnix = Math.floor((clipStartMs - 60000) / 1000);
  const toUnix = Math.ceil((endMs + 60000) / 1000);

  let evRes = null;
  try {
    evRes = await api.get('api/events/search', {
      deviceId: cam.id,
      from: fromUnix,
      to: toUnix,
      limit: 250,
    });
  } catch (_) {
    try {
      evRes = await api.get('api/events/list', { device_id: cam.id, limit: 200 });
    } catch (__) {
      evRes = null;
    }
  }

  const items = Array.isArray(evRes) ? evRes : (evRes?.items || evRes?.events || []);
  for (const ev of items) {
    const devId = ev.device_id || ev.deviceId || '';
    if (devId && devId !== cam.id) continue;
    const tStart = ev.ts_unix
      ? Number(ev.ts_unix) * 1000
      : new Date(ev.ts_iso || ev.timestamp || ev.ts || 0).getTime();
    if (!Number.isFinite(tStart) || tStart <= 0) continue;
    const tEnd = ev.end_ts_unix
      ? Number(ev.end_ts_unix) * 1000
      : (ev.duration_sec ? tStart + Number(ev.duration_sec) * 1000 : tStart);
    intervals.push([tStart - SMART_PRE_MS, Math.max(tStart, tEnd) + SMART_POST_MS]);
  }

  // Also include recording-flagged event spans from the active camera
  try {
    const recRes = await api.get('api/recordings', {
      id: cam.id,
      channel: cam.channel,
      start: fmtParam(new Date(clipStartMs - 30000)),
      end: fmtParam(new Date(endMs + 30000)),
      timeoutSeconds: 10,
    });
    for (const r of (recRes?.recordings || [])) {
      if (!Array.isArray(r.events) || !r.events.length) continue;
      const rs = new Date(String(r.startTime).replace(' ', 'T')).getTime();
      const re = new Date(String(r.endTime).replace(' ', 'T')).getTime();
      if (Number.isFinite(rs) && Number.isFinite(re) && re >= rs) {
        intervals.push([rs - SMART_PRE_MS, re + SMART_POST_MS]);
      }
    }
  } catch (_) {}

  st.smartIntervals = mergeIntervals(intervals);
}

function updateSmartFastForward() {
  const badge = $('rv2-smartff-badge');
  const v = $('rv-video');
  if (!v) return;
  if (!st.smartFF) {
    if (badge) {
      badge.hidden = true;
      badge.className = 'rv2-smartff-badge';
    }
    return;
  }
  const clipStartMs = parseVideoClipStartMs(v);
  if (!clipStartMs) {
    if (badge) {
      badge.hidden = false;
      badge.className = 'rv2-smartff-badge';
      badge.textContent = 'Smart FF · Chờ video';
    }
    return;
  }
  const clipEndMs = parseVideoClipEndMs(v);
  ensureSmartEventsLoaded(clipStartMs, clipEndMs);

  const wallMs = clipStartMs + (v.currentTime || 0) * 1000;
  const inEvent = isWallMsInEvent(wallMs);
  const targetRate = inEvent ? 1 : SMART_FAST_RATE;
  if (Math.abs((v.playbackRate || 1) - targetRate) > 0.05) {
    try { v.playbackRate = targetRate; } catch (_) {}
  }
  if (badge) {
    badge.hidden = false;
    badge.className = 'rv2-smartff-badge ' + (inEvent ? 'is-event' : 'is-fast');
    badge.textContent = inEvent ? 'Sự kiện · 1×' : `Tua nhanh · ${SMART_FAST_RATE}×`;
  }
}

function stepSingleVideoFrame(dir) {
  const v = $('rv-video');
  if (!v) return;
  try { v.pause(); } catch (_) {}
  const step = clamp(st.frameStepSec || DEFAULT_FRAME_SEC, 1 / 60, 0.1);
  const dur = Number.isFinite(v.duration) && v.duration > 0 ? v.duration : Infinity;
  const next = clamp((v.currentTime || 0) + dir * step, 0, dur);
  try { v.currentTime = next; } catch (_) {}
}

function wireSingleControlsUpgrade() {
  const controls = document.querySelector('#view-review .review-controls');
  const seekGroup = document.querySelector('#view-review .rv-seek-group');
  const v = $('rv-video');
  if (!controls || !v) return;

  // Inject -1f / +1f frame step buttons
  if (seekGroup && !$('rv2-step-prev')) {
    const btnPrev = document.createElement('button');
    btnPrev.id = 'rv2-step-prev';
    btnPrev.type = 'button';
    btnPrev.className = 'btn btn-ghost';
    btnPrev.dataset.testid = 'rv2-step-prev';
    btnPrev.title = 'Lùi 1 khung hình (phím ,)';
    btnPrev.setAttribute('aria-label', 'Lùi 1 khung hình');
    btnPrev.textContent = '-1f';
    btnPrev.addEventListener('click', () => stepSingleVideoFrame(-1));

    const btnNext = document.createElement('button');
    btnNext.id = 'rv2-step-next';
    btnNext.type = 'button';
    btnNext.className = 'btn btn-ghost';
    btnNext.dataset.testid = 'rv2-step-next';
    btnNext.title = 'Tiến 1 khung hình (phím .)';
    btnNext.setAttribute('aria-label', 'Tiến 1 khung hình');
    btnNext.textContent = '+1f';
    btnNext.addEventListener('click', () => stepSingleVideoFrame(1));

    seekGroup.prepend(btnPrev);
    seekGroup.append(btnNext);
  }

  // Adaptive FPS estimate via requestVideoFrameCallback if available
  if (typeof v.requestVideoFrameCallback === 'function') {
    const trackFrame = (_now, meta) => {
      if (meta && Number.isFinite(meta.mediaTime)) {
        if (st.lastMediaTime !== null) {
          const dt = meta.mediaTime - st.lastMediaTime;
          if (dt > 0.014 && dt < 0.12 && v.playbackRate === 1) {
            st.frameStepSec = st.frameStepSec * 0.7 + dt * 0.3;
          }
        }
        st.lastMediaTime = meta.mediaTime;
      }
      if (!v.paused && !v.ended) v.requestVideoFrameCallback(trackFrame);
    };
    v.addEventListener('playing', () => {
      st.lastMediaTime = null;
      v.requestVideoFrameCallback(trackFrame);
    });
  }

  // Inject Smart FF button + live state pill
  if (!$('rv2-smartff-btn')) {
    const btn = document.createElement('button');
    btn.id = 'rv2-smartff-btn';
    btn.type = 'button';
    btn.className = 'btn btn-sm btn-ghost rv2-smartff-btn';
    btn.dataset.testid = 'rv2-smartff-btn';
    btn.title = 'Tự động phát 1× quanh sự kiện [đầu-3s, cuối+6s] và tua nhanh 4× đoạn trống';
    btn.textContent = 'Smart FF 1×/4×';

    const badge = document.createElement('span');
    badge.id = 'rv2-smartff-badge';
    badge.className = 'rv2-smartff-badge';
    badge.hidden = true;

    btn.addEventListener('click', () => {
      st.smartFF = !st.smartFF;
      btn.classList.toggle('is-active', st.smartFF);
      btn.setAttribute('aria-pressed', st.smartFF ? 'true' : 'false');
      if (st.smartFF) {
        st.smartLoadedKey = '';
        updateSmartFastForward();
        if (!st.smartTimer) st.smartTimer = setInterval(updateSmartFastForward, 250);
        showToast('Đã bật Smart FF: 1× trong vùng sự kiện [-3s..+6s], 4× đoạn trống.', 'ok');
      } else {
        if (st.smartTimer) { clearInterval(st.smartTimer); st.smartTimer = null; }
        const baseRate = parseFloat($('rv-speed')?.value) || 1;
        try { v.playbackRate = baseRate; } catch (_) {}
        updateSmartFastForward();
        showToast('Đã tắt Smart FF.', 'ok');
      }
    });

    controls.append(btn, badge);
  }

  v.addEventListener('timeupdate', () => {
    if (st.smartFF) updateSmartFastForward();
  });
  v.addEventListener('loadeddata', () => {
    if (st.smartFF) {
      st.smartLoadedKey = '';
      updateSmartFastForward();
    }
  });

  // Keyboard shortcuts ',' (-1f) and '.' (+1f) on active review view
  document.addEventListener('keydown', ev => {
    const view = $('view-review');
    if (!view || !view.classList.contains('active')) return;
    const tag = (ev.target?.tagName || '').toLowerCase();
    if (tag === 'input' || tag === 'textarea' || tag === 'select' || ev.target?.isContentEditable) return;
    if (ev.key === ',') {
      ev.preventDefault();
      if (st.mode === 'quad') stepQuadFrame(-1);
      else stepSingleVideoFrame(-1);
    } else if (ev.key === '.') {
      ev.preventDefault();
      if (st.mode === 'quad') stepQuadFrame(1);
      else stepSingleVideoFrame(1);
    }
  });
}

/* ---------- 3. 4-Channel 2x2 Synchronized Playback (300ms clock + >0.65s drift resync) ---------- */

function buildModeBarAndQuadPanel() {
  const stage = document.querySelector('#view-review .review-stage');
  if (!stage || $('rv2-mode-bar')) return;

  const modeBar = document.createElement('div');
  modeBar.id = 'rv2-mode-bar';
  modeBar.className = 'rv2-mode-bar';
  modeBar.innerHTML = `
    <div class="w4-tab-bar" role="tablist" aria-label="Chế độ xem lại">
      <button type="button" class="w4-tab-btn active" data-rv2-mode="single" role="tab" aria-selected="true">1 kênh (Timeline)</button>
      <button type="button" class="w4-tab-btn" data-rv2-mode="quad" role="tab" aria-selected="false">4 kênh đồng bộ (2×2)</button>
    </div>
    <span class="muted" style="font-size:0.78rem;">Phím tắt: <code>,</code> lùi 1 frame · <code>.</code> tiến 1 frame</span>
  `;

  const quadPanel = document.createElement('div');
  quadPanel.id = 'rv2-quad-panel';
  quadPanel.className = 'rv2-quad-panel';
  quadPanel.hidden = true;
  quadPanel.innerHTML = `
    <div class="rv2-quad-controls">
      <button type="button" class="btn btn-sm btn-primary" id="rv2-quad-play" data-testid="rv2-quad-play">▶ Phát đồng bộ</button>
      <button type="button" class="btn btn-sm btn-ghost" id="rv2-quad-step-prev" title="Lùi 1 frame">-1f</button>
      <button type="button" class="btn btn-sm btn-ghost" id="rv2-quad-step-next" title="Tiến 1 frame">+1f</button>
      <button type="button" class="btn btn-sm btn-ghost" id="rv2-quad-back10">-10s</button>
      <button type="button" class="btn btn-sm btn-ghost" id="rv2-quad-fwd10">+10s</button>
      <input type="date" id="rv2-quad-date" value="${st.quad.date}" style="max-width:142px;">
      <input type="time" id="rv2-quad-time" step="1" value="${fmtHMS(st.quad.curSec)}" style="max-width:124px;">
      <select id="rv2-quad-speed" style="max-width:86px;">
        <option value="0.5">0.5×</option>
        <option value="1" selected>1×</option>
        <option value="2">2×</option>
        <option value="4">4×</option>
      </select>
      <select id="rv2-quad-chunk" style="max-width:96px;" title="Độ dài mỗi đoạn đồng bộ">
        <option value="45">Đoạn 45s</option>
        <option value="60" selected>Đoạn 60s</option>
        <option value="120">Đoạn 120s</option>
      </select>
      <span class="rv2-quad-clock tabular-nums" id="rv2-quad-clock">${st.quad.date} ${fmtHMS(st.quad.curSec)}</span>
    </div>
    <div class="rv2-quad-scrub-wrap">
      <input type="range" id="rv2-quad-scrub" class="rv2-quad-scrub" min="0" max="86399" value="${st.quad.curSec}" aria-label="Thanh thời gian 24 giờ đồng bộ 4 kênh">
      <div class="rv2-quad-scrub-labels"><span>00:00</span><span>06:00</span><span>12:00</span><span>18:00</span><span>23:59</span></div>
    </div>
    <div class="rv2-quad-grid" id="rv2-quad-grid">
      ${[0, 1, 2, 3].map(i => `
        <div class="rv2-quad-cell" data-quad-slot="${i}">
          <div class="rv2-quad-cell-head">
            <select id="rv2-q-sel-${i}" aria-label="Camera ô ${i + 1}"></select>
            <button type="button" class="btn btn-sm btn-ghost" id="rv2-q-mute-${i}" title="Bật/tắt âm thanh">🔇</button>
            <span class="rv2-quad-cell-status" id="rv2-q-st-${i}">Chờ</span>
          </div>
          <div class="rv2-quad-video-box">
            <video id="rv2-q-vid-${i}" playsinline muted preload="metadata"></video>
            <div class="rv2-quad-overlay-msg" id="rv2-q-msg-${i}">Chọn camera rồi bấm Phát đồng bộ</div>
          </div>
        </div>
      `).join('')}
    </div>
  `;

  stage.prepend(quadPanel);
  stage.prepend(modeBar);

  for (let i = 0; i < 4; i++) {
    const slot = {
      index: i,
      camId: '',
      channel: 0,
      selectEl: $(`rv2-q-sel-${i}`),
      videoEl: $(`rv2-q-vid-${i}`),
      statusEl: $(`rv2-q-st-${i}`),
      msgEl: $(`rv2-q-msg-${i}`),
      muteBtn: $(`rv2-q-mute-${i}`),
      lastResyncMs: 0,
      active: false,
    };
    slot.muteBtn?.addEventListener('click', () => {
      slot.videoEl.muted = !slot.videoEl.muted;
      slot.muteBtn.textContent = slot.videoEl.muted ? '🔇' : '🔊';
    });
    slot.selectEl?.addEventListener('change', () => {
      const [cid, ch] = (slot.selectEl.value || '').split('@@');
      slot.camId = cid || '';
      slot.channel = Number(ch) || 0;
      if (st.mode === 'quad' && st.quad.playing) syncPlayQuadAt(st.quad.curSec);
    });
    st.quad.slots[i] = slot;
  }

  modeBar.querySelectorAll('[data-rv2-mode]').forEach(btn => {
    btn.addEventListener('click', () => setReviewMode(btn.dataset.rv2Mode));
  });

  $('rv2-quad-play')?.addEventListener('click', () => {
    if (st.quad.playing) stopQuadPlayback(false);
    else startQuadPlayback();
  });
  $('rv2-quad-step-prev')?.addEventListener('click', () => stepQuadFrame(-1));
  $('rv2-quad-step-next')?.addEventListener('click', () => stepQuadFrame(1));
  $('rv2-quad-back10')?.addEventListener('click', () => seekQuadDelta(-10));
  $('rv2-quad-fwd10')?.addEventListener('click', () => seekQuadDelta(10));
  $('rv2-quad-date')?.addEventListener('change', ev => {
    if (ev.target.value) {
      st.quad.date = ev.target.value;
      st.selectedDay = ev.target.value;
      render7DayStrip();
      updateQuadClockUI();
      if (st.quad.playing) syncPlayQuadAt(st.quad.curSec);
    }
  });
  $('rv2-quad-time')?.addEventListener('change', ev => {
    const sec = parseHMS(ev.target.value);
    if (sec !== null) {
      st.quad.curSec = sec;
      updateQuadClockUI();
      syncPlayQuadAt(sec);
    }
  });
  $('rv2-quad-speed')?.addEventListener('change', ev => {
    const nextSpd = parseFloat(ev.target.value) || 1;
    if (st.quad.playing && st.quad.anchorWallMs > 0) {
      const elapsed = ((Date.now() - st.quad.anchorWallMs) / 1000) * st.quad.speed;
      st.quad.anchorWallMs = Date.now() - (elapsed / nextSpd) * 1000;
    }
    st.quad.speed = nextSpd;
    for (const s of st.quad.slots) {
      if (s?.videoEl) { try { s.videoEl.playbackRate = nextSpd; } catch (_) {} }
    }
  });
  $('rv2-quad-chunk')?.addEventListener('change', ev => {
    st.quad.chunkDurSec = clamp(parseInt(ev.target.value, 10) || 60, 30, 180);
  });
  $('rv2-quad-scrub')?.addEventListener('input', ev => {
    st.quad.curSec = clamp(Number(ev.target.value) || 0, 0, 86399);
    updateQuadClockUI();
  });
  $('rv2-quad-scrub')?.addEventListener('change', ev => {
    st.quad.curSec = clamp(Number(ev.target.value) || 0, 0, 86399);
    st.quad.playing = true;
    syncPlayQuadAt(st.quad.curSec);
  });
}

function populateQuadSelectors() {
  const cams = getAllReviewCams();
  const optsHtml = '<option value="">— Trống —</option>' + cams.map(c => {
    const val = `${c.id}@@${Number(c.reviewChannel || 0)}`;
    const lbl = c.reviewLabel || c.name || c.host || c.id;
    return `<option value="${escapeHtml(val)}">${escapeHtml(lbl)}</option>`;
  }).join('');

  st.quad.slots.forEach((slot, i) => {
    if (!slot || !slot.selectEl) return;
    const prevVal = slot.camId ? `${slot.camId}@@${slot.channel}` : '';
    slot.selectEl.innerHTML = optsHtml;
    if (prevVal && cams.some(c => `${c.id}@@${Number(c.reviewChannel || 0)}` === prevVal)) {
      slot.selectEl.value = prevVal;
    } else if (cams[i]) {
      const defVal = `${cams[i].id}@@${Number(cams[i].reviewChannel || 0)}`;
      slot.selectEl.value = defVal;
      slot.camId = cams[i].id;
      slot.channel = Number(cams[i].reviewChannel || 0);
    }
  });
}

function setReviewMode(nextMode) {
  const mode = nextMode === 'quad' ? 'quad' : 'single';
  st.mode = mode;
  document.querySelectorAll('#rv2-mode-bar [data-rv2-mode]').forEach(b => {
    const act = b.dataset.rv2Mode === mode;
    b.classList.toggle('active', act);
    b.setAttribute('aria-selected', act ? 'true' : 'false');
  });

  const singleWrap = document.querySelector('#view-review .review-video-wrap');
  const singleTimeline = $('rv-timeline');
  const singleControls = document.querySelector('#view-review .review-controls');
  const quadPanel = $('rv2-quad-panel');

  if (mode === 'quad') {
    try { $('rv-video')?.pause(); } catch (_) {}
    if (singleWrap) singleWrap.hidden = true;
    if (singleTimeline) singleTimeline.hidden = true;
    if (singleControls) singleControls.hidden = true;
    if (quadPanel) quadPanel.hidden = false;
    populateQuadSelectors();
    updateQuadClockUI();
  } else {
    stopQuadPlayback(true);
    if (quadPanel) quadPanel.hidden = true;
    if (singleWrap) singleWrap.hidden = false;
    if (singleTimeline) singleTimeline.hidden = false;
    if (singleControls) singleControls.hidden = false;
  }
}

function updateQuadClockUI() {
  const clk = $('rv2-quad-clock');
  const scrub = $('rv2-quad-scrub');
  const tIn = $('rv2-quad-time');
  const hms = fmtHMS(st.quad.curSec);
  if (clk) clk.textContent = `${st.quad.date} ${hms}`;
  if (scrub) scrub.value = String(Math.round(st.quad.curSec));
  if (tIn && document.activeElement !== tIn) tIn.value = hms;
}

function setQuadPlayUI(playing) {
  const btn = $('rv2-quad-play');
  if (btn) btn.textContent = playing ? '⏸ Tạm dừng' : '▶ Phát đồng bộ';
}

function ensureQuadMasterTimer() {
  if (!st.quad.playing || st.mode !== 'quad' || st.quad.timer) return;
  // 300ms master clock + >0.65s drift resync (ported from swiftlet.js pattern)
  st.quad.timer = setInterval(() => {
    if (!st.quad.playing || st.mode !== 'quad') return;
    if (!st.quad.anchorWallMs) return;

    const now = Date.now();
    const elapsedSec = ((now - st.quad.anchorWallMs) / 1000) * st.quad.speed;
    const nextSec = Math.min(86399, st.quad.chunkStartSec + elapsedSec);
    st.quad.curSec = nextSec;
    updateQuadClockUI();

    for (const slot of st.quad.slots) {
      if (!slot || !slot.active || !slot.videoEl) continue;
      const v = slot.videoEl;
      if (v.readyState < 2 || v.seeking || v.ended) continue;
      if (v.paused) {
        v.play().catch(() => {});
        continue;
      }
      const cur = Number.isFinite(v.currentTime) ? v.currentTime : 0;
      const drift = cur - elapsedSec;
      if (Math.abs(drift) > QUAD_DRIFT_RESYNC_SEC && (now - slot.lastResyncMs) >= QUAD_RESYNC_COOLDOWN_MS) {
        let maxSeek = Math.max(0, st.quad.chunkDurSec - 0.5);
        if (Number.isFinite(v.duration) && v.duration > 0.3) {
          maxSeek = Math.min(maxSeek, v.duration - 0.2);
        }
        const target = clamp(elapsedSec, 0, maxSeek);
        try {
          v.currentTime = target;
          slot.lastResyncMs = now;
          if (slot.statusEl) {
            slot.statusEl.textContent = `Chỉnh lệch ${drift > 0 ? '+' : ''}${drift.toFixed(2)}s`;
          }
        } catch (_) {}
      } else if (slot.statusEl && Math.abs(drift) <= QUAD_DRIFT_RESYNC_SEC) {
        slot.statusEl.textContent = `Đồng bộ (${drift >= 0 ? '+' : ''}${drift.toFixed(1)}s)`;
      }
    }

    const chunkEnd = Math.min(86399, st.quad.chunkStartSec + st.quad.chunkDurSec);
    if (!st.quad.advancing && nextSec >= chunkEnd - 0.75) {
      if (chunkEnd >= 86399) {
        stopQuadPlayback(false);
        return;
      }
      st.quad.advancing = true;
      syncPlayQuadAt(chunkEnd);
    }
  }, QUAD_MASTER_TICK_MS);
}

function resetQuadSlotVideo(slot) {
  if (!slot || !slot.videoEl) return;
  slot.active = false;
  try {
    slot.videoEl.pause();
    slot.videoEl.removeAttribute('src');
    slot.videoEl.load();
  } catch (_) {}
}

function syncPlayQuadAt(sec) {
  const myGen = ++st.quad.gen;
  if (st.quad.timer) {
    clearInterval(st.quad.timer);
    st.quad.timer = null;
  }
  st.quad.anchorWallMs = 0;
  st.quad.advancing = false;
  st.quad.playing = true;
  setQuadPlayUI(true);

  const startSec = clamp(Math.floor(sec), 0, 86370);
  const endSec = Math.min(86399, startSec + st.quad.chunkDurSec);
  st.quad.curSec = startSec;
  st.quad.chunkStartSec = startSec;
  st.quad.chunkDurSec = Math.max(10, endSec - startSec);
  updateQuadClockUI();

  const startStr = `${st.quad.date}T${fmtHMS(startSec)}`;
  const endStr = `${st.quad.date}T${fmtHMS(endSec)}`;

  const activeSlots = [];
  for (const slot of st.quad.slots) {
    if (!slot) continue;
    resetQuadSlotVideo(slot);
    if (!slot.camId) {
      if (slot.statusEl) slot.statusEl.textContent = 'Trống';
      if (slot.msgEl) { slot.msgEl.textContent = 'Chưa chọn camera'; slot.msgEl.hidden = false; }
      continue;
    }
    if (slot.statusEl) slot.statusEl.textContent = 'Đang mở…';
    if (slot.msgEl) { slot.msgEl.textContent = `Đang mở ${fmtHMS(startSec)}…`; slot.msgEl.hidden = false; }
    activeSlots.push(slot);
  }

  if (!activeSlots.length) {
    stopQuadPlayback(false);
    showToast('Chưa chọn camera nào cho lưới 2×2.', 'err');
    return;
  }

  // Bounded progressive startup queue (concurrency = 2 matching HTTP/1.1 & NVR budget)
  const queue = activeSlots.slice();
  const startOneSlot = (slot) => new Promise(resolve => {
    if (myGen !== st.quad.gen || st.mode !== 'quad') return resolve();
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
      clearTimeout(slotTimeout);
      resolve();
    };
    const slotTimeout = setTimeout(done, 10000);

    const v = slot.videoEl;
    const url = buildApiUrl('api/playback', {
      id: slot.camId,
      channel: slot.channel,
      start: startStr,
      end: endStr,
    });

    const onReady = () => {
      if (myGen !== st.quad.gen) return done();
      slot.active = true;
      if (slot.msgEl) slot.msgEl.hidden = true;
      try { v.playbackRate = st.quad.speed; } catch (_) {}
      if (st.quad.playing) {
        if (st.quad.anchorWallMs > 0) {
          const elapsed = ((Date.now() - st.quad.anchorWallMs) / 1000) * st.quad.speed;
          const dur = Number.isFinite(v.duration) && v.duration > 0 ? v.duration - 0.2 : st.quad.chunkDurSec;
          const target = clamp(elapsed, 0, Math.max(0, dur));
          if (Math.abs((v.currentTime || 0) - target) > 0.35) {
            try { v.currentTime = target; } catch (_) {}
          }
        }
        v.play().catch(() => {});
      }
      if (slot.statusEl) slot.statusEl.textContent = 'Đồng bộ';
      done();
    };
    const onPlaying = () => {
      if (myGen !== st.quad.gen) return;
      slot.active = true;
      if (slot.msgEl) slot.msgEl.hidden = true;
      if (st.quad.playing && !st.quad.anchorWallMs) {
        st.quad.anchorWallMs = Date.now();
        ensureQuadMasterTimer();
      }
    };
    const onError = () => {
      if (myGen !== st.quad.gen) return done();
      slot.active = false;
      if (slot.statusEl) slot.statusEl.textContent = 'Không có bản ghi';
      if (slot.msgEl) {
        slot.msgEl.textContent = 'Không có dữ liệu khung giờ này';
        slot.msgEl.hidden = false;
      }
      done();
    };

    v.onloadeddata = onReady;
    v.onplaying = onPlaying;
    v.onerror = onError;
    v.src = url;
    v.load();
  });

  const concurrency = Math.min(2, queue.length);
  for (let w = 0; w < concurrency; w++) {
    (async () => {
      while (queue.length > 0 && myGen === st.quad.gen && st.mode === 'quad') {
        const s = queue.shift();
        await startOneSlot(s);
      }
    })();
  }
}

function startQuadPlayback() {
  const inChunk = st.quad.chunkDurSec > 0
    && st.quad.curSec >= st.quad.chunkStartSec
    && st.quad.curSec < st.quad.chunkStartSec + st.quad.chunkDurSec - 2;

  let resumed = 0;
  if (inChunk) {
    for (const s of st.quad.slots) {
      if (s?.active && s.videoEl && s.videoEl.readyState >= 2) {
        try { s.videoEl.playbackRate = st.quad.speed; } catch (_) {}
        s.videoEl.play().catch(() => {});
        resumed++;
      }
    }
  }
  if (resumed > 0) {
    st.quad.playing = true;
    setQuadPlayUI(true);
    const offset = Math.max(0, st.quad.curSec - st.quad.chunkStartSec);
    st.quad.anchorWallMs = Date.now() - (offset / Math.max(0.1, st.quad.speed)) * 1000;
    ensureQuadMasterTimer();
    return;
  }
  syncPlayQuadAt(st.quad.curSec);
}

function stopQuadPlayback(abort = false) {
  st.quad.playing = false;
  setQuadPlayUI(false);
  if (st.quad.timer) {
    clearInterval(st.quad.timer);
    st.quad.timer = null;
  }
  if (abort) {
    st.quad.gen++;
    st.quad.anchorWallMs = 0;
    st.quad.advancing = false;
    for (const s of st.quad.slots) resetQuadSlotVideo(s);
    return;
  }
  for (const s of st.quad.slots) {
    if (s?.videoEl) { try { s.videoEl.pause(); } catch (_) {} }
  }
}

function seekQuadDelta(deltaSec) {
  const target = clamp(st.quad.curSec + deltaSec, 0, 86399);
  st.quad.curSec = target;
  updateQuadClockUI();
  syncPlayQuadAt(target);
}

function stepQuadFrame(dir) {
  stopQuadPlayback(false);
  const step = DEFAULT_FRAME_SEC;
  for (const s of st.quad.slots) {
    if (s?.active && s.videoEl && s.videoEl.readyState >= 2) {
      const dur = Number.isFinite(s.videoEl.duration) ? s.videoEl.duration : Infinity;
      try { s.videoEl.currentTime = clamp((s.videoEl.currentTime || 0) + dir * step, 0, dur); } catch (_) {}
    }
  }
}

/* ---------- 4. 6-Part Forensic Evidence .zip & 2x2 Grid Export Modals ---------- */

function parseCutWindow() {
  const sVal = $('rv-cut-from')?.value || '';
  const eVal = $('rv-cut-to')?.value || '';
  if (sVal && eVal) {
    const sd = new Date(sVal), ed = new Date(eVal);
    if (!Number.isNaN(sd.getTime()) && !Number.isNaN(ed.getTime()) && ed > sd) {
      return { start: fmtParam(sd), end: fmtParam(ed), startDate: sd, endDate: ed };
    }
  }
  const end = new Date();
  const start = new Date(end.getTime() - 120e3);
  return { start: fmtParam(start), end: fmtParam(end), startDate: start, endDate: end };
}

function triggerBlobDownload(blob, filename) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 5000);
}

function filenameFromDisposition(header, fallback) {
  const m = /filename\*?=(?:UTF-8''|")?([^";\r\n]+)/i.exec(header || '');
  if (!m) return fallback;
  try { return decodeURIComponent(m[1].replace(/"/g, '').trim()); } catch (_) { return m[1].replace(/"/g, '').trim(); }
}

async function postForensicEndpoint(path, payload, fallbackName) {
  const res = await fetch(buildApiUrl(path), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json, application/zip, video/mp4' },
    body: JSON.stringify(payload),
  });
  if (res.status === 401) {
    try { sessionStorage.setItem(RETURN_HASH_KEY, location.hash || '#review'); } catch (_) {}
    location.href = resolveUrl('login');
    throw new Error('unauthorized');
  }
  const ct = (res.headers.get('Content-Type') || '').toLowerCase();
  if (!res.ok) {
    const txt = await res.text();
    let msg = txt || res.statusText || `HTTP ${res.status}`;
    try { const j = JSON.parse(txt); if (j?.error) msg = j.error; } catch (_) {}
    throw new Error(msg);
  }
  if (ct.includes('application/zip') || ct.includes('video/mp4') || ct.includes('application/octet-stream')) {
    const blob = await res.blob();
    const fname = filenameFromDisposition(res.headers.get('Content-Disposition'), fallbackName);
    triggerBlobDownload(blob, fname);
    return {
      downloaded: true,
      filename: fname,
      sha256: res.headers.get('X-Evidence-SHA256') || res.headers.get('X-SHA256') || '',
      watermarked: res.headers.get('X-Watermarked'),
      sizeBytes: blob.size,
    };
  }
  const data = await res.json();
  const dlUrl = data?.download_url || data?.downloadUrl;
  if (dlUrl) {
    window.location.href = buildApiUrl(dlUrl);
  }
  return data;
}

function buildForensicButtonsAndModals() {
  const actions = document.querySelector('#view-review .rv-export-actions');
  const view = $('view-review');
  if (!actions || !view || $('rv2-forensic-zip-btn')) return;

  const zipBtn = document.createElement('button');
  zipBtn.id = 'rv2-forensic-zip-btn';
  zipBtn.type = 'button';
  zipBtn.className = 'btn btn-ghost';
  zipBtn.dataset.testid = 'rv2-forensic-zip-btn';
  zipBtn.textContent = 'Xuất hồ sơ chứng cứ (.zip)';

  const gridBtn = document.createElement('button');
  gridBtn.id = 'rv2-forensic-grid-btn';
  gridBtn.type = 'button';
  gridBtn.className = 'btn btn-ghost';
  gridBtn.dataset.testid = 'rv2-forensic-grid-btn';
  gridBtn.textContent = 'Xuất ghép lưới 2×2 (.mp4)';

  actions.append(zipBtn, gridBtn);

  // Evidence ZIP dialog
  const zipDlg = document.createElement('dialog');
  zipDlg.id = 'rv2-zip-modal';
  zipDlg.className = 'sheet-dialog';
  zipDlg.dataset.size = 'wide';
  zipDlg.dataset.mobileSheet = 'true';
  zipDlg.innerHTML = `
    <div class="sheet-shell">
      <div class="sheet-handle"></div>
      <div class="sheet-header">
        <h3>Xuất gói hồ sơ chứng cứ 6 phần (.zip + SHA-256)</h3>
        <button type="button" class="btn-icon btn-ghost" id="rv2-zip-close" aria-label="Đóng">✕</button>
      </div>
      <form id="rv2-zip-form">
        <div class="sheet-body" style="display:flex;flex-direction:column;gap:12px;">
          <p class="muted" style="margin:0;font-size:0.82rem;">Gói gồm 6 thành phần: video gốc bit-exact, video đóng dấu watermark (khi trạm hỗ trợ chuyển mã), ảnh keyframe, nhật ký sự kiện JSON/CSV, báo cáo biên bản HTML và tệp kiểm chứng <code>SHA256SUMS.txt</code>.</p>
          <div class="form-grid">
            <div class="field field-sm" style="margin:0;">
              <label for="rv2-zip-cam">Camera &amp; Kênh</label>
              <input id="rv2-zip-cam" readonly>
            </div>
            <div class="field field-sm" style="margin:0;">
              <label for="rv2-zip-range">Khoảng thời gian cắt</label>
              <input id="rv2-zip-range" readonly>
            </div>
            <div class="field field-sm" style="margin:0;">
              <label for="rv2-zip-title">Tiêu đề / Mã hồ sơ *</label>
              <input id="rv2-zip-title" required placeholder="VD: HS-2026-001 Sự cố cổng chính">
            </div>
            <div class="field field-sm" style="margin:0;">
              <label for="rv2-zip-note">Ghi chú biên bản</label>
              <input id="rv2-zip-note" placeholder="Người xuất, mô tả ngắn…">
            </div>
          </div>
          <label class="checkbox-row">
            <input type="checkbox" id="rv2-zip-wm" checked>
            Yêu cầu đóng dấu Watermark (giờ + tên camera + mã hồ sơ). <i>Trên thiết bị ARM tiết kiệm tài nguyên, gói vẫn xuất nguyên bản kèm tệp ghi rõ trạng thái không chuyển mã.</i>
          </label>
          <div>
            <div class="w4-card-head" style="margin-bottom:6px;">
              <span style="font-size:0.82rem;font-weight:600;">Vùng che riêng tư Privacy Mask (tọa độ chuẩn hóa 0..1: x, y, w, h)</span>
              <button type="button" class="btn btn-sm btn-ghost" id="rv2-mask-add">+ Thêm vùng che</button>
            </div>
            <div class="rv2-mask-list" id="rv2-mask-list"></div>
          </div>
          <div class="rv2-forensic-result" id="rv2-zip-result" hidden></div>
        </div>
        <div class="sheet-footer">
          <button type="button" class="btn btn-ghost" id="rv2-zip-cancel">Đóng</button>
          <button type="submit" class="btn btn-primary" id="rv2-zip-submit">Tạo &amp; tải gói .zip</button>
        </div>
      </form>
    </div>
  `;

  // 2x2 Grid Export dialog
  const gridDlg = document.createElement('dialog');
  gridDlg.id = 'rv2-grid-modal';
  gridDlg.className = 'sheet-dialog';
  gridDlg.dataset.size = 'wide';
  gridDlg.dataset.mobileSheet = 'true';
  gridDlg.innerHTML = `
    <div class="sheet-shell">
      <div class="sheet-handle"></div>
      <div class="sheet-header">
        <h3>Xuất video ghép lưới 4 kênh 2×2 (.mp4 1280×720)</h3>
        <button type="button" class="btn-icon btn-ghost" id="rv2-grid-close" aria-label="Đóng">✕</button>
      </div>
      <form id="rv2-grid-form">
        <div class="sheet-body" style="display:flex;flex-direction:column;gap:12px;">
          <p class="muted" style="margin:0;font-size:0.82rem;">Ghép tối đa 4 kênh camera đồng thời thành một tệp MP4 2×2 kèm mã kiểm chứng SHA-256 (khả dụng trên trạm có cấu hình cho phép chuyển mã).</p>
          <div class="form-grid">
            ${[0, 1, 2, 3].map(i => `
              <div class="field field-sm" style="margin:0;">
                <label for="rv2-g-cam-${i}">Ô camera #${i + 1}</label>
                <select id="rv2-g-cam-${i}"></select>
              </div>
            `).join('')}
            <div class="field field-sm" style="margin:0;">
              <label for="rv2-g-start">Bắt đầu</label>
              <input id="rv2-g-start" type="datetime-local" step="1" required>
            </div>
            <div class="field field-sm" style="margin:0;">
              <label for="rv2-g-end">Kết thúc</label>
              <input id="rv2-g-end" type="datetime-local" step="1" required>
            </div>
          </div>
          <div class="field field-sm" style="margin:0;">
            <label for="rv2-g-title">Tiêu đề video</label>
            <input id="rv2-g-title" placeholder="VD: Đối chiếu 4 góc cổng ra vào">
          </div>
          <div class="rv2-forensic-result" id="rv2-grid-result" hidden></div>
        </div>
        <div class="sheet-footer">
          <button type="button" class="btn btn-ghost" id="rv2-grid-cancel">Đóng</button>
          <button type="submit" class="btn btn-primary" id="rv2-grid-submit">Xuất MP4 2×2</button>
        </div>
      </form>
    </div>
  `;

  view.append(zipDlg, gridDlg);

  // Wire Evidence ZIP modal
  zipBtn.addEventListener('click', () => {
    if (!isAdmin()) return showToast('Chỉ tài khoản Admin mới được xuất hồ sơ chứng cứ.', 'err');
    const cam = parseSelectedCam();
    if (!cam) return showToast('Chưa chọn camera.', 'err');
    const win = parseCutWindow();
    $('rv2-zip-cam').value = `${cam.name} (Kênh ${cam.channel + 1})`;
    $('rv2-zip-range').value = `${win.start} → ${win.end}`;
    $('rv2-zip-title').value = `HS_${fmtDate(new Date()).replace(/-/g, '')}_${cam.name.replace(/\s+/g, '_').slice(0, 24)}`;
    $('rv2-zip-result').hidden = true;
    renderPrivacyMaskRows();
    openSheetModal(zipDlg, { size: 'wide' });
  });
  $('rv2-zip-close')?.addEventListener('click', () => closeSheetModal(zipDlg));
  $('rv2-zip-cancel')?.addEventListener('click', () => closeSheetModal(zipDlg));
  $('rv2-mask-add')?.addEventListener('click', () => {
    st.privacyMasks.push({ x: 0.05, y: 0.05, w: 0.25, h: 0.2 });
    renderPrivacyMaskRows();
  });
  $('rv2-zip-form')?.addEventListener('submit', onSubmitEvidenceZip);

  // Wire 2x2 Grid modal
  gridBtn.addEventListener('click', () => {
    if (!isAdmin()) return showToast('Chỉ tài khoản Admin mới được xuất ghép lưới 2×2.', 'err');
    const cams = getAllReviewCams();
    if (!cams.length) return showToast('Không có camera khả dụng.', 'err');
    const opts = '<option value="">— Bỏ trống —</option>' + cams.map(c =>
      `<option value="${escapeHtml(c.id)}@@${Number(c.reviewChannel || 0)}">${escapeHtml(c.reviewLabel || c.name || c.host || c.id)}</option>`
    ).join('');
    for (let i = 0; i < 4; i++) {
      const sel = $(`rv2-g-cam-${i}`);
      if (!sel) continue;
      sel.innerHTML = opts;
      const qSlot = st.quad.slots[i];
      if (qSlot?.camId) sel.value = `${qSlot.camId}@@${qSlot.channel}`;
      else if (cams[i]) sel.value = `${cams[i].id}@@${Number(cams[i].reviewChannel || 0)}`;
    }
    const win = parseCutWindow();
    $('rv2-g-start').value = win.start;
    $('rv2-g-end').value = win.end;
    $('rv2-grid-result').hidden = true;
    openSheetModal(gridDlg, { size: 'wide' });
  });
  $('rv2-grid-close')?.addEventListener('click', () => closeSheetModal(gridDlg));
  $('rv2-grid-cancel')?.addEventListener('click', () => closeSheetModal(gridDlg));
  $('rv2-grid-form')?.addEventListener('submit', onSubmitGrid2x2);
}

function renderPrivacyMaskRows() {
  const box = $('rv2-mask-list');
  if (!box) return;
  if (!st.privacyMasks.length) {
    box.innerHTML = '<span class="muted" style="font-size:0.78rem;">Chưa thêm vùng che riêng tư.</span>';
    return;
  }
  box.innerHTML = st.privacyMasks.map((m, i) => `
    <div class="rv2-mask-row" data-mask-idx="${i}">
      <input type="number" step="0.01" min="0" max="1" value="${m.x}" data-mf="x" aria-label="X">
      <input type="number" step="0.01" min="0" max="1" value="${m.y}" data-mf="y" aria-label="Y">
      <input type="number" step="0.01" min="0.01" max="1" value="${m.w}" data-mf="w" aria-label="W">
      <input type="number" step="0.01" min="0.01" max="1" value="${m.h}" data-mf="h" aria-label="H">
      <button type="button" class="btn btn-sm btn-danger" data-mask-del="${i}">✕</button>
    </div>
  `).join('');
  box.querySelectorAll('[data-mf]').forEach(inp => {
    inp.addEventListener('change', () => {
      const idx = Number(inp.closest('[data-mask-idx]').dataset.maskIdx);
      const field = inp.dataset.mf;
      if (st.privacyMasks[idx]) st.privacyMasks[idx][field] = clamp(Number(inp.value) || 0, 0, 1);
    });
  });
  box.querySelectorAll('[data-mask-del]').forEach(btn => {
    btn.addEventListener('click', () => {
      st.privacyMasks.splice(Number(btn.dataset.maskDel), 1);
      renderPrivacyMaskRows();
    });
  });
}

async function onSubmitEvidenceZip(ev) {
  ev.preventDefault();
  const cam = parseSelectedCam();
  if (!cam) return showToast('Chưa chọn camera.', 'err');
  const win = parseCutWindow();
  const title = ($('rv2-zip-title')?.value || '').trim();
  const note = ($('rv2-zip-note')?.value || '').trim();
  const watermark = !!$('rv2-zip-wm')?.checked;
  const submitBtn = $('rv2-zip-submit');
  const resBox = $('rv2-zip-result');

  setBusy(submitBtn, true, 'Đang đóng gói…');
  try {
    const out = await postForensicEndpoint('api/forensic/evidence-zip', {
      id: cam.id,
      device_id: cam.id,
      channel: cam.channel,
      start: win.start,
      end: win.end,
      title,
      case_id: title,
      note,
      watermark,
      privacy_masks: st.privacyMasks.map(m => ({ x: m.x, y: m.y, w: m.w, h: m.h })),
    }, `evidence_${cam.id.replace(/[^a-zA-Z0-9_-]/g, '_')}.zip`);

    if (resBox) {
      resBox.hidden = false;
      const lines = [];
      lines.push(`<b>Trạng thái:</b> ${out.downloaded ? 'Đã tải gói hồ sơ chứng cứ (.zip)' : 'Đã tạo hồ sơ chứng cứ'}`);
      if (out.filename) lines.push(`<b>Tệp:</b> ${escapeHtml(out.filename)}`);
      if (out.sha256) lines.push(`<b>SHA-256:</b> <code>${escapeHtml(out.sha256)}</code>`);
      if (out.watermarked === false || out.watermarked === 'false') {
        lines.push('<b>Chế độ:</b> Nguyên bản (ARM Edge 0% chuyển mã — không giả mạo watermark)');
      } else if (out.watermarked === true || out.watermarked === 'true') {
        lines.push('<b>Chế độ:</b> Kèm bản đóng dấu Watermark (drawtext)');
      }
      if (out.warning) lines.push(`<b>Lưu ý:</b> ${escapeHtml(out.warning)}`);
      resBox.innerHTML = lines.map(l => `<div>${l}</div>`).join('');
    }
    showToast('Đã xuất gói hồ sơ chứng cứ 6 phần (.zip).', 'ok');
  } catch (e) {
    if (resBox) {
      resBox.hidden = false;
      resBox.innerHTML = `<span class="msg err">Lỗi xuất hồ sơ: ${escapeHtml(e.message)}</span>`;
    }
    showToast('Lỗi xuất hồ sơ: ' + e.message, 'err');
  } finally {
    setBusy(submitBtn, false);
  }
}

async function onSubmitGrid2x2(ev) {
  ev.preventDefault();
  const sources = [];
  for (let i = 0; i < 4; i++) {
    const val = $(`rv2-g-cam-${i}`)?.value || '';
    if (!val) continue;
    const [cid, ch] = val.split('@@');
    const lbl = $(`rv2-g-cam-${i}`)?.selectedOptions?.[0]?.textContent || cid;
    sources.push({ id: cid, device_id: cid, channel: Number(ch) || 0, label: lbl });
  }
  if (!sources.length) return showToast('Vui lòng chọn ít nhất 1 camera.', 'err');

  const rawStart = $('rv2-g-start')?.value || '';
  const rawEnd = $('rv2-g-end')?.value || '';
  const start = rawStart.length === 16 ? rawStart + ':00' : rawStart;
  const end = rawEnd.length === 16 ? rawEnd + ':00' : rawEnd;
  const title = ($('rv2-g-title')?.value || '').trim();
  const submitBtn = $('rv2-grid-submit');
  const resBox = $('rv2-grid-result');

  setBusy(submitBtn, true, 'Đang ghép 2×2…');
  try {
    const out = await postForensicEndpoint('api/forensic/grid-2x2', {
      sources,
      cameras: sources,
      start,
      end,
      title,
    }, `grid_2x2_${Date.now()}.mp4`);

    if (resBox) {
      resBox.hidden = false;
      const lines = [`<b>Trạng thái:</b> ${out.downloaded ? 'Đã tải video ghép lưới 2×2 (.mp4)' : 'Đã xử lý xong'}`];
      if (out.filename) lines.push(`<b>Tệp:</b> ${escapeHtml(out.filename)}`);
      if (out.sha256) lines.push(`<b>SHA-256:</b> <code>${escapeHtml(out.sha256)}</code>`);
      if (out.warning) lines.push(`<b>Lưu ý:</b> ${escapeHtml(out.warning)}`);
      resBox.innerHTML = lines.map(l => `<div>${l}</div>`).join('');
    }
    showToast('Đã xuất video ghép lưới 2×2 (.mp4).', 'ok');
  } catch (e) {
    if (resBox) {
      resBox.hidden = false;
      resBox.innerHTML = `<span class="msg err">Không thể ghép 2×2: ${escapeHtml(e.message)}</span>`;
    }
    showToast('Lỗi ghép 2×2: ' + e.message, 'err');
  } finally {
    setBusy(submitBtn, false);
  }
}

/* ---------- Lifecycle & Non-Invasive Hook Wiring ---------- */

function onRouteOrVisibilityChange() {
  const hash = (location.hash || '').replace(/^#/, '').split('/')[0];
  if (hash !== 'review') {
    stopQuadPlayback(true);
    if (st.smartTimer) { clearInterval(st.smartTimer); st.smartTimer = null; }
  } else {
    populateQuadSelectors();
    refresh7DayAvailability(false);
    if (st.smartFF && !st.smartTimer) {
      st.smartTimer = setInterval(updateSmartFastForward, 250);
    }
  }
}

export function initReviewV2() {
  const view = $('view-review');
  if (!view || view.dataset.rv2Mounted === '1' || st.mounted) return;
  view.dataset.rv2Mounted = '1';
  st.mounted = true;

  build7DayStrip();
  wireSingleControlsUpgrade();
  buildModeBarAndQuadPanel();
  buildForensicButtonsAndModals();

  // React whenever review.js populates or switches #rv-cam / #rv-channel / #rv-date
  const camSel = $('rv-cam');
  const chIn = $('rv-channel');
  const dateIn = $('rv-date');

  const onCamUpdated = () => {
    st.smartLoadedKey = '';
    populateQuadSelectors();
    refresh7DayAvailability(false);
  };
  camSel?.addEventListener('change', onCamUpdated);
  chIn?.addEventListener('change', onCamUpdated);
  dateIn?.addEventListener('change', () => {
    if (dateIn.value) {
      st.selectedDay = dateIn.value;
      render7DayStrip();
    }
  });

  if (camSel && window.MutationObserver) {
    const mo = new MutationObserver(() => {
      populateQuadSelectors();
      if (view.classList.contains('active')) refresh7DayAvailability(false);
    });
    mo.observe(camSel, { childList: true });
  }

  window.addEventListener('hashchange', onRouteOrVisibilityChange);
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) {
      if (st.mode === 'quad' && st.quad.playing) {
        st.quad.hideTimer = setTimeout(() => stopQuadPlayback(true), 15000);
      }
    } else if (st.quad.hideTimer) {
      clearTimeout(st.quad.hideTimer);
      st.quad.hideTimer = null;
    }
  });

  if (view.classList.contains('active') || (location.hash || '').startsWith('#review')) {
    onRouteOrVisibilityChange();
  }
}

window.__kspReviewV2 = {
  init: initReviewV2,
  setMode: setReviewMode,
  stepFrame: stepSingleVideoFrame,
  stopQuad: () => stopQuadPlayback(true),
};

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', initReviewV2, { once: true });
} else {
  initReviewV2();
}
