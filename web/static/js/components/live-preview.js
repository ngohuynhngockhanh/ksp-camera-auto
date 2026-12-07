/**
 * LivePreview: owns one realtime camera preview with 3-tier transport:
 *   Tier 1: WebSocket /api/live/ws?mode=fmp4 (MSE / iOS ManagedMediaSource)
 *   Tier 2: Optional WebSocket /api/live/ws?mode=raw (WebCodecs on HTTPS)
 *   Tier 3: Automatic seamless fallback to legacy /api/live MJPEG <img>
 * Preserves 5m countdown timer, visibility auto-stop, iOS pseudo-fullscreen,
 * 1x1 GIF teardown, and 100% compatibility with existing UI tests.
 */
import { buildApiUrl } from '../core/url.js';
import { createLivePlayer, supportsWebCodecs } from './live-player.js';

const TRANSPARENT_GIF = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7';
export const MJPEG_FALLBACK_VENDORS = new Set(['dahua', 'tiandy', 'hikvision']);
export const LIVE_VENDORS = MJPEG_FALLBACK_VENDORS;
export const WS_LIVE_VENDORS = new Set(['dahua', 'hikvision', 'tiandy', 'raysharp', 'xiongmai', 'tvt', 'seetong', 'uniview', 'tplink', 'onvif']);

const TRANSPORT_BADGES = {
  dvrip: 'DVRIP',
  hik8000: 'Hik8000',
  'tiandy-3001': 'NVSS 3001',
  'xm-34567': 'Sofia 34567',
  'seetong-tps-555': 'TPS 555',
  'raysharp-fmp4': 'Native MP4',
  'tvt-ws': 'NVMS WS',
  'tplink-http-8800': 'Native 8800',
  'uniview-rtsp+lapi': 'LAPI+RTSP',
  'onvif-rtsp+syncpt': 'ONVIF+RTSP',
  'tvt-rtsp+onvif': 'ONVIF+RTSP',
  'seetong-rtsp': 'RTSP',
  'raysharp-rtsp': 'RTSP',
  'tplink-rtsp': 'RTSP',
  rtsp: 'RTSP',
};

export function formatTransportBadge(t) {
  const key = String(t || '').trim().toLowerCase();
  if (!key) return '';
  if (TRANSPORT_BADGES[key]) return TRANSPORT_BADGES[key];
  if (key.endsWith('-rtsp')) return 'RTSP';
  return '';
}

export function supportsLiveMjpeg(vendor) {
  return MJPEG_FALLBACK_VENDORS.has(String(vendor || '').toLowerCase());
}

export function supportsLiveWs(vendor) {
  return WS_LIVE_VENDORS.has(String(vendor || '').toLowerCase());
}

export function supportsLive(vendor) {
  return supportsLiveWs(vendor) || supportsLiveMjpeg(vendor);
}

