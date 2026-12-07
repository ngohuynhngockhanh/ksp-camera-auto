/**
 * Camera Detail — Bảo trì tab (#ce-panel-maint):
 * - Reboot (also exported for Camera List quick actions)
 * - Storage health/format + R/W, R/O & Redundant mode toggles (Hikvision + Dahua)
 * - Recording Schedule, Quota & Live WorkState (Hikvision + Dahua)
 * - NVR recording health & check-now
 * - Device Time / NTP / ZONEANDDST
 * - Auto-Reboot schedule
 * - Security & Device Capabilities (Hikvision + Dahua)
 * - 6 SmartPSS / NVR Operations Cards (Dahua/KBVision/Imou, TVT/Secuvision,
 *   Xiongmai/XMEye, Tiandy, Raysharp, Uniview/Uniarch, TP-Link VIGI/Tapo, ONVIF):
 *   1. HDD / SD S.M.A.R.T. & Disk Health (/api/storage/smart)
 *   2. System Telemetry CPU / RAM / Uptime (/api/system/telemetry)
 *   3. NVR Channels Live, LAN Discover & Manage (/api/nvr/channels/{live,discover,manage})
 *   4. Device Audit Logs (/api/device-logs)
 *   5. Users & Active Sessions (/api/users-sessions{,/kick,/user})
 *   6. Safe Config Backup & Restore Except Network (/api/config/{backup,restore-safe})
 * - Review link
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { copyText, escapeHtml, setBusy, showConfirm } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { checkNvrHealth, nvrStatusLabel } from '../nvr.js';
import {
  VENDOR_IDS,
  defaultPortForVendor,
  isSuiteVendor,
  isAuthorityErr,
  isDegradedErr,
  degradedBannerHtml,
} from '../../core/vendors.js';

const $ = id => document.getElementById(id);

const PRE_RECORD_OPTIONS = [
  [0, 'Không (0 giây)'],
  [1, '5 giây'],
  [2, '10 giây'],
  [3, '15 giây'],
  [4, '20 giây'],
  [5, '25 giây'],
  [6, '30 giây'],
  [7, 'Tối đa (Max)'],
];

const RECORD_DELAY_OPTIONS = [
  [0, '5 giây'],
  [1, '10 giây'],
  [2, '30 giây'],
  [3, '1 phút'],
  [4, '2 phút'],
  [5, '5 phút'],
  [6, '10 phút'],
];

const DISK_STATUS_LABELS = {
  0: 'Hoạt động',
  1: 'Ngủ',
  2: 'Lỗi ổ',
  3: 'Lỗi ngủ',
  4: 'Chưa format',
  5: 'Mất mạng',
  6: 'Đang format',
  7: 'Đã đầy',
  8: 'Khác',
};

const WEB_AUTH_OPTIONS = [
  [0, 'Digest (Khuyến nghị)'],
  [1, 'Basic (Kém an toàn)'],
  [2, 'Digest / Basic'],
];

const RTSP_AUTH_OPTIONS = [
  [0, 'Tắt xác thực (Disable)'],
  [1, 'Basic'],
  [2, 'Digest (Khuyến nghị)'],
  [3, 'Digest / Basic'],
];

const DST_BIAS_OPTIONS = [
  [0, '0 phút'],
  [30, '30 phút'],
  [60, '60 phút'],
  [90, '90 phút'],
  [120, '120 phút'],
];

const NVR_PROTOCOLS = ['Private', 'ONVIF', 'RTSP', 'TVT', 'NETIP', 'Tiandy', 'Uniview', 'VIGI', 'Raysharp'];

let ctx = null;
let deviceTimeRefreshTimer = null;

function isHikCam(c) {
  const v = (c?.vendor || '').toLowerCase();
  return v === 'hikvision' || v === 'ezviz';
}

function isDahuaCam(c) {
  const v = (c?.vendor || '').toLowerCase();
  return v === 'dahua' || v === 'kbvision' || v === 'imou';
}

function isSeetongCam(c) {
  return (c?.vendor || '').toLowerCase() === 'seetong';
}

function isTVTCam(c) {
  return (c?.vendor || '').toLowerCase() === 'tvt';
}

function isXiongmaiCam(c) {
  return (c?.vendor || '').toLowerCase() === 'xiongmai';
}

function isTiandyCam(c) {
  return (c?.vendor || '').toLowerCase() === 'tiandy';
}

function isRaysharpCam(c) {
  return (c?.vendor || '').toLowerCase() === 'raysharp';
}

function isUniviewCam(c) {
  return (c?.vendor || '').toLowerCase() === 'uniview';
}

function isTPLinkCam(c) {
  return (c?.vendor || '').toLowerCase() === 'tplink';
}

function isONVIFCam(c) {
  return (c?.vendor || '').toLowerCase() === 'onvif';
}

function isWave1Cam(c) {
  return isSuiteVendor(c?.vendor);
}

function isGracefulMaintVendor(c) {
  return isTVTCam(c) || isXiongmaiCam(c) || isWave1Cam(c);
}

function isSmartpssVendor(c) {
  return isDahuaCam(c) || isTVTCam(c) || isXiongmaiCam(c) || isWave1Cam(c);
}

function isAuthorityDeniedErr(err) {
  if (isAuthorityErr(err)) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return m.includes('ret=107');
}

function renderMaintAuthorityNotice(el, label, testId) {
  if (!el) return;
  el.innerHTML = `<div class="ivms-warn-banner" data-testid="${escapeHtml(testId)}"><span aria-hidden="true">🔒</span><div><b>${escapeHtml(label)}:</b> Tài khoản hiện tại không đủ quyền quản trị cho mục này.</div></div>`;
}

function clearTimeTimer() {
  clearTimeout(deviceTimeRefreshTimer);
  deviceTimeRefreshTimer = null;
}

function isActiveCam(c) {
  return !!(c && ctx && ctx.cam()?.id === c.id);
}

function activeChannel() {
  return (ctx && ctx.tile && typeof ctx.tile.channel === 'number') ? ctx.tile.channel : 0;
}

function formatBytes(n) {
  if (!n || n < 0) return '0 B';
  if (n >= 1024 * 1024 * 1024) return (n / (1024 * 1024 * 1024)).toFixed(1) + ' GB';
  if (n >= 1024 * 1024) return (n / (1024 * 1024)).toFixed(1) + ' MB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' KB';
  return `${Math.round(n)} B`;
}

function formatDiskCapacity(n) {
  if (!n || n < 0) return '0 GB';
  return `${(n / 1e9).toFixed(1)} GB (${(n / (1024 * 1024 * 1024)).toFixed(1)} GiB)`;
}

function formatMB(mb) {
  const n = Number(mb || 0);
  if (!Number.isFinite(n) || n <= 0) return '0 MB';
  if (n >= 1024 * 1024) return (n / (1024 * 1024)).toFixed(2) + ' TB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' GB';
  return Math.round(n) + ' MB';
}

function formatUptime(sec) {
  const s = Number(sec || 0);
  if (!Number.isFinite(s) || s <= 0) return '—';
  const days = Math.floor(s / 86400);
  const hours = Math.floor((s % 86400) / 3600);
  const mins = Math.floor((s % 3600) / 60);
  const parts = [];
  if (days) parts.push(`${days} ngày`);
  if (hours) parts.push(`${hours} giờ`);
  if (mins || !parts.length) parts.push(`${mins} phút`);
  return parts.join(' ');
}

function localDateTime(d) {
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

function toApiDateTime(dtLocal) {
  if (!dtLocal) return '';
  const cleaned = String(dtLocal).replace('T', ' ').trim();
  return cleaned.length === 16 ? `${cleaned}:00` : cleaned;
}

function buildIntOptions(options, currentVal) {
  const val = Number(currentVal);
  const hasMatch = options.some(([v]) => v === val);
  const list = hasMatch || !Number.isFinite(val)
    ? options
    : [...options, [val, `Khác (${val})`]];
  return list.map(([v, label]) =>
    `<option value="${v}" ${v === val ? 'selected' : ''}>${escapeHtml(label)}</option>`
  ).join('');
}

function parseHdNo(name, fallbackIdx) {
  const m = String(name || '').match(/(\d+)$/);
  return m ? parseInt(m[1], 10) : fallbackIdx;
}

function setInlineMsg(id, text, cls) {
  const el = $(id);
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

export async function rebootDevice(c) {
  if (!c) return;
  const label = c.name || c.host;
  const ok = await showConfirm('Khởi động lại',
    `Khởi động lại camera "${label}"? Camera sẽ mất kết nối ~30–60s.`,
    { danger: true, okLabel: 'Khởi động lại' });
  if (!ok) return;
  try {
    const res = await api.post('api/reboot', { id: c.id, timeoutSeconds: store.timeoutSec() });
    showToast((res && res.note) || 'Đã gửi lệnh khởi động lại.', 'ok');
  } catch (e) {
    showToast('Lỗi khởi động lại: ' + e.message, 'err');
  }
}

async function formatStorage(c, name, btn) {
  const label = c.name || c.host;
  const ok = await showConfirm('Format bộ nhớ',
    `Format "${name}" trên thiết bị "${label}"? Toàn bộ dữ liệu ghi hình sẽ bị XOÁ SẠCH. Chỉ làm khi trạng thái báo cần format/lỗi.`,
    { danger: true, okLabel: 'Format (xoá sạch)' });
  if (!ok) return;
  const origText = btn ? btn.textContent : '';
  if (btn) {
    btn.disabled = true;
    btn.textContent = `Đang format ${name}...`;
  }
  try {
    const res = await api.post('api/storage', { id: c.id, name, timeoutSeconds: Math.max(120, store.timeoutSec()) });
    showToast((res && res.note) || 'Đã gửi lệnh format.', 'ok');
    setTimeout(() => { if (isActiveCam(c)) load(c); }, 4000);
  } catch (e) {
    showToast('Lỗi format: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) {
      btn.disabled = false;
      btn.textContent = origText;
    }
  }
}

async function setStorageProperty(c, hdNo, attr, btn, diskName = '') {
  if (!c) return;
  if (attr === 2) {
    const ok = await showConfirm(
      'Đặt chế độ Chỉ đọc (R/O)',
      'Chuyển ổ lưu trữ sang chế độ Chỉ đọc (R/O)? Thiết bị sẽ tạm ngừng ghi video mới lên ổ này cho đến khi bật lại Đọc/Ghi (R/W).',
      { danger: true, okLabel: 'Đặt Chỉ đọc (R/O)' },
    );
    if (!ok) return;
  } else if (attr === 1) {
    const ok = await showConfirm(
      'Đặt chế độ Dự phòng (Redundant)',
      'Chuyển ổ đĩa sang chế độ Dự phòng (Redundant) để sao lưu kép với ổ chính?',
      { okLabel: 'Đặt Dự phòng' },
    );
    if (!ok) return;
  }
  const bar = btn?.closest('.sd-attr-bar');
  const barBtns = bar ? Array.from(bar.querySelectorAll('button')) : [];
  barBtns.forEach(b => { b.disabled = true; });
  const workMode = attr === 0 ? 'ReadWrite' : (attr === 1 ? 'Redundant' : 'ReadOnly');
  const payload = {
    id: c.id,
    hdNo,
    attr,
    timeoutSeconds: store.timeoutSec(),
  };
  if (isSmartpssVendor(c) && diskName) {
    payload.name = diskName;
    payload.workMode = workMode;
  }
  try {
    await api.post('api/storage/property', payload);
    const label = attr === 0 ? 'Đọc/Ghi (R/W)' : (attr === 1 ? 'Dự phòng (Redundant)' : 'Chỉ đọc (R/O)');
    showToast(`Đã đặt chế độ ${label}.`, 'ok');
    await renderStorage(c);
  } catch (e) {
    showToast('Lỗi đổi thuộc tính ổ lưu trữ: ' + e.message, 'err');
    barBtns.forEach(b => { if (b.isConnected) b.disabled = false; });
  }
}

async function renderStorage(c) {
  const box = $('maint-storage');
  if (!box || !isActiveCam(c)) return;
  const params = { id: c.id, timeoutSeconds: store.timeoutSec() };
  try {
    const s = await api.get('api/storage', params);
    if (!isActiveCam(c) || !$('maint-storage')) return;
    const devs = (s && Array.isArray(s.devices)) ? s.devices : [];
    if (!devs.length) {
      const hint = isSeetongCam(c)
        ? 'Thiết bị không tích hợp khe thẻ nhớ hoặc chưa gắn lưu trữ cục bộ.'
        : 'Không phát hiện thẻ nhớ / ổ cứng (chưa gắn).';
      box.innerHTML = `<div class="row" style="align-items:center;gap:8px;margin:0"><span class="badge" data-testid="maint-no-storage-badge">Không có thẻ nhớ / lưu trữ nội bộ</span><span class="muted">${hint}</span></div>`;
      return;
    }
    const isHik = isHikCam(c);
    const isSmartpss = isSmartpssVendor(c);
    const supportsAttr = isHik || isSmartpss;

    box.innerHTML = devs.map((d, idx) => {
      const details = d.details || [];
      const total = details.reduce((sum, x) => sum + Number(x.totalBytes || 0), 0);
      const used = details.reduce((sum, x) => sum + Number(x.usedBytes || 0), 0);
      const err = details.some(x => x.isError || x.isNeedFormat) || String(d.state || '').toLowerCase() !== 'success';
      const writable = details.length > 0 && details.every(x => x.type === 'ReadWrite');
      const readonly = details.length > 0 && details.every(x => x.type === 'ReadOnly');
      const redundant = details.length > 0 && details.every(x => x.type === 'Redundant' || x.type === 'Redundancy');
      let health;
      if (!err && writable) {
        health = '<span style="color:var(--success)">HEALTHY · đọc/ghi tốt</span>';
      } else if (supportsAttr && !err && readonly) {
        health = '<span style="color:var(--warning)">CHỈ ĐỌC (R/O) · tạm ngưng ghi mới</span>';
      } else if (isSmartpss && !err && redundant) {
        health = '<span style="color:var(--info)">DỰ PHÒNG (Redundant) · sao lưu kép</span>';
      } else {
        health = '<span style="color:var(--danger)">CẦN KIỂM TRA / FORMAT</span>';
      }
      const hdNo = parseHdNo(d.name, idx);
      const redundantBtn = isSmartpss
        ? `<button class="sd-attr-btn ${redundant ? 'is-active' : ''}" type="button" data-sd-hdno="${hdNo}" data-sd-name="${escapeHtml(d.name || '')}" data-sd-attr="1" data-testid="sd-attr-redundant-${hdNo}" aria-pressed="${redundant ? 'true' : 'false'}" title="Ghi sao lưu dự phòng (Redundant)">Dự phòng (Redundant)</button>`
        : '';
      const propToggle = supportsAttr
        ? `<div class="sd-attr-bar" role="group" aria-label="Thuộc tính lưu trữ ${escapeHtml(d.name)}">
            <button class="sd-attr-btn ${writable ? 'is-active' : ''}" type="button" data-sd-hdno="${hdNo}" data-sd-name="${escapeHtml(d.name || '')}" data-sd-attr="0" data-testid="sd-attr-rw-${hdNo}" aria-pressed="${writable ? 'true' : 'false'}" title="Cho phép ghi và đọc">Đọc/Ghi (R/W)</button>
            <button class="sd-attr-btn ${readonly ? 'is-active' : ''}" type="button" data-sd-hdno="${hdNo}" data-sd-name="${escapeHtml(d.name || '')}" data-sd-attr="2" data-testid="sd-attr-ro-${hdNo}" aria-pressed="${readonly ? 'true' : 'false'}" title="Bảo vệ dữ liệu, không ghi đè">Chỉ đọc (R/O)</button>
            ${redundantBtn}
          </div>`
        : '';
      const formatRow = `<div class="row">
        <button class="btn btn-danger" type="button" data-fmt="${escapeHtml(d.name)}">Format ${escapeHtml(d.name)} (xoá sạch dữ liệu)</button>
        ${propToggle}
      </div>`;
      return `<p>Thiết bị <b>${escapeHtml(d.name)}</b> · trạng thái: ${escapeHtml(d.state || '?')} · ${health}<br>
        Tổng dung lượng: <b>${formatDiskCapacity(total)}</b> · đã dùng: ${formatBytes(used)} · ${details.length} vùng lưu trữ.<br>
        <span class="muted">Ổ “500 GB” của nhà sản xuất tương đương khoảng 466 GiB; firmware đầu ghi này chia thành nhiều vùng nên phải cộng toàn bộ, không chỉ vùng đầu.</span></p>
        ${formatRow}`;
    }).join('');
    box.querySelectorAll('button[data-fmt]').forEach(b =>
      b.addEventListener('click', () => formatStorage(c, b.getAttribute('data-fmt'), b)));
    box.querySelectorAll('button[data-sd-attr]').forEach(b =>
      b.addEventListener('click', () => setStorageProperty(
        c,
        parseInt(b.dataset.sdHdno, 10) || 0,
        parseInt(b.dataset.sdAttr, 10) || 0,
        b,
        b.dataset.sdName || '',
      )));
  } catch (e) {
    if (!isActiveCam(c)) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice($('maint-storage'), 'Ổ cứng / Lưu trữ', 'storage-authority-notice');
      return;
    }
    if (isGracefulMaintVendor(c) && isDegradedErr(e)) {
      if ($('maint-storage')) {
        $('maint-storage').innerHTML = degradedBannerHtml('Ổ cứng / Lưu trữ', 'unsupported', 'storage-unsupported-notice');
      }
      return;
    }
    if ($('maint-storage')) $('maint-storage').innerHTML = `<p class="msg err">Lỗi đọc bộ nhớ: ${escapeHtml(e.message)}</p>`;
  }
}

/* ==========================================================================
 * Recording Schedule & Live WorkState (/api/record-schedule)
 * ========================================================================== */

