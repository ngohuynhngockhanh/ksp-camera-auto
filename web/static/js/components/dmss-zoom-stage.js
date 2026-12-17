/**
 * InutDMSSZoomStage — True 1x–8x e-PTZ pinch/wheel zoom, inertial pan,
 * mini-radar HUD, auto-HD stream switch threshold (>1.5x), and YouTube-style
 * replay gestures (double-tap ±10s, hold 2x, hold+scrub ruler).
 *
 * Ported & adapted for ksp-camera-auto as a clean ES module (also exposes
 * window.InutDMSSZoomStage for compatibility).
 *
 * GPU hygiene: zero blur compositing on HUD/video cells so 1–35 Live Wall video
 * cells stay smooth on ARM / integrated GPUs.
 */

const STYLE_ID = 'dmss-zoom-stage-style';
const SKIP_SELECTOR = 'button, select, input, textarea, option, a, .dmss-no-gesture';

function clamp(v, min, max) {
  return v < min ? min : (v > max ? max : v);
}

function injectStylesOnce() {
  if (typeof document === 'undefined' || document.getElementById(STYLE_ID)) return;
  const style = document.createElement('style');
  style.id = STYLE_ID;
  style.textContent = [
    '.dmss-zoom-hud {',
    '  position: absolute;',
    '  top: 40px;',
    '  right: 10px;',
    '  z-index: 26;',
    '  display: flex;',
    '  flex-direction: column;',
    '  align-items: flex-end;',
    '  gap: 5px;',
    '  opacity: 0;',
    '  transform: translateY(-4px);',
    '  transition: opacity 0.16s ease, transform 0.16s ease;',
    '  pointer-events: none;',
    '  user-select: none;',
    '  -webkit-user-select: none;',
    '}',
    '.dmss-zoom-hud.is-visible {',
    '  opacity: 1;',
    '  transform: translateY(0);',
    '}',
    '.dmss-mini-radar {',
    '  position: relative;',
    '  width: 72px;',
    '  height: 41px;',
    '  border-radius: 5px;',
    '  background: rgba(7, 15, 28, 0.86);',
    '  border: 1px solid rgba(148, 163, 184, 0.42);',
    '  box-shadow: 0 3px 10px rgba(0, 0, 0, 0.45);',
    '  overflow: hidden;',
    '}',
    '.dmss-mini-radar-viewport {',
    '  position: absolute;',
    '  left: 0;',
    '  top: 0;',
    '  width: 100%;',
    '  height: 100%;',
    '  border: 1.5px solid #38bdf8;',
    '  background: rgba(56, 189, 248, 0.24);',
    '  box-shadow: 0 0 0 1px rgba(2, 6, 23, 0.55) inset;',
    '  border-radius: 2px;',
    '  box-sizing: border-box;',
    '}',
    '.dmss-zoom-pill {',
    '  display: inline-flex;',
    '  align-items: center;',
    '  gap: 5px;',
    '  padding: 3px 6px 3px 8px;',
    '  border-radius: 999px;',
    '  background: rgba(7, 15, 28, 0.9);',
    '  border: 1px solid rgba(56, 189, 248, 0.52);',
    '  color: #f8fafc;',
    '  font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;',
    '  font-size: 11px;',
    '  font-weight: 700;',
    '  line-height: 1;',
    '  box-shadow: 0 3px 10px rgba(0, 0, 0, 0.42);',
    '}',
    '.dmss-zoom-val {',
    '  font-variant-numeric: tabular-nums;',
    '  color: #e0f2fe;',
    '}',
    '.dmss-zoom-hd-tag {',
    '  display: none;',
    '  padding: 1px 4px;',
    '  border-radius: 4px;',
    '  background: rgba(14, 165, 233, 0.28);',
    '  border: 1px solid rgba(56, 189, 248, 0.55);',
    '  color: #7dd3fc;',
    '  font-size: 9.5px;',
    '  font-weight: 800;',
    '  letter-spacing: 0.03em;',
    '}',
    '.dmss-zoom-hud.is-hd .dmss-zoom-hd-tag {',
    '  display: inline-block;',
    '}',
    '.dmss-zoom-sep {',
    '  opacity: 0.45;',
    '}',
    '.dmss-zoom-reset-btn {',
    '  pointer-events: auto;',
    '  appearance: none;',
    '  border: 1px solid rgba(255, 255, 255, 0.26);',
    '  background: rgba(56, 189, 248, 0.24);',
    '  color: #f8fafc;',
    '  border-radius: 999px;',
    '  padding: 2px 6px;',
    '  font-size: 10px;',
    '  font-weight: 800;',
    '  line-height: 1.1;',
    '  cursor: pointer;',
    '}',
    '.dmss-zoom-hud:not(.is-visible) .dmss-zoom-reset-btn {',
    '  pointer-events: none;',
    '}',
    '.dmss-zoom-reset-btn:active {',
    '  transform: scale(0.92);',
    '}',
    '.dmss-yt-arc-layer {',
    '  position: absolute;',
    '  inset: 0;',
    '  z-index: 28;',
    '  pointer-events: none;',
    '  overflow: hidden;',
    '  user-select: none;',
    '  -webkit-user-select: none;',
    '}',
    '.dmss-yt-arc {',
    '  position: absolute;',
    '  top: -12%;',
    '  bottom: -12%;',
    '  width: 48%;',
    '  display: flex;',
    '  align-items: center;',
    '  justify-content: center;',
    '  opacity: 0;',
    '  transition: opacity 0.16s ease;',
    '  background: radial-gradient(circle at center, rgba(56, 189, 248, 0.28) 0%, rgba(15, 23, 42, 0.76) 72%, rgba(15, 23, 42, 0.22) 100%);',
    '  border: 1px solid rgba(125, 211, 252, 0.28);',
    '  overflow: hidden;',
    '}',
    '.dmss-yt-arc.is-left {',
    '  left: -4%;',
    '  border-top-right-radius: 999px;',
    '  border-bottom-right-radius: 999px;',
    '}',
    '.dmss-yt-arc.is-right {',
    '  right: -4%;',
    '  border-top-left-radius: 999px;',
    '  border-bottom-left-radius: 999px;',
    '  background: radial-gradient(circle at center, rgba(251, 191, 36, 0.24) 0%, rgba(15, 23, 42, 0.76) 72%, rgba(15, 23, 42, 0.22) 100%);',
    '  border-color: rgba(253, 224, 71, 0.28);',
    '}',
    '.dmss-yt-arc.is-visible {',
    '  opacity: 1;',
    '}',
    '.dmss-yt-arc-ripple {',
    '  position: absolute;',
    '  width: 140px;',
    '  height: 140px;',
    '  margin-left: -70px;',
    '  margin-top: -70px;',
    '  border-radius: 50%;',
    '  background: rgba(255, 255, 255, 0.24);',
    '  transform: scale(0.25);',
    '  opacity: 0;',
    '}',
    '.dmss-yt-arc-ripple.is-animating {',
    '  animation: dmssYtRipple 0.52s cubic-bezier(0.22, 1, 0.36, 1) forwards;',
    '}',
    '@keyframes dmssYtRipple {',
    '  0% { transform: scale(0.25); opacity: 0.65; }',
    '  100% { transform: scale(2.4); opacity: 0; }',
    '}',
    '.dmss-yt-arc-badge {',
    '  position: relative;',
    '  z-index: 2;',
    '  display: flex;',
    '  flex-direction: column;',
    '  align-items: center;',
    '  gap: 6px;',
    '  color: #f8fafc;',
    '  font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;',
    '}',
    '.dmss-yt-arc-chevrons {',
    '  display: inline-flex;',
    '  align-items: center;',
    '  gap: 2px;',
    '}',
    '.dmss-yt-arc-chev {',
    '  width: 14px;',
    '  height: 14px;',
    '  opacity: 0.35;',
    '  animation: dmssYtChevPulse 0.6s ease-in-out infinite;',
    '}',
    '.dmss-yt-arc.is-left .dmss-yt-arc-chev:nth-child(3) { animation-delay: 0s; }',
    '.dmss-yt-arc.is-left .dmss-yt-arc-chev:nth-child(2) { animation-delay: 0.12s; }',
    '.dmss-yt-arc.is-left .dmss-yt-arc-chev:nth-child(1) { animation-delay: 0.24s; }',
    '.dmss-yt-arc.is-right .dmss-yt-arc-chev:nth-child(1) { animation-delay: 0s; }',
    '.dmss-yt-arc.is-right .dmss-yt-arc-chev:nth-child(2) { animation-delay: 0.12s; }',
    '.dmss-yt-arc.is-right .dmss-yt-arc-chev:nth-child(3) { animation-delay: 0.24s; }',
    '@keyframes dmssYtChevPulse {',
    '  0%, 100% { opacity: 0.32; transform: scale(0.92); }',
    '  50% { opacity: 1; transform: scale(1.08); }',
    '}',
    '.dmss-yt-arc-label {',
    '  padding: 3px 10px;',
    '  border-radius: 999px;',
    '  background: rgba(2, 6, 23, 0.85);',
    '  border: 1px solid rgba(255, 255, 255, 0.22);',
    '  font-size: 13px;',
    '  font-weight: 800;',
    '  font-variant-numeric: tabular-nums;',
    '  letter-spacing: 0.02em;',
    '}',
    '.dmss-yt-speed-pill {',
    '  position: absolute;',
    '  top: 14px;',
    '  left: 50%;',
    '  transform: translate(-50%, -6px);',
    '  z-index: 29;',
    '  display: inline-flex;',
    '  align-items: center;',
    '  gap: 6px;',
    '  padding: 6px 13px;',
    '  border-radius: 999px;',
    '  background: rgba(7, 15, 28, 0.92);',
    '  border: 1px solid rgba(56, 189, 248, 0.55);',
    '  color: #f8fafc;',
    '  font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;',
    '  font-size: 12px;',
    '  font-weight: 700;',
    '  line-height: 1.2;',
    '  white-space: nowrap;',
    '  max-width: calc(100% - 24px);',
    '  overflow: hidden;',
    '  text-overflow: ellipsis;',
    '  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.5);',
    '  opacity: 0;',
    '  visibility: hidden;',
    '  pointer-events: none;',
    '  transition: opacity 0.14s ease, transform 0.14s ease, visibility 0.14s ease;',
    '  user-select: none;',
    '  -webkit-user-select: none;',
    '}',
    '.dmss-yt-speed-pill.is-visible {',
    '  opacity: 1;',
    '  visibility: visible;',
    '  transform: translate(-50%, 0);',
    '}',
    '.dmss-yt-speed-icon {',
    '  width: 14px;',
    '  height: 14px;',
    '  flex: 0 0 auto;',
    '  color: #38bdf8;',
    '}',
    '.dmss-yt-scrub-overlay {',
    '  position: absolute;',
    '  inset: 0;',
    '  z-index: 30;',
    '  display: flex;',
    '  flex-direction: column;',
    '  justify-content: space-between;',
    '  align-items: center;',
    '  padding: 12px 14px;',
    '  box-sizing: border-box;',
    '  background: linear-gradient(180deg, rgba(2, 6, 23, 0.78) 0%, rgba(2, 6, 23, 0.24) 38%, rgba(2, 6, 23, 0.34) 62%, rgba(2, 6, 23, 0.88) 100%);',
    '  font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;',
    '  color: #f8fafc;',
    '  opacity: 0;',
    '  visibility: hidden;',
    '  pointer-events: none;',
    '  transition: opacity 0.12s ease, visibility 0.12s ease;',
    '  user-select: none;',
    '  -webkit-user-select: none;',
    '}',
    '.dmss-yt-scrub-overlay.is-visible {',
    '  opacity: 1;',
    '  visibility: visible;',
    '}',
    '.dmss-yt-scrub-cancel {',
    '  display: inline-flex;',
    '  align-items: center;',
    '  gap: 6px;',
    '  padding: 6px 13px;',
    '  border-radius: 999px;',
    '  background: rgba(15, 23, 42, 0.9);',
    '  border: 1px solid rgba(255, 255, 255, 0.24);',
    '  color: #e2e8f0;',
    '  font-size: 12px;',
    '  font-weight: 700;',
    '  box-shadow: 0 4px 14px rgba(0, 0, 0, 0.4);',
    '  transition: background 0.12s ease, border-color 0.12s ease, color 0.12s ease;',
    '}',
    '.dmss-yt-scrub-overlay.is-canceled .dmss-yt-scrub-cancel {',
    '  background: rgba(220, 38, 38, 0.92);',
    '  border-color: rgba(254, 202, 202, 0.85);',
    '  color: #ffffff;',
    '}',
    '.dmss-yt-scrub-cancel-icon {',
    '  width: 14px;',
    '  height: 14px;',
    '  flex: 0 0 auto;',
    '}',
    '.dmss-yt-scrub-bottom {',
    '  width: 100%;',
    '  max-width: 720px;',
    '  display: flex;',
    '  flex-direction: column;',
    '  align-items: center;',
    '  gap: 8px;',
    '}',
    '.dmss-yt-scrub-meta {',
    '  display: flex;',
    '  flex-direction: column;',
    '  align-items: center;',
    '  gap: 6px;',
    '}',
    '.dmss-yt-scrub-time {',
    '  font-size: clamp(22px, 4.2vw, 32px);',
    '  font-weight: 800;',
    '  line-height: 1.05;',
    '  font-variant-numeric: tabular-nums;',
    '  letter-spacing: 0.03em;',
    '  color: #f8fafc;',
    '  text-shadow: 0 2px 12px rgba(0, 0, 0, 0.75);',
    '}',
    '.dmss-yt-scrub-pills {',
    '  display: flex;',
    '  flex-wrap: wrap;',
    '  justify-content: center;',
    '  align-items: center;',
    '  gap: 6px;',
    '}',
    '.dmss-yt-scrub-pill {',
    '  display: inline-flex;',
    '  align-items: center;',
    '  padding: 3px 9px;',
    '  border-radius: 999px;',
    '  font-size: 11.5px;',
    '  font-weight: 700;',
    '  line-height: 1.25;',
    '  font-variant-numeric: tabular-nums;',
    '  border: 1px solid rgba(255, 255, 255, 0.22);',
    '  background: rgba(15, 23, 42, 0.88);',
    '  color: #cbd5e1;',
    '}',
    '.dmss-yt-scrub-delta.is-back {',
    '  background: rgba(6, 182, 212, 0.26);',
    '  border-color: rgba(34, 211, 238, 0.68);',
    '  color: #67e8f9;',
    '}',
    '.dmss-yt-scrub-delta.is-fwd {',
    '  background: rgba(245, 158, 11, 0.26);',
    '  border-color: rgba(251, 191, 36, 0.68);',
    '  color: #fde68a;',
    '}',
    '.dmss-yt-scrub-status.has-rec {',
    '  background: rgba(59, 130, 246, 0.28);',
    '  border-color: rgba(96, 165, 250, 0.68);',
    '  color: #bfdbfe;',
    '}',
    '.dmss-yt-scrub-precision.is-fine {',
    '  background: rgba(56, 189, 248, 0.3);',
    '  border-color: rgba(125, 211, 252, 0.85);',
    '  color: #e0f2fe;',
    '}',
    '.dmss-yt-scrub-ruler-box {',
    '  width: 100%;',
    '  border-radius: 12px;',
    '  background: rgba(7, 15, 28, 0.9);',
    '  border: 1px solid rgba(255, 255, 255, 0.18);',
    '  box-shadow: 0 8px 26px rgba(0, 0, 0, 0.5);',
    '  padding: 5px 8px;',
    '  box-sizing: border-box;',
    '}',
    '.dmss-yt-scrub-canvas {',
    '  display: block;',
    '  width: 100%;',
    '  height: 54px;',
    '}',
  ].join('\n');
  (document.head || document.documentElement).appendChild(style);
}