export function createLivePreview(els, source) {
  const SESSION_MS = 5 * 60 * 1000;
  let timer = null;
  let hideTimer = null;
  let deadline = 0;
  let currentStream = 1; // 1 = Sub1 SD default, 0 = Main HD
  let fastMode = false;
  let usingWs = false;
  let lastMeta = null;
  let lastStats = null;

  function liveUrl() {
    const src = source();
    return buildApiUrl('api/live', { id: src.id, channel: src.channel ?? 0, fps: 6, _r: Date.now() });
  }

  function updateQualityBtn() {
    if (!els.quality) return;
    const isHD = currentStream === 0;
    els.quality.textContent = isHD ? 'HD' : 'SD';
    els.quality.setAttribute('aria-pressed', isHD ? 'true' : 'false');
    els.quality.classList.toggle('is-active', isHD);
  }

  function updateMuteBtn() {
    if (!els.mute) return;
    const muted = player.isMuted();
    els.mute.textContent = muted ? '🔇 Tắt tiếng' : '🔊 Âm thanh';
    els.mute.setAttribute('aria-pressed', muted ? 'true' : 'false');
    els.mute.classList.toggle('is-active', !muted);
  }

  function updateFastBtn() {
    if (!els.fast) return;
    const avail = supportsWebCodecs() && Boolean(els.canvas);
    els.fast.hidden = !avail;
    els.fast.setAttribute('aria-pressed', fastMode ? 'true' : 'false');
    els.fast.classList.toggle('is-active', fastMode);
  }

  function updateTelemetry() {
    if (!els.telemetry) return;
    if (!usingWs || !player.isActive()) {
      els.telemetry.hidden = true;
      els.telemetry.textContent = '';
      return;
    }
    const parts = [];
    if (lastMeta?.codec) parts.push(lastMeta.codec);
    const fps = lastStats?.fps > 0 ? Math.round(lastStats.fps) : (lastMeta?.fps || 0);
    if (fps > 0) parts.push(`${fps}fps`);
    const badge = formatTransportBadge(lastMeta?.transport);
    if (badge) parts.push(badge);
    parts.push(player.activeMode() === 'raw' ? 'WC' : 'WS');
    els.telemetry.textContent = parts.join(' · ');
    els.telemetry.hidden = false;
  }

  function showWsToolbar(visible) {
    if (els.toolbar) els.toolbar.hidden = !visible;
    if (visible) {
      updateQualityBtn();
      updateMuteBtn();
      updateFastBtn();
      updateTelemetry();
    } else if (els.telemetry) {
      els.telemetry.hidden = true;
      els.telemetry.textContent = '';
    }
  }

  function startMjpegFallback() {
    usingWs = false;
    showWsToolbar(false);
    if (!timer || !source()) return;
    if (els.video) els.video.hidden = true;
    if (els.canvas) els.canvas.hidden = true;
    if (els.img) {
      els.img.src = liveUrl();
      els.img.hidden = false;
    }
    tick();
  }

  const player = createLivePlayer({
    video: els.video,
    canvas: els.canvas,
    onMeta(meta) {
      if (lastMeta && meta && lastMeta.stream !== meta.stream) {
        lastStats = null;
      }
      lastMeta = meta;
      if (typeof meta.stream === 'number') {
        currentStream = meta.stream;
        updateQualityBtn();
      }
      updateTelemetry();
    },
    onStats(stats) {
      lastStats = stats;
      updateTelemetry();
    },
    onActive() {
      usingWs = true;
      if (els.img) {
        els.img.src = TRANSPARENT_GIF;
        els.img.removeAttribute('src');
        els.img.hidden = true;
      }
      showWsToolbar(true);
      tick();
    },
    onFallback(reason) {
      const src = source();
      if (src && (!src.vendor || supportsLiveMjpeg(src.vendor))) {
        startMjpegFallback();
        return;
      }
      // Non-MJPEG vendors (raysharp, xiongmai, tvt, seetong, uniview, tplink, onvif): never hit /api/live;
      // stop cleanly and display an actionable Vietnamese status message.
      ctrl.stop();
      if (els.status) {
        const msgMap = {
          no_mse: 'Trình duyệt không hỗ trợ phát trực tiếp WebSocket (MSE) — vui lòng dùng ảnh chụp Snapshot.',
          no_mse_or_webcodecs: 'Trình duyệt không hỗ trợ phát trực tiếp WebSocket (MSE/WebCodecs) — vui lòng dùng ảnh chụp Snapshot.',
          unsupported_codec: 'Trình duyệt không hỗ trợ giải mã định dạng video của camera này — thử chuyển sang H.264 hoặc dùng ảnh chụp Snapshot.',
          unsupported_webcodecs: 'Trình duyệt không hỗ trợ WebCodecs cho luồng này — hãy tắt chế độ Siêu nhanh và thử lại.',
          sourcebuffer_decode_error: 'Trình duyệt gặp lỗi giải mã luồng video trực tiếp — thử chuyển camera sang H.264 hoặc bấm Xem trực tiếp để thử lại.',
          video_decode_error: 'Trình duyệt gặp lỗi giải mã luồng video trực tiếp — thử chuyển camera sang H.264 hoặc bấm Xem trực tiếp để thử lại.',
          mse_append_error: 'Luồng video trực tiếp bị gián đoạn bộ đệm giải mã — bấm Xem trực tiếp để kết nối lại.',
          mse_stalled: 'Luồng video trực tiếp bị đứng hình trên trình duyệt — bấm Xem trực tiếp để kết nối lại.',
          webcodecs_decode_error: 'Bộ giải mã WebCodecs gặp lỗi — hãy tắt chế độ Siêu nhanh hoặc bấm Xem trực tiếp để thử lại.',
          connect_timeout: 'Hết thời gian chờ kết nối luồng trực tiếp — kiểm tra camera và cổng giao thức trực tiếp / RTSP.',
          channel_offline: 'Kênh camera đang ngoại tuyến.',
          no_permission: 'Tài khoản camera không có quyền xem trực tiếp qua giao thức trực tiếp / RTSP.',
          too_many_streams: 'Máy chủ đang đạt giới hạn số luồng trực tiếp đồng thời — vui lòng đóng bớt luồng khác.',
          too_many_viewers: 'Đã đạt giới hạn số người xem trực tiếp đồng thời.',
        };
        els.status.textContent = msgMap[reason] || 'Không thể mở luồng trực tiếp (giao thức trực tiếp / RTSP) — vui lòng kiểm tra kết nối camera hoặc dùng ảnh chụp Snapshot.';
      }
    },
    onEnded(reason) {
      ctrl.stop();
      if (els.status) {
        const msgMap = {
          session_timeout: 'Phiên xem trực tiếp đã hết giờ — bấm Xem trực tiếp để mở lại.',
          channel_offline: 'Kênh camera đang ngoại tuyến.',
          encrypted_stream: 'Camera đang bật mã hoá luồng — hãy tắt Stream Encryption trên camera.',
        };
        els.status.textContent = msgMap[reason] || 'Kết nối trực tiếp đã ngắt — bấm Xem trực tiếp để kết nối lại.';
      }
    },
  });

  function tick() {
    const left = Math.max(0, Math.round((deadline - Date.now()) / 1000));
    if (left <= 0) { ctrl.stop(); return; }
    if (els.status) {
      const prefix = usingWs && player.isActive()
        ? (currentStream === 0 ? 'Trực tiếp HD' : 'Trực tiếp SD')
        : 'Đang phát';
      els.status.textContent = `${prefix} • còn ${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
    }
  }

  function toggleFullscreen() {
    const host = ctrl.activeElement() || els.shell || els.img?.parentElement;
    if (!host) return;
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {});
      return;
    }
    if (host.classList.contains('is-pseudo-fullscreen')) {
      host.classList.remove('is-pseudo-fullscreen');
      return;
    }
    if (typeof host.requestFullscreen === 'function') {
      host.requestFullscreen().catch(() => host.classList.add('is-pseudo-fullscreen'));
    } else {
      host.classList.add('is-pseudo-fullscreen');
    }
  }

  const ctrl = {
    running: () => timer !== null,
    activeElement() {
      if (usingWs && player.isActive()) return player.activeElement();
      if (els.img && !els.img.hidden) return els.img;
      return null;
    },
    start() {
      const src = source();
      if (!src) return;
      if (src.vendor && !supportsLive(src.vendor)) {
        if (els.status) els.status.textContent = `Hãng ${src.vendor} chỉ hỗ trợ Snapshot (không hỗ trợ xem trực tiếp).`;
        return;
      }
      ctrl.stop();
      if (els.start) els.start.hidden = true;
      if (els.extend) els.extend.hidden = false;
      if (els.stop) els.stop.hidden = false;
      deadline = Date.now() + SESSION_MS;
      timer = setInterval(tick, 1000);
      tick();

      const canWs = Boolean(els.video) && (!src.vendor || supportsLiveWs(src.vendor));
      if (canWs) {
        usingWs = true;
        player.start({
          id: src.id,
          channel: src.channel ?? 0,
          stream: currentStream,
          mode: fastMode ? 'raw' : 'fmp4',
        });
      } else {
        startMjpegFallback();
      }
    },
    extend() {
      if (!timer || !source()) return;
      deadline = Date.now() + SESSION_MS;
      if (usingWs && player.isActive()) {
        player.extend();
      } else if (els.img) {
        els.img.src = liveUrl();
      }
      tick();
    },
    stop() {
      clearInterval(timer); timer = null;
      clearTimeout(hideTimer); hideTimer = null;
      usingWs = false;
      lastMeta = null;
      lastStats = null;
      player.stop();
      showWsToolbar(false);
      if (els.img) {
        // Explicit 1x1 GIF swap before removing src forces WebKit/Safari to abort multipart socket immediately
        els.img.src = TRANSPARENT_GIF;
        els.img.removeAttribute('src');
        els.img.hidden = true;
      }
      [els.shell, els.video, els.canvas, els.img].forEach(el => {
        if (!el) return;
        el.classList.remove('is-pseudo-fullscreen');
        el.closest?.('.detail-preview')?.classList.remove('has-pseudo-fullscreen');
      });
      if (els.start) els.start.hidden = false;
      if (els.extend) els.extend.hidden = true;
      if (els.stop) els.stop.hidden = true;
      if (els.status) els.status.textContent = '';
    },
  };

  els.start?.addEventListener('click', () => ctrl.start());
  els.extend?.addEventListener('click', () => ctrl.extend());
  els.stop?.addEventListener('click', () => ctrl.stop());
  els.fullscreen?.addEventListener('click', toggleFullscreen);

  els.quality?.addEventListener('click', () => {
    if (!usingWs || !player.isActive()) return;
    currentStream = currentStream === 1 ? 0 : 1;
    lastStats = null;
    updateQualityBtn();
    player.switchStream(currentStream);
    tick();
  });

  els.mute?.addEventListener('click', () => {
    player.setMuted(!player.isMuted());
    updateMuteBtn();
  });

  els.fast?.addEventListener('click', () => {
    if (!supportsWebCodecs()) return;
    fastMode = !fastMode;
    updateFastBtn();
    if (ctrl.running()) ctrl.start();
  });

  document.addEventListener('visibilitychange', () => {
    if (!timer) return;
    if (document.hidden) {
      hideTimer = setTimeout(() => ctrl.stop(), 30000);
    } else {
      clearTimeout(hideTimer);
      hideTimer = null;
      if (usingWs && player.isActive()) player.catchup();
    }
  });

  return ctrl;
}