function renderRecordScheduleBody(c, data) {
  const el = $('maint-record-schedule');
  if (!el || !isActiveCam(c)) return;
  if (data && data.supported === false) {
    el.innerHTML = '';
    return;
  }

  const ws = (data && data.workState) || null;
  const quota = (data && data.quota) || null;
  const quotaSupported = !!(quota && quota.supported);
  let selectedMode = (data && data.mode) || (data && data.enabled ? 'continuous' : 'off');

  let workStateHtml = '';
  if (ws) {
    const recOn = !!ws.recording;
    const pills = [
      `<span class="rec-live-badge ${recOn ? 'is-recording' : 'is-idle'}" data-testid="rec-live-badge"><span class="rec-live-dot" aria-hidden="true"></span>${recOn ? 'Đang ghi hình' : 'Không ghi'}</span>`,
    ];
    if (ws.signalOk === false) {
      pills.push('<span class="badge warn">Mất tín hiệu</span>');
    }
    if (ws.bitrateKbps != null && Number(ws.bitrateKbps) > 0) {
      pills.push(`<span class="rec-metric-pill">Bitrate: ${escapeHtml(String(ws.bitrateKbps))} kbps</span>`);
    }
    if (ws.clientLinks != null && Number(ws.clientLinks) > 0) {
      pills.push(`<span class="rec-metric-pill">Kết nối: ${escapeHtml(String(ws.clientLinks))}</span>`);
    }
    if (Number(ws.diskVolumeMB) > 0) {
      const diskLabel = DISK_STATUS_LABELS[ws.diskStatus] || `Trạng thái ${ws.diskStatus}`;
      pills.push(`<span class="rec-metric-pill">Bộ nhớ trống: ${escapeHtml(formatMB(ws.diskFreeMB))} / ${escapeHtml(formatMB(ws.diskVolumeMB))} (${escapeHtml(diskLabel)})</span>`);
    }
    workStateHtml = `<div class="rec-live-bar">${pills.join('')}</div>`;
  }

  const modeBadge = selectedMode === 'custom'
    ? '<span class="pf-group-badge">Lịch tùy chỉnh</span>'
    : (selectedMode === 'continuous' ? '<span class="pf-group-badge">24/7</span>'
      : selectedMode === 'event' ? '<span class="pf-group-badge">Sự kiện</span>'
        : '<span class="pf-group-badge">Tắt</span>');

  const picRatio = quotaSupported ? Math.max(0, Math.min(100, Number(quota.picRatio || 0))) : 0;
  const recRatio = quotaSupported ? Math.max(0, Math.min(100, Number(quota.recRatio || 0))) : 0;

  const quotaHtml = quotaSupported
    ? `<div class="pf-row pf-row-wide rec-quota-box" data-testid="rec-quota-box">
        <div class="pf-presets-head" style="margin-bottom:0">
          <span class="pf-presets-title">Tỷ lệ phân bổ lưu trữ (Quota)</span>
          <span class="pf-presets-hint" id="rec-quota-summary">Ảnh ${picRatio}% · Video ${recRatio}%</span>
        </div>
        <div class="rec-quota-bar" aria-hidden="true">
          <div class="rec-quota-pic" id="rec-quota-bar-pic" style="width:${picRatio}%"></div>
          <div class="rec-quota-rec" id="rec-quota-bar-rec" style="width:${recRatio}%"></div>
        </div>
        <div class="form-grid">
          <div class="field"><label for="rec-quota-pic">Ảnh chụp (%)</label><input id="rec-quota-pic" type="number" min="0" max="100" value="${picRatio}"></div>
          <div class="field"><label for="rec-quota-rec">Video ghi hình (%)</label><input id="rec-quota-rec" type="number" min="0" max="100" value="${recRatio}"></div>
        </div>
      </div>`
    : '';

  el.innerHTML = `<section class="pf-group" data-testid="maint-record-schedule-card">
    <header class="pf-group-head">
      <h4 class="pf-group-title">Lịch ghi hình &amp; Trạng thái ghi trực tiếp</h4>
      ${modeBadge}
    </header>
    ${workStateHtml}
    <div class="pf-group-body">
      <div class="pf-row pf-row-wide">
        <div class="rec-mode-group" role="group" aria-label="Chế độ ghi hình nhanh">
          <button type="button" class="rec-mode-btn ${selectedMode === 'continuous' ? 'is-active' : ''}" data-rec-mode="continuous" aria-pressed="${selectedMode === 'continuous' ? 'true' : 'false'}">
            <strong>Ghi 24/7 Liên tục</strong>
            <small>Ghi cả ngày không ngắt quãng</small>
          </button>
          <button type="button" class="rec-mode-btn ${selectedMode === 'event' ? 'is-active' : ''}" data-rec-mode="event" aria-pressed="${selectedMode === 'event' ? 'true' : 'false'}">
            <strong>Chuyển động / Sự kiện</strong>
            <small>Chỉ ghi khi phát hiện chuyển động</small>
          </button>
          <button type="button" class="rec-mode-btn ${selectedMode === 'off' ? 'is-active' : ''}" data-rec-mode="off" aria-pressed="${selectedMode === 'off' ? 'true' : 'false'}">
            <strong>Tắt ghi hình</strong>
            <small>Ngừng ghi hình theo lịch</small>
          </button>
        </div>
        ${selectedMode === 'custom' ? '<p class="muted" style="margin-top:6px">Thiết bị đang dùng lịch tùy chỉnh theo khung giờ. Bấm 1 trong 3 chế độ trên nếu muốn ghi đè nhanh.</p>' : ''}
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="rec-recycle">
          <input type="checkbox" id="rec-recycle" ${data.recycleRecord ? 'checked' : ''}>
          <span class="pf-toggle-label">Ghi đè tự động khi đầy bộ nhớ</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="rec-audio">
          <input type="checkbox" id="rec-audio" ${data.audioRec ? 'checked' : ''}>
          <span class="pf-toggle-label">Ghi âm kèm video</span>
        </label>
      </div>
      <div class="field pf-row">
        <label for="rec-pre">Tiền ghi (Pre-record)</label>
        <select id="rec-pre">${buildIntOptions(PRE_RECORD_OPTIONS, data.preRecord ?? 0)}</select>
      </div>
      <div class="field pf-row">
        <label for="rec-delay">Trễ dừng ghi (Post-record)</label>
        <select id="rec-delay">${buildIntOptions(RECORD_DELAY_OPTIONS, data.recordDelay ?? 0)}</select>
      </div>
      ${quotaHtml}
    </div>
    <div class="ivms-card-foot">
      <button class="btn btn-primary btn-sm" type="button" id="maint-rec-save" data-testid="maint-rec-save">Lưu lịch ghi hình</button>
      <button class="btn btn-ghost btn-sm" type="button" id="maint-rec-refresh">Đọc lại</button>
      <span class="msg" id="maint-rec-msg" style="margin:0"></span>
    </div>
  </section>`;

  el.querySelectorAll('[data-rec-mode]').forEach(btn => {
    btn.addEventListener('click', () => {
      selectedMode = btn.dataset.recMode;
      el.querySelectorAll('[data-rec-mode]').forEach(b => {
        const on = b.dataset.recMode === selectedMode;
        b.classList.toggle('is-active', on);
        b.setAttribute('aria-pressed', on ? 'true' : 'false');
      });
      setInlineMsg('maint-rec-msg', 'Đã chọn chế độ — bấm "Lưu lịch ghi hình" để áp dụng.', 'info');
    });
  });

  if (quotaSupported) {
    const picEl = $('rec-quota-pic');
    const recEl = $('rec-quota-rec');
    const syncQuota = changed => {
      let p = Math.max(0, Math.min(100, parseInt(picEl.value, 10) || 0));
      let r = Math.max(0, Math.min(100, parseInt(recEl.value, 10) || 0));
      if (changed === 'pic' && p + r > 100) {
        r = 100 - p;
        recEl.value = String(r);
      } else if (changed === 'rec' && p + r > 100) {
        p = 100 - r;
        picEl.value = String(p);
      }
      if ($('rec-quota-bar-pic')) $('rec-quota-bar-pic').style.width = `${p}%`;
      if ($('rec-quota-bar-rec')) $('rec-quota-bar-rec').style.width = `${r}%`;
      if ($('rec-quota-summary')) $('rec-quota-summary').textContent = `Ảnh ${p}% · Video ${r}%`;
    };
    picEl?.addEventListener('input', () => syncQuota('pic'));
    recEl?.addEventListener('input', () => syncQuota('rec'));
  }

  $('maint-rec-refresh')?.addEventListener('click', () => renderRecordSchedule(c));

  $('maint-rec-save')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const channel = activeChannel();
    const body = {
      id: c.id,
      channel,
      enabled: selectedMode !== 'off',
      audioRec: !!$('rec-audio')?.checked,
      preRecord: parseInt($('rec-pre')?.value, 10) || 0,
      recordDelay: parseInt($('rec-delay')?.value, 10) || 0,
      recycleRecord: !!$('rec-recycle')?.checked,
      timeoutSeconds: store.timeoutSec(),
    };
    if (selectedMode === 'continuous' || selectedMode === 'event' || selectedMode === 'off') {
      body.mode = selectedMode;
    }
    if (quotaSupported && $('rec-quota-pic') && $('rec-quota-rec')) {
      const p = Math.max(0, Math.min(100, parseInt($('rec-quota-pic').value, 10) || 0));
      const r = Math.max(0, Math.min(100 - p, parseInt($('rec-quota-rec').value, 10) || 0));
      body.picRatio = p;
      body.recRatio = r;
    }
    setBusy(btn, true, 'Đang lưu...');
    setInlineMsg('maint-rec-msg', '');
    try {
      const res = await api.post('api/record-schedule', body);
      if (!isActiveCam(c)) return;
      showToast('Đã lưu lịch ghi hình.', 'ok');
      if (res && res.schedule) {
        renderRecordScheduleBody(c, res.schedule);
        setInlineMsg('maint-rec-msg', 'Đã lưu và xác nhận từ thiết bị.', 'ok');
      } else {
        await renderRecordSchedule(c);
      }
    } catch (e) {
      if (!isActiveCam(c)) return;
      setInlineMsg('maint-rec-msg', 'Lỗi lưu lịch ghi hình: ' + e.message, 'err');
      showToast('Lỗi lưu lịch ghi hình: ' + e.message, 'err');
    } finally {
      if (btn && btn.isConnected) setBusy(btn, false);
    }
  });
}