/**
 * Create a 1x–8x DMSS e-PTZ zoom & pan stage bound to `options.stageEl`.
 * @param {object} options
 */
export function createDMSSZoomStage(options) {
  const global = typeof window !== 'undefined' ? window : globalThis;
  const opts = Object.assign({}, options || {});
  const stageEl = opts.stageEl;
  if (!stageEl) {
    throw new Error('InutDMSSZoomStage.create requires stageEl');
  }

  const minScale = Number.isFinite(opts.minScale) && opts.minScale > 0 ? Number(opts.minScale) : 1;
  const maxScale = Number.isFinite(opts.maxScale) && opts.maxScale >= minScale ? Number(opts.maxScale) : 8;
  const doubleTapScales = Array.isArray(opts.doubleTapScales) && opts.doubleTapScales.length >= 2
    ? opts.doubleTapScales.slice()
    : [1, 2.5, 4.5];
  const hdThreshold = Number.isFinite(opts.hdThreshold) ? Number(opts.hdThreshold) : 1.5;
  const showBuiltInHUD = opts.showBuiltInHUD !== false;
  const seekStepSec = Number.isFinite(opts.seekStepSec) && opts.seekStepSec > 0 ? Number(opts.seekStepSec) : 10;
  const longPressMs = Number.isFinite(opts.longPressMs) && opts.longPressMs >= 80 ? Number(opts.longPressMs) : 260;

  let doubleClickZoom = opts.doubleClickZoom !== false;
  let wheelZoomRequiresModifier = Boolean(opts.wheelZoomRequiresModifier);
  let explicitRotated90 = null;

  function isReplayMode() {
    if (typeof opts.isReplayMode === 'function') return Boolean(opts.isReplayMode());
    return Boolean(opts.isReplayMode);
  }

  let scale = minScale;
  let tx = 0;
  let ty = 0;
  let wasAboveHD = scale > hdThreshold;

  // Active gesture & animation state
  let mode = 'none'; // 'none' | 'pan' | 'pinch' | 'tap-or-swipe' | 'doubletap-consumed' | 'hold-speed' | 'hold-scrub'
  let hadMultiTouch = false;
  let startLX = 0;
  let startLY = 0;
  let lastLX = 0;
  let lastLY = 0;
  let startTime = 0;
  let maxMoveDist = 0;
  let panLastX = 0;
  let panLastY = 0;

  let pinchStartDist = 1;
  let pinchStartScale = 1;
  let pinchWorldX = 0;
  let pinchWorldY = 0;

  let velSamples = [];
  let inertiaRafId = null;
  let transitionTimer = null;
  let singleTapTimer = null;
  let lastTap = { time: 0, lx: 0, ly: 0, side: null };
  let lastMouseTap = { time: 0, lx: 0, ly: 0, side: null };
  let suppressDblClickUntil = 0;
  let lastTouchTimestamp = 0;

  // YouTube-style replay gesture state
  let seekChainSide = null;
  let seekChainAccum = 0;
  let seekChainLastTime = 0;
  let seekChainTimer = null;
  let arcHideTimer = null;

  let longPressTimer = null;
  let holdAnchorLX = 0;
  let holdAnchorLY = 0;
  let scrubLastLX = 0;
  let scrubTotalSec = 0;
  let scrubLastCanceled = false;

  let mouseDragging = false;
  let mouseDownActive = false;
  let mouseDragMoved = false;
  let mouseDownLX = 0;
  let mouseDownLY = 0;
  let mouseDownTime = 0;

  // Enforce native touch/scroll suppression on stage
  stageEl.style.touchAction = 'none';
  stageEl.style.overscrollBehavior = 'none';
  if (typeof global.getComputedStyle === 'function') {
    const pos = global.getComputedStyle(stageEl).position;
    if (pos === 'static') {
      stageEl.style.position = 'relative';
    }
  }

  if (typeof document !== 'undefined') {
    injectStylesOnce();
  }

  let hudEl = null;
  let hudValEl = null;
  let hudResetBtn = null;
  let radarEl = null;
  let radarViewportEl = null;

  if (showBuiltInHUD && typeof document !== 'undefined') {
    hudEl = document.createElement('div');
    hudEl.className = 'dmss-zoom-hud dmss-no-gesture';
    hudEl.setAttribute('aria-hidden', 'true');

    radarEl = document.createElement('div');
    radarEl.className = 'dmss-mini-radar';
    radarViewportEl = document.createElement('div');
    radarViewportEl.className = 'dmss-mini-radar-viewport';
    radarEl.appendChild(radarViewportEl);

    const pillEl = document.createElement('div');
    pillEl.className = 'dmss-zoom-pill';

    hudValEl = document.createElement('span');
    hudValEl.className = 'dmss-zoom-val';
    hudValEl.textContent = '1.0×';

    const hdTagEl = document.createElement('span');
    hdTagEl.className = 'dmss-zoom-hd-tag';
    hdTagEl.textContent = 'HD';

    const sepEl = document.createElement('span');
    sepEl.className = 'dmss-zoom-sep';
    sepEl.textContent = '·';

    hudResetBtn = document.createElement('button');
    hudResetBtn.type = 'button';
    hudResetBtn.className = 'dmss-zoom-reset-btn dmss-no-gesture';
    hudResetBtn.title = 'Đặt lại 1×';
    hudResetBtn.textContent = '1×';
    hudResetBtn.addEventListener('click', onResetBtnClick);

    pillEl.appendChild(hudValEl);
    pillEl.appendChild(hdTagEl);
    pillEl.appendChild(sepEl);
    pillEl.appendChild(hudResetBtn);

    hudEl.appendChild(radarEl);
    hudEl.appendChild(pillEl);
    stageEl.appendChild(hudEl);
  }

  function onResetBtnClick(e) {
    e.preventDefault();
    e.stopPropagation();
    reset(true);
  }

  function getMedia() {
    if (typeof opts.getMediaEl === 'function') {
      const el = opts.getMediaEl();
      if (el) return el;
    }
    if (opts.mediaEl) return opts.mediaEl;
    const candidates = stageEl.querySelectorAll('video, canvas, img');
    for (let i = 0; i < candidates.length; i++) {
      if (!candidates[i].hidden) return candidates[i];
    }
    return candidates[0] || null;
  }

  function isRotated90() {
    if (explicitRotated90 !== null) return explicitRotated90;
    if (typeof opts.isRotated90 === 'function') return Boolean(opts.isRotated90());
    return Boolean(opts.isRotated90);
  }

  function isSkippedTarget(target) {
    if (!target || typeof target.closest !== 'function') return false;
    return Boolean(target.closest(SKIP_SELECTOR));
  }

  function getStageBounds() {
    const rect = stageEl.getBoundingClientRect();
    const rot = isRotated90();
    const W = stageEl.clientWidth || (rot ? rect.height : rect.width) || 1;
    const H = stageEl.clientHeight || (rot ? rect.width : rect.height) || 1;
    return { rect, rot, W, H };
  }

  function screenToStageLocal(clientX, clientY) {
    const { rect, rot, W, H } = getStageBounds();
    if (!rot) {
      return {
        lx: clientX - rect.left,
        ly: clientY - rect.top,
        W,
        H,
      };
    }
    return {
      lx: clientY - rect.top,
      ly: rect.right - clientX,
      W,
      H,
    };
  }

  function getContentBox(W, H) {
    const media = getMedia();
    let natW = 16;
    let natH = 9;
    if (media) {
      if (media.videoWidth && media.videoHeight) {
        natW = media.videoWidth;
        natH = media.videoHeight;
      } else if (media.naturalWidth && media.naturalHeight) {
        natW = media.naturalWidth;
        natH = media.naturalHeight;
      } else if (media.width && media.height && media.tagName === 'CANVAS') {
        natW = media.width;
        natH = media.height;
      }
    }
    const mediaAspect = natW / natH;
    const stageAspect = W / H;
    let vx0 = 0;
    let vy0 = 0;
    let vw = W;
    let vh = H;
    if (mediaAspect > stageAspect) {
      vw = W;
      vh = W / mediaAspect;
      vx0 = 0;
      vy0 = (H - vh) / 2;
    } else {
      vh = H;
      vw = H * mediaAspect;
      vx0 = (W - vw) / 2;
      vy0 = 0;
    }
    return { vx0, vy0, vw, vh, natW, natH };
  }

  function computeClamped(s, rawTx, rawTy) {
    const { W, H } = getStageBounds();
    const box = getContentBox(W, H);
    if (s <= 1.001) {
      return {
        scale: 1,
        tx: 0,
        ty: 0,
        clampedX: false,
        clampedY: false,
        W,
        H,
        box,
      };
    }

    const scaledW = s * box.vw;
    const scaledH = s * box.vh;
    let nextTx;
    let nextTy;
    let clampedX = false;
    let clampedY = false;

    if (scaledW <= W) {
      nextTx = (W - scaledW) / 2 - s * box.vx0;
      clampedX = true;
    } else {
      const minTx = W - s * (box.vx0 + box.vw);
      const maxTx = -s * box.vx0;
      nextTx = clamp(rawTx, minTx, maxTx);
      clampedX = nextTx !== rawTx;
    }

    if (scaledH <= H) {
      nextTy = (H - scaledH) / 2 - s * box.vy0;
      clampedY = true;
    } else {
      const minTy = H - s * (box.vy0 + box.vh);
      const maxTy = -s * box.vy0;
      nextTy = clamp(rawTy, minTy, maxTy);
      clampedY = nextTy !== rawTy;
    }

    return {
      scale: s,
      tx: nextTx,
      ty: nextTy,
      clampedX,
      clampedY,
      W,
      H,
      box,
    };
  }

  function updateBuiltInHUD(W, H, box) {
    if (!hudEl) return;
    const visible = scale > 1.01;
    hudEl.classList.toggle('is-visible', visible);
    hudEl.classList.toggle('is-hd', scale > hdThreshold);
    if (!visible) return;

    if (hudValEl) {
      hudValEl.textContent = scale.toFixed(1) + '×';
    }
    if (radarEl && box.natW > 0 && box.natH > 0) {
      const radarW = W < 220 ? 52 : 72;
      const radarH = Math.round(clamp(radarW / (box.natW / box.natH), 24, 68));
      radarEl.style.width = radarW + 'px';
      radarEl.style.height = radarH + 'px';
    }
    if (radarViewportEl && box.vw > 0 && box.vh > 0) {
      const mx0 = (0 - tx) / scale;
      const mx1 = (W - tx) / scale;
      const my0 = (0 - ty) / scale;
      const my1 = (H - ty) / scale;

      const nx0 = clamp((mx0 - box.vx0) / box.vw, 0, 1);
      const nx1 = clamp((mx1 - box.vx0) / box.vw, 0, 1);
      const ny0 = clamp((my0 - box.vy0) / box.vh, 0, 1);
      const ny1 = clamp((my1 - box.vy0) / box.vh, 0, 1);

      radarViewportEl.style.left = (nx0 * 100).toFixed(2) + '%';
      radarViewportEl.style.top = (ny0 * 100).toFixed(2) + '%';
      radarViewportEl.style.width = Math.max(4, (nx1 - nx0) * 100).toFixed(2) + '%';
      radarViewportEl.style.height = Math.max(4, (ny1 - ny0) * 100).toFixed(2) + '%';
    }
  }

  function notifyScaleChanges(prevScale) {
    if (Math.abs(scale - prevScale) > 0.0005 && typeof opts.onZoomChange === 'function') {
      opts.onZoomChange(scale, getState());
    }
    const nowAboveHD = scale > hdThreshold;
    if (nowAboveHD !== wasAboveHD) {
      wasAboveHD = nowAboveHD;
      if (typeof opts.onHDThreshold === 'function') {
        opts.onHDThreshold(nowAboveHD, scale);
      }
    }
  }

  function clearTransition() {
    if (transitionTimer) {
      clearTimeout(transitionTimer);
      transitionTimer = null;
    }
    const media = getMedia();
    if (media) {
      media.style.transition = 'none';
    }
  }

  function stopInertia() {
    if (inertiaRafId !== null) {
      cancelAnimationFrame(inertiaRafId);
      inertiaRafId = null;
    }
  }

  function cancelSingleTapTimer() {
    if (singleTapTimer !== null) {
      clearTimeout(singleTapTimer);
      singleTapTimer = null;
    }
  }

  function cancelLongPressTimer() {
    if (longPressTimer !== null) {
      clearTimeout(longPressTimer);
      longPressTimer = null;
    }
  }

  function clearSeekChain() {
    if (seekChainTimer !== null) {
      clearTimeout(seekChainTimer);
      seekChainTimer = null;
    }
    seekChainSide = null;
    seekChainAccum = 0;
    seekChainLastTime = 0;
  }

  function formatClockSec(sec, showSeconds) {
    const s = ((Math.round(sec) % 86400) + 86400) % 86400;
    const hh = Math.floor(s / 3600);
    const mm = Math.floor((s % 3600) / 60);
    const ss = s % 60;
    const pad = (n) => (n < 10 ? '0' + n : String(n));
    return showSeconds ? (pad(hh) + ':' + pad(mm) + ':' + pad(ss)) : (pad(hh) + ':' + pad(mm));
  }

  // YouTube-style overlay elements (created lazily when replay gestures trigger)
  let arcLayerEl = null;
  let arcLeftEl = null;
  let arcLeftRippleEl = null;
  let arcLeftLabelEl = null;
  let arcRightEl = null;
  let arcRightRippleEl = null;
  let arcRightLabelEl = null;
  let speedPillEl = null;
  let scrubOverlayEl = null;
  let scrubCancelTextEl = null;
  let scrubTimeEl = null;
  let scrubDeltaEl = null;
  let scrubStatusEl = null;
  let scrubPrecisionEl = null;
  let scrubCanvasEl = null;

  const SVG_NS = 'http://www.w3.org/2000/svg';
  function createSvgNode(tag, attrs) {
    const el = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      const keys = Object.keys(attrs);
      for (let i = 0; i < keys.length; i++) {
        el.setAttribute(keys[i], attrs[keys[i]]);
      }
    }
    return el;
  }

  function appendChevronIcons(container, dir, count) {
    const pts = dir === 'left' ? '15 18 9 12 15 6' : '9 18 15 12 9 6';
    for (let i = 0; i < count; i++) {
      const svg = createSvgNode('svg', {
        class: 'dmss-yt-arc-chev',
        viewBox: '0 0 24 24',
        fill: 'none',
        stroke: 'currentColor',
        'stroke-width': '2.6',
        'stroke-linecap': 'round',
        'stroke-linejoin': 'round',
      });
      svg.appendChild(createSvgNode('polyline', { points: pts }));
      container.appendChild(svg);
    }
  }

  function ensureArcOverlay() {
    if (arcLayerEl || typeof document === 'undefined') return;
    arcLayerEl = document.createElement('div');
    arcLayerEl.className = 'dmss-yt-arc-layer dmss-no-gesture';
    arcLayerEl.setAttribute('aria-hidden', 'true');

    function createArcSide(side) {
      const arc = document.createElement('div');
      arc.className = 'dmss-yt-arc ' + (side === 'left' ? 'is-left' : 'is-right');

      const ripple = document.createElement('div');
      ripple.className = 'dmss-yt-arc-ripple';

      const badge = document.createElement('div');
      badge.className = 'dmss-yt-arc-badge';

      const chevs = document.createElement('div');
      chevs.className = 'dmss-yt-arc-chevrons';
      appendChevronIcons(chevs, side, 3);

      const label = document.createElement('div');
      label.className = 'dmss-yt-arc-label';
      label.textContent = side === 'left' ? ('-' + seekStepSec + 's') : ('+' + seekStepSec + 's');

      badge.appendChild(chevs);
      badge.appendChild(label);
      arc.appendChild(ripple);
      arc.appendChild(badge);
      arcLayerEl.appendChild(arc);
      return { arc, ripple, label };
    }

    const left = createArcSide('left');
    arcLeftEl = left.arc;
    arcLeftRippleEl = left.ripple;
    arcLeftLabelEl = left.label;

    const right = createArcSide('right');
    arcRightEl = right.arc;
    arcRightRippleEl = right.ripple;
    arcRightLabelEl = right.label;

    stageEl.appendChild(arcLayerEl);
  }

  function showArcOverlay(side, accumSec, lx, ly, W, H) {
    if (typeof document === 'undefined') return;
    ensureArcOverlay();
    if (!arcLayerEl) return;
    if (arcHideTimer !== null) {
      clearTimeout(arcHideTimer);
      arcHideTimer = null;
    }

    const isLeft = side === 'left';
    const activeArc = isLeft ? arcLeftEl : arcRightEl;
    const otherArc = isLeft ? arcRightEl : arcLeftEl;
    const rippleEl = isLeft ? arcLeftRippleEl : arcRightRippleEl;
    const labelEl = isLeft ? arcLeftLabelEl : arcRightLabelEl;

    if (otherArc) otherArc.classList.remove('is-visible');
    if (labelEl) {
      const rounded = Math.round(accumSec);
      labelEl.textContent = (rounded > 0 ? '+' : '') + rounded + 's';
    }
    if (rippleEl) {
      const arcLeftPx = isLeft ? (-0.04 * W) : (0.56 * W);
      const arcTopPx = -0.12 * H;
      rippleEl.style.left = Math.round(lx - arcLeftPx) + 'px';
      rippleEl.style.top = Math.round(ly - arcTopPx) + 'px';
      rippleEl.classList.remove('is-animating');
      void rippleEl.offsetWidth;
      rippleEl.classList.add('is-animating');
    }
    if (activeArc) activeArc.classList.add('is-visible');

    arcHideTimer = setTimeout(() => {
      arcHideTimer = null;
      hideArcOverlay();
    }, 700);
  }

  function hideArcOverlay() {
    if (arcHideTimer !== null) {
      clearTimeout(arcHideTimer);
      arcHideTimer = null;
    }
    if (arcLeftEl) arcLeftEl.classList.remove('is-visible');
    if (arcRightEl) arcRightEl.classList.remove('is-visible');
  }

  function ensureSpeedPill() {
    if (speedPillEl || typeof document === 'undefined') return;
    speedPillEl = document.createElement('div');
    speedPillEl.className = 'dmss-yt-speed-pill dmss-no-gesture';
    speedPillEl.setAttribute('aria-hidden', 'true');
    const speedSvg = createSvgNode('svg', {
      class: 'dmss-yt-speed-icon',
      viewBox: '0 0 16 16',
      fill: 'none',
      stroke: 'currentColor',
      'stroke-width': '2',
      'stroke-linecap': 'round',
      'stroke-linejoin': 'round',
    });
    speedSvg.appendChild(createSvgNode('polyline', { points: '3 12 7 8 3 4' }));
    speedSvg.appendChild(createSvgNode('polyline', { points: '8.5 12 12.5 8 8.5 4' }));
    const speedLabel = document.createElement('span');
    speedLabel.textContent = '2× Đang tua nhanh · Kéo trái/phải để tua thước';
    speedPillEl.appendChild(speedSvg);
    speedPillEl.appendChild(speedLabel);
    stageEl.appendChild(speedPillEl);
  }

  function showSpeedPill() {
    if (typeof document === 'undefined') return;
    ensureSpeedPill();
    if (speedPillEl) speedPillEl.classList.add('is-visible');
  }

  function hideSpeedPill() {
    if (speedPillEl) speedPillEl.classList.remove('is-visible');
  }

  function ensureScrubOverlay() {
    if (scrubOverlayEl || typeof document === 'undefined') return;
    scrubOverlayEl = document.createElement('div');
    scrubOverlayEl.className = 'dmss-yt-scrub-overlay dmss-no-gesture';
    scrubOverlayEl.setAttribute('aria-hidden', 'true');

    const cancelBar = document.createElement('div');
    cancelBar.className = 'dmss-yt-scrub-cancel';
    const cancelSvg = createSvgNode('svg', {
      class: 'dmss-yt-scrub-cancel-icon',
      viewBox: '0 0 16 16',
      fill: 'none',
      stroke: 'currentColor',
      'stroke-width': '2',
      'stroke-linecap': 'round',
    });
    cancelSvg.appendChild(createSvgNode('line', { x1: '4', y1: '4', x2: '12', y2: '12' }));
    cancelSvg.appendChild(createSvgNode('line', { x1: '12', y1: '4', x2: '4', y2: '12' }));
    cancelBar.appendChild(cancelSvg);
    scrubCancelTextEl = document.createElement('span');
    scrubCancelTextEl.textContent = 'Kéo lên để hủy';
    cancelBar.appendChild(scrubCancelTextEl);

    const bottom = document.createElement('div');
    bottom.className = 'dmss-yt-scrub-bottom';

    const meta = document.createElement('div');
    meta.className = 'dmss-yt-scrub-meta';

    scrubTimeEl = document.createElement('div');
    scrubTimeEl.className = 'dmss-yt-scrub-time';
    scrubTimeEl.textContent = '00:00:00';

    const pills = document.createElement('div');
    pills.className = 'dmss-yt-scrub-pills';

    scrubDeltaEl = document.createElement('span');
    scrubDeltaEl.className = 'dmss-yt-scrub-pill dmss-yt-scrub-delta';
    scrubDeltaEl.textContent = '00:00';

    scrubStatusEl = document.createElement('span');
    scrubStatusEl.className = 'dmss-yt-scrub-pill dmss-yt-scrub-status';
    scrubStatusEl.textContent = 'Khoảng trống';

    scrubPrecisionEl = document.createElement('span');
    scrubPrecisionEl.className = 'dmss-yt-scrub-pill dmss-yt-scrub-precision';
    scrubPrecisionEl.textContent = 'Tua chuẩn · Kéo xuống chỉnh từng giây';

    pills.appendChild(scrubDeltaEl);
    pills.appendChild(scrubStatusEl);
    pills.appendChild(scrubPrecisionEl);

    meta.appendChild(scrubTimeEl);
    meta.appendChild(pills);

    const rulerBox = document.createElement('div');
    rulerBox.className = 'dmss-yt-scrub-ruler-box';

    scrubCanvasEl = document.createElement('canvas');
    scrubCanvasEl.className = 'dmss-yt-scrub-canvas';
    rulerBox.appendChild(scrubCanvasEl);

    bottom.appendChild(meta);
    bottom.appendChild(rulerBox);

    scrubOverlayEl.appendChild(cancelBar);
    scrubOverlayEl.appendChild(bottom);
    stageEl.appendChild(scrubOverlayEl);
  }

  function drawScrubCanvas(data) {
    if (!scrubCanvasEl || typeof scrubCanvasEl.getContext !== 'function') return;
    const ctx = scrubCanvasEl.getContext('2d');
    if (!ctx) return;

    const stageW = getStageBounds().W;
    const cssW = scrubCanvasEl.clientWidth || Math.max(240, stageW - 44);
    const cssH = scrubCanvasEl.clientHeight || 54;
    const dpr = Math.min(3, Math.max(1, global.devicePixelRatio || 1));
    const targetW = Math.max(1, Math.round(cssW * dpr));
    const targetH = Math.max(1, Math.round(cssH * dpr));
    if (scrubCanvasEl.width !== targetW) scrubCanvasEl.width = targetW;
    if (scrubCanvasEl.height !== targetH) scrubCanvasEl.height = targetH;

    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, cssW, cssH);

    const curSec = Number.isFinite(data.curSec) ? Number(data.curSec) : 0;
    const span = Math.max(30, Number.isFinite(data.spanSec) ? Number(data.spanSec) : (data.sensitivity === 'fine' ? 180 : 900));
    const winStart = curSec - span / 2;
    const winEnd = curSec + span / 2;
    const secToX = (s) => ((s - winStart) / span) * cssW;

    const trackY = 26;
    const trackH = 12;

    ctx.fillStyle = 'rgba(148, 163, 184, 0.16)';
    ctx.fillRect(0, trackY, cssW, trackH);

    const segments = Array.isArray(data.segments) ? data.segments : [];
    ctx.fillStyle = 'rgba(56, 189, 248, 0.72)';
    for (let i = 0; i < segments.length; i++) {
      const seg = segments[i];
      if (!seg) continue;
      const s0 = Number.isFinite(seg.startSec) ? Number(seg.startSec) : (Number.isFinite(seg.start) ? Number(seg.start) : NaN);
      const s1 = Number.isFinite(seg.endSec) ? Number(seg.endSec) : (Number.isFinite(seg.end) ? Number(seg.end) : NaN);
      if (!Number.isFinite(s0) || !Number.isFinite(s1) || s1 <= winStart || s0 >= winEnd) continue;
      const x0 = clamp(secToX(s0), 0, cssW);
      const x1 = clamp(secToX(s1), 0, cssW);
      if (x1 > x0) {
        ctx.fillRect(x0, trackY, Math.max(1.5, x1 - x0), trackH);
      }
    }

    const cutS = Number.isFinite(data.cutStartSec) ? Number(data.cutStartSec) : NaN;
    const cutE = Number.isFinite(data.cutEndSec) ? Number(data.cutEndSec) : NaN;
    if (Number.isFinite(cutS) && Number.isFinite(cutE) && cutE > cutS && cutE >= winStart && cutS <= winEnd) {
      const bx0 = clamp(secToX(cutS), 0, cssW);
      const bx1 = clamp(secToX(cutE), 0, cssW);
      if (bx1 > bx0) {
        ctx.fillStyle = 'rgba(34, 197, 94, 0.22)';
        ctx.fillRect(bx0, trackY - 2, bx1 - bx0, trackH + 4);
      }
      const rawStartX = secToX(cutS);
      if (rawStartX >= -2 && rawStartX <= cssW + 2) {
        ctx.fillStyle = '#22c55e';
        ctx.fillRect(rawStartX - 1.5, trackY - 4, 3, trackH + 8);
        ctx.fillRect(rawStartX - 1.5, trackY - 4, 6, 2);
        ctx.fillRect(rawStartX - 1.5, trackY + trackH + 2, 6, 2);
      }
      const rawEndX = secToX(cutE);
      if (rawEndX >= -2 && rawEndX <= cssW + 2) {
        ctx.fillStyle = '#eab308';
        ctx.fillRect(rawEndX - 1.5, trackY - 4, 3, trackH + 8);
        ctx.fillRect(rawEndX - 4.5, trackY - 4, 6, 2);
        ctx.fillRect(rawEndX - 4.5, trackY + trackH + 2, 6, 2);
      }
    }

    let minorStep = 30;
    let majorStep = 180;
    let showSecs = false;
    if (span <= 240) {
      minorStep = 5;
      majorStep = 30;
      showSecs = true;
    } else if (span <= 720) {
      minorStep = 15;
      majorStep = 60;
    } else if (span > 1800) {
      minorStep = 60;
      majorStep = 300;
    }

    const firstTick = Math.ceil(winStart / minorStep) * minorStep;
    ctx.font = '600 10px system-ui, -apple-system, "Segoe UI", Roboto, sans-serif';
    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';

    for (let t = firstTick; t <= winEnd; t += minorStep) {
      const x = secToX(t);
      const rem = Math.abs(t % majorStep);
      const isMajor = rem < 0.001 || Math.abs(rem - majorStep) < 0.001;
      if (isMajor) {
        ctx.fillStyle = 'rgba(226, 232, 240, 0.72)';
        ctx.fillRect(x - 0.5, 13, 1, 11);
        if (x >= 26 && x <= cssW - 26) {
          ctx.fillStyle = 'rgba(226, 232, 240, 0.88)';
          ctx.fillText(formatClockSec(t, showSecs), x, 2);
        }
      } else {
        ctx.fillStyle = 'rgba(203, 213, 225, 0.34)';
        ctx.fillRect(x - 0.5, 18, 1, 6);
      }
    }

    const midX = cssW / 2;
    ctx.save();
    ctx.shadowColor = 'rgba(239, 68, 68, 0.9)';
    ctx.shadowBlur = 8;
    ctx.fillStyle = '#ef4444';
    ctx.fillRect(midX - 1, 4, 2, cssH - 8);
    ctx.beginPath();
    ctx.arc(midX, 5, 3, 0, Math.PI * 2);
    ctx.fill();
    ctx.restore();
  }

  function updateScrubOverlay(data) {
    if (typeof document === 'undefined') return;
    ensureScrubOverlay();
    if (!scrubOverlayEl) return;
    const d = data || {};
    const canceled = Boolean(d.canceled);
    const isFine = d.sensitivity === 'fine';
    const hasRec = Boolean(d.hasRecording);
    const deltaSign = Number(d.deltaSign) || 0;

    scrubOverlayEl.classList.add('is-visible');
    scrubOverlayEl.classList.toggle('is-canceled', canceled);

    if (scrubCancelTextEl) {
      scrubCancelTextEl.textContent = canceled ? 'Thả tay để hủy' : 'Kéo lên để hủy';
    }
    if (scrubTimeEl) {
      scrubTimeEl.textContent = d.timeText || formatClockSec(Number.isFinite(d.curSec) ? d.curSec : 0, true);
    }
    if (scrubDeltaEl) {
      scrubDeltaEl.textContent = d.deltaText || '00:00';
      scrubDeltaEl.classList.toggle('is-back', deltaSign < 0);
      scrubDeltaEl.classList.toggle('is-fwd', deltaSign > 0);
    }
    if (scrubStatusEl) {
      scrubStatusEl.textContent = d.statusText || (hasRec ? 'Có bản ghi' : 'Khoảng trống');
      scrubStatusEl.classList.toggle('has-rec', hasRec);
    }
    if (scrubPrecisionEl) {
      scrubPrecisionEl.classList.toggle('is-fine', isFine);
      scrubPrecisionEl.textContent = isFine
        ? 'Siêu mịn · Từng giây'
        : 'Tua chuẩn · Kéo xuống chỉnh từng giây';
    }

    drawScrubCanvas(d);
  }

  function hideScrubOverlay() {
    if (scrubOverlayEl) {
      scrubOverlayEl.classList.remove('is-visible');
      scrubOverlayEl.classList.remove('is-canceled');
    }
  }

  function getSeekSide(lx, W) {
    if (!isReplayMode() || scale > 1.05 || W <= 0) return null;
    if (lx < W * 0.30) return 'left';
    if (lx > W * 0.70) return 'right';
    return null;
  }

  function triggerDoubleTapSeek(side, lx, ly, W, H) {
    const deltaSec = side === 'left' ? -seekStepSec : seekStepSec;
    if (seekChainSide !== side) {
      seekChainSide = side;
      seekChainAccum = deltaSec;
    } else {
      seekChainAccum += deltaSec;
    }
    seekChainLastTime = performance.now();
    if (seekChainTimer !== null) clearTimeout(seekChainTimer);
    seekChainTimer = setTimeout(() => {
      seekChainTimer = null;
      seekChainSide = null;
      seekChainAccum = 0;
      seekChainLastTime = 0;
      hideArcOverlay();
    }, 700);

    showArcOverlay(side, seekChainAccum, lx, ly, W, H);
    if (typeof opts.onDoubleTapSeek === 'function') {
      opts.onDoubleTapSeek(deltaSec, seekChainAccum, side, lx, ly);
    }
  }

  function startLongPressTimer() {
    cancelLongPressTimer();
    if (!isReplayMode() || scale > 1.05) return;
    longPressTimer = setTimeout(() => {
      longPressTimer = null;
      if (!isReplayMode() || scale > 1.05) return;
      if (mode !== 'tap-or-swipe' && !mouseDownActive) return;
      cancelSingleTapTimer();
      clearSeekChain();
      hideArcOverlay();
      mode = 'hold-speed';
      holdAnchorLX = lastLX;
      holdAnchorLY = lastLY;
      showSpeedPill();
      if (typeof opts.onHoldSpeedStart === 'function') {
        opts.onHoldSpeedStart();
      }
    }, longPressMs);
  }

  function processHoldMove(lx, ly, W, H) {
    if (mode === 'hold-speed') {
      if (Math.abs(lx - holdAnchorLX) >= 12) {
        if (typeof opts.onHoldSpeedEnd === 'function') {
          opts.onHoldSpeedEnd();
        }
        hideSpeedPill();
        mode = 'hold-scrub';
        scrubLastLX = lx;
        scrubTotalSec = 0;
        scrubLastCanceled = false;
        if (typeof opts.onHoldScrubStart === 'function') {
          opts.onHoldScrubStart({ lx, ly, stageW: W, stageH: H });
        }
      }
      return true;
    }
    if (mode === 'hold-scrub') {
      const dy = ly - holdAnchorLY;
      const canceled = (ly <= Math.max(48, H * 0.16)) || (dy <= -72);
      const sensitivity = (!canceled && dy >= 46) ? 'fine' : 'normal';
      const secPerPx = (sensitivity === 'fine' ? 120 : 600) / Math.max(240, W);
      const stepDeltaSec = canceled ? 0 : (lx - scrubLastLX) * secPerPx;
      scrubLastLX = lx;
      if (!canceled) {
        scrubTotalSec += stepDeltaSec;
      }
      scrubLastCanceled = canceled;
      if (typeof opts.onHoldScrubMove === 'function') {
        opts.onHoldScrubMove({
          stepDeltaSec,
          totalDeltaSec: scrubTotalSec,
          sensitivity,
          canceled,
          lx,
          ly,
          stageW: W,
          stageH: H,
        });
      }
      return true;
    }
    return false;
  }

  function finishHoldGesture(isTouchCancel) {
    cancelLongPressTimer();
    if (mode === 'hold-speed') {
      hideSpeedPill();
      if (typeof opts.onHoldSpeedEnd === 'function') {
        opts.onHoldSpeedEnd();
      }
      mode = 'none';
      lastTap.time = 0;
      lastMouseTap.time = 0;
      return true;
    }
    if (mode === 'hold-scrub') {
      const finalCanceled = Boolean(scrubLastCanceled || isTouchCancel);
      hideSpeedPill();
      hideScrubOverlay();
      if (typeof opts.onHoldScrubEnd === 'function') {
        opts.onHoldScrubEnd({
          totalDeltaSec: scrubTotalSec,
          canceled: finalCanceled,
        });
      }
      mode = 'none';
      lastTap.time = 0;
      lastMouseTap.time = 0;
      return true;
    }
    return false;
  }

  function abortHoldAndSeekForPinch() {
    cancelLongPressTimer();
    clearSeekChain();
    hideArcOverlay();
    if (mode === 'hold-speed') {
      hideSpeedPill();
      if (typeof opts.onHoldSpeedEnd === 'function') {
        opts.onHoldSpeedEnd();
      }
    } else if (mode === 'hold-scrub') {
      hideSpeedPill();
      hideScrubOverlay();
      if (typeof opts.onHoldScrubEnd === 'function') {
        opts.onHoldScrubEnd({ totalDeltaSec: 0, canceled: true });
      }
    }
  }

  function applyClamped(nextScale, rawTx, rawTy, animate) {
    const prevScale = scale;
    const res = computeClamped(nextScale, rawTx, rawTy);
    scale = res.scale;
    tx = res.tx;
    ty = res.ty;

    const media = getMedia();
    if (media) {
      media.style.transformOrigin = '0 0';
      media.style.willChange = scale > 1.001 ? 'transform' : '';
      if (animate) {
        media.style.transition = 'transform 180ms cubic-bezier(0.22, 1, 0.36, 1)';
        if (transitionTimer) clearTimeout(transitionTimer);
        transitionTimer = setTimeout(() => {
          transitionTimer = null;
          const m = getMedia();
          if (m) m.style.transition = 'none';
        }, 190);
      } else {
        media.style.transition = 'none';
      }

      if (scale <= 1.001) {
        media.style.transform = '';
      } else {
        media.style.transform =
          'translate3d(' + tx.toFixed(2) + 'px, ' + ty.toFixed(2) + 'px, 0) scale(' + scale.toFixed(4) + ')';
      }
    }

    updateBuiltInHUD(res.W, res.H, res.box);
    notifyScaleChanges(prevScale);
    return res;
  }

  function setZoom(targetScale, focalLocalX, focalLocalY, animate) {
    stopInertia();
    const nextScale = clamp(Number(targetScale) || minScale, minScale, maxScale);
    const { W, H } = getStageBounds();

    if (nextScale <= 1.001) {
      applyClamped(1, 0, 0, Boolean(animate));
      return getState();
    }

    const fx = (focalLocalX !== undefined && Number.isFinite(focalLocalX)) ? Number(focalLocalX) : W / 2;
    const fy = (focalLocalY !== undefined && Number.isFinite(focalLocalY)) ? Number(focalLocalY) : H / 2;
    const wx = (fx - tx) / scale;
    const wy = (fy - ty) / scale;
    const nextTx = fx - nextScale * wx;
    const nextTy = fy - nextScale * wy;

    applyClamped(nextScale, nextTx, nextTy, Boolean(animate));
    return getState();
  }

  function zoomBy(factor, focalLocalX, focalLocalY, animate) {
    const f = Number(factor);
    if (!Number.isFinite(f) || f <= 0) return getState();
    return setZoom(scale * f, focalLocalX, focalLocalY, animate);
  }

  function reset(animate) {
    stopInertia();
    applyClamped(1, 0, 0, Boolean(animate));
    return getState();
  }

  function refreshBounds() {
    applyClamped(scale, tx, ty, false);
    return getState();
  }

  function setRotated90(bool) {
    if (bool === null || bool === undefined) {
      explicitRotated90 = null;
    } else {
      explicitRotated90 = Boolean(bool);
    }
    return refreshBounds();
  }

  function setOptions(partial) {
    if (!partial || typeof partial !== 'object') return;
    if (typeof partial.doubleClickZoom === 'boolean') doubleClickZoom = partial.doubleClickZoom;
    if (typeof partial.wheelZoomRequiresModifier === 'boolean') wheelZoomRequiresModifier = partial.wheelZoomRequiresModifier;
    if (typeof partial.onDoubleClick === 'function' || partial.onDoubleClick === null) opts.onDoubleClick = partial.onDoubleClick;
    if (typeof partial.onHDThreshold === 'function' || partial.onHDThreshold === null) opts.onHDThreshold = partial.onHDThreshold;
    if (typeof partial.onZoomChange === 'function' || partial.onZoomChange === null) opts.onZoomChange = partial.onZoomChange;
  }

  function getScale() {
    return scale;
  }

  function getState() {
    const { W, H, rot } = getStageBounds();
    const box = getContentBox(W, H);
    return {
      scale,
      minScale,
      maxScale,
      tx,
      ty,
      rotated90: rot,
      width: W,
      height: H,
      contentBox: {
        vx0: box.vx0,
        vy0: box.vy0,
        vw: box.vw,
        vh: box.vh,
      },
      isHD: scale > hdThreshold,
    };
  }

  function nextDoubleTapScale() {
    for (let i = 0; i < doubleTapScales.length; i++) {
      if (doubleTapScales[i] > scale + 0.15) {
        return clamp(doubleTapScales[i], minScale, maxScale);
      }
    }
    return clamp(doubleTapScales[0], minScale, maxScale);
  }

  function beginPinch(t0, t1) {
    abortHoldAndSeekForPinch();
    const p0 = screenToStageLocal(t0.clientX, t0.clientY);
    const p1 = screenToStageLocal(t1.clientX, t1.clientY);
    pinchStartDist = Math.max(10, Math.hypot(p1.lx - p0.lx, p1.ly - p0.ly));
    pinchStartScale = scale;
    const midX = (p0.lx + p1.lx) / 2;
    const midY = (p0.ly + p1.ly) / 2;
    pinchWorldX = (midX - tx) / scale;
    pinchWorldY = (midY - ty) / scale;
    mode = 'pinch';
  }

  function pushVelSample(lx, ly, now) {
    velSamples.push({ x: lx, y: ly, t: now });
    while (velSamples.length > 0 && now - velSamples[0].t > 120) {
      velSamples.shift();
    }
  }

  function startInertia() {
    stopInertia();
    if (scale <= 1.01 || velSamples.length < 2) return;
    const now = performance.now();
    let anchor = null;
    for (let i = 0; i < velSamples.length; i++) {
      if (now - velSamples[i].t <= 95) {
        anchor = velSamples[i];
        break;
      }
    }
    const latest = velSamples[velSamples.length - 1];
    if (!anchor || now - latest.t > 80) return;

    const dt = Math.max(8, latest.t - anchor.t);
    let vx = ((latest.x - anchor.x) / dt) * 16;
    let vy = ((latest.y - anchor.y) / dt) * 16;
    const speed = Math.hypot(vx, vy);
    if (speed < 0.6) return;
    if (speed > 48) {
      const k = 48 / speed;
      vx *= k;
      vy *= k;
    }

    let lastFrameTime = performance.now();
    function step(frameNow) {
      if (scale <= 1.01) {
        inertiaRafId = null;
        return;
      }
      const dtFrame = clamp(frameNow - lastFrameTime, 4, 40);
      lastFrameTime = frameNow;
      const factor = dtFrame / 16;

      const res = applyClamped(scale, tx + vx * factor, ty + vy * factor, false);
      if (res.clampedX) vx = 0;
      if (res.clampedY) vy = 0;

      const decay = Math.pow(0.92, factor);
      vx *= decay;
      vy *= decay;

      if (Math.hypot(vx, vy) < 0.35) {
        inertiaRafId = null;
        return;
      }
      inertiaRafId = requestAnimationFrame(step);
    }
    inertiaRafId = requestAnimationFrame(step);
  }

  function handleDoubleAction(p, originalEvent) {
    clearSeekChain();
    hideArcOverlay();
    if (!doubleClickZoom) {
      if (typeof opts.onDoubleClick === 'function') {
        opts.onDoubleClick(originalEvent, getState());
      }
      return;
    }
    const targetScale = nextDoubleTapScale();
    if (targetScale <= 1.001) {
      reset(true);
    } else {
      setZoom(targetScale, p.lx, p.ly, true);
    }
  }

  function onTouchStart(e) {
    if (isSkippedTarget(e.target)) return;
    lastTouchTimestamp = performance.now();
    stopInertia();
    clearTransition();

    if (e.touches.length >= 2) {
      hadMultiTouch = true;
      cancelSingleTapTimer();
      if (e.cancelable) e.preventDefault();
      beginPinch(e.touches[0], e.touches[1]);
      return;
    }

    if (e.touches.length === 1) {
      const t = e.touches[0];
      const p = screenToStageLocal(t.clientX, t.clientY);
      const now = performance.now();
      const side = getSeekSide(p.lx, p.W);

      if (side && seekChainSide === side && (now - seekChainLastTime) <= 700) {
        cancelSingleTapTimer();
        cancelLongPressTimer();
        lastTap.time = 0;
        hadMultiTouch = false;
        mode = 'doubletap-consumed';
        if (e.cancelable) e.preventDefault();
        triggerDoubleTapSeek(side, p.lx, p.ly, p.W, p.H);
        return;
      }

      if (lastTap.time > 0) {
        const dt = now - lastTap.time;
        const dist = Math.hypot(p.lx - lastTap.lx, p.ly - lastTap.ly);
        const sameSeekSide = Boolean(side && lastTap.side === side && dt < 300);
        if (sameSeekSide || (dt < 280 && dist < 28)) {
          cancelSingleTapTimer();
          cancelLongPressTimer();
          lastTap.time = 0;
          hadMultiTouch = false;
          mode = 'doubletap-consumed';
          if (e.cancelable) e.preventDefault();
          if (side) {
            triggerDoubleTapSeek(side, p.lx, p.ly, p.W, p.H);
          } else {
            handleDoubleAction(p, e);
          }
          return;
        }
      }

      if (seekChainSide !== null && seekChainSide !== side) {
        clearSeekChain();
      }

      if (scale > 1.001 && e.cancelable) {
        e.preventDefault();
      }
      hadMultiTouch = false;
      startLX = p.lx;
      startLY = p.ly;
      lastLX = p.lx;
      lastLY = p.ly;
      startTime = now;
      maxMoveDist = 0;
      panLastX = p.lx;
      panLastY = p.ly;
      velSamples = [{ x: p.lx, y: p.ly, t: now }];
      mode = scale > 1.01 ? 'pan' : 'tap-or-swipe';
      if (mode === 'tap-or-swipe') {
        startLongPressTimer();
      }
    }
  }

  function onTouchMove(e) {
    if (mode === 'doubletap-consumed') {
      if (e.cancelable) e.preventDefault();
      return;
    }
    if (e.touches.length >= 2) {
      if (isSkippedTarget(e.target)) return;
      if (e.cancelable) e.preventDefault();
      hadMultiTouch = true;
      if (mode !== 'pinch') {
        beginPinch(e.touches[0], e.touches[1]);
        return;
      }
      const p0 = screenToStageLocal(e.touches[0].clientX, e.touches[0].clientY);
      const p1 = screenToStageLocal(e.touches[1].clientX, e.touches[1].clientY);
      const curDist = Math.max(10, Math.hypot(p1.lx - p0.lx, p1.ly - p0.ly));
      const midX = (p0.lx + p1.lx) / 2;
      const midY = (p0.ly + p1.ly) / 2;
      const nextScale = clamp(pinchStartScale * (curDist / pinchStartDist), minScale, maxScale);
      const nextTx = midX - nextScale * pinchWorldX;
      const nextTy = midY - nextScale * pinchWorldY;
      applyClamped(nextScale, nextTx, nextTy, false);
      return;
    }

    if (e.touches.length === 1) {
      const t = e.touches[0];
      const p = screenToStageLocal(t.clientX, t.clientY);
      const now = performance.now();
      lastLX = p.lx;
      lastLY = p.ly;
      const moveDist = Math.hypot(p.lx - startLX, p.ly - startLY);
      if (moveDist > maxMoveDist) maxMoveDist = moveDist;
      if (moveDist >= 12) {
        cancelLongPressTimer();
      }

      if (mode === 'hold-speed' || mode === 'hold-scrub') {
        if (e.cancelable) e.preventDefault();
        processHoldMove(p.lx, p.ly, p.W, p.H);
        return;
      }

      if (mode === 'pan' && scale > 1.01) {
        if (e.cancelable) e.preventDefault();
        const dx = p.lx - panLastX;
        const dy = p.ly - panLastY;
        panLastX = p.lx;
        panLastY = p.ly;
        pushVelSample(p.lx, p.ly, now);
        applyClamped(scale, tx + dx, ty + dy, false);
      } else if (mode === 'tap-or-swipe') {
        const dx = p.lx - startLX;
        const dy = p.ly - startLY;
        if (Math.abs(dx) > 10 && Math.abs(dx) > Math.abs(dy) * 1.2) {
          if (e.cancelable) e.preventDefault();
        }
      }
    }
  }

  function onTouchEndOrCancel(e) {
    lastTouchTimestamp = performance.now();
    if (e.touches.length === 1) {
      const rem = screenToStageLocal(e.touches[0].clientX, e.touches[0].clientY);
      panLastX = rem.lx;
      panLastY = rem.ly;
      lastLX = rem.lx;
      lastLY = rem.ly;
      velSamples = [{ x: rem.lx, y: rem.ly, t: performance.now() }];
      mode = scale > 1.01 ? 'pan' : 'none';
      return;
    }

    if (e.touches.length > 0) return;

    cancelLongPressTimer();
    if (finishHoldGesture(e && e.type === 'touchcancel')) {
      return;
    }

    if (mode === 'doubletap-consumed' || hadMultiTouch) {
      mode = 'none';
      hadMultiTouch = false;
      if (scale <= 1.01 && scale !== 1) {
        reset(true);
      }
      return;
    }

    const now = performance.now();
    const elapsed = now - startTime;
    const dx = lastLX - startLX;
    const dy = lastLY - startLY;

    if (scale <= 1.03 && elapsed < 450 && Math.abs(dx) >= 56 && Math.abs(dx) > 1.8 * Math.abs(dy)) {
      cancelSingleTapTimer();
      lastTap.time = 0;
      mode = 'none';
      if (typeof opts.onSwipeCamera === 'function') {
        opts.onSwipeCamera(dx < 0 ? 1 : -1);
      }
      return;
    }

    if (maxMoveDist < 12 && elapsed < 320) {
      const bounds = getStageBounds();
      lastTap = { time: now, lx: startLX, ly: startLY, side: getSeekSide(startLX, bounds.W) };
      mode = 'none';
      if (typeof opts.onSingleTap === 'function') {
        cancelSingleTapTimer();
        singleTapTimer = setTimeout(() => {
          singleTapTimer = null;
          opts.onSingleTap();
        }, 285);
      }
      return;
    }

    if (mode === 'pan' && scale > 1.01) {
      startInertia();
    } else if (scale <= 1.01 && scale !== 1) {
      reset(true);
    }
    mode = 'none';
  }

  function onGesture(e) {
    if (e.cancelable) e.preventDefault();
  }

  function onWheel(e) {
    if (isSkippedTarget(e.target)) return;
    if (wheelZoomRequiresModifier && !e.ctrlKey && !e.metaKey && scale <= 1.01) return;
    if (e.cancelable) e.preventDefault();
    stopInertia();
    const p = screenToStageLocal(e.clientX, e.clientY);
    const delta = clamp(e.deltaY, -120, 120);
    const sensitivity = e.ctrlKey ? 0.01 : 0.0028;
    const factor = Math.exp(-delta * sensitivity);
    setZoom(scale * factor, p.lx, p.ly, false);
  }

  function onMouseDown(e) {
    if (e.button !== 0 || isSkippedTarget(e.target)) return;
    if (performance.now() - lastTouchTimestamp < 600) return;
    stopInertia();
    clearTransition();
    const p = screenToStageLocal(e.clientX, e.clientY);
    mouseDownLX = p.lx;
    mouseDownLY = p.ly;
    lastLX = p.lx;
    lastLY = p.ly;
    mouseDownTime = performance.now();
    mouseDragMoved = false;
    mouseDownActive = true;
    if (scale > 1.01) {
      mouseDragging = true;
      panLastX = p.lx;
      panLastY = p.ly;
      e.preventDefault();
    } else {
      startLongPressTimer();
    }
  }

  function onMouseMove(e) {
    if (mouseDragging && scale > 1.01) {
      const p = screenToStageLocal(e.clientX, e.clientY);
      const dx = p.lx - panLastX;
      const dy = p.ly - panLastY;
      if (Math.hypot(p.lx - mouseDownLX, p.ly - mouseDownLY) > 4) {
        mouseDragMoved = true;
      }
      panLastX = p.lx;
      panLastY = p.ly;
      applyClamped(scale, tx + dx, ty + dy, false);
      return;
    }
    if (!mouseDownActive) return;
    const p = screenToStageLocal(e.clientX, e.clientY);
    lastLX = p.lx;
    lastLY = p.ly;
    if (Math.hypot(p.lx - mouseDownLX, p.ly - mouseDownLY) >= 12) {
      cancelLongPressTimer();
    }
    if (mode === 'hold-speed' || mode === 'hold-scrub') {
      if (e.cancelable) e.preventDefault();
      processHoldMove(p.lx, p.ly, p.W, p.H);
    }
  }

  function onMouseUp(e) {
    const wasDragging = mouseDragging;
    const wasMouseDown = mouseDownActive;
    mouseDragging = false;
    mouseDownActive = false;
    cancelLongPressTimer();
    if (e.button !== 0 || performance.now() - lastTouchTimestamp < 600) return;
    if (finishHoldGesture(false)) {
      return;
    }
    if (wasDragging && mouseDragMoved) return;
    if (!wasMouseDown) return;
    if (isSkippedTarget(e.target)) return;
    const p = screenToStageLocal(e.clientX, e.clientY);
    const now = performance.now();
    const dist = Math.hypot(p.lx - mouseDownLX, p.ly - mouseDownLY);
    if (dist < 6 && now - mouseDownTime < 350 && stageEl.contains(e.target)) {
      const side = getSeekSide(p.lx, p.W);
      if (side && seekChainSide === side && (now - seekChainLastTime) <= 700) {
        cancelSingleTapTimer();
        lastMouseTap.time = 0;
        suppressDblClickUntil = now + 150;
        triggerDoubleTapSeek(side, p.lx, p.ly, p.W, p.H);
        return;
      }
      if (side && lastMouseTap.time > 0 && (now - lastMouseTap.time) < 320 && lastMouseTap.side === side) {
        cancelSingleTapTimer();
        lastMouseTap.time = 0;
        suppressDblClickUntil = now + 150;
        triggerDoubleTapSeek(side, p.lx, p.ly, p.W, p.H);
        return;
      }
      if (seekChainSide !== null && seekChainSide !== side) {
        clearSeekChain();
      }
      lastMouseTap = { time: now, lx: p.lx, ly: p.ly, side };
      if (typeof opts.onSingleTap === 'function') {
        cancelSingleTapTimer();
        singleTapTimer = setTimeout(() => {
          singleTapTimer = null;
          opts.onSingleTap();
        }, 260);
      }
    }
  }

  function onDblClick(e) {
    if (isSkippedTarget(e.target)) return;
    const now = performance.now();
    if (now < suppressDblClickUntil) return;
    cancelSingleTapTimer();
    const p = screenToStageLocal(e.clientX, e.clientY);
    const side = getSeekSide(p.lx, p.W);
    if (side) {
      lastMouseTap.time = 0;
      triggerDoubleTapSeek(side, p.lx, p.ly, p.W, p.H);
      return;
    }
    handleDoubleAction(p, e);
  }

  function onMediaMeta() {
    refreshBounds();
  }

  function onWindowResize() {
    refreshBounds();
  }

  stageEl.addEventListener('touchstart', onTouchStart, { passive: false });
  stageEl.addEventListener('touchmove', onTouchMove, { passive: false });
  stageEl.addEventListener('touchend', onTouchEndOrCancel, { passive: false });
  stageEl.addEventListener('touchcancel', onTouchEndOrCancel, { passive: false });
  stageEl.addEventListener('wheel', onWheel, { passive: false });
  stageEl.addEventListener('gesturestart', onGesture, { passive: false });
  stageEl.addEventListener('gesturechange', onGesture, { passive: false });
  stageEl.addEventListener('gestureend', onGesture, { passive: false });
  stageEl.addEventListener('mousedown', onMouseDown);
  stageEl.addEventListener('dblclick', onDblClick);
  stageEl.addEventListener('loadedmetadata', onMediaMeta, true);

  global.addEventListener('mousemove', onMouseMove);
  global.addEventListener('mouseup', onMouseUp);
  global.addEventListener('resize', onWindowResize);

  let resizeObserver = null;
  if (typeof global.ResizeObserver === 'function') {
    resizeObserver = new global.ResizeObserver(() => {
      refreshBounds();
    });
    resizeObserver.observe(stageEl);
  }

  refreshBounds();

  function destroy() {
    stopInertia();
    clearTransition();
    cancelSingleTapTimer();
    cancelLongPressTimer();
    clearSeekChain();
    hideArcOverlay();
    if (mode === 'hold-speed') {
      hideSpeedPill();
      if (typeof opts.onHoldSpeedEnd === 'function') opts.onHoldSpeedEnd();
    } else if (mode === 'hold-scrub') {
      hideSpeedPill();
      hideScrubOverlay();
      if (typeof opts.onHoldScrubEnd === 'function') opts.onHoldScrubEnd({ totalDeltaSec: 0, canceled: true });
    }
    mode = 'none';
    mouseDownActive = false;

    stageEl.removeEventListener('touchstart', onTouchStart);
    stageEl.removeEventListener('touchmove', onTouchMove);
    stageEl.removeEventListener('touchend', onTouchEndOrCancel);
    stageEl.removeEventListener('touchcancel', onTouchEndOrCancel);
    stageEl.removeEventListener('wheel', onWheel);
    stageEl.removeEventListener('gesturestart', onGesture);
    stageEl.removeEventListener('gesturechange', onGesture);
    stageEl.removeEventListener('gestureend', onGesture);
    stageEl.removeEventListener('mousedown', onMouseDown);
    stageEl.removeEventListener('dblclick', onDblClick);
    stageEl.removeEventListener('loadedmetadata', onMediaMeta, true);

    global.removeEventListener('mousemove', onMouseMove);
    global.removeEventListener('mouseup', onMouseUp);
    global.removeEventListener('resize', onWindowResize);

    if (resizeObserver) {
      resizeObserver.disconnect();
      resizeObserver = null;
    }

    if (hudResetBtn) {
      hudResetBtn.removeEventListener('click', onResetBtnClick);
    }
    if (hudEl && hudEl.parentNode) {
      hudEl.parentNode.removeChild(hudEl);
    }
    if (arcLayerEl && arcLayerEl.parentNode) {
      arcLayerEl.parentNode.removeChild(arcLayerEl);
    }
    if (speedPillEl && speedPillEl.parentNode) {
      speedPillEl.parentNode.removeChild(speedPillEl);
    }
    if (scrubOverlayEl && scrubOverlayEl.parentNode) {
      scrubOverlayEl.parentNode.removeChild(scrubOverlayEl);
    }

    const media = getMedia();
    if (media) {
      media.style.transition = '';
      media.style.transform = '';
      media.style.transformOrigin = '';
      media.style.willChange = '';
    }
  }

  return {
    setZoom,
    zoomBy,
    reset,
    getScale,
    getState,
    refreshBounds,
    setRotated90,
    setOptions,
    updateScrubOverlay,
    hideScrubOverlay,
    destroy,
  };
}

export const InutDMSSZoomStage = {
  create: createDMSSZoomStage,
};

if (typeof window !== 'undefined') {
  window.InutDMSSZoomStage = InutDMSSZoomStage;
}

export default InutDMSSZoomStage;
