/**
 * Phase 4 Scan & Shinobi JSON Import View (#scan & #import).
 * Uses api.* and runSseJob() with relative api/... paths.
 */
import { api } from '../core/api.js';
import { escapeHtml, setBusy } from '../core/dom.js';
import { store } from '../core/store.js';
import { showToast } from '../components/toast.js';
import { runSseJob } from '../components/sse-job-runner.js';
import { vendorBadgeClass, vendorLabel } from '../core/vendors.js';

const bridge = () => window.__kspOpsBridge || window.__kspCamerasBridge || {};

let scanResults = [];
let bound = false;

export function scanVendorClass(value) {
  const text = String(value == null ? '' : value).trim().toLocaleLowerCase();
  if (!text) return '';
  if (/(^|[^a-z0-9])(dahua|kbvision|lechange|imou)([^a-z0-9]|$)/.test(text) ||
      /(^|[^a-z0-9])ipc[-_](?:h|c|f|a|b|k|p|w)[a-z0-9_-]*/.test(text) ||
      /(^|[^a-z0-9])lc(?:[-_\s]|$)/.test(text) ||
      (/(^|[^a-z0-9])ip[_-]?camera([^a-z0-9]|$)/.test(text) &&
        /(^|[^a-z0-9])general([^a-z0-9]|$)/.test(text))) return 'dahua';
  if (/(^|[^a-z0-9])hikvision([^a-z0-9]|$)/.test(text) || text === 'hik' || text.startsWith('hik-')) return 'hikvision';
  if (/(^|[^a-z0-9])tiandy([^a-z0-9]|$)/.test(text)) return 'tiandy';
  if (/(^|[^a-z0-9])(raysharp|advantech|n10256|vc31)([^a-z0-9]|$)/.test(text)) return 'raysharp';
  if (/(^|[^a-z0-9])(xiongmai|xmeye|icsee|vitacam|jftech|sofia|nbd80[a-z0-9-]*)([^a-z0-9]|$)/.test(text)) return 'xiongmai';
  if (/(^|[^a-z0-9])(tvt|nvms|secuvision|celestial|nvr-08|td-33|td-31)([^a-z0-9]|$)/.test(text)) return 'tvt';
  if (/(seetong|topsee|tpsee|tr38y|dm36x_ipnc|onvif_ipnc)/i.test(text)) return 'seetong';
  if (/(^|[^a-z0-9])(tiandy|nvss|tc-[chnr][0-9a-z-]*)([^a-z0-9]|$)/.test(text)) return 'tiandy';
  if (/(^|[^a-z0-9])(tp-?link|tapo|vigi|nvr[12]0[0-9]{2}[a-z0-9-]*)([^a-z0-9]|$)/.test(text)) return 'tplink';
  if (/(^|[^a-z0-9])(uniview|uniarch|unv|ipc[0-9]{3,4}[a-z0-9-]*|nvr[35]0[0-9][a-z0-9-]*|uac-[a-z0-9-]*)([^a-z0-9]|$)/.test(text)) return 'uniview';
  if (/(^|[^a-z0-9])(herospeed|longse|vantech|questek|hanwha|wisenet|axis|bosch|yoosee|v380)([^a-z0-9]|$)/.test(text)) return 'onvif';
  if (text === 'onvif' || text === 'generic onvif' || text === 'onvif-generic') return 'onvif';
  return '';
}

function scanPortNumber(value) {
  const n = Number.parseInt(value, 10);
  return Number.isInteger(n) && n > 0 && n <= 65535 ? n : 0;
}

