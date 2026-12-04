/**
 * Phase 2b "Kết quả" tab: live log, progress bar, results table, and the one
 * device-job runner every POST-SSE flow goes through (bulk apply, password
 * change/restore, firmware, and the detail page's Video/Audio saves). Frames
 * are consumed by SSEJobRunner (topbar pill + optional sheet + wake lock) and
 * mirrored here into #apply-log / #apply-progress / #result-tbody.
 */
import { runSseJob, abortActiveSseJob } from '../components/sse-job-runner.js';
import { escapeHtml } from '../core/dom.js';

const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);

export function logTime() {
  const d = new Date();
  const p = n => String(n).padStart(2, '0');
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

/** Append one log line. `html` must already be escaped by the caller. */
export function logLine(html, cls) {
  const box = $('apply-log');
  if (!box) return;
  const line = document.createElement('div');
  line.innerHTML = `<span class="l-time">[${logTime()}]</span> <span class="${cls || ''}">${html}</span>`;
  box.appendChild(line);
  box.scrollTop = box.scrollHeight;
}

export function clearLog() {
  const box = $('apply-log');
  if (box) box.innerHTML = '';
}

/** setProgress(done, total, label) — done == null resets and hides the bar. */
export function setProgress(done, total, label) {
  const bar = $('apply-progress');
  const fill = $('apply-progress-fill');
  const text = $('apply-progress-label');
  if (!bar) return;
  if (done == null) {
    bar.classList.remove('active');
    if (fill) fill.style.transform = 'scaleX(0)';
    if (text) text.textContent = '';
    return;
  }
  bar.classList.add('active');
  const pct = total > 0 ? Math.max(0, Math.min(100, Math.round((done / total) * 100))) : 0;
  if (fill) fill.style.transform = `scaleX(${pct / 100})`;
  if (text) text.textContent = label || '';
}

export function setApplyMsg(text, cls) {
  const msg = $('apply-msg');
  if (!msg) return;
  msg.textContent = text || '';
  msg.className = 'msg' + (cls ? ' ' + cls : '');
}

export function renderResults(results) {
  const tbody = $('result-tbody');
  if (!tbody) return;
  if (!results || !results.length) {
    tbody.innerHTML = '<tr><td colspan="4" class="empty-hint">Chưa có kết quả.</td></tr>';
    return;
  }
  tbody.innerHTML = results.map(r => {
    const badge = r.ok
      ? '<span class="badge ok">✓ Thành công</span>'
      : '<span class="badge fail">✗ Thất bại</span>';
    let detail = '';
    if (r.steps && r.steps.length) {
      detail += '<ul class="steps">' + r.steps.map(s =>
        `<li class="${s.ok ? 'ok' : 'fail'}">${escapeHtml(s.step)}: ${escapeHtml(s.detail || '')}${s.err ? ' — ' + escapeHtml(s.err) : ''}</li>`
      ).join('') + '</ul>';
    }
    if (r.err) detail += `<div class="msg err">${escapeHtml(r.err)}</div>`;
    return `<tr>
        <td data-label="Camera">${escapeHtml(r.name || r.deviceId)}</td>
        <td data-label="Host">${escapeHtml(r.host || '')}</td>
        <td data-label="Trạng thái">${badge}</td>
        <td data-label="Chi tiết">${detail}</td>
      </tr>`;
  }).join('');
}

function startDevice(ev, results, byId, suffix) {
  setProgress(ev.index, ev.total, `Đang xử lý ${ev.index}/${ev.total}: ${ev.name || ev.deviceId}`);
  logLine(`▶ [${ev.index}/${ev.total}] ${escapeHtml(ev.name || ev.deviceId)} (${escapeHtml(ev.host || '')}) — ${suffix}`, 'l-info');
  const r = { deviceId: ev.deviceId, name: ev.name, host: ev.host, ok: true, steps: [] };
  byId[ev.deviceId] = r;
  results.push(r);
}

function finishDevice(ev, results, byId, okText) {
  let r = byId[ev.deviceId];
  if (!r) { r = { deviceId: ev.deviceId, name: ev.name, host: ev.host, steps: [] }; byId[ev.deviceId] = r; results.push(r); }
  r.ok = ev.ok;
  r.err = ev.err;
  if (ev.ok) logLine(`✓ ${escapeHtml(ev.name || ev.deviceId)}: ${escapeHtml(okText(ev))}`, 'l-ok');
  else logLine(`✗ ${escapeHtml(ev.name || ev.deviceId)}: LỖI — ${escapeHtml(ev.err || '')}`, 'l-err');
}

// Frame handlers: /api/apply, /api/password, /api/password/restore emit
// device_start/step/device_done; /api/firmware/apply emits phase frames.
const HANDLERS = {
  apply(results, byId) {
    return ev => {
      if (ev.type === 'device_start') startDevice(ev, results, byId, 'bắt đầu');
      else if (ev.type === 'step') {
        const text = ev.ok
          ? escapeHtml(ev.detail || '')
          : '✗ ' + escapeHtml(ev.detail || ev.err || '') + (ev.detail && ev.err ? ` — ${escapeHtml(ev.err)}` : '');
        logLine(`&nbsp;&nbsp;&nbsp;• ${escapeHtml(ev.step)}: ${text}`, ev.ok ? 'l-ok' : 'l-err');
        const r = byId[ev.deviceId];
        if (r) r.steps.push({ step: ev.step, detail: ev.detail, ok: ev.ok, err: ev.err });
      } else if (ev.type === 'device_done') finishDevice(ev, results, byId, () => 'HOÀN TẤT');
      else if (ev.type === 'done') { logLine('— Xong tất cả —', 'l-info'); setProgress(null); }
    };
  },
  firmware(results, byId) {
    return ev => {
      if (ev.type === 'device_start') startDevice(ev, results, byId, 'bắt đầu phiên Firmware');
      else if (ev.type === 'phase') {
        logLine(`&nbsp;&nbsp;&nbsp;• [${escapeHtml(ev.phase)}] ${escapeHtml(ev.message || '')}`, 'l-info');
        const r = byId[ev.deviceId];
        if (r && ['backup', 'dry_run_done', 'verify_and_restore'].includes(ev.phase)) {
          r.steps.push({ step: ev.phase, detail: ev.message, ok: true });
        }
      } else if (ev.type === 'device_done') finishDevice(ev, results, byId, e => e.message || 'HOÀN TẤT');
      else if (ev.type === 'done') { logLine('— Hoàn tất phiên Firmware —', 'l-info'); setProgress(null); }
    };
  },
};

/**
 * runDeviceJob streams one POST-SSE device job through runSseJob and mirrors
 * every frame into the Results tab. Resolves with per-device results; rejects
 * with the job's error (HTTP error, abort, dropped stream).
 */
export async function runDeviceJob({ path, body, title, total = 0, kind = 'apply', warnKeepAwake = false, openSheet = false }) {
  const results = [];
  const handle = (HANDLERS[kind] || HANDLERS.apply)(results, {});
  const job = await runSseJob({
    path, body, title, total, warnKeepAwake, openSheet,
    onEvent: ev => handle(ev),
  });
  if (job.error) {
    setProgress(null);
    throw new Error(job.error);
  }
  return results;
}

export function gotoResults() {
  if (location.hash !== '#cameras/results') location.hash = '#cameras/results';
}

/** recordRun stores the dashboard's "last run" summary and returns {ok, fail}. */
export function recordRun(type, results) {
  const ok = results.filter(r => r.ok).length;
  const run = { type, total: results.length, ok, fail: results.length - ok, time: logTime() };
  bridge().setLastRun?.(run);
  return run;
}

/** Drop cached probe info for devices a job just changed, then repaint the list. */
export function forgetProbes(results) {
  const cache = bridge().getProbeCache?.() || {};
  for (const r of results) if (r.ok) delete cache[r.deviceId];
  window.__kspCameras?.render?.();
}

export function initResultsView() {
  $('sse-job-cancel')?.addEventListener('click', () => abortActiveSseJob());
}
