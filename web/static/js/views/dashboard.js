/**
 * Phase 1 Dashboard View: 4 core KPIs + 7-vendor breakdown + Box Telemetry Card (/api/system/metrics).
 */
import { api } from '../core/api.js';
import { escapeHtml } from '../core/dom.js';
import { store } from '../core/store.js';

const VENDOR_LABELS = [
  ['dahua', 'Dahua / KB'],
  ['hikvision', 'Hikvision'],
  ['tiandy', 'Tiandy'],
  ['raysharp', 'Raysharp'],
  ['xiongmai', 'Xiongmai'],
  ['tvt', 'TVT'],
  ['seetong', 'Seetong'],
];

let metricsLoadedOnce = false;

export async function refreshBoxMetrics(btn) {
  const hostEl = document.getElementById('dash-box-health');
  if (!hostEl) return;
  if (btn) btn.disabled = true;
  try {
    const m = await api.get('api/system/metrics');
    store.set('system.metrics', m);
    renderBoxMetrics(m);
  } catch (err) {
    hostEl.innerHTML = `<div class="msg warn">Không đọc được thông số box: ${escapeHtml(err.message)}</div>`;
  } finally {
    if (btn) btn.disabled = false;
  }
}

export function renderBoxMetrics(m) {
  const hostEl = document.getElementById('dash-box-health');
  if (!hostEl || !m) return;
  const cpu = m.cpu_pct != null ? `${Number(m.cpu_pct).toFixed(1)}%` : '–';
  const temp = m.temp_c != null && Number(m.temp_c) > 0 ? `${Number(m.temp_c).toFixed(1)}°C` : '–';
  const ram = m.ram_total_mb ? `${Math.round(m.ram_used_mb || 0)}/${Math.round(m.ram_total_mb)} MB (${Math.round(m.ram_pct || 0)}%)` : '–';
  const sd = m.sd_total_gb ? `${Number(m.sd_used_gb || 0).toFixed(1)}/${Number(m.sd_total_gb).toFixed(1)} GB (${Math.round(m.sd_pct || 0)}%)` : 'Chưa gắn / Watch-Only';
  const ffmpeg = m.ffmpeg_count != null ? String(m.ffmpeg_count) : '0';
  const up = m.uptime_human || '–';
  hostEl.innerHTML = `<div class="dash-metrics-grid">
    <div class="dash-metric-pill"><span class="muted">CPU</span><strong class="tabular-nums">${escapeHtml(cpu)}</strong></div>
    <div class="dash-metric-pill"><span class="muted">Nhiệt độ</span><strong class="tabular-nums">${escapeHtml(temp)}</strong></div>
    <div class="dash-metric-pill"><span class="muted">RAM</span><strong class="tabular-nums">${escapeHtml(ram)}</strong></div>
    <div class="dash-metric-pill"><span class="muted">Thẻ / USB</span><strong class="tabular-nums">${escapeHtml(sd)}</strong></div>
    <div class="dash-metric-pill"><span class="muted">FFmpeg</span><strong class="tabular-nums">${escapeHtml(ffmpeg)} luồng</strong></div>
    <div class="dash-metric-pill"><span class="muted">Uptime</span><strong class="tabular-nums">${escapeHtml(up)}</strong></div>
  </div>`;
}

export function renderDashboard({ cameras = [], lastRun = null } = {}) {
  const totalEl = document.getElementById('stat-total');
  const dahuaEl = document.getElementById('stat-dahua');
  const hikEl = document.getElementById('stat-hik');
  const lastEl = document.getElementById('stat-lastrun');
  if (totalEl) totalEl.textContent = String(cameras.length);
  if (dahuaEl) dahuaEl.textContent = String(cameras.filter(c => c.vendor === 'dahua').length);
  if (hikEl) hikEl.textContent = String(cameras.filter(c => c.vendor === 'hikvision').length);
  const recentEl = document.getElementById('dash-recent');
  if (!lastRun) {
    if (lastEl) { lastEl.textContent = '–'; lastEl.className = 'stat-value kpi-value'; }
    if (recentEl) { recentEl.textContent = 'Chưa có hoạt động nào trong phiên này.'; recentEl.className = 'muted'; }
  } else {
    if (lastEl) {
      lastEl.textContent = `${lastRun.ok} OK / ${lastRun.fail} lỗi`;
      lastEl.className = 'stat-value kpi-value ' + (lastRun.fail ? 'fail' : 'ok');
    }
    if (recentEl) {
      const label = lastRun.type === 'password' ? 'Đổi mật khẩu' : 'Áp dụng cấu hình';
      recentEl.innerHTML = `${escapeHtml(label)} lúc ${escapeHtml(lastRun.time)} — ${lastRun.total} camera: ` +
        `<strong class="ok">${lastRun.ok} OK</strong>` +
        (lastRun.fail ? `, <strong class="fail">${lastRun.fail} lỗi</strong>` : '') +
        ` · <a href="#cameras/results">Xem chi tiết</a>`;
      recentEl.className = '';
    }
  }

  const breakdown = document.getElementById('dash-vendor-breakdown');
  if (breakdown) {
    const nvrCount = cameras.filter(c => c.isNvr).length;
    const pills = VENDOR_LABELS.map(([k, label]) => {
      const cnt = cameras.filter(c => c.vendor === k).length;
      return `<span class="badge ${cnt > 0 ? 'badge-info' : ''}">${escapeHtml(label)}: <strong class="tabular-nums">${cnt}</strong></span>`;
    });
    pills.push(`<span class="badge ${nvrCount > 0 ? 'badge-ok' : ''}">Đầu ghi NVR: <strong class="tabular-nums">${nvrCount}</strong></span>`);
    breakdown.innerHTML = pills.join('');
  }

  if (!metricsLoadedOnce && store.get('session.role') === 'admin') {
    metricsLoadedOnce = true;
    refreshBoxMetrics();
  }
}

export function initDashboardView() {
  document.getElementById('dash-metrics-refresh')?.addEventListener('click', ev => {
    refreshBoxMetrics(ev.currentTarget);
  });
}
