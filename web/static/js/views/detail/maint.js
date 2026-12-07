/**
 * Camera Detail — Bảo trì tab (#ce-panel-maint):
 * Reboot (also exported for Camera List quick actions), Storage health/format,
 * NVR recording health & check-now, Device Time / NTP (with timer cleanup on
 * close), Auto-Reboot schedule, and Review deep-link.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, showConfirm } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { checkNvrHealth, nvrStatusLabel } from '../nvr.js';

const $ = id => document.getElementById(id);
let ctx = null;
let deviceTimeRefreshTimer = null;

function clearTimeTimer() {
  clearTimeout(deviceTimeRefreshTimer);
  deviceTimeRefreshTimer = null;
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

function localDateTime(d) {
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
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
    setTimeout(() => { if (ctx && ctx.cam()?.id === c.id) load(c); }, 4000);
  } catch (e) {
    showToast('Lỗi format: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) {
      btn.disabled = false;
      btn.textContent = origText;
    }
  }
}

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
  if (!el || !ctx || ctx.cam()?.id !== c.id) return;
  try {
    const t = await api.get('api/device-time', { id: c.id, timeoutSeconds: store.timeoutSec() });
    if (!ctx || ctx.cam()?.id !== c.id || !$('maint-device-time')) return;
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
      ? 'Việt Nam: múi giờ 7 (UTC+07:00). Sai ngày giờ sẽ làm video xuất hiện nhầm ngày trên timeline.'
      : 'Việt Nam trên firmware này: mã 12, tên Bangkok (UTC+7). Sai ngày giờ sẽ làm video xuất hiện nhầm ngày trên timeline.';
    el.innerHTML = `
      <div class="msg ${driftClass}"><b>Tự kiểm tra: ${escapeHtml(driftText)}</b>${driftClass === 'err' ? '<br>Video có thể xuất hiện sai ngày hoặc mất khỏi khoảng thời gian đang xem.' : ''}</div>
      <p>Giờ hiện tại trên thiết bị: <b>${escapeHtml(t.currentTime || '?')}</b></p>
      <div class="form-grid">
        <div class="field"><label for="dt-value">Ngày giờ thiết bị</label><input id="dt-value" type="datetime-local" step="1" value="${escapeHtml((t.currentTime || '').replace(' ', 'T'))}"></div>
        <div class="field"><label for="dt-timezone">${tzLabel}</label><input id="dt-timezone" type="number" value="${Number(t.timeZone || 0)}"></div>
        <div class="field"><label for="dt-timezone-desc">Tên timezone</label><input id="dt-timezone-desc" value="${escapeHtml(t.timeZoneDesc || '')}" placeholder="Bangkok"></div>
        <div class="field"><label for="dt-ntp-address">Máy chủ NTP</label><input id="dt-ntp-address" value="${escapeHtml(t.ntpAddress || 'time.google.com')}"></div>
        <div class="field"><label for="dt-ntp-port">Cổng NTP</label><input id="dt-ntp-port" type="number" min="1" max="65535" value="${Number(t.ntpPort || 123)}"></div>
        <div class="field"><label for="dt-ntp-period">Chu kỳ đồng bộ (phút)</label><input id="dt-ntp-period" type="number" min="1" value="${Number(t.updatePeriod || 60)}"></div>
      </div>
      <div class="checkbox-row"><input id="dt-ntp-enable" type="checkbox" ${t.ntpEnable ? 'checked' : ''}><label for="dt-ntp-enable">Bật tự động đồng bộ NTP</label></div>
      <p class="muted">${tzHint}</p>
      <div class="row">
        <button class="btn btn-secondary" type="button" id="dt-browser-btn">Lấy giờ máy đang mở web</button>
        <button class="btn btn-primary" type="button" id="dt-save-btn">Lưu &amp; kiểm tra lại</button>
        <button class="btn" type="button" id="dt-refresh-btn">Đọc lại</button>
      </div>`;
    $('dt-browser-btn')?.addEventListener('click', () => { $('dt-value').value = localDateTime(new Date()); });
    $('dt-refresh-btn')?.addEventListener('click', () => renderDeviceTime(c));
    $('dt-save-btn')?.addEventListener('click', () => saveDeviceTime(c));
    clearTimeTimer();
    deviceTimeRefreshTimer = setTimeout(() => renderDeviceTime(c), 60000);
  } catch (e) {
    if (!ctx || ctx.cam()?.id !== c.id) return;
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
    if (!ctx || ctx.cam()?.id !== c.id || !$('maint-record-health')) return;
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
    if (!ctx || ctx.cam()?.id !== c.id) return;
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
  const supportsMaint = ['dahua', 'raysharp', 'xiongmai', 'hikvision'].includes(cam.vendor);
  const supportsAutoReboot = ['dahua', 'raysharp', 'xiongmai'].includes(cam.vendor);
  let html = '<div class="row"><button class="btn btn-danger" type="button" id="maint-reboot-btn">Khởi động lại camera</button></div>';
  if (supportsMaint) {
    html += `<div class="card-title section-gap">${cam.isNvr ? 'Ổ cứng đầu ghi (NVR)' : 'Thẻ nhớ / Lưu trữ'}</div><div id="maint-storage"><p class="muted">Đang đọc bộ nhớ...</p></div>`;
    if (cam.isNvr && cam.vendor === 'dahua') {
      html += '<div class="card-title section-gap">Tình trạng ghi hình</div><div id="maint-record-health"><p class="muted">Đang kiểm tra bản ghi gần nhất...</p></div>';
    }
    html += '<div class="card-title section-gap">Ngày giờ &amp; NTP</div><div id="maint-device-time"><p class="muted">Đang đọc đồng hồ thiết bị...</p></div>';
    if (supportsAutoReboot) {
      html += '<div class="card-title section-gap">Tự khởi động lại</div><div id="maint-autoreboot"><p class="muted">Đang đọc lịch...</p></div>';
    }
    html += '<div class="card-title section-gap">Xem lại video</div><div id="maint-playback"></div>';
  }
  el.innerHTML = html;
  $('maint-reboot-btn')?.addEventListener('click', () => rebootDevice(cam));
  if (!supportsMaint) return;

  const params = { id: cam.id, timeoutSeconds: store.timeoutSec() };
  try {
    const s = await api.get('api/storage', params);
    if (!ctx || ctx.cam()?.id !== cam.id) return;
    const devs = (s && s.devices) || [];
    const box = $('maint-storage');
    if (!box) return;
    if (!devs.length) {
      box.innerHTML = '<p class="muted">Không phát hiện thẻ nhớ (chưa gắn thẻ).</p>';
    } else {
      box.innerHTML = devs.map(d => {
        const details = d.details || [];
        const total = details.reduce((sum, x) => sum + Number(x.totalBytes || 0), 0);
        const used = details.reduce((sum, x) => sum + Number(x.usedBytes || 0), 0);
        const err = details.some(x => x.isError || x.isNeedFormat) || String(d.state || '').toLowerCase() !== 'success';
        const writable = details.length > 0 && details.every(x => x.type === 'ReadWrite');
        const health = !err && writable
          ? '<span style="color:var(--success)">HEALTHY · đọc/ghi tốt</span>'
          : '<span style="color:var(--danger)">CẦN KIỂM TRA / FORMAT</span>';
        const formatRow = `<div class="row"><button class="btn btn-danger" type="button" data-fmt="${escapeHtml(d.name)}">Format ${escapeHtml(d.name)} (xoá sạch dữ liệu)</button></div>`;
        return `<p>Thiết bị <b>${escapeHtml(d.name)}</b> · trạng thái: ${escapeHtml(d.state || '?')} · ${health}<br>
          Tổng dung lượng: <b>${formatDiskCapacity(total)}</b> · đã dùng: ${formatBytes(used)} · ${details.length} vùng lưu trữ.<br>
          <span class="muted">Ổ “500 GB” của nhà sản xuất tương đương khoảng 466 GiB; firmware đầu ghi này chia thành nhiều vùng nên phải cộng toàn bộ, không chỉ vùng đầu.</span></p>
          ${formatRow}`;
      }).join('');
      box.querySelectorAll('button[data-fmt]').forEach(b =>
        b.addEventListener('click', () => formatStorage(cam, b.getAttribute('data-fmt'), b)));
    }
  } catch (e) {
    if (!ctx || ctx.cam()?.id !== cam.id) return;
    if ($('maint-storage')) $('maint-storage').innerHTML = `<p class="msg err">Lỗi đọc bộ nhớ: ${escapeHtml(e.message)}</p>`;
  }

  if (cam.isNvr) await renderRecordHealth(cam);
  await renderDeviceTime(cam);
  if (!ctx || ctx.cam()?.id !== cam.id) return;

  if (supportsAutoReboot) {
    try {
      const ar = await api.get('api/autoreboot', params);
      if (!ctx || ctx.cam()?.id !== cam.id || !$('maint-autoreboot')) return;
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
      if (!ctx || ctx.cam()?.id !== cam.id) return;
      if ($('maint-autoreboot')) $('maint-autoreboot').innerHTML = `<p class="msg err">Lỗi đọc lịch: ${escapeHtml(e.message)}</p>`;
    }
  }
  renderPlayback(cam);
}

export function init(detailCtx) {
  ctx = detailCtx;
}
