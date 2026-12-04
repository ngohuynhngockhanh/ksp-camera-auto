/**
 * Phase 4 Anti-A Guardian View (#automation/anti-a & #cameras/anti-a).
 * Status overview, config save, manual enforce trigger, and recent infraction logs.
 */
import { api } from '../core/api.js';
import { escapeHtml } from '../core/dom.js';
import { store } from '../core/store.js';
import { showToast } from '../components/toast.js';

let bound = false;

function formatAntiATime(isoString) {
  if (!isoString) return '—';
  const d = new Date(isoString);
  if (Number.isNaN(d.getTime())) return String(isoString);
  const pad = n => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())} ${pad(d.getDate())}/${pad(d.getMonth() + 1)}/${d.getFullYear()}`;
}

export async function renderAntiAPanel({ preserveMsg = false } = {}) {
  const badge = document.getElementById('anti-a-status-badge');
  const runningText = document.getElementById('anti-a-running-text');
  const lastCheck = document.getElementById('anti-a-last-check');
  const nextCheck = document.getElementById('anti-a-next-check');
  const infractionsCount = document.getElementById('anti-a-infractions-count');
  const msgEl = document.getElementById('anti-a-msg');
  const enableToggle = document.getElementById('anti-a-enabled-toggle');
  const intervalInput = document.getElementById('anti-a-interval-input');
  const modeSelect = document.getElementById('anti-a-mode-select');
  const tbody = document.getElementById('anti-a-logs-tbody');

  try {
    const data = await api.get('api/anti-a');
    store.set('antiA', data);

    const isRunning = data.running !== undefined ? !!data.running : !!data.enabled;
    const count = data.infractionsCount ?? data.enforcedCount ?? 0;

    if (badge) {
      badge.textContent = isRunning ? '🟢 Đang bảo vệ' : '⚪ Đã tắt';
      badge.className = isRunning ? 'badge success' : 'badge';
    }
    if (runningText) {
      runningText.textContent = isRunning ? 'Hoạt động (Active)' : 'Đã tạm dừng (Disabled)';
      runningText.style.color = isRunning ? 'var(--success, #10b981)' : 'var(--muted, #94a3b8)';
    }
    if (lastCheck) lastCheck.textContent = data.lastCheck ? formatAntiATime(data.lastCheck) : 'Chưa quét';
    if (nextCheck) nextCheck.textContent = data.nextCheck ? formatAntiATime(data.nextCheck) : '—';
    if (infractionsCount) {
      infractionsCount.textContent = `${count} lần`;
      infractionsCount.style.color = count > 0 ? 'var(--danger, #ef4444)' : 'var(--success, #10b981)';
    }
    if (!preserveMsg && msgEl && data.statusMessage) {
      msgEl.textContent = data.statusMessage;
      msgEl.className = count > 0 ? 'msg warn' : 'msg info';
    }

    if (enableToggle) enableToggle.value = data.enabled ? 'true' : 'false';
    if (intervalInput) intervalInput.value = data.intervalMinutes || 30;
    if (modeSelect && (data.mode === 'random' || data.mode === 'full')) modeSelect.value = data.mode;

    if (tbody) {
      const logs = data.recentLogs || data.logs || [];
      if (logs.length === 0) {
        tbody.innerHTML = '<tr><td colspan="6" class="empty-hint">Chưa có vi phạm nào được ghi nhận. Hệ thống đang bảo vệ an toàn.</td></tr>';
      } else {
        tbody.innerHTML = logs.map(log => {
          const statusClass = log.success ? 'badge success' : 'badge danger';
          const statusText = log.success ? 'Thành công' : 'Thất bại';
          return `<tr>
            <td data-label="Thời gian">${escapeHtml(formatAntiATime(log.timestamp))}</td>
            <td data-label="Camera"><strong>${escapeHtml(log.cameraName || log.cameraId)}</strong></td>
            <td data-label="Host">${escapeHtml(log.host || '—')}</td>
            <td data-label="Codec">${escapeHtml(log.detectedCodec || '—')} ${log.smartCodec ? '(SmartCodec)' : '(Tắt Smart)'}</td>
            <td data-label="Hành động">${escapeHtml(log.actionTaken || '—')}</td>
            <td data-label="Kết quả"><span class="${statusClass}">${statusText}</span>${log.error ? `<br><small class="muted">${escapeHtml(log.error)}</small>` : ''}</td>
          </tr>`;
        }).join('');
      }
    }
  } catch (err) {
    if (msgEl) {
      msgEl.textContent = 'Lỗi tải trạng thái Anti-A: ' + err.message;
      msgEl.className = 'msg err';
    }
  }
}

export async function saveAntiAConfig() {
  const enableToggle = document.getElementById('anti-a-enabled-toggle');
  const intervalInput = document.getElementById('anti-a-interval-input');
  const modeSelect = document.getElementById('anti-a-mode-select');
  const msgEl = document.getElementById('anti-a-msg');

  const enabled = enableToggle?.value === 'true';
  const intervalMinutes = parseInt(intervalInput?.value, 10) || 30;
  const mode = modeSelect?.value || 'random';

  try {
    if (msgEl) { msgEl.textContent = 'Đang lưu cấu hình...'; msgEl.className = 'msg info'; }
    await api.post('api/anti-a', { enabled, intervalMinutes, mode });
    if (msgEl) { msgEl.textContent = 'Đã lưu cấu hình Anti-A Guardian thành công!'; msgEl.className = 'msg success'; }
    showToast('Đã lưu cấu hình Anti-A Guardian.', 'ok');
    await renderAntiAPanel({ preserveMsg: true });
  } catch (err) {
    if (msgEl) { msgEl.textContent = 'Lỗi lưu cấu hình: ' + err.message; msgEl.className = 'msg err'; }
    showToast('Lỗi lưu cấu hình Anti-A: ' + err.message, 'err');
  }
}

export async function triggerAntiANow() {
  const btn = document.getElementById('anti-a-trigger-btn');
  const msgEl = document.getElementById('anti-a-msg');
  if (btn) { btn.disabled = true; btn.textContent = '⏳ Đang quét & khóa...'; }

  try {
    if (msgEl) {
      msgEl.textContent = 'Đang kích hoạt quét và khóa toàn bộ camera về H.265+ / AAC...';
      msgEl.className = 'msg info';
    }
    const data = await api.post('api/anti-a/trigger', {});
    const txt = `⚡ Hoàn tất: Đã kiểm tra và khóa ${data?.enforced ?? 0} camera về H.265 + Smart Codec + Audio AAC!`;
    if (msgEl) { msgEl.textContent = txt; msgEl.className = 'msg success'; }
    showToast(txt, 'ok');
    await renderAntiAPanel({ preserveMsg: true });
  } catch (err) {
    if (msgEl) { msgEl.textContent = 'Lỗi kích hoạt Anti-A: ' + err.message; msgEl.className = 'msg err'; }
    showToast('Lỗi kích hoạt Anti-A: ' + err.message, 'err');
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = '⚡ Quét & Khóa Toàn Bộ Ngay'; }
  }
}

export function initAntiAView() {
  if (bound) return;
  bound = true;
  document.getElementById('anti-a-save-btn')?.addEventListener('click', saveAntiAConfig);
  document.getElementById('anti-a-trigger-btn')?.addEventListener('click', triggerAntiANow);
  document.getElementById('anti-a-refresh-logs-btn')?.addEventListener('click', () => renderAntiAPanel());
}
