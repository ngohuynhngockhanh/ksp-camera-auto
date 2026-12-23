/**
 * Phase 2b Camera Detail workspace (#cameras/cam/<encodedId>/<tab>).
 * Owns the routed tab strip, the channel picker, the snapshot preview and the
 * ONE live MJPEG preview that keeps running across tab switches (the point of
 * the layout: watch the picture while changing it). Each tab lives in
 * ./detail/*.js and reads the shared `ctx` for the open camera/channel.
 */
import { api } from '../core/api.js';
import { store } from '../core/store.js';
import { escapeHtml } from '../core/dom.js';
import { showToast } from '../components/toast.js';
import { createLivePreview, supportsLive } from '../components/live-preview.js';
import { VENDOR_IDS, isKnownVendor, normVendor } from '../core/vendors.js';
import * as osd from './detail/osd.js';
import * as picture from './detail/picture.js';
import * as media from './detail/media.js';
import * as audio from './detail/audio.js';
import * as network from './detail/network.js';
import * as ptz from './detail/ptz.js';
import * as ai from './detail/ai.js';
import * as maint from './detail/maint.js';

export const DETAIL_TABS = ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint'];
const PER_CHANNEL_TABS = ['picture', 'video', 'audio', 'ptz', 'ai'];
const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);

/** Shared detail state. `tile` is replaced (never mutated) on camera/channel change. */
export const ctx = {
  tile: null, // { camId, camName, channel, stream }
  activeTab: 'osd',
  cam() {
    const t = ctx.tile;
    return t ? (bridge().getCameras?.() || []).find(c => c.id === t.camId) || null : null;
  },
  refreshPreview: () => loadPreview(true),
};

// Lazy tab loaders; a tab loads once per camera (per channel for PER_CHANNEL_TABS).
const LOADERS = {
  picture: t => picture.load(t),
  video: t => media.loadVideo(t),
  audio: t => audio.load(t),
  network: () => network.load(ctx.cam()),
  ptz: t => ptz.load?.(t),
  ai: t => ai.load(t),
  maint: () => maint.load(ctx.cam()),
};
const loaded = new Set();
let pendingChannel = null;
let previewURL = null;
let live = null;
let openSeq = 0;

function defaultChannelForCam(cam) {
  return cam && !cam.nvrId && Number(cam.nvrChannel) > 1
    ? Math.max(0, Number(cam.nvrChannel) - 1)
    : 0;
}

export function setPendingDetailChannel(ch) { pendingChannel = ch; }

export function startDetailLive() {
  if (live && !live.running()) live.start();
}

function switchTab(tab) {
  if (!DETAIL_TABS.includes(tab)) tab = 'osd';
  ctx.activeTab = tab;
  document.querySelectorAll('#ce-tabs .tab-btn').forEach(b => {
    const on = b.dataset.ceTab === tab;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
  });
  DETAIL_TABS.forEach(t => { const p = $('ce-panel-' + t); if (p) p.hidden = t !== tab; });
  if (tab !== 'ptz') ptz.stop();
  if (!ctx.tile || !LOADERS[tab] || loaded.has(tab)) return;
  loaded.add(tab);
  LOADERS[tab](ctx.tile);
}

function revokePreview() {
  if (previewURL) URL.revokeObjectURL(previewURL);
  previewURL = null;
}

async function loadPreview(cacheBust) {
  const tile = ctx.tile;
  const wrap = $('ce-preview-img-wrap');
  if (!tile || !wrap) return;
  wrap.innerHTML = '<span class="spinner"></span>';
  try {
    const blob = await api.getBlob('api/snapshot', {
      id: tile.camId, channel: tile.channel, stream: tile.stream,
      timeoutSeconds: store.timeoutSec(), _r: cacheBust ? Date.now() : undefined,
    });
    if (ctx.tile !== tile) return;
    revokePreview();
    previewURL = URL.createObjectURL(blob);
    wrap.innerHTML = `<img src="${previewURL}" alt="${escapeHtml(tile.camName)} K${tile.channel + 1}">`;
  } catch (e) {
    if (ctx.tile === tile) wrap.innerHTML = `<div class="gallery-tile-err-msg">${escapeHtml(e.message)}</div>`;
  }
}

