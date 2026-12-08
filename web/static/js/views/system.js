/**
 * Phase 4 Admin-Only System Console (#system):
 * 1. Box Metrics (/api/system/metrics)
 * 2. NVR Bridge (/api/v1/bridge/status + /api/v1/bridge/flush-cache)
 * 3. Box Rescue (/api/rescue/status + activate SheetModal + deactivate confirm)
 * 4. Event Bus Status & Config (/api/events/status, /api/events/config, /api/events/poll)
 * 5. Global Outbound Proxy (/api/settings/proxy + /api/proxy/test)
 */
import { api } from '../core/api.js';
import { escapeHtml, formatDateTime, setBusy, showConfirm } from '../core/dom.js';
import { store } from '../core/store.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { showToast } from '../components/toast.js';

const byId = id => document.getElementById(id);
const clampPct = v => Math.max(0, Math.min(100, Math.round(Number(v) || 0)));
const meterTone = p => (p >= 85 ? 'danger' : p >= 65 ? 'warn' : 'ok');
const renderMeter = pct => {
  const p = clampPct(pct);
  return `<div class="sys-meter"><div class="sys-meter-track"><div class="sys-meter-fill ${meterTone(p)}" style="width:${p}%"></div></div></div>`;
};
const fmtMB = bytes => `${(Number(bytes || 0) / (1024 * 1024)).toFixed(1)} MB`;
const isAdmin = () => (store.get('session.role') || window.__kspBootState?.role) === 'admin';

let bound = false;
let eventsConfigCache = {};
let proxyConfigCache = {};

function renderMetricsPanel(m, err) {
  const box = byId('system-metrics-cards');
  if (!box) return;
  if (err) { box.innerHTML = `<div class="msg err">Lỗi tải thông số hệ thống: ${escapeHtml(err.message)}</div>`; return; }
  store.set('system.metrics', m);
  const ramPct = m.ram_used_pct ?? m.ram_pct ?? (m.ram_total_mb ? (m.ram_used_mb / m.ram_total_mb) * 100 : 0);
  const sdPct = m.sd_used_pct ?? m.sd_pct ?? (m.sd_total_gb ? (m.sd_used_gb / m.sd_total_gb) * 100 : 0);
  const sdLabel = m.sd_total_gb ? `${Number(m.sd_used_gb || 0).toFixed(1)}/${Number(m.sd_total_gb).toFixed(1)} GB (${clampPct(sdPct)}%)` : 'Watch-Only';

  box.innerHTML = `<div class="kpi-grid" data-testid="sys-metrics-panel">
    <div class="kpi-card">
      <div class="kpi-label">CPU &amp; Tải (${escapeHtml(String(m.cpu_cores || '–'))} nhân)</div>
      <div class="kpi-value">${escapeHtml(Number(m.cpu_pct ?? 0).toFixed(1))}%</div>
      <div class="kpi-sub">Load 1m: ${escapeHtml(String(m.load_avg_1m ?? '–'))}</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Nhiệt độ SoC</div>
      <div class="kpi-value">${Number(m.temp_c) > 0 ? escapeHtml(Number(m.temp_c).toFixed(1) + '°C') : '–'}</div>
      <div class="kpi-sub">Uptime: ${escapeHtml(m.uptime_human || '–')}</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Bộ nhớ RAM (${clampPct(ramPct)}%)</div>
      <div class="kpi-value">${Math.round(m.ram_used_mb || 0)}/${Math.round(m.ram_total_mb || 0)} MB</div>
      ${renderMeter(ramPct)}
      <div class="kpi-sub">kspcam: ${escapeHtml(Number(m.kspcam_rss_mb ?? 0).toFixed(1))} MB · Shinobi: ${escapeHtml(Number(m.camera_rss_mb ?? 0).toFixed(1))} MB</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Thẻ nhớ / USB &amp; FFmpeg</div>
      <div class="kpi-value">${escapeHtml(sdLabel)}</div>
      ${m.sd_total_gb ? renderMeter(sdPct) : ''}
      <div class="kpi-sub">${escapeHtml(String(m.ffmpeg_count ?? 0))} tiến trình FFmpeg</div>
    </div>
  </div>`;
}

