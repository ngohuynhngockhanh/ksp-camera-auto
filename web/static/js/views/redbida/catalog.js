/**
 * RedBida Catalog Table, Column Sort/Filter, Inline Editors & Image File Reader.
 */
import { escapeHtml } from '../../core/dom.js';
import {
  redbidaState,
  redbidaTableState,
  redbidaHooks,
  redbidaMeta,
  redbidaSetMessage,
  redbidaValueText,
  redbidaValuesEqual,
  redbidaUpdateMetrics,
} from './hub.js';

const TABLE_COLS = ['group', 'key', 'risk', 'current', 'draft', 'status'];
const RISK_ORDER = { editable: 1, 'confirm-required': 2, 'read-only-protected': 3, secret: 4, unknown: 5 };

export function redbidaGroups() {
  return Array.from(new Set(redbidaState.metas.map(m => m.group))).sort((a, b) => a.localeCompare(b, 'vi'));
}

export function redbidaRenderGroups() {
  const groups = redbidaGroups();
  const optionsHtml = '<option value="">Tất cả nhóm</option>' +
    groups.map(g => `<option value="${escapeHtml(g)}">${escapeHtml(g)}</option>`).join('');
  ['redbida-group', 'redbida-col-filter-group'].forEach(id => {
    const select = document.getElementById(id);
    if (!select) return;
    const selected = select.value;
    select.innerHTML = optionsHtml;
    select.value = selected;
  });
}

function statusRank(meta) {
  const item = redbidaState.values.get(meta.key);
  const dirty = redbidaState.drafts.has(meta.key);
  const result = redbidaState.results.get(meta.key);
  if (result?.error) return 1;
  if (dirty) return 2;
  if (result?.applied) return 3;
  if (item && item.exists) return 4;
  return 5;
}

export function redbidaSortMetas(metas) {
  if (redbidaTableState.sortDir === 'none' || !redbidaTableState.sortCol) return metas;
  const dir = redbidaTableState.sortDir === 'desc' ? -1 : 1;
  const col = redbidaTableState.sortCol;

  return [...metas].sort((a, b) => {
    if (col === 'group') {
      const diff = (a.group || '').localeCompare(b.group || '', 'vi');
      return diff !== 0 ? diff * dir : a.key.localeCompare(b.key, 'vi');
    }
    if (col === 'key') return a.key.localeCompare(b.key, 'vi') * dir;
    if (col === 'risk') {
      const diff = (RISK_ORDER[a.risk] || 99) - (RISK_ORDER[b.risk] || 99);
      return diff !== 0 ? diff * dir : a.key.localeCompare(b.key, 'vi');
    }
    if (col === 'current') {
      const curA = redbidaState.values.get(a.key)?.value;
      const curB = redbidaState.values.get(b.key)?.value;
      if (curA === undefined && curB !== undefined) return dir;
      if (curA !== undefined && curB === undefined) return -dir;
      const diff = redbidaValueText(curA).localeCompare(redbidaValueText(curB), 'vi', { numeric: true });
      return diff !== 0 ? diff * dir : a.key.localeCompare(b.key, 'vi');
    }
    if (col === 'draft') {
      const dirtyA = redbidaState.drafts.has(a.key);
      const dirtyB = redbidaState.drafts.has(b.key);
      if (dirtyA !== dirtyB) return (dirtyA ? -1 : 1) * dir;
      const diff = String(redbidaState.drafts.get(a.key) ?? '').localeCompare(String(redbidaState.drafts.get(b.key) ?? ''), 'vi', { numeric: true });
      return diff !== 0 ? diff * dir : a.key.localeCompare(b.key, 'vi');
    }
    if (col === 'status') {
      const diff = statusRank(a) - statusRank(b);
      return diff !== 0 ? diff * dir : a.key.localeCompare(b.key, 'vi');
    }
    return 0;
  });
}

