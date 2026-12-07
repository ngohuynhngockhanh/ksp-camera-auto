/**
 * Phase 2a Camera List & Grid View:
 * Single-DOM expandable table->card rows, lazy-loaded grid via IntersectionObserver
 * + concurrency queue, sticky multi-select bar, inline rename, probe & SN/QR sheet.
 */
import { api } from '../core/api.js';
import { buildApiUrl } from '../core/url.js';
import { store } from '../core/store.js';
import { escapeHtml, cssEscape, setBusy, showConfirm } from '../core/dom.js';
import { showToast } from '../components/toast.js';
import { vendorBadgeClass, vendorLabel } from '../core/vendors.js';
import {
  setCameraModalBridge,
  initCameraModals,
  openCameraForm,
  openGallery,
  openQuickSnapshot,
  openSerialQRSheet,
  openQuickPtz,
} from './cameras-modals.js';

const EDIT_ICON = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>';
const collator = new Intl.Collator('vi', { numeric: true, sensitivity: 'base' });
const expandedRowIds = new Set();

let camSort = { key: 'name', dir: 1 };
let viewMode = localStorage.getItem('kspcam_cam_view_mode') || 'table';
let bridge = () => window.__kspCamerasBridge || {};
let snapObserver = null;
const snapQueue = [];
let snapActive = 0;
const SNAP_CONCURRENCY = 3;

export function setCameraListBridge(fn) {
  bridge = fn;
  setCameraModalBridge(fn);
}

function getCameras() { return bridge().getCameras?.() || []; }
function getSelectedSet() { return bridge().getSelectedSet?.() || new Set(); }
function getProbeCache() { return bridge().getProbeCache?.() || {}; }

export function fmtStreamInfo(list) {
  if (!list || !list.length) return '';
  return list.map(s => {
    const ch = s.channel ? `K${s.channel} ` : '';
    const label = ['main', 'sub1', 'sub2'][s.stream] || (`s${s.stream}`);
    const name = s.name ? ` "${escapeHtml(s.name)}"` : '';
    const audio = s.audioEnable ? (s.audioCodec || 'on') : 'tắt';
    const codec = s.compression ? (s.compression + (s.profile ? '/' + s.profile : '')) : '';
    const fps = s.fps > 0 ? `${s.fps}fps` : 'fps theo nguồn';
    const gop = s.gop > 0 ? ` · GOP ${s.gop}` : '';
    const bitrate = s.bitrateKbps > 0 ? ` · ${s.bitrateKbps}Kbps${s.bitrateMode ? ' ' + s.bitrateMode : ''}` : '';
    const osd = (s.osdLines || []).filter(Boolean);
    const osdLine = osd.length ? `<br>&nbsp;&nbsp;OSD: ${osd.map(escapeHtml).join(' / ')}` : '';
    return `${ch}${label}${name}: ${s.width}x${s.height} ${codec} · ${fps} · audio ${audio} · smart ${s.smartCodec ? 'bật' : 'tắt'}${gop}${bitrate}${osdLine}`;
  }).join('<br>');
}

function sortVal(c, key) {
  const pc = getProbeCache();
  switch (key) {
    case 'name': return `${c.name || ''} ${c.channelName || ''}`.trim();
    case 'host': return c.host || '';
    case 'port': return c.port || 0;
    case 'vendor': return c.vendor || '';
    case 'username': return c.username || '';
    case 'password': return c.password || '';
    case 'stream': return (fmtStreamInfo(pc[c.id]) || '').replace(/<[^>]*>/g, '');
    default: return '';
  }
}

export function sortedCameras() {
  const { key, dir } = camSort;
  return getCameras().slice().sort((a, b) => {
    const va = sortVal(a, key);
    const vb = sortVal(b, key);
    if (typeof va === 'number' && typeof vb === 'number') return (va - vb) * dir;
    return collator.compare(String(va), String(vb)) * dir;
  });
}

function cameraSerialHtml(c) {
  if (!['dahua', 'hikvision', 'raysharp', 'xiongmai', 'tvt', 'seetong', 'tiandy', 'uniview', 'tplink', 'onvif'].includes(c.vendor)) return '<span class="muted">–</span>';
  if (!c.serialNumber) return '<span class="muted">chưa dò SN</span>';
  return `<div class="camera-serial">` +
    `<button type="button" class="cam-sn-btn mono" data-action="open-sn-qr" data-id="${escapeHtml(c.id)}" title="Phóng to mã QR">${escapeHtml(c.serialNumber)}</button>` +
    `<div class="camera-serial-qr" data-testid="camera-serial-qr" data-serial="${escapeHtml(c.serialNumber)}"></div></div>`;
}