function exitPseudoFullscreen() {
  document.querySelectorAll('.detail-preview .is-pseudo-fullscreen').forEach(el => {
    el.classList.remove('is-pseudo-fullscreen');
  });
  $('cd-preview')?.classList.remove('has-pseudo-fullscreen');
}

// Fullscreen targets the active live element (<video>, <canvas>, or <img>) while streaming,
// else the static snapshot wrap. Supports native Fullscreen API, iOS Safari webkitEnterFullscreen,
// and CSS pseudo-fullscreen fallback.
function toggleFullscreen() {
  const pseudo = document.querySelector('.detail-preview .is-pseudo-fullscreen');
  if (pseudo) { exitPseudoFullscreen(); return; }
  if (document.fullscreenElement || document.webkitFullscreenElement) {
    if (typeof document.exitFullscreen === 'function') {
      document.exitFullscreen().catch(() => {});
    } else if (typeof document.webkitExitFullscreen === 'function') {
      document.webkitExitFullscreen();
    }
    return;
  }
  const active = live && live.running() ? live.activeElement?.() : null;
  const target = active || $('ce-preview-img-wrap');
  if (!target) return;
  const pseudoOn = () => {
    target.classList.add('is-pseudo-fullscreen');
    $('cd-preview')?.classList.add('has-pseudo-fullscreen');
  };
  if (typeof target.requestFullscreen === 'function') {
    try { Promise.resolve(target.requestFullscreen()).catch(pseudoOn); } catch (_) { pseudoOn(); }
  } else if (typeof target.webkitRequestFullscreen === 'function') {
    try { target.webkitRequestFullscreen(); } catch (_) { pseudoOn(); }
  } else if (typeof target.webkitEnterFullscreen === 'function') {
    try { target.webkitEnterFullscreen(); } catch (_) { pseudoOn(); }
  } else {
    pseudoOn();
  }
}

// applyCapabilities disables tabs the vendor can't serve — and says why.
function applyCapabilities(cam) {
  const v = normVendor(cam.vendor);
  const isDahua = v === 'dahua';
  const isRaysharp = v === 'raysharp';
  const isFull = isDahua || isRaysharp;
  const isHik = v === 'hikvision';
  const isSeetong = v === 'seetong';
  const isTVT = v === 'tvt';
  const isXiongmai = v === 'xiongmai';
  const isTiandy = v === 'tiandy';
  const isUniview = v === 'uniview';
  const isTPLink = v === 'tplink';
  const isONVIF = v === 'onvif';
  const known = isKnownVendor(v);
  const supportsPicture = known;
  const supportsPTZ = known;
  const supportsAudio = known;
  const supportsAI = known;
  const supportsMaint = known;
  const vendorListLabel = 'Dahua/KBVision/Imou, Hikvision/EZVIZ, Tiandy, Raysharp, TVT/Secuvision, Xiongmai/XMEye, Seetong/Topsee, Uniview/Uniarch, TP-Link VIGI/Tapo và ONVIF đa hãng';
  const picAudioOnly = `Chỉ ${vendorListLabel} hỗ trợ — camera này là ${cam.vendor}.`;
  const ptzMaintOnly = `Chỉ ${vendorListLabel} hỗ trợ — camera này là ${cam.vendor}.`;
  const aiOnly = `Chỉ ${vendorListLabel} hỗ trợ — camera này là ${cam.vendor}.`;
  const caps = {
    picture: [supportsPicture, picAudioOnly],
    ptz: [supportsPTZ, ptzMaintOnly],
    audio: [supportsAudio, picAudioOnly],
    ai: [supportsAI, aiOnly],
    maint: [supportsMaint, ptzMaintOnly],
    video: [VENDOR_IDS.includes(v), `Chưa hỗ trợ đọc/ghi cấu hình mã hoá cho ${cam.vendor}.`],
    network: [VENDOR_IDS.includes(v), `Chưa hỗ trợ đọc/ghi cấu hình mạng cho ${cam.vendor}.`],
  };
  Object.entries(caps).forEach(([tab, [ok, why]]) => {
    const btn = $('ce-tab-btn-' + tab);
    if (!btn) return;
    btn.disabled = !ok;
    btn.title = ok ? '' : why;
    btn.classList.toggle('tab-unavailable', !ok);
  });
  const aiBtn = $('ce-tab-btn-ai');
  if (aiBtn) {
    if (isHik) aiBtn.textContent = '🔔 Chuyển động & Cảnh báo';
    else if (isDahua || isTVT || isXiongmai || isTiandy || isUniview || isTPLink) aiBtn.textContent = '🔔 Chuyển động & SMD';
    else if (isSeetong) aiBtn.textContent = '🔔 Chuyển động';
    else if (isONVIF) aiBtn.textContent = '🔔 Sự kiện & ONVIF';
    else aiBtn.textContent = '🧠 AI & Sự kiện';
  }
  const start = $('cd-live-start');
  const liveOk = supportsLive(cam.vendor);
  start.disabled = !liveOk;
  start.title = liveOk ? '' : `Hãng ${cam.vendor} chỉ hỗ trợ ảnh chụp (Snapshot), chưa hỗ trợ xem trực tiếp.`;
}