export function redbidaFilteredMetas() {
  const globalSearch = (document.getElementById('redbida-search')?.value || '').trim().toLocaleLowerCase('vi');
  const globalGroup = document.getElementById('redbida-group')?.value || '';
  const globalDirtyOnly = document.getElementById('redbida-dirty-only')?.checked;

  const colVal = (c) => (document.getElementById(`redbida-col-filter-${c}`)?.value || redbidaTableState.colFilters[c] || '').trim();
  const fGroup = colVal('group');
  const fKey = colVal('key').toLocaleLowerCase('vi');
  const fRisk = colVal('risk');
  const fCurrent = colVal('current').toLocaleLowerCase('vi');
  const fDraft = colVal('draft');
  const fStatus = colVal('status');

  const filtered = redbidaState.metas.filter(meta => {
    if (globalGroup && meta.group !== globalGroup) return false;
    if (globalSearch && !(meta.key + ' ' + meta.label + ' ' + meta.group).toLocaleLowerCase('vi').includes(globalSearch)) return false;
    if (globalDirtyOnly && !redbidaState.drafts.has(meta.key)) return false;
    if (fGroup && meta.group !== fGroup) return false;
    if (fKey && !(meta.key + ' ' + meta.label).toLocaleLowerCase('vi').includes(fKey)) return false;
    if (fRisk && meta.risk !== fRisk) return false;

    const item = redbidaState.values.get(meta.key);
    const curText = redbidaValueText(item ? item.value : undefined).toLocaleLowerCase('vi');
    if (fCurrent && !curText.includes(fCurrent)) return false;

    const isDirty = redbidaState.drafts.has(meta.key);
    if (fDraft === 'dirty' && !isDirty) return false;
    if (fDraft === 'clean' && isDirty) return false;

    if (fStatus) {
      const result = redbidaState.results.get(meta.key);
      let status = item && item.exists ? 'Đã đọc' : 'Chưa có';
      if (result?.error) status = 'Lỗi';
      else if (isDirty) status = 'Đã sửa';
      else if (result?.applied) status = result.verified === false ? 'Đã ghi' : 'Đã xác minh';
      if (!status.includes(fStatus)) return false;
    }
    return true;
  });

  return redbidaSortMetas(filtered);
}

export function redbidaUpdateSortIcons() {
  TABLE_COLS.forEach(col => {
    const iconEl = document.getElementById(`redbida-sort-icon-${col}`);
    const thEl = document.querySelector(`.redbida-th-sort-row th[data-sort-col="${col}"]`);
    if (!iconEl) return;
    if (redbidaTableState.sortCol === col && redbidaTableState.sortDir !== 'none') {
      iconEl.textContent = redbidaTableState.sortDir === 'asc' ? '▲' : '▼';
      thEl?.classList.add('sort-active');
    } else {
      iconEl.textContent = '↕';
      thEl?.classList.remove('sort-active');
    }
  });
}

export function redbidaHandleSortClick(colName) {
  if (redbidaTableState.sortCol === colName) {
    if (redbidaTableState.sortDir === 'asc') redbidaTableState.sortDir = 'desc';
    else if (redbidaTableState.sortDir === 'desc') { redbidaTableState.sortDir = 'none'; redbidaTableState.sortCol = ''; }
    else redbidaTableState.sortDir = 'asc';
  } else {
    redbidaTableState.sortCol = colName;
    redbidaTableState.sortDir = 'asc';
  }
  redbidaUpdateSortIcons();
  redbidaRender();
}

export function redbidaResetAllFilters() {
  const searchInput = document.getElementById('redbida-search');
  if (searchInput) searchInput.value = '';
  const groupSelect = document.getElementById('redbida-group');
  if (groupSelect) groupSelect.value = '';
  const dirtyCheckbox = document.getElementById('redbida-dirty-only');
  if (dirtyCheckbox) dirtyCheckbox.checked = false;

  document.querySelectorAll('#redbida-group-pills button').forEach(p => {
    p.classList.toggle('active', p.dataset.pillGroup === '');
  });
  TABLE_COLS.forEach(col => {
    const el = document.getElementById(`redbida-col-filter-${col}`);
    if (el) el.value = '';
    redbidaTableState.colFilters[col] = '';
  });

  redbidaRender();
  redbidaSetMessage('Đã đặt lại toàn bộ bộ lọc bảng key.', '');
}