function renderSerialQRCodes(root) {
  if (typeof window.QRCode === 'undefined' || !root) return;
  root.querySelectorAll('.camera-serial-qr[data-serial]').forEach(el => {
    el.innerHTML = '';
    new window.QRCode(el, {
      text: el.dataset.serial,
      width: 56,
      height: 56,
      correctLevel: window.QRCode.CorrectLevel.M,
    });
  });
}

function pumpSnapQueue() {
  while (snapActive < SNAP_CONCURRENCY && snapQueue.length) {
    const img = snapQueue.shift();
    if (!img || !img.isConnected || !img.dataset.snapSrc) continue;
    snapActive += 1;
    const done = () => {
      snapActive = Math.max(0, snapActive - 1);
      pumpSnapQueue();
    };
    img.addEventListener('load', done, { once: true });
    img.addEventListener('error', () => {
      const host = escapeHtml(img.dataset.camHost || '');
      if (img.parentElement) {
        img.parentElement.innerHTML = `<div class="cam-card-thumb-fallback"><span>📷 Không có ảnh</span><small class="muted">${host}</small></div>`;
      }
      done();
    }, { once: true });
    img.src = img.dataset.snapSrc;
    delete img.dataset.snapSrc;
  }
}

function observeLazyGrid(grid) {
  snapQueue.length = 0;
  if (snapObserver) snapObserver.disconnect();
  const imgs = Array.from(grid.querySelectorAll('img[data-snap-src]'));
  if (!imgs.length) return;
  if (typeof IntersectionObserver === 'undefined') {
    snapQueue.push(...imgs);
    pumpSnapQueue();
    return;
  }
  snapObserver = new IntersectionObserver(entries => {
    for (const ent of entries) {
      if (!ent.isIntersecting) continue;
      snapObserver.unobserve(ent.target);
      snapQueue.push(ent.target);
    }
    pumpSnapQueue();
  }, { rootMargin: '140px' });
  imgs.forEach(img => snapObserver.observe(img));
}

export function setCameraViewMode(mode) {
  viewMode = mode === 'grid' ? 'grid' : 'table';
  localStorage.setItem('kspcam_cam_view_mode', viewMode);
  const tableBtn = document.getElementById('cam-view-table-btn');
  const gridBtn = document.getElementById('cam-view-grid-btn');
  const tableWrap = document.getElementById('cam-table-wrap') || document.getElementById('cam-table');
  const gridWrap = document.getElementById('cam-grid');
  tableBtn?.classList.toggle('active', viewMode === 'table');
  gridBtn?.classList.toggle('active', viewMode === 'grid');
  if (tableWrap) tableWrap.hidden = viewMode === 'grid';
  if (gridWrap) gridWrap.hidden = viewMode === 'table';
  if (viewMode === 'grid' && gridWrap) observeLazyGrid(gridWrap);
}

export function renderCameraSkeleton() {
  const tbody = document.getElementById('cam-tbody');
  if (!tbody) return;
  tbody.innerHTML = Array.from({ length: 3 }).map(() =>
    `<tr class="skeleton-row"><td colspan="10"><span class="skeleton" style="width:100%;display:block"></span></td></tr>`
  ).join('');
}

