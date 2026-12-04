// HiDPI Touch Canvas Timeline Scrubber (<12 KB, zero deps).
const STEPS = [10e3, 30e3, 60e3, 300e3, 900e3, 1800e3, 3600e3, 7200e3, 14400e3, 21600e3, 43200e3, 86400e3];
const IDS = ['playhead', 'cutStart', 'cutEnd'];
const M = Math, rd = M.round, fin = Number.isFinite;
const pad = (n) => String(n).padStart(2, '0');
const cl = (v, a, b) => M.max(a, M.min(b, v));
const msOf = (t) => (t instanceof Date ? t.getTime() : Number(t));
const fHMS = (ms) => { const d = new Date(ms); return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`; };
const fTick = (ms, st) => { const d = new Date(ms); return st < 60e3 ? fHMS(ms) : (!d.getHours() && !d.getMinutes() ? `${pad(d.getDate())}/${pad(d.getMonth() + 1)}` : `${pad(d.getHours())}:${pad(d.getMinutes())}`); };
const fSpan = (ms) => { const s = rd(ms / 1e3), m = rd(s / 60); return s < 120 ? `${s}s` : (m < 120 ? `${m}p` : `${(m / 60).toFixed(m % 60 ? 1 : 0)}h`); };

export function createTimelineScrubber(container, opts = {}) {
  const zMin = opts.zoomMin || 10e3, zMax = opts.zoomMax || 72 * 3600e3, H = opts.height || 160, now = Date.now(), root = document.documentElement;
  let ws = now - 3600e3, we = now, segs = [], act = 'playhead', W = 300, dpr = 1, drag = null, pinch = null, wasPinch = false, raf = 0, dead = false;
  const mk = { playhead: now, cutStart: now - 300e3, cutEnd: now - 60e3 }, ls = { timechange: new Set(), timechanged: new Set(), click: new Set() }, pts = new Map();

  container.innerHTML = `<div class="rv-scrubber-bar"><div class="rv-scrubber-meta"><span class="rv-scrubber-playtime tabular-nums" data-testid="scrubber-playhead-time"></span><span class="rv-scrubber-span tabular-nums" data-testid="scrubber-window-span"></span></div><div class="rv-scrubber-zoom"><button type="button" class="btn btn-sm btn-ghost rv-zoom-btn" data-testid="scrubber-zoom-out" aria-label="Thu nhỏ">−</button><button type="button" class="btn btn-sm btn-ghost rv-zoom-btn" data-testid="scrubber-zoom-in" aria-label="Phóng to">+</button></div></div><canvas class="rv-scrubber-canvas" data-testid="review-timeline-canvas" tabindex="0" role="slider" aria-label="Timeline"></canvas>`;

  const q = (id) => container.querySelector(`[data-testid="${id}"]`);
  const pLbl = q('scrubber-playhead-time'), sLbl = q('scrubber-window-span'), cv = q('review-timeline-canvas'), c = cv.getContext('2d');
  cv.style.cssText = `touch-action:none;height:${H}px`;
  q('scrubber-zoom-out').onclick = () => api.zoom(1.6);
  q('scrubber-zoom-in').onclick = () => api.zoom(.625);

  const sp = () => M.max(1, we - ws);
  const t2x = (ms) => ((ms - ws) / sp()) * W;
  const x2t = (x) => ws + (x / M.max(1, W)) * sp();
  const emit = (ev, d) => { for (const fn of ls[ev] || []) fn(d); };
  const sched = () => { if (!dead && !raf) raf = requestAnimationFrame(() => { raf = 0; draw(); }); };
  const rr = (x, y, w, h, r) => { c.beginPath(); c.roundRect ? c.roundRect(x, y, w, h, r) : c.rect(x, y, w, h); };
  const ln = (a, b, x, y) => { c.moveTo(a, b); c.lineTo(x, y); };

  function rects() {
    const px = t2x(mk.playhead), sx = t2x(mk.cutStart), ex = t2x(mk.cutEnd);
    return {
      playhead: { x: px, px: cl(px - 40, 2, M.max(2, W - 82)), py: 6, w: 80, h: 28, y0: 0, y1: 44, col: '#ef4444', txt: `▶ ${fHMS(mk.playhead)}` },
      cutStart: { x: sx, px: cl(sx - 58, 2, M.max(2, W - 60)), py: 98, w: 58, h: 28, y0: 92, y1: 136, col: '#22c55e', txt: '◧ Đầu' },
      cutEnd: { x: ex, px: cl(ex, 2, M.max(2, W - 64)), py: 128, w: 62, h: 28, y0: 116, y1: 160, col: '#f59e0b', txt: 'Cuối ◨' },
    };
  }

  function hitTest(x, y, pType) {
    const rs = rects();
    for (const id of IDS) { const r = rs[id]; if (x >= r.px - 2 && x <= r.px + r.w + 2 && y >= r.py - 2 && y <= r.py + r.h + 2) return id; }
    let best = null, bd = Infinity;
    for (const id of IDS) {
      const r = rs[id], hw = M.max(r.w, 44) / 2, cx = r.px + r.w / 2, cy = r.py + r.h / 2;
      if (x >= cx - hw && x <= cx + hw && y >= r.y0 && y <= r.y1) { const d = M.hypot(x - cx, y - cy); if (d < bd) { bd = d; best = id; } }
    }
    if (best) return best;
    if (pType === 'mouse' && y >= 44 && y <= 84) for (const id of IDS) if (M.abs(x - rs[id].x) <= 8) return id;
    return null;
  }

  function draw() {
    if (dead || !c) return;
    const cs = getComputedStyle(container), tok = (k, fb) => cs.getPropertyValue(k).trim() || fb;
    const lt = root.dataset.theme === 'light', ty = 44, th = 34, s0 = sp();
    pLbl.textContent = `▶ ${fHMS(mk.playhead)}`; sLbl.textContent = `Khung ${fSpan(s0)}`;
    cv.setAttribute('aria-valuenow', String(rd(mk[act] / 1e3)));

    c.save(); c.setTransform(dpr, 0, 0, dpr, 0, 0); c.clearRect(0, 0, W, H);
    c.fillStyle = lt ? 'rgba(15,23,42,.06)' : 'rgba(15,23,42,.45)'; c.fillRect(0, ty, W, th);
    c.strokeStyle = tok('--border', '#334155'); c.lineWidth = 1;
    c.beginPath(); ln(0, ty + .5, W, ty + .5); ln(0, ty + th + .5, W, ty + th + .5); c.stroke();

    const step = STEPS.find(s => s >= (68 / M.max(1, W)) * s0) || STEPS[11];
    const tz = new Date(ws).getTimezoneOffset() * 60e3;
    c.font = '11px monospace'; c.textAlign = 'center'; c.textBaseline = 'middle';
    for (let t = M.ceil((ws - tz) / step) * step + tz; t <= we; t += step) {
      const x = rd(t2x(t)) + .5;
      if (x < 2 || x > W - 2) continue;
      c.strokeStyle = lt ? 'rgba(15,23,42,.08)' : 'rgba(148,163,184,.14)';
      c.beginPath(); ln(x, ty, x, ty + th + 4); c.stroke();
      c.fillStyle = tok('--muted', '#94a3b8'); c.fillText(fTick(t, step), cl(x, 24, W - 24), 88);
    }

    const acc = tok('--accent', '#38bdf8');
    for (const s of segs) {
      if (s.end < ws || s.start > we) continue;
      const x0 = cl(t2x(s.start), 0, W), w = M.max(2, cl(t2x(s.end), 0, W) - x0);
      c.fillStyle = s.isEvent ? '#a855f7' : acc;
      rr(x0, s.isEvent ? ty + 3 : ty + 5, w, s.isEvent ? th - 6 : th - 10, 3); c.fill();
    }

    const rs = rects(), sL = cl(M.min(rs.cutStart.x, rs.cutEnd.x), 0, W), sR = cl(M.max(rs.cutStart.x, rs.cutEnd.x), 0, W);
    if (sR > sL) { c.fillStyle = lt ? 'rgba(34,197,94,.18)' : 'rgba(52,211,153,.22)'; c.fillRect(sL, ty, sR - sL, th); }

    const drawH = (id, y0, y1) => {
      const r = rs[id], cx = cl(r.x, 1, W - 1), my = r.py + r.h / 2;
      c.strokeStyle = r.col; c.lineWidth = id === 'playhead' ? 2.5 : 2;
      c.beginPath(); ln(cx, y0, cx, y1);
      if (r.x >= -20 && r.x <= W + 20) ln(cx, my, cl(cx, r.px, r.px + r.w), my);
      c.stroke(); c.fillStyle = lt ? '#0f172a' : '#111827'; rr(r.px, r.py, r.w, r.h, 7); c.fill();
      c.lineWidth = act === id ? 2.5 : 1.8; c.stroke();
      c.fillStyle = '#f8fafc'; c.font = '600 11px sans-serif'; c.fillText(r.txt, r.px + r.w / 2, my + .5);
    };
    drawH('cutStart', ty, 112); drawH('cutEnd', ty, 142); drawH('playhead', 34, 96);
    if (!segs.length) { c.fillStyle = tok('--text-2', '#cbd5e1'); c.globalAlpha = .45; c.font = '11px sans-serif'; c.fillText('Chưa có bản ghi', W / 2, ty + th / 2); }
    c.restore();
  }

  function resize() {
    if (dead) return;
    W = M.max(200, rd(cv.clientWidth || container.clientWidth || 300));
    dpr = M.min(window.devicePixelRatio || 1, 3);
    cv.width = rd(W * dpr); cv.height = rd(H * dpr); draw();
  }

  const posOf = (e) => { const r = cv.getBoundingClientRect(); return { x: e.clientX - r.left, y: e.clientY - r.top }; };
  const d2 = (a, b) => M.max(10, M.hypot(b.x - a.x, b.y - a.y));

  function onDown(e) {
    cv.focus({ preventScroll: true }); try { cv.setPointerCapture(e.pointerId); } catch (_) {}
    const p = posOf(e); pts.set(e.pointerId, p);
    if (pts.size === 2) { const [a, b] = [...pts.values()]; pinch = { d: d2(a, b), mx: (a.x + b.x) / 2, s: ws, e: we }; drag = null; wasPinch = true; return; }
    if (pts.size > 2) return;
    wasPinch = false;
    const hit = hitTest(p.x, p.y, e.pointerType);
    if (hit) { act = hit; const rx = t2x(mk[hit]); drag = { t: 'h', id: hit, off: (rx < 0 || rx > W) ? 0 : p.x - rx }; sched(); }
    else drag = { t: 'p', x0: p.x, ws, we, mv: false };
  }

  function onMove(e) {
    if (!pts.has(e.pointerId)) return;
    const p = posOf(e); pts.set(e.pointerId, p);
    if (pts.size === 2 && pinch) {
      const [a, b] = [...pts.values()], base = pinch.e - pinch.s, n = cl(rd(base * (pinch.d / d2(a, b))), zMin, zMax);
      ws = rd(pinch.s + base * cl(pinch.mx / W, 0, 1) - n * cl(((a.x + b.x) / 2) / W, 0, 1)); we = ws + n; sched(); return;
    }
    if (!drag) return;
    if (drag.t === 'h') { const t = cl(rd(x2t(p.x - drag.off)), ws, we); mk[drag.id] = t; sched(); emit('timechange', { id: drag.id, time: new Date(t) }); }
    else { const dx = p.x - drag.x0; if (M.abs(dx) > 6) drag.mv = true; if (drag.mv) { const sh = rd((-dx / W) * (drag.we - drag.ws)); ws = drag.ws + sh; we = drag.we + sh; sched(); } }
  }

  function onUp(e) {
    const p = posOf(e); pts.delete(e.pointerId); if (pts.size < 2) pinch = null;
    if (!drag) return;
    const cur = drag; drag = null;
    if (cur.t === 'h') emit('timechanged', { id: cur.id, time: new Date(mk[cur.id]) });
    else if (!cur.mv && !wasPinch) emit('click', { time: new Date(rd(x2t(p.x))) });
  }

  const onWheel = (e) => { e.preventDefault(); api.zoom(e.deltaY > 0 ? 1.25 : .8, cl(posOf(e).x / W, 0, 1)); };
  function onKey(e) {
    const k = e.key;
    if (k.length === 1 && '123'.includes(k)) { act = IDS[+k - 1]; sched(); return; }
    if (k === '+' || k === '=' || k === '-' || k === '_') { e.preventDefault(); api.zoom(k === '+' || k === '=' ? .65 : 1.5); return; }
    if (k !== 'ArrowLeft' && k !== 'ArrowRight') return;
    e.preventDefault(); mk[act] += (k === 'ArrowRight' ? 1 : -1) * (e.shiftKey ? 30e3 : 5e3);
    sched(); const p = { id: act, time: new Date(mk[act]) }; emit('timechange', p); emit('timechanged', p);
  }

  const evs = [['pointerdown', onDown], ['pointermove', onMove], ['pointerup', onUp], ['pointercancel', onUp], ['wheel', onWheel, { passive: false }], ['keydown', onKey]];
  evs.forEach(([k, fn, o]) => cv.addEventListener(k, fn, o));
  const ro = window.ResizeObserver ? new ResizeObserver(resize) : null; ro?.observe(container);
  const mo = new MutationObserver(sched); mo.observe(root, { attributes: true, attributeFilter: ['data-theme'] });
  resize();

  const api = {
    setSegments(l) { segs = (l || []).map(s => ({ start: msOf(s.start), end: msOf(s.end), isEvent: !!s.isEvent })).filter(s => fin(s.start) && fin(s.end) && s.end > s.start); sched(); },
    setWindow(a, b) { const s = msOf(a), e = msOf(b); if (fin(s) && fin(e) && e > s) { ws = s; we = s + cl(e - s, zMin, zMax); sched(); } },
    getWindow: () => ({ start: new Date(ws), end: new Date(we) }),
    setCustomTime(t, id) { const ms = msOf(t); if (fin(ms) && id in mk) { mk[id] = ms; sched(); } },
    getCustomTime: (id) => new Date(mk[id] ?? ws),
    zoom(f, r = .5) { const s0 = sp(), a = cl(r, 0, 1), n = cl(rd(s0 * f), zMin, zMax); ws = rd(ws + s0 * a - n * a); we = ws + n; sched(); },
    on(ev, fn) { if (!ls[ev]) return () => {}; ls[ev].add(fn); return () => ls[ev].delete(fn); },
    destroy() { dead = true; if (raf) cancelAnimationFrame(raf); ro?.disconnect(); mo.disconnect(); evs.forEach(([k, fn, o]) => cv.removeEventListener(k, fn, o)); container.innerHTML = ''; },
  };
  return api;
}