export function redbidaEditor(meta, value) {
  if (!meta.editable) return `<code class="redbida-protected-value">${escapeHtml(redbidaValueText(value))}</code>`;
  const draft = redbidaState.drafts.has(meta.key) ? redbidaState.drafts.get(meta.key) : value;
  if (meta.valueType === 'boolean') {
    return `<select data-red-key="${escapeHtml(meta.key)}"><option value="true" ${draft === true ? 'selected' : ''}>true</option><option value="false" ${draft === false ? 'selected' : ''}>false</option></select>`;
  }
  if (meta.valueType === 'json') {
    let text = '';
    try { text = JSON.stringify(draft, null, 2); } catch (e) { text = String(draft ?? ''); }
    return `<textarea data-red-key="${escapeHtml(meta.key)}" rows="3">${escapeHtml(text)}</textarea>`;
  }
  if (meta.key === 'ui_tabs_links') {
    return `<div class="redbida-editor"><textarea data-red-key="${escapeHtml(meta.key)}" rows="4" style="font-family:var(--font-mono, monospace);font-size:0.8rem;">${escapeHtml(draft == null ? '' : String(draft))}</textarea></div>`;
  }
  const type = meta.valueType === 'number' ? 'number' : 'text';
  const file = meta.valueType === 'image'
    ? `<div class="redbida-file-row"><input class="redbida-file" type="file" accept="image/png,image/jpeg,image/webp" data-red-file="${escapeHtml(meta.key)}"><button class="btn btn-secondary btn-sm redbida-upload-logo-btn" type="button" data-red-upload="${escapeHtml(meta.key)}">⬆ Tải lên Box</button></div>`
    : '';
  let preview = '';
  if (meta.valueType === 'image' && typeof draft === 'string' && /^(?:data:image\/|https?:\/\/|\/)/.test(draft)) {
    preview = `<div class="redbida-checkerboard" style="display:inline-flex;padding:3px;border-radius:4px;margin-top:4px;"><img class="redbida-logo-preview" src="${escapeHtml(draft)}" alt="preview"></div>`;
  }
  let bgPreview = '';
  if (meta.key === 'ui_bg') {
    const bgVal = draft == null ? '' : String(draft);
    bgPreview = `<div class="redbida-gradient-preview-wrap" style="margin-top:6px;"><div class="redbida-gradient-preview redbida-row-bg-preview" data-preview-key="ui_bg" style="background: ${escapeHtml(bgVal || 'transparent')}; height: 32px; min-height: 32px; padding: 0.25rem 0.5rem; border-radius: 4px; display: flex; align-items: center; justify-content: space-between;"><span class="redbida-preview-title" style="font-size:0.75rem; font-weight:600; text-shadow:0 1px 2px rgba(0,0,0,0.8);">Gradient Preview</span><span style="font-size:0.68rem; opacity:0.8; font-family:var(--font-mono, monospace);">ui_bg</span></div></div>`;
  }
  return `<div class="redbida-editor"><input type="${type}" data-red-key="${escapeHtml(meta.key)}" value="${escapeHtml(draft == null ? '' : String(draft))}">${file}${preview}${bgPreview}</div>`;
}

export function redbidaRender() {
  const tbody = document.getElementById('redbida-tbody');
  if (!tbody) return;
  const metas = redbidaFilteredMetas();

  const summaryEl = document.getElementById('redbida-table-meta-summary');
  if (summaryEl) {
    summaryEl.textContent = `Hiển thị ${metas.length}/${redbidaState.metas.length} key OTA-MQTT. Click tiêu đề cột để sắp xếp.`;
  }

  if (!metas.length) {
    tbody.innerHTML = '<tr><td colspan="6" class="empty-hint">Không có key khớp bộ lọc. Bấm "Xóa tất cả bộ lọc" để xem toàn bộ.</td></tr>';
    redbidaUpdateMetrics();
    return;
  }
  tbody.innerHTML = metas.map(meta => {
    const item = redbidaState.values.get(meta.key);
    const value = item ? item.value : undefined;
    const dirty = redbidaState.drafts.has(meta.key);
    const result = redbidaState.results.get(meta.key);
    let status = item && item.exists ? 'Đã đọc' : 'Chưa có';
    if (result?.error) status = `Lỗi: ${result.error}`;
    else if (dirty) status = 'Đã sửa';
    else if (result?.applied) status = result.verified === false ? 'Đã ghi' : 'Đã xác minh';
    return `<tr data-red-row="${escapeHtml(meta.key)}" class="${dirty ? 'redbida-dirty' : ''}">
      <td data-label="Nhóm">${escapeHtml(meta.group)}</td>
      <td data-label="Key"><code>${escapeHtml(meta.key)}</code><br><span class="muted">${escapeHtml(meta.label)}</span></td>
      <td data-label="Risk"><span class="badge redbida-risk-${escapeHtml(meta.risk)}">${escapeHtml(meta.risk)}</span></td>
      <td data-label="Hiện tại"><code class="redbida-current">${escapeHtml(redbidaValueText(value))}</code></td>
      <td data-label="Giá trị mới">${redbidaEditor(meta, value)}</td>
      <td data-label="Trạng thái" class="redbida-row-status">${escapeHtml(status)}</td>
    </tr>`;
  }).join('');

  tbody.querySelectorAll('[data-red-key]').forEach(input => {
    input.addEventListener('input', () => redbidaCaptureDraft(input));
    input.addEventListener('change', () => redbidaCaptureDraft(input));
  });
  tbody.querySelectorAll('[data-red-file]').forEach(input => {
    input.addEventListener('change', () => redbidaReadImage(input));
  });
  tbody.querySelectorAll('[data-red-upload]').forEach(btn => {
    btn.addEventListener('click', () => {
      const key = btn.dataset.redUpload;
      const fileInput = tbody.querySelector(`[data-red-file="${key}"]`);
      const file = fileInput?.files?.[0];
      const draft = redbidaState.drafts.get(key);
      if (file) {
        redbidaHooks.uploadLogo?.(key, file).catch(err => redbidaSetMessage(err.message, 'err'));
      } else if (typeof draft === 'string' && draft.startsWith('data:image/')) {
        redbidaHooks.uploadLogo?.(key, draft).catch(err => redbidaSetMessage(err.message, 'err'));
      } else {
        fileInput?.click();
      }
    });
  });
  redbidaUpdateMetrics();
}