function renderBridgeHTML(b, err) {
  if (err) return `<div class="card" data-testid="sys-bridge-panel"><div class="card-title">NVR Bridge</div><div class="msg err">Lỗi tải NVR Bridge: ${escapeHtml(err.message)}</div></div>`;
  store.set('system.bridge', b);
  const mappings = Array.isArray(b?.mappings) ? b.mappings : [];
  const spoolPct = b?.spoolMaxBytes > 0 ? (b.spoolUsedBytes / b.spoolMaxBytes) * 100 : 0;
  const rows = mappings.length === 0
    ? '<tr><td colspan="6" class="empty-hint">Chưa có ánh xạ kênh NVR Bridge nào.</td></tr>'
    : mappings.map(m => `<tr>
        <td data-label="Monitor ID"><code>${escapeHtml(m.mid || '–')}</code></td>
        <td data-label="Camera"><strong>${escapeHtml(m.cameraName || m.cameraId || '–')}</strong></td>
        <td data-label="Nguồn (Host)"><code>${escapeHtml(m.sourceHost || '–')}</code></td>
        <td data-label="Hãng">${escapeHtml(m.vendor || '–')}</td>
        <td data-label="Kênh">K${escapeHtml(String(Number(m.channel ?? 0) + 1))} <span class="muted">(#${escapeHtml(String(m.channel ?? 0))})</span></td>
        <td data-label="Loại nguồn"><span class="badge ${m.isCamSd ? 'badge-info' : 'badge-ok'}">${m.isCamSd ? 'Cam-SD' : 'NVR'}</span></td>
      </tr>`).join('');

  return `<div class="card" data-testid="sys-bridge-panel">
    <div class="sys-panel-head">
      <div><div class="card-title" style="margin:0;">Cầu nối NVR Bridge (Zero-CPU Replay)</div>
        <p class="card-sub" style="margin:4px 0 0;">Ánh xạ phát lại MP4 stream-copy không giải mã CPU từ đầu ghi NVR / thẻ nhớ camera.</p></div>
      <div class="sys-panel-actions">
        <span class="badge ${b?.enabled ? 'badge-ok' : 'badge-warn'}">${b?.enabled ? 'Đang bật' : 'Đã tắt'}</span>
        <button class="btn btn-secondary btn-sm" type="button" id="sys-bridge-flush-btn" data-testid="sys-bridge-flush">Xóa bộ đệm ghi hình</button>
      </div>
    </div>
    <div class="sys-meta-strip">
      <span class="sys-meta-pill">Spool: <strong>${escapeHtml(fmtMB(b?.spoolUsedBytes))} / ${escapeHtml(fmtMB(b?.spoolMaxBytes))}</strong> (${clampPct(spoolPct)}%)</span>
      <span class="sys-meta-pill">Thư mục: <code>${escapeHtml(b?.spoolDir || '–')}</code></span>
      <span class="sys-meta-pill">Max/NVR: <strong>${escapeHtml(String(b?.maxPerNvr ?? 0))}</strong></span>
      <span class="sys-meta-pill">Low-RAM: <strong>${b?.lowRamMode ? 'Có' : 'Không'}</strong></span>
    </div>
    ${renderMeter(spoolPct)}
    <div class="table-wrap section-gap"><table class="reflow sys-table">
      <thead><tr><th>MID</th><th>Camera</th><th>Nguồn Host</th><th>Hãng</th><th>Kênh</th><th>Loại</th></tr></thead>
      <tbody data-testid="sys-bridge-mappings">${rows}</tbody>
    </table></div>
  </div>`;
}