async function renderRecordSchedule(c) {
  const el = $('maint-record-schedule');
  if (!el || !isActiveCam(c)) return;
  try {
    const data = await api.get('api/record-schedule', {
      id: c.id,
      channel: activeChannel(),
      timeoutSeconds: store.timeoutSec(),
    });
    if (!isActiveCam(c) || !$('maint-record-schedule')) return;
    renderRecordScheduleBody(c, data || {});
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-record-schedule')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Lịch ghi hình (Record Schedule)', 'record-schedule-authority-notice');
    } else if (isSmartpssVendor(c)) {
      el.innerHTML = '';
    } else {
      el.innerHTML = `<p class="muted">Lịch ghi hình thẻ nhớ (cổng 8000) không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
    }
  }
}

/* ==========================================================================
 * Security & Device Name (/api/security — Hikvision + Dahua)
 * ========================================================================== */

function renderSecurityBody(c, sec) {
  const el = $('maint-security');
  if (!el || !isActiveCam(c)) return;
  if (sec && sec.supported === false) {
    el.innerHTML = '';
    return;
  }

  const smartpssSec = isSmartpssVendor(c);
  if (smartpssSec) {
    const deviceName = sec.deviceName ?? sec.machineName ?? '';
    const loginLock = !!(sec.loginLockEnabled ?? sec.lockLoginEnable);
    const onvif = !!(sec.onvifEnabled ?? sec.onvifEnable);
    const cgi = !!(sec.cgiEnabled ?? sec.cgiEnable);
    const sshSupported = sec.sshSupported !== false;
    const ssh = sshSupported && !!(sec.sshEnabled ?? sec.sshEnable);
    const telnet = !!(sec.telnetEnabled ?? sec.telnetEnable);
    const accessFilter = !!(sec.accessFilterEnabled ?? sec.accessFilterEnable);
    const limited = !!sec.authorityLimited;
    const denied = Array.isArray(sec.deniedTables) ? sec.deniedTables : [];
    const secBadgeText = isTVTCam(c)
      ? 'TVT Security'
      : (isXiongmaiCam(c)
        ? 'XMEye Security'
        : (isTiandyCam(c)
          ? 'Tiandy Security'
          : (isRaysharpCam(c)
            ? 'Raysharp Security'
            : (isUniviewCam(c)
              ? 'Uniview Security'
              : (isTPLinkCam(c)
                ? 'TP-Link Security'
                : (isONVIFCam(c) ? 'ONVIF Security' : 'DVRIP Security'))))));

    const badge = limited
      ? '<span class="badge warn" data-testid="maint-sec-authority-limited">🔒 Giới hạn quyền</span>'
      : `<span class="pf-group-badge">${escapeHtml(secBadgeText)}</span>`;

    const limitedBanner = limited
      ? `<div class="pf-row pf-row-wide ivms-warn-banner">
          <span aria-hidden="true">🔒</span>
          <div><b>Tài khoản bị giới hạn quyền quản trị:</b> Không thể truy cập đủ bảng cấu hình${denied.length ? ` (${escapeHtml(denied.join(', '))})` : ''}.</div>
        </div>`
      : '';

    el.innerHTML = `<section class="pf-group" data-testid="maint-security-card">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Bảo mật &amp; Tên thiết bị</h4>
        ${badge}
      </header>
      <div class="pf-group-body">
        ${limitedBanner}
        <div class="field pf-row pf-row-wide">
          <label for="sec-device-name">Tên thiết bị (Device Name)</label>
          <input id="sec-device-name" type="text" maxlength="64" value="${escapeHtml(deviceName)}" placeholder="vd: Đầu ghi NVR Tầng 1">
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="sec-onvif">
            <input type="checkbox" id="sec-onvif" ${onvif ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật dịch vụ ONVIF</span>
          </label>
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="sec-cgi">
            <input type="checkbox" id="sec-cgi" ${cgi ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật HTTP CGI</span>
          </label>
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="sec-login-lock">
            <input type="checkbox" id="sec-login-lock" ${loginLock ? 'checked' : ''}>
            <span class="pf-toggle-label">Khóa đăng nhập sai (Login Lock)</span>
          </label>
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="sec-access-filter">
            <input type="checkbox" id="sec-access-filter" ${accessFilter ? 'checked' : ''}>
            <span class="pf-toggle-label">Bộ lọc truy cập IP (Access Filter)</span>
          </label>
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="sec-ssh">
            <input type="checkbox" id="sec-ssh" ${ssh ? 'checked' : ''} ${sshSupported ? '' : 'disabled'}>
            <span class="pf-toggle-label">Mở dịch vụ SSH</span>
          </label>
          ${sshSupported ? '' : '<div class="muted" data-testid="maint-sec-ssh-hint" style="margin-top:4px;font-size:0.75rem">Không hỗ trợ trên firmware Tiandy NVSS</div>'}
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="sec-telnet">
            <input type="checkbox" id="sec-telnet" ${telnet ? 'checked' : ''}>
            <span class="pf-toggle-label">Mở dịch vụ Telnet</span>
          </label>
        </div>
        <div class="pf-row pf-row-wide ivms-warn-banner" id="sec-warn-banner" hidden></div>
      </div>
      <div class="ivms-card-foot">
        <button class="btn btn-primary btn-sm" type="button" id="sec-save-btn">Lưu cấu hình bảo mật</button>
        <button class="btn btn-ghost btn-sm" type="button" id="sec-refresh-btn">Đọc lại</button>
        <span class="msg" id="sec-msg" style="margin:0"></span>
      </div>
    </section>`;

    const updateDahuaWarn = () => {
      const banner = $('sec-warn-banner');
      if (!banner) return;
      if ($('sec-ssh')?.checked || $('sec-telnet')?.checked) {
        banner.hidden = false;
        banner.innerHTML = '<span aria-hidden="true">⚠️</span><div>Nên TẮT Telnet/SSH sau khi chẩn đoán để giảm bề mặt tấn công.</div>';
      } else {
        banner.hidden = true;
        banner.innerHTML = '';
      }
    };
    $('sec-ssh')?.addEventListener('change', updateDahuaWarn);
    $('sec-telnet')?.addEventListener('change', updateDahuaWarn);
    updateDahuaWarn();

    $('sec-refresh-btn')?.addEventListener('click', () => renderSecurity(c));
    $('sec-save-btn')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      setBusy(btn, true, 'Đang lưu...');
      setInlineMsg('sec-msg', '');
      try {
        const payload = {
          id: c.id,
          deviceName: ($('sec-device-name')?.value || '').trim(),
          loginLockEnabled: !!$('sec-login-lock')?.checked,
          onvifEnabled: !!$('sec-onvif')?.checked,
          cgiEnabled: !!$('sec-cgi')?.checked,
          telnetEnabled: !!$('sec-telnet')?.checked,
          accessFilterEnabled: !!$('sec-access-filter')?.checked,
          timeoutSeconds: store.timeoutSec(),
        };
        if (sshSupported) {
          payload.sshEnabled = !!$('sec-ssh')?.checked;
        }
        const res = await api.post('api/security', payload);
        if (!isActiveCam(c)) return;
        showToast('Đã lưu cấu hình bảo mật.', 'ok');
        if (res && res.security) {
          renderSecurityBody(c, res.security);
          setInlineMsg('sec-msg', 'Đã lưu và xác nhận từ thiết bị.', 'ok');
        } else {
          await renderSecurity(c);
        }
      } catch (e) {
        if (!isActiveCam(c)) return;
        setInlineMsg('sec-msg', 'Lỗi lưu bảo mật: ' + e.message, 'err');
        showToast('Lỗi lưu bảo mật: ' + e.message, 'err');
      } finally {
        if (btn && btn.isConnected) setBusy(btn, false);
      }
    });
    return;
  }

  const orig = {
    webAuth: Number(sec.webAuth ?? 0),
    rtspAuth: Number(sec.rtspAuth ?? 2),
    streamEncryptEnabled: !!sec.streamEncryptEnabled,
  };

  el.innerHTML = `<section class="pf-group" data-testid="maint-security-card">
    <header class="pf-group-head">
      <h4 class="pf-group-title">Bảo mật &amp; Tên thiết bị</h4>
      <span class="pf-group-badge">SDK Security</span>
    </header>
    <div class="pf-group-body">
      <div class="field pf-row pf-row-wide">
        <label for="sec-device-name">Tên thiết bị (Device Name)</label>
        <input id="sec-device-name" type="text" maxlength="32" value="${escapeHtml(sec.deviceName || '')}" placeholder="vd: Camera Cửa Chính">
      </div>
      <div class="field pf-row">
        <label for="sec-web-auth">Xác thực Web (HTTP/ISAPI)</label>
        <select id="sec-web-auth">${buildIntOptions(WEB_AUTH_OPTIONS, orig.webAuth)}</select>
      </div>
      <div class="field pf-row">
        <label for="sec-rtsp-auth">Xác thực RTSP</label>
        <select id="sec-rtsp-auth">${buildIntOptions(RTSP_AUTH_OPTIONS, orig.rtspAuth)}</select>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="sec-login-lock">
          <input type="checkbox" id="sec-login-lock" ${sec.loginLockEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Khóa đăng nhập sai (Illegal Login Lock)</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="sec-anti-attack">
          <input type="checkbox" id="sec-anti-attack" ${sec.antiAttackEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Chống tấn công mạng (Anti-Attack)</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="sec-stream-encrypt">
          <input type="checkbox" id="sec-stream-encrypt" ${orig.streamEncryptEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Mã hóa luồng video (Stream Encryption)</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="sec-telnet">
          <input type="checkbox" id="sec-telnet" ${sec.telnetEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Mở dịch vụ Telnet</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="sec-ssh">
          <input type="checkbox" id="sec-ssh" ${sec.sshEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Mở dịch vụ SSH</span>
        </label>
      </div>
      <div class="pf-row pf-row-wide ivms-warn-banner" id="sec-warn-banner" hidden></div>
    </div>
    <div class="ivms-card-foot">
      <button class="btn btn-primary btn-sm" type="button" id="sec-save-btn">Lưu cấu hình bảo mật</button>
      <button class="btn btn-ghost btn-sm" type="button" id="sec-refresh-btn">Đọc lại</button>
      <span class="msg" id="sec-msg" style="margin:0"></span>
    </div>
  </section>`;

  const updateWarnings = () => {
    const banner = $('sec-warn-banner');
    if (!banner) return;
    const notes = [];
    if ($('sec-stream-encrypt')?.checked) {
      notes.push('Bật Mã hóa luồng (Stream Encryption) có thể khiến đầu ghi NVR / Shinobi / RTSP tiêu chuẩn không giải mã được video nếu thiếu mã xác thực.');
    }
    const webAuthVal = parseInt($('sec-web-auth')?.value, 10);
    if (webAuthVal === 1) {
      notes.push('Xác thực Web ở chế độ Basic (kém an toàn hơn Digest — chỉ bật khi cần tương thích thiết bị cũ).');
    }
    const rtspAuthVal = parseInt($('sec-rtsp-auth')?.value, 10);
    if (rtspAuthVal === 0) {
      notes.push('Xác thực RTSP đang TẮT — thiết bị trong cùng mạng LAN có thể xem luồng RTSP không cần mật khẩu.');
    }
    if ($('sec-telnet')?.checked || $('sec-ssh')?.checked) {
      notes.push('Nên TẮT Telnet/SSH sau khi chẩn đoán để giảm bề mặt tấn công.');
    }
    if (notes.length) {
      banner.hidden = false;
      banner.innerHTML = `<span aria-hidden="true">⚠️</span><div>${notes.map(n => `<div>${escapeHtml(n)}</div>`).join('')}</div>`;
    } else {
      banner.hidden = true;
      banner.innerHTML = '';
    }
  };

  ['sec-stream-encrypt', 'sec-web-auth', 'sec-rtsp-auth', 'sec-telnet', 'sec-ssh'].forEach(id => {
    $(id)?.addEventListener('change', updateWarnings);
  });
  updateWarnings();

  $('sec-refresh-btn')?.addEventListener('click', () => renderSecurity(c));

  $('sec-save-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const nextWebAuth = parseInt($('sec-web-auth')?.value, 10);
    const nextRtspAuth = parseInt($('sec-rtsp-auth')?.value, 10);
    const nextEncrypt = !!$('sec-stream-encrypt')?.checked;

    const riskyReasons = [];
    if (nextEncrypt && !orig.streamEncryptEnabled) {
      riskyReasons.push('Bật Mã hóa luồng video (có thể làm gián đoạn NVR / Shinobi / RTSP tiêu chuẩn).');
    }
    if (nextWebAuth === 1 && orig.webAuth !== 1) {
      riskyReasons.push('Chuyển Xác thực Web sang Basic (kém an toàn hơn Digest).');
    }
    if (nextRtspAuth === 0 && orig.rtspAuth !== 0) {
      riskyReasons.push('Tắt xác thực RTSP.');
    }
    if (riskyReasons.length) {
      const ok = await showConfirm(
        'Xác nhận thay đổi bảo mật',
        `Bạn sắp áp dụng thay đổi có rủi ro:\n• ${riskyReasons.join('\n• ')}\n\nTiếp tục lưu xuống camera?`,
        { danger: true, okLabel: 'Vẫn lưu' },
      );
      if (!ok) return;
    }

    setBusy(btn, true, 'Đang lưu...');
    setInlineMsg('sec-msg', '');
    try {
      const res = await api.post('api/security', {
        id: c.id,
        deviceName: ($('sec-device-name')?.value || '').trim(),
        webAuth: Number.isFinite(nextWebAuth) ? nextWebAuth : orig.webAuth,
        rtspAuth: Number.isFinite(nextRtspAuth) ? nextRtspAuth : orig.rtspAuth,
        loginLockEnabled: !!$('sec-login-lock')?.checked,
        antiAttackEnabled: !!$('sec-anti-attack')?.checked,
        streamEncryptEnabled: nextEncrypt,
        telnetEnabled: !!$('sec-telnet')?.checked,
        sshEnabled: !!$('sec-ssh')?.checked,
        timeoutSeconds: store.timeoutSec(),
      });
      if (!isActiveCam(c)) return;
      showToast('Đã lưu cấu hình bảo mật.', 'ok');
      if (res && res.security) {
        renderSecurityBody(c, res.security);
        setInlineMsg('sec-msg', 'Đã lưu và xác nhận từ camera.', 'ok');
      } else {
        await renderSecurity(c);
      }
    } catch (e) {
      if (!isActiveCam(c)) return;
      setInlineMsg('sec-msg', 'Lỗi lưu bảo mật: ' + e.message, 'err');
      showToast('Lỗi lưu bảo mật: ' + e.message, 'err');
    } finally {
      if (btn && btn.isConnected) setBusy(btn, false);
    }
  });
}

async function renderSecurity(c) {
  const el = $('maint-security');
  if (!el || !isActiveCam(c)) return;
  try {
    const sec = await api.get('api/security', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(c) || !$('maint-security')) return;
    renderSecurityBody(c, sec || {});
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-security')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Bảo mật & Tên thiết bị', 'maint-sec-authority-notice');
    } else if (isSmartpssVendor(c)) {
      el.innerHTML = '';
    } else {
      el.innerHTML = `<p class="muted">Cấu hình bảo mật SDK không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
    }
  }
}

/* ==========================================================================
 * Device Capabilities Summary (/api/capabilities — Hikvision + Dahua)
 * ========================================================================== */

function formatCapResolution(r) {
  if (typeof r === 'string') return r;
  if (!r || typeof r !== 'object') return '';
  const dim = (r.width && r.height) ? `${r.width}×${r.height}` : (r.name || '');
  const stream = r.stream ? ` (${r.stream})` : '';
  return dim ? `${dim}${stream}` : '';
}

async function renderCapabilities(c) {
  const el = $('maint-capabilities');
  if (!el || !isActiveCam(c)) return;
  try {
    const cap = await api.get('api/capabilities', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(c) || !$('maint-capabilities') || !cap) return;
    if (cap.supported === false) {
      el.innerHTML = '';
      return;
    }

    const videoCodecs = Array.isArray(cap.videoCodecs) ? cap.videoCodecs : [];
    const audioCodecs = Array.isArray(cap.audioCodecs) ? cap.audioCodecs : [];
    const talkCodecs = Array.isArray(cap.voiceTalkCodecs) ? cap.voiceTalkCodecs : [];
    const resolutions = (Array.isArray(cap.resolutions) ? cap.resolutions : [])
      .map(formatCapResolution).filter(Boolean);
    const eventTypes = Array.isArray(cap.eventTypes) ? cap.eventTypes : [];

    const flags = [
      ['WDR', !!cap.hasWDR],
      ['HLC', !!cap.hasHLC],
      ['SmartIR', !!cap.hasSmartIR],
      ['Privacy Mask', !!cap.hasPrivacyMask],
      ['Logo Watermark', !!cap.hasLogoOverlay],
      ['Disk Quota', !!cap.quotaRatioSupported],
      [cap.maxPresets ? `PTZ (${cap.maxPresets} preset)` : 'PTZ', !!cap.ptzSupported || Number(cap.maxPresets) > 0],
    ];
    if (Number(cap.showStringNumber) > 0) {
      flags.push([`OSD ${cap.showStringNumber} dòng`, true]);
    }

    const smartpssFlags = [
      ['SMD 4.0', !!cap.supportsSMD],
      ['Đèn chớp răn đe', !!cap.supportsDeterrenceLight],
      ['Loa hú răn đe', !!cap.supportsDeterrenceSpeaker],
      ['Imou SmartTrack', !!cap.supportsImouSmartTrack],
      ['Imou LensMask', !!cap.supportsImouLensMask],
      ['HDD S.M.A.R.T.', !!cap.supportsSMART],
      ['Kênh NVR', !!cap.supportsNVRChannels],
      ['Nhật ký Audit', !!cap.supportsAuditLogs],
      ['Users & Sessions', !!cap.supportsUsersSessions],
    ].filter(([, ok]) => ok);

    const chipRow = (label, items, cls = '') => {
      if (!items.length) return '';
      return `<div class="cap-group">
        <span class="cap-group-label">${escapeHtml(label)}</span>
        <div class="cap-chip-list">${items.map(t => `<span class="cap-chip ${cls}">${escapeHtml(t)}</span>`).join('')}</div>
      </div>`;
    };

    const summaryBadges = [];
    if (videoCodecs.length) summaryBadges.push(videoCodecs.join(' / '));
    if (Number(cap.maxPresets) > 0) summaryBadges.push(`${cap.maxPresets} PTZ presets`);

    const smartpssLabel = isTVTCam(c)
      ? 'Tính năng TVT NVMS / ONVIF'
      : (isXiongmaiCam(c)
        ? 'Tính năng Xiongmai / XMEye'
        : (isTiandyCam(c)
          ? 'Tính năng Tiandy Dual-Auth'
          : (isRaysharpCam(c)
            ? 'Tính năng Raysharp HTTP JSON'
            : (isUniviewCam(c)
              ? 'Tính năng Uniview / Uniarch LAPI'
              : (isTPLinkCam(c)
                ? 'Tính năng TP-Link VIGI / Tapo'
                : (isONVIFCam(c) ? 'Tính năng ONVIF Profile S/T/G' : 'Tính năng SmartPSS DVRIP'))))));
    const smartpssGroup = smartpssFlags.length
      ? `<div class="cap-group">
          <span class="cap-group-label">${escapeHtml(smartpssLabel)}</span>
          <div class="cap-chip-list">${smartpssFlags.map(([name]) => `<span class="cap-chip cap-chip-ok">✓ ${escapeHtml(name)}</span>`).join('')}</div>
        </div>`
      : '';

    el.innerHTML = `<details class="pf-section cap-details" data-testid="maint-capabilities-card">
      <summary>
        <span>Thông số Khả năng Thiết bị (SKU Capabilities)</span>
        ${summaryBadges.length ? `<span class="pf-group-badge">${escapeHtml(summaryBadges.join(' · '))}</span>` : ''}
      </summary>
      <div class="cap-summary-grid">
        <div class="cap-group">
          <span class="cap-group-label">Phần cứng &amp; ISP</span>
          <div class="cap-chip-list">${flags.map(([name, ok]) =>
            `<span class="cap-chip ${ok ? 'cap-chip-ok' : 'cap-chip-muted'}">${ok ? '✓' : '✕'} ${escapeHtml(name)}</span>`
          ).join('')}</div>
        </div>
        ${smartpssGroup}
        ${chipRow('Codec Video', videoCodecs, 'cap-chip-accent')}
        ${chipRow('Codec Âm thanh', audioCodecs)}
        ${chipRow('Codec Đàm thoại 2 chiều', talkCodecs)}
        ${chipRow('Độ phân giải hỗ trợ', resolutions)}
        ${chipRow('Sự kiện hỗ trợ', eventTypes)}
      </div>
    </details>`;
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-capabilities')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Khả năng Thiết bị (Capabilities)', 'capabilities-authority-notice');
    } else if (isSmartpssVendor(c) || isSeetongCam(c)) {
      el.innerHTML = '';
    } else {
      el.innerHTML = `<p class="muted">Không đọc được bảng khả năng thiết bị (Capabilities): ${escapeHtml(e.message)}.</p>`;
    }
  }
}

/* ==========================================================================
 * Dahua SmartPSS Card 1: HDD & SD S.M.A.R.T. Health (/api/storage/smart)
 * ========================================================================== */

function renderSmartTempBadge(tempC) {
  const t = Number(tempC);
  if (!Number.isFinite(t) || t <= 0) {
    return '<span class="smart-temp-badge is-unknown" data-testid="smart-temp-badge">—</span>';
  }
  if (t >= 60) {
    return `<span class="smart-temp-badge is-critical" data-testid="smart-temp-badge">${t}°C · Quá nhiệt nguy hiểm!</span>`;
  }
  if (t >= 55) {
    return `<span class="smart-temp-badge is-warning" data-testid="smart-temp-badge">${t}°C · Cảnh báo nóng</span>`;
  }
  return `<span class="smart-temp-badge is-healthy" data-testid="smart-temp-badge">${t}°C · Bình thường</span>`;
}

function renderSmartSectorBadges(d) {
  const items = [
    ['Realloc', Number(d.reallocatedSectors || 0)],
    ['Pending', Number(d.pendingSectors || 0)],
    ['Uncorr', Number(d.uncorrectableSectors || 0)],
    ['CRC', Number(d.crcErrors || 0)],
  ];
  return `<div class="smart-sector-pills">${items.map(([label, val]) => {
    const cls = val > 0 ? (label === 'CRC' ? 'is-warn' : 'is-crit') : '';
    return `<span class="smart-sector-pill ${cls}">${label}: ${val}</span>`;
  }).join('')}</div>`;
}

function renderSdCidHtml(cid) {
  if (!cid || typeof cid !== 'object') return '';
  const parts = [
    cid.manufacturer ? `Hãng: ${cid.manufacturer}` : '',
    cid.productName ? `Mã: ${cid.productName}` : '',
    cid.productDate ? `SX: ${cid.productDate}` : '',
    cid.serial ? `CID-SN: ${cid.serial}` : '',
  ].filter(Boolean);
  if (!parts.length) return '';
  return `<div class="muted mono" style="font-size:0.72rem;margin-top:3px">SD CID: ${escapeHtml(parts.join(' · '))}</div>`;
}

async function renderSmartpssSmart(c) {
  const el = $('maint-smartpss-smart');
  if (!el || !isActiveCam(c)) return;
  try {
    const res = await api.get('api/storage/smart', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(c) || !$('maint-smartpss-smart')) return;
    if (res && res.supported === false) {
      el.innerHTML = '';
      return;
    }
    const disks = Array.isArray(res?.disks) ? res.disks : [];
    if (!disks.length) {
      el.innerHTML = '';
      return;
    }

    const anySmart = disks.some(d => d.smartSupported !== false && (
      d.smartSupported === true ||
      Number(d.temperatureC) > 0 ||
      Number(d.powerOnHours) > 0 ||
      Number(d.reallocatedSectors) > 0 ||
      Number(d.pendingSectors) > 0 ||
      Number(d.uncorrectableSectors) > 0 ||
      Number(d.crcErrors) > 0
    ));
    const hasCritical = disks.some(d => (d.smartSupported !== false && Number(d.temperatureC) >= 60) || String(d.health || d.healthStatus || '').toLowerCase() === 'critical');
    const hasWarn = !hasCritical && disks.some(d => (d.smartSupported !== false && Number(d.temperatureC) >= 55) || String(d.health || d.healthStatus || '').toLowerCase() === 'warning');

    const topBanner = hasCritical
      ? '<div class="smart-alert-banner is-critical" data-testid="smart-critical-banner"><span aria-hidden="true">🔥</span><div><b>CẢNH BÁO NGUY HIỂM:</b> Có ổ cứng/thẻ nhớ đang quá nhiệt (≥60°C) hoặc có lỗi S.M.A.R.T. nghiêm trọng! Hãy kiểm tra quạt tản nhiệt và sao lưu dữ liệu ngay.</div></div>'
      : (hasWarn
        ? '<div class="smart-alert-banner is-warning"><span aria-hidden="true">⚠️</span><div><b>Cảnh báo ổ lưu trữ:</b> Nhiệt độ ổ đĩa ở mức nóng (55–59°C) hoặc xuất hiện cảnh báo S.M.A.R.T.</div></div>'
        : (!anySmart
          ? '<div class="ivms-warn-banner" data-testid="smart-unsupported-banner"><span aria-hidden="true">ℹ️</span><div><b>Chế độ đọc tình trạng phân vùng ổ đĩa:</b> Firmware thiết bị này không xuất dữ liệu cảm biến S.M.A.R.T. (nhiệt độ / giờ chạy / sector lỗi); bảng bên dưới hiển thị dung lượng và trạng thái phân vùng thực tế.</div></div>'
          : ''));

    const rows = disks.map(d => {
      const cap = Number(d.capacityMB) > 0
        ? formatMB(d.capacityMB)
        : (Number(d.capacityBytes) > 0 ? formatDiskCapacity(d.capacityBytes) : '—');
      const usedText = Number(d.usedMB) > 0 ? `<div class="muted" style="font-size:0.74rem">Đã dùng: ${escapeHtml(formatMB(d.usedMB))}</div>` : '';
      const sn = d.serial || d.serialNo || '';
      const diskSmart = d.smartSupported !== false;
      const poh = Number(d.powerOnHours || 0);
      const pohText = (diskSmart && poh > 0) ? `${poh.toLocaleString('vi-VN')} giờ` : '—';
      const health = String(d.health || d.healthStatus || 'healthy').toLowerCase();
      const healthBadge = health === 'critical'
        ? '<span class="badge err">Nguy hiểm</span>'
        : (health === 'warning' ? '<span class="badge warn">Cảnh báo</span>' : '<span class="badge ok">Tốt</span>');
      const reason = d.healthReason || (Array.isArray(d.warnings) && d.warnings.length ? d.warnings.join('; ') : '');
      const cid = d.isSD ? (d.sdCid || d.cidInfo) : null;
      const tempCell = diskSmart
        ? renderSmartTempBadge(d.temperatureC)
        : '<span class="smart-temp-badge is-unknown" data-testid="smart-temp-badge">N/A (Không hỗ trợ SMART)</span>';
      const sectorCell = diskSmart
        ? renderSmartSectorBadges(d)
        : '<span class="muted" style="font-size:0.75rem" data-testid="smart-unsupported-cell">Firmware không xuất S.M.A.R.T.</span>';
      return `<tr>
        <td><b>${escapeHtml(d.name || 'HDD')}</b>${d.isSD ? ' <span class="badge info">SD</span>' : ''}</td>
        <td>
          <div>${escapeHtml(d.model || '—')}</div>
          ${sn ? `<div class="muted mono" style="font-size:0.74rem">SN: ${escapeHtml(sn)}</div>` : ''}
          ${renderSdCidHtml(cid)}
        </td>
        <td class="mono">${escapeHtml(cap)}${usedText}</td>
        <td>${tempCell}</td>
        <td class="mono">${escapeHtml(pohText)}</td>
        <td>${sectorCell}</td>
        <td>
          ${healthBadge}
          ${reason ? `<div class="muted" style="font-size:0.74rem;margin-top:2px">${escapeHtml(reason)}</div>` : ''}
        </td>
      </tr>`;
    }).join('');

    el.innerHTML = `<section class="pf-group" data-testid="smartpss-hdd-smart">
      <header class="pf-group-head">
        <h4 class="pf-group-title">${anySmart ? 'Sức khỏe Ổ cứng &amp; Thẻ nhớ (HDD S.M.A.R.T.)' : 'Tình trạng Ổ cứng &amp; Lưu trữ (Disk Health)'}</h4>
        <div class="row" style="gap:6px;margin:0">
          <span class="pf-group-badge">${disks.length} ổ</span>
          <button type="button" class="btn btn-ghost btn-xs" id="smartpss-smart-refresh">Làm mới</button>
        </div>
      </header>
      <div class="pf-group-body">
        ${topBanner ? `<div class="pf-row pf-row-wide">${topBanner}</div>` : ''}
        <div class="pf-row pf-row-wide">
          <div class="table-wrap">
            <table class="mini-table smart-table">
              <thead>
                <tr>
                  <th>Ổ đĩa</th>
                  <th>Model / Serial</th>
                  <th>Dung lượng</th>
                  <th>Nhiệt độ °C</th>
                  <th>Giờ chạy</th>
                  <th>Sector S.M.A.R.T.</th>
                  <th>Tình trạng</th>
                </tr>
              </thead>
              <tbody>${rows}</tbody>
            </table>
          </div>
        </div>
      </div>
    </section>`;

    $('smartpss-smart-refresh')?.addEventListener('click', () => renderSmartpssSmart(c));
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-smartpss-smart')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Sức khỏe Ổ cứng (HDD S.M.A.R.T.)', 'smart-authority-notice');
    } else {
      el.innerHTML = '';
    }
  }
}

/* ==========================================================================
 * Dahua SmartPSS Card 2: System Telemetry (/api/system/telemetry)
 * ========================================================================== */

async function renderSmartpssTelemetry(c) {
  const el = $('maint-smartpss-telemetry');
  if (!el || !isActiveCam(c)) return;
  try {
    const t = await api.get('api/system/telemetry', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(c) || !$('maint-smartpss-telemetry') || !t || typeof t !== 'object') return;
    if (t.supported === false) {
      el.innerHTML = '';
      return;
    }

    const cpu = Math.max(0, Math.min(100, Number(t.cpuUsagePercent ?? 0)));
    const memTotal = Math.max(0, Number(t.memoryTotalMB ?? 0));
    const memFree = Math.max(0, Number(t.memoryFreeMB ?? 0));
    const memUsed = memTotal > 0 ? Math.max(0, memTotal - memFree) : Math.max(0, Number(t.memoryUsedMB ?? 0));
    const memPct = Number.isFinite(Number(t.memoryUsedPercent))
      ? Math.max(0, Math.min(100, Math.round(Number(t.memoryUsedPercent))))
      : (memTotal > 0 ? Math.round((memUsed / memTotal) * 100) : 0);
    const hideEmptyCpu = isGracefulMaintVendor(c) && cpu === 0 && memTotal === 0;

    const barCls = pct => (pct >= 90 ? 'is-critical' : (pct >= 75 ? 'is-warning' : 'is-healthy'));

    const pills = [
      t.deviceType ? `Model: ${t.deviceType}` : '',
      t.firmwareVersion ? `FW: ${t.firmwareVersion}` : '',
      t.serialNumber ? `SN: ${t.serialNumber}` : '',
      t.processor ? `SoC: ${t.processor}` : '',
    ].filter(Boolean);

    const teleSource = isTVTCam(c)
      ? 'Thông tin hệ thống TVT NVMS / ONVIF'
      : (isXiongmaiCam(c)
        ? 'Thông tin hệ thống Xiongmai / Sofia'
        : (isTiandyCam(c)
          ? 'Thông tin hệ thống Tiandy Dual-Auth'
          : (isRaysharpCam(c)
            ? 'Thông tin hệ thống Raysharp HTTP JSON'
            : (isUniviewCam(c)
              ? 'Thông tin hệ thống Uniview LAPI'
              : (isTPLinkCam(c)
                ? 'Thông tin hệ thống TP-Link VIGI / Tapo'
                : (isONVIFCam(c) ? 'Thông tin thiết bị ONVIF' : 'Tài nguyên thời gian thực qua DVRIP'))))));
    const authBadge = t.authorityLimited
      ? '<span class="badge warn" data-testid="telemetry-authority-limited">🔒 Giới hạn quyền</span>'
      : '';

    el.innerHTML = `<section class="pf-group" data-testid="smartpss-telemetry">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Tài nguyên Hệ thống (System Telemetry)</h4>
        <div class="row" style="gap:6px;margin:0">
          ${authBadge}
          <button type="button" class="btn btn-ghost btn-xs" id="smartpss-telemetry-refresh">Làm mới</button>
        </div>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide smartpss-telemetry-grid">
          <div class="smartpss-metric-card">
            <div class="smartpss-metric-head">
              <span class="muted">CPU</span>
              <strong class="mono" data-testid="telemetry-cpu">${hideEmptyCpu ? '—' : `${cpu}%`}</strong>
            </div>
            <div class="smartpss-bar" aria-hidden="true">
              <div class="smartpss-bar-fill ${barCls(cpu)}" style="width:${cpu}%"></div>
            </div>
          </div>
          <div class="smartpss-metric-card">
            <div class="smartpss-metric-head">
              <span class="muted">RAM</span>
              <strong class="mono" data-testid="telemetry-ram">${memTotal > 0 ? `${Math.round(memUsed)} / ${Math.round(memTotal)} MB (${memPct}%)` : '—'}</strong>
            </div>
            <div class="smartpss-bar" aria-hidden="true">
              <div class="smartpss-bar-fill ${barCls(memPct)}" style="width:${memPct}%"></div>
            </div>
          </div>
          <div class="smartpss-metric-card">
            <div class="smartpss-metric-head">
              <span class="muted">Thời gian hoạt động (Uptime)</span>
              <strong class="mono" data-testid="telemetry-uptime">${escapeHtml(formatUptime(t.uptimeSeconds))}</strong>
            </div>
            <div class="muted" style="font-size:0.74rem">${escapeHtml(teleSource)}</div>
          </div>
        </div>
        ${pills.length ? `<div class="pf-row pf-row-wide cap-chip-list">${pills.map(p => `<span class="rec-metric-pill">${escapeHtml(p)}</span>`).join('')}</div>` : ''}
      </div>
    </section>`;

    $('smartpss-telemetry-refresh')?.addEventListener('click', () => renderSmartpssTelemetry(c));
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-smartpss-telemetry')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Tài nguyên Hệ thống (System Telemetry)', 'telemetry-authority-notice');
    } else {
      el.innerHTML = '';
    }
  }
}