export function renderBulkSelection() {
  const cameras = getCameras();
  const sel = getSelectedSet();
  const ids = Array.from(sel);
  const countEl = document.getElementById('bulk-selected-count');
  const chipsEl = document.getElementById('bulk-selected-chips');
  const deleteBtn = document.getElementById('bulk-delete-cameras-btn');
  if (deleteBtn) {
    deleteBtn.disabled = ids.length === 0;
    deleteBtn.textContent = ids.length ? `Xóa các cam đã chọn (${ids.length})` : 'Xóa các cam đã chọn';
  }

  const multiBar = document.getElementById('cam-multi-bar');
  const multiCount = document.getElementById('cam-multi-count');
  if (multiBar && multiCount) {
    multiBar.hidden = ids.length === 0;
    multiCount.textContent = `Đã chọn ${ids.length} camera`;
  }

  const selectAll = document.getElementById('select-all');
  const visibleChecks = Array.from(document.querySelectorAll('.cam-cb'));
  const selectedVisible = visibleChecks.filter(cb => cb.checked).length;
  if (selectAll) {
    selectAll.checked = visibleChecks.length > 0 && selectedVisible === visibleChecks.length;
    selectAll.indeterminate = selectedVisible > 0 && selectedVisible < visibleChecks.length;
  }

  document.querySelectorAll('#cam-tbody tr[data-id]').forEach(tr => {
    tr.classList.toggle('is-selected', sel.has(tr.dataset.id));
  });

  const applyCount = document.getElementById('apply-count');
  if (applyCount) applyCount.textContent = ids.length ? `${ids.length} camera đã chọn` : '';
  if (countEl && chipsEl) {
    if (!ids.length) {
      countEl.textContent = 'Chưa chọn camera nào (0 camera).';
      chipsEl.innerHTML = '';
    } else {
      countEl.textContent = `${ids.length} camera đã chọn:`;
      chipsEl.innerHTML = ids.map(id => {
        const c = cameras.find(x => x.id === id);
        return `<button type="button" class="chip chip-btn" data-unselect-camera="${escapeHtml(id)}" title="Bỏ chọn">${escapeHtml(c ? (c.name || c.host) : id)} ×</button>`;
      }).join('');
    }
  }

  const picker = document.getElementById('bulk-camera-picker');
  if (picker) {
    picker.innerHTML = cameras.length ? cameras.map(c => `
      <label class="bulk-camera-option">
        <input type="checkbox" class="bulk-cam-cb" value="${escapeHtml(c.id)}" ${sel.has(c.id) ? 'checked' : ''}>
        <span><strong>${escapeHtml(c.name || '(chưa đặt tên)')}</strong><small>${escapeHtml(c.host)} · ${escapeHtml(c.vendor)}</small></span>
      </label>`).join('') : '<p class="empty-hint">Chưa có camera trong kho.</p>';
  }
}

export function setCameraSelected(id, selected) {
  const sel = getSelectedSet();
  if (selected) sel.add(id);
  else sel.delete(id);
  document.querySelectorAll('.cam-cb, .bulk-cam-cb, .cam-card-cb').forEach(cb => {
    if (cb.value === id) cb.checked = selected;
  });
  document.querySelectorAll(`.cam-card[data-id="${CSS.escape(id)}"]`).forEach(card => {
    card.classList.toggle('selected', selected);
  });
  renderBulkSelection();
}