function renderRescueHTML(r, err) {
  if (err) return `<div class="card" data-testid="sys-rescue-panel"><div class="card-title">Box Rescue</div><div class="msg err">Lỗi tải Box Rescue: ${escapeHtml(err.message)}</div></div>`;
  store.set('system.rescue', r);
  const peers = Array.isArray(r?.rescuePeers) ? r.rescuePeers : [];
  const rescued = Array.isArray(r?.rescuedCameras) ? r.rescuedCameras : [];
  const activeCount = peers.filter(p => p.enabled !== false).length;

  const peerCards = !peers.length
    ? '<p class="muted" style="margin:0;">Không có phiên cứu hộ nào đang kích hoạt (Chế độ chờ Standby).</p>'
    : `<div class="sys-peer-list">${peers.map(p => {
        const hosts = Array.isArray(p.match_hosts) ? p.match_hosts : [];
        const hostChips = hosts.length ? hosts.map(h => `<span class="chip">${escapeHtml(h)}</span>`).join('') : '<span class="muted">—</span>';
        const isActive = p.enabled !== false;
        return `<div class="sys-peer-card" data-testid="sys-rescue-peer">
          <div class="sys-peer-head">
            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
              <strong>${escapeHtml(p.name)}</strong>
              <span class="badge ${isActive ? 'badge-ok' : 'badge-warn'}">${isActive ? 'Đang cứu hộ (Active)' : 'Tạm dừng'}</span>
            </div>
            <button class="btn btn-danger btn-sm" type="button" data-rescue-deactivate="${escapeHtml(p.name)}" data-testid="sys-rescue-deactivate">Tắt Rescue</button>
          </div>
          <div class="sys-peer-grid">
            <div class="sys-peer-kv"><span class="muted">Interface</span><strong>${escapeHtml(p.iface || 'lan0')}</strong></div>
            <div class="sys-peer-kv"><span class="muted">Virtual IP (VIP)</span><strong class="mono">${escapeHtml(p.vip || '—')}</strong></div>
            <div class="sys-peer-kv"><span class="muted">Số camera cứu hộ</span><strong>${escapeHtml(String(p.camera_count ?? 0))} (offset ${escapeHtml(String(p.camera_offset ?? 0))})</strong></div>
          </div>
          <div class="sys-host-chips"><span class="muted" style="font-size:0.78rem;">Match Hosts:</span>${hostChips}</div>
        </div>`;
      }).join('')}</div>`;

  return `<div class="card" data-testid="sys-rescue-panel">
    <div class="sys-panel-head">
      <div><div class="card-title" style="margin:0;">Box Rescue (Zero-Idle Failover)</div>
        <p class="card-sub" style="margin:4px 0 0;">Tiếp quản VIP và camera dự phòng khi box đồng cấp gặp sự cố mà không tốn CPU ghi hình.</p></div>
      <div class="sys-panel-actions">
        <span class="badge ${activeCount > 0 ? 'badge-ok' : ''}" data-testid="sys-rescue-state">${activeCount > 0 ? `Đang hoạt động (${activeCount})` : 'Không hoạt động'}</span>
        <button class="btn btn-primary btn-sm" type="button" id="sys-rescue-activate-open" data-testid="sys-rescue-activate-open">+ Kích hoạt Rescue</button>
      </div>
    </div>
    <div class="sys-meta-strip">
      <span class="sys-meta-pill">Camera chính: <strong>${escapeHtml(String(r?.primaryCameras ?? 0))}</strong></span>
      <span class="sys-meta-pill">Camera đang cứu hộ: <strong>${escapeHtml(String(rescued.length))}</strong></span>
    </div>
    ${peerCards}
  </div>`;
}

