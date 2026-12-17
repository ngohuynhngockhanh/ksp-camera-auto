/**
 * Analytics 24h, AI Accuracy Breakdown, IN/OUT Tripwire Traffic, 16x9 Heatmap Overlay,
 * CSV/HTML & Daily Shift Reports, and Canonical snake_case LPR Barrier CRUD (#analytics -> #view-analytics).
 * Registered additively via window.KSPModules.registerView('analytics', ...).
 */
import { api } from '../core/api.js';
import { buildApiUrl } from '../core/url.js';
import { escapeHtml, formatDateTime, foldVietnamese, setBusy, showConfirm } from '../core/dom.js';
import { showToast } from '../components/toast.js';

const ANALYTICS_ICON = '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 3v18h18"/><rect x="7" y="10" width="3" height="7" rx="1"/><rect x="12" y="6" width="3" height="11" rx="1"/><rect x="17" y="13" width="3" height="4" rx="1"/></svg>';

const HEATMAP_COLS = 16;
const HEATMAP_ROWS = 9;
const HEATMAP_CELLS = HEATMAP_COLS * HEATMAP_ROWS;

const EVENT_LABELS = {
  human: 'Người',
  vehicle: 'Xe cộ',
  lpr: 'Biển số (LPR)',
  lpr_barrier: 'Barie LPR',
  tripwire_count: 'Đếm lượt vào/ra',
  fire: 'Cảnh báo cháy',
  smoke: 'Cảnh báo khói',
  fall: 'Phát hiện ngã',
  heatmap_snapshot: 'Bản đồ nhiệt',
  intrusion: 'Xâm nhập',
  line_cross: 'Vượt rào',
  face: 'Khuôn mặt',
  motion: 'Chuyển động',
  tamper: 'Che ống kính',
  io_alarm: 'Báo động I/O',
  camera_offline: 'Mất kết nối',
};

const LIST_TYPE_META = {
  whitelist: { label: 'Whitelist (Mở barie)', cls: 'w4-pill-ok' },
  vip: { label: 'VIP (Ưu tiên)', cls: 'w4-pill-warn' },
  blacklist: { label: 'Blacklist (Cảnh báo)', cls: 'w4-pill-danger' },
};

const st = {
  mounted: false,
  visible: false,
  activeTab: 'summary',   // 'summary' | 'barrier'
  hours: 24,
  deviceId: '',
  channel: 0,
  cameras: [],
  summary: null,
  heatmap: new Array(HEATMAP_CELLS).fill(0),
  heatmapOpacity: 0.72,
  heatmapShowGrid: true,
  hoverBarIdx: -1,
  plates: [],
  plateFilter: 'all',
  plateSearch: '',
  editingPlateNorm: '',
  resizeObs: null,
};

function isAdmin() {
  const role = window.__kspCore?.store?.get('session.role') || window.__kspBootState?.role;
  return role === 'admin';
}

function rootEl() {
  return document.getElementById('view-analytics');
}

function normalizePlate(raw) {
  return String(raw || '').toUpperCase().replace(/[^A-Z0-9]/g, '');
}

function timeRangeUnix() {
  const to = Math.floor(Date.now() / 1000);
  const from = to - Math.max(1, Number(st.hours) || 24) * 3600;
  return { from, to };
}

function pad2(n) {
  return String(n).padStart(2, '0');
}