export function renderCameras() {
  const cameras = getCameras();
  const sel = getSelectedSet();
  const pc = getProbeCache();
  const tbody = document.getElementById('cam-tbody');
  const grid = document.getElementById('cam-grid');
  if (!tbody) return;

  document.querySelectorAll('#cam-table th.sortable').forEach(th => {
    th.classList.toggle('sort-asc', th.dataset.sort === camSort.key && camSort.dir === 1);
    th.classList.toggle('sort-desc', th.dataset.sort === camSort.key && camSort.dir === -1);
  });

  const query = (document.getElementById('camera-search')?.value || '').trim().toLocaleLowerCase('vi');
  const vendor = document.getElementById('camera-vendor-filter')?.value || '';
  const visible = sortedCameras().filter(c => {
    if (vendor && c.vendor !== vendor) return false;
    if (!query) return true;
    return [c.name, c.channelName, c.host, c.username].some(v => String(v || '').toLocaleLowerCase('vi').includes(query));
  });

  const listCount = document.getElementById('camera-list-count');
  if (listCount) listCount.textContent = `${visible.length}/${cameras.length} camera`;

  if (!cameras.length) {
    tbody.innerHTML = '<tr><td colspan="10" class="empty-hint">Chưa có camera nào. Bấm “Thêm camera”.</td></tr>';
    if (grid) grid.innerHTML = '<p class="empty-hint">Chưa có camera nào. Bấm “Thêm camera”.</p>';
    bridge().renderDashboard?.();
    return;
  }
  if (!visible.length) {
    tbody.innerHTML = '<tr><td colspan="10" class="empty-hint">Không có camera khớp bộ lọc.</td></tr>';
    if (grid) grid.innerHTML = '<p class="empty-hint">Không có camera khớp bộ lọc.</p>';
    bridge().renderDashboard?.();
    return;
  }

  tbody.innerHTML = visible.map(c => {
    const isSel = sel.has(c.id);
    const isExp = expandedRowIds.has(c.id);
    return `<tr data-id="${escapeHtml(c.id)}" data-testid="camera-row" class="${isSel ? 'is-selected ' : ''}${isExp ? 'is-expanded' : ''}" tabindex="0" aria-label="Mở cấu hình ${escapeHtml(c.name || c.host)}">
      <td class="cell-check"><input type="checkbox" class="cam-cb" value="${escapeHtml(c.id)}" ${isSel ? 'checked' : ''} aria-label="Chọn ${escapeHtml(c.name || c.host)}"></td>
      <td data-label="Tên" class="cell-name">
        <div class="cell-name-row">
          <span class="cell-name-main">
            <span class="cell-name-text">${escapeHtml(c.name || '(chưa đặt tên)')}</span>${c.channelName ? '<span class="muted"> · ' + escapeHtml(c.channelName) + '</span>' : ''}
            ${c.isNvr ? '<span class="badge">NVR</span>' : ''}
            ${(c.noStorage && c.nvrId) ? `<span class="badge ok" title="Xem lại/tải lấy từ đầu ghi, kênh ${c.nvrChannel || '?'}">⛁ đầu ghi</span>` : ''}
          </span>
          <button type="button" class="btn-icon" data-action="rename-inline" data-id="${escapeHtml(c.id)}" title="Sửa nhanh tên trong kho" aria-label="Sửa tên">${EDIT_ICON}</button>
          <button type="button" class="btn-icon cam-expand-toggle" data-action="toggle-expand" data-id="${escapeHtml(c.id)}" aria-expanded="${isExp ? 'true' : 'false'}" aria-label="Mở rộng chi tiết">${isExp ? '▴' : '▾'}</button>
        </div>
        <span class="mobile-meta-line"><span class="mono">${escapeHtml(c.host)}:${c.port}</span> · <span class="badge vendor-chip ${vendorBadgeClass(c.vendor)}" data-testid="camera-vendor-chip" title="${escapeHtml(vendorLabel(c.vendor))}">${escapeHtml(c.vendor)}</span></span>
      </td>
      <td class="cam-sec-cell" data-label="Host">${escapeHtml(c.host)}</td>
      <td class="cam-sec-cell" data-label="Cổng">${c.port}</td>
      <td class="cam-sec-cell" data-label="Hãng"><span class="vendor-chip ${vendorBadgeClass(c.vendor)}" title="${escapeHtml(vendorLabel(c.vendor))}">${escapeHtml(c.vendor)}</span></td>
      <td class="cam-sec-cell" data-label="SN / QR">${cameraSerialHtml(c)}</td>
      <td class="cam-sec-cell" data-label="Tài khoản">${escapeHtml(c.username || '')}</td>
      <td class="cam-sec-cell" data-label="Mật khẩu"><span class="password-cell"><code data-password-for="${escapeHtml(c.id)}">••••••••</code><button type="button" class="btn-icon password-toggle" data-action="reveal-pass" data-id="${escapeHtml(c.id)}" aria-label="Hiện mật khẩu">Hiện</button></span></td>
      <td class="cam-sec-cell probe-box" data-label="Thông tin luồng" id="probe-${cssEscape(c.id)}">${fmtStreamInfo(pc[c.id]) || '<span class="muted">chưa dò</span>'}</td>
      <td class="actions-cell">
        <span class="row-quick-actions">
          <button type="button" class="btn-icon quick-btn" data-action="quick-live" data-id="${escapeHtml(c.id)}" title="Xem trực tiếp">👁️</button>
          <button type="button" class="btn-icon quick-btn" data-action="quick-snap" data-id="${escapeHtml(c.id)}" title="Chụp ảnh Snapshot">📷</button>
          <button type="button" class="btn-icon quick-btn" data-action="quick-ptz" data-id="${escapeHtml(c.id)}" title="Bàn xoay PTZ">🎮</button>
          <button type="button" class="btn-icon quick-btn" data-action="quick-reboot" data-id="${escapeHtml(c.id)}" title="Khởi động lại">🔄</button>
          <button type="button" class="btn-icon quick-btn" data-action="quick-sync-time" data-id="${escapeHtml(c.id)}" title="Đồng bộ giờ NTP">⏰</button>
        </span>
        <button type="button" class="btn btn-secondary cam-view-btn" data-action="view" data-id="${escapeHtml(c.id)}">Xem hình</button>
        <details class="row-menu">
          <summary class="btn btn-secondary" aria-label="Thao tác khác cho ${escapeHtml(c.name || c.host)}">⋯</summary>
          <div class="row-menu-items">
            <button type="button" class="btn btn-secondary" data-action="detail" data-id="${escapeHtml(c.id)}">Cấu hình chi tiết</button>
            <button type="button" class="btn btn-secondary" data-action="probe" data-id="${escapeHtml(c.id)}">Dò cấu hình</button>
            <button type="button" class="btn btn-secondary" data-action="view-all" data-id="${escapeHtml(c.id)}">Xem tất cả kênh</button>
            <button type="button" class="btn btn-secondary" data-action="edit" data-id="${escapeHtml(c.id)}">Sửa thông tin kho</button>
            <button type="button" class="btn btn-danger" data-action="delete" data-id="${escapeHtml(c.id)}">Xóa khỏi kho</button>
          </div>
        </details>
      </td>
    </tr>`;
  }).join('');

  if (grid) {
    const r = Date.now();
    grid.innerHTML = visible.map(c => {
      const streams = pc[c.id] || [];
      const main = streams.find(s => s.stream === 0) || streams[0];
      const resTag = main ? `${main.width}x${main.height}` : '';
      const fpsTag = (main && main.fps > 0) ? `${main.fps}fps` : '';
      const codecTag = main ? main.compression : '';
      const audioTag = (main && main.audioEnable) ? (main.audioCodec || 'AAC') : '';
      const isChecked = sel.has(c.id);
      const snapUrl = buildApiUrl('api/snapshot', { id: c.id, channel: 0, stream: 1, _r: r });
      return `<div class="cam-card ${isChecked ? 'selected' : ''}" data-id="${escapeHtml(c.id)}" data-testid="camera-card" tabindex="0" aria-label="Camera ${escapeHtml(c.name || c.host)}">
        <div class="cam-card-thumb-wrap">
          <img class="cam-card-thumb" data-snap-src="${snapUrl}" data-cam-host="${escapeHtml(c.host)}" alt="${escapeHtml(c.name || c.host)}">
          <div class="cam-card-badge-overlay">
            <label class="cam-card-check" title="Chọn camera"><input type="checkbox" class="cam-card-cb" value="${escapeHtml(c.id)}" ${isChecked ? 'checked' : ''}></label>
            <span class="cam-card-vendor-badge ${vendorBadgeClass(c.vendor)}" data-testid="camera-card-vendor" title="${escapeHtml(vendorLabel(c.vendor))}">${escapeHtml(c.vendor)}</span>
          </div>
        </div>
        <div class="cam-card-body">
          <div class="cam-card-title-row">
            <h4 class="cam-card-title" title="${escapeHtml(c.name || c.host)}">${escapeHtml(c.name || '(chưa đặt tên)')}</h4>
            ${c.isNvr ? '<span class="badge">NVR</span>' : ''}
            ${(c.noStorage && c.nvrId) ? '<span class="badge ok" title="Xem lại từ đầu ghi">⛁ NVR</span>' : ''}
          </div>
          <div class="cam-card-meta"><span>${escapeHtml(c.host)}:${c.port}</span>${c.channelName ? `<span class="muted">· ${escapeHtml(c.channelName)}</span>` : ''}</div>
          <div class="cam-card-specs">
            ${resTag ? `<span class="cam-spec-tag">${escapeHtml(resTag)}</span>` : ''}
            ${fpsTag ? `<span class="cam-spec-tag">${escapeHtml(fpsTag)}</span>` : ''}
            ${codecTag ? `<span class="cam-spec-tag">${escapeHtml(codecTag)}</span>` : ''}
            ${audioTag ? `<span class="cam-spec-tag" style="color:var(--success)">🔊 ${escapeHtml(audioTag)}</span>` : ''}
          </div>
          <div class="cam-card-actions">
            <button type="button" class="btn-icon" data-action="quick-live" data-id="${escapeHtml(c.id)}" title="Xem Live Stream">👁️</button>
            <button type="button" class="btn-icon" data-action="quick-snap" data-id="${escapeHtml(c.id)}" title="Chụp ảnh tức thời">📷</button>
            <button type="button" class="btn-icon" data-action="quick-ptz" data-id="${escapeHtml(c.id)}" title="Điều khiển PTZ">🎮</button>
            <button type="button" class="btn-icon" data-action="quick-reboot" data-id="${escapeHtml(c.id)}" title="Khởi động lại">🔄</button>
            <button type="button" class="btn-icon" data-action="quick-sync-time" data-id="${escapeHtml(c.id)}" title="Đồng bộ giờ NTP">⏰</button>
            <button type="button" class="btn-icon" data-action="detail" data-id="${escapeHtml(c.id)}" title="Cấu hình chi tiết">⚙</button>
          </div>
        </div>
      </div>`;
    }).join('');
  }

  renderSerialQRCodes(tbody);
  setCameraViewMode(viewMode);
  bridge().renderDashboard?.();
}

