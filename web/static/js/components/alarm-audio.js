/**
 * LocalAlarm Active Deterrence & Spot Monitor Alert Controller.
 *
 * Capabilities:
 * - Pure Web Audio API dual-tone siren (critical) & chime (warning), respecting
 *   browser audio-unlock gesture policies and mute/quiet controls.
 * - Vietnamese speechSynthesis (`vi-VN`) alert announcements with anti-flood
 *   cooldown and critical-alert preemption.
 * - Cookie-authenticated SSE `/api/events/stream` hook with 401/403 auth-lock
 *   circuit breaker (zero reconnect storms on expired sessions).
 * - Cross-window `BroadcastChannel('kspcam-spot')` sync + Spot Monitor alert
 *   popup banner (solid surface, zero blur compositing for GPU smoothness).
 */
import { buildApiUrl, resolveUrl } from '../core/url.js';
import { escapeHtml, formatDateTime } from '../core/dom.js';

export const SPOT_CHANNEL_NAME = 'kspcam-spot';
const PREFS_KEY = 'kspcam_alarm_audio_prefs';
const POPUP_STYLE_ID = 'kspcam-alarm-popup-style';
const POPUP_HOST_ID = 'kspcam-spot-alert-stack';
const MAX_POPUPS = 3;
const SEEN_ID_CAP = 300;

export const EVENT_META = {
  fire:             { label: 'Phát hiện cháy',         speech: 'phát hiện cháy',          severity: 'critical', icon: '🔥' },
  smoke:            { label: 'Phát hiện khói',         speech: 'phát hiện khói',          severity: 'critical', icon: '💨' },
  fall:             { label: 'Phát hiện té ngã',       speech: 'phát hiện người té ngã',  severity: 'critical', icon: '🆘' },
  intrusion:        { label: 'Xâm nhập vùng cấm',      speech: 'xâm nhập vùng cấm',       severity: 'critical', icon: '🚨' },
  line_cross:       { label: 'Vượt hàng rào',          speech: 'vượt hàng rào bảo vệ',    severity: 'critical', icon: '⚡' },
  tamper:           { label: 'Che phá ống kính',       speech: 'che phá ống kính',        severity: 'critical', icon: '🛡️' },
  io_alarm:         { label: 'Báo động I/O',           speech: 'kích hoạt báo động I O',  severity: 'critical', icon: '🚨' },
  illegal_access:   { label: 'Truy cập trái phép',     speech: 'truy cập trái phép',      severity: 'critical', icon: '🔒' },
  videoloss:        { label: 'Mất tín hiệu hình',      speech: 'mất tín hiệu hình ảnh',   severity: 'critical', icon: '📵' },
  camera_offline:   { label: 'Camera ngoại tuyến',     speech: 'camera ngoại tuyến',      severity: 'critical', icon: '🔴' },
  disk_error:       { label: 'Lỗi ổ cứng lưu trữ',     speech: 'lỗi ổ cứng lưu trữ',      severity: 'critical', icon: '⚠️' },
  lpr_barrier:      { label: 'Biển số cổng barrier',   speech: 'biển số xe tại cổng',     severity: 'warning',  icon: '🚧' },
  lpr:              { label: 'Nhận diện biển số',      speech: 'nhận diện biển số xe',    severity: 'warning',  icon: '🚘' },
  human:            { label: 'Phát hiện người',        speech: 'phát hiện người',         severity: 'warning',  icon: '🚶' },
  vehicle:          { label: 'Phát hiện phương tiện',  speech: 'phát hiện phương tiện',   severity: 'warning',  icon: '🚗' },
  face:             { label: 'Nhận diện khuôn mặt',    speech: 'nhận diện khuôn mặt',     severity: 'warning',  icon: '👤' },
  region_enter:     { label: 'Đi vào khu vực',         speech: 'có đối tượng vào khu vực', severity: 'warning', icon: '↘' },
  region_exit:      { label: 'Rời khỏi khu vực',       speech: 'đối tượng rời khu vực',   severity: 'info',     icon: '↗' },
  audio:            { label: 'Âm thanh bất thường',    speech: 'âm thanh bất thường',     severity: 'warning',  icon: '🔊' },
  disk_full:        { label: 'Đầy ổ lưu trữ',          speech: 'ổ lưu trữ sắp đầy',       severity: 'warning',  icon: '💾' },
  net_error:        { label: 'Lỗi kết nối mạng',       speech: 'lỗi kết nối mạng',        severity: 'warning',  icon: '🌐' },
  tripwire_count:   { label: 'Đếm lượt qua vạch',      speech: 'đếm lượt qua vạch',       severity: 'info',     icon: '🔢' },
  heatmap_snapshot: { label: 'Cập nhật bản đồ nhiệt',  speech: 'cập nhật bản đồ nhiệt',   severity: 'info',     icon: '🌡️' },
  motion:           { label: 'Chuyển động',            speech: 'chuyển động',             severity: 'info',     icon: '〰' },
  pet:              { label: 'Thú cưng',               speech: 'phát hiện thú cưng',      severity: 'info',     icon: '🐾' },
  camera_online:    { label: 'Camera trực tuyến lại',  speech: 'camera đã kết nối lại',   severity: 'info',     icon: '🟢' },
};