/* ==========================================================================
 * Dahua SmartPSS Card 3: NVR Channels Live, Discover & Manage
 * ========================================================================== */

function normalizeChannelStatus(ch) {
  const raw = String(ch.status || ch.connectionState || '').trim().toLowerCase();
  if (raw === 'connected' || raw === 'online' || (ch.online === true && raw !== 'disconnected')) {
    return { label: 'Connected', cls: 'is-connected', dot: '●' };
  }
  if (raw === 'disconnected' || raw === 'offline') {
    return { label: 'Disconnected', cls: 'is-disconnected', dot: '●' };
  }
  return { label: 'Unconfigured', cls: 'is-unconfigured', dot: '○' };
}

async function renderSmartpssNvrChannels(c) {
  const el = $('maint-smartpss-nvr-channels');
  if (!el || !isActiveCam(c)) return;
  try {
    const res = await api.get('api/nvr/channels/live', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(c) || !$('maint-smartpss-nvr-channels')) return;
    if (res && res.supported === false) {
      el.innerHTML = '';
      return;
    }
    const channels = Array.isArray(res?.channels) ? res.channels : [];
    const total = Number(res?.totalChannels ?? channels.length);
    const active = Number(res?.activeChannels ?? channels.filter(ch => normalizeChannelStatus(ch).label === 'Connected').length);
    if (!channels.length && total === 0) {
      el.innerHTML = '';
      return;
    }

    const zeroBased = channels.some(ch => Number(ch.channel) === 0);
    const displayChNum = chNum => (zeroBased ? Number(chNum) + 1 : Number(chNum));
    const defaultPort = defaultPortForVendor(c.vendor);
    const readOnly = !!res?.authorityLimited;

    const rows = channels.map((ch, i) => {
      const st = normalizeChannelStatus(ch);
      const ip = ch.ip || ch.address || '';
      const port = ch.port ? `:${ch.port}` : '';
      const proto = ch.protocol || ch.protocolType || '—';
      const br = Number(ch.bitRateKbps) > 0 ? `${ch.bitRateKbps} kbps` : '—';
      const userHint = ch.username || ch.userName ? `<span class="muted"> · ${escapeHtml(ch.username || ch.userName)}</span>` : '';
      const poeBadge = ch.poe ? ' <span class="badge info">PoE</span>' : '';
      return `<tr data-nvr-ch-idx="${i}">
        <td class="mono"><b>K${escapeHtml(String(displayChNum(ch.channel)))}</b></td>
        <td><span class="nvr-ch-status ${st.cls}" data-testid="nvr-ch-status-${escapeHtml(String(ch.channel))}">${st.dot} ${st.label}</span></td>
        <td>
          <div>${escapeHtml(ch.name || '—')}${poeBadge}</div>
          ${ch.vendor ? `<div class="muted" style="font-size:0.74rem">${escapeHtml(ch.vendor)}${userHint}</div>` : ''}
        </td>
        <td class="mono">${ip ? escapeHtml(ip + port) : '<span class="muted">—</span>'}</td>
        <td>${escapeHtml(proto)}</td>
        <td class="mono">${escapeHtml(br)}</td>
        <td>
          <div class="row" style="gap:4px;margin:0;flex-wrap:nowrap">
            <button type="button" class="btn btn-xs btn-secondary" data-nvr-ch-edit="${i}" ${readOnly ? 'disabled' : ''}>Sửa</button>
            <button type="button" class="btn btn-xs btn-ghost" data-nvr-ch-del="${i}" ${readOnly || (!ip && st.label === 'Unconfigured') ? 'disabled' : ''}>Xóa</button>
          </div>
        </td>
      </tr>`;
    }).join('');

    const protoOpts = NVR_PROTOCOLS.map(p => `<option value="${p}">${p}</option>`).join('');
    const readOnlyBadge = readOnly
      ? '<span class="badge warn" data-testid="nvr-ch-authority-limited">🔒 Chỉ xem</span>'
      : '';

    el.innerHTML = `<section class="pf-group" data-testid="smartpss-nvr-channels">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Kênh NVR Trực tiếp &amp; Quản lý (NVR Channels)</h4>
        <div class="row" style="gap:6px;margin:0">${readOnlyBadge}<span class="pf-group-badge" data-testid="nvr-ch-summary">${active}/${total} kênh online</span></div>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide row" style="gap:8px;flex-wrap:wrap">
          <button type="button" class="btn btn-secondary btn-sm" id="nvr-ch-discover-btn" data-testid="nvr-ch-discover-btn" ${readOnly ? 'disabled' : ''}>🔍 Quét camera LAN từ NVR</button>
          <button type="button" class="btn btn-primary btn-sm" id="nvr-ch-add-toggle" data-testid="nvr-ch-add-toggle" ${readOnly ? 'disabled' : ''}>+ Thêm kênh NVR</button>
          <button type="button" class="btn btn-ghost btn-sm" id="nvr-ch-refresh-btn">Làm mới</button>
        </div>

        <div id="nvr-ch-discover-results" class="pf-row pf-row-wide" data-testid="nvr-ch-discover-results" hidden></div>

        <div id="nvr-ch-form-wrap" class="pf-row pf-row-wide smartpss-inline-form" data-testid="nvr-ch-form" hidden>
          <div class="ai-section-head">
            <strong id="nvr-ch-form-title">Thêm kênh NVR mới</strong>
            <button type="button" class="btn btn-xs btn-ghost" id="nvr-ch-form-close">Đóng ✕</button>
          </div>
          <input type="hidden" id="nvr-ch-action" value="add">
          <div class="form-grid">
            <div class="field field-sm">
              <label for="nvr-ch-num">Kênh (channel index)</label>
              <input id="nvr-ch-num" data-testid="nvr-ch-num" type="number" min="0" max="128" value="${channels.length}">
            </div>
            <div class="field field-sm">
              <label for="nvr-ch-name">Tên kênh</label>
              <input id="nvr-ch-name" data-testid="nvr-ch-name" type="text" maxlength="64" placeholder="vd: Cổng phụ">
            </div>
            <div class="field field-sm">
              <label for="nvr-ch-ip">Địa chỉ IP Camera</label>
              <input id="nvr-ch-ip" data-testid="nvr-ch-ip" type="text" placeholder="192.168.1.50">
            </div>
            <div class="field field-sm">
              <label for="nvr-ch-port">Cổng</label>
              <input id="nvr-ch-port" data-testid="nvr-ch-port" type="number" min="1" max="65535" value="${defaultPort}">
            </div>
            <div class="field field-sm">
              <label for="nvr-ch-proto">Giao thức</label>
              <select id="nvr-ch-proto" data-testid="nvr-ch-proto">${protoOpts}</select>
            </div>
            <div class="field field-sm">
              <label for="nvr-ch-user">Tài khoản camera</label>
              <input id="nvr-ch-user" data-testid="nvr-ch-user" type="text" value="admin" autocomplete="off">
            </div>
            <div class="field field-sm">
              <label for="nvr-ch-pass">Mật khẩu camera (chỉ ghi)</label>
              <input id="nvr-ch-pass" data-testid="nvr-ch-pass" type="password" autocomplete="new-password" placeholder="Nhập mật khẩu camera">
            </div>
          </div>
          <div class="row" style="margin-top:8px;gap:8px;align-items:center">
            <button type="button" class="btn btn-primary btn-sm" id="nvr-ch-form-submit" data-testid="nvr-ch-form-submit">Lưu kênh NVR</button>
            <span class="msg" id="nvr-ch-form-msg" style="margin:0"></span>
          </div>
        </div>

        <div class="pf-row pf-row-wide">
          <div class="table-wrap">
            <table class="mini-table">
              <thead>
                <tr>
                  <th>Kênh</th>
                  <th>Trạng thái</th>
                  <th>Tên / Hãng</th>
                  <th>IP : Cổng</th>
                  <th>Giao thức</th>
                  <th>Bitrate</th>
                  <th>Thao tác</th>
                </tr>
              </thead>
              <tbody>${rows || '<tr><td colspan="7" class="empty-hint">Chưa có kênh NVR nào.</td></tr>'}</tbody>
            </table>
          </div>
        </div>
        <div class="pf-row pf-row-wide"><span class="msg" id="nvr-ch-msg" style="margin:0"></span></div>
      </div>
    </section>`;

    const openForm = (mode, preset = {}) => {
      const wrap = $('nvr-ch-form-wrap');
      if (!wrap) return;
      wrap.hidden = false;
      $('nvr-ch-action').value = mode;
      $('nvr-ch-form-title').textContent = mode === 'update'
        ? `Cập nhật kênh K${displayChNum(preset.channel ?? 0)}`
        : 'Thêm kênh NVR mới';
      $('nvr-ch-num').value = String(preset.channel ?? channels.length);
      $('nvr-ch-name').value = preset.name || '';
      $('nvr-ch-ip').value = preset.ip || '';
      $('nvr-ch-port').value = String(preset.port || defaultPort);
      const protoSel = $('nvr-ch-proto');
      if (protoSel && preset.protocol) {
        if (!Array.from(protoSel.options).some(o => o.value === preset.protocol)) {
          const opt = document.createElement('option');
          opt.value = preset.protocol;
          opt.textContent = preset.protocol;
          protoSel.appendChild(opt);
        }
        protoSel.value = preset.protocol;
      }
      $('nvr-ch-user').value = preset.username || 'admin';
      // Security invariant: NEVER pre-populate any password!
      $('nvr-ch-pass').value = '';
      setInlineMsg('nvr-ch-form-msg', '');
    };

    $('nvr-ch-refresh-btn')?.addEventListener('click', () => renderSmartpssNvrChannels(c));
    $('nvr-ch-add-toggle')?.addEventListener('click', () => {
      const freeSlot = channels.find(ch => normalizeChannelStatus(ch).label === 'Unconfigured');
      openForm('add', { channel: freeSlot ? freeSlot.channel : channels.length });
    });
    $('nvr-ch-form-close')?.addEventListener('click', () => {
      const wrap = $('nvr-ch-form-wrap');
      if (wrap) wrap.hidden = true;
      if ($('nvr-ch-pass')) $('nvr-ch-pass').value = '';
    });

    el.querySelectorAll('[data-nvr-ch-edit]').forEach(btn => {
      btn.addEventListener('click', () => {
        const ch = channels[parseInt(btn.dataset.nvrChEdit, 10)];
        if (!ch) return;
        openForm('update', {
          channel: ch.channel,
          name: ch.name || '',
          ip: ch.ip || ch.address || '',
          port: ch.port || defaultPort,
          protocol: ch.protocol || ch.protocolType || 'Private',
          username: ch.username || ch.userName || 'admin',
        });
      });
    });

    el.querySelectorAll('[data-nvr-ch-del]').forEach(btn => {
      btn.addEventListener('click', async () => {
        const ch = channels[parseInt(btn.dataset.nvrChDel, 10)];
        if (!ch) return;
        const ok = await showConfirm(
          'Xóa kênh NVR',
          `Xóa camera "${ch.name || ch.ip || ('K' + displayChNum(ch.channel))}" khỏi kênh K${displayChNum(ch.channel)} của đầu ghi "${c.name || c.host}"?`,
          { danger: true, okLabel: 'Xóa kênh' },
        );
        if (!ok) return;
        setBusy(btn, true, 'Đang xóa...');
        try {
          await api.post('api/nvr/channels/manage', {
            id: c.id,
            action: 'delete',
            channel: ch.channel,
            timeoutSeconds: store.timeoutSec(),
          });
          if (!isActiveCam(c)) return;
          showToast(`Đã xóa kênh K${displayChNum(ch.channel)}.`, 'ok');
          await renderSmartpssNvrChannels(c);
        } catch (e) {
          if (!isActiveCam(c)) return;
          setInlineMsg('nvr-ch-msg', 'Lỗi xóa kênh NVR: ' + e.message, 'err');
          showToast('Lỗi xóa kênh NVR: ' + e.message, 'err');
        } finally {
          if (btn && btn.isConnected) setBusy(btn, false);
        }
      });
    });

    $('nvr-ch-form-submit')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      const action = $('nvr-ch-action')?.value === 'update' ? 'update' : 'add';
      const channel = parseInt($('nvr-ch-num')?.value, 10);
      const ip = ($('nvr-ch-ip')?.value || '').trim();
      const port = parseInt($('nvr-ch-port')?.value, 10) || defaultPort;
      if (!Number.isFinite(channel) || channel < 0) {
        setInlineMsg('nvr-ch-form-msg', 'Số kênh không hợp lệ.', 'err');
        return;
      }
      if (!ip) {
        setInlineMsg('nvr-ch-form-msg', 'Cần nhập địa chỉ IP camera.', 'err');
        return;
      }
      const payload = {
        id: c.id,
        action,
        channel,
        name: ($('nvr-ch-name')?.value || '').trim(),
        ip,
        port,
        protocol: $('nvr-ch-proto')?.value || 'Private',
        username: ($('nvr-ch-user')?.value || '').trim(),
        timeoutSeconds: store.timeoutSec(),
      };
      const pass = $('nvr-ch-pass')?.value || '';
      if (pass) payload.password = pass;

      setBusy(btn, true, 'Đang lưu...');
      setInlineMsg('nvr-ch-form-msg', '');
      try {
        await api.post('api/nvr/channels/manage', payload);
        if (!isActiveCam(c)) return;
        if ($('nvr-ch-pass')) $('nvr-ch-pass').value = '';
        showToast(action === 'update' ? `Đã cập nhật kênh ${channel}.` : `Đã thêm kênh ${channel}.`, 'ok');
        await renderSmartpssNvrChannels(c);
      } catch (e) {
        if (!isActiveCam(c)) return;
        setInlineMsg('nvr-ch-form-msg', 'Lỗi lưu kênh: ' + e.message, 'err');
        showToast('Lỗi lưu kênh NVR: ' + e.message, 'err');
      } finally {
        if (btn && btn.isConnected) setBusy(btn, false);
      }
    });

    $('nvr-ch-discover-btn')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      const box = $('nvr-ch-discover-results');
      if (!box) return;
      setBusy(btn, true, 'Đang quét LAN...');
      box.hidden = false;
      box.innerHTML = '<p class="muted">Đang quét camera trên mạng LAN từ đầu ghi NVR...</p>';
      try {
        const dRes = await api.post('api/nvr/channels/discover', {
          id: c.id,
          timeoutSeconds: Math.max(30, store.timeoutSec()),
        });
        if (!isActiveCam(c)) return;
        const devs = Array.isArray(dRes?.devices) ? dRes.devices : [];
        if (!devs.length) {
          box.innerHTML = '<p class="muted">Không tìm thấy camera nào trong mạng LAN của đầu ghi.</p>';
          return;
        }
        const dRows = devs.map((d, i) => {
          const dip = d.ip || d.address || '';
          const dport = d.port || defaultPort;
          return `<tr>
            <td class="mono">${escapeHtml(dip)}</td>
            <td class="mono">${escapeHtml(String(dport))}</td>
            <td>${escapeHtml(d.vendor || '—')}</td>
            <td>${escapeHtml(d.model || d.deviceType || '—')}</td>
            <td class="mono">${escapeHtml(d.mac || '—')}</td>
            <td>${escapeHtml(d.protocol || d.protocolType || 'Private')}</td>
            <td><button type="button" class="btn btn-xs btn-primary" data-nvr-disc-pick="${i}">+ Chọn thêm</button></td>
          </tr>`;
        }).join('');
        box.innerHTML = `<div class="smartpss-inline-form">
          <div class="ai-section-head">
            <strong>Camera phát hiện từ NVR (${devs.length})</strong>
            <button type="button" class="btn btn-xs btn-ghost" id="nvr-disc-close">Ẩn ✕</button>
          </div>
          <div class="table-wrap">
            <table class="mini-table">
              <thead><tr><th>IP</th><th>Cổng</th><th>Hãng</th><th>Model</th><th>MAC</th><th>Giao thức</th><th></th></tr></thead>
              <tbody>${dRows}</tbody>
            </table>
          </div>
        </div>`;
        $('nvr-disc-close')?.addEventListener('click', () => { box.hidden = true; });
        box.querySelectorAll('[data-nvr-disc-pick]').forEach(pickBtn => {
          pickBtn.addEventListener('click', () => {
            const picked = devs[parseInt(pickBtn.dataset.nvrDiscPick, 10)];
            if (!picked) return;
            const freeSlot = channels.find(ch => normalizeChannelStatus(ch).label === 'Unconfigured');
            openForm('add', {
              channel: freeSlot ? freeSlot.channel : channels.length,
              name: picked.model || picked.deviceType || '',
              ip: picked.ip || picked.address || '',
              port: picked.port || defaultPort,
              protocol: picked.protocol || picked.protocolType || 'Private',
              username: 'admin',
            });
          });
        });
      } catch (e) {
        if (!isActiveCam(c)) return;
        box.innerHTML = `<p class="msg err">Lỗi quét camera từ NVR: ${escapeHtml(e.message)}</p>`;
      } finally {
        if (btn && btn.isConnected) setBusy(btn, false);
      }
    });
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-smartpss-nvr-channels')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Kênh NVR Trực tiếp (NVR Channels)', 'nvr-ch-authority-notice');
    } else {
      el.innerHTML = '';
    }
  }
}