async function syncDeviceTime(c) {
  if (!c) return;
  try {
    await api.post('api/device-time', {
      id: c.id,
      currentTime: new Date().toISOString().replace('T', ' ').slice(0, 19),
      ntpEnable: true,
      timeoutSeconds: store.timeoutSec(),
    });
    showToast(`Đã đồng bộ giờ máy chủ cho "${c.name || c.host}".`, 'ok');
  } catch (e) {
    showToast('Lỗi đồng bộ giờ: ' + e.message, 'err');
  }
}

function startInlineRename(cell, id) {
  const c = getCameras().find(x => x.id === id);
  if (!cell || !c) return;
  const oldName = c.name || '';
  cell.innerHTML = `<input class="cell-name-input" value="${escapeHtml(oldName)}">`;
  const input = cell.querySelector('input');
  input.focus();
  input.select();
  let done = false;
  const finish = async save => {
    if (done) return;
    done = true;
    const newName = input.value.trim();
    if (!save || newName === oldName) { renderCameras(); return; }
    try {
      await api.post('api/cameras', {
        id: c.id, name: newName, host: c.host, port: c.port,
        vendor: c.vendor, username: c.username, password: '', isNvr: !!c.isNvr,
      });
      showToast('Đã đổi tên.', 'ok');
      await bridge().loadCameras?.();
    } catch (e) {
      showToast('Lỗi đổi tên: ' + e.message, 'err');
      renderCameras();
    }
  };
  input.addEventListener('keydown', kev => {
    if (kev.key === 'Enter') finish(true);
    else if (kev.key === 'Escape') finish(false);
  });
  input.addEventListener('blur', () => finish(true));
}