// populateChannels fills the channel picker from the device (an NVR lists its
// channels; a plain camera has one) and honours a pending channel request or
// a virtual per-channel NVR entry's own nvrChannel.
async function populateChannels(cam, initialCh) {
  const select = $('detail-channel');
  const fallbackCh = Math.max(0, Number(initialCh) || 0);
  select.innerHTML = `<option value="${fallbackCh}">Kênh ${fallbackCh + 1}</option>`;
  select.disabled = true;
  if (cam.vendor === 'seetong') {
    pendingChannel = null;
    return;
  }
  let chans = [];
  try {
    const res = await api.get('api/nvr/channels', { id: cam.id, timeoutSeconds: store.timeoutSec() });
    chans = (res && Array.isArray(res.channels)) ? res.channels : [];
  } catch (_) { /* try live NVR fallback below if applicable */ }
  if (!chans.length && cam.isNvr && ['tvt', 'xiongmai', 'tiandy', 'raysharp', 'uniview', 'tplink', 'onvif'].includes(normVendor(cam.vendor))) {
    try {
      const liveRes = await api.get('api/nvr/channels/live', { id: cam.id, timeoutSeconds: store.timeoutSec() });
      chans = (liveRes && Array.isArray(liveRes.channels)) ? liveRes.channels : [];
    } catch (_) { /* single-channel fallback still works */ }
  }
  if (chans.length > 1 || (chans.length === 1 && cam.isNvr)) {
    const zeroBased = chans.some(ch => typeof ch.channel === 'number' && ch.channel === 0);
    select.innerHTML = chans.map((ch, i) => {
      const rawIdx = typeof ch.channel === 'number' ? ch.channel : i;
      const idx = zeroBased ? rawIdx : Math.max(0, rawIdx - 1);
      const label = ch.name ? `Kênh ${idx + 1} — ${escapeHtml(ch.name)}` : `Kênh ${idx + 1}`;
      return `<option value="${idx}">${label}</option>`;
    }).join('');
    select.disabled = false;
    if (!(Number(cam.nvrChannel) > 0)) cam.isNvr = true;
  } else if (chans.length === 1 && chans[0] && chans[0].name) {
    select.innerHTML = `<option value="${fallbackCh}">Kênh ${fallbackCh + 1} — ${escapeHtml(chans[0].name)}</option>`;
    select.disabled = true;
  }
  const wanted = String(fallbackCh);
  if (Array.from(select.options).some(o => o.value === wanted) && ctx.tile && ctx.tile.camId === cam.id) {
    select.value = wanted;
    if (ctx.tile.channel !== fallbackCh) {
      ctx.tile = { ...ctx.tile, channel: fallbackCh };
      PER_CHANNEL_TABS.forEach(t => loaded.delete(t));
    }
  }
}

function resetTabs() {
  loaded.clear();
  osd.reset();
  picture.reset();
  media.reset();
  audio.reset();
  network.reset();
  ptz.reset?.();
  ai.reset();
  maint.reset();
}

