/**
 * Phase 4 Shinobi NVR Management View (#shinobi).
 * Connection status, responsive monitor table/cards, state toggles, 2-way sync, and SheetModals.
 */
import { api } from '../core/api.js';
import { escapeHtml, setBusy, showConfirm } from '../core/dom.js';
import { store } from '../core/store.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { showToast } from '../components/toast.js';

const bridge = () => window.__kspOpsBridge || window.__kspCamerasBridge || {};
const EDIT_ICON = '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>';
const byId = id => document.getElementById(id);

let statusCache = null;
let monitorsCache = [];
let bound = false;

const getCameras = () => bridge().getCameras?.() || store.get('cameras') || [];

export async function loadShinobiStatus() {
  const statBadge = byId('shinobi-stat-badge');
  const statUrl = byId('shinobi-stat-url');
  const statGroup = byId('shinobi-stat-group');
  const statCount = byId('shinobi-stat-count');
  const dashLink = byId('shinobi-open-dashboard');
  const msg = byId('shinobi-status-msg');
  if (!statBadge) return;
  statBadge.className = 'badge';
  statBadge.textContent = 'Đang kiểm tra…';
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }

  try {
    const st = await api.get('api/shinobi/status');
    statusCache = st;
    store.set('shinobi.status', st);
    if (!st.configured) {
      statBadge.className = 'badge badge-warn';
      statBadge.textContent = 'Chưa cấu hình';
      if (statUrl) statUrl.textContent = '(trống trong config.yaml)';
      if (statGroup) statGroup.textContent = '–';
      if (statCount) statCount.textContent = '0';
      if (dashLink) dashLink.style.display = 'none';
      if (msg) { msg.className = 'msg info'; msg.textContent = 'Shinobi chưa được cấu hình API URL / API Key trong file config.yaml.'; }
    } else if (st.connected) {
      statBadge.className = 'badge badge-ok';
      statBadge.textContent = 'Đã kết nối ●';
      if (statUrl) statUrl.textContent = st.apiUrl || '–';
      if (statGroup) statGroup.textContent = st.groupKey || '–';
      if (statCount) statCount.textContent = String(st.monitorCount || 0);
      if (dashLink) { dashLink.style.display = 'inline-block'; dashLink.href = st.apiUrl || '#'; }
    } else {
      statBadge.className = 'badge badge-err';
      statBadge.textContent = 'Mất kết nối ●';
      if (statUrl) statUrl.textContent = st.apiUrl || '–';
      if (statGroup) statGroup.textContent = st.groupKey || '–';
      if (statCount) statCount.textContent = '–';
      if (dashLink) { dashLink.style.display = 'inline-block'; dashLink.href = st.apiUrl || '#'; }
      if (msg && st.error) { msg.className = 'msg err'; msg.textContent = 'Không kết nối được tới Shinobi API: ' + st.error; }
    }
  } catch (err) {
    statBadge.className = 'badge badge-err';
    statBadge.textContent = 'Lỗi kết nối';
    if (msg) { msg.className = 'msg err'; msg.textContent = 'Lỗi truy vấn trạng thái: ' + err.message; }
  }
}