async function handleAction(action, id, btn) {
  const cameras = getCameras();
  const c = cameras.find(x => x.id === id);
  if (!id) return;
  const menu = btn?.closest('details.row-menu');
  if (menu) menu.open = false;

  if (action === 'toggle-expand') {
    if (expandedRowIds.has(id)) expandedRowIds.delete(id);
    else expandedRowIds.add(id);
    renderCameras();
    return;
  }
  if (action === 'open-sn-qr') { if (c) openSerialQRSheet(c); return; }
  if (action === 'detail') { bridge().gotoDetail?.(id, 'osd'); return; }
  if (action === 'edit') { if (c) openCameraForm(c); return; }
  if (action === 'delete') {
    const ok = await showConfirm('Xóa camera', `Xóa camera "${c ? (c.name || c.host) : id}" khỏi kho?`, { danger: true, okLabel: 'Xóa' });
    if (!ok) return;
    if (btn) btn.disabled = true;
    try {
      await api.post('api/cameras/delete', { id, timeoutSeconds: store.timeoutSec() });
      delete getProbeCache()[id];
      showToast('Đã xóa camera.', 'ok');
      await bridge().loadCameras?.();
    } catch (e) {
      showToast('Lỗi xóa: ' + e.message, 'err');
      if (btn) btn.disabled = false;
    }
    return;
  }
  if (action === 'probe') {
    if (btn) btn.disabled = true;
    const cell = document.getElementById('probe-' + cssEscape(id));
    if (cell) cell.innerHTML = '<span class="muted">đang dò...</span>';
    try {
      const res = await api.post('api/probe', { id, timeoutSeconds: store.timeoutSec() });
      bridge().rememberProbeResult?.(id, res);
      expandedRowIds.add(id);
      renderCameras();
    } catch (e) {
      if (cell) cell.innerHTML = `<span class="msg err">${escapeHtml(e.message)}</span>`;
    } finally {
      if (btn) btn.disabled = false;
    }
    return;
  }
  if (action === 'view') { openGallery(bridge().buildTiles?.([id]) || []); return; }
  if (action === 'view-all') {
    if (btn) btn.disabled = true;
    try {
      const pc = getProbeCache();
      const info = pc[id] || bridge().rememberProbeResult?.(id, await api.post('api/probe', { id, timeoutSeconds: store.timeoutSec() }));
      const chs = Array.from(new Set((info || []).map(s => s.channel))).sort((a, b) => a - b);
      if (!chs.length) { showToast('Không tìm thấy kênh nào (dò thử trước).', 'err'); return; }
      openGallery(chs.map(ch => ({ camId: id, camName: c ? (c.name || c.host) : id, channel: ch - 1, stream: 0, streamLabel: 'main' })));
    } catch (e) { showToast('Lỗi dò kênh: ' + e.message, 'err'); }
    finally { if (btn) btn.disabled = false; }
    return;
  }
  if (action === 'rename-inline') { startInlineRename(btn?.closest('.cell-name'), id); return; }
  if (action === 'reveal-pass') {
    const code = Array.from(document.querySelectorAll('[data-password-for]')).find(x => x.dataset.passwordFor === id);
    if (!c || !code) return;
    const revealed = btn.dataset.revealed === 'true';
    code.textContent = revealed ? '••••••••' : (c.password || '(trống)');
    btn.dataset.revealed = revealed ? 'false' : 'true';
    btn.textContent = revealed ? 'Hiện' : 'Ẩn';
    btn.setAttribute('aria-label', revealed ? 'Hiện mật khẩu' : 'Ẩn mật khẩu');
    return;
  }
  if (action === 'quick-live') {
    bridge().gotoDetail?.(id, 'osd');
    setTimeout(() => bridge().startDetailLive?.(), 250);
    return;
  }
  if (action === 'quick-snap') { openQuickSnapshot(c, id); return; }
  if (action === 'quick-ptz') { if (c) openQuickPtz(c); return; }
  if (action === 'quick-reboot') { if (c) bridge().rebootDevice?.(c); return; }
  if (action === 'quick-sync-time') { if (c) syncDeviceTime(c); }
}

