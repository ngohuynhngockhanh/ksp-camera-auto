/**
 * Camera Detail — Bảo trì tab (#ce-panel-maint):
 * Reboot (also exported for Camera List quick actions), Storage health/format
 * (+ Hikvision/EZVIZ R/W vs R/O property toggle), Recording Schedule & Live
 * WorkState, NVR recording health & check-now, Device Time / NTP / ZONEANDDST,
 * Auto-Reboot schedule, Hikvision/EZVIZ Security & Capabilities, and Review link.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy, showConfirm } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { checkNvrHealth, nvrStatusLabel } from '../nvr.js';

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

let ctx = null;
let deviceTimeRefreshTimer = null;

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
  if (!n || n < 0) return '0';
  const gb = n / (1024 * 1024 * 1024);
  if (gb >= 1) return gb.toFixed(1) + ' GB';
  return (n / (1024 * 1024)).toFixed(0) + ' MB';
}

function formatDiskCapacity(n) {
  if (!n || n < 0) return '0 GB';
  return `${(n / 1e9).toFixed(1)} GB (${(n / (1024 * 1024 * 1024)).toFixed(1)} GiB)`;
}

function formatMB(mb) {
  const n = Number(mb || 0);
  if (!Number.isFinite(n) || n <= 0) return '0 MB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' GB';
  return Math.round(n) + ' MB';
}

function localDateTime(d) {
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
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

async function setStorageProperty(c, hdNo, attr, btn) {
  if (!c) return;
  if (attr === 2) {
    const ok = await showConfirm(
      'Đặt chế độ Chỉ đọc (R/O)',
      'Chuyển thẻ nhớ sang chế độ Chỉ đọc (R/O)? Camera sẽ tạm ngừng ghi video mới lên thẻ cho đến khi bật lại Đọc/Ghi (R/W).',
      { danger: true, okLabel: 'Đặt Chỉ đọc (R/O)' },
    );
    if (!ok) return;
  }
  const bar = btn?.closest('.sd-attr-bar');
  const barBtns = bar ? Array.from(bar.querySelectorAll('button')) : [];
  barBtns.forEach(b => { b.disabled = true; });
  try {
    await api.post('api/storage/property', {
      id: c.id,
      hdNo,
      attr,
      timeoutSeconds: store.timeoutSec(),
    });
    showToast(attr === 0 ? 'Đã đặt chế độ Đọc/Ghi (R/W).' : 'Đã đặt chế độ Chỉ đọc (R/O).', 'ok');
    await renderStorage(c);
  } catch (e) {
    showToast('Lỗi đổi thuộc tính thẻ nhớ: ' + e.message, 'err');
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
    const devs = (s && s.devices) || [];
    if (!devs.length) {
      box.innerHTML = '<p class="muted">Không phát hiện thẻ nhớ (chưa gắn thẻ).</p>';
      return;
    }
    const isHik = c.vendor === 'hikvision';
    box.innerHTML = devs.map((d, idx) => {
      const details = d.details || [];
      const total = details.reduce((sum, x) => sum + Number(x.totalBytes || 0), 0);
      const used = details.reduce((sum, x) => sum + Number(x.usedBytes || 0), 0);
      const err = details.some(x => x.isError || x.isNeedFormat) || String(d.state || '').toLowerCase() !== 'success';
      const writable = details.length > 0 && details.every(x => x.type === 'ReadWrite');
      const readonly = details.length > 0 && details.every(x => x.type === 'ReadOnly');
      let health;
      if (!err && writable) {
        health = '<span style="color:var(--success)">HEALTHY · đọc/ghi tốt</span>';
      } else if (isHik && !err && readonly) {
        health = '<span style="color:var(--warning)">CHỈ ĐỌC (R/O) · tạm ngưng ghi mới</span>';
      } else {
        health = '<span style="color:var(--danger)">CẦN KIỂM TRA / FORMAT</span>';
      }
      const hdNo = parseHdNo(d.name, idx);
      const propToggle = isHik
        ? `<div class="sd-attr-bar" role="group" aria-label="Thuộc tính lưu trữ ${escapeHtml(d.name)}">
            <button class="sd-attr-btn ${writable ? 'is-active' : ''}" type="button" data-sd-hdno="${hdNo}" data-sd-attr="0" aria-pressed="${writable ? 'true' : 'false'}" title="Cho phép ghi và đọc">Đọc/Ghi (R/W)</button>
            <button class="sd-attr-btn ${readonly ? 'is-active' : ''}" type="button" data-sd-hdno="${hdNo}" data-sd-attr="2" aria-pressed="${readonly ? 'true' : 'false'}" title="Bảo vệ dữ liệu, không ghi đè">Chỉ đọc (R/O)</button>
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
      )));
  } catch (e) {
    if (!isActiveCam(c)) return;
    if ($('maint-storage')) $('maint-storage').innerHTML = `<p class="msg err">Lỗi đọc bộ nhớ: ${escapeHtml(e.message)}</p>`;
  }
}

/* ==========================================================================
 * Hikvision / EZVIZ: Recording Schedule & Live WorkState (/api/record-schedule)
 * ========================================================================== */

