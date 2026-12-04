/**
 * Phase 2b "Đầu ghi NVR" view (#nvr): one row per NVR in the inventory with
 * its linked cameras, watchdog/time-sync toggles and live health badge, plus
 * the scan & link dialog that maps NVR channels onto storage-less cameras.
 * The health helpers are shared with the camera detail Bảo trì tab.
 */
import { api } from '../core/api.js';
import { store } from '../core/store.js';
import { escapeHtml } from '../core/dom.js';
import { showToast } from '../components/toast.js';

const bridge = () => window.__kspCamerasBridge || {};
const getCameras = () => bridge().getCameras?.() || [];
const $ = id => document.getElementById(id);
const NVR_VENDORS = ['dahua', 'hikvision', 'raysharp', 'xiongmai', 'tvt', 'tiandy'];
let scanRows = [];

const detailHash = (id, tab) => '#cameras/cam/' + encodeURIComponent(id) + '/' + tab;

export function nvrStatusLabel(status) {
  return ({ healthy: 'Tốt', repairing: 'Đang sửa', warning: 'Cảnh báo', critical: 'Lỗi ghi hình', unknown: 'Chưa rõ' })[status] || 'Chưa rõ';
}

export async function checkNvrHealth(id, button) {
  if (button) button.disabled = true;
  try {
    await api.post('api/nvr/health/check', { id });
    await loadListHealth(id);
  } catch (e) {
    showToast('Kiểm tra NVR lỗi: ' + e.message, 'err');
  } finally {
    if (button) button.disabled = false;
  }
}

async function loadListHealth(id) {
  const badge = document.querySelector(`[data-nvr-status="${CSS.escape(id)}"]`);
  if (!badge) return;
  try {
    const h = await api.get('api/nvr/health', { id });
    badge.textContent = nvrStatusLabel(h.status);
    badge.className = `badge nvr-health-${h.status || 'unknown'}`;
    const next = document.querySelector(`[data-nvr-next="${CSS.escape(id)}"]`);
    if (next) next.textContent = h.nextCheck ? `Lần tới: ${new Date(h.nextCheck).toLocaleTimeString('vi-VN')}` : 'Watchdog đang tắt';
  } catch (_) {
    badge.textContent = 'Không tải được';
    badge.className = 'badge nvr-health-critical';
  }
}

async function saveWatchdog(row) {
  const id = row.dataset.id;
  const enabled = row.querySelector('[data-nvr-watchdog]').checked;
  const syncTimeFromHost = row.querySelector('[data-nvr-sync]').checked;
  try {
    await api.post('api/nvr/watchdog', { id, enabled, syncTimeFromHost });
    const n = getCameras().find(x => x.id === id);
    if (n) { n.nvrWatchdog = enabled; n.nvrSyncTimeFromHost = syncTimeFromHost; }
    showToast(enabled ? 'Đã bật watchdog ghi hình.' : 'Đã tắt watchdog ghi hình.', 'ok');
    await loadListHealth(id);
  } catch (e) {
    showToast('Lỗi lưu watchdog: ' + e.message, 'err');
  }
}

function nvrRow(n, cameras) {
  const id = escapeHtml(n.id);
  const linked = cameras.filter(c => c.nvrId === n.id);
  const detail = linked.length
    ? linked.map(c => `<a data-testid="nvr-camera-link" href="#review/${encodeURIComponent(c.id)}/${Math.max(0, Number(c.nvrChannel || 1) - 1)}">${escapeHtml(c.name || c.host)} → K${escapeHtml(String(c.nvrChannel || '?'))}</a>`).join('<br>')
    : '<span class="muted">chưa liên kết camera nào</span>';
  return `<tr data-id="${id}">
      <td data-label="Đầu ghi">${escapeHtml(n.name || n.host)}</td>
      <td data-label="Host">${escapeHtml(n.host)}:${escapeHtml(String(n.port))}</td>
      <td data-label="Camera đã liên kết">${detail}</td>
      <td data-label="Sức khỏe"><span class="badge" data-testid="nvr-status" data-nvr-status="${id}">Đang kiểm tra</span><br><span class="muted" data-nvr-next="${id}"></span></td>
      <td class="actions-cell nvr-actions">
        <label class="checkbox-row compact"><input type="checkbox" data-testid="nvr-watchdog" data-nvr-watchdog="${id}" ${n.nvrWatchdog ? 'checked' : ''}> Tự sửa ghi hình</label>
        <label class="checkbox-row compact"><input type="checkbox" data-testid="nvr-sync-time" data-nvr-sync="${id}" ${n.nvrSyncTimeFromHost ? 'checked' : ''}> Lấy giờ từ INUT</label>
        <button class="btn btn-sm" type="button" data-nvr-check="${id}">Kiểm tra ngay</button>
        <a class="btn btn-secondary btn-sm" href="${detailHash(n.id, 'maint')}" data-testid="nvr-open-maint">HDD &amp; ghi hình</a>
      </td>
    </tr>`;
}

// renderNvrList fills the #nvr view: one row per NVR in the inventory.
export function renderNvrList() {
  const tbody = $('nvr-list-tbody');
  if (!tbody) return;
  const cameras = getCameras();
  const nvrs = cameras.filter(c => c.isNvr);
  if (!nvrs.length) {
    tbody.innerHTML = '<tr><td colspan="5" class="empty-hint">Chưa có đầu ghi nào trong kho. Bấm “Quét &amp; liên kết đầu ghi” để thêm.</td></tr>';
    return;
  }
  tbody.innerHTML = nvrs.map(n => nvrRow(n, cameras)).join('');
  nvrs.forEach(n => loadListHealth(n.id));
}