async function runBulkDelete(triggerBtn) {
  const cameras = getCameras();
  const sel = getSelectedSet();
  const ids = Array.from(sel);
  if (!ids.length) return;
  const labels = ids.map(id => {
    const c = cameras.find(x => x.id === id);
    return c ? (c.name || c.host || id) : id;
  });
  const preview = labels.slice(0, 5).join(', ') + (labels.length > 5 ? ` và ${labels.length - 5} camera khác` : '');
  const ok = await showConfirm('Xóa camera hàng loạt', `Xóa ${ids.length} camera khỏi kho?\n${preview}`, { danger: true, okLabel: 'Xóa tất cả' });
  if (!ok) return;
  if (triggerBtn) setBusy(triggerBtn, true, 'Đang xóa...');
  try {
    const result = await api.post('api/cameras/delete-bulk', { ids });
    const pc = getProbeCache();
    for (const id of ids) { sel.delete(id); delete pc[id]; }
    const deleted = Number.isFinite(result?.deleted) ? result.deleted : ids.length;
    const skipped = Number.isFinite(result?.skipped) ? result.skipped : 0;
    showToast(`Đã xóa ${deleted} camera khỏi kho${skipped ? `, bỏ qua ${skipped} camera không còn trong kho` : ''}.`, 'ok');
    await bridge().loadCameras?.();
  } catch (e) {
    showToast('Lỗi xóa: ' + e.message, 'err');
  } finally {
    if (triggerBtn) setBusy(triggerBtn, false);
    renderBulkSelection();
  }
}

