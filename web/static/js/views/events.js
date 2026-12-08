/**
 * Global Events & Notifications Console (#events) + Shared Event Rendering Helpers.
 *
 * Displays:
 * 1. Header KPIs & Live Controls (EventBus ON/OFF switch, Collectors health ratio,
 *    Total/Retained events, Snapshot LRU RAM budget, Live SSE status, Poll Now).
 * 2. Collectors Health (collapsible per-camera 10-vendor connection status table).
 * 3. Live Real-Time Event Feed (SSE `/api/events/stream` + preload `/api/events/list`,
 *    filters by Camera / Vendor / Canonical Type / Search, inline JPEG thumbnail
 *    preview modal via `/api/events/snapshot?id=...`).
 * 4. EventBus Core & Notification Sinks Config (`GET/POST /api/events/config` +
 *    `POST /api/events/test-sink` for Telegram Bot & Outbound HMAC Webhook).
 */
import { api } from '../core/api.js';
import { buildApiUrl, resolveUrl } from '../core/url.js';
import { escapeHtml, formatDateTime, foldVietnamese, setBusy } from '../core/dom.js';
import { VENDORS, vendorShortLabel, vendorBadgeClass, normVendor } from '../core/vendors.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { showToast } from '../components/toast.js';
import { initMqttRelayView, showMqttRelayPanel, hideMqttRelayPanel } from './mqtt-relay.js';

const $ = id => document.getElementById(id);
const MAX_GLOBAL_FEED = 200;

/** Canonical EventBus V2 event types with Vietnamese labels and badge tones. */
export const CANONICAL_EVENT_TYPES = [
  { id: 'human', label: 'Người', icon: '🚶', tone: 'accent' },
  { id: 'vehicle', label: 'Xe cộ', icon: '🚗', tone: 'accent' },
  { id: 'intrusion', label: 'Xâm nhập', icon: '🚧', tone: 'danger' },
  { id: 'line_cross', label: 'Vượt rào', icon: '⚡', tone: 'danger' },
  { id: 'region_enter', label: 'Vào vùng', icon: '↘', tone: 'warn' },
  { id: 'region_exit', label: 'Rời vùng', icon: '↗', tone: 'warn' },
  { id: 'motion', label: 'Chuyển động', icon: '〰', tone: 'info' },
  { id: 'face', label: 'Khuôn mặt', icon: '👤', tone: 'accent' },
  { id: 'lpr', label: 'Biển số', icon: '🚘', tone: 'accent' },
  { id: 'pet', label: 'Thú cưng', icon: '🐾', tone: 'info' },
  { id: 'tamper', label: 'Che ống kính', icon: '🛡️', tone: 'danger' },
  { id: 'audio', label: 'Âm thanh', icon: '🔊', tone: 'warn' },
  { id: 'io_alarm', label: 'Báo động I/O', icon: '🚨', tone: 'danger' },
  { id: 'disk_full', label: 'Đầy ổ cứng', icon: '💾', tone: 'warn' },
  { id: 'disk_error', label: 'Lỗi lưu trữ', icon: '⚠️', tone: 'danger' },
  { id: 'videoloss', label: 'Mất hình', icon: '📵', tone: 'danger' },
  { id: 'camera_offline', label: 'Offline', icon: '🔴', tone: 'danger' },
  { id: 'camera_online', label: 'Online lại', icon: '🟢', tone: 'ok' },
  { id: 'net_error', label: 'Lỗi mạng', icon: '🌐', tone: 'warn' },
  { id: 'illegal_access', label: 'Truy cập trái phép', icon: '🔒', tone: 'danger' },
];

const EVENT_TYPE_MAP = new Map(CANONICAL_EVENT_TYPES.map(t => [t.id, t]));

/** Most commonly selected event types for Telegram / Webhook filter checkboxes. */
const SINK_FILTER_EVENT_TYPES = [
  'human', 'vehicle', 'intrusion', 'line_cross', 'motion',
  'face', 'lpr', 'tamper', 'io_alarm', 'videoloss', 'camera_offline', 'disk_error',
];

const COLLECTOR_MODE_LABELS = {
  native_stream: 'Luồng trực tiếp',
  stream: 'Luồng trực tiếp',
  onvif_pull: 'ONVIF PullPoint',
  onvif: 'ONVIF',
  longpoll: 'Long-Poll',
  webhook: 'Webhook đẩy',
  auth_error: 'Sai mật khẩu (đã dừng)',
  disabled: 'Tạm tắt',
  idle: 'Đang chờ',
};

const AUTH_ERROR_TOOLTIP = 'Đã tự động dừng kết nối (0 lần thử lại) để bảo vệ camera không bị khóa tài khoản do sai mật khẩu. Hãy cập nhật lại tài khoản/mật khẩu trong Kho camera để bộ thu tự nối lại.';

const SOURCE_LABELS = {
  native_stream: 'Native Stream',
  stream: 'Native Stream',
  onvif_pull: 'ONVIF',
  onvif: 'ONVIF',
  webhook: 'Webhook',
  longpoll: 'Long-Poll',
  audit: 'Hệ thống',
  supervisor: 'Supervisor',
  'inut-ai-edge': 'AI Edge',
};

export function eventTypeMeta(rawType) {
  const key = String(rawType || '').trim().toLowerCase();
  if (EVENT_TYPE_MAP.has(key)) return EVENT_TYPE_MAP.get(key);
  if (key.includes('human') || key.includes('person')) return EVENT_TYPE_MAP.get('human');
  if (key.includes('vehicle') || key.includes('car')) return EVENT_TYPE_MAP.get('vehicle');
  if (key.includes('cross') || key.includes('line') || key.includes('trip')) return EVENT_TYPE_MAP.get('line_cross');
  if (key.includes('intrusion') || key.includes('region') || key.includes('field')) return EVENT_TYPE_MAP.get('intrusion');
  if (key.includes('motion') || key.includes('vmd')) return EVENT_TYPE_MAP.get('motion');
  if (key.includes('offline')) return EVENT_TYPE_MAP.get('camera_offline');
  if (key.includes('online')) return EVENT_TYPE_MAP.get('camera_online');
  if (key.includes('loss')) return EVENT_TYPE_MAP.get('videoloss');
  return { id: key || 'event', label: rawType || 'Sự kiện', icon: '🔔', tone: 'neutral' };
}

export function eventStateMeta(rawState) {
  const s = String(rawState || '').trim().toLowerCase();
  if (s === 'start' || s === 'active' || s === 'on') return { code: 'start', label: 'Bắt đầu', cls: 'ev-state-start' };
  if (s === 'end' || s === 'stop' || s === 'inactive' || s === 'off') return { code: 'end', label: 'Kết thúc', cls: 'ev-state-end' };
  if (s === 'pulse') return { code: 'pulse', label: 'Tức thời', cls: 'ev-state-pulse' };
  return null;
}

export function eventSourceLabel(rawSource) {
  const key = String(rawSource || '').trim().toLowerCase();
  return SOURCE_LABELS[key] || (rawSource ? String(rawSource) : '—');
}

export function collectorModeLabel(rawMode) {
  const key = String(rawMode || '').trim().toLowerCase();
  return COLLECTOR_MODE_LABELS[key] || (rawMode ? String(rawMode) : '—');
}

export function resolveEventSnapshotUrl(ev) {
  if (!ev || typeof ev !== 'object') return '';
  const rawUrl = ev.snapshot_url || ev.snapshotUrl || '';
  if (rawUrl) {
    if (/^(data:|https?:\/\/)/i.test(rawUrl)) return rawUrl;
    return resolveUrl(String(rawUrl).replace(/^\/+/, ''));
  }
  if ((ev.has_snapshot || ev.hasSnapshot) && ev.id) {
    return buildApiUrl('api/events/snapshot', { id: ev.id });
  }
  const b64 = ev.snapshot_b64 || ev.snapshotB64 || '';
  if (b64) {
    return b64.startsWith('data:') ? b64 : `data:image/jpeg;base64,${b64}`;
  }
  return '';
}

