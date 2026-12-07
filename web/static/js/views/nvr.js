/**
 * Phase 4 NVR Management View (#nvr / #cameras/nvr).
 * Renders NVR list, health, watchdog & sync-time toggles, and NVR scan/link SheetModal.
 */
import { api } from '../core/api.js';
import { escapeHtml } from '../core/dom.js';
import { store } from '../core/store.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { showToast } from '../components/toast.js';

const bridge = () => window.__kspOpsBridge || window.__kspCamerasBridge || {};
const NVR_VENDORS = ['dahua', 'hikvision', 'raysharp', 'xiongmai', 'tvt', 'tiandy', 'seetong'];
const NVR_DEFAULT_PORTS = {
  dahua: 37777,
  hikvision: 8000,
  raysharp: 80,
  xiongmai: 34567,
  tvt: 80,
  tiandy: 554,
  seetong: 8091,
};
const NVR_KNOWN_PORTS = new Set(Object.values(NVR_DEFAULT_PORTS).map(String));

let scanRows = [];
let bound = false;

function getCameras() {
  return bridge().getCameras?.() || store.get('cameras') || [];
}

function detailMaintHref(id) {
  if (bridge().cameraDetailHash) return bridge().cameraDetailHash(id, 'maint');
  return '#cameras/cam/' + encodeURIComponent(id) + '/maint';
}

export function nvrStatusLabel(status) {
  return ({
    healthy: 'Tốt',
    repairing: 'Đang sửa',
    warning: 'Cảnh báo',
    critical: 'Lỗi ghi hình',
    unknown: 'Chưa rõ',
  })[status] || 'Chưa rõ';
}

function camOptions(selectedId) {
  return ['<option value="">— không gán —</option>'].concat(
    getCameras().filter(c => !c.isNvr).map(c =>
      `<option value="${escapeHtml(c.id)}"${c.id === selectedId ? ' selected' : ''}>${escapeHtml(c.name || c.id)} (${escapeHtml(c.host)})</option>`)
  ).join('');
}

function renderLinkRows() {
  const tb = document.getElementById('nvr-tbody');
  if (!tb) return;
  if (!scanRows.length) {
    tb.innerHTML = '<tr><td colspan="4" class="empty-hint">Không đọc được kênh nào.</td></tr>';
    return;
  }
  tb.innerHTML = scanRows.map((r, i) => `
    <tr>
      <td data-label="Kênh">${escapeHtml(String(r.nvrChannel))}</td>
      <td data-label="Cam ở đầu ghi">${escapeHtml(r.nvrCamName || '')}<br><span class="muted">${escapeHtml(r.nvrCamIP || '')}</span></td>
      <td data-label="Gán camera"><select data-row="${i}" class="nvr-cam-sel">${camOptions(r.suggestedCameraId)}</select></td>
      <td data-label="Không bộ nhớ"><input type="checkbox" data-row="${i}" class="nvr-nostore"${r.noStorage ? ' checked' : ''}></td>
    </tr>`).join('');
}

function nvrBody() {
  return {
    host: (document.getElementById('nvr-host')?.value || '').trim(),
    port: parseInt(document.getElementById('nvr-port')?.value, 10) || 0,
    username: (document.getElementById('nvr-user')?.value || '').trim(),
    password: document.getElementById('nvr-pass')?.value || '',
    vendor: document.getElementById('nvr-vendor')?.value || 'hikvision',
  };
}

export function openNvrLinkModal() {
  const dlg = document.getElementById('nvr-link-dialog');
  if (!dlg) return;
  const nvr = getCameras().find(c => c.isNvr);
  const hostEl = document.getElementById('nvr-host');
  const portEl = document.getElementById('nvr-port');
  const userEl = document.getElementById('nvr-user');
  const passEl = document.getElementById('nvr-pass');
  const vendorEl = document.getElementById('nvr-vendor');
  if (hostEl) hostEl.value = nvr ? nvr.host : '';
  if (portEl) portEl.value = nvr ? nvr.port : 37777;
  if (userEl) userEl.value = nvr ? nvr.username : 'admin';
  if (passEl) passEl.value = '';
  if (vendorEl) vendorEl.value = (nvr && NVR_VENDORS.includes(nvr.vendor)) ? nvr.vendor : 'hikvision';
  scanRows = [];
  const tbody = document.getElementById('nvr-tbody');
  if (tbody) tbody.innerHTML = '<tr><td colspan="4" class="empty-hint">Nhập đầu ghi rồi bấm "Quét đầu ghi".</td></tr>';
  const saveBtn = document.getElementById('nvr-save-btn');
  if (saveBtn) saveBtn.disabled = true;
  const msgEl = document.getElementById('nvr-scan-msg');
  if (msgEl) msgEl.textContent = '';
  openSheetModal(dlg, { size: 'wide', mobileSheet: true });
}