export function initCameraListView() {
  initCameraModals();

  document.getElementById('cam-view-table-btn')?.addEventListener('click', () => setCameraViewMode('table'));
  document.getElementById('cam-view-grid-btn')?.addEventListener('click', () => setCameraViewMode('grid'));
  document.getElementById('camera-search')?.addEventListener('input', renderCameras);
  document.getElementById('camera-vendor-filter')?.addEventListener('change', renderCameras);

  document.querySelector('#cam-table thead')?.addEventListener('click', ev => {
    const th = ev.target.closest('th.sortable');
    if (!th) return;
    camSort = camSort.key === th.dataset.sort ? { key: camSort.key, dir: -camSort.dir } : { key: th.dataset.sort, dir: 1 };
    renderCameras();
  });

  document.getElementById('select-all')?.addEventListener('change', ev => {
    const checked = ev.target.checked;
    const sel = getSelectedSet();
    const visibleChecks = document.querySelectorAll('.cam-cb');
    if (visibleChecks.length) visibleChecks.forEach(cb => checked ? sel.add(cb.value) : sel.delete(cb.value));
    else getCameras().forEach(c => checked ? sel.add(c.id) : sel.delete(c.id));
    document.querySelectorAll('.cam-cb, .bulk-cam-cb, .cam-card-cb').forEach(cb => { cb.checked = sel.has(cb.value); });
    document.querySelectorAll('.cam-card').forEach(card => card.classList.toggle('selected', sel.has(card.dataset.id)));
    renderBulkSelection();
  });

  const tbody = document.getElementById('cam-tbody');
  tbody?.addEventListener('change', ev => {
    if (ev.target.classList.contains('cam-cb')) setCameraSelected(ev.target.value, ev.target.checked);
  });
  tbody?.addEventListener('click', async ev => {
    if (!ev.target.closest('button, input, select, textarea, a, summary, details')) {
      const tr = ev.target.closest('tr[data-id]');
      if (tr) { bridge().gotoDetail?.(tr.dataset.id, 'osd'); return; }
    }
    const btn = ev.target.closest('button[data-action]');
    if (btn) await handleAction(btn.dataset.action, btn.dataset.id, btn);
  });
  tbody?.addEventListener('keydown', ev => {
    if (ev.key === 'Enter' && ev.target.tagName === 'TR' && ev.target.dataset.id) {
      ev.preventDefault();
      bridge().gotoDetail?.(ev.target.dataset.id, 'osd');
    }
  });

  const grid = document.getElementById('cam-grid');
  grid?.addEventListener('click', async ev => {
    const btn = ev.target.closest('button[data-action]');
    if (btn) { ev.stopPropagation(); await handleAction(btn.dataset.action, btn.dataset.id, btn); return; }
    const checkLabel = ev.target.closest('.cam-card-check');
    if (checkLabel) { ev.stopPropagation(); const cb = checkLabel.querySelector('.cam-card-cb'); if (cb) setCameraSelected(cb.value, cb.checked); return; }
    const cb = ev.target.closest('.cam-card-cb');
    if (cb) { ev.stopPropagation(); setCameraSelected(cb.value, cb.checked); return; }
    if (ev.target.closest('.cam-card-actions')) return;
    const card = ev.target.closest('.cam-card[data-id]');
    if (card) bridge().gotoDetail?.(card.dataset.id, 'osd');
  });
  grid?.addEventListener('change', ev => {
    if (ev.target.classList.contains('cam-card-cb')) setCameraSelected(ev.target.value, ev.target.checked);
  });

  document.getElementById('bulk-camera-picker')?.addEventListener('change', ev => {
    if (ev.target.classList.contains('bulk-cam-cb')) setCameraSelected(ev.target.value, ev.target.checked);
  });
  document.getElementById('bulk-selected-chips')?.addEventListener('click', ev => {
    const btn = ev.target.closest('[data-unselect-camera]');
    if (btn) setCameraSelected(btn.dataset.unselectCamera, false);
  });
  document.getElementById('bulk-delete-cameras-btn')?.addEventListener('click', ev => runBulkDelete(ev.currentTarget));
  document.getElementById('cam-multi-delete')?.addEventListener('click', ev => runBulkDelete(ev.currentTarget));
  document.getElementById('cam-multi-bulk')?.addEventListener('click', () => { location.hash = '#cameras/bulk'; });
  document.getElementById('cam-multi-clear')?.addEventListener('click', () => {
    getSelectedSet().clear();
    document.querySelectorAll('.cam-cb, .bulk-cam-cb, .cam-card-cb').forEach(cb => { cb.checked = false; });
    document.querySelectorAll('.cam-card').forEach(card => card.classList.remove('selected'));
    renderBulkSelection();
  });

  document.getElementById('probe-names-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const msg = document.getElementById('probe-names-msg');
    btn.disabled = true;
    if (msg) msg.textContent = 'Đang dò tên kênh (có thể mất chút)...';
    try {
      const res = await api.post('api/channel-names', { ids: [], timeoutSeconds: store.timeoutSec() });
      if (msg) msg.textContent = `Đã dò ${res.count} tên kênh.`;
      await bridge().loadCameras?.();
    } catch (e) {
      if (msg) msg.textContent = 'Lỗi: ' + e.message;
    } finally {
      btn.disabled = false;
    }
  });
}
