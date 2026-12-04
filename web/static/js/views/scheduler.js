/**
 * Phase 4 Camera Task Scheduler View (#automation/scheduler & #cameras/scheduler).
 * Replaces legacy web/static/scheduler.js using ESM api.* and SheetModal.
 */
import { api } from '../core/api.js';
import { escapeHtml, setBusy, showConfirm } from '../core/dom.js';
import { store } from '../core/store.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { showToast } from '../components/toast.js';

const bridge = () => window.__kspOpsBridge || window.__kspCamerasBridge || {};
const byId = id => document.getElementById(id);
const DAY_NAMES = { 0: 'CN', 1: 'T2', 2: 'T3', 3: 'T4', 4: 'T5', 5: 'T6', 6: 'T7' };
const COLOR_LABELS = { 0: '0 - Full Color (Luôn màu)', 1: '1 - Auto (Tự động)', 2: '2 - B&W (Đen trắng)' };

let cachedJobs = [];
let cachedHistory = [];
let cachedCameras = [];
let bound = false;

function formatTime(isoStr) {
  if (!isoStr || String(isoStr).startsWith('0001')) return '—';
  const d = new Date(isoStr);
  if (Number.isNaN(d.getTime())) return '—';
  const p = n => String(n).padStart(2, '0');
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())} ${p(d.getDate())}/${p(d.getMonth() + 1)}`;
}

function formatDays(days) {
  if (!days || days.length === 0 || days.length === 7) return 'Hàng ngày';
  return [...days].sort((a, b) => a - b).map(d => DAY_NAMES[d] || d).join(', ');
}

function getCameraList() {
  const fromBridge = bridge().getCameras?.();
  if (Array.isArray(fromBridge) && fromBridge.length > 0) return fromBridge;
  const fromStore = store.get('cameras');
  return (Array.isArray(fromStore) && fromStore.length > 0) ? fromStore : cachedCameras;
}

async function ensureCamerasLoaded() {
  if (getCameraList().length > 0) return getCameraList();
  try {
    const fetched = await api.get('api/cameras');
    cachedCameras = Array.isArray(fetched) ? fetched : [];
  } catch (_) {}
  return cachedCameras;
}

function resolveCameraDisplay(id) {
  const found = getCameraList().find(c => c.id === id || c.host === id);
  return found ? `${found.name || found.id} (${found.host})` : id;
}

function renderCameraCheckboxes(selectedIds = []) {
  const container = byId('sched-form-cameras');
  if (!container) return;
  const camList = getCameraList();
  if (camList.length === 0) {
    container.innerHTML = '<span class="muted" style="padding:8px;">Không có camera nào trong kho.</span>';
    return;
  }
  const selectedSet = new Set(selectedIds || []);
  container.innerHTML = camList.map(cam => {
    const checked = selectedSet.has(cam.id) || selectedSet.has(cam.host) ? ' checked' : '';
    const isDahua = (cam.vendor || '').toLowerCase() === 'dahua';
    const vendorTag = cam.vendor ? `<span class="muted" style="font-size:0.72rem;margin-left:4px;">[${escapeHtml(cam.vendor)}]</span>` : '';
    const compatTag = !isDahua ? '<span style="font-size:0.70rem;color:var(--warning,#eab308);margin-left:4px;">(khuyên dùng Dahua)</span>' : '';
    return `<label class="sched-cam-item" data-vendor="${escapeHtml(cam.vendor || '')}" data-id="${escapeHtml(cam.id)}">
      <input type="checkbox" value="${escapeHtml(cam.id)}" class="sched-cam-cb"${checked}>
      <span><strong>${escapeHtml(cam.name || cam.id)}</strong> <span class="muted" style="font-size:0.78rem;">${escapeHtml(cam.host)}</span>${vendorTag}${compatTag}</span>
    </label>`;
  }).join('');
}

function updateActionTypeUI() {
  const isDN = byId('sched-form-action-type')?.value === 'picture_day_night';
  const dn = byId('sched-daynight-fields');
  const rb = byId('sched-reboot-fields');
  if (dn) dn.style.display = isDN ? 'block' : 'none';
  if (rb) rb.style.display = isDN ? 'none' : 'block';
}

export function openSchedulerModal(job) {
  const modal = byId('scheduler-job-modal');
  if (!modal) return;
  const msgEl = byId('sched-form-msg');
  if (msgEl) { msgEl.className = 'msg'; msgEl.textContent = ''; }
  const dayCheckboxes = document.querySelectorAll('#sched-form-days input[type="checkbox"]');
  const isEdit = !!job;

  byId('scheduler-modal-title').textContent = isEdit ? `Chỉnh sửa: ${job.name || job.id}` : 'Thêm lịch trình mới';
  byId('sched-form-id').value = isEdit ? (job.id || '') : '';
  byId('sched-form-name').value = isEdit ? (job.name || '') : '';
  byId('sched-form-time').value = (isEdit && job.schedule?.time) ? job.schedule.time : '07:00';
  byId('sched-form-action-type').value = (isEdit && job.actionType) ? job.actionType : 'picture_day_night';
  const dnAction = isEdit && job.actionType === 'picture_day_night' ? job.action : null;
  byId('sched-form-daynight-color').value = String(dnAction?.dayNightColor ?? 0);
  byId('sched-form-daynight-light').value = dnAction?.supplementLight || 'auto';
  byId('sched-form-channel').value = String(dnAction?.channel ?? 0);
  byId('sched-form-enabled').checked = isEdit ? !!job.enabled : true;

  const jobDays = (isEdit && Array.isArray(job.schedule?.daysOfWeek)) ? job.schedule.daysOfWeek : [];
  const daySet = new Set(jobDays);
  dayCheckboxes.forEach(cb => { cb.checked = jobDays.length === 0 ? true : daySet.has(parseInt(cb.value, 10)); });
  renderCameraCheckboxes(isEdit && Array.isArray(job.action?.deviceIds) ? job.action.deviceIds : []);
  updateActionTypeUI();
  openSheetModal(modal, { size: 'wide', mobileSheet: true });
}

async function handleJobFormSubmit(ev) {
  ev.preventDefault();
  const idVal = (byId('sched-form-id')?.value || '').trim();
  const name = (byId('sched-form-name')?.value || '').trim();
  const timeVal = (byId('sched-form-time')?.value || '').trim();
  const actionType = byId('sched-form-action-type')?.value || 'picture_day_night';
  const enabled = byId('sched-form-enabled')?.checked ?? true;
  const submitBtn = byId('sched-modal-submit');
  const msgEl = byId('sched-form-msg');
  const setErr = txt => { if (msgEl) { msgEl.className = 'msg err'; msgEl.textContent = txt; } };

  if (!name) return setErr('Vui lòng nhập tên lịch trình.');
  if (!timeVal) return setErr('Vui lòng chọn giờ chạy (HH:MM).');
  const selectedDays = Array.from(document.querySelectorAll('#sched-form-days input[type="checkbox"]:checked')).map(cb => parseInt(cb.value, 10));
  const selectedCams = Array.from(document.querySelectorAll('#sched-form-cameras input.sched-cam-cb:checked')).map(cb => cb.value).filter(Boolean);
  if (!selectedCams.length) return setErr('Vui lòng chọn ít nhất 1 camera áp dụng.');

  const action = actionType === 'picture_day_night' ? {
    deviceIds: selectedCams,
    dayNightColor: parseInt(byId('sched-form-daynight-color')?.value, 10) || 0,
    supplementLight: byId('sched-form-daynight-light')?.value || 'auto',
    channel: parseInt(byId('sched-form-channel')?.value, 10) || 0,
  } : { deviceIds: selectedCams };

  const payload = { name, enabled, actionType, schedule: { time: timeVal, daysOfWeek: selectedDays }, action, ...(idVal ? { id: idVal } : {}) };
  setBusy(submitBtn, true, 'Đang lưu...');
  if (msgEl) { msgEl.className = 'msg'; msgEl.textContent = ''; }
  try {
    await api.post(idVal ? 'api/scheduler/jobs/update' : 'api/scheduler/jobs', payload);
    showToast(idVal ? 'Đã cập nhật lịch trình.' : 'Đã thêm lịch trình mới.', 'ok');
    closeSheetModal(byId('scheduler-job-modal'));
    await renderSchedulerPanel();
  } catch (err) {
    setErr('Lỗi lưu: ' + err.message);
    showToast('Lỗi lưu lịch trình: ' + err.message, 'err');
  } finally {
    setBusy(submitBtn, false);
  }
}

function renderJobsTable() {
  const jobsTbody = byId('scheduler-jobs-tbody');
  if (!jobsTbody) return;
  if (!cachedJobs.length) {
    jobsTbody.innerHTML = '<tr><td colspan="8" class="empty-hint">Chưa có lịch trình nào. Bấm "+ Thêm lịch trình" để tạo mới.</td></tr>';
    return;
  }
  jobsTbody.innerHTML = cachedJobs.map(j => {
    const jid = escapeHtml(j.id);
    const actionHtml = j.actionType === 'picture_day_night'
      ? `<div><span class="badge info">Chỉnh màu</span> <strong>${escapeHtml(COLOR_LABELS[j.action?.dayNightColor ?? 0] || `Mã ${j.action?.dayNightColor}`)}</strong></div>
         <div class="muted" style="font-size:0.78rem;margin-top:2px;">Kênh ${j.action?.channel || 0} (read-back verify)</div>
         ${j.action?.supplementLight && j.action.supplementLight !== 'auto' ? `<div class="muted" style="font-size:0.72rem;">Đèn: ${escapeHtml(j.action.supplementLight)}</div>` : ''}`
      : j.actionType === 'reboot'
        ? '<div><span class="badge warn">Khởi động lại (Reboot)</span></div>'
        : `<div><span class="badge">${escapeHtml(j.actionType || 'custom')}</span></div>`;

    const targetsHtml = (j.action?.deviceIds || []).map(tid =>
      `<span class="chip" style="font-size:0.75rem;padding:1px 6px;" title="${escapeHtml(tid)}">${escapeHtml(resolveCameraDisplay(tid))}</span>`
    ).join(' ') || '<span class="muted">—</span>';
    const nextRunHtml = (j.enabled && j.nextRunAt) ? escapeHtml(formatTime(j.nextRunAt)) : '<span class="muted">—</span>';
    const lastBadge = j.lastStatus === 'success' ? `<span class="badge ok" title="${escapeHtml(j.lastMessage || '')}">✓ Thành công</span>`
      : j.lastStatus === 'error' ? `<span class="badge fail" title="${escapeHtml(j.lastMessage || '')}">✗ Lỗi</span>`
      : j.lastStatus === 'running' ? '<span class="badge warn">⏳ Đang chạy</span>'
      : '<span class="badge info">Chưa chạy</span>';
    const statusHtml = j.enabled
      ? `<span class="badge ok">Đang bật</span> <button type="button" class="btn btn-sm btn-secondary sched-btn-toggle" data-id="${jid}" data-enabled="false">Tắt</button>`
      : `<span class="badge warn">Đã tắt</span> <button type="button" class="btn btn-sm btn-secondary sched-btn-toggle" data-id="${jid}" data-enabled="true">Bật</button>`;

    return `<tr data-id="${jid}">
      <td data-label="Tên lịch trình"><strong>${escapeHtml(j.name || j.id)}</strong><div class="mono muted" style="font-size:0.72rem;">${jid}</div></td>
      <td data-label="Hành động">${actionHtml}</td>
      <td data-label="Giờ / Ngày"><strong>${escapeHtml(j.schedule?.time || '—')}</strong><div class="muted" style="font-size:0.78rem;">${escapeHtml(formatDays(j.schedule?.daysOfWeek))}</div></td>
      <td data-label="Camera"><div class="sched-targets-wrap">${targetsHtml}</div></td>
      <td data-label="Lần chạy tới"><span style="font-size:0.82rem;">${nextRunHtml}</span></td>
      <td data-label="Kết quả">${lastBadge}</td>
      <td data-label="Trạng thái">${statusHtml}</td>
      <td class="actions-cell" style="text-align:right;">
        <div class="sched-row-actions">
          <button type="button" class="btn btn-sm btn-primary sched-btn-run" data-id="${jid}" data-testid="job-run-${jid}" title="Chạy thử nghiệm tác vụ ngay lập tức">▶ Chạy ngay</button>
          <button type="button" class="btn btn-sm btn-secondary sched-btn-edit" data-id="${jid}" data-testid="job-edit-${jid}" title="Sửa lịch trình">✏️</button>
          <button type="button" class="btn btn-sm btn-danger sched-btn-delete" data-id="${jid}" data-testid="job-delete-${jid}" title="Xóa lịch trình">🗑️</button>
        </div>
      </td>
    </tr>`;
  }).join('');
}

function renderHistoryTable() {
  const histTbody = byId('scheduler-history-tbody');
  if (!histTbody) return;
  if (!cachedHistory.length) {
    histTbody.innerHTML = '<tr><td colspan="6" class="empty-hint">Chưa có lịch sử thực thi nào.</td></tr>';
    return;
  }
  histTbody.innerHTML = cachedHistory.map(h => {
    const durMs = h.durationMs != null ? h.durationMs : Math.round((h.duration || 0) / 1000000);
    const errHtml = h.error ? `<div style="color:var(--danger);font-size:0.78rem;margin-top:2px;">${escapeHtml(h.error)}</div>` : '';
    return `<tr>
      <td data-label="Thời gian"><span class="mono" style="font-size:0.82rem;">${escapeHtml(formatTime(h.triggeredAt))}</span></td>
      <td data-label="Tác vụ"><strong>${escapeHtml(h.jobName || h.jobId)}</strong></td>
      <td data-label="Loại"><span class="badge ${h.actionType === 'reboot' ? 'warn' : 'info'}">${escapeHtml(h.actionType)}</span></td>
      <td data-label="Thời lượng"><span class="muted" style="font-size:0.82rem;">${durMs} ms</span></td>
      <td data-label="Trạng thái">${h.status === 'success' ? '<span class="badge ok">✓ Thành công</span>' : '<span class="badge fail">✗ Thất bại</span>'}</td>
      <td data-label="Chi tiết"><div style="font-size:0.85rem;">${escapeHtml(h.message || '—')}</div>${errHtml}</td>
    </tr>`;
  }).join('');
}

export async function renderSchedulerPanel() {
  initSchedulerView();
  await ensureCamerasLoaded();
  try {
    const [jobsRes, histRes] = await Promise.all([api.get('api/scheduler/jobs'), api.get('api/scheduler/history')]);
    cachedJobs = Array.isArray(jobsRes) ? jobsRes : (jobsRes?.jobs || []);
    cachedHistory = Array.isArray(histRes) ? histRes : (histRes?.history || []);
    const isRunning = jobsRes && jobsRes.running !== false;
    store.set('scheduler', { jobs: cachedJobs, history: cachedHistory, running: isRunning });

    if (byId('scheduler-stat-total')) byId('scheduler-stat-total').textContent = String(cachedJobs.length);
    if (byId('scheduler-stat-active')) byId('scheduler-stat-active').textContent = String(cachedJobs.filter(j => j.enabled).length);
    if (byId('scheduler-stat-last-run')) byId('scheduler-stat-last-run').textContent = cachedHistory.length ? formatTime(cachedHistory[0].triggeredAt) : '—';
    const statRun = byId('scheduler-stat-running');
    if (statRun) {
      statRun.textContent = isRunning ? '🟢 Đang chạy' : '⚪ Đã tắt';
      statRun.style.color = isRunning ? 'var(--success, #10b981)' : 'var(--muted, #94a3b8)';
    }
    renderJobsTable();
    renderHistoryTable();
  } catch (err) {
    const msgBox = byId('scheduler-msg');
    if (msgBox) { msgBox.className = 'msg err'; msgBox.textContent = 'Lỗi tải thông tin lịch trình: ' + err.message; }
  }
}

async function handleJobsTableClick(ev) {
  const toggleBtn = ev.target.closest('.sched-btn-toggle');
  if (toggleBtn) {
    const { id, enabled } = toggleBtn.dataset;
    const willEnable = enabled === 'true';
    toggleBtn.disabled = true;
    try {
      await api.post('api/scheduler/jobs/toggle', { id, enabled: willEnable });
      showToast(`Đã ${willEnable ? 'bật' : 'tắt'} lịch trình.`, 'ok');
      await renderSchedulerPanel();
    } catch (err) { showToast('Lỗi bật/tắt lịch trình: ' + err.message, 'err'); toggleBtn.disabled = false; }
    return;
  }
  const runBtn = ev.target.closest('.sched-btn-run');
  if (runBtn) {
    setBusy(runBtn, true, 'Đang chạy...');
    try {
      const res = await api.post('api/scheduler/jobs/run', { id: runBtn.dataset.id });
      const ok = res?.record?.status === 'success' || res?.record?.ok;
      showToast(ok ? `Chạy thành công: ${res.record.message || 'OK'}` : `Kết quả: ${res?.error || res?.record?.error || 'Có lỗi khi chạy tác vụ'}`, ok ? 'ok' : 'warn');
      await renderSchedulerPanel();
    } catch (err) { showToast('Lỗi khi chạy tác vụ: ' + err.message, 'err'); setBusy(runBtn, false); }
    return;
  }
  const editBtn = ev.target.closest('.sched-btn-edit');
  if (editBtn) {
    const job = cachedJobs.find(j => j.id === editBtn.dataset.id);
    if (job) openSchedulerModal(job);
    return;
  }
  const delBtn = ev.target.closest('.sched-btn-delete');
  if (delBtn) {
    const id = delBtn.dataset.id;
    const job = cachedJobs.find(j => j.id === id);
    if (!(await showConfirm('Xóa lịch trình', `Bạn có chắc muốn xóa lịch trình "${job?.name || id}"?`, { okLabel: 'Xóa', danger: true }))) return;
    delBtn.disabled = true;
    try {
      await api.post('api/scheduler/jobs/delete', { id });
      showToast('Đã xóa lịch trình.', 'ok');
      await renderSchedulerPanel();
    } catch (err) { showToast('Lỗi xóa lịch trình: ' + err.message, 'err'); delBtn.disabled = false; }
  }
}

export function initSchedulerView() {
  if (bound) return;
  bound = true;
  byId('scheduler-add-btn')?.addEventListener('click', async () => { await ensureCamerasLoaded(); openSchedulerModal(null); });
  byId('scheduler-refresh-btn')?.addEventListener('click', async ev => {
    setBusy(ev.currentTarget, true, 'Đang tải...');
    await renderSchedulerPanel();
    setBusy(ev.currentTarget, false);
    showToast('Đã làm mới dữ liệu lịch trình.', 'ok');
  });
  byId('scheduler-clear-history-btn')?.addEventListener('click', async () => {
    if (!(await showConfirm('Xóa lịch sử', 'Bạn có chắc muốn xóa toàn bộ nhật ký lịch sử thực thi?', { okLabel: 'Xóa', danger: true }))) return;
    try { await api.del('api/scheduler/history'); showToast('Đã xóa nhật ký lịch sử.', 'ok'); await renderSchedulerPanel(); }
    catch (err) { showToast('Lỗi xóa nhật ký: ' + err.message, 'err'); }
  });
  byId('scheduler-modal-close')?.addEventListener('click', () => closeSheetModal(byId('scheduler-job-modal')));
  byId('sched-modal-cancel')?.addEventListener('click', () => closeSheetModal(byId('scheduler-job-modal')));
  byId('sched-form-action-type')?.addEventListener('change', updateActionTypeUI);
  byId('sched-days-all-btn')?.addEventListener('click', () => document.querySelectorAll('#sched-form-days input[type="checkbox"]').forEach(cb => { cb.checked = true; }));
  byId('sched-cam-all-btn')?.addEventListener('click', () => document.querySelectorAll('#sched-form-cameras input.sched-cam-cb').forEach(cb => { cb.checked = true; }));
  byId('sched-cam-none-btn')?.addEventListener('click', () => document.querySelectorAll('#sched-form-cameras input.sched-cam-cb').forEach(cb => { cb.checked = false; }));
  byId('sched-cam-dahua-btn')?.addEventListener('click', () => {
    document.querySelectorAll('#sched-form-cameras .sched-cam-item').forEach(item => {
      const v = (item.dataset.vendor || '').toLowerCase();
      const cb = item.querySelector('input.sched-cam-cb');
      if (cb) cb.checked = (v === 'dahua' || v.includes('kbvision') || v.includes('imou'));
    });
  });
  byId('scheduler-job-form')?.addEventListener('submit', handleJobFormSubmit);
  byId('scheduler-jobs-tbody')?.addEventListener('click', handleJobsTableClick);
}