function renderMonitorsTable(mons) {
  const tbody = byId('shinobi-tbody');
  if (!tbody) return;
  if (!mons || mons.length === 0) {
    tbody.innerHTML = '<tr><td colspan="8" class="empty-hint">Chưa có monitor nào trên Shinobi. Bấm "+ Thêm Monitor mới" hoặc "Đồng bộ từ KSP-Cam sang Shinobi".</td></tr>';
    return;
  }
  tbody.innerHTML = mons.map(m => {
    const mode = m.mode || 'idle';
    const modeBadge = mode === 'record' ? '<span class="badge badge-ok">Ghi hình (record)</span>'
      : mode === 'start' ? '<span class="badge badge-ok">Xem (start)</span>'
      : mode === 'stop' ? '<span class="badge badge-warn">Tắt (stop)</span>'
      : `<span class="badge">${escapeHtml(mode)}</span>`;
    const vcodec = m.details?.vcodec || 'copy';
    const host = m.host || (m.details?.auto_host ? m.details.auto_host.split('@')[1] || m.details.auto_host : '–');
    const port = m.port || m.details?.port || '554';
    const mid = escapeHtml(m.mid);
    return `<tr data-mid="${mid}">
      <td data-label="ID (mid)"><code>${mid}</code></td>
      <td data-label="Tên"><strong>${escapeHtml(m.name || m.mid)}</strong></td>
      <td data-label="Host / IP">${escapeHtml(host)}</td>
      <td data-label="Cổng RTSP">${escapeHtml(String(port))}</td>
      <td data-label="Chế độ">${modeBadge}</td>
      <td data-label="Codec"><code>${escapeHtml(vcodec)}</code></td>
      <td data-label="Loại"><span class="muted">${escapeHtml(m.type || 'h264')}</span></td>
      <td class="actions-cell" style="text-align:right;">
        <div class="shinobi-row-actions">
          <button class="btn btn-xs btn-secondary" type="button" data-shinobi-action="state" data-mid="${mid}" data-state="record" title="Bật ghi hình">Ghi</button>
          <button class="btn btn-xs btn-secondary" type="button" data-shinobi-action="state" data-mid="${mid}" data-state="start" title="Xem luồng">Xem</button>
          <button class="btn btn-xs btn-secondary" type="button" data-shinobi-action="state" data-mid="${mid}" data-state="stop" title="Dừng stream">Tắt</button>
          <button class="btn btn-xs btn-secondary" type="button" data-shinobi-action="videos" data-mid="${mid}" title="Xem video đã lưu">Video</button>
          <button class="btn btn-xs btn-secondary" type="button" data-shinobi-action="edit" data-mid="${mid}" title="Chỉnh sửa" aria-label="Sửa ${mid}">${EDIT_ICON}</button>
          <button class="btn btn-xs btn-danger" type="button" data-shinobi-action="delete" data-mid="${mid}" title="Xóa monitor" aria-label="Xóa ${mid}">✕</button>
        </div>
      </td>
    </tr>`;
  }).join('');
}

export async function loadShinobiMonitors() {
  const tbody = byId('shinobi-tbody');
  if (!tbody) return;
  tbody.innerHTML = '<tr><td colspan="8" class="empty-hint">Đang tải danh sách monitor…</td></tr>';
  try {
    const mons = await api.get('api/shinobi/monitors');
    monitorsCache = Array.isArray(mons) ? mons : [];
    store.set('shinobi.monitors', monitorsCache);
    renderMonitorsTable(monitorsCache);
  } catch (err) {
    tbody.innerHTML = `<tr><td colspan="8" class="empty-hint" style="color:var(--err);">Lỗi tải monitors: ${escapeHtml(err.message)}</td></tr>`;
  }
}

function populatePresetDropdown() {
  const select = byId('mon-preset');
  if (!select) return;
  select.innerHTML = '<option value="">-- Chọn camera trong kho để tự điền --</option>' +
    getCameras().map(c => `<option value="${escapeHtml(c.id)}">${escapeHtml(c.name || c.id)} (${escapeHtml(c.host)} - ${escapeHtml(c.vendor)})</option>`).join('');
}

export async function shinobiSetState(mid, state) {
  try {
    await api.post('api/shinobi/monitors', { action: 'state', monitorId: mid, state });
    showToast(`Đã chuyển monitor ${mid} sang chế độ ${state}`, 'ok');
    await Promise.all([loadShinobiMonitors(), loadShinobiStatus()]);
  } catch (err) {
    showToast(`Lỗi đổi trạng thái: ${err.message}`, 'err');
  }
}

