/**
 * Wave-1 Admin Audit Logs & Kiosk PIN Lock Module.
 *
 * Consumes:
 * - GET  /api/audit/logs?actor=&action=&from=&to=&limit=&offset=
 * - GET  /api/kiosk/config
 * - POST /api/kiosk/config
 * - POST /api/kiosk/unlock
 */
import { api } from '../core/api.js';
import { escapeHtml, formatDateTime, setBusy } from '../core/dom.js';
import { showToast } from '../components/toast.js';

export async function fetchAuditLogs(params = {}) {
  const clean = {};
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== null && String(v).trim() !== '') {
      clean[k] = String(v).trim();
    }
  }
  return api.get('api/audit/logs', clean);
}

export async function fetchKioskConfig() {
  return api.get('api/kiosk/config');
}

export async function saveKioskConfig(payload) {
  return api.post('api/kiosk/config', payload || {});
}

export async function unlockKiosk(pin) {
  return api.post('api/kiosk/unlock', { pin: String(pin || '') });
}

export function mountAuditLogPanel(container, opts = {}) {
  if (!container) return null;
  const pageSize = Math.max(10, Math.min(200, Number(opts.limit) || 50));
  const state = { actor: '', action: '', offset: 0, total: 0, items: [] };

  container.innerHTML = `
    <div class="card" data-testid="w1-audit-panel">
      <div class="card-title">Nhật ký kiểm toán quản trị (Audit Logs)</div>
      <p class="card-sub">Ghi nhận các thao tác cấu hình, Kiosk và tự động hóa (mật khẩu và mã PIN luôn được ẩn hoàn toàn).</p>
      <form class="w1-audit-form" style="display:flex;flex-wrap:wrap;gap:8px;margin-bottom:10px;">
        <input type="text" name="actor" placeholder="Tác nhân (admin, mcp, telegram...)" style="flex:1;min-width:140px;" />
        <input type="text" name="action" placeholder="Tiền tố hành động (kiosk., event., ...)" style="flex:1;min-width:160px;" />
        <button class="btn btn-primary btn-sm" type="submit">Tải nhật ký</button>
      </form>
      <div class="table-wrap">
        <table class="reflow">
          <thead>
            <tr>
              <th>Thời gian</th>
              <th>Tác nhân</th>
              <th>Hành động</th>
              <th>Đối tượng</th>
              <th>Kết quả</th>
              <th>Chi tiết</th>
            </tr>
          </thead>
          <tbody class="w1-audit-rows">
            <tr><td colspan="6" class="empty-hint">Đang sẵn sàng tải nhật ký kiểm toán.</td></tr>
          </tbody>
        </table>
      </div>
      <div style="display:flex;justify-content:space-between;align-items:center;margin-top:10px;">
        <button type="button" class="btn btn-secondary btn-sm w1-audit-prev" disabled>Trang trước</button>
        <span class="muted w1-audit-page"></span>
        <button type="button" class="btn btn-secondary btn-sm w1-audit-next" disabled>Trang sau</button>
      </div>
    </div>
  `;

  const form = container.querySelector('.w1-audit-form');
  const tbody = container.querySelector('.w1-audit-rows');
  const prevBtn = container.querySelector('.w1-audit-prev');
  const nextBtn = container.querySelector('.w1-audit-next');
  const pageEl = container.querySelector('.w1-audit-page');
  const submitBtn = form.querySelector('button[type="submit"]');

  function render() {
    if (!state.items.length) {
      tbody.innerHTML = '<tr><td colspan="6" class="empty-hint">Chưa có bản ghi kiểm toán nào.</td></tr>';
    } else {
      tbody.innerHTML = state.items.map(row => `<tr>
        <td data-label="Thời gian">${escapeHtml(formatDateTime(row.ts_iso || row.ts_unix * 1000))}</td>
        <td data-label="Tác nhân"><strong>${escapeHtml(row.actor)}</strong>${row.client_ip ? `<div class="muted"><code>${escapeHtml(row.client_ip)}</code></div>` : ''}</td>
        <td data-label="Hành động"><code>${escapeHtml(row.action)}</code></td>
        <td data-label="Đối tượng">${escapeHtml(row.target || '—')}</td>
        <td data-label="Kết quả"><span class="badge ${row.ok ? 'badge-ok' : 'badge-danger'}">${row.ok ? 'Thành công' : 'Thất bại'}</span></td>
        <td data-label="Chi tiết">${escapeHtml(row.detail || '—')}</td>
      </tr>`).join('');
    }
    const page = Math.floor(state.offset / pageSize) + 1;
    const totalPages = Math.max(1, Math.ceil(state.total / pageSize));
    pageEl.textContent = `Trang ${page} / ${totalPages} (${state.total} bản ghi)`;
    prevBtn.disabled = state.offset <= 0;
    nextBtn.disabled = state.offset + pageSize >= state.total;
  }

  async function refresh() {
    setBusy(submitBtn, true);
    try {
      const res = await fetchAuditLogs({
        actor: state.actor,
        action: state.action,
        limit: pageSize,
        offset: state.offset,
      });
      state.total = Number(res?.total || 0);
      state.items = Array.isArray(res?.items) ? res.items : [];
      render();
    } catch (err) {
      showToast(`Lỗi tải nhật ký kiểm toán: ${err.message}`, 'err');
    } finally {
      setBusy(submitBtn, false);
    }
  }

  form.addEventListener('submit', ev => {
    ev.preventDefault();
    const fd = new FormData(form);
    state.actor = String(fd.get('actor') || '').trim();
    state.action = String(fd.get('action') || '').trim();
    state.offset = 0;
    refresh();
  });
  prevBtn.addEventListener('click', () => {
    if (state.offset >= pageSize) { state.offset -= pageSize; refresh(); }
  });
  nextBtn.addEventListener('click', () => {
    if (state.offset + pageSize < state.total) { state.offset += pageSize; refresh(); }
  });

  return { refresh, state };
}