/* ---------- NVR link dialog: cameras with no storage play back from the NVR ---------- */

function camOptions(selectedId) {
  return ['<option value="">— không gán —</option>'].concat(
    getCameras().filter(c => !c.isNvr).map(c =>
      `<option value="${escapeHtml(c.id)}"${c.id === selectedId ? ' selected' : ''}>${escapeHtml(c.name || c.id)} (${escapeHtml(c.host)})</option>`)
  ).join('');
}

function renderScanRows() {
  const tb = $('nvr-tbody');
  if (!scanRows.length) { tb.innerHTML = '<tr><td colspan="4" class="empty-hint">Không đọc được kênh nào.</td></tr>'; return; }
  tb.innerHTML = scanRows.map((r, i) => `
      <tr>
        <td data-label="Kênh">${escapeHtml(String(r.nvrChannel))}</td>
        <td data-label="Cam ở đầu ghi">${escapeHtml(r.nvrCamName || '')}<br><span class="muted">${escapeHtml(r.nvrCamIP || '')}</span></td>
        <td data-label="Gán camera"><select data-row="${i}" class="nvr-cam-sel">${camOptions(r.suggestedCameraId)}</select></td>
        <td data-label="Không bộ nhớ"><input type="checkbox" data-row="${i}" class="nvr-nostore"${r.noStorage ? ' checked' : ''}></td>
      </tr>`).join('');
}

const dialogBody = () => ({
  host: $('nvr-host').value.trim(),
  port: parseInt($('nvr-port').value, 10) || 0,
  username: $('nvr-user').value.trim(),
  password: $('nvr-pass').value,
  vendor: $('nvr-vendor').value,
});

function openLinkDialog() {
  const nvr = getCameras().find(c => c.isNvr);
  $('nvr-host').value = nvr ? nvr.host : '';
  $('nvr-port').value = nvr ? nvr.port : 37777;
  $('nvr-user').value = nvr ? nvr.username : 'admin';
  $('nvr-pass').value = '';
  $('nvr-vendor').value = (nvr && NVR_VENDORS.includes(nvr.vendor)) ? nvr.vendor : 'hikvision';
  scanRows = [];
  $('nvr-tbody').innerHTML = '<tr><td colspan="4" class="empty-hint">Nhập đầu ghi rồi bấm "Quét đầu ghi".</td></tr>';
  $('nvr-save-btn').disabled = true;
  $('nvr-scan-msg').textContent = '';
  $('nvr-link-dialog').showModal();
}

async function scanNvr(ev) {
  if (!$('nvr-host').value.trim()) { showToast('Nhập host đầu ghi.', 'err'); return; }
  const msg = $('nvr-scan-msg');
  const btn = ev.currentTarget;
  btn.disabled = true;
  msg.textContent = 'Đang quét (kiểm tra bộ nhớ từng cam, có thể mất chút)...';
  try {
    const res = await api.post('api/nvr/scan', Object.assign(dialogBody(), { timeoutSeconds: store.timeoutSec() }));
    scanRows = res.rows || [];
    renderScanRows();
    $('nvr-save-btn').disabled = !scanRows.length;
    msg.textContent = `${scanRows.length} kênh. Kiểm tra & sửa gán rồi bấm Lưu.`;
  } catch (e) {
    msg.textContent = 'Lỗi: ' + e.message;
  } finally {
    btn.disabled = false;
  }
}

async function saveLinks(ev) {
  const mappings = scanRows.map((r, i) => {
    const sel = document.querySelector(`.nvr-cam-sel[data-row="${i}"]`);
    const cb = document.querySelector(`.nvr-nostore[data-row="${i}"]`);
    return { cameraId: sel ? sel.value : '', nvrChannel: r.nvrChannel, nvrName: r.nvrCamName || '', noStorage: cb ? cb.checked : false };
  }).filter(m => m.cameraId);
  if (!mappings.length) { showToast('Chưa gán camera nào.', 'err'); return; }
  const btn = ev.currentTarget;
  btn.disabled = true;
  try {
    const res = await api.post('api/nvr/link', { nvr: Object.assign(dialogBody(), { name: '' }), mappings });
    showToast(`Đã liên kết ${res.linked} camera với đầu ghi.`, 'ok');
    $('nvr-link-dialog').close();
    await bridge().loadCameras?.();
  } catch (e) {
    showToast('Lỗi lưu: ' + e.message, 'err');
  } finally {
    btn.disabled = false;
  }
}

export function initNvrView() {
  $('nvr-open-btn')?.addEventListener('click', openLinkDialog);
  $('nvr-close-btn')?.addEventListener('click', () => $('nvr-link-dialog').close());
  $('nvr-scan-btn')?.addEventListener('click', scanNvr);
  $('nvr-save-btn')?.addEventListener('click', saveLinks);
  const tbody = $('nvr-list-tbody');
  tbody?.addEventListener('change', ev => {
    if (ev.target.matches('[data-nvr-watchdog],[data-nvr-sync]')) saveWatchdog(ev.target.closest('tr'));
  });
  tbody?.addEventListener('click', ev => {
    const btn = ev.target.closest('[data-nvr-check]');
    if (btn) checkNvrHealth(btn.dataset.nvrCheck, btn);
  });
}