/* ==========================================================================
 * Dahua SmartPSS Card 4: Device Audit Logs (/api/device-logs)
 * ========================================================================== */

function formatLogDetail(entry) {
  if (entry.detailText) return String(entry.detailText);
  if (typeof entry.detail === 'string') return entry.detail;
  if (entry.detail && typeof entry.detail === 'object') {
    const pairs = Object.entries(entry.detail)
      .filter(([, v]) => v !== null && v !== undefined && v !== '')
      .map(([k, v]) => `${k}=${typeof v === 'object' ? JSON.stringify(v) : v}`);
    return pairs.join(', ');
  }
  return '—';
}

function renderDeviceLogRows(logs) {
  const tbody = $('dlog-tbody');
  const countBadge = $('dlog-count-badge');
  if (countBadge) countBadge.textContent = `${logs.length} bản ghi`;
  if (!tbody) return;
  if (!logs.length) {
    tbody.innerHTML = '<tr><td colspan="4" class="empty-hint">Không có bản ghi nhật ký nào trong khoảng thời gian này.</td></tr>';
    return;
  }
  tbody.innerHTML = logs.map(l => `<tr>
    <td class="mono" style="white-space:nowrap">${escapeHtml(l.time || '—')}</td>
    <td><span class="badge">${escapeHtml(l.type || '—')}</span></td>
    <td class="mono">${escapeHtml(l.user || '—')}</td>
    <td class="smartpss-log-detail">${escapeHtml(formatLogDetail(l))}</td>
  </tr>`).join('');
}

