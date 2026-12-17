/**
 * Wave-1 2-Way Telegram Bot & Home Assistant MQTT Auto-Discovery UI Module.
 *
 * Consumes:
 * - GET/POST /api/telegram/bot
 * - GET      /api/mqtt/ha-discovery/status
 * - POST     /api/mqtt/ha-discovery/publish
 */
import { api } from '../core/api.js';
import { escapeHtml, setBusy } from '../core/dom.js';
import { showToast } from '../components/toast.js';

export async function fetchTelegramBotStatus() {
  return api.get('api/telegram/bot');
}

export async function updateTelegramBot(payload) {
  return api.post('api/telegram/bot', payload || {});
}

export async function fetchHADiscoveryStatus() {
  return api.get('api/mqtt/ha-discovery/status');
}

export async function publishHADiscovery(payload) {
  return api.post('api/mqtt/ha-discovery/publish', payload || {});
}

export function mountTelegramBotPanel(container) {
  if (!container) return null;
  let pairTimer = null;

  container.innerHTML = `
    <div class="card" data-testid="w1-telegram-bot-panel">
      <div class="card-title">Telegram Bot 2 chiều (/pair, /status, /snap, /arm, /disarm)</div>
      <p class="card-sub">Điều khiển bật/tắt cảnh báo, chụp ảnh trực tiếp và đánh dấu phản hồi AI ngay từ Telegram.</p>
      <form class="w1-tg-form" style="display:grid;grid-template-columns:repeat(auto-fit,minmax(170px,1fr));gap:10px;align-items:end;">
        <label style="display:flex;align-items:center;gap:8px;">
          <input type="checkbox" name="enabled" /> Bật Telegram Bot 2 chiều
        </label>
        <label style="display:flex;align-items:center;gap:8px;">
          <input type="checkbox" name="polling" /> Long-polling getUpdates
        </label>
        <label>Giờ yên lặng bắt đầu (HH:MM)
          <input type="text" name="quiet_hours_start" placeholder="22:00" maxlength="5" />
        </label>
        <label>Giờ yên lặng kết thúc (HH:MM)
          <input type="text" name="quiet_hours_end" placeholder="06:00" maxlength="5" />
        </label>
        <button type="submit" class="btn btn-primary btn-sm">Lưu cấu hình</button>
      </form>
      <div style="display:flex;flex-wrap:wrap;gap:8px;margin-top:12px;">
        <button type="button" class="btn btn-secondary btn-sm w1-tg-pair-btn">Tạo mã ghép đôi /pair (120s)</button>
        <button type="button" class="btn btn-secondary btn-sm w1-tg-arm-btn">Bật cảnh báo (/arm)</button>
        <button type="button" class="btn btn-secondary btn-sm w1-tg-disarm30-btn">Tạm tắt 30 phút</button>
        <button type="button" class="btn btn-secondary btn-sm w1-tg-disarm60-btn">Tạm tắt 1 giờ</button>
      </div>
      <div class="w1-tg-pair-box" style="margin-top:10px;" hidden></div>
      <div class="w1-tg-status muted" style="margin-top:10px;"></div>
    </div>
  `;

  const form = container.querySelector('.w1-tg-form');
  const saveBtn = form.querySelector('button[type="submit"]');
  const pairBtn = container.querySelector('.w1-tg-pair-btn');
  const armBtn = container.querySelector('.w1-tg-arm-btn');
  const d30Btn = container.querySelector('.w1-tg-disarm30-btn');
  const d60Btn = container.querySelector('.w1-tg-disarm60-btn');
  const pairBox = container.querySelector('.w1-tg-pair-box');
  const statusEl = container.querySelector('.w1-tg-status');

  function renderStatus(st) {
    if (!st) return;
    form.elements.enabled.checked = Boolean(st.enabled);
    form.elements.polling.checked = Boolean(st.polling);
    form.elements.quiet_hours_start.value = st.quiet_hours_start || '';
    form.elements.quiet_hours_end.value = st.quiet_hours_end || '';
    const armText = st.armed ? 'Đang bật (ARMED)' : `Tạm tắt tới ${st.disarmed_until || ''}`;
    const chats = Array.isArray(st.paired_chats) && st.paired_chats.length
      ? st.paired_chats.map(id => `<code>${escapeHtml(id)}</code>`).join(', ')
      : 'Chưa có';
    statusEl.innerHTML = `Cảnh báo: <strong>${escapeHtml(armText)}</strong> · Chat đã ghép đôi (${Number(st.paired_chats_count || 0)}): ${chats}`;
  }

  function showPairCode(code, expiresIso) {
    if (pairTimer) clearInterval(pairTimer);
    const expMs = Date.parse(expiresIso || '') || (Date.now() + 120000);
    pairBox.hidden = false;
    const tick = () => {
      const rem = Math.max(0, Math.ceil((expMs - Date.now()) / 1000));
      if (rem <= 0) {
        pairBox.innerHTML = '<span class="muted">Mã ghép đôi đã hết hạn. Bấm tạo mã mới nếu cần.</span>';
        clearInterval(pairTimer);
        pairTimer = null;
        return;
      }
      pairBox.innerHTML = `Gửi lệnh sau tới bot Telegram trong <strong>${rem}s</strong>: <code>/pair ${escapeHtml(code)}</code>`;
    };
    tick();
    pairTimer = setInterval(tick, 1000);
  }

  async function refresh() {
    try {
      const st = await fetchTelegramBotStatus();
      renderStatus(st);
    } catch (err) {
      statusEl.textContent = `Lỗi tải trạng thái Telegram Bot: ${err.message}`;
    }
  }

  form.addEventListener('submit', async ev => {
    ev.preventDefault();
    setBusy(saveBtn, true);
    try {
      const res = await updateTelegramBot({
        enabled: form.elements.enabled.checked,
        polling: form.elements.polling.checked,
        quiet_hours_start: form.elements.quiet_hours_start.value.trim(),
        quiet_hours_end: form.elements.quiet_hours_end.value.trim(),
      });
      renderStatus(res?.status);
      showToast('Đã lưu cấu hình Telegram Bot', 'ok');
    } catch (err) {
      showToast(`Lỗi lưu Telegram Bot: ${err.message}`, 'err');
    } finally {
      setBusy(saveBtn, false);
    }
  });

  pairBtn.addEventListener('click', async () => {
    setBusy(pairBtn, true);
    try {
      const res = await updateTelegramBot({ action: 'pair' });
      if (res?.pair_code) showPairCode(res.pair_code, res.pair_expires_at);
      renderStatus(res?.status);
    } catch (err) {
      showToast(`Không thể tạo mã ghép đôi: ${err.message}`, 'err');
    } finally {
      setBusy(pairBtn, false);
    }
  });

  const runAction = async (btn, payload, msg) => {
    setBusy(btn, true);
    try {
      const res = await updateTelegramBot(payload);
      renderStatus(res?.status);
      showToast(msg, 'ok');
    } catch (err) {
      showToast(`Thao tác thất bại: ${err.message}`, 'err');
    } finally {
      setBusy(btn, false);
    }
  };
  armBtn.addEventListener('click', () => runAction(armBtn, { action: 'arm' }, 'Đã bật lại cảnh báo'));
  d30Btn.addEventListener('click', () => runAction(d30Btn, { action: 'disarm', disarm_minutes: 30 }, 'Đã tạm tắt cảnh báo 30 phút'));
  d60Btn.addEventListener('click', () => runAction(d60Btn, { action: 'disarm', disarm_minutes: 60 }, 'Đã tạm tắt cảnh báo 1 giờ'));

  return { refresh, destroy: () => { if (pairTimer) clearInterval(pairTimer); } };
}