function renderEventsHTML(st, cfg, err) {
  if (err) return `<div class="card" data-testid="sys-events-panel"><div class="card-title">Event Bus</div><div class="msg err">Lỗi tải Event Bus: ${escapeHtml(err.message)}</div></div>`;
  store.set('system.eventsStatus', st);
  eventsConfigCache = cfg || {};
  const lastAt = st?.last_event_at && !String(st.last_event_at).startsWith('0001') ? formatDateTime(st.last_event_at) : '—';
  const enabledVal = cfg?.Enabled ?? cfg?.enabled ?? st?.enabled ?? false;
  const mqttEnabled = cfg?.MQTTEnabled ?? cfg?.mqtt_enabled ?? st?.mqtt_enabled ?? false;
  const mqttSnap = cfg?.MQTTIncludeSnapshot ?? cfg?.mqtt_include_snapshot ?? st?.mqtt_include_snapshot ?? false;
  const hubEnabled = cfg?.HubPushEnabled ?? cfg?.hub_push_enabled ?? st?.hub_push_enabled ?? false;
  const tgEnabled = !!(st?.telegram_enabled ?? cfg?.TelegramEnabled ?? cfg?.telegram_enabled);
  const whEnabled = !!(st?.webhook_enabled ?? cfg?.WebhookEnabled ?? cfg?.webhook_enabled);
  const collectors = Array.isArray(st?.collectors) ? st.collectors : [];
  const connCols = collectors.filter(c => c.connected).length;
  const relayConn = Number(st?.mqtt_profiles_connected ?? 0);
  const relayTotal = Number(st?.mqtt_profiles_total ?? 0);
  const relayPillCls = relayConn > 0 ? 'badge-ok' : (relayTotal > 0 ? 'badge-warn' : '');
  const relayPillLabel = `MQTT Relay: ${relayConn}/${relayTotal} ${relayConn > 0 ? 'ON' : (relayTotal > 0 ? 'Chờ' : 'Tắt')}`;

  return `<div class="card" data-testid="sys-events-panel">
    <div class="sys-panel-head">
      <div><div class="card-title" style="margin:0;">Event Bus V2 (AI &amp; Alarm Telemetry — 10 Hãng)</div>
        <p class="card-sub" style="margin:4px 0 0;">Thu thập sự kiện thời gian thực từ mọi camera/NVR, đẩy lên SSE, MQTT Đa Broker, Hub, Telegram và Outbound Webhook.</p></div>
      <div class="sys-panel-actions">
        <span class="badge ${st?.enabled ? 'badge-ok' : 'badge-warn'}">${st?.enabled ? 'Bus Đang bật' : 'Bus Đang tắt'}</span>
        <span class="badge ${connCols > 0 ? 'badge-ok' : ''}" data-testid="sys-events-collectors">Collectors: ${escapeHtml(String(connCols))}/${escapeHtml(String(collectors.length))}</span>
        <span class="badge ${st?.mqtt_connected ? 'badge-ok' : ''}">${st?.mqtt_connected ? 'MQTT Đã kết nối' : 'MQTT Ngắt kết nối'}</span>
        <a class="badge sys-mqtt-relay-pill ${relayPillCls}" href="#events/mqtt" data-testid="sys-events-mqtt-relay" title="Mở Trạm trung chuyển MQTT Đa Broker">${escapeHtml(relayPillLabel)}</a>
        <span class="badge ${tgEnabled ? 'badge-ok' : ''}" data-testid="sys-events-telegram">Telegram: ${tgEnabled ? 'BẬT' : 'Tắt'}</span>
        <span class="badge ${whEnabled ? 'badge-ok' : ''}" data-testid="sys-events-webhook">Webhook: ${whEnabled ? 'BẬT' : 'Tắt'}</span>
        <button class="btn btn-secondary btn-sm" type="button" id="sys-events-poll-btn" data-testid="sys-events-poll">Quét sự kiện ngay</button>
        <a class="btn btn-secondary btn-sm" href="#events/mqtt" data-testid="sys-events-mqtt-open">Trạm MQTT ↗</a>
        <a class="btn btn-primary btn-sm" href="#events" data-testid="sys-events-open">Mở Trung tâm Sự kiện ↗</a>
      </div>
    </div>
    <div class="sys-ev-kpis">
      <div class="sys-ev-kpi"><div class="sys-ev-kpi-label">Tổng sự kiện</div><div class="sys-ev-kpi-val">${escapeHtml(String(st?.total_events ?? 0))}</div></div>
      <div class="sys-ev-kpi"><div class="sys-ev-kpi-label">MQTT đã đẩy</div><div class="sys-ev-kpi-val">${escapeHtml(String(st?.mqtt_published ?? 0))}</div></div>
      <div class="sys-ev-kpi"><div class="sys-ev-kpi-label">Hub / Telegram / Webhook</div><div class="sys-ev-kpi-val">${escapeHtml(String(st?.hub_pushed ?? 0))} / ${escapeHtml(String(st?.telegram_sent ?? 0))} / ${escapeHtml(String(st?.webhook_sent ?? 0))}</div></div>
      <div class="sys-ev-kpi"><div class="sys-ev-kpi-label">Lưu giữ / Sự kiện gần nhất</div><div class="sys-ev-kpi-val" style="font-size:0.82rem;">${escapeHtml(String(st?.retained_count ?? 0))} · ${escapeHtml(lastAt)}</div></div>
    </div>
    <form id="sys-events-config-form" data-testid="sys-events-config-form">
      <div class="sys-form-toggles">
        <label class="checkbox-row compact"><input type="checkbox" id="ev-cfg-enabled"${enabledVal ? ' checked' : ''}> Bật Event Bus</label>
        <label class="checkbox-row compact"><input type="checkbox" id="ev-cfg-mqtt-enabled"${mqttEnabled ? ' checked' : ''}> Bật MQTT Publish</label>
        <label class="checkbox-row compact"><input type="checkbox" id="ev-cfg-mqtt-snap"${mqttSnap ? ' checked' : ''}> Đính kèm ảnh Snapshot</label>
        <label class="checkbox-row compact"><input type="checkbox" id="ev-cfg-hub-enabled"${hubEnabled ? ' checked' : ''}> Bật đẩy lên Hub</label>
      </div>
      <div class="sys-form-grid">
        <div class="field field-sm"><label for="ev-cfg-box-id">Box ID</label><input id="ev-cfg-box-id" value="${escapeHtml(cfg?.BoxID || cfg?.box_id || st?.box_id || '')}"></div>
        <div class="field field-sm"><label for="ev-cfg-poll-sec">Chu kỳ quét (giây)</label><input id="ev-cfg-poll-sec" type="number" min="1" max="300" value="${escapeHtml(String(cfg?.PollIntervalSeconds ?? cfg?.poll_interval_seconds ?? st?.poll_interval_seconds ?? 2))}"></div>
        <div class="field field-sm"><label for="ev-cfg-mqtt-host">MQTT Broker Host</label><input id="ev-cfg-mqtt-host" value="${escapeHtml(cfg?.MQTTBrokerHost || cfg?.mqtt_broker_host || '127.0.0.1')}"></div>
        <div class="field field-sm"><label for="ev-cfg-mqtt-port">MQTT Broker Port</label><input id="ev-cfg-mqtt-port" type="number" min="1" max="65535" value="${escapeHtml(String(cfg?.MQTTBrokerPort ?? cfg?.mqtt_broker_port ?? 12369))}"></div>
        <div class="field field-sm"><label for="ev-cfg-mqtt-topic">MQTT Topic Prefix</label><input id="ev-cfg-mqtt-topic" value="${escapeHtml(cfg?.MQTTTopicPrefix || cfg?.mqtt_topic_prefix || st?.mqtt_topic_prefix || 'kspcam/events')}"></div>
        <div class="field field-sm"><label for="ev-cfg-max-retained">Số sự kiện lưu tối đa</label><input id="ev-cfg-max-retained" type="number" min="10" max="5000" value="${escapeHtml(String(cfg?.MaxRetainedEvents ?? cfg?.max_retained_events ?? 200))}"></div>
        <div class="field field-sm"><label for="ev-cfg-hub-url">Hub URL</label><input id="ev-cfg-hub-url" placeholder="https://hub.example/events" value="${escapeHtml(cfg?.HubURL || cfg?.hub_url || st?.hub_url || '')}"></div>
      </div>
      <div class="sys-form-footer">
        <span class="muted" style="font-size:0.78rem;">Broker: <code>${escapeHtml(st?.mqtt_broker || '127.0.0.1:12369')}</code> · Cấu hình Telegram &amp; Webhook chi tiết tại <a href="#events">tab Sự kiện</a>.</span>
        <button class="btn btn-primary btn-sm" type="submit" id="sys-events-save-btn" data-testid="sys-events-save">Lưu cấu hình Event Bus</button>
      </div>
    </form>
  </div>`;
}