async function renderSmartpssLogs(c) {
  const el = $('maint-smartpss-logs');
  if (!el || !isActiveCam(c)) return;

  const now = new Date();
  const dayAgo = new Date(now.getTime() - 24 * 3600 * 1000);
  const startInit = localDateTime(dayAgo);
  const endInit = localDateTime(now);

  try {
    const res = await api.get('api/device-logs', {
      id: c.id,
      start: toApiDateTime(startInit),
      end: toApiDateTime(endInit),
      limit: 100,
      timeoutSeconds: store.timeoutSec(),
    });
    if (!isActiveCam(c) || !$('maint-smartpss-logs')) return;
    if (res && res.supported === false) {
      el.innerHTML = '';
      return;
    }
    const logs = Array.isArray(res?.logs) ? res.logs : [];

    el.innerHTML = `<section class="pf-group" data-testid="smartpss-device-logs">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Nhật ký Hệ thống (Device Audit Logs)</h4>
        <span class="pf-group-badge" id="dlog-count-badge">${logs.length} bản ghi</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide smartpss-log-toolbar">
          <div class="field field-sm">
            <label for="dlog-start">Từ lúc</label>
            <input id="dlog-start" data-testid="dlog-start" type="datetime-local" step="1" value="${escapeHtml(startInit)}">
          </div>
          <div class="field field-sm">
            <label for="dlog-end">Đến lúc</label>
            <input id="dlog-end" data-testid="dlog-end" type="datetime-local" step="1" value="${escapeHtml(endInit)}">
          </div>
          <div class="field field-sm" style="max-width:110px">
            <label for="dlog-limit">Giới hạn</label>
            <select id="dlog-limit">
              <option value="50">50</option>
              <option value="100" selected>100</option>
              <option value="200">200</option>
            </select>
          </div>
          <button type="button" class="btn btn-primary btn-sm" id="dlog-query-btn" data-testid="device-logs-query">Tra cứu</button>
        </div>
        <div class="pf-row pf-row-wide">
          <span class="msg" id="dlog-msg" style="margin:0 0 6px 0"></span>
          <div class="table-wrap smartpss-log-scroll">
            <table class="mini-table">
              <thead><tr><th>Thời gian</th><th>Loại</th><th>Tài khoản</th><th>Chi tiết</th></tr></thead>
              <tbody id="dlog-tbody" data-testid="device-logs-tbody"></tbody>
            </table>
          </div>
        </div>
      </div>
    </section>`;

    renderDeviceLogRows(logs);

    $('dlog-query-btn')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      const start = toApiDateTime($('dlog-start')?.value);
      const end = toApiDateTime($('dlog-end')?.value);
      const limit = parseInt($('dlog-limit')?.value, 10) || 100;
      setBusy(btn, true, 'Đang tra cứu...');
      setInlineMsg('dlog-msg', '');
      try {
        const fresh = await api.get('api/device-logs', {
          id: c.id,
          start,
          end,
          limit,
          timeoutSeconds: store.timeoutSec(),
        });
        if (!isActiveCam(c)) return;
        const freshLogs = Array.isArray(fresh?.logs) ? fresh.logs : [];
        renderDeviceLogRows(freshLogs);
      } catch (e) {
        if (!isActiveCam(c)) return;
        setInlineMsg('dlog-msg', 'Lỗi tra cứu nhật ký: ' + e.message, 'err');
      } finally {
        if (btn && btn.isConnected) setBusy(btn, false);
      }
    });
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-smartpss-logs')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Nhật ký Hệ thống (Device Audit Logs)', 'logs-authority-notice');
    } else {
      el.innerHTML = '';
    }
  }
}

/* ==========================================================================
 * Dahua SmartPSS Card 5: Users & Active Sessions (/api/users-sessions)
 * ========================================================================== */

async function renderSmartpssUsersSessions(c) {
  const el = $('maint-smartpss-users');
  if (!el || !isActiveCam(c)) return;
  try {
    const res = await api.get('api/users-sessions', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(c) || !$('maint-smartpss-users') || !res || typeof res !== 'object') return;
    if (res.supported === false) {
      el.innerHTML = '';
      return;
    }

    const limited = !!res.authorityLimited;
    const supportsKick = !isGracefulMaintVendor(c) && res.kickSupported !== false;
    const users = Array.isArray(res.users) ? res.users : [];
    const groups = Array.isArray(res.groups) ? res.groups : [];
    const sessions = Array.isArray(res.sessions) ? res.sessions : [];

    const groupNames = groups.map(g => (typeof g === 'string' ? g : g?.name)).filter(Boolean);
    const selectGroups = groupNames.length ? groupNames : ['user', 'admin'];

    const authHeaderBadge = limited
      ? '<span class="badge warn" data-testid="users-authority-badge">🔒 Giới hạn quyền</span>'
      : '';

    const authNotice = limited
      ? `<div class="pf-row pf-row-wide ivms-warn-banner" data-testid="users-authority-limited">
          <span aria-hidden="true">🔒</span>
          <div><b>Chỉ xem (Authority Limited):</b> Tài khoản hiện tại không đủ quyền quản trị để tạo/xóa tài khoản hoặc ngắt phiên đăng nhập khác.</div>
        </div>`
      : '';

    const sessionRows = sessions.length
      ? sessions.map(s => `<tr>
          <td class="mono">${escapeHtml(String(s.id ?? '—'))}</td>
          <td><b>${escapeHtml(s.name || '—')}</b></td>
          <td>${escapeHtml(s.group || '—')}</td>
          <td class="mono">${escapeHtml(s.clientAddress || '—')}</td>
          <td>${escapeHtml(s.clientType || '—')}</td>
          <td class="mono">${escapeHtml(s.loginTime || '—')}</td>
          <td>
            ${supportsKick
              ? `<button type="button" class="btn btn-xs btn-danger" data-kick-session="${escapeHtml(String(s.id))}" data-kick-user="${escapeHtml(s.name || '')}" data-testid="kick-session-${escapeHtml(String(s.id))}" ${limited ? 'disabled' : ''}>Ngắt phiên (Kick)</button>`
              : '<span class="muted" data-testid="kick-unsupported">—</span>'}
          </td>
        </tr>`).join('')
      : '<tr><td colspan="7" class="empty-hint">Không có phiên đăng nhập nào đang hoạt động.</td></tr>';

    const userRows = users.length
      ? users.map(u => `<tr>
          <td><b>${escapeHtml(u.name || '—')}</b></td>
          <td><span class="badge">${escapeHtml(u.group || '—')}</span></td>
          <td class="muted">${escapeHtml(u.memo || '—')}</td>
          <td>${u.reserved ? '<span class="badge info">Hệ thống</span>' : '<span class="badge">Thường</span>'}</td>
          <td>
            <button type="button" class="btn btn-xs btn-ghost" data-del-user="${escapeHtml(u.name || '')}" data-testid="del-user-${escapeHtml(u.name || '')}" ${limited || u.reserved ? 'disabled' : ''}>Xóa</button>
          </td>
        </tr>`).join('')
      : '<tr><td colspan="5" class="empty-hint">Chưa đọc được danh sách tài khoản.</td></tr>';

    const createFormHtml = !limited
      ? `<div class="pf-row pf-row-wide smartpss-inline-form" data-testid="smartpss-create-user-form">
          <div style="font-size:0.84rem;font-weight:600;margin-bottom:6px">Thêm tài khoản thiết bị mới</div>
          <div class="form-grid">
            <div class="field field-sm">
              <label for="usr-new-name">Tên tài khoản</label>
              <input id="usr-new-name" data-testid="usr-new-name" type="text" maxlength="32" autocomplete="off" placeholder="vd: operator1">
            </div>
            <div class="field field-sm">
              <label for="usr-new-pass">Mật khẩu (chỉ ghi)</label>
              <input id="usr-new-pass" data-testid="usr-new-pass" type="password" autocomplete="new-password" placeholder="Nhập mật khẩu mạnh">
            </div>
            <div class="field field-sm">
              <label for="usr-new-group">Nhóm quyền</label>
              <select id="usr-new-group" data-testid="usr-new-group">
                ${selectGroups.map(g => `<option value="${escapeHtml(g)}">${escapeHtml(g)}</option>`).join('')}
              </select>
            </div>
            <div class="field field-sm">
              <label for="usr-new-memo">Ghi chú</label>
              <input id="usr-new-memo" data-testid="usr-new-memo" type="text" maxlength="64" placeholder="Tùy chọn">
            </div>
          </div>
          <div class="row" style="margin-top:8px;gap:8px;align-items:center">
            <button type="button" class="btn btn-primary btn-sm" id="usr-create-btn" data-testid="usr-create-btn">+ Tạo tài khoản</button>
            <span class="msg" id="usr-action-msg" style="margin:0"></span>
          </div>
        </div>`
      : '<div class="pf-row pf-row-wide"><span class="msg" id="usr-action-msg" style="margin:0"></span></div>';

    el.innerHTML = `<section class="pf-group" data-testid="smartpss-users-sessions">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Tài khoản &amp; Phiên đăng nhập (Users &amp; Active Sessions)</h4>
        <div class="row" style="gap:6px;margin:0">
          ${authHeaderBadge}
          <span class="pf-group-badge">${users.length} tài khoản · ${sessions.length} phiên</span>
          <button type="button" class="btn btn-ghost btn-xs" id="usr-sessions-refresh">Làm mới</button>
        </div>
      </header>
      <div class="pf-group-body">
        ${authNotice}
        <div class="pf-row pf-row-wide">
          <div style="font-size:0.84rem;font-weight:600;margin-bottom:6px">Phiên đang kết nối (Active Sessions)</div>
          <div class="table-wrap">
            <table class="mini-table" data-testid="smartpss-sessions-table">
              <thead><tr><th>ID</th><th>Tài khoản</th><th>Nhóm</th><th>Client IP</th><th>Ứng dụng</th><th>Đăng nhập lúc</th><th>Thao tác</th></tr></thead>
              <tbody>${sessionRows}</tbody>
            </table>
          </div>
        </div>
        <div class="pf-row pf-row-wide">
          <div style="font-size:0.84rem;font-weight:600;margin-bottom:6px">Danh sách tài khoản thiết bị</div>
          <div class="table-wrap">
            <table class="mini-table" data-testid="smartpss-users-table">
              <thead><tr><th>Tài khoản</th><th>Nhóm</th><th>Ghi chú</th><th>Loại</th><th>Thao tác</th></tr></thead>
              <tbody>${userRows}</tbody>
            </table>
          </div>
        </div>
        ${createFormHtml}
      </div>
    </section>`;

    $('usr-sessions-refresh')?.addEventListener('click', () => renderSmartpssUsersSessions(c));

    el.querySelectorAll('[data-kick-session]').forEach(btn => {
      btn.addEventListener('click', async () => {
        const sid = parseInt(btn.dataset.kickSession, 10);
        const uname = btn.dataset.kickUser || `#${sid}`;
        const ok = await showConfirm(
          'Ngắt phiên đăng nhập (Kick)',
          `Buộc ngắt kết nối phiên #${sid} (${uname}) khỏi thiết bị "${c.name || c.host}"?`,
          { danger: true, okLabel: 'Ngắt phiên' },
        );
        if (!ok) return;
        setBusy(btn, true, 'Đang ngắt...');
        setInlineMsg('usr-action-msg', '');
        try {
          await api.post('api/users-sessions/kick', {
            id: c.id,
            sessionId: sid,
            timeoutSeconds: store.timeoutSec(),
          });
          if (!isActiveCam(c)) return;
          showToast(`Đã ngắt phiên #${sid}.`, 'ok');
          await renderSmartpssUsersSessions(c);
        } catch (e) {
          if (!isActiveCam(c)) return;
          setInlineMsg('usr-action-msg', 'Lỗi ngắt phiên: ' + e.message, 'err');
          showToast('Lỗi ngắt phiên: ' + e.message, 'err');
        } finally {
          if (btn && btn.isConnected) setBusy(btn, false);
        }
      });
    });

    el.querySelectorAll('[data-del-user]').forEach(btn => {
      btn.addEventListener('click', async () => {
        const name = btn.dataset.delUser;
        if (!name) return;
        const ok = await showConfirm(
          'Xóa tài khoản thiết bị',
          `Xác nhận xóa tài khoản "${name}" trên thiết bị "${c.name || c.host}"?`,
          { danger: true, okLabel: 'Xóa tài khoản' },
        );
        if (!ok) return;
        setBusy(btn, true, 'Đang xóa...');
        setInlineMsg('usr-action-msg', '');
        try {
          await api.post('api/users-sessions/user', {
            id: c.id,
            action: 'delete',
            name,
            timeoutSeconds: store.timeoutSec(),
          });
          if (!isActiveCam(c)) return;
          showToast(`Đã xóa tài khoản "${name}".`, 'ok');
          await renderSmartpssUsersSessions(c);
        } catch (e) {
          if (!isActiveCam(c)) return;
          setInlineMsg('usr-action-msg', 'Lỗi xóa tài khoản: ' + e.message, 'err');
          showToast('Lỗi xóa tài khoản: ' + e.message, 'err');
        } finally {
          if (btn && btn.isConnected) setBusy(btn, false);
        }
      });
    });

    $('usr-create-btn')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      const name = ($('usr-new-name')?.value || '').trim();
      const password = $('usr-new-pass')?.value || '';
      const group = $('usr-new-group')?.value || 'user';
      const memo = ($('usr-new-memo')?.value || '').trim();
      if (!name || !password) {
        setInlineMsg('usr-action-msg', 'Cần nhập đầy đủ tên tài khoản và mật khẩu.', 'err');
        return;
      }
      setBusy(btn, true, 'Đang tạo...');
      setInlineMsg('usr-action-msg', '');
      try {
        await api.post('api/users-sessions/user', {
          id: c.id,
          action: 'create',
          name,
          password,
          group,
          memo,
          timeoutSeconds: store.timeoutSec(),
        });
        if (!isActiveCam(c)) return;
        if ($('usr-new-pass')) $('usr-new-pass').value = '';
        showToast(`Đã tạo tài khoản "${name}".`, 'ok');
        await renderSmartpssUsersSessions(c);
      } catch (e) {
        if (!isActiveCam(c)) return;
        setInlineMsg('usr-action-msg', 'Lỗi tạo tài khoản: ' + e.message, 'err');
        showToast('Lỗi tạo tài khoản: ' + e.message, 'err');
      } finally {
        if (btn && btn.isConnected) setBusy(btn, false);
      }
    });
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-smartpss-users')) return;
    if (isGracefulMaintVendor(c) && isAuthorityDeniedErr(e)) {
      renderMaintAuthorityNotice(el, 'Tài khoản & Phiên đăng nhập', 'users-authority-notice');
    } else {
      el.innerHTML = '';
    }
  }
}

