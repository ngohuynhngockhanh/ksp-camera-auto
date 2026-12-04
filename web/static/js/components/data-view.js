/**
 * DataView: Dual-mode desktop INUT Operator Table <-> mobile Expandable Action Cards
 * with filter -> sort -> page pipeline and page-scoped selection.
 */
import { escapeHtml } from '../core/dom.js';

export function sortRows(rows, sortKey, sortDir, accessors = {}) {
  if (!sortKey) return rows;
  const dir = sortDir === 'desc' ? -1 : 1;
  const getter = accessors[sortKey] || (r => r[sortKey]);
  return [...rows].sort((a, b) => {
    const va = getter(a);
    const vb = getter(b);
    if (typeof va === 'number' && typeof vb === 'number') return (va - vb) * dir;
    return String(va ?? '').localeCompare(String(vb ?? ''), 'vi', { numeric: true }) * dir;
  });
}

export function pageRows(rows, page, pageSize) {
  const total = rows.length;
  const size = Math.max(1, Number(pageSize) || 25);
  const maxPage = Math.max(1, Math.ceil(total / size));
  const safePage = Math.min(Math.max(1, Number(page) || 1), maxPage);
  const start = (safePage - 1) * size;
  return { slice: rows.slice(start, start + size), page: safePage, maxPage, total, start };
}

/**
 * Create a reusable DataView controller attached to a container.
 * Renders desktop table inside `.table-scroll` (when >=768px) or `.dv-cards` (when <=767px),
 * plus `.dv-pager` controls.
 */
export function createDataView({
  container,
  rowKey = r => r.id,
  renderDesktopTable,
  renderMobileCard,
  emptyHtml = '<div class="empty">Không có dữ liệu phù hợp.</div>',
  pageSize = 25,
  defaultSortKey = '',
  defaultSortDir = 'asc',
  sortAccessors = {},
}) {
  let state = {
    rows: [],
    page: 1,
    pageSize,
    sortKey: defaultSortKey,
    sortDir: defaultSortDir,
    selected: new Set(),
  };

  const mq = window.matchMedia('(max-width: 767px)');
  const onMqChange = () => render();
  mq.addEventListener('change', onMqChange);

  function renderPager(paged) {
    if (paged.total <= state.pageSize && paged.maxPage <= 1) return '';
    return `<div class="dv-pager">
      <span>Hiển thị ${paged.total ? paged.start + 1 : 0}–${Math.min(paged.start + state.pageSize, paged.total)} / ${paged.total}</span>
      <div style="display:flex;gap:6px;align-items:center">
        <button type="button" class="btn btn-ghost btn-sm" data-dv-page="${paged.page - 1}" ${paged.page <= 1 ? 'disabled' : ''}>‹ Trước</button>
        <span class="tabular-nums">${paged.page}/${paged.maxPage}</span>
        <button type="button" class="btn btn-ghost btn-sm" data-dv-page="${paged.page + 1}" ${paged.page >= paged.maxPage ? 'disabled' : ''}>Sau ›</button>
      </div>
    </div>`;
  }

  function render() {
    if (!container) return;
    const sorted = sortRows(state.rows, state.sortKey, state.sortDir, sortAccessors);
    const paged = pageRows(sorted, state.page, state.pageSize);
    state.page = paged.page;

    if (!paged.total) {
      container.innerHTML = emptyHtml;
      return;
    }

    if (mq.matches && typeof renderMobileCard === 'function') {
      container.innerHTML = `<div class="dv-cards">${paged.slice.map(r => renderMobileCard(r, state)).join('')}</div>${renderPager(paged)}`;
    } else {
      container.innerHTML = `<div class="table-scroll">${renderDesktopTable(paged.slice, state)}</div>${renderPager(paged)}`;
    }

    container.querySelectorAll('[data-dv-page]').forEach(btn => {
      btn.addEventListener('click', () => {
        state.page = parseInt(btn.dataset.dvPage, 10) || 1;
        render();
      });
    });
  }

  return {
    setRows(rows, resetPage = false) {
      state.rows = Array.isArray(rows) ? rows : [];
      if (resetPage) state.page = 1;
      render();
    },
    setSort(key) {
      if (state.sortKey === key) state.sortDir = state.sortDir === 'asc' ? 'desc' : 'asc';
      else { state.sortKey = key; state.sortDir = 'asc'; }
      render();
    },
    setPageSize(n) { state.pageSize = Math.max(1, n); state.page = 1; render(); },
    getSelectedIds() { return Array.from(state.selected); },
    toggleSelect(id, checked) {
      if (checked) state.selected.add(id);
      else state.selected.delete(id);
    },
    selectVisible(checked) {
      const sorted = sortRows(state.rows, state.sortKey, state.sortDir, sortAccessors);
      const { slice } = pageRows(sorted, state.page, state.pageSize);
      for (const r of slice) {
        const k = rowKey(r);
        if (checked) state.selected.add(k);
        else state.selected.delete(k);
      }
      render();
    },
    render,
    destroy() { mq.removeEventListener('change', onMqChange); },
  };
}