export async function shinobiDeleteMonitor(mid) {
  const ok = await showConfirm('Xóa Monitor Shinobi', `Bạn có chắc muốn xóa monitor "${mid}" khỏi Shinobi?`, { danger: true, okLabel: 'Xóa Monitor' });
  if (!ok) return;
  try {
    await api.post('api/shinobi/monitors', { action: 'delete', monitorId: mid });
    showToast(`Đã xóa monitor ${mid}`, 'ok');
    await Promise.all([loadShinobiMonitors(), loadShinobiStatus()]);
  } catch (err) {
    showToast(`Lỗi xóa monitor: ${err.message}`, 'err');
  }
}

export function openShinobiEditModal(mid) {
  const dlg = byId('shinobi-edit-modal');
  if (!dlg) return;
  const title = byId('shinobi-edit-title');
  const msg = byId('shinobi-modal-msg');
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }
  populatePresetDropdown();

  const midEl = byId('mon-mid');
  if (mid) {
    if (title) title.textContent = `Chỉnh sửa Monitor: ${mid}`;
    const m = monitorsCache.find(x => x.mid === mid);
    if (m) {
      if (midEl) { midEl.value = m.mid; midEl.readOnly = true; }
      byId('mon-name').value = m.name || m.mid;
      byId('mon-host').value = m.host || '';
      byId('mon-port').value = m.port || m.details?.port || '554';
      byId('mon-path').value = m.path || '';
      byId('mon-user').value = m.details?.muser || '';
      byId('mon-pass').value = m.details?.mpass || '';
      byId('mon-mode').value = m.mode || 'record';
      byId('mon-vcodec').value = m.details?.vcodec || 'copy';
    }
  } else {
    if (title) title.textContent = 'Thêm Monitor mới';
    byId('shinobi-edit-form')?.reset();
    if (midEl) midEl.readOnly = false;
    byId('mon-port').value = '554';
    byId('mon-mode').value = 'record';
    byId('mon-vcodec').value = 'copy';
  }
  openSheetModal(dlg, { size: 'md', mobileSheet: true });
}

export async function openShinobiVideosModal(mid) {
  const dlg = byId('shinobi-videos-modal');
  const tbody = byId('shinobi-videos-tbody');
  if (!dlg || !tbody) return;
  const title = byId('shinobi-videos-title');
  if (title) title.textContent = `Video đã ghi hình: ${mid}`;
  tbody.innerHTML = '<tr><td colspan="5" class="empty-hint">Đang tải danh sách video…</td></tr>';
  openSheetModal(dlg, { size: 'wide', mobileSheet: true });

  try {
    const videos = await api.get('api/shinobi/videos', { mid, limit: 50 });
    if (!videos || videos.length === 0) {
      tbody.innerHTML = '<tr><td colspan="5" class="empty-hint">Chưa có video bản ghi nào được lưu trên Shinobi.</td></tr>';
      return;
    }
    tbody.innerHTML = videos.map(v => {
      const timeStr = v.time ? new Date(v.time).toLocaleString('vi-VN') : '–';
      const endStr = v.end ? new Date(v.end).toLocaleTimeString('vi-VN') : '–';
      const sizeMB = v.size > 0 ? (v.size / (1024 * 1024)).toFixed(1) + ' MB' : '–';
      const href = v.href && /^https?:\/\//i.test(v.href)
        ? v.href
        : (v.href && statusCache?.apiUrl ? `${statusCache.apiUrl}${v.href}` : (v.href || '#'));
      return `<tr>
        <td data-label="Tên file"><code>${escapeHtml(v.filename || v.mid)}</code></td>
        <td data-label="Thời gian">${escapeHtml(timeStr)}</td>
        <td data-label="Kết thúc">${escapeHtml(endStr)}</td>
        <td data-label="Dung lượng">${escapeHtml(sizeMB)}</td>
        <td class="actions-cell"><a class="btn btn-xs btn-secondary" href="${escapeHtml(href)}" target="_blank" rel="noopener">Tải video ↗</a></td>
      </tr>`;
    }).join('');
  } catch (err) {
    tbody.innerHTML = `<tr><td colspan="5" class="empty-hint" style="color:var(--err);">Lỗi tải video: ${escapeHtml(err.message)}</td></tr>`;
  }
}

