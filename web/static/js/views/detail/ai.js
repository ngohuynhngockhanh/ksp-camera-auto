/**
 * Camera Detail — Raysharp AI & Sự kiện tab (#ce-panel-ai):
 * Capabilities table, rule editor with range sensitivity slider, Alarm Linkage
 * editor (GET/POST api/ai/linkage), Event Push webhook setup (POST api/ai/event-push),
 * live SSE event feed (api.openEventSource('api/events/stream') + api/events/list
 * backfill, closed on detail close), and Raysharp Raw RPC console.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';

const $ = id => document.getElementById(id);
const DEFAULT_LINKAGE_KEYS = ['record', 'buzzer', 'email', 'push'];
const MAX_FEED_ITEMS = 50;

let ctx = null;
let eventStream = null;
let liveEvents = [];

function setMsg(text, cls) {
  const el = $('ce-ai-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

export function close() {
  if (eventStream) { eventStream.close(); eventStream = null; }
}

export function reset() {
  close();
  liveEvents = [];
  setMsg('');
  if ($('ce-ai-body')) $('ce-ai-body').innerHTML = '';
}

function renderEventRows(events) {
  const tbody = $('ce-ai-events-tbody');
  if (!tbody) return;
  if (!events.length) {
    tbody.innerHTML = '<tr><td colspan="4" class="empty-hint">Chưa có sự kiện AI nào được ghi nhận.</td></tr>';
    return;
  }
  tbody.innerHTML = events.map(ev => {
    const ts = ev.timestamp || ev.received_at || ev.receivedAt || '';
    const ch = ev.channel || 1;
    const chKey = ev.channel_key || ev.channelKey || '';
    const type = ev.event_type || ev.eventType || 'event';
    const sub = ev.raw_sub_type || ev.rawSubType || '';
    return `<tr>
      <td><code>${escapeHtml(ts)}</code></td>
      <td>K${escapeHtml(String(ch))}${chKey ? ` (${escapeHtml(chKey)})` : ''}</td>
      <td><b>${escapeHtml(type)}</b>${sub ? ` <span class="muted">(${escapeHtml(sub)})</span>` : ''}</td>
      <td>${escapeHtml(ev.source || '')}</td>
    </tr>`;
  }).join('');
}

function openLiveEventStream(tile) {
  close();
  const setStatus = (text, cls) => {
    const badge = $('ai-stream-status');
    if (badge) { badge.textContent = text; badge.className = 'badge' + (cls ? ' ' + cls : ''); }
  };
  setStatus('🟢 Live SSE', 'ok');
  eventStream = api.openEventSource('api/events/stream', {
    onMessage: ev => {
      if (!ctx || ctx.tile !== tile) return;
      try {
        const item = JSON.parse(ev.data);
        const devId = item.device_id || item.deviceId || '';
        if (devId && devId !== tile.camId) return;
        if (item.id && liveEvents.some(x => x.id === item.id)) return;
        liveEvents = [item, ...liveEvents].slice(0, MAX_FEED_ITEMS);
        renderEventRows(liveEvents);
        const totalEl = $('ai-total-events');
        if (totalEl) totalEl.textContent = String((parseInt(totalEl.textContent, 10) || 0) + 1);
      } catch (_) {}
    },
    onError: () => setStatus('🟡 Kết nối lại...', 'warn'),
    onReconnect: async () => {
      setStatus('🟢 Live SSE', 'ok');
      try {
        const res = await api.get('api/events/list', { device_id: tile.camId, limit: 20 });
        if (!ctx || ctx.tile !== tile) return;
        liveEvents = (res && res.events) || [];
        renderEventRows(liveEvents);
      } catch (_) {}
    },
  });
}

function renderLinkageFields(data) {
  const obj = (data && typeof data === 'object') ? data : {};
  const bools = Object.entries(obj).filter(([, v]) => typeof v === 'boolean');
  const entries = bools.length ? bools : DEFAULT_LINKAGE_KEYS.map(k => [k, !!obj[k]]);
  return entries.map(([k, v]) => `
    <label class="checkbox-row compact">
      <input type="checkbox" class="ai-linkage-cb" data-linkage-key="${escapeHtml(k)}" ${v ? 'checked' : ''}>
      <span>${escapeHtml(k)}</span>
    </label>`).join('');
}

async function openAbilityEditor(tile, ability) {
  const ed = $('ce-ai-ability-editor');
  if (!ed) return;
  ed.innerHTML = '<span class="spinner"></span>';
  try {
    const params = { id: tile.camId, channel: tile.channel, ability };
    const [setRes, linkRes] = await Promise.all([
      api.get('api/ai/setting', params),
      api.get('api/ai/linkage', params).catch(() => ({ data: {} })),
    ]);
    if (!ctx || ctx.tile !== tile) return;
    const data = (setRes && setRes.data) || {};
    const rng = (setRes && setRes.range) || {};
    const linkData = (linkRes && linkRes.data) || {};
    const sens = data.sensitivity != null ? Number(data.sensitivity) : 60;
    const minSens = Number(rng.sensitivity?.min ?? 1) || 1;
    const maxSens = Number(rng.sensitivity?.max ?? 100) || 100;

    ed.innerHTML = `
      <fieldset class="ce-vid-stream" data-testid="ai-ability-editor">
        <legend>Cấu hình AI: ${escapeHtml(ability)} (Kênh K${tile.channel + 1})</legend>
        <div class="row">
          <label class="checkbox-row"><input type="checkbox" id="ai-ed-switch" ${data.switch ? 'checked' : ''}> Bật thuật toán (${escapeHtml(ability)})</label>
          <div class="field field-sm" style="flex:1 1 200px">
            <label for="ai-ed-sens">Độ nhạy (${minSens}–${maxSens})</label>
            <div class="range-row">
              <input type="range" id="ai-ed-sens" min="${minSens}" max="${maxSens}" value="${sens}">
              <output class="range-readout" id="ai-ed-sens-out" for="ai-ed-sens">${sens}</output>
            </div>
          </div>
          <button class="btn btn-primary" type="button" id="ai-ed-save">Lưu cấu hình AI</button>
        </div>
        <div class="section-gap">
          <div class="card-sub"><strong>Liên kết báo động (Alarm Linkage)</strong></div>
          <div class="ai-linkage-grid" id="ai-linkage-fields">${renderLinkageFields(linkData)}</div>
          <button class="btn btn-secondary btn-sm" type="button" id="ai-linkage-save">Lưu liên kết báo động</button>
        </div>
        <details class="section-gap">
          <summary class="muted">Xem toàn bộ JSON thông số (${escapeHtml(ability)})</summary>
          <pre class="ai-raw-out">${escapeHtml(JSON.stringify({ setting: data, range: rng, linkage: linkData }, null, 2))}</pre>
        </details>
      </fieldset>`;

    const sensInput = $('ai-ed-sens');
    sensInput?.addEventListener('input', () => {
      if ($('ai-ed-sens-out')) $('ai-ed-sens-out').textContent = sensInput.value;
    });

    $('ai-ed-save')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      setBusy(btn, true, 'Đang lưu...');
      try {
        await api.post('api/ai/setting', {
          id: tile.camId, channel: tile.channel, ability,
          changes: { switch: $('ai-ed-switch').checked, sensitivity: parseInt(sensInput.value, 10) || 60 },
          timeoutSeconds: store.timeoutSec(),
        });
        setMsg(`Đã lưu cấu hình AI ${ability}.`, 'ok');
        showToast(`Đã lưu AI ${ability}.`, 'ok');
        await load(tile);
      } catch (e) { setMsg('Lỗi lưu AI: ' + e.message, 'err'); }
      finally { setBusy(btn, false); }
    });

    $('ai-linkage-save')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      const changes = {};
      ed.querySelectorAll('.ai-linkage-cb').forEach(cb => { changes[cb.dataset.linkageKey] = cb.checked; });
      setBusy(btn, true, 'Đang lưu...');
      try {
        await api.post('api/ai/linkage', {
          id: tile.camId, channel: tile.channel, ability, changes, timeoutSeconds: store.timeoutSec(),
        });
        setMsg(`Đã lưu liên kết báo động cho ${ability}.`, 'ok');
        showToast('Đã lưu liên kết báo động.', 'ok');
      } catch (e) { setMsg('Lỗi lưu liên kết: ' + e.message, 'err'); }
      finally { setBusy(btn, false); }
    });
  } catch (e) {
    if (ctx && ctx.tile === tile) ed.innerHTML = `<p class="msg err">Lỗi đọc cấu hình ${escapeHtml(ability)}: ${escapeHtml(e.message)}</p>`;
  }
}

function wireWorkspaceEvents(body, tile) {
  body.querySelectorAll('[data-ai-ability]').forEach(btn =>
    btn.addEventListener('click', () => openAbilityEditor(tile, btn.dataset.aiAbility)));

  $('ai-push-save')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const targetHost = $('ai-push-host').value.trim();
    if (!targetHost) { setMsg('Cần nhập Target Host cho Event Push.', 'err'); return; }
    setBusy(btn, true, 'Đang lưu...');
    try {
      await api.post('api/ai/event-push', {
        id: tile.camId, enable: $('ai-push-enable').checked, targetHost,
        targetPort: parseInt($('ai-push-port').value, 10) || 2028,
        targetPath: $('ai-push-path').value.trim() || 'api/events/webhook/raysharp',
        timeoutSeconds: store.timeoutSec(),
      });
      setMsg('Đã cấu hình Webhook Event Push.', 'ok');
      showToast('Đã lưu cấu hình Event Push.', 'ok');
    } catch (e) { setMsg('Lỗi cấu hình Event Push: ' + e.message, 'err'); }
    finally { setBusy(btn, false); }
  });

  $('ce-ai-poll-now')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    try {
      await api.post('api/events/poll', {});
      const fresh = await api.get('api/events/list', { device_id: tile.camId, limit: 20 });
      if (ctx && ctx.tile === tile) { liveEvents = (fresh && fresh.events) || []; renderEventRows(liveEvents); }
    } catch (e) { setMsg('Lỗi quét sự kiện: ' + e.message, 'err'); }
    finally { btn.disabled = false; }
  });

  $('ce-ai-raw-send')?.addEventListener('click', async () => {
    const outEl = $('ce-ai-raw-out');
    outEl.hidden = false;
    outEl.textContent = 'Đang gửi...';
    try {
      const res = await api.post('api/raysharp/raw', {
        id: tile.camId,
        path: $('ce-ai-raw-path').value.trim(),
        data: JSON.parse($('ce-ai-raw-data').value.trim() || '{}'),
        timeoutSeconds: store.timeoutSec(),
      });
      outEl.textContent = JSON.stringify(res, null, 2);
    } catch (e) { outEl.textContent = 'Lỗi: ' + e.message; }
  });
}

export async function load(tile) {
  const body = $('ce-ai-body');
  if (!tile || !body) return;
  close();
  body.innerHTML = '<span class="spinner"></span>';
  setMsg('');
  try {
    const [capRes, evRes] = await Promise.all([
      api.get('api/ai/capabilities', { id: tile.camId }),
      api.get('api/events/list', { device_id: tile.camId, limit: 20 }),
    ]);
    if (!ctx || ctx.tile !== tile) return;

    const chans = (capRes && capRes.channels) || [];
    const chObj = chans.find(c => c.channel === tile.channel) || chans[0];
    const abilities = (chObj && chObj.abilities) || [];
    liveEvents = (evRes && evRes.events) || [];
    const st = (evRes && evRes.status) || {};
    const totalEvents = st.total_events ?? st.totalEvents ?? liveEvents.length;
    const mqttOn = !!(st.mqtt_connected ?? st.mqttConnected);
    const mqttBroker = st.mqtt_broker || st.mqttBroker || '127.0.0.1:12369';
    const mqttPub = st.mqtt_published ?? st.mqttPublished ?? 0;

    const abHtml = abilities.length
      ? `<div class="table-wrap"><table class="mini-table"><thead><tr><th>Nhóm</th><th>Thuật toán</th><th>Trạng thái</th><th>Mutex</th><th>Thao tác</th></tr></thead><tbody>${
        abilities.map(ab => `<tr>
          <td>${escapeHtml(ab.category || '')}</td>
          <td><code>${escapeHtml(ab.ability)}</code></td>
          <td>${ab.enabled ? '<span class="badge ok">Đang BẬT</span>' : '<span class="badge">Tắt</span>'}</td>
          <td class="muted">${(ab.mutualAbility && ab.mutualAbility.length) ? escapeHtml(ab.mutualAbility.join(', ')) : '—'}</td>
          <td><button class="btn btn-sm btn-secondary" type="button" data-ai-ability="${escapeHtml(ab.ability)}">Cấu hình</button></td>
        </tr>`).join('')
      }</tbody></table></div>`
      : '<p class="muted">Không có thuật toán AI nào khả dụng trên kênh này.</p>';

    body.innerHTML = `
      <div class="card-title">1. Thuật toán AI trên K${tile.channel + 1} (${escapeHtml((chObj && chObj.channelKey) || ('CH' + (tile.channel + 1)))})</div>
      <p class="card-sub">Bấm Cấu hình để bật/tắt, chỉnh độ nhạy và liên kết báo động.</p>
      ${abHtml}
      <div id="ce-ai-ability-editor" class="section-gap"></div>

      <div class="card-title section-gap">2. Đẩy Webhook Event Push về KSP-Cam</div>
      <div class="form-grid" data-testid="ai-event-push-form">
        <div class="field field-sm"><label for="ai-push-host">Target Host (IP KSP-Cam)</label><input id="ai-push-host" value="${escapeHtml(location.hostname || '127.0.0.1')}"></div>
        <div class="field field-sm"><label for="ai-push-port">Target Port</label><input id="ai-push-port" type="number" min="1" max="65535" value="${parseInt(location.port, 10) || 2028}"></div>
        <div class="field field-sm"><label for="ai-push-path">Target Path</label><input id="ai-push-path" value="api/events/webhook/raysharp"></div>
      </div>
      <div class="row section-gap">
        <label class="checkbox-row"><input type="checkbox" id="ai-push-enable" checked> Bật đẩy sự kiện HTTP Webhook</label>
        <button class="btn btn-secondary btn-sm" type="button" id="ai-push-save">Lưu Event Push</button>
      </div>

      <div class="card-title section-gap">3. Luồng Sự kiện AI Thời gian thực &amp; MQTT</div>
      <div class="ai-section-head">
        <div class="row">
          <span class="badge" id="ai-stream-status">Đang kết nối...</span>
          <span class="badge info">Tổng: <span id="ai-total-events">${escapeHtml(String(totalEvents))}</span></span>
          <span class="badge ${mqttOn ? 'ok' : ''}">MQTT: ${escapeHtml(mqttBroker)} (${escapeHtml(String(mqttPub))})</span>
        </div>
        <button class="btn btn-sm btn-primary" type="button" id="ce-ai-poll-now">🔄 Quét Event/Check Ngay</button>
      </div>
      <div class="table-wrap"><table class="mini-table">
        <thead><tr><th>Thời gian</th><th>Kênh</th><th>Loại sự kiện</th><th>Nguồn</th></tr></thead>
        <tbody id="ce-ai-events-tbody"></tbody>
      </table></div>

      <div class="card-title section-gap">4. Gọi Trực Tiếp Raysharp Raw API (/API/*)</div>
      <div class="row">
        <div class="field field-grow"><label for="ce-ai-raw-path">Đường dẫn API</label><input id="ce-ai-raw-path" value="AI/Model/Get" placeholder="AI/FDGroup/GetId"></div>
        <div class="field field-grow"><label for="ce-ai-raw-data">JSON Data</label><input id="ce-ai-raw-data" value="{}"></div>
        <button class="btn btn-secondary" type="button" id="ce-ai-raw-send">Gửi RPC</button>
      </div>
      <pre id="ce-ai-raw-out" class="ai-raw-out" hidden></pre>`;

    renderEventRows(liveEvents);
    openLiveEventStream(tile);
    wireWorkspaceEvents(body, tile);
  } catch (e) {
    if (ctx && ctx.tile === tile) { body.innerHTML = ''; setMsg('Lỗi tải AI: ' + e.message, 'err'); }
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
}