export function showKioskLockOverlay(onUnlocked) {
  let overlay = document.getElementById('w1-kiosk-overlay');
  if (overlay) {
    overlay.hidden = false;
    return overlay;
  }
  overlay = document.createElement('div');
  overlay.id = 'w1-kiosk-overlay';
  overlay.setAttribute('role', 'dialog');
  overlay.setAttribute('aria-modal', 'true');
  overlay.style.cssText = 'position:fixed;inset:0;z-index:9999;background:rgba(7,26,36,0.92);display:flex;align-items:center;justify-content:center;padding:16px;';
  overlay.innerHTML = `
    <div class="card" style="max-width:360px;width:100%;text-align:center;">
      <div class="card-title">Màn hình Kiosk đang khóa</div>
      <p class="card-sub">Nhập mã PIN quản trị để tiếp tục thao tác.</p>
      <form class="w1-kiosk-unlock-form" style="display:flex;flex-direction:column;gap:10px;margin-top:12px;">
        <input type="password" name="pin" inputmode="numeric" autocomplete="off" placeholder="Nhập mã PIN (4–32 ký tự)" required />
        <div class="w1-kiosk-unlock-err msg err" hidden></div>
        <button type="submit" class="btn btn-primary">Mở khóa Kiosk</button>
      </form>
    </div>
  `;
  document.body.appendChild(overlay);

  const form = overlay.querySelector('.w1-kiosk-unlock-form');
  const errEl = overlay.querySelector('.w1-kiosk-unlock-err');
  const pinInput = form.querySelector('input[name="pin"]');
  const submitBtn = form.querySelector('button[type="submit"]');

  form.addEventListener('submit', async ev => {
    ev.preventDefault();
    errEl.hidden = true;
    setBusy(submitBtn, true);
    try {
      await unlockKiosk(pinInput.value);
      pinInput.value = '';
      overlay.remove();
      showToast('Đã mở khóa chế độ Kiosk', 'ok');
      if (typeof onUnlocked === 'function') onUnlocked();
    } catch (err) {
      errEl.textContent = err.message || 'Mã PIN không đúng';
      errEl.hidden = false;
    } finally {
      setBusy(submitBtn, false);
    }
  });
  return overlay;
}

