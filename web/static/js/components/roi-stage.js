/**
 * Reusable Interactive Snapshot-Backdrop ROI / Tripwire / Polygon Stage.
 *
 * Mirrors the proven snapshot-backdrop architecture from detail/ai.js
 * (`motion-grid-stage`) and detail/osd.js (`pm-stage`):
 * - Loads `/api/snapshot?id=<id>&channel=<ch>&stream=0&_t=<ts>` and locks
 *   container `aspect-ratio` to `naturalWidth / naturalHeight`.
 * - Renders an interactive normalized `0..1000` coordinate SVG + touch-friendly
 *   handle overlay supporting two modes:
 *   1. `mode: 'line'`    — 2-point Tripwire (Vượt hàng rào) with perpendicular
 *      directional arrow at midpoint, draggable endpoints, drag-whole-line,
 *      sweep-to-draw on backdrop, and Reset button.
 *   2. `mode: 'polygon'` — 4-vertex Perimeter (Xâm nhập vùng cấm) with filled
 *      polygon, 4 draggable vertex handles, drag-whole-polygon, sweep-to-draw
 *      rectangle on empty backdrop, and Reset rectangle button.
 * - Full pointer capture (`setPointerCapture`, `touch-action: none`) for smooth
 *   mouse AND mobile touch interaction at 390px with zero horizontal overflow.
 */
import { buildApiUrl } from '../core/url.js';
import { escapeHtml, setBusy } from '../core/dom.js';

const SVG_NS = 'http://www.w3.org/2000/svg';
const NORM_MAX = 1000;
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

export const DEFAULT_LINE_POINTS = Object.freeze([
  Object.freeze({ x: 200, y: 550 }),
  Object.freeze({ x: 800, y: 550 }),
]);

export const DEFAULT_POLYGON_POINTS = Object.freeze([
  Object.freeze({ x: 200, y: 200 }),
  Object.freeze({ x: 800, y: 200 }),
  Object.freeze({ x: 800, y: 800 }),
  Object.freeze({ x: 200, y: 800 }),
]);

// Remember backdrop visibility and discovered snapshot aspect ratio per camera+channel.
const backdropPrefsByKey = new Map();
let lastSnapTs = 0;