const DEFAULT_PREFS = {
  muted: false,
  quiet: false,
  sirenEnabled: true,
  chimeEnabled: true,
  ttsEnabled: true,
  popupEnabled: true,
  volume: 0.72,
  criticalOnly: false,
};

function loadPrefs() {
  try {
    const raw = localStorage.getItem(PREFS_KEY);
    if (!raw) return { ...DEFAULT_PREFS };
    const parsed = JSON.parse(raw);
    return {
      muted: Boolean(parsed.muted),
      quiet: Boolean(parsed.quiet),
      sirenEnabled: parsed.sirenEnabled !== false,
      chimeEnabled: parsed.chimeEnabled !== false,
      ttsEnabled: parsed.ttsEnabled !== false,
      popupEnabled: parsed.popupEnabled !== false,
      volume: Number.isFinite(Number(parsed.volume)) ? Math.min(1, Math.max(0.05, Number(parsed.volume))) : DEFAULT_PREFS.volume,
      criticalOnly: Boolean(parsed.criticalOnly),
    };
  } catch (_) {
    return { ...DEFAULT_PREFS };
  }
}

function savePrefs(prefs) {
  try {
    localStorage.setItem(PREFS_KEY, JSON.stringify({
      muted: Boolean(prefs.muted),
      quiet: Boolean(prefs.quiet),
      sirenEnabled: Boolean(prefs.sirenEnabled),
      chimeEnabled: Boolean(prefs.chimeEnabled),
      ttsEnabled: Boolean(prefs.ttsEnabled),
      popupEnabled: Boolean(prefs.popupEnabled),
      volume: prefs.volume,
      criticalOnly: Boolean(prefs.criticalOnly),
    }));
  } catch (_) {}
}

export function normalizeEventType(raw) {
  return String(raw || '').trim().toLowerCase().replace(/[\s-]+/g, '_');
}

export function classifyEventSeverity(ev) {
  const key = normalizeEventType(ev?.event_type || ev?.eventType || '');
  const meta = EVENT_META[key];
  if (meta) return meta.severity;
  if (key.includes('fire') || key.includes('smoke') || key.includes('fall') || key.includes('intrusion') || key.includes('alarm') || key.includes('tamper')) {
    return 'critical';
  }
  if (key.includes('human') || key.includes('person') || key.includes('vehicle') || key.includes('lpr') || key.includes('face')) {
    return 'warning';
  }
  return 'info';
}

export function getEventMeta(ev) {
  const key = normalizeEventType(ev?.event_type || ev?.eventType || '');
  return EVENT_META[key] || {
    label: ev?.event_type || ev?.eventType || 'Sự kiện mới',
    speech: ev?.event_type || ev?.eventType || 'sự kiện mới',
    severity: classifyEventSeverity(ev),
    icon: '🔔',
  };
}

export function formatVietnameseAlertSpeech(ev) {
  const meta = getEventMeta(ev);
  const camName = String(ev?.device_name || ev?.deviceName || ev?.channel_name || ev?.device_id || ev?.deviceId || 'camera').trim();
  const plate = String(ev?.metadata?.plate_raw || ev?.metadata?.plate || ev?.plate || '').trim();
  const prefix = meta.severity === 'critical' ? 'Cảnh báo khẩn' : 'Thông báo';
  if (plate) {
    return `${prefix}, ${meta.speech}, biển số ${plate}, tại ${camName}`;
  }
  return `${prefix}, ${meta.speech}, tại ${camName}`;
}