export function normalizeScanResult(raw) {
  const result = raw && typeof raw === 'object' ? { ...raw } : {};
  const hints = [result.vendor, result.model, result.name, result.manufacturer, result.deviceType, result.server, result.via];
  let vendor = scanVendorClass(result.vendor) || scanVendorClass(hints.join(' '));
  const reportedPort = scanPortNumber(result.port);
  if (!vendor && [37777, 37778, 8888].includes(reportedPort)) vendor = 'dahua';
  if (!vendor && reportedPort === 8000) vendor = 'hikvision';
  if (!vendor && reportedPort === 34567) vendor = 'xiongmai';
  if (!vendor && reportedPort === 8091) vendor = 'seetong';
  if (!vendor && reportedPort === 2020) vendor = 'tplink';
  if (!vendor) vendor = String(result.vendor == null ? '' : result.vendor).trim();
  let port = reportedPort;
  if (!port && vendor === 'dahua') port = 37777;
  if (!port && vendor === 'hikvision') port = 8000;
  if (!port && vendor === 'xiongmai') port = 34567;
  if (!port && vendor === 'tvt') port = 80;
  if (!port && (vendor === 'tiandy' || vendor === 'raysharp' || vendor === 'uniview' || vendor === 'onvif')) port = 80;
  if (vendor === 'tplink' && (!port || port === 2020 || port === 20002)) port = 443;
  if (vendor === 'seetong' && (!port || (port === 80 && /^(onvif|http)$/i.test(String(result.via || '').trim())))) port = 8091;
  return { ...result, vendor, port };
}

function scanResultList(payload) {
  if (Array.isArray(payload)) return payload;
  if (!payload || typeof payload !== 'object') return [];
  for (const key of ['devices', 'results', 'data']) {
    if (Array.isArray(payload[key])) return payload[key];
  }
  return [];
}

function setScanTryProgress(done, total, text) {
  const bar = document.getElementById('scan-try-progress');
  const fill = document.getElementById('scan-try-progress-fill');
  const label = document.getElementById('scan-try-progress-label');
  if (!bar) return;
  if (done == null) {
    bar.classList.remove('active');
    if (fill) fill.style.transform = 'scaleX(0)';
    if (label) label.textContent = '';
    return;
  }
  bar.classList.add('active');
  const pct = total > 0 ? Math.round((done / total) * 100) : 0;
  if (fill) fill.style.transform = `scaleX(${Math.max(0, Math.min(100, pct)) / 100})`;
  if (label) label.textContent = text || '';
}

function scanStatusBadge(ev) {
  if (ev.ok) return '<span class="badge ok">OK</span>';
  const err = String((ev && (ev.err || ev.error || ev.message || ev.detail)) || '').trim();
  const title = err ? ` title="${escapeHtml(err)}"` : '';
  const detail = err ? `<span class="scan-status-error">: ${escapeHtml(err)}</span>` : '';
  return `<span class="badge fail"${title}>Lỗi</span>${detail}`;
}

export function updateScanTrySelection() {
  const n = document.querySelectorAll('.scan-cb:checked').length;
  const tryBtn = document.getElementById('scan-try-btn');
  const countEl = document.getElementById('scan-try-count');
  if (tryBtn) tryBtn.disabled = n === 0;
  if (countEl) countEl.textContent = n ? `${n} thiết bị đã chọn` : '';
}

export function renderScanResults() {
  const tbody = document.getElementById('scan-tbody');
  if (!tbody) return;
  if (!scanResults.length) {
    tbody.innerHTML = '<tr><td colspan="9" class="empty-hint">Chưa quét.</td></tr>';
  } else {
    tbody.innerHTML = scanResults.map((r, i) => `
      <tr>
        <td class="cell-check"><input type="checkbox" class="scan-cb" data-scan-idx="${i}" aria-label="Chọn ${escapeHtml(r.ip)}"></td>
        <td data-label="IP">${escapeHtml(r.ip)}</td>
        <td data-label="Cổng">${r.port ? escapeHtml(String(r.port)) : ''}</td>
        <td data-label="Hãng">${r.vendor ? `<span class="vendor-chip ${vendorBadgeClass(r.vendor)}" title="${escapeHtml(vendorLabel(r.vendor))}">${escapeHtml(r.vendor)}</span>` : ''}</td>
        <td data-label="Model">${escapeHtml(r.model || '')}</td>
        <td data-label="MAC">${escapeHtml(r.mac || '')}</td>
        <td data-label="Nguồn">${escapeHtml(r.via || '')}</td>
        <td data-label="Trạng thái" id="scan-status-${i}"></td>
        <td class="actions-cell"><button class="btn btn-secondary" type="button" data-scan-add="${i}">Thêm vào kho</button></td>
      </tr>
    `).join('');
  }
  updateScanTrySelection();
}

