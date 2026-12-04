/**
 * Phase 2b "Chỉnh hàng loạt" tab: the bulk-edit profile form (one spec per
 * setting + "Sẽ đổi" summary chips + hardware safety alert + Golden Template),
 * probe/gallery helpers for the selected cameras, bulk apply and the password
 * change/backup/restore danger zone. Every long job runs via runDeviceJob().
 */
import { api } from '../core/api.js';
import { store } from '../core/store.js';
import { escapeHtml, cssEscape, setBusy, showConfirm } from '../core/dom.js';
import { showToast } from '../components/toast.js';
import { renderCameras } from './cameras-list.js';
import { openGallery } from './cameras-modals.js';
import {
  runDeviceJob, renderResults, clearLog, setProgress, setApplyMsg, gotoResults, recordRun, forgetProbes,
} from './cameras-results.js';

const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);
const val = id => ($(id) ? $(id).value : '');
const checked = id => !!($(id) && $(id).checked);
const intVal = id => parseInt(val(id), 10) || 0;

export function selectedCameraIds() {
  return Array.from(bridge().getSelectedSet?.() || []);
}

// `summary` renders the chip shown in the "Sẽ đổi" bar so the tab answers
// "what am I about to change?" without scrolling through every card.
const BULK_SETTINGS = [
  { key: 'codec', enable: 'p-codec-enable', fields: 'p-codec-fields', summary: () => 'Codec ' + val('p-codec-value') },
  { key: 'res', enable: 'p-res-enable', fields: 'p-res-fields', summary: () => `Độ phân giải ${val('p-width')}x${val('p-height')}` },
  { key: 'smart', enable: 'p-smart-enable', fields: 'p-smart-fields', summary: () => 'Smart Codec ' + (val('p-smart-value') === 'on' ? 'bật' : 'tắt') },
  { key: 'gop', enable: 'p-gop-enable', fields: 'p-gop-fields', summary: () => 'GOP ' + val('p-gop-value') },
  {
    key: 'bitrate', enable: 'p-bitrate-enable', fields: 'p-bitrate-fields',
    summary: () => `Bitrate ${val('p-bitrate-value')} Kbps${val('p-bitrate-mode') ? ' ' + val('p-bitrate-mode') : ''}`,
  },
  {
    key: 'osd', enable: 'p-osd-enable', fields: 'p-osd-fields',
    summary: () => {
      const n = ['p-osd-line1', 'p-osd-line2'].filter(id => val(id).trim()).length;
      return n ? `OSD ${n} dòng` : 'Xoá OSD';
    },
  },
  { key: 'audio', enable: 'p-audio-enable', fields: null, summary: () => 'Bật âm thanh AAC' },
];

// Golden Template ("Chuẩn Bida"): H.265, 1080p, GOP 50, 2048 Kbps CBR, AAC.
const GOLDEN = [
  { enable: 'p-codec-enable', fields: 'p-codec-fields', values: { 'p-codec-value': 'H.265' } },
  { enable: 'p-res-enable', fields: 'p-res-fields', values: { 'p-res-preset': '1920x1080', 'p-width': '1920', 'p-height': '1080' } },
  { enable: 'p-gop-enable', fields: 'p-gop-fields', values: { 'p-gop-value': '50' } },
  { enable: 'p-bitrate-enable', fields: 'p-bitrate-fields', values: { 'p-bitrate-value': '2048', 'p-bitrate-mode': 'CBR' } },
  { enable: 'p-audio-enable', fields: null, values: {} },
];