/* ==========================================================================
 * Dahua SmartPSS Card 6: Safe Config Backup & Restore Except Network
 * ========================================================================== */

function renderSmartpssConfigBackup(c) {
  const el = $('maint-smartpss-backup');
  if (!el || !isActiveCam(c)) return;

  const portLabel = isTVTCam(c)
    ? 'TVT/HTTP/RTSP'
    : (isXiongmaiCam(c)
      ? 'Sofia/HTTP/RTSP'
      : (isTiandyCam(c)
        ? 'Tiandy HTTP 80/8081 & RTSP'
        : (isRaysharpCam(c)
          ? 'Raysharp HTTP/RTSP'
          : (isUniviewCam(c)
            ? 'Uniview LAPI HTTP/RTSP'
            : (isTPLinkCam(c) ? 'TP-Link HTTPS/RTSP/ONVIF' : 'DVRIP/HTTP/RTSP')))));

  el.innerHTML = `<section class="pf-group" data-testid="smartpss-config-backup">
    <header class="pf-group-head">
      <h4 class="pf-group-title">Sao lưu &amp; Khôi phục An toàn (Config Backup / Restore)</h4>
      <span class="pf-group-badge">Safe Ops</span>
    </header>
    <div class="pf-group-body">
      <div class="pf-row pf-row-wide">
        <div class="row" style="gap:8px;flex-wrap:wrap;align-items:center">
          <button type="button" class="btn btn-secondary btn-sm" id="cfg-backup-btn" data-testid="cfg-backup-btn">📦 Sao lưu cấu hình (Backup)</button>
          <button type="button" class="btn btn-danger btn-sm" id="cfg-restore-safe-btn" data-testid="cfg-restore-safe-btn">♻️ Khôi phục mặc định (Giữ nguyên IP/Mạng)</button>
        </div>
        <p class="muted" style="margin-top:6px;font-size:0.78rem">
          Khôi phục an toàn sẽ <b>giữ nguyên địa chỉ IP, Wi-Fi, cổng dịch vụ (${escapeHtml(portLabel)}) và tài khoản quản trị</b> để tránh mất kết nối từ xa.
        </p>
      </div>
      <div id="cfg-backup-result" class="pf-row pf-row-wide" data-testid="cfg-backup-result" hidden></div>
      <div class="pf-row pf-row-wide"><span class="msg" id="cfg-ops-msg" style="margin:0"></span></div>
    </div>
  </section>`;

  $('cfg-backup-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const resBox = $('cfg-backup-result');
    setBusy(btn, true, 'Đang sao lưu...');
    setInlineMsg('cfg-ops-msg', '');
    try {
      const b = await api.post('api/config/backup', {
        id: c.id,
        timeoutSeconds: store.timeoutSec(),
      });
      if (!isActiveCam(c)) return;
      const sections = Array.isArray(b?.sections) ? b.sections : [];
      const sizeBytes = Number(b?.sizeBytes || 0);
      const sha256 = String(b?.sha256 || '');
      const fmt = String(b?.format || 'pack');
      if (resBox) {
        resBox.hidden = false;
        resBox.innerHTML = `<div class="smartpss-inline-form">
          <div class="smartpss-backup-meta">
            <span><b>Định dạng:</b> <code>${escapeHtml(fmt)}</code></span>
            <span><b>Kích thước:</b> <span class="mono" data-testid="cfg-backup-size">${escapeHtml(formatBytes(sizeBytes))} (${sizeBytes.toLocaleString('vi-VN')} bytes)</span></span>
          </div>
          ${sha256 ? `<div class="smartpss-backup-sha">
            <b>SHA-256:</b>
            <code class="mono" data-testid="cfg-backup-sha">${escapeHtml(sha256)}</code>
            <button type="button" class="btn btn-xs btn-ghost" id="cfg-copy-sha">Sao chép</button>
          </div>` : ''}
          ${sections.length ? `<div style="margin-top:6px">
            <span class="cap-group-label">Các bảng cấu hình đã kiểm tra (${sections.length})</span>
            <div class="cap-chip-list" style="margin-top:4px">${sections.map(s => `<span class="cap-chip">${escapeHtml(s)}</span>`).join('')}</div>
          </div>` : ''}
          <p class="muted" style="margin-top:6px;font-size:0.74rem">Chỉ hiển thị siêu dữ liệu kiểm toàn vẹn (SHA-256 &amp; danh sách mục) — không xuất mật khẩu thiết bị ra trình duyệt.</p>
        </div>`;
        $('cfg-copy-sha')?.addEventListener('click', async () => {
          await copyText(sha256);
          showToast('Đã sao chép mã SHA-256.', 'ok');
        });
      }
      setInlineMsg('cfg-ops-msg', 'Đã xuất siêu dữ liệu sao lưu cấu hình thành công.', 'ok');
      showToast('Đã sao lưu siêu dữ liệu cấu hình.', 'ok');
    } catch (e) {
      if (!isActiveCam(c)) return;
      const msg = isAuthorityDeniedErr(e)
        ? 'Tài khoản hiện tại không đủ quyền XML quản trị để sao lưu cấu hình.'
        : 'Lỗi sao lưu cấu hình: ' + e.message;
      setInlineMsg('cfg-ops-msg', msg, isAuthorityDeniedErr(e) ? 'warn' : 'err');
      showToast(msg, 'err');
    } finally {
      if (btn && btn.isConnected) setBusy(btn, false);
    }
  });

  $('cfg-restore-safe-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const ok = await showConfirm(
      'Khôi phục mặc định an toàn (Giữ nguyên IP/Mạng)',
      `Xác nhận khôi phục cài đặt mặc định cho "${c.name || c.host}"?\n\n✓ ĐƯỢC GIỮ NGUYÊN: Địa chỉ IP, Wi-Fi, cổng ${portLabel} và tài khoản đăng nhập.\n⚠️ Cài đặt hình ảnh, OSD, lịch ghi hình, chuyển động sẽ đặt về mặc định.\n\nHệ thống sẽ gửi mã xác nhận RESTORE_EXCEPT_NETWORK sau khi bạn bấm đồng ý.`,
      { danger: true, okLabel: 'Xác nhận khôi phục an toàn' },
    );
    if (!ok) return;

    setBusy(btn, true, 'Đang khôi phục...');
    setInlineMsg('cfg-ops-msg', '');
    try {
      const res = await api.post('api/config/restore-safe', {
        id: c.id,
        confirm: 'RESTORE_EXCEPT_NETWORK',
        timeoutSeconds: store.timeoutSec(),
      });
      if (!isActiveCam(c)) return;
      const kept = Array.isArray(res?.preservedTables) ? res.preservedTables : [];
      const keptText = kept.length ? ` Đã giữ nguyên: ${kept.join(', ')}.` : ' IP/mạng được giữ nguyên.';
      setInlineMsg('cfg-ops-msg', `Đã gửi lệnh khôi phục an toàn thành công.${keptText}`, 'ok');
      showToast('Đã khôi phục cấu hình an toàn (giữ nguyên IP/mạng).', 'ok');
    } catch (e) {
      if (!isActiveCam(c)) return;
      const msg = isAuthorityDeniedErr(e)
        ? 'Tài khoản hiện tại không đủ quyền XML quản trị để khôi phục cấu hình.'
        : 'Lỗi khôi phục an toàn: ' + e.message;
      setInlineMsg('cfg-ops-msg', msg, isAuthorityDeniedErr(e) ? 'warn' : 'err');
      showToast(msg, 'err');
    } finally {
      if (btn && btn.isConnected) setBusy(btn, false);
    }
  });
}

/* ==========================================================================
 * Existing Auto-Reboot, Device Time (+ optional ZONEANDDST), NVR & Playback
 * ========================================================================== */

async function saveAutoReboot(c) {
  const enable = $('ar-enable').checked;
  const hour = parseInt($('ar-hour').value, 10) || 0;
  const minute = parseInt($('ar-min').value, 10) || 0;
  try {
    await api.post('api/autoreboot', {
      id: c.id, enable, day: 0, hour, minute, timeoutSeconds: store.timeoutSec(),
    });
    showToast(
      enable ? `Đã bật tự khởi động lại ${String(hour).padStart(2, '0')}:${String(minute).padStart(2, '0')} hằng ngày.` : 'Đã tắt tự khởi động lại.',
      'ok',
    );
  } catch (e) {
    showToast('Lỗi lưu lịch: ' + e.message, 'err');
  }
}

async function saveDeviceTime(c) {
  const value = $('dt-value').value;
  const body = {
    id: c.id,
    currentTime: value ? value.replace('T', ' ') : '',
    ntpEnable: $('dt-ntp-enable').checked,
    ntpAddress: $('dt-ntp-address').value.trim(),
    ntpPort: parseInt($('dt-ntp-port').value, 10) || 123,
    updatePeriod: parseInt($('dt-ntp-period').value, 10) || 60,
    timeZone: parseInt($('dt-timezone').value, 10) || 0,
    timeZoneDesc: $('dt-timezone-desc').value.trim(),
    timeoutSeconds: store.timeoutSec(),
  };
  const tzIdxEl = $('dt-timezone-index');
  if (tzIdxEl) {
    const idx = parseInt(tzIdxEl.value, 10);
    if (Number.isFinite(idx)) body.timezoneIndex = idx;
  }
  const dstEl = $('dt-dst-enable');
  if (dstEl) {
    body.dstEnabled = !!dstEl.checked;
  }
  const dstBiasEl = $('dt-dst-bias');
  if (dstBiasEl) {
    const bias = parseInt(dstBiasEl.value, 10);
    if (Number.isFinite(bias)) body.dstBiasMin = bias;
  }
  try {
    const saved = await api.post('api/device-time', body);
    showToast(`Đã lưu. Giờ thiết bị: ${(saved && saved.currentTime) || body.currentTime}`, 'ok');
    await renderDeviceTime(c);
  } catch (e) {
    showToast('Lỗi lưu ngày giờ/NTP: ' + e.message, 'err');
  }
}