function injectPopupStylesOnce() {
  if (typeof document === 'undefined' || document.getElementById(POPUP_STYLE_ID)) return;
  const style = document.createElement('style');
  style.id = POPUP_STYLE_ID;
  style.textContent = [
    '.ksp-spot-alert-stack {',
    '  position: fixed;',
    '  right: 16px;',
    '  bottom: calc(16px + env(safe-area-inset-bottom, 0px));',
    '  z-index: 88;',
    '  display: flex;',
    '  flex-direction: column;',
    '  gap: 10px;',
    '  width: min(380px, calc(100vw - 24px));',
    '  pointer-events: none;',
    '}',
    '.ksp-spot-popup {',
    '  pointer-events: auto;',
    '  display: flex;',
    '  flex-direction: column;',
    '  gap: 8px;',
    '  padding: 12px 14px;',
    '  border-radius: 10px;',
    '  background: #0f172a;',
    '  border: 1px solid #334155;',
    '  border-left: 4px solid #38bdf8;',
    '  color: #f1f5f9;',
    '  box-shadow: 0 12px 32px rgba(0, 0, 0, 0.55);',
    '  font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;',
    '  animation: kspSpotPopIn 180ms ease-out;',
    '}',
    '.ksp-spot-popup.is-critical {',
    '  border-color: rgba(248, 113, 113, 0.65);',
    '  border-left-color: #ef4444;',
    '  background: #1a1017;',
    '}',
    '.ksp-spot-popup.is-warning {',
    '  border-color: rgba(251, 191, 36, 0.55);',
    '  border-left-color: #f59e0b;',
    '}',
    '@keyframes kspSpotPopIn {',
    '  from { opacity: 0; transform: translateY(10px); }',
    '  to { opacity: 1; transform: translateY(0); }',
    '}',
    '.ksp-spot-popup-head {',
    '  display: flex;',
    '  align-items: center;',
    '  justify-content: space-between;',
    '  gap: 8px;',
    '}',
    '.ksp-spot-popup-title {',
    '  display: inline-flex;',
    '  align-items: center;',
    '  gap: 6px;',
    '  font-size: 13px;',
    '  font-weight: 700;',
    '  min-width: 0;',
    '}',
    '.ksp-spot-popup-time {',
    '  font-size: 11px;',
    '  color: #94a3b8;',
    '  font-variant-numeric: tabular-nums;',
    '  white-space: nowrap;',
    '}',
    '.ksp-spot-popup-body {',
    '  display: flex;',
    '  align-items: center;',
    '  gap: 10px;',
    '}',
    '.ksp-spot-popup-thumb {',
    '  width: 78px;',
    '  height: 46px;',
    '  object-fit: cover;',
    '  border-radius: 6px;',
    '  background: #020617;',
    '  border: 1px solid rgba(148, 163, 184, 0.25);',
    '  flex: 0 0 auto;',
    '}',
    '.ksp-spot-popup-meta {',
    '  min-width: 0;',
    '  flex: 1 1 auto;',
    '  font-size: 12px;',
    '  line-height: 1.4;',
    '  color: #cbd5e1;',
    '}',
    '.ksp-spot-popup-cam {',
    '  font-weight: 700;',
    '  color: #f8fafc;',
    '  overflow: hidden;',
    '  text-overflow: ellipsis;',
    '  white-space: nowrap;',
    '}',
    '.ksp-spot-popup-actions {',
    '  display: flex;',
    '  flex-wrap: wrap;',
    '  align-items: center;',
    '  gap: 6px;',
    '}',
    '.ksp-spot-popup-btn {',
    '  appearance: none;',
    '  border: 1px solid #334155;',
    '  background: #1e293b;',
    '  color: #f1f5f9;',
    '  border-radius: 6px;',
    '  padding: 4px 10px;',
    '  font-size: 11.5px;',
    '  font-weight: 600;',
    '  cursor: pointer;',
    '}',
    '.ksp-spot-popup-btn:hover {',
    '  background: #334155;',
    '}',
    '.ksp-spot-popup-btn.is-primary {',
    '  background: #0ea5e9;',
    '  border-color: #38bdf8;',
    '  color: #082f49;',
    '}',
    '.ksp-spot-popup-btn.is-danger {',
    '  background: rgba(239, 68, 68, 0.2);',
    '  border-color: rgba(248, 113, 113, 0.65);',
    '  color: #fecaca;',
    '}',
  ].join('\n');
  (document.head || document.documentElement).appendChild(style);
}