function checkBulkSafety() {
  const alertEl = $('bulk-safety-alert');
  if (!alertEl) return;
  const warnings = [];
  const w = intVal('p-width');
  const h = intVal('p-height');
  const bitrate = intVal('p-bitrate-value');
  const gop = intVal('p-gop-value');
  const bitrateOn = checked('p-bitrate-enable');
  if (bitrateOn && bitrate > 8192) {
    warnings.push(`Bitrate ${bitrate} Kbps quá cao (vượt ngưỡng 8192 Kbps an toàn), có thể gây nghẽn băng thông switch/NVR.`);
  }
  if (checked('p-res-enable') && (w >= 3840 || h >= 2160) && bitrateOn && bitrate < 2048) {
    warnings.push('Độ phân giải 4K (3840x2160) với Bitrate quá thấp (< 2048 Kbps) có thể làm vỡ hạt khung hình.');
  }
  if (checked('p-gop-enable') && gop > 200) {
    warnings.push(`Khoảng I-frame GOP ${gop} quá lớn (khuyến nghị 50-100), sẽ làm tăng độ trễ khi xem trực tiếp.`);
  }
  alertEl.hidden = !warnings.length;
  alertEl.innerHTML = warnings.length
    ? `<span>⚠️ <b>Cảnh báo an toàn phần cứng:</b> ${warnings.map(escapeHtml).join(' · ')}</span>`
    : '';
}

export function renderBulkSummary() {
  const chipsEl = $('bulk-summary-chips');
  if (!chipsEl) return;
  const chips = BULK_SETTINGS
    .filter(sp => checked(sp.enable))
    .map(sp => `<button type="button" class="chip chip-btn" data-bulk-jump="setting-${sp.key}">${escapeHtml(sp.summary())}</button>`);
  chipsEl.innerHTML = chips.join('');
  $('bulk-summary-empty').hidden = chips.length > 0;
  checkBulkSafety();
}

function applyGoldenTemplate() {
  for (const g of GOLDEN) {
    const enable = $(g.enable);
    if (!enable) continue;
    enable.checked = true;
    if (g.fields && $(g.fields)) $(g.fields).hidden = false;
    for (const [id, v] of Object.entries(g.values)) if ($(id)) $(id).value = v;
  }
  renderBulkSummary();
  showToast('⚡ Đã nạp cấu hình Chuẩn Bida (Golden Template)!', 'ok');
}

// parseChannels turns a 1-based spec ("1", "1-8", "1,3,5", "1-3,7") into a
// 0-based channel array for the API. Empty -> [0] (channel 1).
export function parseChannels(s) {
  s = (s || '').trim();
  if (!s) return [0];
  const out = new Set();
  s.split(',').forEach(part => {
    part = part.trim();
    if (!part) return;
    const m = part.match(/^(\d+)\s*-\s*(\d+)$/);
    if (m) {
      let a = parseInt(m[1], 10), b = parseInt(m[2], 10);
      if (a > b) [a, b] = [b, a];
      for (let i = a; i <= b; i++) if (i >= 1) out.add(i - 1);
    } else {
      const n = parseInt(part, 10);
      if (!Number.isNaN(n) && n >= 1) out.add(n - 1);
    }
  });
  return out.size ? Array.from(out).sort((a, b) => a - b) : [0];
}

function selectedStreams() {
  const s = Array.from(document.querySelectorAll('.stream-cb:checked')).map(cb => parseInt(cb.value, 10));
  return s.length ? s : [0];
}

// buildTiles expands camera ids by the "Kênh" spec + stream picker, so "Xem
// hình" (one row) and "Xem hình hàng loạt" (selected rows) share one path.
export function buildTiles(ids) {
  const cams = bridge().getCameras?.() || [];
  const channels = parseChannels(val('p-channel'));
  const tiles = [];
  for (const id of ids) {
    const c = cams.find(x => x.id === id);
    const camName = c ? (c.name || c.host) : id;
    for (const ch of channels) {
      for (const st of selectedStreams()) {
        tiles.push({ camId: id, camName, channel: ch, stream: st, streamLabel: ['main', 'sub1', 'sub2'][st] || ('s' + st) });
      }
    }
  }
  return tiles;
}