export async function renderShinobiView() {
  await Promise.all([loadShinobiStatus(), loadShinobiMonitors()]);
  populatePresetDropdown();
}

async function handleSync(direction, btn) {
  const msg = byId('shinobi-sync-msg');
  const toShinobi = direction === 'to';
  setBusy(btn, true, toShinobi ? 'Đang đồng bộ sang Shinobi…' : 'Đang đồng bộ về KSP-Cam…');
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }
  try {
    const report = await api.post(toShinobi ? 'api/shinobi/sync-to-shinobi' : 'api/shinobi/sync-from-shinobi', {});
    const errCount = report?.errors?.length || 0;
    let txt = toShinobi
      ? `Đồng bộ sang Shinobi thành công: Tạo mới ${report?.created || 0}, Cập nhật ${report?.updated || 0}, Giữ nguyên ${report?.unchanged || 0}.`
      : `Đồng bộ từ Shinobi về KSP-Cam thành công: Thêm mới ${report?.added || 0}, Đã có/Bỏ qua ${report?.skipped || 0}.`;
    if (errCount > 0) txt += ` (Gặp ${errCount} lỗi: ${report.errors.join('; ')})`;
    if (msg) { msg.className = errCount > 0 ? 'msg warn' : 'msg ok'; msg.textContent = txt; }
    showToast(txt, errCount > 0 ? 'warn' : 'ok');
    if (!toShinobi) await bridge().loadCameras?.();
    await renderShinobiView();
  } catch (err) {
    if (msg) { msg.className = 'msg err'; msg.textContent = 'Lỗi đồng bộ: ' + err.message; }
    showToast('Lỗi đồng bộ: ' + err.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function handleEditSubmit(ev) {
  ev.preventDefault();
  const modalMsg = byId('shinobi-modal-msg');
  const submitBtn = byId('shinobi-modal-submit');
  if (modalMsg) { modalMsg.textContent = ''; modalMsg.className = 'msg'; }

  const mid = byId('mon-mid').value.trim();
  const name = byId('mon-name').value.trim();
  const host = byId('mon-host').value.trim();
  const port = byId('mon-port').value.trim() || '554';
  const path = byId('mon-path').value.trim();
  const user = byId('mon-user').value.trim();
  const pass = byId('mon-pass').value.trim();
  const mode = byId('mon-mode').value;
  const vcodec = byId('mon-vcodec').value;

  const creds = user ? `${encodeURIComponent(user)}${pass ? ':' + encodeURIComponent(pass) : ''}@` : '';
  const mon = {
    mid, name, type: 'h264', mode, host, port, protocol: 'rtsp', path, ext: 'mp4',
    details: {
      auto_host: `rtsp://${creds}${host}:${port}${path}`, muser: user, mpass: pass, port, protocol: 'rtsp',
      stream_type: 'mp4', stream_flv_type: 'ws', vcodec, acodec: 'copy', stream_acodec: 'copy',
      record_vcodec: vcodec, record_acodec: 'copy', cust_input: '', cust_stream: '',
      cust_record: '-tag:v hvc1 -segment_format_options movflags=+faststart',
      wall_clock_timestamp_ignore: '0', snap: '0', detector: '0', input_maps: '',
      input_map_choices: { stream: [], snap: [], record: [], record_timelapse: [], detector: [], detector_object: [], detector_sip_buffer: [] },
    },
  };

  const isEdit = byId('mon-mid').readOnly;
  setBusy(submitBtn, true);
  try {
    await api.post('api/shinobi/monitors', { action: isEdit ? 'edit' : 'add', monitorId: mid, monitor: mon });
    showToast(isEdit ? `Đã cập nhật monitor ${mid}` : `Đã thêm monitor ${mid}`, 'ok');
    closeSheetModal(byId('shinobi-edit-modal'));
    await renderShinobiView();
  } catch (err) {
    if (modalMsg) { modalMsg.className = 'msg err'; modalMsg.textContent = 'Lỗi: ' + err.message; }
  } finally {
    setBusy(submitBtn, false);
  }
}

export function initShinobiView() {
  if (bound) return;
  bound = true;

  byId('shinobi-refresh-btn')?.addEventListener('click', renderShinobiView);
  byId('shinobi-check-conn-btn')?.addEventListener('click', loadShinobiStatus);
  byId('shinobi-add-btn')?.addEventListener('click', () => openShinobiEditModal(null));
  byId('shinobi-edit-close')?.addEventListener('click', () => closeSheetModal(byId('shinobi-edit-modal')));
  byId('shinobi-modal-cancel')?.addEventListener('click', () => closeSheetModal(byId('shinobi-edit-modal')));
  byId('shinobi-videos-close')?.addEventListener('click', () => closeSheetModal(byId('shinobi-videos-modal')));
  byId('shinobi-sync-to-btn')?.addEventListener('click', ev => handleSync('to', ev.currentTarget));
  byId('shinobi-sync-from-btn')?.addEventListener('click', ev => handleSync('from', ev.currentTarget));
  byId('shinobi-edit-form')?.addEventListener('submit', handleEditSubmit);

  byId('mon-preset')?.addEventListener('change', ev => {
    const dev = getCameras().find(c => c.id === ev.currentTarget.value);
    if (!dev) return;
    const sanitizedHost = dev.host.replace(/[^a-zA-Z0-9_-]/g, '_');
    const mid = dev.nvrChannel > 0 ? `cam_${sanitizedHost}_c${dev.nvrChannel}` : `cam_${sanitizedHost}_${dev.port || 37777}`;
    const ch1 = dev.nvrChannel || 1;
    const nvr = !!dev.isNvr;
    const path = dev.vendor === 'hikvision'
      ? `/Streaming/Channels/${ch1 * 100 + 1}`
      : (dev.vendor === 'seetong'
        ? '/mpeg4'
        : (dev.vendor === 'tiandy'
          ? (nvr ? `/cam/realmonitor?channel=${ch1}&subtype=0` : `/${ch1}/1?transmode=unicast&profile=vaom`)
          : (dev.vendor === 'uniview'
            ? (nvr ? `/unicast/c${ch1}/s0/live` : '/media/video1')
            : (dev.vendor === 'tplink'
              ? (nvr ? `/live/${ch1}/1/avm` : '/stream1')
              : (dev.vendor === 'onvif'
                ? '/0'
                : `/cam/realmonitor?channel=${ch1}&subtype=0`)))));
    byId('mon-mid').value = mid;
    byId('mon-name').value = dev.name || dev.id;
    byId('mon-host').value = dev.host;
    byId('mon-port').value = '554';
    byId('mon-path').value = path;
    byId('mon-user').value = dev.username || 'admin';
    byId('mon-pass').value = dev.password || '';
    byId('mon-mode').value = 'record';
    byId('mon-vcodec').value = 'copy';
  });

  byId('shinobi-tbody')?.addEventListener('click', ev => {
    const btn = ev.target.closest('button[data-shinobi-action]');
    if (!btn) return;
    const { shinobiAction, mid, state } = btn.dataset;
    if (shinobiAction === 'state') shinobiSetState(mid, state);
    else if (shinobiAction === 'videos') openShinobiVideosModal(mid);
    else if (shinobiAction === 'edit') openShinobiEditModal(mid);
    else if (shinobiAction === 'delete') shinobiDeleteMonitor(mid);
  });
}