function toDatetimeLocalValue(unixSec) {
  if (!unixSec || unixSec <= 0) return '';
  const d = new Date(unixSec * 1000);
  if (Number.isNaN(d.getTime())) return '';
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

function mountShell() {
  const host = rootEl();
  if (!host || st.mounted) return;
  st.mounted = true;

  host.innerHTML = `
    <div class="w4-header">
      <div class="w4-header-title">
        <h2>Phân tích AI, Bản đồ nhiệt &amp; Barie LPR</h2>
        <p class="w4-header-sub">Biểu đồ sự kiện 24 giờ, độ chính xác AI, lưu lượng vào/ra Tripwire, Heatmap 16×9, báo cáo ca và quản lý biển số Whitelist/Blacklist/VIP.</p>
      </div>
      <div class="w4-header-actions">
        <div class="w4-tab-bar" role="tablist" aria-label="Phân hệ Phân tích">
          <button type="button" class="w4-tab-btn active" data-an-tab="summary" role="tab" aria-selected="true">Thống kê &amp; Heatmap 16×9</button>
          <button type="button" class="w4-tab-btn" data-an-tab="barrier" role="tab" aria-selected="false">Biển số Barie (LPR)</button>
        </div>
        <button type="button" class="btn btn-sm btn-ghost" id="an-refresh-btn">Tải lại</button>
      </div>
    </div>

    <!-- TAB 1: ANALYTICS, HEATMAP & SHIFT REPORT -->
    <div id="an-panel-summary" style="display:flex;flex-direction:column;gap:var(--space-3);">
      <div class="an-filter-bar">
        <div class="field field-sm">
          <label for="an-hours">Khung thời gian</label>
          <select id="an-hours">
            <option value="6">6 giờ gần đây</option>
            <option value="24" selected>24 giờ gần đây</option>
            <option value="72">72 giờ (3 ngày)</option>
            <option value="168">7 ngày gần đây</option>
          </select>
        </div>
        <div class="field field-sm" style="flex:1 1 200px;">
          <label for="an-device">Camera</label>
          <select id="an-device"><option value="">Tất cả camera</option></select>
        </div>
        <div class="field field-sm" style="max-width:92px;min-width:80px;">
          <label for="an-channel">Kênh</label>
          <input id="an-channel" type="number" min="0" value="0">
        </div>
        <button type="button" class="btn btn-sm btn-primary" id="an-apply-filter">Cập nhật</button>
        <div class="w4-header-actions" style="margin-left:auto;">
          <button type="button" class="btn btn-sm btn-ghost" id="an-dl-csv">Tải CSV</button>
          <button type="button" class="btn btn-sm btn-ghost" id="an-dl-html">Tải / In HTML</button>
        </div>
      </div>

      <div class="kpi-grid" id="an-kpis">
        <div class="kpi-card"><div class="kpi-label">Tổng sự kiện</div><div class="kpi-value">—</div></div>
        <div class="kpi-card"><div class="kpi-label">Độ chính xác AI</div><div class="kpi-value">—</div></div>
        <div class="kpi-card"><div class="kpi-label">Lưu lượng Vào / Ra</div><div class="kpi-value">—</div></div>
        <div class="kpi-card"><div class="kpi-label">Điểm nóng Heatmap</div><div class="kpi-value">—</div></div>
      </div>

      <div class="an-grid-2">
        <div class="w4-card">
          <div class="w4-card-head">
            <h3 class="w4-card-title">Biểu đồ sự kiện theo giờ</h3>
            <span class="w4-pill" id="an-chart-total">0 sự kiện</span>
          </div>
          <div class="an-chart-wrap">
            <canvas class="an-chart-canvas" id="an-hourly-canvas"></canvas>
            <div class="an-chart-tooltip" id="an-hourly-tip" hidden></div>
          </div>
        </div>

        <div class="w4-card">
          <div class="w4-card-head">
            <h3 class="w4-card-title">Độ chính xác AI &amp; Lưu lượng Tripwire (Vào / Ra)</h3>
          </div>
          <div id="an-accuracy-box"></div>
          <div style="border-top:1px solid var(--border);padding-top:var(--space-2);">
            <div class="w4-card-sub" style="margin-bottom:8px;">Lưu lượng qua vạch Tripwire</div>
            <div class="an-traffic-boxes" id="an-traffic-box"></div>
          </div>
        </div>
      </div>

      <div class="an-grid-2">
        <div class="w4-card">
          <div class="w4-card-head">
            <div>
              <h3 class="w4-card-title">Bản đồ nhiệt hoạt động (Heatmap 16×9)</h3>
              <p class="w4-card-sub">Phân bố mật độ chuyển động 144 ô phủ lên ảnh camera thực tế.</p>
            </div>
            <div class="w4-header-actions">
              <label style="font-size:0.78rem;display:inline-flex;align-items:center;gap:6px;">
                Độ đậm
                <input id="an-hm-opacity" type="range" min="15" max="100" value="72" style="width:78px;">
              </label>
              <label style="font-size:0.78rem;display:inline-flex;align-items:center;gap:4px;">
                <input id="an-hm-grid" type="checkbox" checked> Lưới
              </label>
            </div>
          </div>
          <div class="an-heatmap-stage" id="an-hm-stage">
            <img class="an-heatmap-bg" id="an-hm-bg" alt="" hidden>
            <canvas class="an-heatmap-canvas" id="an-hm-canvas"></canvas>
            <div class="an-chart-tooltip" id="an-hm-tip" hidden></div>
          </div>
          <div class="an-heatmap-legend">
            <span id="an-hm-meta">Tổng mật độ: 0 · Cao nhất: 0</span>
            <span style="display:inline-flex;align-items:center;gap:6px;">
              Thấp <span class="an-heatmap-gradient"></span> Cao
            </span>
          </div>
        </div>

        <div class="w4-card">
          <div class="w4-card-head">
            <h3 class="w4-card-title">Phân loại cảnh báo theo sự kiện</h3>
          </div>
          <div class="an-bar-list" id="an-types-box">
            <div class="w4-empty">Chưa có dữ liệu sự kiện.</div>
          </div>
          <div style="border-top:1px solid var(--border);padding-top:var(--space-3);display:flex;flex-direction:column;gap:8px;">
            <div class="w4-card-head">
              <div>
                <h3 class="w4-card-title">Báo cáo ca hằng ngày (Daily Shift Report)</h3>
                <p class="w4-card-sub">Tổng hợp tỷ lệ camera online, ổ cứng, cảnh báo AI và lưu lượng Vào/Ra.</p>
              </div>
              <div class="w4-header-actions">
                <button type="button" class="btn btn-sm btn-ghost" id="an-shift-preview-btn">Xem trước</button>
                <button type="button" class="btn btn-sm btn-primary" id="an-shift-send-btn">Gửi Telegram</button>
              </div>
            </div>
            <div class="an-shift-preview" id="an-shift-preview" hidden></div>
          </div>
        </div>
      </div>
    </div>

    <!-- TAB 2: LPR BARRIER WHITELIST / BLACKLIST / VIP CRUD (canonical snake_case) -->
    <div id="an-panel-barrier" hidden style="display:flex;flex-direction:column;gap:var(--space-3);">
      <div class="w4-card" id="bp-form-card">
        <div class="w4-card-head">
          <h3 class="w4-card-title" id="bp-form-title">Thêm biển số vào danh sách Barie LPR</h3>
          <button type="button" class="btn btn-sm btn-ghost" id="bp-form-reset" hidden>Hủy sửa</button>
        </div>
        <form id="bp-form" class="bp-form-grid">
          <div class="field field-sm">
            <label for="bp-plate-raw">Biển số * <span class="muted" id="bp-norm-preview"></span></label>
            <input id="bp-plate-raw" required placeholder="VD: 30A-123.45" autocomplete="off">
          </div>
          <div class="field field-sm">
            <label for="bp-list-type">Phân loại *</label>
            <select id="bp-list-type" required>
              <option value="whitelist">Whitelist (Tự mở barie)</option>
              <option value="vip">VIP (Ưu tiên)</option>
              <option value="blacklist">Blacklist (Cảnh báo chặn)</option>
            </select>
          </div>
          <div class="field field-sm">
            <label for="bp-owner">Chủ xe / Bộ phận</label>
            <input id="bp-owner" placeholder="VD: Nguyễn Văn A">
          </div>
          <div class="field field-sm">
            <label for="bp-note">Ghi chú</label>
            <input id="bp-note" placeholder="VD: Xe giao hàng sáng">
          </div>
          <div class="field field-sm">
            <label for="bp-expires">Hạn dùng (để trống = vĩnh viễn)</label>
            <input id="bp-expires" type="datetime-local">
          </div>
          <div style="display:flex;gap:6px;">
            <button type="submit" class="btn btn-sm btn-primary" id="bp-save-btn">Lưu biển số</button>
          </div>
        </form>
      </div>

      <div class="w4-card">
        <div class="dv-toolbar" style="margin-bottom:0;">
          <div class="w4-tab-bar" role="tablist">
            <button type="button" class="w4-tab-btn active" data-bp-filter="all">Tất cả</button>
            <button type="button" class="w4-tab-btn" data-bp-filter="whitelist">Whitelist</button>
            <button type="button" class="w4-tab-btn" data-bp-filter="vip">VIP</button>
            <button type="button" class="w4-tab-btn" data-bp-filter="blacklist">Blacklist</button>
          </div>
          <div class="w4-header-actions" style="margin-left:auto;">
            <input id="bp-search" type="search" placeholder="Tìm biển số, chủ xe, ghi chú…" style="min-width:210px;">
            <span class="w4-pill" id="bp-count-pill">0 biển số</span>
          </div>
        </div>
        <div class="table-scroll">
          <table class="mini-table" id="bp-table">
            <thead>
              <tr>
                <th>Biển số</th>
                <th>Phân loại</th>
                <th>Chủ xe</th>
                <th>Ghi chú</th>
                <th>Hạn dùng</th>
                <th>Cập nhật</th>
                <th id="bp-th-actions">Thao tác</th>
              </tr>
            </thead>
            <tbody id="bp-tbody">
              <tr><td colspan="7" class="muted" style="text-align:center;padding:20px;">Đang tải danh sách biển số…</td></tr>
            </tbody>
          </table>
        </div>
      </div>
    </div>
  `;

  wireEvents(host);
}

function wireEvents(host) {
  host.querySelectorAll('[data-an-tab]').forEach(btn => {
    btn.addEventListener('click', () => switchTab(btn.dataset.anTab));
  });

  document.getElementById('an-refresh-btn')?.addEventListener('click', () => {
    if (st.activeTab === 'barrier') loadBarrierPlates();
    else loadSummaryAndHeatmap();
  });

  document.getElementById('an-apply-filter')?.addEventListener('click', () => {
    st.hours = Number(document.getElementById('an-hours')?.value || 24);
    st.deviceId = document.getElementById('an-device')?.value || '';
    st.channel = Math.max(0, parseInt(document.getElementById('an-channel')?.value, 10) || 0);
    loadSummaryAndHeatmap();
  });

  document.getElementById('an-dl-csv')?.addEventListener('click', () => downloadReport('csv'));
  document.getElementById('an-dl-html')?.addEventListener('click', () => downloadReport('html'));
  document.getElementById('an-shift-preview-btn')?.addEventListener('click', () => requestShiftReport(false));
  document.getElementById('an-shift-send-btn')?.addEventListener('click', () => requestShiftReport(true));

  // Heatmap controls
  document.getElementById('an-hm-opacity')?.addEventListener('input', ev => {
    st.heatmapOpacity = Math.max(0.15, Math.min(1, Number(ev.target.value) / 100));
    drawHeatmap();
  });
  document.getElementById('an-hm-grid')?.addEventListener('change', ev => {
    st.heatmapShowGrid = !!ev.target.checked;
    drawHeatmap();
  });

  // Canvas hover interactions
  const hmCanvas = document.getElementById('an-hm-canvas');
  hmCanvas?.addEventListener('pointermove', onHeatmapHover);
  hmCanvas?.addEventListener('pointerleave', () => {
    const tip = document.getElementById('an-hm-tip');
    if (tip) tip.hidden = true;
  });

  const barCanvas = document.getElementById('an-hourly-canvas');
  barCanvas?.addEventListener('pointermove', onHourlyHover);
  barCanvas?.addEventListener('pointerleave', () => {
    st.hoverBarIdx = -1;
    const tip = document.getElementById('an-hourly-tip');
    if (tip) tip.hidden = true;
    drawHourlyChart();
  });

  // Barrier CRUD
  const rawInput = document.getElementById('bp-plate-raw');
  rawInput?.addEventListener('input', () => {
    const norm = normalizePlate(rawInput.value);
    const prev = document.getElementById('bp-norm-preview');
    if (prev) prev.textContent = norm ? `(${norm})` : '';
  });
  document.getElementById('bp-form')?.addEventListener('submit', onSavePlate);
  document.getElementById('bp-form-reset')?.addEventListener('click', resetPlateForm);
  host.querySelectorAll('[data-bp-filter]').forEach(btn => {
    btn.addEventListener('click', () => {
      st.plateFilter = btn.dataset.bpFilter;
      host.querySelectorAll('[data-bp-filter]').forEach(b => b.classList.toggle('active', b.dataset.bpFilter === st.plateFilter));
      renderBarrierTable();
    });
  });
  document.getElementById('bp-search')?.addEventListener('input', ev => {
    st.plateSearch = ev.target.value || '';
    renderBarrierTable();
  });

  if (window.ResizeObserver) {
    st.resizeObs = new ResizeObserver(() => {
      if (st.visible && st.activeTab === 'summary') {
        drawHourlyChart();
        drawHeatmap();
      }
    });
    st.resizeObs.observe(host);
  }
}

function switchTab(tab) {
  st.activeTab = tab === 'barrier' ? 'barrier' : 'summary';
  const host = rootEl();
  host?.querySelectorAll('[data-an-tab]').forEach(b => {
    const act = b.dataset.anTab === st.activeTab;
    b.classList.toggle('active', act);
    b.setAttribute('aria-selected', act ? 'true' : 'false');
  });
  const sumPanel = document.getElementById('an-panel-summary');
  const bpPanel = document.getElementById('an-panel-barrier');
  if (sumPanel) sumPanel.hidden = st.activeTab !== 'summary';
  if (bpPanel) bpPanel.hidden = st.activeTab !== 'barrier';
  if (st.activeTab === 'barrier') loadBarrierPlates();
  else {
    drawHourlyChart();
    drawHeatmap();
  }
}

async function loadCameraSelect() {
  try {
    const cams = await api.get('api/cameras');
    st.cameras = Array.isArray(cams) ? cams : [];
  } catch (_) {
    st.cameras = window.__kspCamerasBridge?.getCameras?.() || [];
  }
  const sel = document.getElementById('an-device');
  if (!sel) return;
  const cur = st.deviceId;
  sel.innerHTML = '<option value="">Tất cả camera</option>' + st.cameras.map(c =>
    `<option value="${escapeHtml(c.id)}">${escapeHtml(c.name || c.host || c.id)}</option>`
  ).join('');
  sel.value = cur;
}

function normalizeSummary(raw) {
  const s = raw || {};
  const hourlyRaw = Array.isArray(s.hourly) ? s.hourly : (Array.isArray(s.buckets) ? s.buckets : []);
  const hourly = hourlyRaw.map((b, idx) => {
    const ts = Number(b.hour_bucket ?? b.hourBucket ?? b.ts ?? b.unix ?? 0);
    let label = String(b.label || b.hour || '');
    if (!label && ts > 0) {
      const d = new Date(ts * 1000);
      label = `${pad2(d.getHours())}:00`;
    }
    if (!label) label = `${pad2(idx % 24)}:00`;
    return {
      label,
      ts,
      count: Number(b.count ?? b.total ?? b.events ?? 0),
    };
  });

  const byType = s.by_type || s.byType || s.event_types || {};
  const accRaw = s.accuracy || s.ai_accuracy || {};
  const confirmed = Number(accRaw.confirmed ?? s.confirmed ?? 0);
  const falsePositive = Number(accRaw.false_positive ?? accRaw.falsePositive ?? s.false_positive ?? 0);
  const knownPerson = Number(accRaw.known_person ?? accRaw.knownPerson ?? 0);
  const guest = Number(accRaw.guest ?? 0);
  const labeled = confirmed + falsePositive;
  const rate = accRaw.rate != null
    ? Number(accRaw.rate)
    : (accRaw.accuracy_pct != null ? Number(accRaw.accuracy_pct) : (labeled > 0 ? (confirmed / labeled) * 100 : null));

  const trRaw = s.traffic || s.tripwire || {};
  const countIn = Number(trRaw.in ?? trRaw.total_in ?? s.traffic_in ?? 0);
  const countOut = Number(trRaw.out ?? trRaw.total_out ?? s.traffic_out ?? 0);
  const totalEvents = Number(s.total_events ?? s.total ?? hourly.reduce((a, b) => a + b.count, 0));

  return {
    totalEvents,
    hourly,
    byType,
    accuracy: { confirmed, falsePositive, knownPerson, guest, rate },
    traffic: { in: countIn, out: countOut, net: countIn - countOut },
  };
}

function normalizeHeatmap(raw) {
  const arr = Array.isArray(raw)
    ? raw
    : (raw?.grid || raw?.cells || raw?.heatmap || raw?.heatmap_16x9 || raw?.heatmap16x9 || []);
  const out = new Array(HEATMAP_CELLS).fill(0);
  for (let i = 0; i < Math.min(arr.length, HEATMAP_CELLS); i++) {
    out[i] = Math.max(0, Number(arr[i]) || 0);
  }
  return out;
}

async function loadSummaryAndHeatmap() {
  const { from, to } = timeRangeUnix();
  const sendBtn = document.getElementById('an-shift-send-btn');
  if (sendBtn) sendBtn.hidden = !isAdmin();

  try {
    const [sumRes, hmRes] = await Promise.all([
      api.get('api/reports/summary', { from, to, device: st.deviceId }).catch(() => null),
      api.get('api/reports/heatmap', { device: st.deviceId, channel: st.channel, from, to }).catch(() => null),
    ]);
    st.summary = normalizeSummary(sumRes);
    st.heatmap = normalizeHeatmap(hmRes);
  } catch (e) {
    showToast('Lỗi tải thống kê: ' + e.message, 'err');
  }

  renderKpis();
  renderAccuracyAndTraffic();
  renderEventTypes();
  updateHeatmapBackground();
  drawHourlyChart();
  drawHeatmap();
}

function renderKpis() {
  const box = document.getElementById('an-kpis');
  if (!box || !st.summary) return;
  const s = st.summary;
  const labeled = s.accuracy.confirmed + s.accuracy.falsePositive;
  let accPct = s.accuracy.rate;
  if (accPct !== null && labeled > 0) {
    const direct = (s.accuracy.confirmed / labeled) * 100;
    if (Math.abs(accPct * 100 - direct) < Math.abs(accPct - direct)) accPct = accPct * 100;
  } else if (accPct !== null && accPct > 0 && accPct <= 1) {
    accPct = accPct * 100;
  }
  const accTxt = accPct === null ? 'Chưa có nhãn' : `${accPct.toFixed(1)}%`;
  const hmSum = st.heatmap.reduce((a, b) => a + b, 0);
  const hmMax = Math.max(0, ...st.heatmap);

  box.innerHTML = `
    <div class="kpi-card">
      <div class="kpi-label">Tổng sự kiện (${st.hours}h)</div>
      <div class="kpi-value">${s.totalEvents.toLocaleString('vi-VN')}</div>
      <div class="kpi-sub">${Object.keys(s.byType).length} nhóm cảnh báo</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Độ chính xác AI</div>
      <div class="kpi-value" style="color:var(--success)">${escapeHtml(accTxt)}</div>
      <div class="kpi-sub">${s.accuracy.confirmed} đúng · ${s.accuracy.falsePositive} báo giả</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Lưu lượng Vào / Ra</div>
      <div class="kpi-value">${s.traffic.in} / ${s.traffic.out}</div>
      <div class="kpi-sub">Chênh lệch: ${s.traffic.net >= 0 ? '+' : ''}${s.traffic.net}</div>
    </div>
    <div class="kpi-card">
      <div class="kpi-label">Hoạt động Heatmap 16×9</div>
      <div class="kpi-value">${hmSum.toLocaleString('vi-VN')}</div>
      <div class="kpi-sub">Đỉnh ô nóng nhất: ${hmMax}</div>
    </div>
  `;
}

function renderAccuracyAndTraffic() {
  const accBox = document.getElementById('an-accuracy-box');
  const trBox = document.getElementById('an-traffic-box');
  if (!st.summary) return;

  const { confirmed, falsePositive, knownPerson, guest } = st.summary.accuracy;
  const totalFb = confirmed + falsePositive + knownPerson + guest;
  const pct = (v) => totalFb > 0 ? ((v / totalFb) * 100).toFixed(1) : '0.0';

  if (accBox) {
    accBox.innerHTML = `
      <div class="an-stacked-bar" aria-label="Phân bổ phản hồi AI">
        <div class="an-seg-ok" style="width:${pct(confirmed)}%" title="Đã xác nhận: ${confirmed}"></div>
        <div class="an-seg-fp" style="width:${pct(falsePositive)}%" title="Báo giả: ${falsePositive}"></div>
        <div class="an-seg-known" style="width:${pct(knownPerson)}%" title="Người quen: ${knownPerson}"></div>
        <div class="an-seg-guest" style="width:${pct(guest)}%" title="Khách: ${guest}"></div>
      </div>
      <div style="display:flex;flex-wrap:wrap;gap:6px;margin-top:10px;">
        <span class="w4-pill w4-pill-ok">Đúng: ${confirmed} (${pct(confirmed)}%)</span>
        <span class="w4-pill w4-pill-danger">Báo giả: ${falsePositive} (${pct(falsePositive)}%)</span>
        <span class="w4-pill w4-pill-accent">Người quen: ${knownPerson}</span>
        <span class="w4-pill w4-pill-warn">Khách: ${guest}</span>
      </div>
    `;
  }

  const tr = st.summary.traffic;
  if (trBox) {
    trBox.innerHTML = `
      <div class="an-traffic-box">
        <div class="an-traffic-num" style="color:var(--success)">${tr.in}</div>
        <div class="an-traffic-lbl">Lượt VÀO (IN)</div>
      </div>
      <div class="an-traffic-box">
        <div class="an-traffic-num" style="color:var(--warning)">${tr.out}</div>
        <div class="an-traffic-lbl">Lượt RA (OUT)</div>
      </div>
      <div class="an-traffic-box">
        <div class="an-traffic-num" style="color:var(--accent)">${tr.net >= 0 ? '+' : ''}${tr.net}</div>
        <div class="an-traffic-lbl">Hiện diện ròng</div>
      </div>
    `;
  }
}

function renderEventTypes() {
  const box = document.getElementById('an-types-box');
  if (!box || !st.summary) return;
  const entries = Object.entries(st.summary.byType || {})
    .map(([k, v]) => [k, Number(v) || 0])
    .filter(([, v]) => v > 0)
    .sort((a, b) => b[1] - a[1]);

  if (!entries.length) {
    box.innerHTML = '<div class="w4-empty">Chưa có sự kiện nào trong khung thời gian đã chọn.</div>';
    return;
  }
  const maxVal = Math.max(1, entries[0][1]);
  box.innerHTML = entries.slice(0, 10).map(([type, count]) => {
    const lbl = EVENT_LABELS[type] || type;
    const w = Math.max(3, Math.round((count / maxVal) * 100));
    return `
      <div class="an-bar-row">
        <span class="an-bar-label" title="${escapeHtml(lbl)}">${escapeHtml(lbl)}</span>
        <div class="an-bar-track"><div class="an-bar-fill" style="width:${w}%"></div></div>
        <span class="an-bar-val">${count}</span>
      </div>
    `;
  }).join('');
}

function drawHourlyChart() {
  const cv = document.getElementById('an-hourly-canvas');
  const totPill = document.getElementById('an-chart-total');
  if (!cv) return;
  const buckets = st.summary?.hourly || [];
  if (totPill) totPill.textContent = `${st.summary?.totalEvents || 0} sự kiện`;

  const w = Math.max(240, cv.clientWidth || 360);
  const h = Math.max(180, cv.clientHeight || 220);
  const dpr = Math.min(window.devicePixelRatio || 1, 2);
  cv.width = Math.round(w * dpr);
  cv.height = Math.round(h * dpr);

  const ctx = cv.getContext('2d');
  if (!ctx) return;
  const cs = getComputedStyle(document.documentElement);
  const accent = cs.getPropertyValue('--accent').trim() || '#38bdf8';
  const muted = cs.getPropertyValue('--muted').trim() || '#94a3b8';
  const border = cs.getPropertyValue('--border').trim() || '#334155';

  ctx.save();
  ctx.scale(dpr, dpr);
  ctx.clearRect(0, 0, w, h);

  const padL = 36, padR = 12, padT = 16, padB = 28;
  const plotW = Math.max(40, w - padL - padR);
  const plotH = Math.max(40, h - padT - padB);

  if (!buckets.length) {
    ctx.fillStyle = muted;
    ctx.font = '13px sans-serif';
    ctx.textAlign = 'center';
    ctx.fillText('Chưa có dữ liệu biểu đồ theo giờ', w / 2, h / 2);
    ctx.restore();
    return;
  }

  const maxV = Math.max(4, ...buckets.map(b => b.count));
  const steps = 4;
  ctx.font = '10px monospace';
  ctx.textBaseline = 'middle';
  for (let i = 0; i <= steps; i++) {
    const val = Math.round((maxV / steps) * i);
    const y = padT + plotH - (i / steps) * plotH;
    ctx.strokeStyle = border;
    ctx.globalAlpha = 0.45;
    ctx.beginPath();
    ctx.moveTo(padL, y + 0.5);
    ctx.lineTo(w - padR, y + 0.5);
    ctx.stroke();
    ctx.globalAlpha = 1;
    ctx.fillStyle = muted;
    ctx.textAlign = 'right';
    ctx.fillText(String(val), padL - 6, y);
  }

  const n = buckets.length;
  const slotW = plotW / n;
  const barW = Math.max(4, Math.min(24, slotW * 0.68));
  const labelEvery = Math.max(1, Math.ceil(n / 8));

  for (let i = 0; i < n; i++) {
    const b = buckets[i];
    const bh = Math.max(b.count > 0 ? 3 : 0, (b.count / maxV) * plotH);
    const x = padL + i * slotW + (slotW - barW) / 2;
    const y = padT + plotH - bh;
    ctx.fillStyle = i === st.hoverBarIdx ? '#f59e0b' : accent;
    ctx.globalAlpha = i === st.hoverBarIdx ? 1 : 0.86;
    if (ctx.roundRect) {
      ctx.beginPath();
      ctx.roundRect(x, y, barW, bh, [4, 4, 0, 0]);
      ctx.fill();
    } else {
      ctx.fillRect(x, y, barW, bh);
    }
    ctx.globalAlpha = 1;

    if (i % labelEvery === 0 || i === n - 1) {
      ctx.fillStyle = muted;
      ctx.textAlign = 'center';
      ctx.fillText(b.label.slice(0, 5), padL + i * slotW + slotW / 2, h - 12);
    }
  }
  ctx.restore();
}

function onHourlyHover(ev) {
  const cv = document.getElementById('an-hourly-canvas');
  const tip = document.getElementById('an-hourly-tip');
  const buckets = st.summary?.hourly || [];
  if (!cv || !tip || !buckets.length) return;
  const rect = cv.getBoundingClientRect();
  const padL = 36, padR = 12;
  const plotW = Math.max(40, rect.width - padL - padR);
  const relX = ev.clientX - rect.left - padL;
  const idx = Math.floor((relX / plotW) * buckets.length);
  if (idx < 0 || idx >= buckets.length) {
    tip.hidden = true;
    st.hoverBarIdx = -1;
    drawHourlyChart();
    return;
  }
  if (st.hoverBarIdx !== idx) {
    st.hoverBarIdx = idx;
    drawHourlyChart();
  }
  const b = buckets[idx];
  tip.hidden = false;
  tip.textContent = `${b.label} · ${b.count} sự kiện`;
}

/* ---------- 16x9 Heatmap Canvas Overlay ---------- */

function updateHeatmapBackground() {
  const img = document.getElementById('an-hm-bg');
  if (!img) return;
  if (!st.deviceId) {
    img.hidden = true;
    img.removeAttribute('src');
    return;
  }
  img.hidden = false;
  img.onerror = () => { img.hidden = true; };
  img.src = buildApiUrl('api/snapshot', { id: st.deviceId, channel: st.channel, stream: 1, t: Date.now() });
}

function heatColor(ratio, alphaScale) {
  const r = Math.max(0, Math.min(1, ratio));
  if (r <= 0.01) return 'rgba(0,0,0,0)';
  let R, G, B;
  if (r < 0.33) {
    const t = r / 0.33;
    R = Math.round(6 + t * 28);
    G = Math.round(182 + t * 15);
    B = Math.round(212 - t * 118);
  } else if (r < 0.66) {
    const t = (r - 0.33) / 0.33;
    R = Math.round(34 + t * 216);
    G = Math.round(197 + t * 7);
    B = Math.round(94 - t * 73);
  } else {
    const t = (r - 0.66) / 0.34;
    R = Math.round(250 - t * 11);
    G = Math.round(204 - t * 136);
    B = Math.round(21 + t * 47);
  }
  const a = (0.18 + r * 0.72) * alphaScale;
  return `rgba(${R},${G},${B},${a.toFixed(3)})`;
}

function drawHeatmap() {
  const cv = document.getElementById('an-hm-canvas');
  const meta = document.getElementById('an-hm-meta');
  if (!cv) return;
  const w = Math.max(320, cv.clientWidth || 480);
  const h = Math.max(180, cv.clientHeight || 270);
  const dpr = Math.min(window.devicePixelRatio || 1, 2);
  cv.width = Math.round(w * dpr);
  cv.height = Math.round(h * dpr);

  const ctx = cv.getContext('2d');
  if (!ctx) return;
  ctx.save();
  ctx.scale(dpr, dpr);
  ctx.clearRect(0, 0, w, h);

  const cw = w / HEATMAP_COLS;
  const ch = h / HEATMAP_ROWS;
  const maxVal = Math.max(0, ...st.heatmap);
  const sumVal = st.heatmap.reduce((a, b) => a + b, 0);
  if (meta) meta.textContent = `Tổng mật độ: ${sumVal.toLocaleString('vi-VN')} · Ô cao nhất: ${maxVal}`;

  if (maxVal > 0) {
    for (let row = 0; row < HEATMAP_ROWS; row++) {
      for (let col = 0; col < HEATMAP_COLS; col++) {
        const val = st.heatmap[row * HEATMAP_COLS + col];
        if (val <= 0) continue;
        const ratio = val / maxVal;
        const cx = (col + 0.5) * cw;
        const cy = (row + 0.5) * ch;
        const rad = Math.max(cw, ch) * 0.95;
        const grad = ctx.createRadialGradient(cx, cy, 2, cx, cy, rad);
        grad.addColorStop(0, heatColor(ratio, st.heatmapOpacity));
        grad.addColorStop(1, 'rgba(0,0,0,0)');
        ctx.fillStyle = grad;
        ctx.fillRect(cx - rad, cy - rad, rad * 2, rad * 2);
      }
    }
  } else {
    ctx.fillStyle = 'rgba(226,232,240,0.65)';
    ctx.font = '12px sans-serif';
    ctx.textAlign = 'center';
    ctx.fillText('Chưa có dữ liệu Heatmap 16×9 trong khoảng thời gian này', w / 2, h / 2);
  }

  if (st.heatmapShowGrid) {
    ctx.strokeStyle = 'rgba(255,255,255,0.12)';
    ctx.lineWidth = 1;
    ctx.beginPath();
    for (let c = 1; c < HEATMAP_COLS; c++) {
      const x = Math.round(c * cw) + 0.5;
      ctx.moveTo(x, 0);
      ctx.lineTo(x, h);
    }
    for (let r = 1; r < HEATMAP_ROWS; r++) {
      const y = Math.round(r * ch) + 0.5;
      ctx.moveTo(0, y);
      ctx.lineTo(w, y);
    }
    ctx.stroke();
  }
  ctx.restore();
}

function onHeatmapHover(ev) {
  const cv = document.getElementById('an-hm-canvas');
  const tip = document.getElementById('an-hm-tip');
  if (!cv || !tip) return;
  const rect = cv.getBoundingClientRect();
  const col = Math.max(0, Math.min(HEATMAP_COLS - 1, Math.floor(((ev.clientX - rect.left) / rect.width) * HEATMAP_COLS)));
  const row = Math.max(0, Math.min(HEATMAP_ROWS - 1, Math.floor(((ev.clientY - rect.top) / rect.height) * HEATMAP_ROWS)));
  const val = st.heatmap[row * HEATMAP_COLS + col] || 0;
  tip.hidden = false;
  tip.textContent = `Ô [C${col + 1}, H${row + 1}]: ${val} lượt`;
}

/* ---------- Report Download & Daily Shift Report ---------- */

function downloadReport(format) {
  const { from, to } = timeRangeUnix();
  const url = buildApiUrl('api/reports/export', { format, from, to, device: st.deviceId });
  if (format === 'html') {
    window.open(url, '_blank', 'noopener');
  } else {
    window.location.href = url;
  }
  showToast(`Đang xuất báo cáo định dạng ${format.toUpperCase()}…`, 'ok');
}

async function requestShiftReport(sendTelegram) {
  if (sendTelegram && !isAdmin()) {
    return showToast('Chỉ tài khoản Admin mới được gửi báo cáo Telegram.', 'err');
  }
  const btn = document.getElementById(sendTelegram ? 'an-shift-send-btn' : 'an-shift-preview-btn');
  const box = document.getElementById('an-shift-preview');
  setBusy(btn, true, sendTelegram ? 'Đang gửi…' : 'Đang tạo…');
  try {
    const res = await api.post('api/reports/shift-send', {
      hours: st.hours,
      device: st.deviceId,
      send_telegram: !!sendTelegram,
      preview: !sendTelegram,
    });
    const text = res?.message || res?.preview || res?.text || JSON.stringify(res, null, 2);
    if (box) {
      box.hidden = false;
      box.textContent = text;
    }
    if (sendTelegram) {
      showToast(res?.sent === false ? (res?.warning || 'Đã tạo báo cáo ca (Telegram chưa bật).') : 'Đã gửi báo cáo ca tới Telegram.', 'ok');
    } else {
      showToast('Đã tạo bản xem trước báo cáo ca.', 'ok');
    }
  } catch (e) {
    showToast('Lỗi báo cáo ca: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

/* ---------- Canonical snake_case LPR Barrier CRUD (/api/barrier/plates) ---------- */

function normalizeBarrierItem(raw) {
  if (!raw) return null;
  const plateRaw = String(raw.plate_raw || raw.plateRaw || raw.plate || raw.plate_norm || '');
  const plateNorm = normalizePlate(raw.plate_norm || raw.plateNorm || plateRaw);
  return {
    plate_norm: plateNorm,
    plate_raw: plateRaw || plateNorm,
    list_type: String(raw.list_type || raw.listType || 'whitelist').toLowerCase(),
    owner_name: String(raw.owner_name || raw.ownerName || ''),
    note: String(raw.note || ''),
    expires_at: Number(raw.expires_at ?? raw.expiresAt ?? 0),
    created_at: Number(raw.created_at ?? raw.createdAt ?? 0),
    updated_at: Number(raw.updated_at ?? raw.updatedAt ?? 0),
  };
}

async function loadBarrierPlates() {
  const formCard = document.getElementById('bp-form-card');
  const thAct = document.getElementById('bp-th-actions');
  if (formCard) formCard.hidden = !isAdmin();
  if (thAct) thAct.hidden = !isAdmin();

  try {
    const res = await api.get('api/barrier/plates');
    const items = Array.isArray(res) ? res : (res?.items || res?.plates || []);
    st.plates = items.map(normalizeBarrierItem).filter(Boolean);
  } catch (e) {
    st.plates = [];
    showToast('Lỗi tải danh sách biển số: ' + e.message, 'err');
  }
  renderBarrierTable();
}

function renderBarrierTable() {
  const tbody = document.getElementById('bp-tbody');
  const pill = document.getElementById('bp-count-pill');
  if (!tbody) return;

  const q = foldVietnamese((st.plateSearch || '').trim().toLowerCase());
  const qNorm = normalizePlate(st.plateSearch);
  const filtered = st.plates.filter(p => {
    if (st.plateFilter !== 'all' && p.list_type !== st.plateFilter) return false;
    if (!q) return true;
    const hay = foldVietnamese(`${p.plate_raw} ${p.plate_norm} ${p.owner_name} ${p.note}`.toLowerCase());
    return hay.includes(q) || (qNorm && p.plate_norm.includes(qNorm));
  });

  if (pill) pill.textContent = `${filtered.length} biển số`;
  const canEdit = isAdmin();
  const cols = canEdit ? 7 : 6;

  if (!filtered.length) {
    tbody.innerHTML = `<tr><td colspan="${cols}" class="muted" style="text-align:center;padding:20px;">Chưa có biển số nào trong danh sách.</td></tr>`;
    return;
  }

  const nowSec = Math.floor(Date.now() / 1000);
  tbody.innerHTML = filtered.map(p => {
    const meta = LIST_TYPE_META[p.list_type] || { label: p.list_type, cls: '' };
    const expired = p.expires_at > 0 && p.expires_at < nowSec;
    const expTxt = p.expires_at > 0
      ? `${formatDateTime(p.expires_at * 1000)}${expired ? ' (Hết hạn)' : ''}`
      : 'Vĩnh viễn';
    const updTxt = p.updated_at > 0 ? formatDateTime(p.updated_at * 1000) : '—';
    return `
      <tr>
        <td>
          <div class="bp-plate-code">${escapeHtml(p.plate_raw)}</div>
          <div class="bp-plate-norm">${escapeHtml(p.plate_norm)}</div>
        </td>
        <td><span class="w4-pill ${meta.cls}">${escapeHtml(meta.label)}</span></td>
        <td>${escapeHtml(p.owner_name || '—')}</td>
        <td>${escapeHtml(p.note || '—')}</td>
        <td style="${expired ? 'color:var(--danger);font-weight:600;' : ''}">${escapeHtml(expTxt)}</td>
        <td class="muted">${escapeHtml(updTxt)}</td>
        ${canEdit ? `
          <td style="white-space:nowrap;">
            <button type="button" class="btn btn-sm btn-ghost" data-bp-edit="${escapeHtml(p.plate_norm)}">Sửa</button>
            <button type="button" class="btn btn-sm btn-danger" data-bp-del="${escapeHtml(p.plate_norm)}">Xóa</button>
          </td>
        ` : ''}
      </tr>
    `;
  }).join('');

  if (canEdit) {
    tbody.querySelectorAll('[data-bp-edit]').forEach(btn => {
      btn.addEventListener('click', () => startEditPlate(btn.dataset.bpEdit));
    });
    tbody.querySelectorAll('[data-bp-del]').forEach(btn => {
      btn.addEventListener('click', () => deletePlate(btn.dataset.bpDel));
    });
  }
}

function startEditPlate(plateNorm) {
  const p = st.plates.find(x => x.plate_norm === plateNorm);
  if (!p) return;
  st.editingPlateNorm = p.plate_norm;
  document.getElementById('bp-plate-raw').value = p.plate_raw;
  document.getElementById('bp-norm-preview').textContent = `(${p.plate_norm})`;
  document.getElementById('bp-list-type').value = p.list_type;
  document.getElementById('bp-owner').value = p.owner_name;
  document.getElementById('bp-note').value = p.note;
  document.getElementById('bp-expires').value = toDatetimeLocalValue(p.expires_at);
  document.getElementById('bp-form-title').textContent = `Cập nhật biển số ${p.plate_raw}`;
  document.getElementById('bp-form-reset').hidden = false;
  document.getElementById('bp-plate-raw').focus();
}

function resetPlateForm() {
  st.editingPlateNorm = '';
  document.getElementById('bp-form')?.reset();
  const prev = document.getElementById('bp-norm-preview');
  if (prev) prev.textContent = '';
  const title = document.getElementById('bp-form-title');
  if (title) title.textContent = 'Thêm biển số vào danh sách Barie LPR';
  const resetBtn = document.getElementById('bp-form-reset');
  if (resetBtn) resetBtn.hidden = true;
}

async function onSavePlate(ev) {
  ev.preventDefault();
  if (!isAdmin()) return showToast('Chỉ Admin mới có quyền cập nhật biển số.', 'err');
  const plateRaw = (document.getElementById('bp-plate-raw')?.value || '').trim();
  const plateNorm = normalizePlate(plateRaw);
  if (!plateNorm) return showToast('Biển số không hợp lệ.', 'err');
  const listType = document.getElementById('bp-list-type')?.value || 'whitelist';
  const ownerName = (document.getElementById('bp-owner')?.value || '').trim();
  const note = (document.getElementById('bp-note')?.value || '').trim();
  const expStr = document.getElementById('bp-expires')?.value || '';
  let expiresAt = 0;
  if (expStr) {
    const ms = new Date(expStr).getTime();
    if (!Number.isNaN(ms) && ms > 0) expiresAt = Math.floor(ms / 1000);
  }

  const btn = document.getElementById('bp-save-btn');
  setBusy(btn, true, 'Đang lưu…');
  try {
    // Canonical snake_case contract shared 1:1 with inut-ai-edge :8588
    await api.post('api/barrier/plates', {
      plate_norm: plateNorm,
      plate_raw: plateRaw,
      list_type: listType,
      owner_name: ownerName,
      note,
      expires_at: expiresAt,
    });
    showToast(`Đã lưu biển số ${plateRaw} (${listType}).`, 'ok');
    resetPlateForm();
    await loadBarrierPlates();
  } catch (e) {
    showToast('Lỗi lưu biển số: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function deletePlate(plateNorm) {
  const p = st.plates.find(x => x.plate_norm === plateNorm);
  if (!p || !isAdmin()) return;
  const ok = await showConfirm('Xóa biển số Barie?', `Xóa biển số "${p.plate_raw}" khỏi danh sách ${p.list_type}?`, {
    danger: true,
    okLabel: 'Xóa biển số',
  });
  if (!ok) return;
  try {
    await api.del('api/barrier/plates', { plate: p.plate_norm });
    showToast(`Đã xóa biển số ${p.plate_raw}.`, 'ok');
    if (st.editingPlateNorm === p.plate_norm) resetPlateForm();
    await loadBarrierPlates();
  } catch (e) {
    showToast('Lỗi xóa biển số: ' + e.message, 'err');
  }
}

/* ---------- Lifecycle & Module Registration ---------- */

export function showAnalyticsView(subParts) {
  mountShell();
  st.visible = true;
  if (Array.isArray(subParts) && subParts[0] === 'barrier') {
    switchTab('barrier');
    return;
  }
  loadCameraSelect().then(() => {
    if (st.activeTab === 'barrier') loadBarrierPlates();
    else loadSummaryAndHeatmap();
  });
}

export function hideAnalyticsView() {
  st.visible = false;
}

export function initAnalyticsView() {
  const km = window.KSPModules;
  if (km && typeof km.registerView === 'function') {
    km.registerView('analytics', {
      title: 'Phân tích & Barie LPR',
      allowViewer: true,
      navItem: {
        group: 'Giám sát & Phân tích',
        label: 'Phân tích & Barie',
        short: 'Phân tích',
        icon: ANALYTICS_ICON,
        bottom: false,
      },
      show: showAnalyticsView,
      hide: hideAnalyticsView,
    });
    return true;
  }
  return false;
}

if (!initAnalyticsView()) {
  window.addEventListener('DOMContentLoaded', () => {
    if (!initAnalyticsView()) window.addEventListener('load', initAnalyticsView, { once: true });
  }, { once: true });
}