export function mountHADiscoveryPanel(container) {
  if (!container) return null;
  container.innerHTML = `
    <div class="card" data-testid="w1-ha-discovery-panel">
      <div class="card-title">Home Assistant MQTT Auto-Discovery</div>
      <p class="card-sub">Tự động khai báo thực thể camera (online, motion, person, vehicle, fire, smoke, fall, lpr) tối đa 200 camera lên Home Assistant.</p>
      <form class="w1-ha-form" style="display:grid;grid-template-columns:repeat(auto-fit,minmax(170px,1fr));gap:10px;align-items:end;">
        <label>Discovery Prefix
          <input type="text" name="discovery_prefix" value="homeassistant" />
        </label>
        <label>Base Topic
          <input type="text" name="base_topic" value="kspcam" />
        </label>
        <label>Profile MQTT (để trống = tự chọn)
          <input type="text" name="profile_id" placeholder="auto" />
        </label>
        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          <button type="button" class="btn btn-secondary btn-sm w1-ha-preview-btn">Xem trước</button>
          <button type="submit" class="btn btn-primary btn-sm">Xuất bản lên HA</button>
        </div>
      </form>
      <div class="w1-ha-status muted" style="margin-top:10px;"></div>
    </div>
  `;

  const form = container.querySelector('.w1-ha-form');
  const pubBtn = form.querySelector('button[type="submit"]');
  const previewBtn = container.querySelector('.w1-ha-preview-btn');
  const statusEl = container.querySelector('.w1-ha-status');

  function renderInfo(st) {
    if (!st) return;
    if (st.discovery_prefix) form.elements.discovery_prefix.value = st.discovery_prefix;
    if (st.base_topic) form.elements.base_topic.value = st.base_topic;
    const samples = Array.isArray(st.sample_topics) && st.sample_topics.length
      ? `<div style="margin-top:6px;">Ví dụ topic: <code>${escapeHtml(st.sample_topics[0])}</code></div>`
      : '';
    statusEl.innerHTML = `Camera đủ điều kiện: <strong>${Number(st.eligible_cameras || 0)}</strong> / ${Number(st.max_cameras || 200)} · Tổng topic: <strong>${Number(st.estimated_topics || st.topicsCount || 0)}</strong> · MQTT online: <strong>${Number(st.mqtt_profiles_online || 0)}/${Number(st.mqtt_profiles_total || 0)}</strong>${samples}`;
  }

  async function refresh() {
    try {
      const st = await fetchHADiscoveryStatus();
      renderInfo(st);
    } catch (err) {
      statusEl.textContent = `Lỗi tải trạng thái HA Auto-Discovery: ${err.message}`;
    }
  }

  async function trigger(dryRun, btn) {
    setBusy(btn, true);
    try {
      const res = await publishHADiscovery({
        discovery_prefix: form.elements.discovery_prefix.value.trim(),
        base_topic: form.elements.base_topic.value.trim(),
        profile_id: form.elements.profile_id.value.trim(),
        dry_run: dryRun,
      });
      const rep = res?.report || res;
      renderInfo({
        discovery_prefix: rep?.discovery_prefix,
        base_topic: rep?.base_topic,
        eligible_cameras: res?.publishedDevices ?? rep?.published_devices,
        estimated_topics: res?.topicsCount ?? rep?.topics_count,
        sample_topics: rep?.sample_topics,
      });
      showToast(dryRun ? `Xem trước: ${res?.topicsCount || 0} topic cho ${res?.publishedDevices || 0} camera` : `Đã xuất bản ${res?.topicsCount || 0} topic lên Home Assistant`, 'ok');
    } catch (err) {
      showToast(`Xuất bản HA thất bại: ${err.message}`, 'err');
    } finally {
      setBusy(btn, false);
    }
  }

  form.addEventListener('submit', ev => { ev.preventDefault(); trigger(false, pubBtn); });
  previewBtn.addEventListener('click', () => trigger(true, previewBtn));

  return { refresh };
}

export function mountHATelegramPanel(container) {
  if (!container) return null;
  container.innerHTML = '<div class="w1-tg-slot"></div><div class="w1-ha-slot" style="margin-top:16px;"></div>';
  const tg = mountTelegramBotPanel(container.querySelector('.w1-tg-slot'));
  const ha = mountHADiscoveryPanel(container.querySelector('.w1-ha-slot'));
  return {
    telegram: tg,
    ha,
    refresh: () => Promise.all([tg?.refresh(), ha?.refresh()]),
    destroy: () => tg?.destroy?.(),
  };
}

window.KSPW1Modules = window.KSPW1Modules || {};
window.KSPW1Modules.haTelegram = {
  fetchTelegramBotStatus,
  updateTelegramBot,
  fetchHADiscoveryStatus,
  publishHADiscovery,
  mountTelegramBotPanel,
  mountHADiscoveryPanel,
  mountHATelegramPanel,
};
