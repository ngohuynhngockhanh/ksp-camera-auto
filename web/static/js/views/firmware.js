/**
 * Phase 2b firmware upgrade/downgrade card (Dahua / Imou / KBVision DVRIP):
 * inspect the package, HWID preflight against the selected cameras, then a
 * dry-run or real flash streamed through runDeviceJob() with a wake-lock
 * guard so a phone screen doesn't sleep mid-flash.
 */
import { api } from '../core/api.js';
import { store } from '../core/store.js';
import { escapeHtml } from '../core/dom.js';
import {
  runDeviceJob, renderResults, clearLog, setApplyMsg, gotoResults,
} from './cameras-results.js';
import { selectedCameraIds } from './cameras-bulk.js';

const $ = id => document.getElementById(id);
let staged = null; // { fwId, fileName, info } from /api/firmware/inspect

function setFwMsg(text, cls) {
  const el = $('fw-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function updateButtons() {
  const hasFw = !!(staged && staged.fwId);
  const touchesBoot = !!(staged && staged.info && staged.info.touchesBootloader);
  const confirmed = !touchesBoot || !!$('fw-confirm-bootloader')?.checked;
  if ($('fw-preflight-btn')) $('fw-preflight-btn').disabled = !hasFw;
  if ($('fw-dryrun-btn')) $('fw-dryrun-btn').disabled = !hasFw;
  if ($('fw-execute-btn')) $('fw-execute-btn').disabled = !(hasFw && confirmed);
}

async function inspectFile() {
  const file = $('fw-file-input')?.files?.[0];
  if (!file) { setFwMsg('Vui lòng chọn file firmware (.bin hoặc .pkg) trước.', 'err'); return; }
  setFwMsg('Đang kiểm tra cấu trúc gói & CRC32...');
  try {
    const fd = new FormData();
    fd.append('file', file);
    staged = await api.post('api/firmware/inspect', fd);
    const info = staged.info || {};
    $('fw-package-summary').hidden = false;
    $('fw-sum-version').textContent = info.productVersion || '—';
    $('fw-sum-build').textContent = info.buildDateTime || info.build || '—';
    $('fw-sum-sec').textContent = info.securityBaselineVersion || '—';
    $('fw-sum-sha').textContent = (info.sha256 || '').slice(0, 24) + '…';
    $('fw-sum-hwids').textContent = ((info.models && info.models.length ? info.models : (info.hwids || [])).join(', ')) || '—';
    $('fw-confirm-bootloader').checked = false;
    $('fw-bootloader-warning').hidden = !(info.touchesBootloader || info.restoresDefault);
    const kb = Math.round((info.sizeBytes || 0) / 1024);
    setFwMsg(`✓ Gói hợp lệ: ${staged.fileName} (${kb} KB, ${info.members ? info.members.length : 0} phân vùng).`, 'ok');
  } catch (err) {
    staged = null;
    setFwMsg('Lỗi phân tích gói firmware: ' + err.message, 'err');
  }
  updateButtons();
}

async function runPreflight() {
  if (!staged || !staged.fwId) return;
  setFwMsg('Đang truy vấn upgrader.getUpdateSerial trên các camera...');
  try {
    const data = await api.post('api/firmware/preflight', {
      fwId: staged.fwId, deviceIds: selectedCameraIds(), timeoutSeconds: store.timeoutSec(),
    });
    const rows = data.devices || [];
    $('fw-preflight-wrap').hidden = false;
    $('fw-preflight-tbody').innerHTML = rows.map(r => {
      const badge = r.compatible ? '<span class="badge ok">✓ KHỚP HWID</span>' : '<span class="badge err">✗ KHÔNG KHỚP</span>';
      return `<tr>
        <td data-label="Camera"><strong>${escapeHtml(r.name || r.deviceId)}</strong></td>
        <td data-label="Host">${escapeHtml(r.host || '')}:${escapeHtml(String(r.port || ''))}</td>
        <td data-label="SN"><code>${escapeHtml(r.sn || '—')}</code></td>
        <td data-label="HWID thực tế"><code class="fw-hwid">${escapeHtml(r.hwid || '—')}</code></td>
        <td data-label="FW hiện tại → Đích">${escapeHtml(r.currentVersion || '—')} → <strong>${escapeHtml(r.targetVersion || '—')}</strong></td>
        <td data-label="Tương thích">${badge} <div class="muted fw-reason">${escapeHtml(r.reason || '')}</div></td>
      </tr>`;
    }).join('');
    const matches = rows.filter(r => r.compatible).length;
    setFwMsg(`Hoàn tất kiểm tra: ${matches}/${rows.length} camera khớp mã phần cứng HWID.`, matches > 0 ? 'ok' : 'err');
  } catch (err) {
    setFwMsg('Lỗi kiểm tra tương thích: ' + err.message, 'err');
  }
}

async function execute(dryRun) {
  if (!staged || !staged.fwId) return;
  const ids = selectedCameraIds();
  if (!ids.length) { setFwMsg('Vui lòng tick chọn ít nhất 1 camera trong danh sách để thực hiện.', 'err'); return; }
  gotoResults();
  clearLog();
  setApplyMsg(dryRun
    ? 'Đang kiểm chứng truyền tải gói firmware (Dry-Run)...'
    : 'Đang nạp gói firmware và theo dõi tiến trình ghi Flash...');
  try {
    const results = await runDeviceJob({
      path: 'api/firmware/apply',
      kind: 'firmware',
      title: dryRun ? 'Firmware Dry-Run' : 'Nạp Firmware',
      total: ids.length,
      warnKeepAwake: true,
      openSheet: true,
      body: {
        fwId: staged.fwId,
        deviceIds: ids,
        dryRun: !!dryRun,
        confirmBootloaderWrite: !!$('fw-confirm-bootloader')?.checked,
        timeoutSeconds: store.timeoutSec(),
      },
    });
    renderResults(results);
    const ok = results.filter(r => r.ok).length;
    setApplyMsg(`Hoàn tất: ${ok}/${results.length} camera thành công.`, ok === results.length ? 'ok' : 'err');
  } catch (err) {
    setApplyMsg('Lỗi phiên Firmware: ' + err.message, 'err');
  }
}

export function initFirmwareView() {
  $('fw-inspect-btn')?.addEventListener('click', inspectFile);
  $('fw-file-input')?.addEventListener('change', inspectFile);
  $('fw-preflight-btn')?.addEventListener('click', runPreflight);
  $('fw-confirm-bootloader')?.addEventListener('change', updateButtons);
  $('fw-dryrun-btn')?.addEventListener('click', () => execute(true));
  $('fw-execute-btn')?.addEventListener('click', () => execute(false));
}