async function runScan(body, btn) {
  const msg = document.getElementById('scan-msg');
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }
  setBusy(btn, true, 'Đang quét...');
  try {
    const payload = await api.post('api/scan', body);
    scanResults = scanResultList(payload).map(normalizeScanResult);
    renderScanResults();
    if (msg) {
      msg.textContent = scanResults.length ? `Tìm thấy ${scanResults.length} thiết bị.` : 'Không tìm thấy thiết bị nào.';
      msg.className = scanResults.length ? 'msg ok' : 'msg';
    }
  } catch (e) {
    if (msg) { msg.textContent = 'Lỗi quét: ' + e.message; msg.className = 'msg err'; }
    showToast('Lỗi quét: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function handleAddScannedCamera(btn) {
  const index = parseInt(btn.dataset.scanAdd, 10);
  const r = scanResults[index];
  if (!r) return;
  const status = document.getElementById('scan-status-' + index);
  const username = (document.getElementById('scan-try-user')?.value || '').trim();
  const password = document.getElementById('scan-try-pass')?.value || '';
  setBusy(btn, true, 'Đang lưu...');
  try {
    await api.post('api/cameras', {
      name: r.model || r.name || '',
      host: r.ip || '',
      port: r.port || 0,
      vendor: r.vendor || '',
      username,
      password,
    });
    if (status) status.innerHTML = '<span class="badge ok">Đã lưu</span>';
    showToast('Đã thêm/cập nhật camera trong kho.', 'ok');
    await bridge().loadCameras?.();
  } catch (e) {
    if (status) status.innerHTML = `<span class="badge fail">Lỗi: ${escapeHtml(e.message)}</span>`;
    showToast('Lỗi lưu camera: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function handleTryPasswords() {
  const idxs = Array.from(document.querySelectorAll('.scan-cb:checked')).map(cb => parseInt(cb.dataset.scanIdx, 10));
  if (!idxs.length) return;
  const username = (document.getElementById('scan-try-user')?.value || '').trim();
  const password = document.getElementById('scan-try-pass')?.value || '';
  if (!username) { showToast('Cần nhập tài khoản.', 'err'); return; }

  const targets = idxs.map(i => {
    const r = scanResults[i];
    return { ip: r.ip, vendor: r.vendor || '', port: r.port || 0, label: r.model || r.mac || '' };
  });
  const idxByIP = {};
  idxs.forEach(i => {
    const ip = scanResults[i].ip;
    (idxByIP[ip] = idxByIP[ip] || []).push(i);
  });

  const btn = document.getElementById('scan-try-btn');
  const msg = document.getElementById('scan-try-msg');
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }
  idxs.forEach(i => {
    const cell = document.getElementById('scan-status-' + i);
    if (cell) cell.innerHTML = '';
  });
  setBusy(btn, true, 'Đang thử...');
  let okCount = 0;

  try {
    const job = await runSseJob({
      path: 'api/scan/try-password',
      body: { targets, username, password, timeoutSeconds: store.timeoutSec() },
      title: 'Thử mật khẩu hàng loạt',
      total: targets.length,
      openSheet: false,
      onEvent(ev) {
        if (ev.type === 'start') {
          setScanTryProgress(ev.index, ev.total, `Đang thử ${ev.index}/${ev.total}: ${ev.ip}`);
        } else if (ev.type === 'result') {
          if (ev.ok) okCount++;
          (idxByIP[ev.ip] || []).forEach(i => {
            const cell = document.getElementById('scan-status-' + i);
            if (cell) cell.innerHTML = scanStatusBadge(ev);
          });
        } else if (ev.type === 'done') {
          setScanTryProgress(null);
        }
      },
    });
    if (job.error) {
      if (msg) { msg.textContent = 'Lỗi: ' + job.error; msg.className = 'msg err'; }
      showToast('Lỗi thử mật khẩu: ' + job.error, 'err');
    } else if (msg) {
      msg.textContent = `Xong: ${okCount}/${idxs.length} đăng nhập được.`;
      msg.className = okCount ? 'msg ok' : 'msg';
    }
  } finally {
    setBusy(btn, false);
    setScanTryProgress(null);
  }
}

async function handleShinobiImport() {
  const msg = document.getElementById('imp-msg');
  const jsonEl = document.getElementById('imp-json');
  const raw = (jsonEl?.value || '').trim();
  if (!raw) {
    if (msg) { msg.className = 'msg err'; msg.textContent = 'Dán JSON Shinobi vào đã.'; }
    return;
  }
  const btn = document.getElementById('imp-btn');
  setBusy(btn, true, 'Đang nhập...');
  if (msg) { msg.className = 'msg'; msg.textContent = 'Đang nhập...'; }
  try {
    const res = await api.post('api/import', {
      json: raw,
      hikPort: parseInt(document.getElementById('imp-hik-port')?.value, 10) || 80,
      dahuaPort: parseInt(document.getElementById('imp-dahua-port')?.value, 10) || 37777,
    });
    const n = Array.isArray(res?.added) ? res.added.length : Number(res?.added || 0);
    if (msg) {
      msg.className = 'msg ok';
      msg.textContent = `Đã nhập ${n} camera` + (res?.skipped ? `, bỏ qua ${res.skipped} (thiếu host).` : '.');
    }
    showToast(`Đã nhập ${n} camera.`, 'ok');
    if (jsonEl) jsonEl.value = '';
    await bridge().loadCameras?.();
  } catch (e) {
    if (msg) { msg.className = 'msg err'; msg.textContent = 'Lỗi: ' + e.message; }
    showToast('Lỗi: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

export function initScanView() {
  if (bound) return;
  bound = true;

  document.getElementById('scan-lan-btn')?.addEventListener('click', ev => {
    const method = (document.getElementById('scan-method')?.value || 'all').trim() || 'all';
    runScan({ method }, ev.currentTarget);
  });

  document.getElementById('scan-nmap-btn')?.addEventListener('click', ev => {
    const subnet = (document.getElementById('scan-subnet')?.value || '').trim();
    const msg = document.getElementById('scan-msg');
    if (!/^\d{1,3}(\.\d{1,3}){3}\/\d{1,2}$/.test(subnet)) {
      if (msg) { msg.textContent = 'Nhập subnet dạng CIDR, ví dụ 192.168.1.0/24.'; msg.className = 'msg err'; }
      return;
    }
    runScan({ method: 'nmap', subnet }, ev.currentTarget);
  });

  const tbody = document.getElementById('scan-tbody');
  tbody?.addEventListener('click', ev => {
    const btn = ev.target.closest('button[data-scan-add]');
    if (btn) handleAddScannedCamera(btn);
  });
  tbody?.addEventListener('change', ev => {
    if (ev.target.classList.contains('scan-cb')) updateScanTrySelection();
  });

  document.getElementById('scan-select-all')?.addEventListener('change', ev => {
    document.querySelectorAll('.scan-cb').forEach(cb => { cb.checked = ev.target.checked; });
    updateScanTrySelection();
  });

  document.getElementById('scan-try-btn')?.addEventListener('click', handleTryPasswords);

  document.getElementById('imp-file')?.addEventListener('change', ev => {
    const f = ev.target.files && ev.target.files[0];
    if (!f) return;
    const reader = new FileReader();
    reader.onload = () => {
      const jsonEl = document.getElementById('imp-json');
      const m = document.getElementById('imp-msg');
      if (jsonEl) jsonEl.value = reader.result || '';
      if (m) { m.className = 'msg'; m.textContent = `Đã nạp file "${f.name}". Bấm "Nhập vào kho".`; }
    };
    reader.onerror = () => {
      const m = document.getElementById('imp-msg');
      if (m) { m.className = 'msg err'; m.textContent = 'Không đọc được file.'; }
    };
    reader.readAsText(f);
  });

  document.getElementById('imp-btn')?.addEventListener('click', handleShinobiImport);
}
