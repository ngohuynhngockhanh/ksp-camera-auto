/**
 * Wave-1 Events Vietnamese FTS5 Search & Operator Feedback Module.
 *
 * Consumes:
 * - GET  /api/events/search?q=&device=&type=&plate=&feedback=&from=&to=&limit=&offset=
 * - POST /api/events/feedback  ({ event_id, feedback })
 */
import { api } from '../core/api.js';
import { escapeHtml, formatDateTime, setBusy } from '../core/dom.js';
import { showToast } from '../components/toast.js';

export const FEEDBACK_OPTIONS = [
  { value: 'confirmed', canonical: 'confirmed', label: 'Xác nhận', icon: '✅', tone: 'ok' },
  { value: 'false_alarm', canonical: 'false_positive', label: 'Báo giả', icon: '❌', tone: 'danger' },
  { value: 'family', canonical: 'known_person', label: 'Gia đình', icon: '👨‍👩‍👧', tone: 'info' },
  { value: 'guest', canonical: 'guest', label: 'Khách', icon: '🙋', tone: 'warn' },
];

export function feedbackMeta(raw) {
  const v = String(raw || '').trim().toLowerCase();
  return FEEDBACK_OPTIONS.find(o => o.value === v || o.canonical === v) || null;
}

export async function searchEvents(params = {}) {
  const clean = {};
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && String(v).trim() !== '') {
      clean[k] = String(v).trim();
    }
  }
  return api.get('api/events/search', clean);
}

export async function submitEventFeedback(eventId, feedback) {
  return api.post('api/events/feedback', {
    event_id: String(eventId || '').trim(),
    feedback: String(feedback || '').trim(),
  });
}

/**
 * Mounts an interactive Vietnamese FTS5 search & feedback verification panel
 * into container without mutating index.html or app.js.
 */