function renderProxyHTML(p, err) {
  if (err) return `<div class="card" data-testid="sys-proxy-panel"><div class="card-title">Outbound Proxy</div><div class="msg err">Lỗi tải cấu hình Outbound Proxy: ${escapeHtml(err.message)}</div></div>`;
  proxyConfigCache = p || {};
  const enabledVal = !!p?.enabled;
  const strictVal = p?.strict !== false;
  const urlVal = p?.url || '';
  const noProxyVal = p?.noProxy ?? '127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,::1,localhost';
  const pwHint = p?.hasPassword
    ? 'Mật khẩu proxy đã mã hóa AES-256-GCM. Giữ nguyên <code>***</code> để bảo toàn mật khẩu cũ khi lưu hoặc kiểm tra.'
    : 'Hỗ trợ <code>http://</code>, <code>https://</code> (HTTP CONNECT) và <code>socks5://</code>, <code>socks5h://</code>.';

  return `<div class="card" data-testid="sys-proxy-panel">
    <div class="sys-panel-head">
      <div><div class="card-title" style="margin:0;">Outbound Proxy (HTTP CONNECT / SOCKS5)</div>
        <p class="card-sub" style="margin:4px 0 0;">Định tuyến lưu lượng kết nối tới camera/NVR từ xa (DDNS/WAN) qua proxy, tự động bỏ qua mạng LAN theo No-Proxy.</p></div>
      <div class="sys-panel-actions">
        <span class="badge ${enabledVal ? 'badge-ok' : 'badge-warn'}" data-testid="sys-proxy-state">${enabledVal ? 'Đang bật' : 'Đã tắt'}</span>
        <button class="btn btn-secondary btn-sm" type="button" id="sys-proxy-test-btn" data-testid="sys-proxy-test">Kiểm tra Proxy</button>
      </div>
    </div>
    <form id="sys-proxy-config-form" data-testid="sys-proxy-config-form">
      <div class="sys-form-toggles">
        <label class="checkbox-row compact"><input type="checkbox" id="proxy-cfg-enabled" data-testid="sys-proxy-enabled"${enabledVal ? ' checked' : ''}> Bật Outbound Proxy toàn cục</label>
        <label class="checkbox-row compact"><input type="checkbox" id="proxy-cfg-strict" data-testid="sys-proxy-strict"${strictVal ? ' checked' : ''}> Fail-closed (Strict — không quay về IP trực tiếp khi proxy lỗi)</label>
      </div>
      <div class="sys-form-grid">
        <div class="field field-sm"><label for="proxy-cfg-url">Proxy URL</label><input id="proxy-cfg-url" data-testid="sys-proxy-url" autocomplete="off" placeholder="http://user:pass@proxy.example:50011" value="${escapeHtml(urlVal)}"></div>
        <div class="field field-sm"><label for="proxy-cfg-noproxy">No-Proxy (CIDR / tên miền / *)</label><input id="proxy-cfg-noproxy" data-testid="sys-proxy-noproxy" placeholder="127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,::1,localhost" value="${escapeHtml(noProxyVal)}"></div>
      </div>
      <div class="msg" id="sys-proxy-test-msg" data-testid="sys-proxy-test-msg"></div>
      <div class="sys-form-footer">
        <span class="muted" style="font-size:0.78rem;">${pwHint}</span>
        <button class="btn btn-primary btn-sm" type="submit" id="sys-proxy-save-btn" data-testid="sys-proxy-save">Lưu cấu hình Proxy</button>
      </div>
    </form>
  </div>`;
}