function nextSnapTs() {
  const now = Date.now();
  lastSnapTs = now > lastSnapTs ? now : lastSnapTs + 1;
  return lastSnapTs;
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

export function formatAspectRatioLabel(w, h) {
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

export function formatRatioBadge(w, h) {
  return `${formatAspectRatioLabel(w, h)} · ${Math.round(w)}×${Math.round(h)}`;
}

export function clampNorm(v, fallback = 0) {
  const n = Number(v);
  if (!Number.isFinite(n)) return Math.max(0, Math.min(NORM_MAX, Math.round(fallback)));
  return Math.max(0, Math.min(NORM_MAX, Math.round(n)));
}

export function clampNormPoint(pt, fallback = { x: 500, y: 500 }) {
  if (!pt || typeof pt !== 'object') return { x: clampNorm(fallback.x), y: clampNorm(fallback.y) };
  return {
    x: clampNorm(pt.x ?? pt.X, fallback.x),
    y: clampNorm(pt.y ?? pt.Y, fallback.y),
  };
}

export function clonePoints(pts) {
  return pts.map(p => ({ x: clampNorm(p.x), y: clampNorm(p.y) }));
}

export function defaultPointsForMode(mode, customDefaults) {
  const want = mode === 'line' ? 2 : 4;
  if (Array.isArray(customDefaults) && customDefaults.length >= want) {
    return customDefaults.slice(0, want).map((p, i) => {
      const fb = (mode === 'line' ? DEFAULT_LINE_POINTS : DEFAULT_POLYGON_POINTS)[i] || { x: 500, y: 500 };
      return clampNormPoint(p, fb);
    });
  }
  return clonePoints(mode === 'line' ? DEFAULT_LINE_POINTS : DEFAULT_POLYGON_POINTS);
}

export function normalizePoints(rawPoints, mode, customDefaults) {
  const want = mode === 'line' ? 2 : 4;
  if (!Array.isArray(rawPoints) || rawPoints.length < 2) {
    return defaultPointsForMode(mode, customDefaults);
  }
  const clean = rawPoints.map((p, i) => {
    const fb = (mode === 'line' ? DEFAULT_LINE_POINTS : DEFAULT_POLYGON_POINTS)[i % want] || { x: 500, y: 500 };
    return clampNormPoint(p, fb);
  });
  if (mode === 'line') {
    const a = clean[0];
    const b = clean[1] || { x: clampNorm(a.x + 300), y: a.y };
    // Avoid degenerate zero-length segment from uninitialized firmware defaults (0,0)-(0,0)
    if (a.x === b.x && a.y === b.y) return defaultPointsForMode('line', customDefaults);
    return [a, b];
  }
  // Polygon: support 4 vertices (Seetong/ONVIF standard). If camera returned all zeros, reset to default rect.
  const allSame = clean.every(p => p.x === clean[0].x && p.y === clean[0].y);
  if (allSame) return defaultPointsForMode('polygon', customDefaults);
  if (clean.length === 4) return clean;
  if (clean.length > 4) return clean.slice(0, 4);
  if (clean.length === 3) {
    // Expand 3-point triangle to 4-vertex quad by adding midpoint on closing edge
    return [
      clean[0],
      clean[1],
      clean[2],
      { x: Math.round((clean[2].x + clean[0].x) / 2), y: Math.round((clean[2].y + clean[0].y) / 2) },
    ];
  }
  // 2-point bounding box -> 4 corners
  const [p0, p1] = clean;
  const x1 = Math.min(p0.x, p1.x);
  const y1 = Math.min(p0.y, p1.y);
  const x2 = Math.max(p0.x, p1.x);
  const y2 = Math.max(p0.y, p1.y);
  return [
    { x: x1, y: y1 },
    { x: x2, y: y1 },
    { x: x2, y: y2 },
    { x: x1, y: y2 },
  ];
}

function svgEl(tag, attrs = {}) {
  const node = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v !== undefined && v !== null) node.setAttribute(k, String(v));
  }
  return node;
}

/**
 * Mount an interactive ROI / Tripwire / Polygon editor inside `container`.
 *
 * @param {HTMLElement} container
 * @param {Object} opts
 * @param {string} opts.camId
 * @param {number} [opts.channel=0]
 * @param {number} [opts.stream=0]
 * @param {number} [opts.timeoutSeconds=30]
 * @param {'line'|'polygon'} [opts.mode='polygon']
 * @param {Array<{x:number,y:number}>} [opts.points]
 * @param {Array<{x:number,y:number}>} [opts.defaultPoints]
 * @param {number} [opts.seedWidth]
 * @param {number} [opts.seedHeight]
 * @param {string} [opts.title]
 * @param {string} [opts.accent='cyan'] - 'cyan' | 'amber' | 'rose'
 * @param {boolean} [opts.disabled=false]
 * @param {string} [opts.testIdPrefix='roi']
 * @param {(points: Array<{x:number,y:number}>) => void} [opts.onChange]
 * @param {(points: Array<{x:number,y:number}>) => void} [opts.onCommit]
 */