export async function openCameraDetail(sel) {
  const cams = bridge().getCameras?.() || [];
  const cam = cams.find(x => x.id === sel.id);
  if (!cam) {
    // Inventory may still be loading; loadCameras() re-runs the route when done.
    if (cams.length) {
      showToast('Không tìm thấy camera trong kho.', 'err');
      location.hash = '#cameras/list';
    }
    return;
  }
  const seq = ++openSeq;
  if (!ctx.tile || ctx.tile.camId !== cam.id) {
    live?.stop();
    revokePreview();
    resetTabs();
    const initialCh = pendingChannel !== null ? Math.max(0, Number(pendingChannel) || 0) : defaultChannelForCam(cam);
    pendingChannel = null;
    ctx.tile = { camId: cam.id, camName: cam.name || cam.host, channel: initialCh, stream: 0 };
    $('detail-name').textContent = cam.name || cam.host;
    const chSuffix = !cam.nvrId && Number(cam.nvrChannel) > 0
      ? ` · Kênh ${cam.nvrChannel}`
      : (cam.isNvr ? ' · đầu ghi' : '');
    $('detail-meta').textContent = `${cam.host}:${cam.port} · ${cam.vendor}${chSuffix}`;
    applyCapabilities(cam);
    await populateChannels(cam, initialCh);
    if (seq !== openSeq || !ctx.tile || ctx.tile.camId !== cam.id) return;
    loadPreview(false);
    osd.load(ctx.tile);
  }
  switchTab(sel.tab);
}

export function closeCameraDetail() {
  openSeq++;
  maint.close();
  ai.close();
  ptz.stop();
  if (!ctx.tile) return;
  live?.stop();
  revokePreview();
  ctx.tile = null;
  loaded.clear();
  audio.reset();
  ptz.reset?.();
  network.reset();
  exitPseudoFullscreen();
}

function onChannelChange(ev) {
  if (!ctx.tile) return;
  ctx.tile = { ...ctx.tile, channel: parseInt(ev.target.value, 10) || 0 };
  PER_CHANNEL_TABS.forEach(t => loaded.delete(t));
  picture.reset();
  media.reset();
  audio.reset();
  ptz.reset?.();
  ai.reset();
  const wasLive = live.running();
  live.stop();
  loadPreview(true);
  osd.load(ctx.tile);
  switchTab(ctx.activeTab);
  if (wasLive) live.start();
}

function setPreviewCollapsed(collapsed) {
  const aside = $('cd-preview');
  const btn = $('cd-preview-toggle');
  aside.classList.toggle('is-collapsed', collapsed);
  btn.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
  btn.textContent = collapsed ? 'Hiện ảnh ▾' : 'Thu gọn ảnh ▴';
}

export function initCameraDetail() {
  live = createLivePreview({
    img: $('cd-live'),
    video: $('cd-live-video'),
    canvas: $('cd-live-canvas'),
    start: $('cd-live-start'),
    extend: $('cd-live-extend'),
    stop: $('cd-live-stop'),
    status: $('cd-live-status'),
    toolbar: $('cd-live-toolbar'),
    quality: $('cd-live-quality'),
    mute: $('cd-live-mute'),
    fast: $('cd-live-fast'),
    telemetry: $('cd-live-telemetry'),
  }, () => (ctx.tile ? { id: ctx.tile.camId, channel: ctx.tile.channel, vendor: ctx.cam()?.vendor } : null));

  $('cd-live-fullscreen')?.addEventListener('click', toggleFullscreen);
  $('cd-preview-media')?.addEventListener('click', ev => {
    if (ev.target.closest('.is-pseudo-fullscreen')) exitPseudoFullscreen();
  });
  document.addEventListener('keydown', ev => {
    if (ev.key === 'Escape' && document.querySelector('.detail-preview .is-pseudo-fullscreen')) {
      exitPseudoFullscreen();
    }
  });
  $('cd-preview-toggle')?.addEventListener('click', () => setPreviewCollapsed(!$('cd-preview').classList.contains('is-collapsed')));
  $('ce-preview-reload')?.addEventListener('click', () => loadPreview(true));
  $('detail-channel')?.addEventListener('change', onChannelChange);
  // Tab clicks drive the hash so the page is linkable and Back steps through tabs.
  $('ce-tabs')?.addEventListener('click', ev => {
    const btn = ev.target.closest('.tab-btn');
    if (!btn || btn.disabled || !ctx.tile) return;
    bridge().gotoDetail?.(ctx.tile.camId, btn.dataset.ceTab);
  });

  osd.init(ctx);
  picture.init(ctx);
  media.init(ctx);
  audio.init(ctx);
  network.init(ctx);
  ptz.init(ctx);
  ai.init(ctx);
  maint.init(ctx);
}

export { rebootDevice } from './detail/maint.js';