async function renderDeviceTime(c) {
  const el = $('maint-device-time');
  if (!el || !isActiveCam(c)) return;
  try {
    const t = await api.get('api/device-time', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(c) || !$('maint-device-time')) return;
    const deviceMs = new Date((t.currentTime || '').replace(' ', 'T')).getTime();
    const driftSeconds = Number.isFinite(deviceMs) ? Math.round((deviceMs - Date.now()) / 1000) : null;
    const driftAbs = driftSeconds == null ? null : Math.abs(driftSeconds);
    const driftText = driftAbs == null ? 'Không tính được độ lệch giờ.'
      : driftAbs <= 300 ? `ĐÚNG GIỜ · lệch ${driftAbs} giây`
        : `SAI GIỜ · ${driftSeconds > 0 ? 'nhanh' : 'chậm'} ${Math.floor(driftAbs / 3600)} giờ ${Math.floor((driftAbs % 3600) / 60)} phút`;
    const driftClass = driftAbs != null && driftAbs <= 300 ? 'ok' : 'err';
    const isHik = isHikCam(c);
    const isSeetong = isSeetongCam(c);
    const isTVT = isTVTCam(c);
    const isXiongmai = isXiongmaiCam(c);
    const isWave1 = isWave1Cam(c);
    const tzLabel = (isHik || isSeetong || isTVT || isXiongmai || isWave1) ? 'Múi giờ (UTC±giờ)' : 'Mã timezone Dahua';
    const tzHint = isSeetong
      ? 'Việt Nam: múi giờ +7 (UTC+07:00, mã Seetong 1140 = 720 + 420 phút), tắt DST. Sai ngày giờ sẽ làm mốc thời gian OSD và sự kiện bị lệch.'
      : (isTVT
        ? 'Hỗ trợ POSIX TZ & DST (ví dụ Việt Nam UTC+07:00 tắt DST, hoặc Úc AEDT UTC+10/+11 bật DST).'
        : (isXiongmai
          ? 'Việt Nam: múi giờ +7 (UTC+07:00, Sofia timeMin = -420), tắt DST. Sai ngày giờ sẽ làm lệch lịch ghi và tìm kiếm video.'
          : (isTiandyCam(c)
            ? 'Việt Nam: múi giờ +7 (UTC+07:00, định dạng Tiandy CST+7:00:00), tắt DST.'
            : (isONVIFCam(c)
              ? 'Việt Nam: múi giờ +7 (UTC+07:00), tắt DST. Đồng bộ giờ chính xác giúp tránh lỗi xác thực WS-UsernameToken ONVIF.'
              : (isWave1
                ? 'Việt Nam: múi giờ +7 (UTC+07:00), tắt DST. Sai ngày giờ sẽ làm lệch mốc OSD và lịch tìm kiếm video.'
                : (isHik
                  ? 'Việt Nam: múi giờ 7 (UTC+07:00), tắt DST. Sai ngày giờ sẽ làm video xuất hiện nhầm ngày trên timeline.'
                  : 'Việt Nam trên firmware này: mã 12, tên Bangkok (UTC+7), tắt DST. Sai ngày giờ sẽ làm video xuất hiện nhầm ngày trên timeline.'))))));

    const hasTzIndex = t.timezoneIndex !== undefined && t.timezoneIndex !== null;
    const hasDst = t.dstEnabled !== undefined && t.dstEnabled !== null;
    const hasDstBias = t.dstBiasMin !== undefined && t.dstBiasMin !== null;
    const tzIndexField = hasTzIndex
      ? `<div class="field"><label for="dt-timezone-index">Chỉ số múi giờ (Zone Index)</label><input id="dt-timezone-index" type="number" value="${Number(t.timezoneIndex)}" title="vd: 26 = UTC+07:00 Hà Nội/Bangkok"></div>`
      : '';
    const dstBiasField = hasDstBias
      ? `<div class="field"><label for="dt-dst-bias">Độ lệch DST (phút)</label><select id="dt-dst-bias" ${hasDst && !t.dstEnabled ? 'disabled' : ''}>${buildIntOptions(DST_BIAS_OPTIONS, t.dstBiasMin)}</select></div>`
      : '';
    const dstCheckbox = hasDst
      ? `<div class="checkbox-row"><input id="dt-dst-enable" type="checkbox" ${t.dstEnabled ? 'checked' : ''}><label for="dt-dst-enable">Bật giờ mùa hè (DST — Việt Nam nên tắt)</label></div>`
      : '';

    el.innerHTML = `
      <div class="msg ${driftClass}"><b>Tự kiểm tra: ${escapeHtml(driftText)}</b>${driftClass === 'err' ? '<br>Video có thể xuất hiện sai ngày hoặc mất khỏi khoảng thời gian đang xem.' : ''}</div>
      <p>Giờ hiện tại trên thiết bị: <b>${escapeHtml(t.currentTime || '?')}</b></p>
      <div class="form-grid">
        <div class="field"><label for="dt-value">Ngày giờ thiết bị</label><input id="dt-value" type="datetime-local" step="1" value="${escapeHtml((t.currentTime || '').replace(' ', 'T'))}"></div>
        <div class="field"><label for="dt-timezone">${tzLabel}</label><input id="dt-timezone" type="number" value="${Number(t.timeZone || 0)}"></div>
        <div class="field"><label for="dt-timezone-desc">Tên timezone</label><input id="dt-timezone-desc" value="${escapeHtml(t.timeZoneDesc || '')}" placeholder="Bangkok"></div>
        ${tzIndexField}
        ${dstBiasField}
        <div class="field"><label for="dt-ntp-address">Máy chủ NTP</label><input id="dt-ntp-address" value="${escapeHtml(t.ntpAddress || 'time.google.com')}"></div>
        <div class="field"><label for="dt-ntp-port">Cổng NTP</label><input id="dt-ntp-port" type="number" min="1" max="65535" value="${Number(t.ntpPort || 123)}"></div>
        <div class="field"><label for="dt-ntp-period">Chu kỳ đồng bộ (phút)</label><input id="dt-ntp-period" type="number" min="1" value="${Number(t.updatePeriod || 60)}"></div>
      </div>
      <div class="checkbox-row"><input id="dt-ntp-enable" type="checkbox" ${t.ntpEnable ? 'checked' : ''}><label for="dt-ntp-enable">Bật tự động đồng bộ NTP</label></div>
      ${dstCheckbox}
      <p class="muted">${tzHint}</p>
      <div class="row">
        <button class="btn btn-secondary" type="button" id="dt-browser-btn">Lấy giờ máy đang mở web</button>
        <button class="btn btn-primary" type="button" id="dt-save-btn">Lưu &amp; kiểm tra lại</button>
        <button class="btn" type="button" id="dt-refresh-btn">Đọc lại</button>
      </div>`;
    $('dt-dst-enable')?.addEventListener('change', ev => {
      const biasEl = $('dt-dst-bias');
      if (biasEl) biasEl.disabled = !ev.currentTarget.checked;
    });
    $('dt-browser-btn')?.addEventListener('click', () => { $('dt-value').value = localDateTime(new Date()); });
    $('dt-refresh-btn')?.addEventListener('click', () => renderDeviceTime(c));
    $('dt-save-btn')?.addEventListener('click', () => saveDeviceTime(c));
    clearTimeTimer();
    deviceTimeRefreshTimer = setTimeout(() => renderDeviceTime(c), 60000);
  } catch (e) {
    if (!isActiveCam(c)) return;
    if (isGracefulMaintVendor(c) && isDegradedErr(e)) {
      el.innerHTML = degradedBannerHtml('Ngày giờ & NTP', isAuthorityDeniedErr(e) ? 'authority' : 'unsupported', 'time-degraded-notice');
      return;
    }
    el.innerHTML = `<p class="msg err">Lỗi đọc ngày giờ/NTP: ${escapeHtml(e.message)}</p>`;
    clearTimeTimer();
    deviceTimeRefreshTimer = setTimeout(() => renderDeviceTime(c), 60000);
  }
}

async function renderRecordHealth(c) {
  const el = $('maint-record-health');
  if (!el) return;
  try {
    const h = await api.get('api/nvr/health', { id: c.id });
    if (!isActiveCam(c) || !$('maint-record-health')) return;
    const reasons = (h.reasons || []).map(x => escapeHtml(x.message || x.code)).join('<br>');
    const rows = (h.channels || []).map(ch => `<tr>
      <td>K${Number(ch.channel) + 1} · ${escapeHtml(ch.name || '')}</td>
      <td>${ch.recordEnabled && ch.timing24x7 ? 'Bật 24/7' : '<b class="danger-text">Tắt / sai lịch</b>'}</td>
      <td>${ch.latestEnd && !String(ch.latestEnd).startsWith('0001-') ? escapeHtml(new Date(ch.latestEnd).toLocaleString('vi-VN')) : 'Chưa có'}</td>
      <td>${h.uptimeMinutes ? `uptime ${Number(h.uptimeMinutes)} phút · recorded ${Number(ch.recordedMinutes || 0)} phút · coverage ${Number(ch.coveragePercent || 0).toFixed(1)}%` : `Uptime không được firmware hỗ trợ · recorded 24h: ${Number(ch.recordedMinutes || 0)} phút`}</td>
      <td><a data-testid="nvr-camera-link" href="#review/${encodeURIComponent(c.id)}/${Number(ch.channel)}">Xem lại</a></td>
    </tr>`).join('');
    el.innerHTML = `<div data-testid="nvr-health-panel">
      <div class="msg ${h.status === 'healthy' ? 'ok' : 'err'}"><b>${h.status === 'healthy' ? 'Ghi hình tốt' : nvrStatusLabel(h.status)}</b>${reasons ? '<br>' + reasons : ''}</div>
      <div class="nvr-health-summary">HDD: <b>${h.storageHealthy ? 'Healthy' : 'Lỗi'}</b> · ${formatDiskCapacity(h.storageTotalBytes || 0)} · đang tăng dữ liệu: <b>${h.storageGrowing ? 'Có' : 'Chưa thấy'}</b><br>INUT: ${escapeHtml(h.hostTime || '?')} (${h.hostTimeTrusted ? 'NTP tốt' : 'chưa tin cậy'}) · NVR: ${escapeHtml(h.nvrTime || '?')} · lệch ${Math.abs(Number(h.clockDriftSeconds || 0))} giây</div>
      <div class="row"><button class="btn btn-primary" type="button" data-testid="nvr-check-now" id="nvr-check-now">Kiểm tra ngay</button><span class="muted">Lần cuối: ${escapeHtml(h.lastCheck || '?')} · lần tới: ${escapeHtml(h.nextCheck || 'watchdog tắt')}</span></div>
      <div class="table-wrap"><table class="reflow"><thead><tr><th>Kênh</th><th>Ghi</th><th>Clip mới nhất</th><th>Từ lúc bật đầu ghi</th><th></th></tr></thead><tbody>${rows || '<tr><td colspan="5">Không có kênh.</td></tr>'}</tbody></table></div>
    </div>`;
    $('nvr-check-now')?.addEventListener('click', async ev => {
      await checkNvrHealth(c.id, ev.currentTarget);
      await renderRecordHealth(c);
    });
  } catch (e) {
    if (!isActiveCam(c)) return;
    el.innerHTML = `<div class="msg err">Không kiểm tra được sức khỏe NVR: ${escapeHtml(e.message)}.</div>`;
  }
}

function renderPlayback(c) {
  const el = $('maint-playback');
  if (!el) return;
  el.innerHTML = `
    <p class="muted">Xem lại &amp; tải video (timeline, cắt đoạn, tải nhanh) đã chuyển sang trang riêng.</p>
    <button class="btn btn-primary" type="button" id="pb-open-review">Mở trang Xem lại →</button>`;
  $('pb-open-review')?.addEventListener('click', () => {
    if (c && c.id) window._rvPreselect = c.id;
    location.hash = '#review';
  });
}

export function close() {
  clearTimeTimer();
}

export function reset() {
  clearTimeTimer();
  if ($('net-maint')) $('net-maint').innerHTML = '';
}

export async function load(cam) {
  const el = $('net-maint');
  if (!cam || !el) return;
  clearTimeTimer();
  const isHik = isHikCam(cam);
  const isDahua = isDahuaCam(cam);
  const isSeetong = isSeetongCam(cam);
  const isTVT = isTVTCam(cam);
  const isXiongmai = isXiongmaiCam(cam);
  const isONVIF = isONVIFCam(cam);
  const isWave1 = isWave1Cam(cam);
  const isSmartpss = isDahua || isTVT || isXiongmai || isWave1;
  const supportsSuite = isHik || isSmartpss;
  const supportsCapabilities = isHik || isSmartpss || isSeetong;
  const supportsMaint = VENDOR_IDS.includes((cam.vendor || '').toLowerCase());
  const supportsAutoReboot = ['dahua', 'raysharp', 'xiongmai', 'tvt', 'seetong', 'tiandy', 'uniview', 'tplink'].includes((cam.vendor || '').toLowerCase());
  const supportsBackupCard = isSmartpss && !isONVIF;

  let html = '<div class="row"><button class="btn btn-danger" type="button" id="maint-reboot-btn">Khởi động lại camera</button></div>';
  if (supportsMaint) {
    html += `<div class="card-title section-gap">${cam.isNvr ? 'Ổ cứng đầu ghi (NVR)' : 'Thẻ nhớ / Lưu trữ'}</div><div id="maint-storage"><p class="muted">Đang đọc bộ nhớ...</p></div>`;
    if (isSmartpss) {
      html += '<div id="maint-smartpss-smart" class="section-gap"></div>';
      html += '<div id="maint-smartpss-telemetry" class="section-gap"></div>';
    }
    if (supportsSuite) {
      html += `<div id="maint-record-schedule" class="section-gap">${isHik ? '<p class="muted">Đang đọc lịch ghi hình &amp; trạng thái trực tiếp...</p>' : ''}</div>`;
    }
    if (isSmartpss) {
      html += '<div id="maint-smartpss-nvr-channels" class="section-gap"></div>';
    }
    if (cam.isNvr && cam.vendor === 'dahua') {
      html += '<div class="card-title section-gap">Tình trạng ghi hình</div><div id="maint-record-health"><p class="muted">Đang kiểm tra bản ghi gần nhất...</p></div>';
    }
    html += '<div class="card-title section-gap">Ngày giờ &amp; NTP</div><div id="maint-device-time"><p class="muted">Đang đọc đồng hồ thiết bị...</p></div>';
    if (supportsAutoReboot) {
      html += '<div class="card-title section-gap" id="maint-autoreboot-head">Tự khởi động lại</div><div id="maint-autoreboot"><p class="muted">Đang đọc lịch...</p></div>';
    }
    if (supportsSuite) {
      html += `<div id="maint-security" class="section-gap">${isHik ? '<p class="muted">Đang đọc cấu hình bảo mật...</p>' : ''}</div>`;
    }
    if (supportsCapabilities) {
      html += `<div id="maint-capabilities" class="section-gap">${isHik ? '<p class="muted">Đang đọc khả năng thiết bị...</p>' : ''}</div>`;
    }
    if (isSmartpss) {
      html += '<div id="maint-smartpss-logs" class="section-gap"></div>';
      html += '<div id="maint-smartpss-users" class="section-gap"></div>';
      html += '<div id="maint-smartpss-backup" class="section-gap"></div>';
    }
    html += '<div class="card-title section-gap">Xem lại video</div><div id="maint-playback"></div>';
  }
  el.innerHTML = html;
  $('maint-reboot-btn')?.addEventListener('click', () => rebootDevice(cam));
  if (!supportsMaint) return;

  const params = { id: cam.id, timeoutSeconds: store.timeoutSec() };
  const suiteTasks = [];
  if (supportsSuite) {
    suiteTasks.push(renderRecordSchedule(cam), renderSecurity(cam));
  }
  if (supportsCapabilities) {
    suiteTasks.push(renderCapabilities(cam));
  }
  if (isSmartpss) {
    if (supportsBackupCard) renderSmartpssConfigBackup(cam);
    suiteTasks.push(
      renderSmartpssSmart(cam),
      renderSmartpssTelemetry(cam),
      renderSmartpssNvrChannels(cam),
      renderSmartpssLogs(cam),
      renderSmartpssUsersSessions(cam),
    );
  }

  await renderStorage(cam);
  if (!isActiveCam(cam)) return;

  if (cam.isNvr && cam.vendor === 'dahua') await renderRecordHealth(cam);
  await renderDeviceTime(cam);
  if (!isActiveCam(cam)) return;

  if (supportsAutoReboot) {
    try {
      const ar = await api.get('api/autoreboot', params);
      if (!isActiveCam(cam) || !$('maint-autoreboot')) return;
      if (ar && ar.supported === false) {
        if ($('maint-autoreboot-head')) $('maint-autoreboot-head').hidden = true;
        $('maint-autoreboot').innerHTML = '';
      } else {
        const h = ar.hour == null ? 4 : ar.hour;
        const m = ar.minute == null ? 0 : ar.minute;
        $('maint-autoreboot').innerHTML = `
          <div class="checkbox-row"><input type="checkbox" id="ar-enable" ${ar.enable ? 'checked' : ''}><label for="ar-enable">Bật tự khởi động lại hằng ngày</label></div>
          <div class="row">
            <div class="field field-sm"><label for="ar-hour">Giờ (0–23)</label><input id="ar-hour" type="number" min="0" max="23" value="${h}"></div>
            <div class="field field-sm"><label for="ar-min">Phút (0–59)</label><input id="ar-min" type="number" min="0" max="59" value="${m}"></div>
          </div>
          <button class="btn btn-secondary" type="button" id="ar-save-btn">Lưu lịch tự khởi động lại</button>`;
        $('ar-save-btn')?.addEventListener('click', () => saveAutoReboot(cam));
      }
    } catch (e) {
      if (!isActiveCam(cam)) return;
      if ((isTVT || isXiongmai || isWave1) && isAuthorityDeniedErr(e)) {
        renderMaintAuthorityNotice($('maint-autoreboot'), 'Tự khởi động lại (Auto-Reboot)', 'autoreboot-authority-notice');
      } else if (isSeetong || isTVT || isXiongmai || isWave1) {
        if ($('maint-autoreboot-head')) $('maint-autoreboot-head').hidden = true;
        if ($('maint-autoreboot')) $('maint-autoreboot').innerHTML = '';
      } else if ($('maint-autoreboot')) {
        $('maint-autoreboot').innerHTML = `<p class="msg err">Lỗi đọc lịch: ${escapeHtml(e.message)}</p>`;
      }
    }
  }
  renderPlayback(cam);
  if (suiteTasks.length) {
    await Promise.allSettled(suiteTasks);
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
}
