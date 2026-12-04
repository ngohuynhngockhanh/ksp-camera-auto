/**
 * LivePreview: owns one /api/live MJPEG stream with 5m timer, visibility auto-stop,
 * iOS CSS pseudo-fullscreen fallback, 1x1 transparent GIF teardown, and vendor capability gating.
 */
import { buildApiUrl } from '../core/url.js';

const TRANSPARENT_GIF = 'data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7';
export const LIVE_VENDORS = new Set(['dahua', 'tiandy']);

export function supportsLiveMjpeg(vendor) {
  return LIVE_VENDORS.has(String(vendor || '').toLowerCase());
}

export function createLivePreview(els, source) {
  const SESSION_MS = 5 * 60 * 1000;
  let timer = null;
  let hideTimer = null;
  let deadline = 0;

  function liveUrl() {
    const src = source();
    return buildApiUrl('api/live', { id: src.id, channel: src.channel ?? 0, fps: 6, _r: Date.now() });
  }

  function tick() {
    const left = Math.max(0, Math.round((deadline - Date.now()) / 1000));
    if (left <= 0) { ctrl.stop(); return; }
    if (els.status) {
      els.status.textContent = `Đang phát • còn ${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
    }
  }

  function toggleFullscreen() {
    const host = els.shell || els.img?.parentElement;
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
    start() {
      const src = source();
      if (!src) return;
      if (src.vendor && !supportsLiveMjpeg(src.vendor)) {
        if (els.status) els.status.textContent = `Hãng ${src.vendor} chỉ hỗ trợ Snapshot (không hỗ trợ live MJPEG).`;
        return;
      }
      ctrl.stop();
      if (els.img) {
        els.img.src = liveUrl();
        els.img.hidden = false;
      }
      if (els.start) els.start.hidden = true;
      if (els.extend) els.extend.hidden = false;
      if (els.stop) els.stop.hidden = false;
      deadline = Date.now() + SESSION_MS;
      timer = setInterval(tick, 1000);
      tick();
    },
    extend() {
      if (!timer || !source()) return;
      deadline = Date.now() + SESSION_MS;
      if (els.img) els.img.src = liveUrl();
      tick();
    },
    stop() {
      clearInterval(timer); timer = null;
      clearTimeout(hideTimer); hideTimer = null;
      if (els.img) {
        // Explicit 1x1 GIF swap before removing src forces WebKit/Safari to abort multipart socket immediately
        els.img.src = TRANSPARENT_GIF;
        els.img.removeAttribute('src');
        els.img.hidden = true;
      }
      if (els.shell) els.shell.classList.remove('is-pseudo-fullscreen');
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

  document.addEventListener('visibilitychange', () => {
    if (!timer) return;
    if (document.hidden) hideTimer = setTimeout(() => ctrl.stop(), 30000);
    else { clearTimeout(hideTimer); hideTimer = null; }
  });

  return ctrl;
}