export async function renderSystemView(btn) {
  if (!isAdmin()) return;
  if (btn) btn.disabled = true;
  const opsHost = byId('system-ops-host');
  try {
    const [metricsRes, bridgeRes, rescueRes, evStatusRes, evCfgRes, proxyRes] = await Promise.allSettled([
      api.get('api/system/metrics'), api.get('api/v1/bridge/status'),
      api.get('api/rescue/status'), api.get('api/events/status'), api.get('api/events/config'),
      api.get('api/settings/proxy'),
    ]);
    renderMetricsPanel(metricsRes.value, metricsRes.reason);
    if (opsHost) {
      const evErr = evStatusRes.reason || evCfgRes.reason || null;
      opsHost.innerHTML = `<div class="sys-stack">
        ${renderProxyHTML(proxyRes.value, proxyRes.reason)}
        ${renderBridgeHTML(bridgeRes.value, bridgeRes.reason)}
        ${renderRescueHTML(rescueRes.value, rescueRes.reason)}
        ${renderEventsHTML(evStatusRes.value, evCfgRes.value, evErr)}
      </div>`;
    }
  } finally {
    if (btn) btn.disabled = false;
  }
}

async function handleRescueActivateSubmit(ev) {
  ev.preventDefault();
  const msgEl = byId('rescue-activate-msg');
  const btn = byId('rescue-activate-submit');
  const setErr = txt => { if (msgEl) { msgEl.className = 'msg err'; msgEl.textContent = txt; } };
  if (msgEl) { msgEl.className = 'msg'; msgEl.textContent = ''; }

  const peerName = (byId('rescue-peer-name')?.value || '').trim();
  const iface = (byId('rescue-iface')?.value || 'lan0').trim() || 'lan0';
  const vip = (byId('rescue-vip')?.value || '').trim();
  const cameraOffset = parseInt(byId('rescue-camera-offset')?.value, 10) || 0;
  const matchHosts = (byId('rescue-match-hosts')?.value || '').split(',').map(s => s.trim()).filter(Boolean);
  const rawMonitors = (byId('rescue-monitors-json')?.value || '').trim();
  if (!peerName || !rawMonitors) return setErr('Cần nhập peerName và monitorsJson.');

  let monitorsJson;
  try { monitorsJson = JSON.parse(rawMonitors); }
  catch (_) { return setErr('monitorsJson không đúng cú pháp JSON.'); }

  setBusy(btn, true, 'Đang kích hoạt...');
  try {
    await api.post('api/rescue/activate', { peerName, iface, vip, matchHosts, cameraOffset, monitorsJson });
    showToast(`Đã kích hoạt Box Rescue cho ${peerName}.`, 'ok');
    closeSheetModal(byId('rescue-activate-dialog'));
    await renderSystemView();
  } catch (err) {
    setErr('Lỗi kích hoạt: ' + err.message);
    showToast('Lỗi kích hoạt Rescue: ' + err.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function handleEventsConfigSubmit(form) {
  const btn = form.querySelector('#sys-events-save-btn');
  setBusy(btn, true, 'Đang lưu...');
  const payload = {
    ...eventsConfigCache,
    Enabled: !!form.querySelector('#ev-cfg-enabled')?.checked,
    BoxID: (form.querySelector('#ev-cfg-box-id')?.value || '').trim(),
    PollIntervalSeconds: parseInt(form.querySelector('#ev-cfg-poll-sec')?.value, 10) || 2,
    MQTTEnabled: !!form.querySelector('#ev-cfg-mqtt-enabled')?.checked,
    MQTTBrokerHost: (form.querySelector('#ev-cfg-mqtt-host')?.value || '').trim() || '127.0.0.1',
    MQTTBrokerPort: parseInt(form.querySelector('#ev-cfg-mqtt-port')?.value, 10) || 12369,
    MQTTTopicPrefix: (form.querySelector('#ev-cfg-mqtt-topic')?.value || '').trim() || 'kspcam/events',
    MQTTIncludeSnapshot: !!form.querySelector('#ev-cfg-mqtt-snap')?.checked,
    HubPushEnabled: !!form.querySelector('#ev-cfg-hub-enabled')?.checked,
    HubURL: (form.querySelector('#ev-cfg-hub-url')?.value || '').trim(),
    MaxRetainedEvents: parseInt(form.querySelector('#ev-cfg-max-retained')?.value, 10) || 200,
    // Keep secret fields empty so backend preserves existing encrypted secrets.
    MQTTPassword: '',
    HubSecret: '',
    TelegramBotToken: '',
    WebhookSecret: '',
  };
  delete payload.telegram_bot_token_set;
  delete payload.webhook_secret_set;
  delete payload.hub_secret_set;
  delete payload.mqtt_password_set;
  try {
    await api.post('api/events/config', payload);
    showToast('Đã lưu cấu hình Event Bus.', 'ok');
    await renderSystemView();
  } catch (err) {
    showToast('Lỗi lưu cấu hình Event Bus: ' + err.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function handleProxyConfigSubmit(form) {
  const btn = form.querySelector('#sys-proxy-save-btn');
  const msgEl = form.querySelector('#sys-proxy-test-msg');
  if (msgEl) { msgEl.textContent = ''; msgEl.className = 'msg'; }
  setBusy(btn, true, 'Đang lưu...');
  const payload = {
    enabled: !!form.querySelector('#proxy-cfg-enabled')?.checked,
    url: (form.querySelector('#proxy-cfg-url')?.value || '').trim(),
    noProxy: (form.querySelector('#proxy-cfg-noproxy')?.value || '').trim(),
    strict: !!form.querySelector('#proxy-cfg-strict')?.checked,
  };
  try {
    await api.post('api/settings/proxy', payload);
    showToast('Đã lưu cấu hình Outbound Proxy.', 'ok');
    await renderSystemView();
  } catch (err) {
    if (msgEl) { msgEl.className = 'msg err'; msgEl.textContent = 'Lỗi lưu cấu hình: ' + err.message; }
    showToast('Lỗi lưu cấu hình Proxy: ' + err.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function handleProxyTestClick(testBtn) {
  const urlVal = (byId('proxy-cfg-url')?.value || '').trim() || (proxyConfigCache.url || '');
  const msgEl = byId('sys-proxy-test-msg');
  if (msgEl) { msgEl.textContent = ''; msgEl.className = 'msg'; }
  setBusy(testBtn, true, 'Đang kiểm tra...');
  try {
    const res = await api.post('api/proxy/test', { proxy: urlVal });
    if (res?.ok) {
      const detail = res.egressIp ? `IP thoát: ${res.egressIp}` : `Đích: ${res.target || 'OK'}`;
      if (msgEl) { msgEl.className = 'msg ok'; msgEl.textContent = `Proxy OK (${res.elapsedMs ?? 0}ms) · ${detail}`; }
      showToast(`Proxy hoạt động tốt (${res.elapsedMs ?? 0}ms, ${detail}).`, 'ok');
    } else {
      const errTxt = res?.error || 'Không kết nối được proxy';
      if (msgEl) { msgEl.className = 'msg err'; msgEl.textContent = `Lỗi proxy: ${errTxt}`; }
      showToast('Kiểm tra proxy thất bại: ' + errTxt, 'err');
    }
  } catch (err) {
    if (msgEl) { msgEl.className = 'msg err'; msgEl.textContent = 'Lỗi kiểm tra proxy: ' + err.message; }
    showToast('Lỗi kiểm tra proxy: ' + err.message, 'err');
  } finally {
    setBusy(testBtn, false);
  }
}

async function handleOpsHostClick(ev) {
  const proxyTestBtn = ev.target.closest('#sys-proxy-test-btn');
  if (proxyTestBtn) {
    await handleProxyTestClick(proxyTestBtn);
    return;
  }
  const flushBtn = ev.target.closest('#sys-bridge-flush-btn');
  if (flushBtn) {
    setBusy(flushBtn, true, 'Đang xóa...');
    try { await api.post('api/v1/bridge/flush-cache', {}); showToast('Đã xóa bộ đệm NVR Bridge.', 'ok'); await renderSystemView(); }
    catch (err) { showToast('Lỗi xóa bộ đệm: ' + err.message, 'err'); }
    finally { setBusy(flushBtn, false); }
    return;
  }
  if (ev.target.closest('#sys-rescue-activate-open')) {
    byId('rescue-activate-form')?.reset();
    const msgEl = byId('rescue-activate-msg');
    if (msgEl) { msgEl.className = 'msg'; msgEl.textContent = ''; }
    openSheetModal(byId('rescue-activate-dialog'), { size: 'wide', mobileSheet: true });
    return;
  }
  const deactBtn = ev.target.closest('[data-rescue-deactivate]');
  if (deactBtn) {
    const peerName = deactBtn.dataset.rescueDeactivate;
    if (!(await showConfirm('Tắt Box Rescue', `Tắt chế độ cứu hộ cho box "${peerName}" và gỡ VIP?`, { okLabel: 'Tắt Rescue', danger: true }))) return;
    setBusy(deactBtn, true, 'Đang tắt...');
    try { await api.post('api/rescue/deactivate', { peerName }); showToast(`Đã tắt Box Rescue cho ${peerName}.`, 'ok'); await renderSystemView(); }
    catch (err) { showToast('Lỗi tắt Rescue: ' + err.message, 'err'); setBusy(deactBtn, false); }
    return;
  }
  const pollBtn = ev.target.closest('#sys-events-poll-btn');
  if (pollBtn) {
    setBusy(pollBtn, true, 'Đang quét...');
    try { const res = await api.post('api/events/poll', {}); showToast(`Đã quét sự kiện (${res?.emitted ?? 0} sự kiện mới).`, 'ok'); await renderSystemView(); }
    catch (err) { showToast('Lỗi quét sự kiện: ' + err.message, 'err'); }
    finally { setBusy(pollBtn, false); }
  }
}

export function initSystemView() {
  if (bound) return;
  bound = true;
  byId('system-refresh-btn')?.addEventListener('click', ev => renderSystemView(ev.currentTarget));
  const opsHost = byId('system-ops-host');
  opsHost?.addEventListener('click', handleOpsHostClick);
  opsHost?.addEventListener('submit', ev => {
    const proxyForm = ev.target.closest('#sys-proxy-config-form');
    if (proxyForm) {
      ev.preventDefault();
      handleProxyConfigSubmit(proxyForm);
      return;
    }
    const form = ev.target.closest('#sys-events-config-form');
    if (!form) return;
    ev.preventDefault();
    handleEventsConfigSubmit(form);
  });
  byId('rescue-activate-close')?.addEventListener('click', () => closeSheetModal(byId('rescue-activate-dialog')));
  byId('rescue-activate-cancel')?.addEventListener('click', () => closeSheetModal(byId('rescue-activate-dialog')));
  byId('rescue-activate-form')?.addEventListener('submit', handleRescueActivateSubmit);
}