function buildProfile() {
  return {
    setCodec: checked('p-codec-enable'), codec: val('p-codec-value'), codecProfile: '',
    setResolution: checked('p-res-enable'), width: intVal('p-width'), height: intVal('p-height'),
    setSmartCodec: checked('p-smart-enable'), smartCodec: val('p-smart-value') === 'on',
    setGop: checked('p-gop-enable'), gop: intVal('p-gop-value'),
    setBitrate: checked('p-bitrate-enable'), bitrate: intVal('p-bitrate-value'), bitrateMode: val('p-bitrate-mode'),
    setAudioAAC: checked('p-audio-enable'),
    setOsd: checked('p-osd-enable'), osdLines: [val('p-osd-line1').trim(), val('p-osd-line2').trim()],
    streams: selectedStreams(),
    channels: parseChannels(val('p-channel')),
  };
}

export async function checkPasswordBackup() {
  const btn = $('pw-restore-btn');
  if (!btn) return;
  try {
    const res = await api.get('api/password/backup');
    btn.hidden = !(res && res.hasBackup);
    if (res && res.hasBackup && $('pw-backup-hint')) {
      $('pw-backup-hint').textContent = `Bản sao lưu gần nhất: ${res.timestamp} (${res.count} camera).`;
    }
  } catch (_) {
    btn.hidden = true;
  }
}

// runBulkJob is the shared shell of apply / password / restore: jump to the
// Results tab, stream the job, render results and record the dashboard run.
async function runBulkJob({ btn, busyLabel, startMsg, doneMsg, type, toastLabel, job }) {
  gotoResults();
  setBusy(btn, true, busyLabel);
  clearLog();
  setApplyMsg(startMsg);
  try {
    const results = await runDeviceJob(job);
    renderResults(results);
    setApplyMsg(doneMsg, 'ok');
    const run = recordRun(type, results);
    showToast(`${toastLabel} xong: ${run.ok} OK, ${run.fail} lỗi.`, run.fail ? 'err' : 'ok');
    forgetProbes(results);
    return results;
  } catch (e) {
    setApplyMsg('Lỗi: ' + e.message, 'err');
    showToast('Lỗi: ' + e.message, 'err');
    return null;
  } finally {
    setBusy(btn, false);
  }
}

async function onApply() {
  const ids = selectedCameraIds();
  setApplyMsg('');
  if (!ids.length) { setApplyMsg('Chọn ít nhất một camera ở bảng Kho camera.', 'err'); return; }
  const profile = buildProfile();
  const any = ['setCodec', 'setResolution', 'setSmartCodec', 'setAudioAAC', 'setGop', 'setBitrate', 'setOsd'].some(k => profile[k]);
  if (!any) { setApplyMsg('Chọn ít nhất một thiết lập để thay đổi.', 'err'); return; }
  await runBulkJob({
    btn: $('apply-btn'), busyLabel: 'Đang áp dụng...', type: 'apply', toastLabel: 'Áp dụng',
    startMsg: `Đang áp dụng tuần tự cho ${ids.length} camera...`, doneMsg: 'Hoàn tất.',
    job: { path: 'api/apply', title: 'Chỉnh hàng loạt', total: ids.length, body: { deviceIds: ids, profile, timeoutSeconds: store.timeoutSec() } },
  });
}

async function onPassword() {
  const ids = selectedCameraIds();
  setApplyMsg('');
  if (!ids.length) { setApplyMsg('Chọn ít nhất một camera ở bảng Kho camera.', 'err'); return; }
  const user = (val('pw-user') || 'admin').trim();
  const newPass = val('pw-pass');
  if (!newPass) { setApplyMsg('Nhập mật khẩu mới.', 'err'); return; }
  const ok = await showConfirm('Đổi mật khẩu camera',
    `Đổi mật khẩu ${ids.length} camera thành tài khoản "${user}"?\nKho sẽ tự cập nhật để vẫn kết nối được.`,
    { danger: true, okLabel: 'Đổi mật khẩu' });
  if (!ok) return;
  const res = await runBulkJob({
    btn: $('pw-btn'), busyLabel: 'Đang đổi...', type: 'password', toastLabel: 'Đổi mật khẩu',
    startMsg: `Đang đổi mật khẩu ${ids.length} camera...`, doneMsg: 'Hoàn tất.',
    job: { path: 'api/password', title: 'Đổi mật khẩu', total: ids.length, body: { deviceIds: ids, newUsername: user, newPassword: newPass, timeoutSeconds: store.timeoutSec() } },
  });
  if (res) checkPasswordBackup();
}

