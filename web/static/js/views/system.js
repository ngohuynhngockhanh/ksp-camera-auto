/**
 * Admin System & Ops View (#system): Box Telemetry (expanded with NVR Bridge & Box Rescue in Phase 4).
 */
import { api } from '../core/api.js';
import { escapeHtml } from '../core/dom.js';
import { store } from '../core/store.js';

export async function renderSystemView(btn) {
  const box = document.getElementById('system-metrics-cards');
  if (!box) return;
  if (btn) btn.disabled = true;
  try {
    const m = await api.get('api/system/metrics');
    store.set('system.metrics', m);
    box.innerHTML = `
      <div class="kpi-grid">
        <div class="kpi-card"><div class="kpi-label">CPU & Tải</div><div class="kpi-value">${escapeHtml((m.cpu_pct ?? 0).toFixed(1))}%</div><div class="kpi-sub">Load 1m: ${escapeHtml(m.load_avg_1m ?? '–')}</div></div>
        <div class="kpi-card"><div class="kpi-label">Nhiệt độ SoC</div><div class="kpi-value">${m.temp_c > 0 ? escapeHtml(m.temp_c.toFixed(1) + '°C') : '–'}</div><div class="kpi-sub">Uptime: ${escapeHtml(m.uptime_human || '–')}</div></div>
        <div class="kpi-card"><div class="kpi-label">Bộ nhớ RAM</div><div class="kpi-value">${Math.round(m.ram_used_mb || 0)}/${Math.round(m.ram_total_mb || 0)} MB</div><div class="kpi-sub">kspcam: ${escapeHtml((m.kspcam_rss_mb ?? 0).toFixed(1))} MB · Shinobi: ${escapeHtml((m.camera_rss_mb ?? 0).toFixed(1))} MB</div></div>
        <div class="kpi-card"><div class="kpi-label">Thẻ nhớ / FFmpeg</div><div class="kpi-value">${m.sd_total_gb ? `${Number(m.sd_used_gb || 0).toFixed(1)}/${Number(m.sd_total_gb).toFixed(1)} GB` : 'Watch-Only'}</div><div class="kpi-sub">${escapeHtml(m.ffmpeg_count ?? 0)} tiến trình FFmpeg</div></div>
      </div>`;
  } catch (err) {
    box.innerHTML = `<div class="msg err">Lỗi tải thông số hệ thống: ${escapeHtml(err.message)}</div>`;
  } finally {
    if (btn) btn.disabled = false;
  }
}

export function initSystemView() {
  document.getElementById('system-refresh-btn')?.addEventListener('click', ev => {
    renderSystemView(ev.currentTarget);
  });
}