export function renderEventTypeBadgeHtml(ev) {
  const rawType = ev?.event_type || ev?.eventType || 'event';
  const meta = eventTypeMeta(rawType);
  const st = eventStateMeta(ev?.state);
  const sub = ev?.sub_type || ev?.raw_sub_type || ev?.rawSubType || '';
  const extraRaw = rawType && rawType.toLowerCase() !== meta.id && rawType.toLowerCase() !== meta.label.toLowerCase()
    ? rawType
    : '';
  const showSub = sub && sub.toLowerCase() !== rawType.toLowerCase() && sub.toLowerCase() !== meta.id;
  const subLabel = [extraRaw, showSub ? sub : ''].filter(Boolean).join(' · ');
  return `<span class="ev-type-wrap">
    <span class="ev-pill ev-pill-${escapeHtml(meta.tone)}" title="${escapeHtml(rawType)}">${meta.icon} ${escapeHtml(meta.label)}</span>
    ${st ? `<span class="ev-state-pill ${escapeHtml(st.cls)}">${escapeHtml(st.label)}</span>` : ''}
    ${subLabel ? `<span class="muted ev-subtype">(${escapeHtml(subLabel)})</span>` : ''}
  </span>`;
}

export function renderEventThumbButtonHtml(ev) {
  const url = resolveEventSnapshotUrl(ev);
  if (!url) return '<span class="muted">—</span>';
  const cam = ev.device_name || ev.deviceName || ev.device_id || ev.deviceId || 'Camera';
  const meta = eventTypeMeta(ev.event_type || ev.eventType);
  const ts = ev.timestamp || ev.received_at || ev.receivedAt || '';
  const caption = `${cam} · ${meta.label}${ts ? ' · ' + formatDateTime(ts) : ''}`;
  return `<button type="button" class="ev-thumb-btn" data-ev-snap-url="${escapeHtml(url)}" data-ev-snap-caption="${escapeHtml(caption)}" data-testid="ev-thumb-btn" title="Xem ảnh chụp sự kiện">
    <img class="ev-thumb-img" src="${escapeHtml(url)}" alt="Ảnh sự kiện ${escapeHtml(meta.label)}" loading="lazy">
    <span class="ev-thumb-fallback" aria-hidden="true">📷</span>
  </button>`;
}

/** Opens the clean event snapshot lightbox modal (shared by #events and detail/ai.js). */
export function openEventSnapshotModal(url, caption) {
  if (!url) return;
  const dlg = $('ev-snapshot-dialog');
  if (!dlg) return;
  const img = $('ev-snapshot-img');
  const title = $('ev-snapshot-title');
  const errEl = $('ev-snapshot-err');
  const dlLink = $('ev-snapshot-download');

  if (title) title.textContent = caption || 'Ảnh chụp sự kiện';
  if (errEl) { errEl.hidden = true; errEl.textContent = ''; }
  if (dlLink) dlLink.href = url;
  if (img) {
    img.hidden = false;
    img.alt = caption || 'Ảnh chụp sự kiện';
    img.onload = () => { if (errEl) errEl.hidden = true; };
    img.onerror = () => {
      img.hidden = true;
      if (errEl) {
        errEl.hidden = false;
        errEl.textContent = 'Ảnh chụp không còn trong bộ đệm LRU (chỉ giữ ảnh sự kiện gần nhất).';
      }
    };
    img.src = url;
  }
  openSheetModal(dlg, { size: 'wide', mobileSheet: true });
}

/* ---------- Config Key Normalization (PascalCase <-> snake_case safe) ---------- */

function pickCfg(obj, pascal, snake, fallback) {
  if (!obj || typeof obj !== 'object') return fallback;
  if (obj[pascal] !== undefined) return obj[pascal];
  if (obj[snake] !== undefined) return obj[snake];
  return fallback;
}

function normalizeEventTypesList(raw) {
  if (Array.isArray(raw)) return raw.map(s => String(s || '').trim().toLowerCase()).filter(Boolean);
  if (typeof raw === 'string' && raw.trim()) {
    return raw.split(',').map(s => s.trim().toLowerCase()).filter(Boolean);
  }
  return [];
}

function fmtCacheBytes(bytes) {
  const n = Number(bytes || 0);
  if (n <= 0) return '0 KB';
  if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(2)} MB`;
  return `${Math.round(n / 1024)} KB`;
}

function cameraDetailHref(deviceId) {
  return '#cameras/cam/' + encodeURIComponent(deviceId) + '/ai';
}

/* ---------- View State ---------- */

let bound = false;
let active = false;
let activeSubTab = 'live';
let sseHandle = null;
let statusCache = null;
let configCache = null;
let mqttSummaryOverride = null;
let feedEvents = [];
let feedPaused = false;
let filters = {
  deviceId: '',
  vendor: '',
  eventType: '',
  query: '',
};

function normalizeSubTab(raw) {
  const s = String(raw || '').trim().toLowerCase();
  if (s === 'mqtt' || s === 'relay') return 'mqtt';
  if (s === 'sinks' || s === 'config') return 'sinks';
  return 'live';
}

function readSubTabFromHash() {
  const clean = (location.hash || '').replace(/^#/, '').replace(/^\/+/, '');
  const parts = clean.split('/');
  if (parts[0] === 'events' && parts[1]) return normalizeSubTab(parts[1]);
  return 'live';
}

function resolveMqttSummary(st, cfg) {
  if (mqttSummaryOverride) return mqttSummaryOverride;
  const hasRelayTotals = st && (st.mqtt_profiles_total !== undefined || st.mqtt_profiles_connected !== undefined);
  if (hasRelayTotals) {
    return {
      connected: Number(st.mqtt_profiles_connected || 0),
      total: Number(st.mqtt_profiles_total || 0),
      enabled: !!st.mqtt_enabled,
    };
  }
  const mqttOn = !!(st?.mqtt_enabled ?? pickCfg(cfg, 'MQTTEnabled', 'mqtt_enabled', false));
  const mqttConn = !!st?.mqtt_connected;
  return {
    connected: mqttConn ? 1 : 0,
    total: mqttOn ? 1 : 0,
    enabled: mqttOn,
  };
}

function updateMqttTabPill(summary) {
  const pill = $('ev-tab-mqtt-pill');
  if (!pill) return;
  const conn = Number(summary?.connected ?? 0);
  const total = Number(summary?.total ?? 0);
  pill.textContent = `${conn}/${total}`;
  pill.className = 'ev-subtab-pill' + (conn > 0 ? ' is-ok' : (total > 0 ? ' is-warn' : ''));
  pill.title = total > 0
    ? `${conn}/${total} broker MQTT đang kết nối`
    : 'Chưa có broker MQTT nào được kích hoạt';
}

function applySubTab(tab, { syncHash = false, forceMount = false } = {}) {
  const next = normalizeSubTab(tab);
  const prev = activeSubTab;
  activeSubTab = next;

  document.querySelectorAll('#ev-subtabs [data-ev-tab]').forEach(btn => {
    const isSel = btn.dataset.evTab === next;
    btn.classList.toggle('is-active', isSel);
    btn.setAttribute('aria-selected', isSel ? 'true' : 'false');
  });

  const colHost = $('ev-collectors-host');
  const feedCard = $('ev-feed-section');
  const cfgHost = $('ev-config-host');
  const mqttPanel = $('ev-mqtt-panel');

  // Keep #ev-config-host visible on default 'live' tab so existing Playwright
  // tests and quick-scroll operators access all EventBus/Telegram/Webhook controls
  // immediately; 'mqtt' isolates the Multi-Broker Relay Console and 'sinks' isolates
  // EventBus Core + Telegram + Webhook cleanly at the top.
  if (colHost) colHost.hidden = next !== 'live';
  if (feedCard) feedCard.hidden = next !== 'live';
  if (cfgHost) cfgHost.hidden = next === 'mqtt';
  if (mqttPanel) mqttPanel.hidden = next !== 'mqtt';

  if (next === 'mqtt' && (prev !== 'mqtt' || forceMount)) {
    showMqttRelayPanel();
  } else if (next !== 'mqtt' && prev === 'mqtt') {
    hideMqttRelayPanel();
  }

  if (syncHash) {
    const targetHash = next === 'live' ? '#events' : `#events/${next}`;
    if (location.hash !== targetHash) {
      location.hash = targetHash;
    }
  }
}