export async function loadNvrListHealth(id) {
  const badge = document.querySelector(`[data-nvr-status="${CSS.escape(id)}"]`);
  if (!badge) return;
  try {
    const h = await api.get('api/nvr/health', { id });
    const prev = store.get('nvrHealth') || {};
    store.set('nvrHealth', { ...prev, [id]: h });
    badge.textContent = nvrStatusLabel(h.status);
    badge.className = `badge nvr-health-${h.status || 'unknown'}`;
    const next = document.querySelector(`[data-nvr-next="${CSS.escape(id)}"]`);
    if (next) {
      next.textContent = h.nextCheck
        ? `Lần tới: ${new Date(h.nextCheck).toLocaleTimeString('vi-VN')}`
        : 'Watchdog đang tắt';
    }
  } catch (_) {
    badge.textContent = 'Không tải được';
    badge.className = 'badge nvr-health-critical';
  }
}

export async function saveNvrWatchdog(row) {
  if (!row) return;
  const id = row.dataset.id;
  const enabled = !!row.querySelector('[data-nvr-watchdog]')?.checked;
  const syncTimeFromHost = !!row.querySelector('[data-nvr-sync]')?.checked;
  try {
    await api.post('api/nvr/watchdog', { id, enabled, syncTimeFromHost });
    const n = getCameras().find(x => x.id === id);
    if (n) {
      n.nvrWatchdog = enabled;
      n.nvrSyncTimeFromHost = syncTimeFromHost;
    }
    showToast(enabled ? 'Đã bật watchdog ghi hình.' : 'Đã tắt watchdog ghi hình.', 'ok');
    await loadNvrListHealth(id);
  } catch (e) {
    showToast('Lỗi lưu watchdog: ' + e.message, 'err');
  }
}

export async function checkNvrHealth(id, button) {
  if (button) button.disabled = true;
  try {
    await api.post('api/nvr/health/check', { id });
    await loadNvrListHealth(id);
  } catch (e) {
    showToast('Kiểm tra NVR lỗi: ' + e.message, 'err');
  } finally {
    if (button) button.disabled = false;
  }
}

export function renderNvrList() {
  const tbody = document.getElementById('nvr-list-tbody');
  if (!tbody) return;
  const cameras = getCameras();
  const nvrs = cameras.filter(c => c.isNvr);
  if (!nvrs.length) {
    tbody.innerHTML = '<tr><td colspan="5" class="empty-hint">Chưa có đầu ghi nào trong kho. Bấm “Quét &amp; liên kết đầu ghi” để thêm.</td></tr>';
    return;
  }
  tbody.innerHTML = nvrs.map(n => {
    const linked = cameras.filter(c => c.nvrId === n.id);
    const detail = linked.length
      ? linked.map(c => `<a data-testid="nvr-camera-link" href="#review/${encodeURIComponent(c.id)}/${Math.max(0, Number(c.nvrChannel || 1) - 1)}">${escapeHtml(c.name || c.host)} → K${escapeHtml(String(c.nvrChannel || '?'))}</a>`).join('<br>')
      : '<span class="muted">chưa liên kết camera nào</span>';
    return `<tr data-id="${escapeHtml(n.id)}">
      <td data-label="Đầu ghi">${escapeHtml(n.name || n.host)}</td>
      <td data-label="Host">${escapeHtml(n.host)}:${escapeHtml(String(n.port))}</td>
      <td data-label="Camera đã liên kết">${detail}</td>
      <td data-label="Sức khỏe"><span class="badge" data-testid="nvr-status" data-nvr-status="${escapeHtml(n.id)}">Đang kiểm tra</span><br><span class="muted" data-nvr-next="${escapeHtml(n.id)}"></span></td>
      <td class="actions-cell nvr-actions">
        <label class="checkbox-row compact"><input type="checkbox" data-testid="nvr-watchdog" data-nvr-watchdog="${escapeHtml(n.id)}" ${n.nvrWatchdog ? 'checked' : ''}> Tự sửa ghi hình</label>
        <label class="checkbox-row compact"><input type="checkbox" data-testid="nvr-sync-time" data-nvr-sync="${escapeHtml(n.id)}" ${n.nvrSyncTimeFromHost ? 'checked' : ''}> Lấy giờ từ INUT</label>
        <button class="btn btn-sm" type="button" data-nvr-check="${escapeHtml(n.id)}">Kiểm tra ngay</button>
        <a class="btn btn-secondary btn-sm" href="${detailMaintHref(n.id)}" data-testid="nvr-open-maint">HDD &amp; ghi hình</a>
      </td>
    </tr>`;
  }).join('');
  nvrs.forEach(n => loadNvrListHealth(n.id));
}