export function mountKioskPanel(container) {
  if (!container) return null;
  container.innerHTML = `
    <div class="card" data-testid="w1-kiosk-panel">
      <div class="card-title">Khóa màn hình Kiosk (Mã PIN PBKDF2-SHA256)</div>
      <p class="card-sub">Tự động khóa thao tác cấu hình trên màn hình trực khi không tương tác; mã PIN được băm 100.000 vòng PBKDF2-HMAC-SHA256.</p>
      <form class="w1-kiosk-form" style="display:grid;grid-template-columns:repeat(auto-fit,minmax(180px,1fr));gap:10px;align-items:end;">
        <label style="display:flex;align-items:center;gap:8px;">
          <input type="checkbox" name="enabled" /> Bật chế độ Kiosk
        </label>
        <label>Tự khóa sau (phút)
          <input type="number" name="idle_lock_minutes" min="1" max="1440" value="10" />
        </label>
        <label>Đặt / Đổi mã PIN mới
          <input type="password" name="pin" autocomplete="new-password" placeholder="4–32 ký tự (để trống nếu giữ cũ)" />
        </label>
        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          <button type="submit" class="btn btn-primary btn-sm">Lưu cấu hình</button>
          <button type="button" class="btn btn-secondary btn-sm w1-kiosk-lock-btn">Khóa ngay</button>
        </div>
      </form>
      <div class="w1-kiosk-status muted" style="margin-top:8px;"></div>
    </div>
  `;

  const form = container.querySelector('.w1-kiosk-form');
  const lockBtn = container.querySelector('.w1-kiosk-lock-btn');
  const statusEl = container.querySelector('.w1-kiosk-status');
  const saveBtn = form.querySelector('button[type="submit"]');

  function applyStatus(cfg) {
    form.elements.enabled.checked = Boolean(cfg?.enabled);
    form.elements.idle_lock_minutes.value = Number(cfg?.idle_lock_minutes || 10);
    const pinLabel = cfg?.has_pin ? 'Đã thiết lập PIN' : 'Chưa có PIN';
    const lockLabel = cfg?.locked ? 'Đang khóa' : 'Đang mở';
    statusEl.textContent = `Trạng thái: ${lockLabel} · ${pinLabel} · Tự khóa sau ${cfg?.idle_lock_minutes || 10} phút`;
    if (cfg?.locked) showKioskLockOverlay(() => refresh());
  }

  async function refresh() {
    try {
      const cfg = await fetchKioskConfig();
      applyStatus(cfg);
    } catch (err) {
      statusEl.textContent = `Lỗi tải cấu hình Kiosk: ${err.message}`;
    }
  }

  form.addEventListener('submit', async ev => {
    ev.preventDefault();
    setBusy(saveBtn, true);
    try {
      const payload = {
        enabled: form.elements.enabled.checked,
        idle_lock_minutes: Number(form.elements.idle_lock_minutes.value) || 10,
      };
      if (form.elements.pin.value.trim()) payload.pin = form.elements.pin.value.trim();
      const res = await saveKioskConfig(payload);
      form.elements.pin.value = '';
      applyStatus(res);
      showToast('Đã lưu cấu hình Kiosk', 'ok');
    } catch (err) {
      showToast(`Lỗi lưu Kiosk: ${err.message}`, 'err');
    } finally {
      setBusy(saveBtn, false);
    }
  });

  lockBtn.addEventListener('click', async () => {
    setBusy(lockBtn, true);
    try {
      const res = await saveKioskConfig({ action: 'lock' });
      applyStatus(res);
    } catch (err) {
      showToast(`Không thể khóa Kiosk: ${err.message}`, 'err');
    } finally {
      setBusy(lockBtn, false);
    }
  });

  return { refresh };
}

export function mountAuditKioskPanel(container, opts = {}) {
  if (!container) return null;
  container.innerHTML = '<div class="w1-kiosk-slot"></div><div class="w1-audit-slot" style="margin-top:16px;"></div>';
  const kiosk = mountKioskPanel(container.querySelector('.w1-kiosk-slot'));
  const audit = mountAuditLogPanel(container.querySelector('.w1-audit-slot'), opts);
  return {
    kiosk,
    audit,
    refresh: () => Promise.all([kiosk?.refresh(), audit?.refresh()]),
  };
}

window.KSPW1Modules = window.KSPW1Modules || {};
window.KSPW1Modules.auditKiosk = {
  fetchAuditLogs,
  fetchKioskConfig,
  saveKioskConfig,
  unlockKiosk,
  showKioskLockOverlay,
  mountAuditLogPanel,
  mountKioskPanel,
  mountAuditKioskPanel,
};