function renderRecordScheduleBody(c, data) {
  const el = $('maint-record-schedule');
  if (!el || !isActiveCam(c)) return;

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
    if (ws.bitrateKbps != null) {
      pills.push(`<span class="rec-metric-pill">Bitrate: ${escapeHtml(String(ws.bitrateKbps))} kbps</span>`);
    }
    if (ws.clientLinks != null) {
      pills.push(`<span class="rec-metric-pill">Kết nối: ${escapeHtml(String(ws.clientLinks))}</span>`);
    }
    if (Number(ws.diskVolumeMB) > 0) {
      const diskLabel = DISK_STATUS_LABELS[ws.diskStatus] || `Trạng thái ${ws.diskStatus}`;
      pills.push(`<span class="rec-metric-pill">SD trống: ${escapeHtml(formatMB(ws.diskFreeMB))} / ${escapeHtml(formatMB(ws.diskVolumeMB))} (${escapeHtml(diskLabel)})</span>`);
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
          <span class="pf-presets-title">Tỷ lệ phân bổ thẻ nhớ (Quota)</span>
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
      <h4 class="pf-group-title">Lịch ghi hình Thẻ nhớ &amp; Trạng thái ghi trực tiếp</h4>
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
            <strong>Tắt ghi thẻ</strong>
            <small>Ngừng ghi hình theo lịch</small>
          </button>
        </div>
        ${selectedMode === 'custom' ? '<p class="muted" style="margin-top:6px">Camera đang dùng lịch tùy chỉnh theo khung giờ. Bấm 1 trong 3 chế độ trên nếu muốn ghi đè nhanh.</p>' : ''}
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="rec-recycle">
          <input type="checkbox" id="rec-recycle" ${data.recycleRecord ? 'checked' : ''}>
          <span class="pf-toggle-label">Ghi đè tự động khi đầy thẻ</span>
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
      <button class="btn btn-primary btn-sm" type="button" id="maint-rec-save">Lưu lịch ghi hình</button>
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
      showToast('Đã lưu lịch ghi hình thẻ nhớ.', 'ok');
      if (res && res.schedule) {
        renderRecordScheduleBody(c, res.schedule);
        setInlineMsg('maint-rec-msg', 'Đã lưu và xác nhận từ camera.', 'ok');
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
    el.innerHTML = `<p class="muted">Lịch ghi hình thẻ nhớ (cổng 8000) không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
  }
}

/* ==========================================================================
 * Hikvision / EZVIZ: Security & Device Name (/api/security)
 * ========================================================================== */

function renderSecurityBody(c, sec) {
  const el = $('maint-security');
  if (!el || !isActiveCam(c)) return;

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
    el.innerHTML = `<p class="muted">Cấu hình bảo mật SDK không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
  }
}

/* ==========================================================================
 * Hikvision / EZVIZ: Device Capabilities Summary (/api/capabilities)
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
        ${chipRow('Codec Video', videoCodecs, 'cap-chip-accent')}
        ${chipRow('Codec Âm thanh', audioCodecs)}
        ${chipRow('Codec Đàm thoại 2 chiều', talkCodecs)}
        ${chipRow('Độ phân giải hỗ trợ', resolutions)}
        ${chipRow('Sự kiện hỗ trợ', eventTypes)}
      </div>
    </details>`;
  } catch (e) {
    if (!isActiveCam(c) || !$('maint-capabilities')) return;
    el.innerHTML = `<p class="muted">Không đọc được bảng khả năng thiết bị (Capabilities): ${escapeHtml(e.message)}.</p>`;
  }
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
    const isHik = c.vendor === 'hikvision';
    const tzLabel = isHik ? 'Múi giờ (UTC±giờ)' : 'Mã timezone Dahua';
    const tzHint = isHik
      ? 'Việt Nam: múi giờ 7 (UTC+07:00), tắt DST. Sai ngày giờ sẽ làm video xuất hiện nhầm ngày trên timeline.'
      : 'Việt Nam trên firmware này: mã 12, tên Bangkok (UTC+7). Sai ngày giờ sẽ làm video xuất hiện nhầm ngày trên timeline.';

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
  const isHik = cam.vendor === 'hikvision';
  const supportsMaint = ['dahua', 'raysharp', 'xiongmai', 'hikvision'].includes(cam.vendor);
  const supportsAutoReboot = ['dahua', 'raysharp', 'xiongmai'].includes(cam.vendor);

  let html = '<div class="row"><button class="btn btn-danger" type="button" id="maint-reboot-btn">Khởi động lại camera</button></div>';
  if (supportsMaint) {
    html += `<div class="card-title section-gap">${cam.isNvr ? 'Ổ cứng đầu ghi (NVR)' : 'Thẻ nhớ / Lưu trữ'}</div><div id="maint-storage"><p class="muted">Đang đọc bộ nhớ...</p></div>`;
    if (isHik) {
      html += '<div id="maint-record-schedule" class="section-gap"><p class="muted">Đang đọc lịch ghi hình &amp; trạng thái trực tiếp...</p></div>';
    }
    if (cam.isNvr && cam.vendor === 'dahua') {
      html += '<div class="card-title section-gap">Tình trạng ghi hình</div><div id="maint-record-health"><p class="muted">Đang kiểm tra bản ghi gần nhất...</p></div>';
    }
    html += '<div class="card-title section-gap">Ngày giờ &amp; NTP</div><div id="maint-device-time"><p class="muted">Đang đọc đồng hồ thiết bị...</p></div>';
    if (supportsAutoReboot) {
      html += '<div class="card-title section-gap">Tự khởi động lại</div><div id="maint-autoreboot"><p class="muted">Đang đọc lịch...</p></div>';
    }
    if (isHik) {
      html += '<div id="maint-security" class="section-gap"><p class="muted">Đang đọc cấu hình bảo mật...</p></div>';
      html += '<div id="maint-capabilities" class="section-gap"><p class="muted">Đang đọc khả năng thiết bị...</p></div>';
    }
    html += '<div class="card-title section-gap">Xem lại video</div><div id="maint-playback"></div>';
  }
  el.innerHTML = html;
  $('maint-reboot-btn')?.addEventListener('click', () => rebootDevice(cam));
  if (!supportsMaint) return;

  const params = { id: cam.id, timeoutSeconds: store.timeoutSec() };
  const hikTasks = isHik
    ? [renderRecordSchedule(cam), renderSecurity(cam), renderCapabilities(cam)]
    : [];

  await renderStorage(cam);
  if (!isActiveCam(cam)) return;

  if (cam.isNvr) await renderRecordHealth(cam);
  await renderDeviceTime(cam);
  if (!isActiveCam(cam)) return;

  if (supportsAutoReboot) {
    try {
      const ar = await api.get('api/autoreboot', params);
      if (!isActiveCam(cam) || !$('maint-autoreboot')) return;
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
    } catch (e) {
      if (!isActiveCam(cam)) return;
      if ($('maint-autoreboot')) $('maint-autoreboot').innerHTML = `<p class="msg err">Lỗi đọc lịch: ${escapeHtml(e.message)}</p>`;
    }
  }
  renderPlayback(cam);
  if (hikTasks.length) {
    await Promise.allSettled(hikTasks);
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
}