export function initNvrView() {
  if (bound) return;
  bound = true;

  document.getElementById('nvr-open-btn')?.addEventListener('click', openNvrLinkModal);
  document.getElementById('nvr-vendor')?.addEventListener('change', ev => {
    const defPort = NVR_DEFAULT_PORTS[ev.currentTarget.value] || 37777;
    const portEl = document.getElementById('nvr-port');
    if (!portEl) return;
    portEl.placeholder = String(defPort);
    const cur = portEl.value.trim();
    if (!cur || NVR_KNOWN_PORTS.has(cur)) portEl.value = String(defPort);
  });
  document.getElementById('nvr-close-btn')?.addEventListener('click', () => {
    closeSheetModal(document.getElementById('nvr-link-dialog'));
  });

  const tbody = document.getElementById('nvr-list-tbody');
  tbody?.addEventListener('change', ev => {
    if (ev.target.matches('[data-nvr-watchdog],[data-nvr-sync]')) {
      saveNvrWatchdog(ev.target.closest('tr'));
    }
  });
  tbody?.addEventListener('click', ev => {
    const btn = ev.target.closest('[data-nvr-check]');
    if (btn) checkNvrHealth(btn.dataset.nvrCheck, btn);
  });

  document.getElementById('nvr-scan-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    if (!nvrBody().host) { showToast('Nhập host đầu ghi.', 'err'); return; }
    const msg = document.getElementById('nvr-scan-msg');
    btn.disabled = true;
    if (msg) msg.textContent = 'Đang quét (kiểm tra bộ nhớ từng cam, có thể mất chút)...';
    try {
      const res = await api.post('api/nvr/scan', { ...nvrBody(), timeoutSeconds: store.timeoutSec() });
      scanRows = res?.rows || [];
      renderLinkRows();
      const saveBtn = document.getElementById('nvr-save-btn');
      if (saveBtn) saveBtn.disabled = !scanRows.length;
      if (msg) msg.textContent = `${scanRows.length} kênh. Kiểm tra & sửa gán rồi bấm Lưu.`;
    } catch (e) {
      if (msg) msg.textContent = 'Lỗi: ' + e.message;
    } finally {
      btn.disabled = false;
    }
  });

  document.getElementById('nvr-save-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const mappings = scanRows.map((r, i) => {
      const sel = document.querySelector(`.nvr-cam-sel[data-row="${i}"]`);
      const cb = document.querySelector(`.nvr-nostore[data-row="${i}"]`);
      return {
        cameraId: sel ? sel.value : '',
        nvrChannel: r.nvrChannel,
        nvrName: r.nvrCamName || '',
        noStorage: cb ? cb.checked : false,
      };
    }).filter(m => m.cameraId);
    if (!mappings.length) { showToast('Chưa gán camera nào.', 'err'); return; }
    btn.disabled = true;
    try {
      const res = await api.post('api/nvr/link', { nvr: { ...nvrBody(), name: '' }, mappings });
      showToast(`Đã liên kết ${res.linked} camera với đầu ghi.`, 'ok');
      closeSheetModal(document.getElementById('nvr-link-dialog'));
      await bridge().loadCameras?.();
    } catch (e) {
      showToast('Lỗi lưu: ' + e.message, 'err');
    } finally {
      btn.disabled = false;
    }
  });
}