function ensurePopupHost() {
  if (typeof document === 'undefined') return null;
  injectPopupStylesOnce();
  let host = document.getElementById(POPUP_HOST_ID);
  if (!host) {
    host = document.createElement('div');
    host.id = POPUP_HOST_ID;
    host.className = 'ksp-spot-alert-stack';
    host.setAttribute('role', 'region');
    host.setAttribute('aria-label', 'Cảnh báo Spot Monitor');
    document.body.appendChild(host);
  }
  return host;
}

/**
 * Create a LocalAlarm Audio + TTS + SSE + Spot BroadcastChannel controller.
 * @param {object} [opts]
 */
export function createAlarmAudio(opts = {}) {
  let prefs = loadPrefs();
  let audioCtx = null;
  let unlocked = false;
  let activeNodes = [];
  let sirenStopTimer = null;
  let sse = null;
  let sseRunning = false;
  let authLocked = false;
  let authProbeInFlight = null;
  let channel = null;
  let lastSpeechAt = 0;
  let lastAlertKeyAt = new Map();
  let seenIds = new Set();
  let seenOrder = [];
  let viVoice = null;
  const listeners = new Set();
  const stateListeners = new Set();
  const spotListeners = new Set();

  function emitState() {
    const snap = getState();
    for (const fn of stateListeners) {
      try { fn(snap); } catch (_) {}
    }
  }

  function resolveViVoice() {
    if (typeof window === 'undefined' || !('speechSynthesis' in window)) return null;
    try {
      const voices = window.speechSynthesis.getVoices() || [];
      viVoice = voices.find(v => /^vi[-_]vn$/i.test(v.lang))
        || voices.find(v => /^vi\b/i.test(v.lang))
        || null;
    } catch (_) {
      viVoice = null;
    }
    return viVoice;
  }

  if (typeof window !== 'undefined' && 'speechSynthesis' in window) {
    resolveViVoice();
    try {
      window.speechSynthesis.addEventListener?.('voiceschanged', resolveViVoice);
    } catch (_) {}
  }

  function ensureAudioContext() {
    if (typeof window === 'undefined') return null;
    const AC = window.AudioContext || window.webkitAudioContext;
    if (!AC) return null;
    if (!audioCtx) {
      try { audioCtx = new AC(); } catch (_) { return null; }
    }
    return audioCtx;
  }

  async function unlockAudio() {
    const ctx = ensureAudioContext();
    if (!ctx) return false;
    try {
      if (ctx.state === 'suspended') {
        await ctx.resume();
      }
      unlocked = ctx.state === 'running';
      emitState();
      return unlocked;
    } catch (_) {
      return false;
    }
  }

  function onFirstGesture() {
    unlockAudio().then(ok => {
      if (ok && typeof document !== 'undefined') {
        document.removeEventListener('pointerdown', onFirstGesture, true);
        document.removeEventListener('keydown', onFirstGesture, true);
        document.removeEventListener('touchstart', onFirstGesture, true);
      }
    });
  }

  if (typeof document !== 'undefined') {
    document.addEventListener('pointerdown', onFirstGesture, { capture: true, passive: true });
    document.addEventListener('keydown', onFirstGesture, { capture: true, passive: true });
    document.addEventListener('touchstart', onFirstGesture, { capture: true, passive: true });
  }

  function stopSound() {
    if (sirenStopTimer) {
      clearTimeout(sirenStopTimer);
      sirenStopTimer = null;
    }
    const nodes = activeNodes.splice(0, activeNodes.length);
    for (const node of nodes) {
      try { node.stop?.(); } catch (_) {}
      try { node.disconnect?.(); } catch (_) {}
    }
    if (typeof window !== 'undefined' && 'speechSynthesis' in window) {
      try { window.speechSynthesis.cancel(); } catch (_) {}
    }
  }

  /**
   * Play a dual-tone active-deterrence siren via Web Audio API.
   */
  function playSiren({ cycles = 3, cycleMs = 460, volume = prefs.volume, force = false } = {}) {
    if (!force && (prefs.muted || prefs.quiet || !prefs.sirenEnabled)) return false;
    const ctx = ensureAudioContext();
    if (!ctx) return false;
    if (ctx.state === 'suspended') {
      ctx.resume().catch(() => {});
      if (!unlocked) return false;
    }
    stopSound();

    const now = ctx.currentTime + 0.015;
    const totalSec = (cycles * cycleMs) / 1000;
    const masterGain = ctx.createGain();
    const filter = ctx.createBiquadFilter();
    filter.type = 'lowpass';
    filter.frequency.setValueAtTime(2400, now);

    const oscA = ctx.createOscillator();
    const oscB = ctx.createOscillator();
    oscA.type = 'sawtooth';
    oscB.type = 'triangle';

    const peakVol = Math.min(0.45, Math.max(0.04, Number(volume) * 0.36));
    masterGain.gain.setValueAtTime(0.0001, now);
    masterGain.gain.exponentialRampToValueAtTime(peakVol, now + 0.04);
    masterGain.gain.setValueAtTime(peakVol, now + Math.max(0.08, totalSec - 0.08));
    masterGain.gain.exponentialRampToValueAtTime(0.0001, now + totalSec);

    const half = (cycleMs / 1000) / 2;
    for (let i = 0; i < cycles; i++) {
      const t0 = now + i * (cycleMs / 1000);
      const t1 = t0 + half;
      // Classic dual-tone high-urgency security siren (880Hz / 1320Hz + harmonic fifth)
      oscA.frequency.setValueAtTime(880, t0);
      oscA.frequency.linearRampToValueAtTime(1320, t1);
      oscA.frequency.linearRampToValueAtTime(880, t0 + (cycleMs / 1000));

      oscB.frequency.setValueAtTime(660, t0);
      oscB.frequency.linearRampToValueAtTime(990, t1);
      oscB.frequency.linearRampToValueAtTime(660, t0 + (cycleMs / 1000));
    }

    oscA.connect(filter);
    oscB.connect(filter);
    filter.connect(masterGain);
    masterGain.connect(ctx.destination);

    oscA.start(now);
    oscB.start(now);
    oscA.stop(now + totalSec + 0.03);
    oscB.stop(now + totalSec + 0.03);

    activeNodes.push(oscA, oscB, filter, masterGain);
    sirenStopTimer = setTimeout(() => {
      sirenStopTimer = null;
      activeNodes = activeNodes.filter(n => n !== oscA && n !== oscB && n !== filter && n !== masterGain);
    }, Math.ceil((totalSec + 0.1) * 1000));
    return true;
  }

  /**
   * Play a crisp dual-tone notification chime (E5 -> A5) via Web Audio API.
   */
  function playChime({ volume = prefs.volume, force = false } = {}) {
    if (!force && (prefs.muted || prefs.quiet || !prefs.chimeEnabled)) return false;
    const ctx = ensureAudioContext();
    if (!ctx) return false;
    if (ctx.state === 'suspended') {
      ctx.resume().catch(() => {});
      if (!unlocked) return false;
    }

    const now = ctx.currentTime + 0.015;
    const peak = Math.min(0.38, Math.max(0.04, Number(volume) * 0.3));

    const playNote = (freq, startOffset, dur) => {
      const osc = ctx.createOscillator();
      const gain = ctx.createGain();
      osc.type = 'triangle';
      osc.frequency.setValueAtTime(freq, now + startOffset);
      gain.gain.setValueAtTime(0.0001, now + startOffset);
      gain.gain.exponentialRampToValueAtTime(peak, now + startOffset + 0.02);
      gain.gain.exponentialRampToValueAtTime(0.0001, now + startOffset + dur);
      osc.connect(gain);
      gain.connect(ctx.destination);
      osc.start(now + startOffset);
      osc.stop(now + startOffset + dur + 0.02);
      activeNodes.push(osc, gain);
    };

    playNote(659.25, 0, 0.22);
    playNote(880.0, 0.16, 0.34);
    return true;
  }

  /**
   * Speak a Vietnamese alert via browser speechSynthesis (`vi-VN`).
   */
  function speakAlert(text, { priority = 'normal', force = false } = {}) {
    if (!text) return false;
    if (!force && (prefs.muted || prefs.quiet || !prefs.ttsEnabled)) return false;
    if (typeof window === 'undefined' || !('speechSynthesis' in window) || typeof window.SpeechSynthesisUtterance !== 'function') {
      return false;
    }
    const now = Date.now();
    if (!force && priority !== 'critical' && (now - lastSpeechAt) < 4000) {
      return false;
    }
    lastSpeechAt = now;
    try {
      if (priority === 'critical' || force) {
        window.speechSynthesis.cancel();
      }
      const utter = new window.SpeechSynthesisUtterance(String(text));
      utter.lang = 'vi-VN';
      utter.rate = 1.04;
      utter.pitch = 1.0;
      utter.volume = Math.min(1, Math.max(0.1, prefs.volume));
      const voice = viVoice || resolveViVoice();
      if (voice) utter.voice = voice;
      window.speechSynthesis.speak(utter);
      return true;
    } catch (_) {
      return false;
    }
  }

  function ensureBroadcastChannel() {
    if (channel || typeof window === 'undefined' || typeof window.BroadcastChannel !== 'function') {
      return channel;
    }
    try {
      channel = new window.BroadcastChannel(SPOT_CHANNEL_NAME);
      channel.onmessage = (ev) => {
        const msg = ev?.data;
        if (!msg || typeof msg !== 'object') return;
        for (const fn of spotListeners) {
          try { fn(msg); } catch (_) {}
        }
      };
    } catch (_) {
      channel = null;
    }
    return channel;
  }

  function broadcastSpotAlert(eventObj, severity, extra = {}) {
    const bc = ensureBroadcastChannel();
    const payload = {
      type: extra.type || 'spot_alert',
      severity: severity || classifyEventSeverity(eventObj),
      event: eventObj,
      deviceId: eventObj?.device_id || eventObj?.deviceId || extra.deviceId || '',
      channel: Number(eventObj?.channel > 0 ? eventObj.channel - 1 : (extra.channel ?? 0)),
      ts: Date.now(),
    };
    if (bc) {
      try { bc.postMessage(payload); } catch (_) {}
    }
    return payload;
  }

  function broadcastSpotFocus(deviceId, camChannel = 0, label = '') {
    return broadcastSpotAlert({
      id: `manual-${Date.now()}`,
      device_id: deviceId,
      device_name: label || deviceId,
      channel: Number(camChannel) + 1,
      event_type: 'spot_focus',
      summary: 'Chuyển thủ công lên Spot Monitor',
      timestamp: new Date().toISOString(),
    }, 'critical', { type: 'spot_focus', deviceId, channel: camChannel });
  }

  function showSpotAlertPopup(ev, { severity, onJump, onDeterrence } = {}) {
    if (!prefs.popupEnabled || typeof document === 'undefined') return null;
    const host = ensurePopupHost();
    if (!host) return null;

    while (host.children.length >= MAX_POPUPS) {
      host.firstElementChild?.remove();
    }

    const meta = getEventMeta(ev);
    const sev = severity || meta.severity;
    const camName = ev?.device_name || ev?.deviceName || ev?.device_id || ev?.deviceId || 'Camera';
    const summary = ev?.summary || (ev?.metadata?.plate_raw ? `Biển số: ${ev.metadata.plate_raw}` : '');
    const tsText = formatDateTime(ev?.timestamp || ev?.received_at || Date.now(), true);
    const snapUrl = ev?.has_snapshot && ev?.id
      ? buildApiUrl('api/events/snapshot', { id: ev.id })
      : '';

    const card = document.createElement('div');
    card.className = `ksp-spot-popup ${sev === 'critical' ? 'is-critical' : (sev === 'warning' ? 'is-warning' : '')}`;
    card.innerHTML = `
      <div class="ksp-spot-popup-head">
        <span class="ksp-spot-popup-title">${meta.icon} ${escapeHtml(meta.label)}</span>
        <span class="ksp-spot-popup-time">${escapeHtml(tsText)}</span>
      </div>
      <div class="ksp-spot-popup-body">
        ${snapUrl ? `<img class="ksp-spot-popup-thumb" src="${escapeHtml(snapUrl)}" alt="" loading="lazy">` : ''}
        <div class="ksp-spot-popup-meta">
          <div class="ksp-spot-popup-cam">${escapeHtml(camName)}</div>
          ${summary ? `<div>${escapeHtml(summary)}</div>` : ''}
        </div>
      </div>
      <div class="ksp-spot-popup-actions">
        <button type="button" class="ksp-spot-popup-btn is-primary" data-action="jump">Xem camera</button>
        <button type="button" class="ksp-spot-popup-btn" data-action="spot">Đẩy Spot</button>
        ${sev === 'critical' && typeof onDeterrence === 'function' ? '<button type="button" class="ksp-spot-popup-btn is-danger" data-action="deter">Răn đe</button>' : ''}
        <button type="button" class="ksp-spot-popup-btn" data-action="silence">Tắt còi</button>
        <button type="button" class="ksp-spot-popup-btn" data-action="close" aria-label="Đóng">✕</button>
      </div>
    `;

    const img = card.querySelector('.ksp-spot-popup-thumb');
    if (img) img.addEventListener('error', () => { img.hidden = true; });

    const autoCloseMs = sev === 'critical' ? 14000 : 8000;
    const timer = setTimeout(() => card.remove(), autoCloseMs);

    card.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-action]');
      if (!btn) return;
      const act = btn.dataset.action;
      if (act === 'close') {
        clearTimeout(timer);
        card.remove();
      } else if (act === 'silence') {
        stopSound();
      } else if (act === 'jump') {
        clearTimeout(timer);
        card.remove();
        const devId = ev?.device_id || ev?.deviceId || '';
        const ch0 = Math.max(0, Number(ev?.channel || 1) - 1);
        if (typeof onJump === 'function') onJump(devId, ch0, ev);
        else if (typeof opts.onJumpToCamera === 'function') opts.onJumpToCamera(devId, ch0, ev);
      } else if (act === 'spot') {
        const devId = ev?.device_id || ev?.deviceId || '';
        const ch0 = Math.max(0, Number(ev?.channel || 1) - 1);
        broadcastSpotAlert(ev, 'critical', { type: 'spot_alert', deviceId: devId, channel: ch0 });
      } else if (act === 'deter') {
        const devId = ev?.device_id || ev?.deviceId || '';
        const ch0 = Math.max(0, Number(ev?.channel || 1) - 1);
        onDeterrence?.(devId, ch0, ev);
      }
    });

    host.appendChild(card);
    return card;
  }

  function rememberEventId(id) {
    if (!id) return false;
    if (seenIds.has(id)) return true;
    seenIds.add(id);
    seenOrder.push(id);
    if (seenOrder.length > SEEN_ID_CAP) {
      const old = seenOrder.shift();
      seenIds.delete(old);
    }
    return false;
  }

  function handleEvent(ev, { broadcast = true, showPopup = true, onJump, onDeterrence } = {}) {
    if (!ev || typeof ev !== 'object') return null;
    if (ev.id && rememberEventId(ev.id)) return null;

    const severity = classifyEventSeverity(ev);
    const evType = normalizeEventType(ev.event_type || ev.eventType || '');
    const devId = ev.device_id || ev.deviceId || '';
    const dedupKey = `${devId}|${evType}`;
    const now = Date.now();
    const prevAt = lastAlertKeyAt.get(dedupKey) || 0;
    const cooldownMs = severity === 'critical' ? 4000 : 8000;

    if (broadcast && (severity === 'critical' || severity === 'warning')) {
      broadcastSpotAlert(ev, severity);
    }

    for (const fn of listeners) {
      try { fn(ev, severity); } catch (_) {}
    }

    if (prefs.criticalOnly && severity !== 'critical') {
      return { severity, alerted: false };
    }
    if (severity === 'info') {
      return { severity, alerted: false };
    }
    if ((now - prevAt) < cooldownMs) {
      return { severity, alerted: false };
    }
    lastAlertKeyAt.set(dedupKey, now);
    if (lastAlertKeyAt.size > 200) {
      const firstKey = lastAlertKeyAt.keys().next().value;
      if (firstKey !== undefined) lastAlertKeyAt.delete(firstKey);
    }

    if (!prefs.muted && !prefs.quiet) {
      if (severity === 'critical') {
        playSiren();
        speakAlert(formatVietnameseAlertSpeech(ev), { priority: 'critical' });
      } else if (severity === 'warning') {
        playChime();
        speakAlert(formatVietnameseAlertSpeech(ev), { priority: 'normal' });
      }
    }

    if (showPopup) {
      showSpotAlertPopup(ev, {
        severity,
        onJump: onJump || opts.onJumpToCamera,
        onDeterrence: onDeterrence || opts.onDeterrence,
      });
    }
    return { severity, alerted: true };
  }

  async function checkAuthBreaker() {
    if (authLocked) return true;
    if (authProbeInFlight) return authProbeInFlight;
    authProbeInFlight = fetch(resolveUrl('api/config'), {
      method: 'GET',
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
    })
      .then((res) => {
        if (res.status === 401 || res.status === 403) {
          authLocked = true;
          stopSSE();
          emitState();
          if (typeof opts.onAuthLock === 'function') {
            opts.onAuthLock(res.status);
          }
          return true;
        }
        return false;
      })
      .catch(() => false)
      .finally(() => { authProbeInFlight = null; });
    return authProbeInFlight;
  }

  function startSSE(sseOpts = {}) {
    if (sseRunning || authLocked || typeof window === 'undefined' || typeof window.EventSource !== 'function') {
      return false;
    }
    ensureBroadcastChannel();
    sseRunning = true;
    try {
      sse = new window.EventSource(buildApiUrl('api/events/stream'), { withCredentials: true });
      sse.onmessage = (msgEv) => {
        if (!msgEv?.data) return;
        let parsed;
        try { parsed = JSON.parse(msgEv.data); } catch (_) { return; }
        handleEvent(parsed, {
          broadcast: sseOpts.broadcast !== false,
          showPopup: sseOpts.showPopup !== false,
          onJump: sseOpts.onJump,
          onDeterrence: sseOpts.onDeterrence,
        });
      };
      sse.onerror = () => {
        checkAuthBreaker();
      };
      emitState();
      return true;
    } catch (_) {
      sseRunning = false;
      return false;
    }
  }

  function stopSSE() {
    sseRunning = false;
    if (sse) {
      try { sse.close(); } catch (_) {}
      sse = null;
    }
    emitState();
  }

  function resetAuthBreaker() {
    authLocked = false;
    emitState();
  }

  function setPrefs(patch) {
    prefs = Object.assign({}, prefs, patch || {});
    if (prefs.muted || prefs.quiet) {
      stopSound();
    }
    savePrefs(prefs);
    emitState();
    return { ...prefs };
  }

  function toggleMute() {
    const next = !prefs.muted;
    if (!next) unlockAudio();
    return setPrefs({ muted: next });
  }

  function toggleQuiet() {
    const next = !prefs.quiet;
    if (!next) unlockAudio();
    return setPrefs({ quiet: next });
  }

  function getState() {
    return {
      ...prefs,
      unlocked,
      sseRunning,
      authLocked,
    };
  }

  function onEvent(fn) {
    listeners.add(fn);
    return () => listeners.delete(fn);
  }

  function onStateChange(fn) {
    stateListeners.add(fn);
    return () => stateListeners.delete(fn);
  }

  function subscribeSpotChannel(fn) {
    ensureBroadcastChannel();
    spotListeners.add(fn);
    return () => spotListeners.delete(fn);
  }

  function destroy() {
    stopSound();
    stopSSE();
    if (channel) {
      try { channel.close(); } catch (_) {}
      channel = null;
    }
    if (audioCtx) {
      try { audioCtx.close(); } catch (_) {}
      audioCtx = null;
    }
    listeners.clear();
    stateListeners.clear();
    spotListeners.clear();
  }

  return {
    unlockAudio,
    playSiren,
    playChime,
    speakAlert,
    stopSound,
    handleEvent,
    showSpotAlertPopup,
    broadcastSpotAlert,
    broadcastSpotFocus,
    subscribeSpotChannel,
    startSSE,
    stopSSE,
    resetAuthBreaker,
    setPrefs,
    toggleMute,
    toggleQuiet,
    getState,
    onEvent,
    onStateChange,
    destroy,
  };
}

let sharedInstance = null;

export function getAlarmAudio(opts) {
  if (!sharedInstance) {
    sharedInstance = createAlarmAudio(opts);
  }
  return sharedInstance;
}

if (typeof window !== 'undefined') {
  window.KSPAlarmAudio = {
    create: createAlarmAudio,
    get: getAlarmAudio,
    classifyEventSeverity,
    formatVietnameseAlertSpeech,
    SPOT_CHANNEL_NAME,
  };
}

export default {
  createAlarmAudio,
  getAlarmAudio,
  classifyEventSeverity,
  formatVietnameseAlertSpeech,
  SPOT_CHANNEL_NAME,
  EVENT_META,
};
