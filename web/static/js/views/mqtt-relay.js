/**
 * Multi-Broker MQTT Relay Console ("Trạm trung chuyển MQTT Đa Broker").
 *
 * Mounted lazily inside `#events` -> sub-tab "Trạm MQTT (Relay)" (`#ev-mqtt-panel`).
 * Communicates strictly with `/api/mqtt/*`:
 * - GET  /api/mqtt/profiles
 * - POST /api/mqtt/config
 * - POST /api/mqtt/profiles
 * - DELETE /api/mqtt/profiles?id=<id>
 * - POST /api/mqtt/test
 * - POST /api/mqtt/preview
 * - POST /api/mqtt/profiles/reconnect
 * - POST /api/mqtt/profiles/flush-spool
 * - GET  /api/mqtt/recent?profile_id=<id>&limit=30
 */
import { api } from '../core/api.js';
import { escapeHtml, formatDateTime, foldVietnamese, setBusy, showConfirm } from '../core/dom.js';
import { VENDORS } from '../core/vendors.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { showToast } from '../components/toast.js';

const $ = id => document.getElementById(id);

const ROUTE_EVENT_TYPES = [
  { id: 'human', label: 'Người', icon: '🚶' },
  { id: 'vehicle', label: 'Xe cộ', icon: '🚗' },
  { id: 'intrusion', label: 'Xâm nhập', icon: '🚧' },
  { id: 'line_cross', label: 'Vượt rào', icon: '⚡' },
  { id: 'region_enter', label: 'Vào vùng', icon: '↘' },
  { id: 'region_exit', label: 'Rời vùng', icon: '↗' },
  { id: 'motion', label: 'Chuyển động', icon: '〰' },
  { id: 'face', label: 'Khuôn mặt', icon: '👤' },
  { id: 'lpr', label: 'Biển số', icon: '🚘' },
  { id: 'tamper', label: 'Che ống kính', icon: '🛡️' },
  { id: 'io_alarm', label: 'Báo động I/O', icon: '🚨' },
  { id: 'videoloss', label: 'Mất hình', icon: '📵' },
  { id: 'camera_offline', label: 'Offline', icon: '🔴' },
  { id: 'camera_online', label: 'Online lại', icon: '🟢' },
  { id: 'disk_error', label: 'Lỗi lưu trữ', icon: '⚠️' },
];

const ROUTE_STATES = [
  { id: 'start', label: 'Bắt đầu (start)' },
  { id: 'end', label: 'Kết thúc (end)' },
  { id: 'pulse', label: 'Tức thời (pulse)' },
];

const ALLOWED_COMMAND_ACTIONS = [
  { id: 'status', label: 'status — Trạng thái hộp & bộ thu' },
  { id: 'poll_now', label: 'poll_now — Quét sự kiện tức thì' },
  { id: 'snapshot', label: 'snapshot — Chụp ảnh camera theo yêu cầu' },
  { id: 'deterrence_trigger', label: 'deterrence_trigger — Kích hoạt đèn/còi răn đe' },
  { id: 'defense_arm', label: 'defense_arm — Bật/tắt chế độ phòng vệ' },
  { id: 'ptz_preset', label: 'ptz_preset — Gọi điểm nhớ PTZ' },
];

const AUTH_MODE_LABELS = {
  none: 'Không xác thực',
  standard: 'User / Pass',
  client_id_prefix: 'Client ID Prefix',
  dc_otp: 'DC OTP',
};

const PAYLOAD_PRESET_LABELS = {
  industrial_flat: 'Industrial Flat',
  kspcam_v2: 'kspcam V2',
  custom_template: 'Template tùy chỉnh',
};

const QUICK_PRESETS = {
  inut_industrial_wss: {
    label: '+ iNut Go Industrial (6.20 WSS — Khuyên dùng)',
    badge: 'Khuyên dùng',
    defaults: () => ({
      id: '',
      name: 'iNut Go Industrial (6.20 WSS)',
      enabled: true,
      preset: 'inut_industrial',
      broker_url: 'wss://qthang6-20-red2023.a.inut.vn/mqtt',
      auth_mode: 'client_id_prefix',
      client_id_prefix: '',
      client_id: '',
      username: '',
      password: '',
      station_name: '',
      api_secret: '',
      tls_insecure_skip_verify: false,
      tls_ca_file: '',
      use_proxy: 'never',
      keepalive_sec: 25,
      ping_timeout_sec: 8,
      write_timeout_sec: 5,
      connect_timeout_sec: 5,
      qos: 1,
      retain: false,
      lwt_enabled: true,
      status_topic: '',
      heartbeat_interval_sec: 60,
      topic_prefix: 'inut/cam',
      topic_template: '{prefix}/{site}/{box_id}/{device_id}/{canonical_type}',
      payload_preset: 'industrial_flat',
      custom_template: '',
      emit_scalar_state: true,
      snapshot_policy: 'url_only',
      public_base_url: '',
      max_snapshot_kb: 32,
      ram_queue_size: 128,
      spool_enabled: true,
      spool_max_kb: 2048,
      spool_ttl_sec: 900,
      drain_rate_per_sec: 10,
      publish_inventory: false,
      routes: [],
      commands: { enabled: false, topic_prefix: '', allowed_actions: [], hmac_secret: '', max_age_sec: 60 },
    }),
  },
  inut_industrial_tcp: {
    label: '+ iNut Go Industrial (6.20 TCP :55620)',
    badge: 'FRPC TCP',
    defaults: () => ({
      id: '',
      name: 'iNut Go Industrial (6.20 TCP :55620)',
      enabled: true,
      preset: 'inut_industrial',
      broker_url: 'tcp://a.inut.vn:55620',
      auth_mode: 'client_id_prefix',
      client_id_prefix: '',
      client_id: '',
      username: '',
      password: '',
      station_name: '',
      api_secret: '',
      tls_insecure_skip_verify: false,
      tls_ca_file: '',
      use_proxy: 'never',
      keepalive_sec: 25,
      ping_timeout_sec: 8,
      write_timeout_sec: 5,
      connect_timeout_sec: 5,
      qos: 1,
      retain: false,
      lwt_enabled: true,
      status_topic: '',
      heartbeat_interval_sec: 60,
      topic_prefix: 'inut/cam',
      topic_template: '{prefix}/{site}/{box_id}/{device_id}/{canonical_type}',
      payload_preset: 'industrial_flat',
      custom_template: '',
      emit_scalar_state: true,
      snapshot_policy: 'url_only',
      public_base_url: '',
      max_snapshot_kb: 32,
      ram_queue_size: 128,
      spool_enabled: true,
      spool_max_kb: 2048,
      spool_ttl_sec: 900,
      drain_rate_per_sec: 10,
      publish_inventory: false,
      routes: [],
      commands: { enabled: false, topic_prefix: '', allowed_actions: [], hmac_secret: '', max_age_sec: 60 },
    }),
  },
  local_redbida: {
    label: '+ Local RedBida / FUXA (127.0.0.1:12369)',
    badge: 'LAN',
    defaults: () => ({
      id: '',
      name: 'Local RedBida / FUXA',
      enabled: true,
      preset: 'local_redbida',
      broker_url: 'tcp://127.0.0.1:12369',
      auth_mode: 'none',
      client_id_prefix: '',
      client_id: '',
      username: '',
      password: '',
      station_name: '',
      api_secret: '',
      tls_insecure_skip_verify: false,
      tls_ca_file: '',
      use_proxy: 'never',
      keepalive_sec: 25,
      ping_timeout_sec: 8,
      write_timeout_sec: 5,
      connect_timeout_sec: 5,
      qos: 0,
      retain: false,
      lwt_enabled: false,
      status_topic: '',
      heartbeat_interval_sec: 60,
      topic_prefix: 'kspcam/events',
      topic_template: '{prefix}/{box_id}/{device_id}/ch{channel}/{event_type}',
      payload_preset: 'kspcam_v2',
      custom_template: '',
      emit_scalar_state: false,
      snapshot_policy: 'url_only',
      public_base_url: '',
      max_snapshot_kb: 32,
      ram_queue_size: 128,
      spool_enabled: false,
      spool_max_kb: 2048,
      spool_ttl_sec: 900,
      drain_rate_per_sec: 10,
      publish_inventory: false,
      routes: [],
      commands: { enabled: false, topic_prefix: '', allowed_actions: [], hmac_secret: '', max_age_sec: 60 },
    }),
  },
  custom: {
    label: '+ Broker tùy chỉnh (EMQX / Mosquitto / SCADA)',
    badge: 'Tùy chỉnh',
    defaults: () => ({
      id: '',
      name: 'Broker SCADA / Cloud',
      enabled: true,
      preset: 'custom',
      broker_url: 'ssl://mqtt.example.com:8883',
      auth_mode: 'standard',
      client_id_prefix: '',
      client_id: '',
      username: '',
      password: '',
      station_name: '',
      api_secret: '',
      tls_insecure_skip_verify: false,
      tls_ca_file: '',
      use_proxy: 'never',
      keepalive_sec: 25,
      ping_timeout_sec: 8,
      write_timeout_sec: 5,
      connect_timeout_sec: 5,
      qos: 1,
      retain: false,
      lwt_enabled: true,
      status_topic: '',
      heartbeat_interval_sec: 60,
      topic_prefix: 'inut/cam',
      topic_template: '{prefix}/{site}/{box_id}/{device_id}/{canonical_type}',
      payload_preset: 'industrial_flat',
      custom_template: '',
      emit_scalar_state: true,
      snapshot_policy: 'url_only',
      public_base_url: '',
      max_snapshot_kb: 32,
      ram_queue_size: 128,
      spool_enabled: true,
      spool_max_kb: 2048,
      spool_ttl_sec: 900,
      drain_rate_per_sec: 10,
      publish_inventory: false,
      routes: [],
      commands: { enabled: false, topic_prefix: '', allowed_actions: [], hmac_secret: '', max_age_sec: 60 },
    }),
  },
};

/* ---------- State ---------- */

let initialized = false;
let panelVisible = false;
let summaryCallback = null;
let relayConfig = { enabled: false, site: '', spool_dir: '/var/lib/kspcam/mqtt-spool', profiles: [] };
let cardTestResults = new Map(); // profileId -> test response object
let inspectorProfileId = '';
let inspectorMessages = [];
let inspectorLoaded = false;

// Modal editing state
let editorState = {
  isNew: true,
  originalId: '',
  preset: 'custom',
  secretFlags: {
    password_set: false,
    client_id_prefix_set: false,
    api_secret_set: false,
    hmac_secret_set: false,
  },
  routes: [],
  previewTimer: null,
};

/* ---------- Helpers ---------- */