export function redbidaCaptureDraft(input) {
  const key = input.dataset.redKey;
  const meta = redbidaMeta(key);
  if (!meta) return;
  let value = input.value;
  if (meta.valueType === 'boolean') value = value === 'true';
  if (meta.valueType === 'number') value = Number(value);
  if (meta.valueType === 'json') {
    try { value = JSON.parse(value); } catch (e) {
      redbidaState.drafts.delete(key);
      redbidaState.results.set(key, { key, error: 'JSON chưa hợp lệ' });
      redbidaSetMessage(`${key}: JSON chưa hợp lệ`, 'err');
      const row = Array.from(document.querySelectorAll('[data-red-row]')).find(el => el.dataset.redRow === key);
      if (row) {
        row.classList.remove('redbida-dirty');
        const status = row.querySelector('.redbida-row-status');
        if (status) status.textContent = 'Lỗi: JSON chưa hợp lệ';
      }
      redbidaUpdateMetrics();
      return;
    }
  }
  const current = redbidaState.values.get(key)?.value;
  if (redbidaValuesEqual(value, current)) redbidaState.drafts.delete(key);
  else redbidaState.drafts.set(key, value);
  redbidaState.results.delete(key);

  const row = Array.from(document.querySelectorAll('[data-red-row]')).find(el => el.dataset.redRow === key);
  if (row) {
    row.classList.toggle('redbida-dirty', redbidaState.drafts.has(key));
    const status = row.querySelector('.redbida-row-status');
    if (status) status.textContent = redbidaState.drafts.has(key) ? 'Đã sửa' : 'Đã đọc';
  }
  if (key === 'ui_bg') {
    const rowPreview = document.querySelector('[data-preview-key="ui_bg"]');
    if (rowPreview) rowPreview.style.background = String(value || 'transparent');
    redbidaHooks.updateLiveCanvas?.(null, String(value || ''));
  }
  if (key === 'ui_title') redbidaHooks.updateLiveCanvas?.(String(value || ''), null);
  redbidaUpdateMetrics();
}

export function redbidaReadImage(input) {
  const file = input.files && input.files[0];
  if (!file) return;
  if (file.size > 512 * 1024) {
    redbidaSetMessage('Logo quá lớn (tối đa 512 KiB).', 'err');
    input.value = '';
    return;
  }
  if (!['image/png', 'image/jpeg', 'image/webp'].includes(file.type)) {
    redbidaSetMessage('Logo phải là PNG, JPEG hoặc WebP.', 'err');
    input.value = '';
    return;
  }
  const reader = new FileReader();
  reader.onload = () => {
    redbidaState.drafts.set(input.dataset.redFile, reader.result);
    redbidaState.results.delete(input.dataset.redFile);
    redbidaRender();
    redbidaUpdateMetrics();
    redbidaHooks.updateLiveCanvas?.(null, null, reader.result);
  };
  reader.readAsDataURL(file);
}