function getKnownCameras() {
  return window.__kspCamerasBridge?.getCameras?.() || [];
}

function setSseBadge(text, cls) {
  const el = $('ev-sse-badge');
  if (!el) return;
  el.textContent = text;
  el.className = 'badge' + (cls ? ' ' + cls : '');
}

function setConfigMsg(text, cls) {
  const el = $('ev-cfg-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

/* ---------- 1. Header KPIs & Controls ---------- */

function renderHeaderAndKpis(st, cfg) {
  const host = $('ev-kpis-host');
  const toggleBtn = $('ev-bus-toggle-btn');
  const enabled = !!(st?.enabled ?? pickCfg(cfg, 'Enabled', 'enabled', false));

  if (toggleBtn) {
    toggleBtn.classList.toggle('is-active', enabled);
    toggleBtn.setAttribute('aria-pressed', enabled ? 'true' : 'false');
    toggleBtn.innerHTML = enabled
      ? '<span class="ev-dot ev-dot-ok" aria-hidden="true"></span> EventBus: Đang BẬT'
      : '<span class="ev-dot ev-dot-off" aria-hidden="true"></span> EventBus: Đang TẮT';
  }

  if (!host) return;
  const collectors = Array.isArray(st?.collectors) ? st.collectors : [];
  const connCount = collectors.filter(c => c.connected).length;
  const totalCols = collectors.length;
  const totalEvents = st?.total_events ?? 0;
  const retained = st?.retained_count ?? feedEvents.length;
  const snapCount = st?.snapshot_cache_count ?? 0;
  const snapMax = st?.max_snapshot_cache ?? pickCfg(cfg, 'MaxSnapshotCache', 'max_snapshot_cache', 20);
  const snapBytes = st?.snapshot_cache_bytes ?? 0;
  const lastAt = st?.last_event_at && !String(st.last_event_at).startsWith('0001')
    ? formatDateTime(st.last_event_at)
    : 'Chưa có';

  const mqttOn = !!(st?.mqtt_enabled ?? pickCfg(cfg, 'MQTTEnabled', 'mqtt_enabled', false));
  const mqttConn = !!st?.mqtt_connected;
  const mqttSummary = resolveMqttSummary(st, cfg);
  updateMqttTabPill(mqttSummary);
  const mqttPillLabel = mqttSummary.total > 0
    ? `MQTT ${mqttSummary.connected}/${mqttSummary.total}`
    : (mqttConn ? 'MQTT ON' : (mqttOn ? 'MQTT Chờ' : 'MQTT Tắt'));
  const mqttPillTone = (mqttSummary.connected > 0 || mqttConn) ? 'ok' : ((mqttSummary.total > 0 || mqttOn) ? 'warn' : '');
  const hubOn = !!(st?.hub_push_enabled ?? pickCfg(cfg, 'HubPushEnabled', 'hub_push_enabled', false));
  const tgOn = !!(st?.telegram_enabled ?? pickCfg(cfg, 'TelegramEnabled', 'telegram_enabled', false));
  const whOn = !!(st?.webhook_enabled ?? pickCfg(cfg, 'WebhookEnabled', 'webhook_enabled', false));

  host.innerHTML = `<div class="kpi-grid ev-kpi-grid" data-testid="ev-kpi-grid">
    <div class="kpi-card">
      <div class="kpi-label">Bộ thu Camera (Collectors)</div>
      <div class="kpi-value" data-testid="ev-kpi-collectors">${escapeHtml(String(connCount))} / ${escapeHtml(String(totalCols))}</div>
      <div class="kpi-sub">${totalCols === 0 ? 'Chưa có camera hoạt động' : `${connCount} đang kết nối trực tuyến`}</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Sự kiện ghi nhận / Lưu giữ</div>
      <div class="kpi-value" data-testid="ev-kpi-total">${escapeHtml(String(totalEvents))} <span class="ev-kpi-dim">/ ${escapeHtml(String(retained))}</span></div>
      <div class="kpi-sub">Gần nhất: ${escapeHtml(lastAt)}</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Bộ đệm ảnh chụp (LRU)</div>
      <div class="kpi-value">${escapeHtml(String(snapCount))} / ${escapeHtml(String(snapMax))}</div>
      <div class="kpi-sub">RAM ảnh: ${escapeHtml(fmtCacheBytes(snapBytes))} (giới hạn 3 MB)</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Kênh gửi cảnh báo (Sinks)</div>
      <div class="ev-sink-pills">
        <button type="button" class="badge ev-pill-btn ${mqttPillTone}" data-ev-goto-tab="mqtt" title="Mở Trạm MQTT Đa Broker · Published: ${escapeHtml(String(st?.mqtt_published ?? 0))}">${escapeHtml(mqttPillLabel)}</button>
        <span class="badge ${hubOn ? 'ok' : ''}" title="Hub Pushed: ${escapeHtml(String(st?.hub_pushed ?? 0))}">Hub ${hubOn ? 'ON' : 'Tắt'}</span>
        <span class="badge ${tgOn ? 'ok' : ''}" title="Telegram đã gửi: ${escapeHtml(String(st?.telegram_sent ?? 0))}">Telegram ${tgOn ? `(${st?.telegram_sent ?? 0})` : 'Tắt'}</span>
        <span class="badge ${whOn ? 'ok' : ''}" title="Webhook đã gửi: ${escapeHtml(String(st?.webhook_sent ?? 0))}">Webhook ${whOn ? `(${st?.webhook_sent ?? 0})` : 'Tắt'}</span>
      </div>
      <div class="kpi-sub">MQTT: ${escapeHtml(String(st?.mqtt_published ?? 0))} · Hub: ${escapeHtml(String(st?.hub_pushed ?? 0))}</div>
    </div>
  </div>`;
}

/* ---------- 2. Collectors Health ---------- */

function renderCollectorsHealth(st) {
  const host = $('ev-collectors-host');
  if (!host) return;
  const collectors = Array.isArray(st?.collectors) ? st.collectors : [];
  const connCount = collectors.filter(c => c.connected).length;
  const authErrCount = collectors.filter(c => String(c.mode || '').toLowerCase() === 'auth_error').length;
  const prevDetails = host.querySelector('details');
  const isOpen = prevDetails ? prevDetails.open : collectors.length > 0 && collectors.length <= 12;

  const rowsHtml = collectors.length === 0
    ? '<tr><td colspan="6" class="empty-hint">Chưa có bộ thu nào đang chạy. Bật EventBus và đảm bảo đã thêm camera vào kho.</td></tr>'
    : collectors.map(c => {
        const vClass = vendorBadgeClass(c.vendor);
        const vLabel = vendorShortLabel(c.vendor);
        const isAuthErr = String(c.mode || '').toLowerCase() === 'auth_error';
        const lastEv = c.last_event_at && !String(c.last_event_at).startsWith('0001')
          ? formatDateTime(c.last_event_at, true)
          : '';
        const errTxt = c.last_error || '';
        const modeBadge = isAuthErr
          ? `<span class="badge ev-badge-auth-err" data-testid="ev-collector-auth-error" title="${escapeHtml(AUTH_ERROR_TOOLTIP)}">🔒 Sai mật khẩu (đã dừng)</span>`
          : `<span class="badge info">${escapeHtml(collectorModeLabel(c.mode))}</span>`;
        const statusBadge = isAuthErr
          ? `<span class="badge err" title="${escapeHtml(AUTH_ERROR_TOOLTIP)}">Đã dừng (Khóa bảo vệ)</span>`
          : `<span class="badge ${c.connected ? 'ok' : 'warn'}">${c.connected ? 'Trực tuyến' : 'Chưa kết nối'}</span>`;
        return `<tr class="${isAuthErr ? 'ev-row-auth-err' : ''}">
          <td data-label="Camera">
            <a class="ev-cam-link" href="${escapeHtml(cameraDetailHref(c.device_id))}">
              <strong>${escapeHtml(c.device_name || c.device_id)}</strong>
            </a>
            <div class="muted mono ev-sub-line">${escapeHtml(c.host || c.device_id)}</div>
          </td>
          <td data-label="Hãng"><span class="badge ${escapeHtml(vClass)}">${escapeHtml(vLabel)}</span></td>
          <td data-label="Chế độ">${modeBadge}</td>
          <td data-label="Trạng thái">${statusBadge}</td>
          <td data-label="Sự kiện" class="mono">
            <strong>${escapeHtml(String(c.events_total ?? 0))}</strong>
            ${lastEv ? `<div class="muted ev-sub-line">${escapeHtml(lastEv)}</div>` : ''}
          </td>
          <td data-label="Lỗi gần nhất">
            ${errTxt
              ? `<span class="ev-err-text" title="${escapeHtml(errTxt)}">${escapeHtml(errTxt)}</span>`
              : '<span class="muted">—</span>'}
          </td>
        </tr>`;
      }).join('');

  host.innerHTML = `<details class="card ev-collectors-card" data-testid="ev-collectors-section"${isOpen ? ' open' : ''}>
    <summary class="ev-collectors-summary">
      <div class="ev-collectors-summary-left">
        <span class="card-title" style="margin:0;">Trạng thái kết nối Camera (Collectors)</span>
        <span class="badge ${connCount > 0 ? 'ok' : ''}">${escapeHtml(String(connCount))} / ${escapeHtml(String(collectors.length))} đang kết nối</span>
        ${authErrCount > 0 ? `<span class="badge ev-badge-auth-err" title="${escapeHtml(AUTH_ERROR_TOOLTIP)}">🔒 ${escapeHtml(String(authErrCount))} sai mật khẩu</span>` : ''}
      </div>
      <span class="muted ev-collapse-hint">Nhấn để mở/thu gọn</span>
    </summary>
    <div class="table-wrap section-gap">
      <table class="reflow ev-collectors-table" data-testid="ev-collectors-table">
        <thead>
          <tr>
            <th>Camera</th>
            <th>Hãng</th>
            <th>Chế độ thu</th>
            <th>Trạng thái</th>
            <th>Sự kiện</th>
            <th>Lỗi gần nhất</th>
          </tr>
        </thead>
        <tbody>${rowsHtml}</tbody>
      </table>
    </div>
  </details>`;
}

/* ---------- 3. Live Event Feed & Filters ---------- */

function syncFilterOptions() {
  const camSel = $('ev-filter-camera');
  const vendorSel = $('ev-filter-vendor');
  const typeSel = $('ev-filter-type');

  if (camSel) {
    const camMap = new Map();
    for (const c of getKnownCameras()) {
      camMap.set(c.id, c.name || c.host || c.id);
    }
    for (const c of (statusCache?.collectors || [])) {
      if (c.device_id && !camMap.has(c.device_id)) camMap.set(c.device_id, c.device_name || c.host || c.device_id);
    }
    for (const ev of feedEvents) {
      const id = ev.device_id || ev.deviceId;
      if (id && !camMap.has(id)) camMap.set(id, ev.device_name || ev.deviceName || ev.host || id);
    }
    const prev = filters.deviceId;
    camSel.innerHTML = '<option value="">Tất cả camera</option>' +
      Array.from(camMap.entries()).map(([id, name]) =>
        `<option value="${escapeHtml(id)}"${id === prev ? ' selected' : ''}>${escapeHtml(name)}</option>`
      ).join('');
  }

  if (vendorSel && vendorSel.options.length <= 1) {
    vendorSel.innerHTML = '<option value="">Tất cả hãng (10)</option>' +
      VENDORS.map(v => `<option value="${escapeHtml(v.id)}">${escapeHtml(v.short)}</option>`).join('');
    vendorSel.value = filters.vendor;
  }

  if (typeSel && typeSel.options.length <= 1) {
    typeSel.innerHTML = '<option value="">Tất cả loại sự kiện</option>' +
      CANONICAL_EVENT_TYPES.map(t => `<option value="${escapeHtml(t.id)}">${t.icon} ${escapeHtml(t.label)}</option>`).join('');
    typeSel.value = filters.eventType;
  }
}

function matchesFeedFilters(ev) {
  if (filters.deviceId) {
    const devId = ev.device_id || ev.deviceId || '';
    if (devId !== filters.deviceId) return false;
  }
  if (filters.vendor) {
    const v = normVendor(ev.vendor);
    if (v !== filters.vendor) return false;
  }
  if (filters.eventType) {
    const t = eventTypeMeta(ev.event_type || ev.eventType).id;
    if (t !== filters.eventType && String(ev.event_type || '').toLowerCase() !== filters.eventType) return false;
  }
  if (filters.query) {
    const needle = foldVietnamese(filters.query).toLowerCase();
    const hay = foldVietnamese([
      ev.device_name, ev.deviceName, ev.device_id, ev.deviceId,
      ev.host, ev.vendor, ev.event_type, ev.eventType,
      eventTypeMeta(ev.event_type || ev.eventType).label,
      ev.sub_type, ev.raw_sub_type, ev.summary, ev.source,
    ].filter(Boolean).join(' ')).toLowerCase();
    if (!hay.includes(needle)) return false;
  }
  return true;
}

function renderFeedRows(newEventId = '') {
  const tbody = $('ev-feed-tbody');
  const countEl = $('ev-feed-count');
  if (!tbody) return;

  const filtered = feedEvents.filter(matchesFeedFilters);
  if (countEl) {
    countEl.textContent = filtered.length === feedEvents.length
      ? `${feedEvents.length} sự kiện`
      : `${filtered.length} / ${feedEvents.length} sự kiện`;
  }

  if (!filtered.length) {
    tbody.innerHTML = `<tr><td colspan="5" class="empty-hint">${
      feedEvents.length
        ? 'Không có sự kiện nào khớp bộ lọc hiện tại.'
        : 'Chưa ghi nhận sự kiện nào. Khi camera phát hiện Người / Xe / Chuyển động, sự kiện sẽ xuất hiện trực tiếp tại đây.'
    }</td></tr>`;
    return;
  }

  tbody.innerHTML = filtered.map(ev => {
    const ts = ev.timestamp || ev.received_at || ev.receivedAt || '';
    const devId = ev.device_id || ev.deviceId || '';
    const camName = ev.device_name || ev.deviceName || ev.host || devId || 'Camera';
    const ch = Number(ev.channel || 0);
    const chText = ch > 0 ? `K${ch}` : (ev.channel_key || 'Hệ thống');
    const vClass = vendorBadgeClass(ev.vendor);
    const vShort = vendorShortLabel(ev.vendor || 'onvif');
    const isFresh = newEventId && ev.id && ev.id === newEventId;

    return `<tr class="${isFresh ? 'ev-row-fresh' : ''}" data-ev-id="${escapeHtml(ev.id || '')}">
      <td data-label="Thời gian" class="mono ev-col-time">${escapeHtml(formatDateTime(ts))}</td>
      <td data-label="Camera">
        <div class="ev-cam-cell">
          ${devId
            ? `<a class="ev-cam-link" href="${escapeHtml(cameraDetailHref(devId))}"><strong>${escapeHtml(camName)}</strong></a>`
            : `<strong>${escapeHtml(camName)}</strong>`}
          <div class="ev-cam-meta">
            <span class="badge ${escapeHtml(vClass)}">${escapeHtml(vShort)}</span>
            <span class="muted">${escapeHtml(chText)}</span>
          </div>
        </div>
      </td>
      <td data-label="Loại sự kiện">
        ${renderEventTypeBadgeHtml(ev)}
        ${ev.summary ? `<div class="muted ev-sub-line">${escapeHtml(ev.summary)}</div>` : ''}
      </td>
      <td data-label="Nguồn"><span class="badge">${escapeHtml(eventSourceLabel(ev.source))}</span></td>
      <td data-label="Ảnh chụp" class="ev-col-snap">${renderEventThumbButtonHtml(ev)}</td>
    </tr>`;
  }).join('');
}

/* ---------- 4. EventBus & Sinks Config Form ---------- */

function renderEventTypeCheckboxes(prefix, selectedList) {
  const sel = new Set(normalizeEventTypesList(selectedList));
  return SINK_FILTER_EVENT_TYPES.map(id => {
    const meta = eventTypeMeta(id);
    const cid = `${prefix}-ev-${id}`;
    return `<label class="ev-type-check" for="${escapeHtml(cid)}">
      <input type="checkbox" id="${escapeHtml(cid)}" data-sink-ev-group="${escapeHtml(prefix)}" value="${escapeHtml(id)}"${sel.has(id) ? ' checked' : ''}>
      <span>${meta.icon} ${escapeHtml(meta.label)}</span>
    </label>`;
  }).join('');
}

function renderConfigForm(cfg, st) {
  const host = $('ev-config-host');
  if (!host) return;

  const enabled = !!pickCfg(cfg, 'Enabled', 'enabled', st?.enabled ?? true);
  const boxId = pickCfg(cfg, 'BoxID', 'box_id', st?.box_id || '');
  const pollSec = pickCfg(cfg, 'PollIntervalSeconds', 'poll_interval_seconds', st?.poll_interval_seconds ?? 2);
  const cooldownSec = pickCfg(cfg, 'CooldownSeconds', 'cooldown_seconds', st?.cooldown_seconds ?? 5);
  const captureSnaps = pickCfg(cfg, 'CaptureSnapshots', 'capture_snapshots', st?.capture_snapshots ?? true);
  const maxSnapCache = pickCfg(cfg, 'MaxSnapshotCache', 'max_snapshot_cache', st?.max_snapshot_cache ?? 20);
  const maxRetained = pickCfg(cfg, 'MaxRetainedEvents', 'max_retained_events', 200);

  const mqttEnabled = !!pickCfg(cfg, 'MQTTEnabled', 'mqtt_enabled', st?.mqtt_enabled ?? false);
  const mqttHost = pickCfg(cfg, 'MQTTBrokerHost', 'mqtt_broker_host', '127.0.0.1');
  const mqttPort = pickCfg(cfg, 'MQTTBrokerPort', 'mqtt_broker_port', 12369);
  const mqttTopic = pickCfg(cfg, 'MQTTTopicPrefix', 'mqtt_topic_prefix', st?.mqtt_topic_prefix || 'kspcam/events');
  const mqttUser = pickCfg(cfg, 'MQTTUsername', 'mqtt_username', '');
  const mqttPassSet = !!(cfg?.mqtt_password_set ?? cfg?.MQTTPasswordSet);
  const mqttSnap = !!pickCfg(cfg, 'MQTTIncludeSnapshot', 'mqtt_include_snapshot', false);

  const hubEnabled = !!pickCfg(cfg, 'HubPushEnabled', 'hub_push_enabled', st?.hub_push_enabled ?? false);
  const hubUrl = pickCfg(cfg, 'HubURL', 'hub_url', st?.hub_url || '');
  const hubSecretSet = !!(cfg?.hub_secret_set ?? cfg?.HubSecretSet);

  const tgEnabled = !!pickCfg(cfg, 'TelegramEnabled', 'telegram_enabled', st?.telegram_enabled ?? false);
  const tgTokenSet = !!(cfg?.telegram_bot_token_set ?? cfg?.TelegramBotTokenSet);
  const tgChatId = pickCfg(cfg, 'TelegramChatID', 'telegram_chat_id', '');
  const tgEventTypes = pickCfg(cfg, 'TelegramEventTypes', 'telegram_event_types', []);
  const tgMinInterval = pickCfg(cfg, 'TelegramMinIntervalSec', 'telegram_min_interval_sec', 10);
  const tgIncludePhoto = pickCfg(cfg, 'TelegramIncludePhoto', 'telegram_include_photo', true);

  const whEnabled = !!pickCfg(cfg, 'WebhookEnabled', 'webhook_enabled', st?.webhook_enabled ?? false);
  const whUrl = pickCfg(cfg, 'WebhookURL', 'webhook_url', st?.webhook_url || '');
  const whSecretSet = !!(cfg?.webhook_secret_set ?? cfg?.WebhookSecretSet);
  const whEventTypes = pickCfg(cfg, 'WebhookEventTypes', 'webhook_event_types', []);
  const whTimeout = pickCfg(cfg, 'WebhookTimeoutSec', 'webhook_timeout_sec', 5);

  host.innerHTML = `<form class="card ev-config-card" id="ev-full-config-form" data-testid="ev-config-section">
    <div class="sys-panel-head">
      <div>
        <div class="card-title" style="margin:0;">Cấu hình EventBus &amp; Kênh cảnh báo (Sinks)</div>
        <p class="card-sub" style="margin:4px 0 0;">Lưu cấu hình trực tiếp và tự động bật/tắt các bộ thu camera ngay lập tức không cần khởi động lại dịch vụ.</p>
      </div>
      <div class="sys-panel-actions">
        <button type="submit" class="btn btn-primary btn-sm" id="ev-cfg-save-top" data-testid="ev-cfg-save-top">Lưu cấu hình</button>
      </div>
    </div>

    <div class="ev-cfg-grid">
      <!-- Core EventBus -->
      <section class="pf-group ev-cfg-block">
        <header class="pf-group-head">
          <h4 class="pf-group-title">1. Lõi EventBus &amp; Bộ đệm ảnh</h4>
          <span class="badge ${enabled ? 'ok' : 'warn'}">${enabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
        </header>
        <div class="pf-group-body">
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-enabled">
              <input type="checkbox" id="ev-f-enabled" data-testid="ev-f-enabled"${enabled ? ' checked' : ''}>
              <span class="pf-toggle-label">Bật EventBus (thu thập sự kiện từ toàn bộ camera)</span>
            </label>
          </div>
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-capture">
              <input type="checkbox" id="ev-f-capture" data-testid="ev-f-capture"${captureSnaps ? ' checked' : ''}>
              <span class="pf-toggle-label">Tự động chụp ảnh sự kiện (lưu đệm LRU)</span>
            </label>
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-box-id">Box ID</label>
            <input id="ev-f-box-id" value="${escapeHtml(boxId)}" placeholder="inut_box_01">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-cooldown">Chống lặp — Cooldown (giây)</label>
            <input id="ev-f-cooldown" data-testid="ev-f-cooldown" type="number" min="0" max="300" value="${escapeHtml(String(cooldownSec))}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-poll">Chu kỳ Long-Poll (giây)</label>
            <input id="ev-f-poll" type="number" min="1" max="300" value="${escapeHtml(String(pollSec))}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-snap-cache">Số ảnh lưu đệm tối đa</label>
            <input id="ev-f-snap-cache" data-testid="ev-f-snap-cache" type="number" min="0" max="50" value="${escapeHtml(String(maxSnapCache))}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-max-retained">Số sự kiện giữ trong bộ nhớ</label>
            <input id="ev-f-max-retained" type="number" min="10" max="5000" value="${escapeHtml(String(maxRetained))}">
          </div>
        </div>
      </section>

      <!-- MQTT & Hub Push -->
      <section class="pf-group ev-cfg-block">
        <header class="pf-group-head">
          <h4 class="pf-group-title">2. MQTT Mặc định &amp; Hub Push</h4>
          <span class="badge ${st?.mqtt_connected ? 'ok' : ''}">${st?.mqtt_connected ? 'MQTT Đã kết nối' : 'MQTT Chưa kết nối'}</span>
        </header>
        <div class="pf-group-body">
          <div class="pf-row pf-row-wide ev-mqtt-relay-callout">
            <span class="muted" style="font-size:0.78rem;">Cần bắn tin đa Broker (iNut Go Industrial WSS/FRPC, FUXA <code>/state</code>, Spool chống mất tin)?</span>
            <button type="button" class="btn btn-secondary btn-sm" data-ev-goto-tab="mqtt">Mở Trạm MQTT (Relay) →</button>
          </div>
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-mqtt-enabled">
              <input type="checkbox" id="ev-f-mqtt-enabled"${mqttEnabled ? ' checked' : ''}>
              <span class="pf-toggle-label">Bật phát sự kiện lên MQTT Broker</span>
            </label>
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-mqtt-host">MQTT Host</label>
            <input id="ev-f-mqtt-host" value="${escapeHtml(mqttHost)}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-mqtt-port">MQTT Port</label>
            <input id="ev-f-mqtt-port" type="number" min="1" max="65535" value="${escapeHtml(String(mqttPort))}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-mqtt-topic">MQTT Topic Prefix</label>
            <input id="ev-f-mqtt-topic" value="${escapeHtml(mqttTopic)}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-mqtt-user">MQTT Username (tuỳ chọn)</label>
            <input id="ev-f-mqtt-user" autocomplete="off" value="${escapeHtml(mqttUser)}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-mqtt-pass">MQTT Password ${mqttPassSet ? '<span class="badge ok ev-secret-pill">Đã lưu</span>' : ''}</label>
            <input id="ev-f-mqtt-pass" type="password" autocomplete="new-password" value="" placeholder="${mqttPassSet ? 'Đã lưu mật khẩu — bỏ trống để giữ nguyên' : 'Nhập nếu broker yêu cầu'}">
          </div>
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-mqtt-snap">
              <input type="checkbox" id="ev-f-mqtt-snap"${mqttSnap ? ' checked' : ''}>
              <span class="pf-toggle-label">Đính kèm ảnh Base64 vào payload MQTT</span>
            </label>
          </div>
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-hub-enabled">
              <input type="checkbox" id="ev-f-hub-enabled"${hubEnabled ? ' checked' : ''}>
              <span class="pf-toggle-label">Bật đẩy sự kiện về Trung tâm (Hub Push)</span>
            </label>
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-hub-url">Hub URL</label>
            <input id="ev-f-hub-url" value="${escapeHtml(hubUrl)}" placeholder="https://hub.example/api/agent/events">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-hub-secret">Hub Secret ${hubSecretSet ? '<span class="badge ok ev-secret-pill">Đã lưu</span>' : ''}</label>
            <input id="ev-f-hub-secret" type="password" autocomplete="new-password" value="" placeholder="${hubSecretSet ? 'Đã lưu secret — bỏ trống để giữ nguyên' : 'Khoá xác thực Hub'}">
          </div>
        </div>
      </section>

      <!-- Telegram Bot Sink -->
      <section class="pf-group ev-cfg-block" data-testid="ev-sink-telegram">
        <header class="pf-group-head">
          <h4 class="pf-group-title">3. Cảnh báo Telegram Bot</h4>
          <span class="badge ${tgEnabled ? 'ok' : ''}">${tgEnabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
        </header>
        <div class="pf-group-body">
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-tg-enabled">
              <input type="checkbox" id="ev-f-tg-enabled" data-testid="ev-f-tg-enabled"${tgEnabled ? ' checked' : ''}>
              <span class="pf-toggle-label">Bật gửi cảnh báo qua Telegram Bot</span>
            </label>
          </div>
          <div class="field field-sm pf-row pf-row-wide">
            <label for="ev-f-tg-token">Bot Token ${tgTokenSet ? '<span class="badge ok ev-secret-pill" data-testid="ev-tg-token-saved">🔒 Đã lưu token</span>' : ''}</label>
            <input id="ev-f-tg-token" data-testid="ev-f-tg-token" type="password" autocomplete="new-password" value="" placeholder="${tgTokenSet ? 'Đã lưu token — bỏ trống để giữ nguyên' : '123456789:AAH...'}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-tg-chat">Chat ID (Nhóm / Cá nhân)</label>
            <input id="ev-f-tg-chat" data-testid="ev-f-tg-chat" value="${escapeHtml(tgChatId)}" placeholder="-1001234567890">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-tg-interval">Khoảng cách gửi tối thiểu (giây)</label>
            <input id="ev-f-tg-interval" data-testid="ev-f-tg-interval" type="number" min="0" max="3600" value="${escapeHtml(String(tgMinInterval))}">
          </div>
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-tg-photo">
              <input type="checkbox" id="ev-f-tg-photo" data-testid="ev-f-tg-photo"${tgIncludePhoto ? ' checked' : ''}>
              <span class="pf-toggle-label">Gửi kèm ảnh chụp sự kiện (sendPhoto)</span>
            </label>
          </div>
          <div class="pf-row pf-row-wide">
            <div class="ev-sub-head">Loại sự kiện gửi Telegram <span class="muted">(bỏ trống = gửi tất cả)</span></div>
            <div class="ev-type-check-grid">${renderEventTypeCheckboxes('tg', tgEventTypes)}</div>
          </div>
          <div class="pf-row pf-row-wide ev-sink-foot">
            <button type="button" class="btn btn-secondary btn-sm" id="ev-test-telegram-btn" data-testid="ev-test-telegram">📨 Gửi thử Telegram</button>
            <span class="msg" id="ev-test-tg-msg" style="margin:0;"></span>
          </div>
        </div>
      </section>

      <!-- Outbound HMAC Webhook Sink -->
      <section class="pf-group ev-cfg-block" data-testid="ev-sink-webhook">
        <header class="pf-group-head">
          <h4 class="pf-group-title">4. Outbound HMAC Webhook</h4>
          <span class="badge ${whEnabled ? 'ok' : ''}">${whEnabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
        </header>
        <div class="pf-group-body">
          <div class="pf-row pf-row-wide">
            <label class="pf-toggle-row" for="ev-f-wh-enabled">
              <input type="checkbox" id="ev-f-wh-enabled" data-testid="ev-f-wh-enabled"${whEnabled ? ' checked' : ''}>
              <span class="pf-toggle-label">Bật chuyển tiếp sự kiện tới Webhook ngoài (ký HMAC-SHA256)</span>
            </label>
          </div>
          <div class="field field-sm pf-row pf-row-wide">
            <label for="ev-f-wh-url">Webhook URL</label>
            <input id="ev-f-wh-url" data-testid="ev-f-wh-url" type="url" value="${escapeHtml(whUrl)}" placeholder="https://api.example.com/webhooks/camera-events">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-wh-secret">HMAC Secret ${whSecretSet ? '<span class="badge ok ev-secret-pill" data-testid="ev-wh-secret-saved">🔒 Đã lưu secret</span>' : ''}</label>
            <input id="ev-f-wh-secret" data-testid="ev-f-wh-secret" type="password" autocomplete="new-password" value="" placeholder="${whSecretSet ? 'Đã lưu secret — bỏ trống để giữ nguyên' : 'Chuỗi bí mật ký X-Kspcam-Signature'}">
          </div>
          <div class="field field-sm pf-row">
            <label for="ev-f-wh-timeout">Timeout gửi (giây)</label>
            <input id="ev-f-wh-timeout" data-testid="ev-f-wh-timeout" type="number" min="1" max="60" value="${escapeHtml(String(whTimeout))}">
          </div>
          <div class="pf-row pf-row-wide">
            <div class="ev-sub-head">Loại sự kiện gửi Webhook <span class="muted">(bỏ trống = gửi tất cả)</span></div>
            <div class="ev-type-check-grid">${renderEventTypeCheckboxes('wh', whEventTypes)}</div>
          </div>
          <div class="pf-row pf-row-wide ev-sink-foot">
            <button type="button" class="btn btn-secondary btn-sm" id="ev-test-webhook-btn" data-testid="ev-test-webhook">🔗 Gửi thử Webhook</button>
            <span class="msg" id="ev-test-wh-msg" style="margin:0;"></span>
          </div>
        </div>
      </section>
    </div>

    <div class="sys-form-footer">
      <div class="msg" id="ev-cfg-msg" style="margin:0;"></div>
      <button type="submit" class="btn btn-primary" id="ev-cfg-save-btn" data-testid="ev-cfg-save">Lưu cấu hình EventBus &amp; Kênh cảnh báo</button>
    </div>
  </form>`;
}

function collectCheckedEventTypes(group) {
  const out = [];
  document.querySelectorAll(`input[data-sink-ev-group="${group}"]:checked`).forEach(cb => {
    if (cb.value) out.push(cb.value);
  });
  return out;
}

function buildEventsConfigPayload() {
  const clamp = (v, min, max, fb) => {
    const n = parseInt(v, 10);
    return Number.isFinite(n) ? Math.max(min, Math.min(max, n)) : fb;
  };
  return {
    Enabled: !!$('ev-f-enabled')?.checked,
    BoxID: ($('ev-f-box-id')?.value || '').trim(),
    PollIntervalSeconds: clamp($('ev-f-poll')?.value, 1, 300, 2),
    CooldownSeconds: clamp($('ev-f-cooldown')?.value, 0, 300, 5),
    CaptureSnapshots: !!$('ev-f-capture')?.checked,
    MaxSnapshotCache: clamp($('ev-f-snap-cache')?.value, 0, 50, 20),
    MaxRetainedEvents: clamp($('ev-f-max-retained')?.value, 10, 5000, 200),
    MQTTEnabled: !!$('ev-f-mqtt-enabled')?.checked,
    MQTTBrokerHost: ($('ev-f-mqtt-host')?.value || '').trim() || '127.0.0.1',
    MQTTBrokerPort: clamp($('ev-f-mqtt-port')?.value, 1, 65535, 12369),
    MQTTTopicPrefix: ($('ev-f-mqtt-topic')?.value || '').trim() || 'kspcam/events',
    MQTTUsername: ($('ev-f-mqtt-user')?.value || '').trim(),
    // Send "" when untouched so the backend preserves existing encrypted secrets.
    MQTTPassword: ($('ev-f-mqtt-pass')?.value || '').trim(),
    MQTTIncludeSnapshot: !!$('ev-f-mqtt-snap')?.checked,
    HubPushEnabled: !!$('ev-f-hub-enabled')?.checked,
    HubURL: ($('ev-f-hub-url')?.value || '').trim(),
    HubSecret: ($('ev-f-hub-secret')?.value || '').trim(),
    TelegramEnabled: !!$('ev-f-tg-enabled')?.checked,
    TelegramBotToken: ($('ev-f-tg-token')?.value || '').trim(),
    TelegramChatID: ($('ev-f-tg-chat')?.value || '').trim(),
    TelegramEventTypes: collectCheckedEventTypes('tg'),
    TelegramMinIntervalSec: clamp($('ev-f-tg-interval')?.value, 0, 3600, 10),
    TelegramIncludePhoto: !!$('ev-f-tg-photo')?.checked,
    WebhookEnabled: !!$('ev-f-wh-enabled')?.checked,
    WebhookURL: ($('ev-f-wh-url')?.value || '').trim(),
    WebhookSecret: ($('ev-f-wh-secret')?.value || '').trim(),
    WebhookEventTypes: collectCheckedEventTypes('wh'),
    WebhookTimeoutSec: clamp($('ev-f-wh-timeout')?.value, 1, 60, 5),
    DisabledDevices: Array.isArray(configCache?.DisabledDevices || configCache?.disabled_devices)
      ? (configCache.DisabledDevices || configCache.disabled_devices)
      : [],
  };
}

/* ---------- Live SSE Connection ---------- */

function closeGlobalStream() {
  if (sseHandle) {
    sseHandle.close();
    sseHandle = null;
  }
}

function openGlobalStream() {
  closeGlobalStream();
  setSseBadge('🟢 Live SSE', 'ok');
  sseHandle = api.openEventSource('api/events/stream', {
    onMessage: ev => {
      if (!active) return;
      try {
        const item = JSON.parse(ev.data);
        if (!item || typeof item !== 'object') return;
        if (item.id && feedEvents.some(x => x.id === item.id)) return;
        feedEvents = [item, ...feedEvents].slice(0, MAX_GLOBAL_FEED);
        if (statusCache) {
          statusCache.total_events = (Number(statusCache.total_events) || 0) + 1;
          statusCache.retained_count = Math.min(MAX_GLOBAL_FEED, Math.max(Number(statusCache.retained_count) || 0, feedEvents.length));
          statusCache.last_event_at = item.received_at || item.timestamp || statusCache.last_event_at;
          if (item.has_snapshot || item.snapshot_url) {
            statusCache.snapshot_cache_count = Math.min(
              statusCache.max_snapshot_cache || 20,
              (Number(statusCache.snapshot_cache_count) || 0) + 1,
            );
          }
          renderHeaderAndKpis(statusCache, configCache);
        }
        syncFilterOptions();
        if (!feedPaused) renderFeedRows(item.id || '');
      } catch (_) {}
    },
    onError: () => setSseBadge('🟡 Đang kết nối lại...', 'warn'),
    onReconnect: () => {
      setSseBadge('🟢 Live SSE', 'ok');
      refreshEventsData({ silent: true });
    },
  });
}

/* ---------- Data Loading & Actions ---------- */

async function refreshEventsData({ silent = false } = {}) {
  const refreshBtn = $('ev-refresh-btn');
  if (!silent && refreshBtn) setBusy(refreshBtn, true, 'Đang tải...');
  try {
    const [statusRes, cfgRes, listRes] = await Promise.allSettled([
      api.get('api/events/status'),
      api.get('api/events/config'),
      api.get('api/events/list', { limit: 100 }),
    ]);
    if (!active) return;

    statusCache = statusRes.status === 'fulfilled'
      ? statusRes.value
      : (listRes.status === 'fulfilled' ? listRes.value?.status : statusCache) || {};
    if (cfgRes.status === 'fulfilled' && cfgRes.value) {
      configCache = cfgRes.value;
    }
    if (listRes.status === 'fulfilled' && Array.isArray(listRes.value?.events)) {
      feedEvents = listRes.value.events.slice(0, MAX_GLOBAL_FEED);
    }

    renderHeaderAndKpis(statusCache, configCache);
    renderCollectorsHealth(statusCache);
    syncFilterOptions();
    renderFeedRows();
    if (!silent || !$('ev-full-config-form')) {
      renderConfigForm(configCache || {}, statusCache || {});
    }
  } finally {
    if (!silent && refreshBtn && refreshBtn.isConnected) setBusy(refreshBtn, false);
  }
}

async function handleToggleEventBus(btn) {
  const curEnabled = !!(statusCache?.enabled ?? pickCfg(configCache, 'Enabled', 'enabled', false));
  const nextEnabled = !curEnabled;
  const payload = $('ev-full-config-form')
    ? { ...buildEventsConfigPayload(), Enabled: nextEnabled }
    : {
        ...(configCache || {}),
        Enabled: nextEnabled,
        MQTTPassword: '',
        HubSecret: '',
        TelegramBotToken: '',
        WebhookSecret: '',
      };
  delete payload.telegram_bot_token_set;
  delete payload.webhook_secret_set;
  delete payload.hub_secret_set;
  delete payload.mqtt_password_set;

  setBusy(btn, true, nextEnabled ? 'Đang bật...' : 'Đang tắt...');
  try {
    await api.post('api/events/config', payload);
    showToast(nextEnabled ? 'Đã BẬT EventBus.' : 'Đã TẮT EventBus.', 'ok');
    await refreshEventsData();
  } catch (err) {
    showToast('Lỗi đổi trạng thái EventBus: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handlePollNow(btn) {
  setBusy(btn, true, 'Đang quét...');
  try {
    const res = await api.post('api/events/poll', {});
    showToast(`Đã quét sự kiện (${res?.emitted ?? 0} sự kiện mới).`, 'ok');
    await refreshEventsData({ silent: true });
  } catch (err) {
    showToast('Lỗi quét sự kiện: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function handleConfigSave(ev) {
  ev.preventDefault();
  const btn = $('ev-cfg-save-btn');
  const topBtn = $('ev-cfg-save-top');
  const payload = buildEventsConfigPayload();
  setBusy(btn, true, 'Đang lưu...');
  if (topBtn) topBtn.disabled = true;
  setConfigMsg('');
  try {
    await api.post('api/events/config', payload);
    showToast('Đã lưu cấu hình EventBus & Kênh cảnh báo.', 'ok');
    await refreshEventsData();
    setConfigMsg('Đã lưu cấu hình thành công và áp dụng ngay cho các bộ thu & kênh cảnh báo.', 'ok');
  } catch (err) {
    setConfigMsg('Lỗi lưu cấu hình: ' + err.message, 'err');
    showToast('Lỗi lưu cấu hình EventBus: ' + err.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
    if (topBtn && topBtn.isConnected) topBtn.disabled = false;
  }
}

async function handleTestSink(sink, btn, msgId) {
  const msgEl = $(msgId);
  if (msgEl) { msgEl.textContent = ''; msgEl.className = 'msg'; }
  const label = sink === 'telegram' ? 'Telegram' : 'Webhook';
  setBusy(btn, true, 'Đang gửi thử...');
  try {
    const res = await api.post('api/events/test-sink', { sink });
    if (res && res.ok === false) {
      const errTxt = res.error || `Gửi thử ${label} thất bại`;
      if (msgEl) { msgEl.textContent = errTxt; msgEl.className = 'msg err'; }
      showToast(`${label}: ${errTxt}`, 'err');
    } else {
      const okTxt = res?.message || `Đã gửi sự kiện thử tới ${label} thành công!`;
      if (msgEl) { msgEl.textContent = okTxt; msgEl.className = 'msg ok'; }
      showToast(okTxt, 'ok');
    }
  } catch (err) {
    const errTxt = err?.message || `Lỗi gửi thử ${label}`;
    if (msgEl) { msgEl.textContent = errTxt; msgEl.className = 'msg err'; }
    showToast(`Lỗi gửi thử ${label}: ${errTxt}`, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

/* ---------- Lifecycle Exports ---------- */

export async function showEventsView(subTab) {
  const wasActive = active;
  active = true;
  const targetTab = subTab !== undefined && subTab !== '' ? normalizeSubTab(subTab) : readSubTabFromHash();
  applySubTab(targetTab, { forceMount: !wasActive });
  if (!wasActive) {
    await refreshEventsData();
    if (active && !sseHandle) openGlobalStream();
  }
}

export function hideEventsView() {
  active = false;
  hideMqttRelayPanel();
  closeGlobalStream();
}

export function initEventsView() {
  if (bound) return;
  bound = true;

  initMqttRelayView({
    onSummaryChange(summary) {
      mqttSummaryOverride = summary;
      updateMqttTabPill(summary);
      if (statusCache) {
        statusCache.mqtt_profiles_connected = summary.connected;
        statusCache.mqtt_profiles_total = summary.total;
        renderHeaderAndKpis(statusCache, configCache);
      }
    },
  });

  const view = $('view-events');
  $('ev-bus-toggle-btn')?.addEventListener('click', ev => handleToggleEventBus(ev.currentTarget));
  $('ev-poll-now-btn')?.addEventListener('click', ev => handlePollNow(ev.currentTarget));
  $('ev-refresh-btn')?.addEventListener('click', () => {
    refreshEventsData();
    if (activeSubTab === 'mqtt') showMqttRelayPanel();
  });

  $('ev-filter-camera')?.addEventListener('change', ev => {
    filters.deviceId = ev.currentTarget.value;
    renderFeedRows();
  });
  $('ev-filter-vendor')?.addEventListener('change', ev => {
    filters.vendor = ev.currentTarget.value;
    renderFeedRows();
  });
  $('ev-filter-type')?.addEventListener('change', ev => {
    filters.eventType = ev.currentTarget.value;
    renderFeedRows();
  });
  $('ev-filter-search')?.addEventListener('input', ev => {
    filters.query = ev.currentTarget.value.trim();
    renderFeedRows();
  });
  $('ev-filter-clear')?.addEventListener('click', () => {
    filters = { deviceId: '', vendor: '', eventType: '', query: '' };
    if ($('ev-filter-camera')) $('ev-filter-camera').value = '';
    if ($('ev-filter-vendor')) $('ev-filter-vendor').value = '';
    if ($('ev-filter-type')) $('ev-filter-type').value = '';
    if ($('ev-filter-search')) $('ev-filter-search').value = '';
    renderFeedRows();
  });
  $('ev-feed-pause-btn')?.addEventListener('click', ev => {
    feedPaused = !feedPaused;
    const btn = ev.currentTarget;
    btn.classList.toggle('is-active', feedPaused);
    btn.setAttribute('aria-pressed', feedPaused ? 'true' : 'false');
    btn.textContent = feedPaused ? '▶ Tiếp tục Live' : '⏸ Tạm dừng cuộn';
    if (!feedPaused) renderFeedRows();
  });

  view?.addEventListener('click', ev => {
    const tabBtn = ev.target.closest('#ev-subtabs [data-ev-tab]');
    if (tabBtn) {
      applySubTab(tabBtn.dataset.evTab, { syncHash: true });
      return;
    }
    const gotoTab = ev.target.closest('[data-ev-goto-tab]');
    if (gotoTab) {
      applySubTab(gotoTab.dataset.evGotoTab, { syncHash: true });
      return;
    }
    const thumb = ev.target.closest('[data-ev-snap-url]');
    if (thumb) {
      openEventSnapshotModal(thumb.dataset.evSnapUrl, thumb.dataset.evSnapCaption);
      return;
    }
    const testTg = ev.target.closest('#ev-test-telegram-btn');
    if (testTg) {
      handleTestSink('telegram', testTg, 'ev-test-tg-msg');
      return;
    }
    const testWh = ev.target.closest('#ev-test-webhook-btn');
    if (testWh) {
      handleTestSink('webhook', testWh, 'ev-test-wh-msg');
    }
  });

  view?.addEventListener('submit', ev => {
    if (ev.target.closest('#ev-full-config-form')) {
      handleConfigSave(ev);
    }
  });

  $('ev-snapshot-close')?.addEventListener('click', () => closeSheetModal($('ev-snapshot-dialog')));
}