export function createRoiStage(container, opts = {}) {
  if (!container) {
    throw new Error('createRoiStage requires a container element');
  }

  let mode = opts.mode === 'line' ? 'line' : 'polygon';
  let accent = opts.accent || 'cyan';
  let disabled = !!opts.disabled;
  const camId = String(opts.camId || '');
  const channel = Number.isFinite(Number(opts.channel)) ? Number(opts.channel) : 0;
  const stream = Number.isFinite(Number(opts.stream)) ? Number(opts.stream) : 0;
  const timeoutSeconds = Number(opts.timeoutSeconds) > 0 ? Number(opts.timeoutSeconds) : 30;
  const tid = String(opts.testIdPrefix || 'roi');
  const prefKey = `${camId}::${channel}`;
  const savedPref = backdropPrefsByKey.get(prefKey) || {};

  let bgHidden = !!savedPref.hidden;
  let naturalW = savedPref.naturalWidth || (Number(opts.seedWidth) > 0 ? Math.round(Number(opts.seedWidth)) : 0);
  let naturalH = savedPref.naturalHeight || (Number(opts.seedHeight) > 0 ? Math.round(Number(opts.seedHeight)) : 0);
  let points = normalizePoints(opts.points, mode, opts.defaultPoints);
  let snapGen = 0;
  let destroyed = false;

  const seedAspect = (naturalW > 0 && naturalH > 0) ? `${naturalW} / ${naturalH}` : '16 / 9';
  const initialRatioText = (naturalW > 0 && naturalH > 0) ? formatRatioBadge(naturalW, naturalH) : '16:9';

  const modeHint = () => mode === 'line'
    ? 'Kéo 2 đầu mút A/B để đặt vạch vượt rào · Kéo thân vạch để dịch chuyển · Kéo trên vùng trống để vẽ vạch mới'
    : 'Kéo 4 đỉnh 1–4 để căn vùng cấm · Kéo bên trong vùng để dịch chuyển · Kéo trên vùng trống để vẽ nhanh khung chữ nhật';

  const resetLabel = () => (mode === 'line' ? 'Đặt lại vạch' : 'Vẽ khung mặc định');
  const coordSummary = () => {
    const unit = mode === 'line' ? '2 điểm' : `${points.length} đỉnh`;
    return `${unit} (0..1000)`;
  };

  container.innerHTML = `
    <div class="roi-stage-root" data-testid="${escapeHtml(tid)}-root" data-mode="${escapeHtml(mode)}" data-accent="${escapeHtml(accent)}">
      <div class="ai-section-head roi-stage-head">
        <span class="roi-stage-title">${escapeHtml(opts.title || (mode === 'line' ? 'Vạch vượt rào trực quan' : 'Vùng cấm trực quan'))}</span>
        <div class="roi-stage-badges">
          <span class="badge roi-ratio-badge" data-role="ratio" data-testid="${escapeHtml(tid)}-ratio">${escapeHtml(initialRatioText)}</span>
          <span class="badge info roi-coord-badge" data-role="coords" data-testid="${escapeHtml(tid)}-coords">${escapeHtml(coordSummary())}</span>
        </div>
      </div>
      <div class="row roi-toolbar">
        <button type="button" class="btn btn-sm btn-secondary" data-role="reset" data-testid="${escapeHtml(tid)}-reset">${escapeHtml(resetLabel())}</button>
        <span class="motion-toolbar-sep" aria-hidden="true"></span>
        <button type="button" class="btn btn-sm btn-ghost" data-role="refresh" data-testid="${escapeHtml(tid)}-snap-refresh">Chụp lại ảnh nền</button>
        <button type="button" class="btn btn-sm btn-ghost${bgHidden ? '' : ' is-active'}" data-role="bg-toggle" data-testid="${escapeHtml(tid)}-bg-toggle" aria-pressed="${bgHidden ? 'false' : 'true'}" title="${bgHidden ? 'Hiện lại ảnh nền camera' : 'Ẩn ảnh nền để xem khung thuần'}">Ảnh nền</button>
      </div>
      <p class="roi-stage-instructions" data-role="instructions">${escapeHtml(modeHint())}</p>
      <div class="roi-stage-wrap">
        <div class="roi-stage is-bg-loading${bgHidden ? ' is-bg-hidden' : ''}${disabled ? ' is-roi-disabled' : ''}" data-role="stage" data-testid="${escapeHtml(tid)}-stage" style="aspect-ratio:${seedAspect}">
          <img class="roi-stage-bg" data-role="bg" data-testid="${escapeHtml(tid)}-bg" alt="Ảnh nền camera để căn vùng AI" draggable="false">
          <svg class="roi-svg" data-role="svg" data-testid="${escapeHtml(tid)}-svg" viewBox="0 0 1000 1000" preserveAspectRatio="none" aria-hidden="true"></svg>
          <div class="roi-handles" data-role="handles" data-testid="${escapeHtml(tid)}-handles"></div>
          <span class="roi-loading-pill" aria-hidden="true">Đang chụp ảnh nền…</span>
        </div>
        <div class="roi-stage-hint" data-role="hint" data-testid="${escapeHtml(tid)}-bg-hint" role="status" aria-live="polite"></div>
      </div>
    </div>
  `;

  const rootEl = container.querySelector('.roi-stage-root');
  const stageEl = rootEl.querySelector('[data-role="stage"]');
  const bgImg = rootEl.querySelector('[data-role="bg"]');
  const svgNode = rootEl.querySelector('[data-role="svg"]');
  const handlesEl = rootEl.querySelector('[data-role="handles"]');
  const ratioEl = rootEl.querySelector('[data-role="ratio"]');
  const coordsEl = rootEl.querySelector('[data-role="coords"]');
  const hintEl = rootEl.querySelector('[data-role="hint"]');
  const instructionsEl = rootEl.querySelector('[data-role="instructions"]');
  const titleEl = rootEl.querySelector('.roi-stage-title');
  const resetBtn = rootEl.querySelector('[data-role="reset"]');
  const refreshBtn = rootEl.querySelector('[data-role="refresh"]');
  const bgToggleBtn = rootEl.querySelector('[data-role="bg-toggle"]');

  let dragState = null;

  function stageAspectRatio() {
    const rect = stageEl.getBoundingClientRect();
    if (rect.width > 0 && rect.height > 0) return rect.width / rect.height;
    if (naturalW > 0 && naturalH > 0) return naturalW / naturalH;
    return 16 / 9;
  }

  function clientToNorm(clientX, clientY) {
    const rect = stageEl.getBoundingClientRect();
    if (!(rect.width > 0) || !(rect.height > 0)) return { x: 500, y: 500 };
    const nx = ((clientX - rect.left) / rect.width) * NORM_MAX;
    const ny = ((clientY - rect.top) / rect.height) * NORM_MAX;
    return { x: clampNorm(nx), y: clampNorm(ny) };
  }

  function emitChange(commit = false) {
    const snap = clonePoints(points);
    if (typeof opts.onChange === 'function') opts.onChange(snap);
    if (commit && typeof opts.onCommit === 'function') opts.onCommit(snap);
  }

  function buildArrowLines(a, b) {
    // Compute a visually 90-degree perpendicular bidirectional arrow at midpoint
    // compensating for the rendered aspect ratio (e.g. 16:9).
    const ar = stageAspectRatio();
    const dxPx = (b.x - a.x) * ar;
    const dyPx = b.y - a.y;
    const lenPx = Math.hypot(dxPx, dyPx);
    if (lenPx < 10) return null;

    // Unit perpendicular vector in pixel-proportional space
    const uxPx = -dyPx / lenPx;
    const uyPx = dxPx / lenPx;
    // Unit tangent along the line in pixel-proportional space
    const txPx = dxPx / lenPx;
    const tyPx = dyPx / lenPx;

    const midX = (a.x + b.x) / 2;
    const midY = (a.y + b.y) / 2;
    const shaftHalf = 58;
    const headLen = 24;
    const headWidth = 18;

    const toNorm = (px, py) => ({
      x: clampNorm(midX + px / ar),
      y: clampNorm(midY + py),
    });

    const pPlus = toNorm(uxPx * shaftHalf, uyPx * shaftHalf);
    const pMinus = toNorm(-uxPx * shaftHalf, -uyPx * shaftHalf);

    const headPlusL = toNorm(uxPx * (shaftHalf - headLen) + txPx * headWidth, uyPx * (shaftHalf - headLen) + tyPx * headWidth);
    const headPlusR = toNorm(uxPx * (shaftHalf - headLen) - txPx * headWidth, uyPx * (shaftHalf - headLen) - tyPx * headWidth);

    const headMinusL = toNorm(-uxPx * (shaftHalf - headLen) + txPx * headWidth, -uyPx * (shaftHalf - headLen) + tyPx * headWidth);
    const headMinusR = toNorm(-uxPx * (shaftHalf - headLen) - txPx * headWidth, -uyPx * (shaftHalf - headLen) - tyPx * headWidth);

    return { pPlus, pMinus, headPlusL, headPlusR, headMinusL, headMinusR };
  }

  function renderOverlay() {
    if (destroyed) return;
    svgNode.innerHTML = '';

    // Subtle 3x3 guide grid when backdrop is hidden or unavailable
    const guides = svgEl('g', { class: 'roi-guides' });
    for (const pos of [250, 500, 750]) {
      guides.append(
        svgEl('line', { x1: pos, y1: 0, x2: pos, y2: 1000, 'vector-effect': 'non-scaling-stroke' }),
        svgEl('line', { x1: 0, y1: pos, x2: 1000, y2: pos, 'vector-effect': 'non-scaling-stroke' }),
      );
    }
    svgNode.append(guides);

    if (mode === 'line') {
      const [a, b] = points;
      // Wide transparent hit area for dragging whole tripwire line
      const hitLine = svgEl('line', {
        x1: a.x, y1: a.y, x2: b.x, y2: b.y,
        class: 'roi-shape-hit',
        'data-roi-drag': 'shape',
        'vector-effect': 'non-scaling-stroke',
      });
      const glowLine = svgEl('line', {
        x1: a.x, y1: a.y, x2: b.x, y2: b.y,
        class: 'roi-line-glow',
        'vector-effect': 'non-scaling-stroke',
      });
      const mainLine = svgEl('line', {
        x1: a.x, y1: a.y, x2: b.x, y2: b.y,
        class: 'roi-line-main',
        'vector-effect': 'non-scaling-stroke',
      });
      svgNode.append(glowLine, mainLine);

      const arrow = buildArrowLines(a, b);
      if (arrow) {
        const arrowGroup = svgEl('g', { class: 'roi-arrow' });
        arrowGroup.append(
          svgEl('line', {
            x1: arrow.pMinus.x, y1: arrow.pMinus.y,
            x2: arrow.pPlus.x, y2: arrow.pPlus.y,
            'vector-effect': 'non-scaling-stroke',
          }),
          svgEl('polyline', {
            points: `${arrow.headPlusL.x},${arrow.headPlusL.y} ${arrow.pPlus.x},${arrow.pPlus.y} ${arrow.headPlusR.x},${arrow.headPlusR.y}`,
            fill: 'none',
            'vector-effect': 'non-scaling-stroke',
          }),
          svgEl('polyline', {
            points: `${arrow.headMinusL.x},${arrow.headMinusL.y} ${arrow.pMinus.x},${arrow.pMinus.y} ${arrow.headMinusR.x},${arrow.headMinusR.y}`,
            fill: 'none',
            'vector-effect': 'non-scaling-stroke',
          }),
        );
        svgNode.append(arrowGroup);
      }
      svgNode.append(hitLine);
    } else {
      const ptsAttr = points.map(p => `${p.x},${p.y}`).join(' ');
      const polyFill = svgEl('polygon', {
        points: ptsAttr,
        class: 'roi-poly-fill',
        'data-roi-drag': 'shape',
        'vector-effect': 'non-scaling-stroke',
      });
      const polyGlow = svgEl('polygon', {
        points: ptsAttr,
        class: 'roi-poly-glow',
        'vector-effect': 'non-scaling-stroke',
      });
      svgNode.append(polyGlow, polyFill);
    }

    // Render circular HTML vertex handles positioned by normalized percentage so
    // handles never stretch into ovals on 16:9 / 21:9 cameras.
    const existingHandles = handlesEl.querySelectorAll('.roi-handle');
    if (existingHandles.length !== points.length) {
      handlesEl.innerHTML = points.map((p, idx) => {
        const lbl = mode === 'line' ? (idx === 0 ? 'A' : 'B') : String(idx + 1);
        const aria = mode === 'line'
          ? `Đầu mút ${lbl} (${p.x}, ${p.y})`
          : `Đỉnh ${lbl} (${p.x}, ${p.y})`;
        return `<button type="button" class="roi-handle" data-roi-handle="${idx}" data-testid="${escapeHtml(tid)}-handle-${idx}" aria-label="${escapeHtml(aria)}" style="left:${(p.x / 10).toFixed(2)}%;top:${(p.y / 10).toFixed(2)}%"><span>${escapeHtml(lbl)}</span></button>`;
      }).join('');
    } else {
      existingHandles.forEach((btn, idx) => {
        const p = points[idx];
        const lbl = mode === 'line' ? (idx === 0 ? 'A' : 'B') : String(idx + 1);
        btn.style.left = `${(p.x / 10).toFixed(2)}%`;
        btn.style.top = `${(p.y / 10).toFixed(2)}%`;
        btn.setAttribute('aria-label', mode === 'line'
          ? `Đầu mút ${lbl} (${p.x}, ${p.y})`
          : `Đỉnh ${lbl} (${p.x}, ${p.y})`);
        const span = btn.querySelector('span');
        if (span && span.textContent !== lbl) span.textContent = lbl;
      });
    }

    if (coordsEl) {
      coordsEl.textContent = coordSummary();
      coordsEl.title = points.map((p, i) => `#${i + 1}: (${p.x}, ${p.y})`).join(' · ');
    }
  }

  /* ---------- Pointer Drag / Sweep Interaction ---------- */

  function onStagePointerDown(ev) {
    if (ev.button !== 0 && ev.pointerType === 'mouse') return;
    const handleBtn = ev.target.closest('.roi-handle');
    const shapeTarget = ev.target.closest('[data-roi-drag="shape"]');

    if (handleBtn && handlesEl.contains(handleBtn)) {
      ev.preventDefault();
      const idx = parseInt(handleBtn.dataset.roiHandle, 10);
      if (!Number.isFinite(idx) || !points[idx]) return;
      dragState = {
        kind: 'handle',
        idx,
        pointerId: ev.pointerId,
        captureEl: handleBtn,
      };
      handleBtn.classList.add('is-dragging');
      stageEl.classList.add('is-dragging');
      try { handleBtn.setPointerCapture(ev.pointerId); } catch (_) {}
      return;
    }

    if (shapeTarget) {
      ev.preventDefault();
      const origin = clientToNorm(ev.clientX, ev.clientY);
      dragState = {
        kind: 'shape',
        pointerId: ev.pointerId,
        captureEl: stageEl,
        origin,
        startPoints: clonePoints(points),
      };
      stageEl.classList.add('is-dragging');
      try { stageEl.setPointerCapture(ev.pointerId); } catch (_) {}
      return;
    }

    // Dragging on empty backdrop sweeps out a fresh line or rectangle
    if (ev.target === stageEl || ev.target === svgNode || svgNode.contains(ev.target)) {
      ev.preventDefault();
      const start = clientToNorm(ev.clientX, ev.clientY);
      dragState = {
        kind: 'sweep',
        pointerId: ev.pointerId,
        captureEl: stageEl,
        start,
        moved: false,
      };
      stageEl.classList.add('is-dragging');
      try { stageEl.setPointerCapture(ev.pointerId); } catch (_) {}
    }
  }

  function onStagePointerMove(ev) {
    if (!dragState || ev.pointerId !== dragState.pointerId) return;
    ev.preventDefault();
    const cur = clientToNorm(ev.clientX, ev.clientY);

    if (dragState.kind === 'handle') {
      const idx = dragState.idx;
      if (!points[idx]) return;
      if (points[idx].x === cur.x && points[idx].y === cur.y) return;
      points[idx] = cur;
      renderOverlay();
      emitChange(false);
      return;
    }

    if (dragState.kind === 'shape') {
      const rawDx = cur.x - dragState.origin.x;
      const rawDy = cur.y - dragState.origin.y;
      let minX = NORM_MAX;
      let maxX = 0;
      let minY = NORM_MAX;
      let maxY = 0;
      for (const p of dragState.startPoints) {
        if (p.x < minX) minX = p.x;
        if (p.x > maxX) maxX = p.x;
        if (p.y < minY) minY = p.y;
        if (p.y > maxY) maxY = p.y;
      }
      const dx = Math.max(-minX, Math.min(NORM_MAX - maxX, rawDx));
      const dy = Math.max(-minY, Math.min(NORM_MAX - maxY, rawDy));
      points = dragState.startPoints.map(p => ({
        x: clampNorm(p.x + dx),
        y: clampNorm(p.y + dy),
      }));
      renderOverlay();
      emitChange(false);
      return;
    }

    if (dragState.kind === 'sweep') {
      const dist = Math.hypot(cur.x - dragState.start.x, cur.y - dragState.start.y);
      if (dist < 18) return;
      dragState.moved = true;
      if (mode === 'line') {
        points = [
          { x: dragState.start.x, y: dragState.start.y },
          { x: cur.x, y: cur.y },
        ];
      } else {
        const x1 = Math.min(dragState.start.x, cur.x);
        const y1 = Math.min(dragState.start.y, cur.y);
        const x2 = Math.max(dragState.start.x, cur.x);
        const y2 = Math.max(dragState.start.y, cur.y);
        points = [
          { x: x1, y: y1 },
          { x: x2, y: y1 },
          { x: x2, y: y2 },
          { x: x1, y: y2 },
        ];
      }
      renderOverlay();
      emitChange(false);
    }
  }

  function endDrag(ev) {
    if (!dragState) return;
    if (ev && ev.pointerId !== undefined && ev.pointerId !== dragState.pointerId) return;
    const wasSweepNoMove = dragState.kind === 'sweep' && !dragState.moved;
    const captureEl = dragState.captureEl;
    const pid = dragState.pointerId;
    dragState = null;
    stageEl.classList.remove('is-dragging');
    handlesEl.querySelectorAll('.roi-handle.is-dragging').forEach(el => el.classList.remove('is-dragging'));
    try { captureEl?.releasePointerCapture?.(pid); } catch (_) {}
    if (!wasSweepNoMove) emitChange(true);
  }

  function onHandleKeyDown(ev) {
    const handleBtn = ev.target.closest('.roi-handle');
    if (!handleBtn || !handlesEl.contains(handleBtn)) return;
    const idx = parseInt(handleBtn.dataset.roiHandle, 10);
    if (!Number.isFinite(idx) || !points[idx]) return;
    const step = ev.shiftKey ? 50 : 12;
    let dx = 0;
    let dy = 0;
    if (ev.key === 'ArrowLeft') dx = -step;
    else if (ev.key === 'ArrowRight') dx = step;
    else if (ev.key === 'ArrowUp') dy = -step;
    else if (ev.key === 'ArrowDown') dy = step;
    else return;
    ev.preventDefault();
    points[idx] = {
      x: clampNorm(points[idx].x + dx),
      y: clampNorm(points[idx].y + dy),
    };
    renderOverlay();
    emitChange(true);
  }

  /* ---------- Snapshot Backdrop Lifecycle ---------- */

  let activeSnapGen = 0;

  function onBgLoad() {
    if (destroyed || activeSnapGen !== snapGen || !stageEl.isConnected) return;
    stageEl.classList.remove('is-bg-loading', 'is-bg-error');
    if (refreshBtn && refreshBtn.isConnected) setBusy(refreshBtn, false);
    const nw = bgImg.naturalWidth || 0;
    const nh = bgImg.naturalHeight || 0;
    if (nw > 0 && nh > 0) {
      naturalW = nw;
      naturalH = nh;
      stageEl.style.aspectRatio = `${nw} / ${nh}`;
      stageEl.classList.add('has-bg');
      backdropPrefsByKey.set(prefKey, { hidden: bgHidden, naturalWidth: nw, naturalHeight: nh });
      if (ratioEl) ratioEl.textContent = formatRatioBadge(nw, nh);
      if (hintEl) hintEl.textContent = '';
      renderOverlay();
    } else {
      stageEl.classList.remove('has-bg');
      stageEl.classList.add('is-bg-error');
      if (hintEl) hintEl.textContent = 'Chưa tải được ảnh nền — vẫn có thể kéo vẽ vùng/vạch bình thường.';
    }
  }

  function onBgError() {
    if (destroyed || activeSnapGen !== snapGen || !stageEl.isConnected) return;
    stageEl.classList.remove('is-bg-loading', 'has-bg');
    stageEl.classList.add('is-bg-error');
    if (refreshBtn && refreshBtn.isConnected) setBusy(refreshBtn, false);
    if (hintEl) hintEl.textContent = 'Chưa tải được ảnh nền — vẫn có thể kéo vẽ vùng/vạch bình thường.';
  }

  function loadSnapshot(forceRefresh = false) {
    if (destroyed || !bgImg || !stageEl.isConnected || !camId) {
      stageEl.classList.remove('is-bg-loading');
      return;
    }
    activeSnapGen = ++snapGen;
    stageEl.classList.add('is-bg-loading');
    stageEl.classList.remove('is-bg-error');
    if (hintEl) hintEl.textContent = '';
    if (forceRefresh && refreshBtn) setBusy(refreshBtn, true, 'Đang chụp...');
    const ts = nextSnapTs();
    const params = {
      id: camId,
      channel,
      stream,
      timeoutSeconds,
      _t: ts,
    };
    if (forceRefresh) params._r = ts;
    bgImg.src = buildApiUrl('api/snapshot', params);
  }

  /* ---------- Toolbar Buttons & Resize Observer ---------- */

  function onResetClick() {
    points = defaultPointsForMode(mode, opts.defaultPoints);
    renderOverlay();
    emitChange(true);
  }

  function onRefreshClick() {
    loadSnapshot(true);
  }

  function onBgToggleClick() {
    bgHidden = !bgHidden;
    stageEl.classList.toggle('is-bg-hidden', bgHidden);
    bgToggleBtn.setAttribute('aria-pressed', bgHidden ? 'false' : 'true');
    bgToggleBtn.classList.toggle('is-active', !bgHidden);
    bgToggleBtn.title = bgHidden ? 'Hiện lại ảnh nền camera' : 'Ẩn ảnh nền để xem khung thuần';
    backdropPrefsByKey.set(prefKey, {
      hidden: bgHidden,
      naturalWidth: naturalW,
      naturalHeight: naturalH,
    });
  }

  let resizeObs = null;
  if (typeof ResizeObserver === 'function') {
    resizeObs = new ResizeObserver(() => {
      if (!destroyed && mode === 'line') renderOverlay();
    });
    resizeObs.observe(stageEl);
  }

  stageEl.addEventListener('pointerdown', onStagePointerDown);
  stageEl.addEventListener('pointermove', onStagePointerMove);
  stageEl.addEventListener('pointerup', endDrag);
  stageEl.addEventListener('pointercancel', endDrag);
  handlesEl.addEventListener('keydown', onHandleKeyDown);
  bgImg.addEventListener('load', onBgLoad);
  bgImg.addEventListener('error', onBgError);
  resetBtn?.addEventListener('click', onResetClick);
  refreshBtn?.addEventListener('click', onRefreshClick);
  bgToggleBtn?.addEventListener('click', onBgToggleClick);

  renderOverlay();
  loadSnapshot(false);

  return {
    getPoints() {
      return clonePoints(points);
    },
    setPoints(nextPoints, { silent = false } = {}) {
      points = normalizePoints(nextPoints, mode, opts.defaultPoints);
      renderOverlay();
      if (!silent) emitChange(false);
    },
    setMode(nextMode, nextPoints, nextOpts = {}) {
      mode = nextMode === 'line' ? 'line' : 'polygon';
      if (nextOpts.accent) {
        accent = nextOpts.accent;
        rootEl.dataset.accent = accent;
      }
      rootEl.dataset.mode = mode;
      if (titleEl && nextOpts.title) titleEl.textContent = nextOpts.title;
      if (instructionsEl) instructionsEl.textContent = modeHint();
      if (resetBtn) resetBtn.textContent = resetLabel();
      points = normalizePoints(nextPoints, mode, nextOpts.defaultPoints || opts.defaultPoints);
      renderOverlay();
    },
    setDisabled(nextDisabled) {
      disabled = !!nextDisabled;
      stageEl.classList.toggle('is-roi-disabled', disabled);
    },
    refreshSnapshot(force = true) {
      loadSnapshot(force);
    },
    destroy() {
      if (destroyed) return;
      destroyed = true;
      snapGen++;
      dragState = null;
      resizeObs?.disconnect();
      stageEl.removeEventListener('pointerdown', onStagePointerDown);
      stageEl.removeEventListener('pointermove', onStagePointerMove);
      stageEl.removeEventListener('pointerup', endDrag);
      stageEl.removeEventListener('pointercancel', endDrag);
      handlesEl.removeEventListener('keydown', onHandleKeyDown);
      bgImg.removeEventListener('load', onBgLoad);
      bgImg.removeEventListener('error', onBgError);
      resetBtn?.removeEventListener('click', onResetClick);
      refreshBtn?.removeEventListener('click', onRefreshClick);
      bgToggleBtn?.removeEventListener('click', onBgToggleClick);
    },
  };
}