export function mountEventsFTSPanel(container, opts = {}) {
  if (!container) return null;
  const pageSize = Math.max(10, Math.min(200, Number(opts.limit) || 50));
  const isAdmin = typeof opts.isAdmin === 'function' ? opts.isAdmin : () => true;
  const state = { q: '', device: '', type: '', plate: '', feedback: '', offset: 0, total: 0, items: [] };

  container.innerHTML = `
    <div class="card" data-testid="w1-events-fts-panel">
      <div class="card-title">Tìm kiếm sự kiện toàn văn (FTS5 tiếng Việt)</div>
      <p class="card-sub">Hỗ trợ gõ không dấu tiếng Việt (kể cả đ → d), lọc biển số và gắn nhãn phản hồi độ chính xác AI.</p>
      <form class="w1-fts-form" style="display:flex;flex-wrap:wrap;gap:8px;margin-bottom:12px;">
        <input type="search" name="q" placeholder="Tìm nhanh (vd: xe do, cong truoc, 51A)..." style="flex:2;min-width:200px;" />
        <input type="text" name="device" placeholder="ID camera" style="flex:1;min-width:120px;" />
        <input type="text" name="type" placeholder="Loại (human, lpr, fire...)" style="flex:1;min-width:120px;" />
        <input type="text" name="plate" placeholder="Biển số" style="flex:1;min-width:110px;" />
        <select name="feedback" style="min-width:130px;">
          <option value="">Tất cả nhãn</option>
          <option value="confirmed">Đã xác nhận</option>
          <option value="false_alarm">Báo giả</option>
          <option value="family">Gia đình</option>
          <option value="guest">Khách</option>
        </select>
        <button class="btn btn-primary btn-sm" type="submit">Tìm kiếm</button>
      </form>
      <div class="w1-fts-summary muted" style="margin-bottom:8px;"></div>
      <div class="table-wrap">
        <table class="reflow">
          <thead>
            <tr>
              <th>Thời gian</th>
              <th>Camera</th>
              <th>Sự kiện</th>
              <th>Mô tả / Biển số</th>
              <th>Phản hồi</th>
            </tr>
          </thead>
          <tbody class="w1-fts-rows">
            <tr><td colspan="5" class="empty-hint">Nhập từ khóa hoặc bấm Tìm kiếm để tra cứu kho sự kiện.</td></tr>
          </tbody>
        </table>
      </div>
      <div class="w1-fts-pager" style="display:flex;justify-content:space-between;align-items:center;margin-top:10px;gap:8px;">
        <button class="btn btn-secondary btn-sm w1-fts-prev" type="button" disabled>Trang trước</button>
        <span class="muted w1-fts-page-info"></span>
        <button class="btn btn-secondary btn-sm w1-fts-next" type="button" disabled>Trang sau</button>
      </div>
    </div>
  `;

  const form = container.querySelector('.w1-fts-form');
  const tbody = container.querySelector('.w1-fts-rows');
  const summaryEl = container.querySelector('.w1-fts-summary');
  const prevBtn = container.querySelector('.w1-fts-prev');
  const nextBtn = container.querySelector('.w1-fts-next');
  const pageInfo = container.querySelector('.w1-fts-page-info');
  const submitBtn = form.querySelector('button[type="submit"]');

  function renderRows() {
    if (!state.items.length) {
      tbody.innerHTML = '<tr><td colspan="5" class="empty-hint">Không tìm thấy sự kiện phù hợp.</td></tr>';
    } else {
      const admin = isAdmin();
      tbody.innerHTML = state.items.map(ev => {
        const fb = feedbackMeta(ev.feedback);
        const fbBadge = fb
          ? `<span class="badge badge-${escapeHtml(fb.tone)}">${escapeHtml(fb.icon + ' ' + fb.label)}</span>`
          : '<span class="muted">Chưa đánh dấu</span>';
        const buttons = admin
          ? `<div style="display:flex;flex-wrap:wrap;gap:4px;margin-top:4px;">${FEEDBACK_OPTIONS.map(o =>
              `<button type="button" class="btn btn-secondary btn-xs w1-fb-btn" data-id="${escapeHtml(ev.id)}" data-fb="${escapeHtml(o.value)}" title="${escapeHtml(o.label)}">${escapeHtml(o.icon)}</button>`
            ).join('')}</div>`
          : '';
        const plateTag = ev.plate ? ` <span class="chip">${escapeHtml(ev.plate)}</span>` : '';
        return `<tr>
          <td data-label="Thời gian">${escapeHtml(formatDateTime(ev.ts_iso || ev.ts_unix * 1000))}</td>
          <td data-label="Camera"><strong>${escapeHtml(ev.device_name || ev.device_id)}</strong><div class="muted"><code>${escapeHtml(ev.device_id)}</code></div></td>
          <td data-label="Sự kiện"><span class="badge badge-info">${escapeHtml(ev.event_type)}</span></td>
          <td data-label="Mô tả">${escapeHtml(ev.summary || '—')}${plateTag}</td>
          <td data-label="Phản hồi">${fbBadge}${buttons}</td>
        </tr>`;
      }).join('');
    }
    summaryEl.textContent = `Tổng cộng: ${state.total} sự kiện`;
    const curPage = Math.floor(state.offset / pageSize) + 1;
    const totalPages = Math.max(1, Math.ceil(state.total / pageSize));
    pageInfo.textContent = `Trang ${curPage} / ${totalPages}`;
    prevBtn.disabled = state.offset <= 0;
    nextBtn.disabled = state.offset + pageSize >= state.total;
  }

  async function runSearch() {
    setBusy(submitBtn, true);
    try {
      const res = await searchEvents({
        q: state.q,
        device: state.device,
        type: state.type,
        plate: state.plate,
        feedback: state.feedback,
        limit: pageSize,
        offset: state.offset,
      });
      state.total = Number(res?.total || 0);
      state.items = Array.isArray(res?.items) ? res.items : [];
      renderRows();
    } catch (err) {
      showToast(`Lỗi tìm kiếm sự kiện: ${err.message}`, 'err');
    } finally {
      setBusy(submitBtn, false);
    }
  }

  form.addEventListener('submit', ev => {
    ev.preventDefault();
    const fd = new FormData(form);
    state.q = String(fd.get('q') || '').trim();
    state.device = String(fd.get('device') || '').trim();
    state.type = String(fd.get('type') || '').trim();
    state.plate = String(fd.get('plate') || '').trim();
    state.feedback = String(fd.get('feedback') || '').trim();
    state.offset = 0;
    runSearch();
  });

  prevBtn.addEventListener('click', () => {
    if (state.offset >= pageSize) {
      state.offset -= pageSize;
      runSearch();
    }
  });
  nextBtn.addEventListener('click', () => {
    if (state.offset + pageSize < state.total) {
      state.offset += pageSize;
      runSearch();
    }
  });

  tbody.addEventListener('click', async ev => {
    const btn = ev.target.closest('.w1-fb-btn');
    if (!btn) return;
    const eventId = btn.dataset.id;
    const fb = btn.dataset.fb;
    setBusy(btn, true);
    try {
      const res = await submitEventFeedback(eventId, fb);
      const item = state.items.find(x => x.id === eventId);
      if (item && res?.feedback !== undefined) item.feedback = res.feedback;
      renderRows();
      showToast('Đã lưu phản hồi sự kiện', 'ok');
    } catch (err) {
      showToast(`Không thể lưu phản hồi: ${err.message}`, 'err');
    } finally {
      setBusy(btn, false);
    }
  });

  return { refresh: runSearch, state };
}

window.KSPW1Modules = window.KSPW1Modules || {};
window.KSPW1Modules.eventsFts = {
  FEEDBACK_OPTIONS,
  feedbackMeta,
  searchEvents,
  submitEventFeedback,
  mountEventsFTSPanel,
};