async function onRestore() {
  setApplyMsg('');
  const ok = await showConfirm('Khôi phục mật khẩu cũ',
    'Khôi phục lại mật khẩu gốc cho các camera từ bản sao lưu gần nhất?',
    { danger: true, okLabel: 'Khôi phục ngay' });
  if (!ok) return;
  const res = await runBulkJob({
    btn: $('pw-restore-btn'), busyLabel: 'Đang khôi phục...', type: 'password_restore', toastLabel: 'Khôi phục',
    startMsg: 'Đang khôi phục mật khẩu từ bản sao lưu...', doneMsg: 'Hoàn tất khôi phục.',
    job: { path: 'api/password/restore', title: 'Khôi phục mật khẩu', body: {} },
  });
  if (res) checkPasswordBackup();
}

// Probe every selected camera sequentially (gentle on slow DVRs).
async function onProbeSelected() {
  const ids = selectedCameraIds();
  if (!ids.length) { setApplyMsg('Chưa chọn camera nào để dò.', 'err'); return; }
  const btn = $('probe-selected-btn');
  setBusy(btn, true, 'Đang dò...');
  let ok = 0, fail = 0;
  for (let i = 0; i < ids.length; i++) {
    const id = ids[i];
    setApplyMsg(`Đang dò ${i + 1}/${ids.length}: ${id} ...`);
    setProgress(i + 1, ids.length, `Đang dò ${i + 1}/${ids.length}`);
    const cell = $('probe-' + cssEscape(id));
    if (cell) cell.innerHTML = '<span class="muted">đang dò...</span>';
    try {
      bridge().rememberProbeResult?.(id, await api.post('api/probe', { id, timeoutSeconds: store.timeoutSec() }));
      renderCameras();
      ok++;
    } catch (e) {
      if (cell) cell.innerHTML = `<span class="msg err">${escapeHtml(e.message)}</span>`;
      fail++;
    }
  }
  setProgress(null);
  setApplyMsg(`Dò xong: ${ok} OK, ${fail} lỗi.`, fail ? 'err' : 'ok');
  showToast(`Dò xong: ${ok} OK, ${fail} lỗi.`, fail ? 'err' : 'ok');
  setBusy(btn, false);
}

export function initBulkView() {
  $('bulk-golden-template-btn')?.addEventListener('click', applyGoldenTemplate);
  BULK_SETTINGS.forEach(sp => {
    const enable = $(sp.enable);
    enable?.addEventListener('change', () => {
      if (sp.fields && $(sp.fields)) $(sp.fields).hidden = !enable.checked;
      renderBulkSummary();
    });
  });
  // Any value edit inside the bulk panels refreshes the chips' text.
  document.querySelectorAll('[data-camera-panel="bulk"]').forEach(panel => {
    panel.addEventListener('input', renderBulkSummary);
    panel.addEventListener('change', renderBulkSummary);
  });
  $('bulk-summary-chips')?.addEventListener('click', ev => {
    const chip = ev.target.closest('[data-bulk-jump]');
    const target = chip && $(chip.dataset.bulkJump);
    if (target) target.scrollIntoView({ behavior: 'smooth', block: 'center' });
  });
  $('p-res-preset')?.addEventListener('change', ev => {
    if (ev.target.value === 'custom') return;
    const [w, h] = ev.target.value.split('x');
    $('p-width').value = w;
    $('p-height').value = h;
  });
  $('probe-selected-btn')?.addEventListener('click', onProbeSelected);
  $('view-selected-btn')?.addEventListener('click', () => {
    const ids = selectedCameraIds();
    if (!ids.length) { setApplyMsg('Chưa chọn camera nào để xem hình.', 'err'); return; }
    openGallery(buildTiles(ids));
  });
  $('apply-btn')?.addEventListener('click', onApply);
  $('pw-btn')?.addEventListener('click', onPassword);
  $('pw-restore-btn')?.addEventListener('click', onRestore);
  renderBulkSummary();
}