function clampInt(val, min, max, fallback) {
  const n = parseInt(val, 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function slugifyId(raw) {
  const clean = foldVietnamese(String(raw || ''))
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .slice(0, 32);
  return clean || `broker_${Date.now().toString(36).slice(-4)}`;
}

function parseCsvList(raw) {
  return String(raw || '')
    .split(',')
    .map(s => s.trim())
    .filter(Boolean);
}

function parseIntList(raw) {
  return parseCsvList(raw)
    .map(s => parseInt(s, 10))
    .filter(n => Number.isFinite(n) && n >= 0);
}

function detectTransportInfo(brokerUrl) {
  const u = String(brokerUrl || '').trim().toLowerCase();
  if (u.startsWith('wss://')) return { scheme: 'wss', label: 'WSS TLS', isTls: true, tone: 'ok' };
  if (u.startsWith('ws://')) return { scheme: 'ws', label: 'WS', isTls: false, tone: 'info' };
  if (u.startsWith('ssl://') || u.startsWith('tls://') || u.startsWith('mqtts://')) {
    return { scheme: 'ssl', label: 'SSL / TLS', isTls: true, tone: 'ok' };
  }
  return { scheme: 'tcp', label: 'TCP', isTls: false, tone: 'info' };
}

function detectBrokerHint(brokerUrl) {
  const raw = String(brokerUrl || '').trim();
  const low = raw.toLowerCase();
  if (!low) return null;
  const isFrpcPlainPort = /:55620(\b|\/|$)/.test(low) || /:1993(\b|\/|$)/.test(low);
  if (isFrpcPlainPort && (low.startsWith('ssl://') || low.startsWith('tls://') || low.startsWith('mqtts://'))) {
    return {
      tone: 'err',
      text: 'Cảnh báo: Cổng :55620 / :1993 là TCP thuần — KHÔNG bật TLS/SSL trên cổng này (broker sẽ khóa IP tạm thời). Hãy đổi sang tcp:// hoặc dùng wss://.../mqtt.',
    };
  }
  if (isFrpcPlainPort) {
    return {
      tone: 'warn',
      text: 'TCP thuần qua FRPC — không bật TLS trên cổng này.',
    };
  }
  if (low.startsWith('wss://')) {
    return {
      tone: 'ok',
      text: 'Kết nối WebSocket qua TLS (WSS) — mã hóa an toàn trên Internet, khuyến nghị cho iNut Go Industrial 6.20.',
    };
  }
  if (low.includes('127.0.0.1:12369') || low.includes('localhost:12369')) {
    return {
      tone: 'info',
      text: 'Broker nội bộ LAN/Loopback — kênh sự kiện tách biệt hoàn toàn với RPC /private/* của RedBida.',
    };
  }
  return null;
}

function formatJsonPretty(raw) {
  if (raw == null || raw === '') return '';
  if (typeof raw === 'object') {
    try { return JSON.stringify(raw, null, 2); } catch (_) { return String(raw); }
  }
  const s = String(raw);
  try {
    return JSON.stringify(JSON.parse(s), null, 2);
  } catch (_) {
    return s;
  }
}

function formatBytesCompact(bytes) {
  const n = Number(bytes || 0);
  if (n >= 1024) return `${(n / 1024).toFixed(2)} KB (${n} B)`;
  return `${n} B`;
}

function computeSummary() {
  const profiles = Array.isArray(relayConfig.profiles) ? relayConfig.profiles : [];
  const total = profiles.length;
  const connected = profiles.filter(p => p.enabled && (p.status?.connected || p.status?.state === 'connected')).length;
  return { enabled: !!relayConfig.enabled, connected, total };
}

function notifySummary() {
  if (typeof summaryCallback === 'function') {
    try { summaryCallback(computeSummary()); } catch (_) {}
  }
}

function sanitizeProfileForSave(p) {
  const cmds = p.commands || {};
  const cleanRoutes = Array.isArray(p.routes)
    ? p.routes.map(r => ({
        name: String(r.name || '').trim(),
        enabled: r.enabled !== false,
        event_types: Array.isArray(r.event_types) ? r.event_types : [],
        states: Array.isArray(r.states) ? r.states : [],
        vendors: Array.isArray(r.vendors) ? r.vendors : [],
        device_ids: Array.isArray(r.device_ids) ? r.device_ids : [],
        tags: Array.isArray(r.tags) ? r.tags : [],
        channels: Array.isArray(r.channels) ? r.channels : [],
        cooldown_sec: clampInt(r.cooldown_sec, 0, 3600, 0),
        max_per_min: clampInt(r.max_per_min, 0, 6000, 0),
        topic_override: String(r.topic_override || '').trim(),
        payload_preset_override: String(r.payload_preset_override || '').trim(),
      }))
    : [];

  return {
    id: String(p.id || '').trim() || slugifyId(p.name),
    name: String(p.name || '').trim(),
    enabled: !!p.enabled,
    preset: String(p.preset || 'custom').trim() || 'custom',
    broker_url: String(p.broker_url || '').trim(),
    auth_mode: String(p.auth_mode || 'none').trim() || 'none',
    client_id_prefix: String(p.client_id_prefix || ''),
    client_id: String(p.client_id || '').trim(),
    username: String(p.username || '').trim(),
    password: String(p.password || ''),
    station_name: String(p.station_name || '').trim(),
    api_secret: String(p.api_secret || ''),
    tls_insecure_skip_verify: !!p.tls_insecure_skip_verify,
    tls_ca_file: String(p.tls_ca_file || '').trim(),
    use_proxy: String(p.use_proxy || 'never').trim() || 'never',
    keepalive_sec: clampInt(p.keepalive_sec, 10, 300, 25),
    ping_timeout_sec: clampInt(p.ping_timeout_sec, 2, 60, 8),
    write_timeout_sec: clampInt(p.write_timeout_sec, 2, 30, 5),
    connect_timeout_sec: clampInt(p.connect_timeout_sec, 2, 30, 5),
    qos: clampInt(p.qos, 0, 1, 1),
    retain: !!p.retain,
    lwt_enabled: !!p.lwt_enabled,
    status_topic: String(p.status_topic || '').trim(),
    heartbeat_interval_sec: Number(p.heartbeat_interval_sec) < 0 ? -1 : clampInt(p.heartbeat_interval_sec, 10, 3600, 60),
    topic_prefix: String(p.topic_prefix || '').trim(),
    topic_template: String(p.topic_template || '').trim(),
    payload_preset: String(p.payload_preset || 'industrial_flat').trim() || 'industrial_flat',
    custom_template: String(p.custom_template || ''),
    emit_scalar_state: !!p.emit_scalar_state,
    snapshot_policy: String(p.snapshot_policy || 'url_only').trim() || 'url_only',
    public_base_url: String(p.public_base_url || '').trim(),
    max_snapshot_kb: clampInt(p.max_snapshot_kb, 1, 64, 32),
    ram_queue_size: clampInt(p.ram_queue_size, 16, 2048, 128),
    spool_enabled: !!p.spool_enabled,
    spool_max_kb: clampInt(p.spool_max_kb, 64, 8192, 2048),
    spool_ttl_sec: clampInt(p.spool_ttl_sec, 60, 86400, 900),
    drain_rate_per_sec: clampInt(p.drain_rate_per_sec, 1, 100, 10),
    publish_inventory: !!p.publish_inventory,
    routes: cleanRoutes,
    commands: {
      enabled: !!cmds.enabled,
      topic_prefix: String(cmds.topic_prefix || '').trim(),
      allowed_actions: Array.isArray(cmds.allowed_actions) ? cmds.allowed_actions : [],
      hmac_secret: String(cmds.hmac_secret || ''),
      max_age_sec: clampInt(cmds.max_age_sec, 5, 600, 60),
    },
  };
}

/* ---------- Rendering: Main Console ---------- */

function renderTestResultBannerHtml(res, dismissProfileId = '') {
  if (!res) return '';
  const closeBtn = dismissProfileId
    ? `<button type="button" class="btn-icon btn-ghost mqtt-test-close" data-mqtt-action="dismiss-test" data-profile-id="${escapeHtml(dismissProfileId)}" aria-label="Đóng kết quả test">✕</button>`
    : '';
  if (res.ok === false || res.error) {
    return `<div class="mqtt-test-banner is-err" data-testid="mqtt-test-banner">
      <div class="mqtt-test-banner-head">
        <strong>❌ Test kết nối thất bại</strong>
        ${closeBtn}
      </div>
      <div class="mqtt-test-err-body">${escapeHtml(res.error || 'Không thể kết nối tới broker')}</div>
    </div>`;
  }
  const bytes = Number(res.payload_bytes ?? 0);
  const wanWarn = bytes > 2048;
  const previewStr = formatJsonPretty(res.payload_preview);
  return `<div class="mqtt-test-banner is-ok" data-testid="mqtt-test-banner">
    <div class="mqtt-test-banner-head">
      <strong>✅ Kết nối &amp; bắn tin thử thành công</strong>
      <div class="mqtt-test-metrics">
        <span class="badge ok">Connect: ${escapeHtml(String(res.connect_ms ?? 0))} ms</span>
        <span class="badge ok">Publish: ${escapeHtml(String(res.publish_ms ?? 0))} ms</span>
        <span class="badge ${wanWarn ? 'warn' : 'info'}">${escapeHtml(formatBytesCompact(bytes))}</span>
      </div>
      ${closeBtn}
    </div>
    <div class="mqtt-test-meta">
      ${res.resolved_client_id_masked ? `<div><span class="muted">Client ID:</span> <code>${escapeHtml(res.resolved_client_id_masked)}</code></div>` : ''}
      ${res.resolved_topic ? `<div><span class="muted">Topic:</span> <code>${escapeHtml(res.resolved_topic)}</code></div>` : ''}
      ${res.scalar_topic ? `<div><span class="muted">Scalar /state:</span> <code>${escapeHtml(res.scalar_topic)}</code> → <code>1</code></div>` : ''}
    </div>
    ${previewStr ? `<details class="mqtt-payload-details"><summary>Xem payload mẫu (${escapeHtml(String(bytes))} B)</summary><pre class="mqtt-code-pre">${escapeHtml(previewStr)}</pre></details>` : ''}
  </div>`;
}

function renderProfileCardHtml(p) {
  const st = p.status || {};
  const isEnabled = !!p.enabled;
  const isConnected = isEnabled && (st.connected === true || st.state === 'connected');
  const isConnecting = isEnabled && !isConnected && (st.state === 'connecting' || st.state === 'reconnecting');

  let statusLabel = 'Tạm tắt';
  let statusCls = '';
  if (isConnected) {
    statusLabel = 'Đã kết nối';
    statusCls = 'ok';
  } else if (isConnecting) {
    statusLabel = 'Đang kết nối…';
    statusCls = 'warn';
  } else if (isEnabled) {
    statusLabel = 'Mất kết nối';
    statusCls = 'err';
  }

  const tp = detectTransportInfo(p.broker_url);
  const authLabel = AUTH_MODE_LABELS[p.auth_mode] || p.auth_mode || 'Không xác thực';
  const presetLabel = PAYLOAD_PRESET_LABELS[p.payload_preset] || p.payload_preset || 'industrial_flat';
  const rttText = isConnected && Number(st.rtt_ms) > 0 ? `${st.rtt_ms} ms` : '—';
  const connSince = isConnected && st.connected_since && !String(st.connected_since).startsWith('0001')
    ? `Từ ${formatDateTime(st.connected_since, true)}`
    : `Reconnect: ${st.reconnects ?? 0}`;
  const lastPubAt = st.last_pub_at && !String(st.last_pub_at).startsWith('0001')
    ? formatDateTime(st.last_pub_at)
    : 'Chưa có';
  const lastPubTopic = st.last_pub_topic || '—';
  const lastErr = st.last_error || '';
  const routeCount = Array.isArray(p.routes) ? p.routes.filter(r => r.enabled !== false).length : 0;
  const testRes = cardTestResults.get(p.id);

  return `<article class="card mqtt-profile-card ${isConnected ? 'is-connected' : (isEnabled ? 'is-offline' : 'is-disabled')}" data-mqtt-profile-id="${escapeHtml(p.id)}" data-testid="mqtt-profile-card">
    <div class="mqtt-card-head">
      <div class="mqtt-card-title-wrap">
        <div class="mqtt-card-title-row">
          <h4 class="mqtt-card-name">${escapeHtml(p.name || p.id)}</h4>
          <span class="badge ${statusCls}" data-testid="mqtt-card-status">${escapeHtml(statusLabel)}</span>
        </div>
        <div class="mqtt-card-url mono">${escapeHtml(p.broker_url || '—')}</div>
      </div>
      <div class="mqtt-card-chips">
        <span class="badge ${tp.tone}">${escapeHtml(tp.label)}</span>
        <span class="badge">${escapeHtml(authLabel)}</span>
        <span class="badge">${escapeHtml(presetLabel)}</span>
        <span class="badge">QoS ${escapeHtml(String(p.qos ?? 0))}</span>
        ${p.emit_scalar_state ? '<span class="badge info">/state 1/0</span>' : ''}
        ${p.spool_enabled ? '<span class="badge">Spool</span>' : ''}
        ${p.lwt_enabled ? '<span class="badge">LWT</span>' : ''}
        ${routeCount > 0 ? `<span class="badge">${escapeHtml(String(routeCount))} luật lọc</span>` : ''}
        ${p.commands?.enabled ? '<span class="badge warn">2-Way Cmd</span>' : ''}
      </div>
    </div>

    <div class="mqtt-card-metrics">
      <div class="mqtt-metric">
        <span class="mqtt-metric-label">Độ trễ RTT</span>
        <strong class="mqtt-metric-val mono">${escapeHtml(rttText)}</strong>
        <span class="mqtt-metric-sub">${escapeHtml(connSince)}</span>
      </div>
      <div class="mqtt-metric">
        <span class="mqtt-metric-label">Đã gửi / Lỗi</span>
        <strong class="mqtt-metric-val mono">${escapeHtml(String(st.sent_total ?? 0))} <span class="muted">/ ${escapeHtml(String(st.failed_total ?? 0))}</span></strong>
        <span class="mqtt-metric-sub">Bỏ qua: ${escapeHtml(String(st.dropped_total ?? 0))}</span>
      </div>
      <div class="mqtt-metric">
        <span class="mqtt-metric-label">Hàng đợi (RAM + Disk)</span>
        <strong class="mqtt-metric-val mono">${escapeHtml(String(st.queued_ram ?? 0))} RAM · ${escapeHtml(String(st.queued_disk ?? 0))} Disk</strong>
        <span class="mqtt-metric-sub">${p.spool_enabled ? `Spool tối đa ${escapeHtml(String(p.spool_max_kb ?? 2048))} KB` : 'Chỉ RAM'}</span>
      </div>
      <div class="mqtt-metric">
        <span class="mqtt-metric-label">Bản tin gần nhất</span>
        <strong class="mqtt-metric-val mono mqtt-metric-topic" title="${escapeHtml(lastPubTopic)}">${escapeHtml(lastPubTopic)}</strong>
        <span class="mqtt-metric-sub">${escapeHtml(lastPubAt)}</span>
      </div>
    </div>

    ${lastErr ? `<div class="mqtt-card-err" data-testid="mqtt-card-error">
      <strong>⚠️ Lỗi gần nhất:</strong> <span>${escapeHtml(lastErr)}</span>
    </div>` : ''}

    ${testRes ? renderTestResultBannerHtml(testRes, p.id) : ''}

    <div class="mqtt-card-actions">
      <button type="button" class="btn btn-primary btn-sm" data-mqtt-action="test" data-profile-id="${escapeHtml(p.id)}" data-testid="mqtt-card-test">🧪 Test &amp; Bắn tin thử</button>
      <button type="button" class="btn btn-secondary btn-sm" data-mqtt-action="reconnect" data-profile-id="${escapeHtml(p.id)}" data-testid="mqtt-card-reconnect">🔄 Kết nối lại</button>
      <button type="button" class="btn btn-secondary btn-sm" data-mqtt-action="flush-spool" data-profile-id="${escapeHtml(p.id)}" data-testid="mqtt-card-flush">📤 Xả Spool</button>
      <button type="button" class="btn btn-secondary btn-sm" data-mqtt-action="toggle" data-profile-id="${escapeHtml(p.id)}" data-testid="mqtt-card-toggle">${isEnabled ? '⏸ Tắt' : '▶ Bật'}</button>
      <button type="button" class="btn btn-secondary btn-sm" data-mqtt-action="edit" data-profile-id="${escapeHtml(p.id)}" data-testid="mqtt-card-edit">✏️ Sửa</button>
      <button type="button" class="btn btn-danger btn-sm" data-mqtt-action="delete" data-profile-id="${escapeHtml(p.id)}" data-testid="mqtt-card-delete">🗑️ Xóa</button>
    </div>
  </article>`;
}

function renderInspectorRowsHtml() {
  if (!inspectorProfileId) {
    return '<tr><td colspan="7" class="empty-hint">Chọn một Broker Profile để xem 30 bản tin MQTT gần nhất.</td></tr>';
  }
  if (!inspectorLoaded) {
    return '<tr><td colspan="7" class="empty-hint">Nhấn "Làm mới" hoặc mở khung để tải nhật ký bản tin...</td></tr>';
  }
  if (!inspectorMessages.length) {
    return '<tr><td colspan="7" class="empty-hint">Chưa ghi nhận bản tin nào trên profile này.</td></tr>';
  }
  return inspectorMessages.map(m => {
    const ok = m.ok !== false;
    const pretty = formatJsonPretty(m.payload);
    return `<tr>
      <td data-label="Thời gian" class="mono ev-col-time">${escapeHtml(formatDateTime(m.ts))}</td>
      <td data-label="Topic" class="mqtt-insp-topic"><code>${escapeHtml(m.topic || '—')}</code></td>
      <td data-label="Kích thước" class="mono">${escapeHtml(String(m.bytes ?? 0))} B</td>
      <td data-label="QoS" class="mono">QoS ${escapeHtml(String(m.qos ?? 0))}${m.retain ? ' · R' : ''}</td>
      <td data-label="Độ trễ" class="mono">${escapeHtml(String(m.latency_ms ?? 0))} ms</td>
      <td data-label="Kết quả">
        ${ok
          ? '<span class="badge ok">OK</span>'
          : `<span class="badge err" title="${escapeHtml(m.error || 'Lỗi gửi')}">Lỗi</span>`}
        ${!ok && m.error ? `<div class="ev-sub-line mqtt-err-inline">${escapeHtml(m.error)}</div>` : ''}
      </td>
      <td data-label="Payload">
        ${pretty
          ? `<details class="mqtt-payload-details"><summary>Xem (${escapeHtml(String(m.bytes ?? pretty.length))} B)</summary><pre class="mqtt-code-pre">${escapeHtml(pretty)}</pre></details>`
          : '<span class="muted">—</span>'}
      </td>
    </tr>`;
  }).join('');
}

function renderMainPanel() {
  const host = $('ev-mqtt-panel');
  if (!host) return;
  const profiles = Array.isArray(relayConfig.profiles) ? relayConfig.profiles : [];
  const { connected, total } = computeSummary();
  const prevInspDetails = host.querySelector('#mqtt-inspector-details');
  const inspOpen = prevInspDetails ? prevInspDetails.open : false;

  if (!inspectorProfileId && profiles.length > 0) {
    inspectorProfileId = profiles[0].id;
  } else if (inspectorProfileId && !profiles.some(p => p.id === inspectorProfileId)) {
    inspectorProfileId = profiles[0]?.id || '';
  }

  const cardsHtml = profiles.length === 0
    ? `<div class="card mqtt-empty-card" data-testid="mqtt-empty-state">
        <div class="mqtt-empty-icon" aria-hidden="true">📡</div>
        <h4>Chưa cấu hình Broker MQTT nào</h4>
        <p class="muted">Trạm trung chuyển MQTT cho phép bắn sự kiện AI &amp; cảnh báo đồng thời tới nhiều broker (iNut Go Industrial 6.20 WSS/TCP, Local RedBida/FUXA, EMQX/Mosquitto SCADA) với bộ đệm chống mất tin khi rớt mạng.</p>
        <p class="muted">Chọn một mẫu khởi tạo nhanh phía trên để thêm Broker đầu tiên chỉ trong 10 giây.</p>
      </div>`
    : `<div class="mqtt-profiles-grid" id="mqtt-profiles-grid" data-testid="mqtt-profiles-grid">${profiles.map(renderProfileCardHtml).join('')}</div>`;

  const inspOptions = profiles.length === 0
    ? '<option value="">Chưa có profile</option>'
    : profiles.map(p => `<option value="${escapeHtml(p.id)}"${p.id === inspectorProfileId ? ' selected' : ''}>${escapeHtml(p.name || p.id)}</option>`).join('');

  host.innerHTML = `<div class="mqtt-console" data-testid="mqtt-relay-console">
    <!-- Top Bar: Master Switch + Site + Quick-Add Preset Bar -->
    <div class="card mqtt-topbar-card">
      <div class="sys-panel-head">
        <div>
          <div class="card-title" style="margin:0;">Trạm trung chuyển MQTT Đa Broker (Relay Station)</div>
          <p class="card-sub" style="margin:4px 0 0;">Đẩy sự kiện AI/cảnh báo đồng thời tới nhiều máy chủ MQTT độc lập, có Store-and-Forward chống mất tin và cô lập hoàn toàn với kênh RedBida nội bộ.</p>
        </div>
        <div class="sys-panel-actions">
          <span class="badge ${connected > 0 ? 'ok' : (total > 0 ? 'warn' : '')}" data-testid="mqtt-summary-badge">Kết nối: ${escapeHtml(String(connected))} / ${escapeHtml(String(total))}</span>
          <button type="button" class="btn btn-ghost btn-sm" id="mqtt-refresh-btn" data-testid="mqtt-refresh">🔄 Làm mới</button>
        </div>
      </div>

      <form class="mqtt-global-form" id="mqtt-global-config-form" data-testid="mqtt-global-form">
        <label class="mqtt-master-switch ${relayConfig.enabled ? 'is-on' : ''}" for="mqtt-global-enabled">
          <input type="checkbox" id="mqtt-global-enabled" data-testid="mqtt-global-enabled"${relayConfig.enabled ? ' checked' : ''}>
          <span class="ev-dot ${relayConfig.enabled ? 'ev-dot-ok' : 'ev-dot-off'}" aria-hidden="true"></span>
          <span>MQTT Relay: <strong>${relayConfig.enabled ? 'Đang BẬT' : 'Đang TẮT'}</strong></span>
        </label>
        <div class="field field-sm mqtt-site-field">
          <label for="mqtt-global-site">Mã khu vực / Site slug (<code>{site}</code>)</label>
          <input id="mqtt-global-site" data-testid="mqtt-global-site" value="${escapeHtml(relayConfig.site || '')}" placeholder="vd: xuong_a">
        </div>
        <div class="field field-sm mqtt-spool-dir-field">
          <label for="mqtt-global-spool-dir">Thư mục Spool dự phòng</label>
          <input id="mqtt-global-spool-dir" data-testid="mqtt-global-spool-dir" value="${escapeHtml(relayConfig.spool_dir || '/var/lib/kspcam/mqtt-spool')}" placeholder="/var/lib/kspcam/mqtt-spool">
        </div>
        <div class="mqtt-global-save-wrap">
          <button type="submit" class="btn btn-primary btn-sm" id="mqtt-global-save-btn" data-testid="mqtt-global-save">Lưu cấu hình chung</button>
        </div>
      </form>

      <div class="mqtt-preset-bar" data-testid="mqtt-preset-bar">
        <span class="mqtt-preset-label">Thêm nhanh Broker:</span>
        <div class="mqtt-preset-buttons">
          <button type="button" class="btn btn-primary btn-sm" data-mqtt-preset="inut_industrial_wss" data-testid="mqtt-preset-inut-wss">${escapeHtml(QUICK_PRESETS.inut_industrial_wss.label)}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-mqtt-preset="inut_industrial_tcp" data-testid="mqtt-preset-inut-tcp">${escapeHtml(QUICK_PRESETS.inut_industrial_tcp.label)}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-mqtt-preset="local_redbida" data-testid="mqtt-preset-local">${escapeHtml(QUICK_PRESETS.local_redbida.label)}</button>
          <button type="button" class="btn btn-ghost btn-sm" data-mqtt-preset="custom" data-testid="mqtt-preset-custom">${escapeHtml(QUICK_PRESETS.custom.label)}</button>
        </div>
      </div>
    </div>

    <!-- Live Broker Status Cards -->
    <div class="section-gap">${cardsHtml}</div>

    <!-- Live MQTT Inspector (Collapsible) -->
    <details class="card mqtt-inspector-card section-gap" id="mqtt-inspector-details" data-testid="mqtt-inspector-section"${inspOpen ? ' open' : ''}>
      <summary class="ev-collectors-summary">
        <div class="ev-collectors-summary-left">
          <span class="card-title" style="margin:0;">🔎 Soi bản tin MQTT gần nhất (Live Inspector)</span>
          <span class="badge info" id="mqtt-insp-count">${escapeHtml(String(inspectorMessages.length))} bản tin</span>
        </div>
        <span class="muted ev-collapse-hint">Nhấn để mở/thu gọn</span>
      </summary>
      <div class="mqtt-insp-toolbar section-gap">
        <div class="field field-sm mqtt-insp-select-field">
          <label for="mqtt-insp-profile">Chọn Broker Profile</label>
          <select id="mqtt-insp-profile" data-testid="mqtt-insp-profile">${inspOptions}</select>
        </div>
        <button type="button" class="btn btn-secondary btn-sm" id="mqtt-insp-refresh" data-testid="mqtt-insp-refresh">🔄 Tải lại 30 tin gần nhất</button>
      </div>
      <div class="table-wrap section-gap">
        <table class="reflow mqtt-insp-table" data-testid="mqtt-insp-table">
          <thead>
            <tr>
              <th>Thời gian</th>
              <th>Topic</th>
              <th>Kích thước</th>
              <th>QoS</th>
              <th>Độ trễ</th>
              <th>Kết quả</th>
              <th>Payload</th>
            </tr>
          </thead>
          <tbody id="mqtt-insp-tbody" data-testid="mqtt-insp-tbody">${renderInspectorRowsHtml()}</tbody>
        </table>
      </div>
    </details>
  </div>`;
}

/* ---------- Profile Editor Modal ---------- */

function renderRouteCardHtml(route, idx) {
  const evSet = new Set(Array.isArray(route.event_types) ? route.event_types : []);
  const stSet = new Set(Array.isArray(route.states) ? route.states : []);
  const venSet = new Set(Array.isArray(route.vendors) ? route.vendors : []);
  const devStr = Array.isArray(route.device_ids) ? route.device_ids.join(', ') : '';
  const tagStr = Array.isArray(route.tags) ? route.tags.join(', ') : '';
  const chStr = Array.isArray(route.channels) ? route.channels.join(', ') : '';

  const evChecks = ROUTE_EVENT_TYPES.map(t => `<label class="ev-type-check mqtt-mini-check">
    <input type="checkbox" data-route-field="event_types" value="${escapeHtml(t.id)}"${evSet.has(t.id) ? ' checked' : ''}>
    <span>${t.icon} ${escapeHtml(t.label)}</span>
  </label>`).join('');

  const stateChecks = ROUTE_STATES.map(s => `<label class="ev-type-check mqtt-mini-check">
    <input type="checkbox" data-route-field="states" value="${escapeHtml(s.id)}"${stSet.has(s.id) ? ' checked' : ''}>
    <span>${escapeHtml(s.label)}</span>
  </label>`).join('');

  const vendorChecks = VENDORS.map(v => `<label class="ev-type-check mqtt-mini-check">
    <input type="checkbox" data-route-field="vendors" value="${escapeHtml(v.id)}"${venSet.has(v.id) ? ' checked' : ''}>
    <span>${escapeHtml(v.short)}</span>
  </label>`).join('');

  return `<div class="mqtt-route-card" data-route-idx="${idx}" data-testid="mqtt-route-card">
    <div class="mqtt-route-head">
      <div class="mqtt-route-head-left">
        <label class="pf-toggle-row">
          <input type="checkbox" data-route-field="enabled"${route.enabled !== false ? ' checked' : ''}>
          <span class="pf-toggle-label">Bật luật #${idx + 1}</span>
        </label>
        <input type="text" class="mqtt-route-name-input" data-route-field="name" value="${escapeHtml(route.name || '')}" placeholder="Tên luật (vd: Chỉ báo động AI WAN)">
      </div>
      <button type="button" class="btn btn-danger btn-sm" data-mqtt-remove-route="${idx}" aria-label="Xóa luật định tuyến">✕ Xóa luật</button>
    </div>

    <div class="mqtt-route-section">
      <div class="ev-sub-head">Loại sự kiện <span class="muted">(bỏ trống = mọi loại)</span></div>
      <div class="ev-type-check-grid mqtt-mini-grid">${evChecks}</div>
    </div>

    <div class="mqtt-route-section">
      <div class="ev-sub-head">Trạng thái sự kiện <span class="muted">(bỏ trống = tất cả)</span></div>
      <div class="mqtt-inline-checks">${stateChecks}</div>
    </div>

    <div class="mqtt-route-section">
      <div class="ev-sub-head">Hãng camera <span class="muted">(bỏ trống = tất cả)</span></div>
      <div class="ev-type-check-grid mqtt-mini-grid">${vendorChecks}</div>
    </div>

    <div class="mqtt-ed-grid-2">
      <div class="field field-sm">
        <label>Device IDs (phân tách dấu phẩy, hỗ trợ <code>*</code>)</label>
        <input type="text" data-route-field="device_ids" value="${escapeHtml(devStr)}" placeholder="vd: cam-*, 192.168.1.10:*">
      </div>
      <div class="field field-sm">
        <label>Camera Tags (phân tách dấu phẩy)</label>
        <input type="text" data-route-field="tags" value="${escapeHtml(tagStr)}" placeholder="vd: cong_chinh, khu_a">
      </div>
      <div class="field field-sm">
        <label>Kênh (Channels, dấu phẩy)</label>
        <input type="text" data-route-field="channels" value="${escapeHtml(chStr)}" placeholder="vd: 1, 2 (trống = tất cả)">
      </div>
      <div class="mqtt-ed-grid-2">
        <div class="field field-sm">
          <label>Cooldown (giây)</label>
          <input type="number" min="0" max="3600" data-route-field="cooldown_sec" value="${escapeHtml(String(route.cooldown_sec ?? 0))}">
        </div>
        <div class="field field-sm">
          <label>Tối đa / phút (Max/min)</label>
          <input type="number" min="0" max="6000" data-route-field="max_per_min" value="${escapeHtml(String(route.max_per_min ?? 0))}">
        </div>
      </div>
    </div>

    <div class="mqtt-ed-grid-2">
      <div class="field field-sm">
        <label>Ghi đè Topic Template (tùy chọn)</label>
        <input type="text" data-route-field="topic_override" value="${escapeHtml(route.topic_override || '')}" placeholder="Để trống = dùng template chung của Profile">
      </div>
      <div class="field field-sm">
        <label>Ghi đè Payload Preset (tùy chọn)</label>
        <select data-route-field="payload_preset_override">
          <option value=""${!route.payload_preset_override ? ' selected' : ''}>Dùng preset của Profile</option>
          <option value="industrial_flat"${route.payload_preset_override === 'industrial_flat' ? ' selected' : ''}>industrial_flat</option>
          <option value="kspcam_v2"${route.payload_preset_override === 'kspcam_v2' ? ' selected' : ''}>kspcam_v2</option>
          <option value="custom_template"${route.payload_preset_override === 'custom_template' ? ' selected' : ''}>custom_template</option>
        </select>
      </div>
    </div>
  </div>`;
}

function collectRoutesFromDom() {
  const container = $('mqtt-ed-routes-list');
  if (!container) return [];
  const cards = Array.from(container.querySelectorAll('.mqtt-route-card'));
  return cards.map(card => {
    const getChecked = field => Array.from(card.querySelectorAll(`input[data-route-field="${field}"]:checked`)).map(el => el.value);
    const getVal = field => (card.querySelector(`[data-route-field="${field}"]`)?.value || '').trim();
    return {
      name: getVal('name'),
      enabled: !!card.querySelector('input[data-route-field="enabled"]')?.checked,
      event_types: getChecked('event_types'),
      states: getChecked('states'),
      vendors: getChecked('vendors'),
      device_ids: parseCsvList(getVal('device_ids')),
      tags: parseCsvList(getVal('tags')),
      channels: parseIntList(getVal('channels')),
      cooldown_sec: clampInt(getVal('cooldown_sec'), 0, 3600, 0),
      max_per_min: clampInt(getVal('max_per_min'), 0, 6000, 0),
      topic_override: getVal('topic_override'),
      payload_preset_override: getVal('payload_preset_override'),
    };
  });
}

function renderRoutesList() {
  const container = $('mqtt-ed-routes-list');
  if (!container) return;
  if (!editorState.routes.length) {
    container.innerHTML = '<div class="muted mqtt-route-empty">Chưa có luật lọc riêng — mọi sự kiện từ EventBus sẽ được chuyển tiếp tới Broker này.</div>';
    return;
  }
  container.innerHTML = editorState.routes.map((r, i) => renderRouteCardHtml(r, i)).join('');
}

function renderEditorModalBody(profile) {
  const body = $('mqtt-profile-dialog-body');
  if (!body) return;
  const cmds = profile.commands || {};
  const allowedSet = new Set(Array.isArray(cmds.allowed_actions) ? cmds.allowed_actions : []);
  const sf = editorState.secretFlags;

  const cmdActionChecks = ALLOWED_COMMAND_ACTIONS.map(a => `<label class="ev-type-check mqtt-cmd-action-check">
    <input type="checkbox" data-mqtt-cmd-action value="${escapeHtml(a.id)}"${allowedSet.has(a.id) ? ' checked' : ''}>
    <span>${escapeHtml(a.label)}</span>
  </label>`).join('');

  body.innerHTML = `<div class="mqtt-ed-sections">
    <!-- Section 1: Kết nối & Xác thực -->
    <section class="pf-group mqtt-ed-group">
      <header class="pf-group-head">
        <h4 class="pf-group-title">1. Kết nối &amp; Xác thực</h4>
        <label class="pf-toggle-row" for="mqtt-ed-enabled" style="margin:0;">
          <input type="checkbox" id="mqtt-ed-enabled" data-testid="mqtt-ed-enabled"${profile.enabled !== false ? ' checked' : ''}>
          <span class="pf-toggle-label">Kích hoạt Profile</span>
        </label>
      </header>
      <div class="pf-group-body mqtt-ed-body">
        <div class="mqtt-ed-grid-2">
          <div class="field field-sm">
            <label for="mqtt-ed-name">Tên hiển thị <span style="color:var(--danger)">*</span></label>
            <input id="mqtt-ed-name" data-testid="mqtt-ed-name" required value="${escapeHtml(profile.name || '')}" placeholder="vd: iNut Go Industrial 6.20">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-id">Mã Profile (ID)</label>
            <input id="mqtt-ed-id" data-testid="mqtt-ed-id" value="${escapeHtml(profile.id || '')}" placeholder="Tự tạo từ tên nếu để trống"${!editorState.isNew ? ' readonly' : ''}>
          </div>
        </div>

        <div class="field field-sm">
          <label for="mqtt-ed-broker-url">Broker URL <span style="color:var(--danger)">*</span></label>
          <input id="mqtt-ed-broker-url" data-testid="mqtt-ed-broker-url" required value="${escapeHtml(profile.broker_url || '')}" placeholder="wss://host/mqtt hoặc tcp://host:1883 hoặc ssl://host:8883">
          <div id="mqtt-ed-broker-hint" class="mqtt-inline-hint" hidden></div>
        </div>

        <div class="mqtt-ed-grid-2">
          <div class="field field-sm">
            <label for="mqtt-ed-auth-mode">Chế độ xác thực (Auth Mode)</label>
            <select id="mqtt-ed-auth-mode" data-testid="mqtt-ed-auth-mode">
              <option value="none"${profile.auth_mode === 'none' ? ' selected' : ''}>Không xác thực (LAN / Anonymous)</option>
              <option value="standard"${profile.auth_mode === 'standard' ? ' selected' : ''}>Username &amp; Password (Standard)</option>
              <option value="client_id_prefix"${profile.auth_mode === 'client_id_prefix' ? ' selected' : ''}>Tiền tố Client ID (iNut Go Industrial 6.20)</option>
              <option value="dc_otp"${profile.auth_mode === 'dc_otp' ? ' selected' : ''}>Signed DC. OTP (Station + API Secret)</option>
            </select>
          </div>
          <div class="field field-sm" id="mqtt-ed-client-id-wrap">
            <label for="mqtt-ed-client-id">Client ID tùy chọn</label>
            <input id="mqtt-ed-client-id" value="${escapeHtml(profile.client_id || '')}" placeholder="Tự sinh cố định theo Box ID &amp; Profile">
          </div>
        </div>

        <!-- Auth: client_id_prefix -->
        <div id="mqtt-ed-auth-prefix" class="mqtt-auth-box" hidden>
          <div class="field field-sm">
            <label for="mqtt-ed-client-id-prefix">Tiền tố Client ID (<code>client_id_prefix</code>) ${sf.client_id_prefix_set ? '<span class="badge ok ev-secret-pill" data-testid="mqtt-prefix-saved">🔒 Đã lưu</span>' : ''}</label>
            <input id="mqtt-ed-client-id-prefix" data-testid="mqtt-ed-client-id-prefix" type="password" autocomplete="new-password" value="" placeholder="${sf.client_id_prefix_set ? 'Đã lưu tiền tố — để trống để giữ nguyên' : 'Nhập mã tiền tố Client ID của broker 6.20'}">
            <small class="muted">Hệ thống tự ghép <code>&lt;prefix&gt;_kspcam_&lt;box_id&gt;_&lt;profile_id&gt;</code> và mã hóa AES-256-GCM tại máy.</small>
          </div>
        </div>

        <!-- Auth: standard -->
        <div id="mqtt-ed-auth-standard" class="mqtt-auth-box mqtt-ed-grid-2" hidden>
          <div class="field field-sm">
            <label for="mqtt-ed-username">Username</label>
            <input id="mqtt-ed-username" autocomplete="off" value="${escapeHtml(profile.username || '')}" placeholder="mqtt_user">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-password">Password ${sf.password_set ? '<span class="badge ok ev-secret-pill" data-testid="mqtt-pass-saved">🔒 Đã lưu</span>' : ''}</label>
            <input id="mqtt-ed-password" data-testid="mqtt-ed-password" type="password" autocomplete="new-password" value="" placeholder="${sf.password_set ? 'Đã lưu mật khẩu — để trống để giữ nguyên' : 'Nhập mật khẩu broker'}">
          </div>
        </div>

        <!-- Auth: dc_otp -->
        <div id="mqtt-ed-auth-dc" class="mqtt-auth-box mqtt-ed-grid-2" hidden>
          <div class="field field-sm">
            <label for="mqtt-ed-station-name">Station Name</label>
            <input id="mqtt-ed-station-name" autocomplete="off" value="${escapeHtml(profile.station_name || '')}" placeholder="station_01">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-api-secret">API Secret ${sf.api_secret_set ? '<span class="badge ok ev-secret-pill" data-testid="mqtt-apisecret-saved">🔒 Đã lưu</span>' : ''}</label>
            <input id="mqtt-ed-api-secret" data-testid="mqtt-ed-api-secret" type="password" autocomplete="new-password" value="" placeholder="${sf.api_secret_set ? 'Đã lưu API Secret — để trống để giữ nguyên' : 'Nhập API Secret ký OTP'}">
          </div>
        </div>

        <!-- TLS options (only ssl:// / wss://) -->
        <div id="mqtt-ed-tls-box" class="mqtt-tls-box" hidden>
          <label class="pf-toggle-row" for="mqtt-ed-tls-insecure">
            <input type="checkbox" id="mqtt-ed-tls-insecure" data-testid="mqtt-ed-tls-insecure"${profile.tls_insecure_skip_verify ? ' checked' : ''}>
            <span class="pf-toggle-label">Bỏ qua kiểm tra chứng chỉ TLS (chỉ dùng cho chứng chỉ tự ký nội bộ)</span>
          </label>
          <div class="field field-sm" style="margin-top:8px;">
            <label for="mqtt-ed-tls-ca-file">Đường dẫn tệp CA tùy chỉnh (tùy chọn)</label>
            <input id="mqtt-ed-tls-ca-file" value="${escapeHtml(profile.tls_ca_file || '')}" placeholder="/etc/ssl/certs/custom-ca.pem">
          </div>
        </div>

        <div class="mqtt-ed-grid-4">
          <div class="field field-sm">
            <label for="mqtt-ed-keepalive">KeepAlive (s)</label>
            <input id="mqtt-ed-keepalive" type="number" min="10" max="300" value="${escapeHtml(String(profile.keepalive_sec ?? 25))}">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-write-timeout">Write Timeout (s)</label>
            <input id="mqtt-ed-write-timeout" type="number" min="2" max="30" value="${escapeHtml(String(profile.write_timeout_sec ?? 5))}">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-qos">QoS</label>
            <select id="mqtt-ed-qos">
              <option value="0"${Number(profile.qos ?? 0) === 0 ? ' selected' : ''}>QoS 0 (Nhanh / LAN)</option>
              <option value="1"${Number(profile.qos ?? 0) === 1 ? ' selected' : ''}>QoS 1 (Tin cậy / WAN)</option>
            </select>
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-use-proxy">Outbound Proxy</label>
            <select id="mqtt-ed-use-proxy">
              <option value="never"${(profile.use_proxy || 'never') === 'never' ? ' selected' : ''}>Trực tiếp (never)</option>
              <option value="auto"${profile.use_proxy === 'auto' ? ' selected' : ''}>Tự động (auto)</option>
              <option value="global"${profile.use_proxy === 'global' ? ' selected' : ''}>Qua Proxy (global)</option>
            </select>
          </div>
        </div>

        <div class="mqtt-ed-grid-3">
          <div class="field field-sm">
            <label for="mqtt-ed-ping-timeout">Ping Timeout (s)</label>
            <input id="mqtt-ed-ping-timeout" type="number" min="2" max="60" value="${escapeHtml(String(profile.ping_timeout_sec ?? 8))}">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-connect-timeout">Connect Timeout (s)</label>
            <input id="mqtt-ed-connect-timeout" type="number" min="2" max="30" value="${escapeHtml(String(profile.connect_timeout_sec ?? 5))}">
          </div>
          <div class="mqtt-ed-check-cell">
            <label class="pf-toggle-row" for="mqtt-ed-retain">
              <input type="checkbox" id="mqtt-ed-retain"${profile.retain ? ' checked' : ''}>
              <span class="pf-toggle-label">Retain bản tin sự kiện</span>
            </label>
          </div>
        </div>
      </div>
    </section>

    <!-- Section 2: Topic, Payload & Ảnh chụp -->
    <section class="pf-group mqtt-ed-group">
      <header class="pf-group-head">
        <h4 class="pf-group-title">2. Topic, Payload &amp; Ảnh chụp</h4>
      </header>
      <div class="pf-group-body mqtt-ed-body">
        <div class="mqtt-ed-grid-2">
          <div class="field field-sm">
            <label for="mqtt-ed-topic-prefix">Topic Prefix (<code>{prefix}</code>)</label>
            <input id="mqtt-ed-topic-prefix" data-testid="mqtt-ed-topic-prefix" value="${escapeHtml(profile.topic_prefix || 'inut/cam')}" placeholder="inut/cam">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-payload-preset">Định dạng Payload</label>
            <select id="mqtt-ed-payload-preset" data-testid="mqtt-ed-payload-preset">
              <option value="industrial_flat"${profile.payload_preset === 'industrial_flat' ? ' selected' : ''}>Industrial Flat (SCADA / FUXA gọn &lt; 500B)</option>
              <option value="kspcam_v2"${profile.payload_preset === 'kspcam_v2' ? ' selected' : ''}>kspcam V2 (EventBus chuẩn)</option>
              <option value="custom_template"${profile.payload_preset === 'custom_template' ? ' selected' : ''}>Template tùy chỉnh (Go text/template)</option>
            </select>
          </div>
        </div>

        <div class="field field-sm">
          <label for="mqtt-ed-topic-template">Topic Template</label>
          <input id="mqtt-ed-topic-template" data-testid="mqtt-ed-topic-template" value="${escapeHtml(profile.topic_template || '{prefix}/{site}/{box_id}/{device_id}/{canonical_type}')}" placeholder="{prefix}/{site}/{box_id}/{device_id}/{canonical_type}">
          <small class="muted">Biến hỗ trợ: <code>{prefix}</code>, <code>{site}</code>, <code>{box_id}</code>, <code>{device_id}</code>, <code>{vendor}</code>, <code>{channel}</code>, <code>{canonical_type}</code>, <code>{event_type}</code>, <code>{state}</code>.</small>
        </div>

        <div class="field field-sm" id="mqtt-ed-custom-template-wrap" hidden>
          <label for="mqtt-ed-custom-template">Nội dung Custom Template (Go <code>text/template</code>)</label>
          <textarea id="mqtt-ed-custom-template" rows="4" class="mono" placeholder='{"box":{{json .BoxID}},"cam":{{json .DeviceID}},"type":{{json .CanonicalType}},"val":{{boolInt .IsAlarm}}}'>${escapeHtml(profile.custom_template || '')}</textarea>
        </div>

        <label class="pf-toggle-row" for="mqtt-ed-emit-scalar">
          <input type="checkbox" id="mqtt-ed-emit-scalar" data-testid="mqtt-ed-emit-scalar"${profile.emit_scalar_state ? ' checked' : ''}>
          <span class="pf-toggle-label"><strong>Bắn thêm sub-topic <code>/state</code> (1/0 cho FUXA SCADA)</strong> — gắn thẳng vào tag kiểu Number không cần script phân tích JSON</span>
        </label>

        <div class="mqtt-ed-grid-2">
          <div class="field field-sm">
            <label for="mqtt-ed-snapshot-policy">Chính sách Ảnh chụp (Snapshot Policy)</label>
            <select id="mqtt-ed-snapshot-policy" data-testid="mqtt-ed-snapshot-policy">
              <option value="url_only"${(profile.snapshot_policy || 'url_only') === 'url_only' ? ' selected' : ''}>url_only — Chỉ gửi URL ảnh (Khuyên dùng cho WAN)</option>
              <option value="none"${profile.snapshot_policy === 'none' ? ' selected' : ''}>none — Không đính kèm ảnh</option>
              <option value="thumbnail_b64"${profile.snapshot_policy === 'thumbnail_b64' ? ' selected' : ''}>thumbnail_b64 — Nhúng ảnh Base64 vào JSON</option>
              <option value="separate_topic"${profile.snapshot_policy === 'separate_topic' ? ' selected' : ''}>separate_topic — Gửi JPEG nhị phân ở topic riêng /snapshot</option>
            </select>
          </div>
          <div class="field field-sm" id="mqtt-ed-public-url-wrap">
            <label for="mqtt-ed-public-base-url">Public Base URL (tùy chọn cho URL ảnh)</label>
            <input id="mqtt-ed-public-base-url" value="${escapeHtml(profile.public_base_url || '')}" placeholder="https://box01.example.vn">
          </div>
          <div class="field field-sm" id="mqtt-ed-max-snap-wrap" hidden>
            <label for="mqtt-ed-max-snap-kb">Giới hạn ảnh Base64 (KB, 1–64)</label>
            <input id="mqtt-ed-max-snap-kb" type="number" min="1" max="64" value="${escapeHtml(String(profile.max_snapshot_kb ?? 32))}">
          </div>
        </div>
        <div id="mqtt-ed-snap-warning" class="mqtt-inline-hint is-warn" hidden>
          ⚠️ Cảnh báo băng thông WAN: Đính kèm dữ liệu ảnh trực tiếp làm gói tin lớn gấp 20–60 lần qua FRPC/4G. Chỉ bật trên mạng LAN hoặc băng thông rộng.
        </div>

        <div class="mqtt-ed-grid-3">
          <div class="mqtt-ed-check-cell">
            <label class="pf-toggle-row" for="mqtt-ed-lwt-enabled">
              <input type="checkbox" id="mqtt-ed-lwt-enabled"${profile.lwt_enabled ? ' checked' : ''}>
              <span class="pf-toggle-label">Bật Birth &amp; LWT (online/offline)</span>
            </label>
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-status-topic">Status Topic (trống = tự động)</label>
            <input id="mqtt-ed-status-topic" value="${escapeHtml(profile.status_topic || '')}" placeholder="inut/cam/xuong_a/box01/status">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-heartbeat">Heartbeat (giây; -1 = tắt)</label>
            <input id="mqtt-ed-heartbeat" type="number" min="-1" max="3600" value="${escapeHtml(String(profile.heartbeat_interval_sec ?? 60))}">
          </div>
        </div>

        <label class="pf-toggle-row" for="mqtt-ed-publish-inventory">
          <input type="checkbox" id="mqtt-ed-publish-inventory"${profile.publish_inventory ? ' checked' : ''}>
          <span class="pf-toggle-label">Tự động công bố danh mục camera retained (<code>.../inventory</code> — không bao gồm mật khẩu)</span>
        </label>

        <!-- Live Topic & Payload Preview Box -->
        <div class="mqtt-preview-box" data-testid="mqtt-preview-box">
          <div class="mqtt-preview-head">
            <strong>👁️ Xem trước Topic &amp; Payload trực tiếp</strong>
            <div class="mqtt-preview-controls">
              <select id="mqtt-preview-sample-type" aria-label="Loại sự kiện mẫu">
                <option value="human">🚶 Người (human)</option>
                <option value="vehicle">🚗 Xe cộ (vehicle)</option>
                <option value="intrusion">🚧 Xâm nhập (intrusion)</option>
                <option value="line_cross">⚡ Vượt rào (line_cross)</option>
                <option value="motion">〰 Chuyển động (motion)</option>
                <option value="camera_offline">🔴 Offline (camera_offline)</option>
              </select>
              <select id="mqtt-preview-sample-state" aria-label="Trạng thái mẫu">
                <option value="start">Bắt đầu (start)</option>
                <option value="end">Kết thúc (end)</option>
                <option value="pulse">Tức thời (pulse)</option>
              </select>
              <button type="button" class="btn btn-secondary btn-sm" id="mqtt-ed-preview-btn" data-testid="mqtt-ed-preview-btn">Xem trước</button>
            </div>
          </div>
          <div id="mqtt-preview-out" class="mqtt-preview-out" data-testid="mqtt-preview-out">
            <span class="muted">Nhấn "Xem trước" hoặc thay đổi cấu hình để kiểm tra topic và JSON đầu ra.</span>
          </div>
        </div>
      </div>
    </section>

    <!-- Section 3: Luật định tuyến (routes[]) -->
    <section class="pf-group mqtt-ed-group">
      <header class="pf-group-head">
        <h4 class="pf-group-title">3. Luật định tuyến &amp; Giảm tải (Routes)</h4>
        <button type="button" class="btn btn-secondary btn-sm" id="mqtt-ed-add-route" data-testid="mqtt-ed-add-route">+ Thêm luật</button>
      </header>
      <div class="pf-group-body mqtt-ed-body">
        <p class="muted" style="margin:0 0 8px;font-size:0.78rem;">Để trống = chuyển tiếp toàn bộ sự kiện. Thêm luật để lọc riêng sự kiện AI (Người/Xe/Xâm nhập) và đặt Cooldown / Max-per-min tránh nghẽn đường truyền WAN.</p>
        <div id="mqtt-ed-routes-list" class="mqtt-routes-list"></div>
      </div>
    </section>

    <!-- Section 4: Bộ đệm chống mất tin (Store-and-Forward) -->
    <section class="pf-group mqtt-ed-group">
      <header class="pf-group-head">
        <h4 class="pf-group-title">4. Bộ đệm chống mất tin (Store-and-Forward)</h4>
      </header>
      <div class="pf-group-body mqtt-ed-body">
        <label class="pf-toggle-row" for="mqtt-ed-spool-enabled">
          <input type="checkbox" id="mqtt-ed-spool-enabled" data-testid="mqtt-ed-spool-enabled"${profile.spool_enabled ? ' checked' : ''}>
          <span class="pf-toggle-label">Bật Disk Spool xoay vòng JSONL (0 lượt ghi đĩa khi đang online — bảo vệ thẻ nhớ/eMMC)</span>
        </label>
        <div class="mqtt-ed-grid-4">
          <div class="field field-sm">
            <label for="mqtt-ed-ram-queue">RAM Queue (sự kiện)</label>
            <input id="mqtt-ed-ram-queue" type="number" min="16" max="2048" value="${escapeHtml(String(profile.ram_queue_size ?? 128))}">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-spool-max-kb">Max Spool (KB)</label>
            <input id="mqtt-ed-spool-max-kb" type="number" min="64" max="8192" value="${escapeHtml(String(profile.spool_max_kb ?? 2048))}">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-spool-ttl">TTL Spool (giây)</label>
            <input id="mqtt-ed-spool-ttl" type="number" min="60" max="86400" value="${escapeHtml(String(profile.spool_ttl_sec ?? 900))}">
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-drain-rate">Tốc độ xả (msg/s)</label>
            <input id="mqtt-ed-drain-rate" type="number" min="1" max="100" value="${escapeHtml(String(profile.drain_rate_per_sec ?? 10))}">
          </div>
        </div>
      </div>
    </section>

    <!-- Section 5: Cầu lệnh 2 chiều (Nâng cao — Tắt mặc định) -->
    <section class="pf-group mqtt-ed-group">
      <header class="pf-group-head">
        <h4 class="pf-group-title">5. Cầu lệnh 2 chiều (Nâng cao — Tắt mặc định)</h4>
        <span class="badge warn">Bảo mật cao</span>
      </header>
      <div class="pf-group-body mqtt-ed-body">
        <div class="mqtt-inline-hint is-warn">
          ⚠️ <strong>Cảnh báo bảo mật:</strong> Mặc định tắt. Chỉ bật khi bạn kiểm soát hoàn toàn Broker và phân quyền ACL. Hệ thống tự động loại bỏ mọi bản tin Retained, kiểm tra thời hạn lệnh (anti-replay) và khuyến nghị đặt khóa HMAC-SHA256.
        </div>
        <label class="pf-toggle-row" for="mqtt-ed-cmd-enabled">
          <input type="checkbox" id="mqtt-ed-cmd-enabled" data-testid="mqtt-ed-cmd-enabled"${cmds.enabled ? ' checked' : ''}>
          <span class="pf-toggle-label">Cho phép nhận lệnh điều khiển từ Broker này</span>
        </label>
        <div id="mqtt-ed-cmd-fields" class="mqtt-cmd-fields" hidden>
          <div class="mqtt-ed-grid-2">
            <div class="field field-sm">
              <label for="mqtt-ed-cmd-prefix">Command Topic Prefix</label>
              <input id="mqtt-ed-cmd-prefix" value="${escapeHtml(cmds.topic_prefix || '')}" placeholder="Để trống = <prefix>/<site>/<box_id>/cmd">
            </div>
            <div class="field field-sm">
              <label for="mqtt-ed-cmd-max-age">Thời hạn hiệu lực lệnh — Max Age (giây)</label>
              <input id="mqtt-ed-cmd-max-age" type="number" min="5" max="600" value="${escapeHtml(String(cmds.max_age_sec ?? 60))}">
            </div>
          </div>
          <div class="field field-sm">
            <label for="mqtt-ed-cmd-hmac">HMAC Secret (SHA-256) ${sf.hmac_secret_set ? '<span class="badge ok ev-secret-pill" data-testid="mqtt-hmac-saved">🔒 Đã lưu</span>' : ''}</label>
            <input id="mqtt-ed-cmd-hmac" data-testid="mqtt-ed-cmd-hmac" type="password" autocomplete="new-password" value="" placeholder="${sf.hmac_secret_set ? 'Đã lưu HMAC secret — để trống để giữ nguyên' : 'Khuyến nghị đặt chuỗi bí mật ký lệnh'}">
          </div>
          <div>
            <div class="ev-sub-head">Danh sách hành động được phép (Allowed Actions)</div>
            <div class="mqtt-cmd-actions-grid">${cmdActionChecks}</div>
          </div>
        </div>
      </div>
    </section>

    <div id="mqtt-ed-test-result" data-testid="mqtt-ed-test-result"></div>
    <div class="msg" id="mqtt-ed-msg" data-testid="mqtt-ed-msg"></div>
  </div>`;

  renderRoutesList();
  syncEditorDynamicFields();
}

function syncEditorDynamicFields() {
  const authMode = $('mqtt-ed-auth-mode')?.value || 'none';
  const brokerUrl = $('mqtt-ed-broker-url')?.value || '';
  const payloadPreset = $('mqtt-ed-payload-preset')?.value || 'industrial_flat';
  const snapPolicy = $('mqtt-ed-snapshot-policy')?.value || 'url_only';
  const cmdEnabled = !!$('mqtt-ed-cmd-enabled')?.checked;

  const prefixBox = $('mqtt-ed-auth-prefix');
  const stdBox = $('mqtt-ed-auth-standard');
  const dcBox = $('mqtt-ed-auth-dc');
  const cidWrap = $('mqtt-ed-client-id-wrap');
  if (prefixBox) prefixBox.hidden = authMode !== 'client_id_prefix';
  if (stdBox) stdBox.hidden = authMode !== 'standard';
  if (dcBox) dcBox.hidden = authMode !== 'dc_otp';
  if (cidWrap) cidWrap.hidden = authMode === 'client_id_prefix' || authMode === 'dc_otp';

  const tp = detectTransportInfo(brokerUrl);
  const tlsBox = $('mqtt-ed-tls-box');
  if (tlsBox) tlsBox.hidden = !tp.isTls;

  const hintEl = $('mqtt-ed-broker-hint');
  if (hintEl) {
    const hint = detectBrokerHint(brokerUrl);
    if (hint) {
      hintEl.hidden = false;
      hintEl.className = `mqtt-inline-hint is-${hint.tone}`;
      hintEl.textContent = hint.text;
    } else {
      hintEl.hidden = true;
      hintEl.textContent = '';
    }
  }

  const customWrap = $('mqtt-ed-custom-template-wrap');
  if (customWrap) customWrap.hidden = payloadPreset !== 'custom_template';

  const pubUrlWrap = $('mqtt-ed-public-url-wrap');
  const maxSnapWrap = $('mqtt-ed-max-snap-wrap');
  const snapWarn = $('mqtt-ed-snap-warning');
  if (pubUrlWrap) pubUrlWrap.hidden = snapPolicy !== 'url_only';
  if (maxSnapWrap) maxSnapWrap.hidden = snapPolicy !== 'thumbnail_b64';
  if (snapWarn) snapWarn.hidden = snapPolicy !== 'thumbnail_b64' && snapPolicy !== 'separate_topic';

  const cmdFields = $('mqtt-ed-cmd-fields');
  if (cmdFields) cmdFields.hidden = !cmdEnabled;
}

function buildDraftProfileFromEditor() {
  const routes = collectRoutesFromDom();
  const allowedActions = Array.from(document.querySelectorAll('#mqtt-profile-dialog input[data-mqtt-cmd-action]:checked'))
    .map(el => el.value);
  const rawName = ($('mqtt-ed-name')?.value || '').trim();
  const rawId = ($('mqtt-ed-id')?.value || '').trim();
  const hbRaw = parseInt($('mqtt-ed-heartbeat')?.value, 10);

  return sanitizeProfileForSave({
    id: editorState.isNew ? (rawId || slugifyId(rawName)) : editorState.originalId,
    name: rawName,
    enabled: !!$('mqtt-ed-enabled')?.checked,
    preset: editorState.preset || 'custom',
    broker_url: ($('mqtt-ed-broker-url')?.value || '').trim(),
    auth_mode: $('mqtt-ed-auth-mode')?.value || 'none',
    client_id_prefix: $('mqtt-ed-client-id-prefix')?.value || '',
    client_id: ($('mqtt-ed-client-id')?.value || '').trim(),
    username: ($('mqtt-ed-username')?.value || '').trim(),
    password: $('mqtt-ed-password')?.value || '',
    station_name: ($('mqtt-ed-station-name')?.value || '').trim(),
    api_secret: $('mqtt-ed-api-secret')?.value || '',
    tls_insecure_skip_verify: !!$('mqtt-ed-tls-insecure')?.checked,
    tls_ca_file: ($('mqtt-ed-tls-ca-file')?.value || '').trim(),
    use_proxy: $('mqtt-ed-use-proxy')?.value || 'never',
    keepalive_sec: $('mqtt-ed-keepalive')?.value,
    ping_timeout_sec: $('mqtt-ed-ping-timeout')?.value,
    write_timeout_sec: $('mqtt-ed-write-timeout')?.value,
    connect_timeout_sec: $('mqtt-ed-connect-timeout')?.value,
    qos: $('mqtt-ed-qos')?.value,
    retain: !!$('mqtt-ed-retain')?.checked,
    lwt_enabled: !!$('mqtt-ed-lwt-enabled')?.checked,
    status_topic: ($('mqtt-ed-status-topic')?.value || '').trim(),
    heartbeat_interval_sec: Number.isFinite(hbRaw) ? hbRaw : 60,
    topic_prefix: ($('mqtt-ed-topic-prefix')?.value || '').trim(),
    topic_template: ($('mqtt-ed-topic-template')?.value || '').trim(),
    payload_preset: $('mqtt-ed-payload-preset')?.value || 'industrial_flat',
    custom_template: $('mqtt-ed-custom-template')?.value || '',
    emit_scalar_state: !!$('mqtt-ed-emit-scalar')?.checked,
    snapshot_policy: $('mqtt-ed-snapshot-policy')?.value || 'url_only',
    public_base_url: ($('mqtt-ed-public-base-url')?.value || '').trim(),
    max_snapshot_kb: $('mqtt-ed-max-snap-kb')?.value,
    ram_queue_size: $('mqtt-ed-ram-queue')?.value,
    spool_enabled: !!$('mqtt-ed-spool-enabled')?.checked,
    spool_max_kb: $('mqtt-ed-spool-max-kb')?.value,
    spool_ttl_sec: $('mqtt-ed-spool-ttl')?.value,
    drain_rate_per_sec: $('mqtt-ed-drain-rate')?.value,
    publish_inventory: !!$('mqtt-ed-publish-inventory')?.checked,
    routes,
    commands: {
      enabled: !!$('mqtt-ed-cmd-enabled')?.checked,
      topic_prefix: ($('mqtt-ed-cmd-prefix')?.value || '').trim(),
      allowed_actions: allowedActions,
      hmac_secret: $('mqtt-ed-cmd-hmac')?.value || '',
      max_age_sec: $('mqtt-ed-cmd-max-age')?.value,
    },
  });
}

function openProfileEditor(profile, { isNew = false, title = '' } = {}) {
  const dlg = $('mqtt-profile-dialog');
  if (!dlg) return;
  clearTimeout(editorState.previewTimer);
  editorState = {
    isNew,
    originalId: isNew ? '' : (profile.id || ''),
    preset: profile.preset || 'custom',
    secretFlags: {
      password_set: !!profile.password_set,
      client_id_prefix_set: !!profile.client_id_prefix_set,
      api_secret_set: !!profile.api_secret_set,
      hmac_secret_set: !!(profile.hmac_secret_set || profile.commands?.hmac_secret_set),
    },
    routes: Array.isArray(profile.routes) ? profile.routes.map(r => ({ ...r })) : [],
    previewTimer: null,
  };

  const titleEl = $('mqtt-profile-dialog-title');
  if (titleEl) {
    titleEl.textContent = title || (isNew ? 'Thêm Broker MQTT mới' : `Sửa Broker: ${profile.name || profile.id}`);
  }
  renderEditorModalBody(profile);
  openSheetModal(dlg, { size: 'wide', mobileSheet: true });
  schedulePreview(200);
}

/* ---------- API Actions ---------- */

async function loadProfiles({ silent = false } = {}) {
  const btn = $('mqtt-refresh-btn');
  if (!silent && btn) setBusy(btn, true, 'Đang tải...');
  try {
    const res = await api.get('api/mqtt/profiles');
    relayConfig = {
      enabled: !!res?.enabled,
      site: res?.site || '',
      spool_dir: res?.spool_dir || '/var/lib/kspcam/mqtt-spool',
      profiles: Array.isArray(res?.profiles) ? res.profiles : [],
    };
    notifySummary();
    if (panelVisible) renderMainPanel();
  } catch (err) {
    if (!silent) showToast('Lỗi tải cấu hình Trạm MQTT: ' + err.message, 'err');
    const host = $('ev-mqtt-panel');
    if (host && !host.querySelector('.mqtt-console')) {
      host.innerHTML = `<div class="card"><div class="msg err">Không tải được cấu hình MQTT Relay: ${escapeHtml(err.message)}</div></div>`;
    }
  } finally {
    if (!silent && btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleGlobalConfigSave(ev) {
  ev.preventDefault();
  const btn = $('mqtt-global-save-btn');
  const payload = {
    enabled: !!$('mqtt-global-enabled')?.checked,
    site: ($('mqtt-global-site')?.value || '').trim(),
    spool_dir: ($('mqtt-global-spool-dir')?.value || '').trim() || '/var/lib/kspcam/mqtt-spool',
  };
  setBusy(btn, true, 'Đang lưu...');
  try {
    await api.post('api/mqtt/config', payload);
    showToast('Đã lưu cấu hình chung Trạm MQTT.', 'ok');
    await loadProfiles({ silent: true });
  } catch (err) {
    showToast('Lỗi lưu cấu hình MQTT: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleCardTest(profileId, btn) {
  setBusy(btn, true, 'Đang test...');
  try {
    const res = await api.post('api/mqtt/test', { profile_id: profileId });
    cardTestResults.set(profileId, res || { ok: true });
    renderMainPanel();
    if (res?.ok === false || res?.error) {
      showToast(`Test broker thất bại: ${res?.error || 'Lỗi kết nối'}`, 'err');
    } else {
      showToast(`Test OK (${res?.connect_ms ?? 0}ms / ${res?.publish_ms ?? 0}ms).`, 'ok');
    }
  } catch (err) {
    cardTestResults.set(profileId, { ok: false, error: err.message });
    renderMainPanel();
    showToast('Lỗi test broker: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleCardReconnect(profileId, btn) {
  setBusy(btn, true, 'Đang nối lại...');
  try {
    await api.post('api/mqtt/profiles/reconnect', { id: profileId });
    showToast('Đã gửi yêu cầu kết nối lại broker.', 'ok');
    await loadProfiles({ silent: true });
  } catch (err) {
    showToast('Lỗi kết nối lại: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleCardFlushSpool(profileId, btn) {
  setBusy(btn, true, 'Đang xả...');
  try {
    await api.post('api/mqtt/profiles/flush-spool', { id: profileId });
    showToast('Đã kích hoạt xả bộ đệm Spool.', 'ok');
    await loadProfiles({ silent: true });
  } catch (err) {
    showToast('Lỗi xả Spool: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleCardToggle(profileId, btn) {
  const existing = (relayConfig.profiles || []).find(p => p.id === profileId);
  if (!existing) return;
  const next = sanitizeProfileForSave({
    ...existing,
    enabled: !existing.enabled,
    // Always send "" for secrets so backend keeps stored enc: values untouched.
    password: '',
    client_id_prefix: '',
    api_secret: '',
    commands: {
      ...(existing.commands || {}),
      hmac_secret: '',
    },
  });
  setBusy(btn, true, next.enabled ? 'Đang bật...' : 'Đang tắt...');
  try {
    await api.post('api/mqtt/profiles', { profile: next });
    showToast(next.enabled ? `Đã BẬT broker "${existing.name || existing.id}".` : `Đã TẮT broker "${existing.name || existing.id}".`, 'ok');
    await loadProfiles({ silent: true });
  } catch (err) {
    showToast('Lỗi đổi trạng thái broker: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleCardDelete(profileId, btn) {
  const existing = (relayConfig.profiles || []).find(p => p.id === profileId);
  const label = existing?.name || profileId;
  const ok = await showConfirm('Xóa Broker MQTT', `Bạn có chắc muốn xóa cấu hình Broker "${label}"? Kết nối đang chạy sẽ bị ngắt ngay lập tức.`, {
    okLabel: 'Xóa Broker',
    danger: true,
  });
  if (!ok) return;
  setBusy(btn, true, 'Đang xóa...');
  try {
    await api.del('api/mqtt/profiles', { id: profileId });
    cardTestResults.delete(profileId);
    showToast(`Đã xóa Broker "${label}".`, 'ok');
    await loadProfiles({ silent: true });
  } catch (err) {
    showToast('Lỗi xóa Broker: ' + err.message, 'err');
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function runEditorPreview({ manual = false } = {}) {
  const outEl = $('mqtt-preview-out');
  const btn = $('mqtt-ed-preview-btn');
  if (!outEl) return;
  const draft = buildDraftProfileFromEditor();
  const sampleType = $('mqtt-preview-sample-type')?.value || 'human';
  const sampleState = $('mqtt-preview-sample-state')?.value || 'start';
  if (manual && btn) setBusy(btn, true, 'Đang tạo...');

  try {
    const res = await api.post('api/mqtt/preview', {
      profile: draft,
      sample_event: {
        device_id: 'cam_cong_01',
        device_name: 'Cổng chính',
        vendor: 'dahua',
        host: '192.168.1.10',
        channel: 1,
        event_type: sampleType,
        state: sampleState,
        source: 'native_stream',
        summary: 'Sự kiện mẫu xem trước',
      },
    });
    if (!outEl.isConnected) return;
    const matched = res?.matched !== false;
    const bytes = Number(res?.payload_bytes ?? 0);
    const wanWarn = bytes > 2048 || !!res?.warning;
    const prettyPayload = formatJsonPretty(res?.payload);

    if (!matched) {
      outEl.innerHTML = `<div class="mqtt-preview-meta">
        <span class="badge warn">Không khớp luật lọc</span>
        <span class="muted">Sự kiện mẫu này bị chặn bởi danh sách Luật định tuyến hiện tại.</span>
      </div>`;
      return;
    }

    outEl.innerHTML = `<div class="mqtt-preview-meta">
      <span class="badge ok">${res?.rule_name ? `Khớp luật: ${escapeHtml(res.rule_name)}` : 'Khớp (Mặc định)'}</span>
      <span class="badge ${wanWarn ? 'warn' : 'info'}" data-testid="mqtt-preview-bytes">${escapeHtml(formatBytesCompact(bytes))}</span>
      ${wanWarn ? `<span class="mqtt-wan-warn">${escapeHtml(res?.warning || 'Gói tin > 2 KB — cân nhắc giảm tải trên WAN/FRPC')}</span>` : ''}
    </div>
    <div class="mqtt-preview-topics">
      <div><span class="muted">Topic:</span> <code data-testid="mqtt-preview-topic">${escapeHtml(res?.topic || '—')}</code></div>
      ${res?.scalar_topic ? `<div><span class="muted">Scalar /state:</span> <code data-testid="mqtt-preview-scalar">${escapeHtml(res.scalar_topic)}</code> → <code>${sampleState === 'end' ? '0' : '1'}</code></div>` : ''}
    </div>
    ${prettyPayload ? `<pre class="mqtt-code-pre">${escapeHtml(prettyPayload)}</pre>` : ''}`;
  } catch (err) {
    if (outEl.isConnected) {
      outEl.innerHTML = `<div class="msg err" style="margin:0;">Không thể xem trước: ${escapeHtml(err.message)}</div>`;
    }
  } finally {
    if (manual && btn && btn.isConnected) setBusy(btn, false);
  }
}

function schedulePreview(delayMs = 450) {
  clearTimeout(editorState.previewTimer);
  editorState.previewTimer = setTimeout(() => {
    const dlg = $('mqtt-profile-dialog');
    if (dlg && dlg.open) runEditorPreview({ manual: false });
  }, delayMs);
}

async function handleEditorTestClick(btn) {
  const resBox = $('mqtt-ed-test-result');
  const msgEl = $('mqtt-ed-msg');
  if (msgEl) { msgEl.textContent = ''; msgEl.className = 'msg'; }
  const draft = buildDraftProfileFromEditor();
  if (!draft.broker_url) {
    if (msgEl) { msgEl.textContent = 'Cần nhập Broker URL trước khi kiểm tra.'; msgEl.className = 'msg err'; }
    return;
  }
  setBusy(btn, true, 'Đang test...');
  try {
    const payload = editorState.isNew
      ? { profile: draft }
      : { profile_id: editorState.originalId, profile: draft };
    const res = await api.post('api/mqtt/test', payload);
    if (resBox) resBox.innerHTML = renderTestResultBannerHtml(res || { ok: true });
    if (res?.ok === false || res?.error) {
      showToast('Test cấu hình thất bại: ' + (res?.error || 'Lỗi kết nối'), 'err');
    } else {
      showToast(`Test cấu hình OK (${res?.connect_ms ?? 0}ms).`, 'ok');
    }
  } catch (err) {
    if (resBox) resBox.innerHTML = renderTestResultBannerHtml({ ok: false, error: err.message });
    showToast('Lỗi test cấu hình: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleEditorSubmit(ev) {
  ev.preventDefault();
  const btn = $('mqtt-ed-save-btn');
  const msgEl = $('mqtt-ed-msg');
  if (msgEl) { msgEl.textContent = ''; msgEl.className = 'msg'; }
  const draft = buildDraftProfileFromEditor();
  if (!draft.name || !draft.broker_url) {
    if (msgEl) { msgEl.textContent = 'Vui lòng nhập đầy đủ Tên hiển thị và Broker URL.'; msgEl.className = 'msg err'; }
    return;
  }

  setBusy(btn, true, 'Đang lưu...');
  try {
    await api.post('api/mqtt/profiles', { profile: draft });
    closeSheetModal($('mqtt-profile-dialog'));
    showToast(`Đã lưu Broker "${draft.name}".`, 'ok');
    await loadProfiles({ silent: true });
  } catch (err) {
    if (msgEl) { msgEl.textContent = 'Lỗi lưu Profile: ' + err.message; msgEl.className = 'msg err'; }
    showToast('Lỗi lưu Profile MQTT: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function loadInspectorRecent({ silent = false } = {}) {
  const btn = $('mqtt-insp-refresh');
  const sel = $('mqtt-insp-profile');
  if (sel && sel.value) inspectorProfileId = sel.value;
  if (!inspectorProfileId) {
    inspectorMessages = [];
    inspectorLoaded = true;
    const tbody = $('mqtt-insp-tbody');
    if (tbody) tbody.innerHTML = renderInspectorRowsHtml();
    return;
  }
  if (!silent && btn) setBusy(btn, true, 'Đang tải...');
  try {
    const res = await api.get('api/mqtt/recent', { profile_id: inspectorProfileId, limit: 30 });
    inspectorMessages = Array.isArray(res?.messages) ? res.messages : [];
    inspectorLoaded = true;
    const tbody = $('mqtt-insp-tbody');
    const countEl = $('mqtt-insp-count');
    if (tbody) tbody.innerHTML = renderInspectorRowsHtml();
    if (countEl) countEl.textContent = `${inspectorMessages.length} bản tin`;
  } catch (err) {
    if (!silent) showToast('Lỗi tải bản tin MQTT gần nhất: ' + err.message, 'err');
  } finally {
    if (!silent && btn && btn.isConnected) setBusy(btn, false);
  }
}

/* ---------- Event Delegation & Lifecycle ---------- */

function wireEvents() {
  const host = $('ev-mqtt-panel');
  if (host && !host.dataset.mqttWired) {
    host.dataset.mqttWired = '1';

    host.addEventListener('click', ev => {
      const refreshBtn = ev.target.closest('#mqtt-refresh-btn');
      if (refreshBtn) {
        loadProfiles();
        return;
      }

      const presetBtn = ev.target.closest('[data-mqtt-preset]');
      if (presetBtn) {
        const key = presetBtn.dataset.mqttPreset;
        const spec = QUICK_PRESETS[key];
        if (spec) {
          openProfileEditor(spec.defaults(), {
            isNew: true,
            title: `Thêm mới: ${spec.label.replace(/^\+\s*/, '')}`,
          });
        }
        return;
      }

      const actionBtn = ev.target.closest('[data-mqtt-action]');
      if (actionBtn) {
        const action = actionBtn.dataset.mqttAction;
        const pid = actionBtn.dataset.profileId;
        if (action === 'test') handleCardTest(pid, actionBtn);
        else if (action === 'reconnect') handleCardReconnect(pid, actionBtn);
        else if (action === 'flush-spool') handleCardFlushSpool(pid, actionBtn);
        else if (action === 'toggle') handleCardToggle(pid, actionBtn);
        else if (action === 'edit') {
          const found = (relayConfig.profiles || []).find(p => p.id === pid);
          if (found) openProfileEditor(found, { isNew: false });
        } else if (action === 'delete') {
          handleCardDelete(pid, actionBtn);
        } else if (action === 'dismiss-test') {
          cardTestResults.delete(pid);
          renderMainPanel();
        }
        return;
      }

      if (ev.target.closest('#mqtt-insp-refresh')) {
        loadInspectorRecent();
      }
    });

    host.addEventListener('change', ev => {
      if (ev.target.id === 'mqtt-global-enabled') {
        const label = ev.target.closest('.mqtt-master-switch');
        const on = !!ev.target.checked;
        if (label) {
          label.classList.toggle('is-on', on);
          const dot = label.querySelector('.ev-dot');
          if (dot) dot.className = `ev-dot ${on ? 'ev-dot-ok' : 'ev-dot-off'}`;
          const strong = label.querySelector('strong');
          if (strong) strong.textContent = on ? 'Đang BẬT' : 'Đang TẮT';
        }
        return;
      }
      if (ev.target.id === 'mqtt-insp-profile') {
        inspectorProfileId = ev.target.value;
        loadInspectorRecent();
      }
    });

    host.addEventListener('submit', ev => {
      if (ev.target.closest('#mqtt-global-config-form')) {
        handleGlobalConfigSave(ev);
      }
    });

    host.addEventListener('toggle', ev => {
      if (ev.target.id === 'mqtt-inspector-details' && ev.target.open) {
        loadInspectorRecent({ silent: true });
      }
    }, true);
  }

  const dlg = $('mqtt-profile-dialog');
  if (dlg && !dlg.dataset.mqttEditorWired) {
    dlg.dataset.mqttEditorWired = '1';

    $('mqtt-profile-dialog-close')?.addEventListener('click', () => closeSheetModal(dlg));
    $('mqtt-ed-cancel-btn')?.addEventListener('click', () => closeSheetModal(dlg));
    $('mqtt-ed-test-btn')?.addEventListener('click', ev => handleEditorTestClick(ev.currentTarget));
    $('mqtt-profile-form')?.addEventListener('submit', handleEditorSubmit);

    dlg.addEventListener('click', ev => {
      if (ev.target.closest('#mqtt-ed-add-route')) {
        editorState.routes = collectRoutesFromDom();
        editorState.routes.push({
          name: `Luật ${editorState.routes.length + 1}`,
          enabled: true,
          event_types: ['human', 'vehicle', 'intrusion', 'line_cross'],
          states: ['start', 'end'],
          vendors: [],
          device_ids: [],
          tags: [],
          channels: [],
          cooldown_sec: 3,
          max_per_min: 30,
          topic_override: '',
          payload_preset_override: '',
        });
        renderRoutesList();
        schedulePreview(300);
        return;
      }

      const rmBtn = ev.target.closest('[data-mqtt-remove-route]');
      if (rmBtn) {
        const idx = parseInt(rmBtn.dataset.mqttRemoveRoute, 10);
        editorState.routes = collectRoutesFromDom();
        if (Number.isFinite(idx) && idx >= 0 && idx < editorState.routes.length) {
          editorState.routes.splice(idx, 1);
          renderRoutesList();
          schedulePreview(300);
        }
        return;
      }

      if (ev.target.closest('#mqtt-ed-preview-btn')) {
        runEditorPreview({ manual: true });
      }
    });

    const onFieldChange = ev => {
      const id = ev.target.id;
      if (
        id === 'mqtt-ed-auth-mode' ||
        id === 'mqtt-ed-broker-url' ||
        id === 'mqtt-ed-payload-preset' ||
        id === 'mqtt-ed-snapshot-policy' ||
        id === 'mqtt-ed-cmd-enabled'
      ) {
        syncEditorDynamicFields();
      }
      if (
        id === 'mqtt-ed-topic-prefix' ||
        id === 'mqtt-ed-topic-template' ||
        id === 'mqtt-ed-payload-preset' ||
        id === 'mqtt-ed-custom-template' ||
        id === 'mqtt-ed-emit-scalar' ||
        id === 'mqtt-ed-snapshot-policy' ||
        id === 'mqtt-ed-public-base-url' ||
        id === 'mqtt-preview-sample-type' ||
        id === 'mqtt-preview-sample-state' ||
        ev.target.closest('.mqtt-route-card')
      ) {
        schedulePreview(450);
      }
    };

    dlg.addEventListener('change', onFieldChange);
    dlg.addEventListener('input', ev => {
      if (ev.target.id === 'mqtt-ed-broker-url') syncEditorDynamicFields();
      if (
        ev.target.id === 'mqtt-ed-topic-prefix' ||
        ev.target.id === 'mqtt-ed-topic-template' ||
        ev.target.id === 'mqtt-ed-custom-template'
      ) {
        schedulePreview(550);
      }
    });
  }
}

export function initMqttRelayView({ onSummaryChange } = {}) {
  if (typeof onSummaryChange === 'function') {
    summaryCallback = onSummaryChange;
  }
  if (initialized) return;
  initialized = true;
  wireEvents();
}

export async function showMqttRelayPanel() {
  panelVisible = true;
  wireEvents();
  renderMainPanel();
  await loadProfiles();
}

export function hideMqttRelayPanel() {
  panelVisible = false;
  clearTimeout(editorState.previewTimer);
}
