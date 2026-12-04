/**
 * SSEJobRunner: unified runner for all 5 POST SSE routes
 * (/api/apply, /api/password, /api/password/restore, /api/scan/try-password, /api/firmware/apply).
 * Renders a dockable SheetModal + Topbar progress pill + optional wakeLock guard.
 */
import { api } from '../core/api.js';
import { escapeHtml } from '../core/dom.js';
import { store } from '../core/store.js';
import { openSheetModal } from './sheet-modal.js';

let activeController = null;
let wakeLock = null;

async function acquireWakeLock() {
  try {
    if ('wakeLock' in navigator && !wakeLock) {
      wakeLock = await navigator.wakeLock.request('screen');
    }
  } catch (_) {}
}

function releaseWakeLock() {
  try { wakeLock?.release(); } catch (_) {}
  wakeLock = null;
}

export function renderJobPill(pillEl) {
  if (!pillEl) return;
  const active = store.get('jobs.active');
  if (!active || active.finished) {
    pillEl.hidden = true;
    return;
  }
  pillEl.hidden = false;
  pillEl.textContent = `⚡ ${active.title}: ${active.done}/${active.total || '?'}`;
}

export function openJobRunnerModal() {
  const dlg = document.getElementById('sse-job-dialog');
  if (dlg) openSheetModal(dlg, { size: 'wide', mobileSheet: true });
}

function syncJobDialogDOM(job) {
  const titleEl = document.getElementById('sse-job-title');
  const subEl = document.getElementById('sse-job-sub');
  const listEl = document.getElementById('sse-job-list');
  const cancelBtn = document.getElementById('sse-job-cancel');
  if (titleEl) titleEl.textContent = job.title;
  if (subEl) {
    subEl.textContent = job.finished
      ? (job.error ? `Lỗi: ${job.error}` : `Hoàn tất ${job.done}/${job.total} thiết bị`)
      : `Đang chạy ${job.done}/${job.total}${job.warnKeepAwake ? ' — Giữ màn hình bật, không khóa máy' : ''}`;
  }
  if (cancelBtn) cancelBtn.disabled = !!job.finished;
  if (listEl) {
    listEl.innerHTML = job.items.map(it => {
      const badge = it.ok === true ? '<span class="badge badge-ok">OK</span>'
        : it.ok === false ? '<span class="badge badge-err">Lỗi</span>'
        : '<span class="badge badge-info">Đang chạy</span>';
      return `<div class="sse-runner-row">
        <div>
          <strong>${escapeHtml(it.name || it.id)}</strong> <span class="mono muted">${escapeHtml(it.host || '')}</span>
          <div class="muted">${escapeHtml(it.detail || '')}</div>
        </div>
        ${badge}
      </div>`;
    }).join('');
  }
}

export async function runSseJob({
  path,
  body,
  title,
  total = 0,
  warnKeepAwake = false,
  openSheet = true,
  onEvent,
}) {
  if (activeController) activeController.abort();
  activeController = new AbortController();

  const job = {
    path, title, done: 0, total, finished: false, error: '', warnKeepAwake, items: [],
  };
  store.set('jobs.active', job);
  if (warnKeepAwake) await acquireWakeLock();
  if (openSheet) openJobRunnerModal();
  syncJobDialogDOM(job);

  const upsertItem = (id, patch) => {
    let item = job.items.find(x => x.id === id);
    if (!item) { item = { id, ...patch }; job.items.push(item); }
    else Object.assign(item, patch);
  };

  try {
    await api.streamPost(path, body, ev => {
      if (ev.type === 'device_start' || ev.type === 'start') {
        if (ev.total) job.total = ev.total;
        upsertItem(ev.deviceId || ev.host || ev.target || String(job.items.length + 1), {
          name: ev.name || ev.target || ev.deviceId,
          host: ev.host || '',
          detail: ev.phase || 'Bắt đầu...',
          ok: null,
        });
      } else if (ev.type === 'step' || ev.type === 'phase') {
        upsertItem(ev.deviceId || ev.host, {
          detail: ev.message || `${ev.phase || ev.step}: ${ev.detail || `${ev.progress ?? ''}%`}`,
        });
      } else if (ev.type === 'device_done' || ev.type === 'result') {
        job.done += 1;
        upsertItem(ev.deviceId || ev.host || ev.target, {
          name: ev.name || ev.target || ev.deviceId,
          host: ev.host || '',
          ok: !!ev.ok,
          detail: ev.err || ev.error || ev.message || (ev.ok ? 'Thành công' : 'Thất bại'),
        });
      } else if (ev.type === 'done') {
        job.finished = true;
      }
      store.set('jobs.active', { ...job, items: [...job.items] });
      syncJobDialogDOM(job);
      if (onEvent) onEvent(ev, job);
    }, { signal: activeController.signal });
    job.finished = true;
  } catch (err) {
    job.finished = true;
    job.error = err.name === 'AbortError' ? 'Đã hủy bởi người dùng' : err.message;
  } finally {
    releaseWakeLock();
    activeController = null;
    store.set('jobs.active', { ...job, items: [...job.items] });
    syncJobDialogDOM(job);
  }
  return job;
}

export function abortActiveSseJob() {
  if (activeController) activeController.abort();
}
