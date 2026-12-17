/**
 * E-Map Floorplan, Interactive SVG FOV Cones, Cross-Camera Path Replay (#1 -> #2 -> #3)
 * and Hierarchical Topology Tree view (#emap -> #view-emap).
 * Registered additively via window.KSPModules.registerView('emap', ...).
 */
import { api } from '../core/api.js';
import { buildApiUrl } from '../core/url.js';
import { escapeHtml, formatDateTime, foldVietnamese, setBusy, showConfirm } from '../core/dom.js';
import { showToast } from '../components/toast.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';

const SVG_NS = 'http://www.w3.org/2000/svg';
const MAX_UPLOAD_BYTES = 5 * 1024 * 1024;
const ALLOWED_EXT_RE = /\.(png|jpe?g|webp)$/i;
const ALLOWED_MIMES = new Set(['image/png', 'image/jpeg', 'image/webp']);
const VB_W = 1000;

const EMAP_ICON = '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="3 6 9 3 15 6 21 3 21 18 15 21 9 18 3 21"/><line x1="9" y1="3" x2="9" y2="18"/><line x1="15" y1="6" x2="15" y2="21"/></svg>';

const EVENT_TYPE_LABELS = {
  human: 'Người',
  vehicle: 'Xe cộ',
  lpr: 'Biển số',
  lpr_barrier: 'Barie LPR',
  face: 'Khuôn mặt',
  intrusion: 'Xâm nhập',
  line_cross: 'Vượt rào',
  tripwire_count: 'Đếm lượt',
  fire: 'Cảnh báo cháy',
  smoke: 'Cảnh báo khói',
  fall: 'Phát hiện ngã',
  motion: 'Chuyển động',
};

const st = {
  mounted: false,
  visible: false,
  activeMode: 'map',     // 'map' | 'topology'
  sideTab: 'pins',       // 'pins' | 'journey'
  floors: [],
  activeFloorId: '',
  pins: [],
  selectedPinId: '',
  cameras: [],
  journeyStops: [],
  journeyIdx: -1,
  journeyTimer: null,
  topology: null,
  topoFilter: 'all',
  topoSearch: '',
  drag: null,            // { kind: 'pin'|'fov', pinId, pointerId, moved }
  snapNonce: Date.now(),
};

function isAdmin() {
  const role = window.__kspCore?.store?.get('session.role') || window.__kspBootState?.role;
  return role === 'admin';
}

function rootEl() {
  return document.getElementById('view-emap');
}

function clamp(v, lo, hi) {
  return Math.max(lo, Math.min(hi, v));
}

function normAngle(deg) {
  const n = Number(deg) || 0;
  return ((n % 360) + 360) % 360;
}

function floorVbHeight(floor) {
  const w = Number(floor?.width) || 1600;
  const h = Number(floor?.height) || 1000;
  return clamp(Math.round((h / Math.max(1, w)) * VB_W), 360, 1400);
}

function floorImageUrl(floor) {
  if (!floor) return '';
  if (floor.image_url) return buildApiUrl(floor.image_url);
  return buildApiUrl(`api/emap/floors/${encodeURIComponent(floor.id)}/image`, {
    v: floor.updated_at || floor.created_at || '',
  });
}

function normalizeFloor(raw) {
  if (!raw) return null;
  return {
    id: String(raw.id || ''),
    name: String(raw.name || 'Sơ đồ'),
    image_path: String(raw.image_path || raw.imagePath || ''),
    image_url: String(raw.image_url || raw.imageUrl || ''),
    width: Number(raw.width) || 1600,
    height: Number(raw.height) || 1000,
    sort_order: Number(raw.sort_order ?? raw.sortOrder ?? 0),
    created_at: Number(raw.created_at ?? raw.createdAt ?? 0),
    updated_at: Number(raw.updated_at ?? raw.updatedAt ?? 0),
  };
}

function normalizePin(raw) {
  if (!raw) return null;
  return {
    id: String(raw.id || ''),
    floor_id: String(raw.floor_id || raw.floorId || ''),
    device_id: String(raw.device_id || raw.deviceId || raw.camera_id || ''),
    channel: Number(raw.channel || 0),
    label: String(raw.label || ''),
    x_norm: clamp(Number(raw.x_norm ?? raw.xNorm ?? raw.x ?? 0.5), 0.01, 0.99),
    y_norm: clamp(Number(raw.y_norm ?? raw.yNorm ?? raw.y ?? 0.5), 0.01, 0.99),
    angle_deg: normAngle(raw.angle_deg ?? raw.angleDeg ?? raw.angle ?? 0),
    fov_deg: clamp(Number(raw.fov_deg ?? raw.fovDeg ?? raw.fov ?? 75), 15, 165),
    range_norm: clamp(Number(raw.range_norm ?? raw.rangeNorm ?? raw.range ?? 0.16), 0.05, 0.48),
    zone_name: String(raw.zone_name || raw.zoneName || ''),
  };
}

function normalizeStop(raw, idx) {
  return {
    seq: Number(raw.seq || idx + 1),
    event_id: String(raw.event_id || raw.eventId || ''),
    ts_unix: Number(raw.ts_unix ?? raw.tsUnix ?? raw.ts ?? 0),
    ts_iso: String(raw.ts_iso || raw.tsIso || ''),
    floor_id: String(raw.floor_id || raw.floorId || ''),
    pin_id: String(raw.pin_id || raw.pinId || ''),
    device_id: String(raw.device_id || raw.deviceId || ''),
    channel: Number(raw.channel || 0),
    label: String(raw.label || raw.device_name || raw.device_id || 'Camera'),
    x_norm: clamp(Number(raw.x_norm ?? raw.xNorm ?? 0.5), 0.01, 0.99),
    y_norm: clamp(Number(raw.y_norm ?? raw.yNorm ?? 0.5), 0.01, 0.99),
    event_type: String(raw.event_type || raw.eventType || ''),
    plate: String(raw.plate || ''),
    track_id: String(raw.track_id || raw.trackId || ''),
    summary: String(raw.summary || ''),
    snapshot_url: String(raw.snapshot_url || raw.snapshotUrl || ''),
  };
}

function activeFloor() {
  return st.floors.find(f => f.id === st.activeFloorId) || null;
}

function activeFloorPins() {
  return st.pins.filter(p => p.floor_id === st.activeFloorId);
}

function selectedPin() {
  return st.pins.find(p => p.id === st.selectedPinId) || null;
}

function findCam(deviceId) {
  return st.cameras.find(c => c.id === deviceId) || null;
}

function pinDisplayName(pin) {
  if (pin.label) return pin.label;
  const c = findCam(pin.device_id);
  return c ? (c.name || c.host || pin.device_id) : pin.device_id;
}

function fmtDelta(sec) {
  if (!Number.isFinite(sec) || sec < 0) return '';
  if (sec < 60) return `+${Math.round(sec)}s`;
  const m = Math.floor(sec / 60);
  const s = Math.round(sec % 60);
  return `+${m}p${s ? s + 's' : ''}`;
}

function buildFovPath(cx, cy, radius, angleDeg, fovDeg) {
  const half = clamp(fovDeg, 15, 165) / 2;
  const a1 = ((angleDeg - half) * Math.PI) / 180;
  const a2 = ((angleDeg + half) * Math.PI) / 180;
  const x1 = cx + radius * Math.cos(a1);
  const y1 = cy + radius * Math.sin(a1);
  const x2 = cx + radius * Math.cos(a2);
  const y2 = cy + radius * Math.sin(a2);
  const largeArc = fovDeg > 180 ? 1 : 0;
  return `M ${cx.toFixed(1)} ${cy.toFixed(1)} L ${x1.toFixed(1)} ${y1.toFixed(1)} A ${radius.toFixed(1)} ${radius.toFixed(1)} 0 ${largeArc} 1 ${x2.toFixed(1)} ${y2.toFixed(1)} Z`;
}

function mountShell() {
  const host = rootEl();
  if (!host || st.mounted) return;
  st.mounted = true;

  host.innerHTML = `
    <div class="w4-header">
      <div class="w4-header-title">
        <h2>Bản đồ E-Map &amp; Sơ đồ kết nối</h2>
        <p class="w4-header-sub">Đặt camera theo sơ đồ mặt bằng, chỉnh hướng góc nhìn (FOV), truy vết hành trình liên camera #1 → #2 → #3 và xem cây Topology.</p>
      </div>
      <div class="w4-header-actions">
        <div class="w4-tab-bar" role="tablist" aria-label="Chế độ E-Map">
          <button type="button" class="w4-tab-btn active" data-emap-mode="map" role="tab" aria-selected="true">Bản đồ &amp; Hành trình</button>
          <button type="button" class="w4-tab-btn" data-emap-mode="topology" role="tab" aria-selected="false">Sơ đồ Topology</button>
        </div>
        <button type="button" class="btn btn-sm btn-ghost" id="emap-refresh-btn">Tải lại</button>
      </div>
    </div>

    <div id="emap-mode-map">
      <div class="emap-floor-bar">
        <div class="emap-floor-chips" id="emap-floor-chips">
          <span class="muted">Đang tải danh sách mặt bằng…</span>
        </div>
        <div class="w4-header-actions" id="emap-floor-admin-actions">
          <button type="button" class="btn btn-sm btn-primary" id="emap-upload-open-btn">+ Tải sơ đồ PNG/JPG</button>
          <button type="button" class="btn btn-sm btn-ghost" id="emap-delete-floor-btn" hidden>Xóa tầng</button>
        </div>
      </div>

      <div class="emap-workspace" style="margin-top: var(--space-3);">
        <div class="emap-stage-card">
          <div class="emap-stage-toolbar">
            <span id="emap-stage-title" class="muted">Chưa chọn sơ đồ mặt bằng</span>
            <div class="w4-header-actions">
              <span class="w4-pill" id="emap-pin-count">0 camera</span>
              <span class="w4-pill w4-pill-warn" id="emap-journey-badge" hidden>0 điểm dừng</span>
            </div>
          </div>
          <div class="emap-stage-viewport" id="emap-viewport">
            <svg class="emap-svg-overlay" id="emap-svg" viewBox="0 0 1000 625" preserveAspectRatio="xMidYMid meet"></svg>
            <div class="emap-hud-badge" id="emap-hud" hidden></div>
          </div>
        </div>

        <div class="emap-side-panel">
          <div class="w4-tab-bar" role="tablist">
            <button type="button" class="w4-tab-btn active" data-emap-side="pins">Camera &amp; FOV</button>
            <button type="button" class="w4-tab-btn" data-emap-side="journey">Hành trình #1→#2→#3</button>
          </div>

          <div id="emap-side-pins" class="w4-card">
            <div class="w4-card-head">
              <h3 class="w4-card-title" id="emap-inspector-title">Chọn hoặc kéo camera lên bản đồ</h3>
            </div>
            <div id="emap-pin-inspector" class="emap-pin-inspector"></div>
            <div class="w4-card-head" style="border-top:1px solid var(--border);padding-top:var(--space-2);">
              <h3 class="w4-card-title">Kho camera (kéo thả lên sơ đồ)</h3>
              <input id="emap-cam-search" type="search" placeholder="Lọc tên/IP…" style="max-width:140px;font-size:0.8rem;">
            </div>
            <div id="emap-cam-palette" class="emap-palette-list"></div>
          </div>

          <div id="emap-side-journey" class="w4-card" hidden>
            <div class="w4-card-head">
              <h3 class="w4-card-title">Truy vết hành trình liên camera</h3>
              <button type="button" class="btn btn-sm btn-ghost" id="emap-journey-clear-btn">Xóa tuyến</button>
            </div>
            <form id="emap-journey-form" class="form-grid" style="grid-template-columns:repeat(2,minmax(0,1fr));gap:8px;">
              <div class="field field-sm" style="margin:0;">
                <label for="emap-j-plate">Biển số (LPR)</label>
                <input id="emap-j-plate" placeholder="VD: 30A-123.45">
              </div>
              <div class="field field-sm" style="margin:0;">
                <label for="emap-j-track">Mã ReID / Track ID</label>
                <input id="emap-j-track" placeholder="VD: trk_01">
              </div>
              <div class="field field-sm" style="margin:0;">
                <label for="emap-j-person">Đối tượng / Từ khóa</label>
                <input id="emap-j-person" placeholder="Tên người hoặc ghi chú">
              </div>
              <div class="field field-sm" style="margin:0;">
                <label for="emap-j-type">Loại sự kiện</label>
                <select id="emap-j-type">
                  <option value="">Tất cả loại</option>
                  <option value="lpr">Biển số (LPR)</option>
                  <option value="lpr_barrier">Barie LPR</option>
                  <option value="human">Người</option>
                  <option value="vehicle">Xe cộ</option>
                  <option value="face">Khuôn mặt</option>
                  <option value="intrusion">Xâm nhập</option>
                </select>
              </div>
              <div class="field field-sm" style="margin:0;">
                <label for="emap-j-hours">Khoảng thời gian</label>
                <select id="emap-j-hours">
                  <option value="1">1 giờ gần đây</option>
                  <option value="6">6 giờ gần đây</option>
                  <option value="24" selected>24 giờ gần đây</option>
                  <option value="72">3 ngày gần đây</option>
                  <option value="168">7 ngày gần đây</option>
                </select>
              </div>
              <div class="field field-sm" style="margin:0;">
                <label for="emap-j-gap">Cách quãng tối đa (phút)</label>
                <input id="emap-j-gap" type="number" min="1" max="240" value="15">
              </div>
              <div style="grid-column:1 / -1;display:flex;gap:6px;flex-wrap:wrap;">
                <button type="submit" class="btn btn-sm btn-primary" id="emap-j-search-btn">Tìm hành trình</button>
                <button type="button" class="btn btn-sm btn-ghost" id="emap-j-play-btn" disabled>▶ Phát lại</button>
                <button type="button" class="btn btn-sm btn-ghost" id="emap-j-prev-btn" disabled>◀</button>
                <button type="button" class="btn btn-sm btn-ghost" id="emap-j-next-btn" disabled>▶</button>
              </div>
            </form>
            <div id="emap-journey-snap" class="emap-snap-box" hidden></div>
            <div id="emap-journey-list" class="emap-journey-list">
              <div class="w4-empty">Nhập biển số hoặc Track ID rồi bấm <b>Tìm hành trình</b> để dựng tuyến #1 → #2 → #3 trên mặt bằng.</div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <div id="emap-mode-topology" hidden>
      <div class="w4-card">
        <div class="w4-card-head">
          <div>
            <h3 class="w4-card-title">Sơ đồ cây kết nối thiết bị (Site → Box/NVR → Camera)</h3>
            <p class="w4-card-sub" id="topo-summary-sub">Đang đồng bộ trạng thái LiveHub &amp; AI…</p>
          </div>
          <div class="w4-header-actions">
            <input id="topo-search" type="search" placeholder="Tìm box, NVR, IP, camera…" style="max-width:210px;">
            <select id="topo-filter" style="max-width:140px;">
              <option value="all">Tất cả trạng thái</option>
              <option value="online">Đang online</option>
              <option value="offline">Mất kết nối</option>
            </select>
          </div>
        </div>
        <div class="kpi-grid" id="topo-kpis"></div>
        <div class="topo-tree" id="topo-tree">
          <div class="w4-empty">Đang tải sơ đồ Topology…</div>
        </div>
      </div>
    </div>

    <dialog id="emap-upload-dialog" class="sheet-dialog" data-size="sm" data-mobile-sheet="true">
      <div class="sheet-shell">
        <div class="sheet-handle"></div>
        <div class="sheet-header">
          <h3>Tải sơ đồ mặt bằng (PNG/JPG)</h3>
          <button type="button" class="btn-icon btn-ghost" id="emap-upload-close" aria-label="Đóng">✕</button>
        </div>
        <form id="emap-upload-form">
          <div class="sheet-body" style="display:flex;flex-direction:column;gap:12px;">
            <div class="field field-sm">
              <label for="emap-up-name">Tên tầng / khu vực *</label>
              <input id="emap-up-name" required placeholder="VD: Tầng 1 - Sảnh chính">
            </div>
            <div class="field field-sm">
              <label for="emap-up-file">Ảnh sơ đồ (PNG / JPG / WebP, tối đa 5 MB) *</label>
              <input id="emap-up-file" type="file" accept="image/png,image/jpeg,image/webp" required>
            </div>
            <p class="muted" style="margin:0;font-size:0.78rem;">Mẹo: Dùng ảnh sơ đồ rõ nét tỷ lệ 16:10 hoặc 16:9 để đặt biểu tượng camera và góc quét FOV chính xác nhất.</p>
          </div>
          <div class="sheet-footer">
            <button type="button" class="btn btn-ghost" id="emap-upload-cancel">Hủy</button>
            <button type="submit" class="btn btn-primary" id="emap-upload-submit">Tải lên</button>
          </div>
        </form>
      </div>
    </dialog>
  `;

  wireEvents(host);
}

function wireEvents(host) {
  // Mode tabs: Map vs Topology
  host.querySelectorAll('[data-emap-mode]').forEach(btn => {
    btn.addEventListener('click', () => {
      const mode = btn.dataset.emapMode;
      st.activeMode = mode;
      host.querySelectorAll('[data-emap-mode]').forEach(b => {
        const act = b.dataset.emapMode === mode;
        b.classList.toggle('active', act);
        b.setAttribute('aria-selected', act ? 'true' : 'false');
      });
      document.getElementById('emap-mode-map').hidden = mode !== 'map';
      document.getElementById('emap-mode-topology').hidden = mode !== 'topology';
      if (mode === 'topology') loadTopology();
    });
  });

  // Side tabs: Pins vs Journey
  host.querySelectorAll('[data-emap-side]').forEach(btn => {
    btn.addEventListener('click', () => {
      const tab = btn.dataset.emapSide;
      st.sideTab = tab;
      host.querySelectorAll('[data-emap-side]').forEach(b => b.classList.toggle('active', b.dataset.emapSide === tab));
      document.getElementById('emap-side-pins').hidden = tab !== 'pins';
      document.getElementById('emap-side-journey').hidden = tab !== 'journey';
    });
  });

  document.getElementById('emap-refresh-btn')?.addEventListener('click', () => {
    if (st.activeMode === 'topology') loadTopology();
    else refreshMapData();
  });

  // Upload floor modal
  const upDlg = document.getElementById('emap-upload-dialog');
  document.getElementById('emap-upload-open-btn')?.addEventListener('click', () => {
    if (!isAdmin()) return showToast('Chỉ tài khoản Admin mới được thêm sơ đồ.', 'err');
    document.getElementById('emap-upload-form')?.reset();
    openSheetModal(upDlg, { size: 'sm' });
  });
  document.getElementById('emap-upload-close')?.addEventListener('click', () => closeSheetModal(upDlg));
  document.getElementById('emap-upload-cancel')?.addEventListener('click', () => closeSheetModal(upDlg));
  document.getElementById('emap-upload-form')?.addEventListener('submit', onUploadFloor);
  document.getElementById('emap-delete-floor-btn')?.addEventListener('click', onDeleteActiveFloor);

  // Palette search
  document.getElementById('emap-cam-search')?.addEventListener('input', renderPalette);

  // Drag & drop from camera palette onto viewport
  const vp = document.getElementById('emap-viewport');
  vp?.addEventListener('dragover', ev => {
    if (!isAdmin() || !st.activeFloorId) return;
    ev.preventDefault();
    vp.classList.add('is-drop-hover');
  });
  vp?.addEventListener('dragleave', () => vp.classList.remove('is-drop-hover'));
  vp?.addEventListener('drop', ev => {
    ev.preventDefault();
    vp.classList.remove('is-drop-hover');
    if (!isAdmin() || !st.activeFloorId) return;
    const camId = ev.dataTransfer?.getData('text/kspcam-id') || ev.dataTransfer?.getData('text/plain');
    if (!camId) return;
    const pt = clientToNorm(ev.clientX, ev.clientY);
    if (pt) placeCameraPin(camId, pt.x, pt.y);
  });

  // Pointer drag for pins & FOV rotation handle
  const svg = document.getElementById('emap-svg');
  svg?.addEventListener('pointermove', onSvgPointerMove);
  svg?.addEventListener('pointerup', onSvgPointerUp);
  svg?.addEventListener('pointercancel', onSvgPointerUp);

  // Journey search & playback
  document.getElementById('emap-journey-form')?.addEventListener('submit', onSearchJourney);
  document.getElementById('emap-journey-clear-btn')?.addEventListener('click', clearJourney);
  document.getElementById('emap-j-play-btn')?.addEventListener('click', toggleJourneyPlay);
  document.getElementById('emap-j-prev-btn')?.addEventListener('click', () => stepJourney(-1));
  document.getElementById('emap-j-next-btn')?.addEventListener('click', () => stepJourney(1));

  // Topology filters
  document.getElementById('topo-search')?.addEventListener('input', ev => {
    st.topoSearch = ev.target.value || '';
    renderTopology();
  });
  document.getElementById('topo-filter')?.addEventListener('change', ev => {
    st.topoFilter = ev.target.value || 'all';
    renderTopology();
  });
}

function measureImageFile(file) {
  return new Promise(resolve => {
    const url = URL.createObjectURL(file);
    const img = new Image();
    img.onload = () => {
      const dims = { width: img.naturalWidth || 1600, height: img.naturalHeight || 1000 };
      URL.revokeObjectURL(url);
      resolve(dims);
    };
    img.onerror = () => {
      URL.revokeObjectURL(url);
      resolve({ width: 1600, height: 1000 });
    };
    img.src = url;
  });
}

async function onUploadFloor(ev) {
  ev.preventDefault();
  const nameInput = document.getElementById('emap-up-name');
  const fileInput = document.getElementById('emap-up-file');
  const submitBtn = document.getElementById('emap-upload-submit');
  const name = (nameInput?.value || '').trim();
  const file = fileInput?.files?.[0];
  if (!name || !file) return showToast('Vui lòng nhập tên tầng và chọn ảnh PNG/JPG.', 'err');
  if (file.size > MAX_UPLOAD_BYTES) return showToast('Ảnh vượt quá giới hạn 5 MB.', 'err');
  if (!ALLOWED_MIMES.has(file.type) && !ALLOWED_EXT_RE.test(file.name)) {
    return showToast('Chỉ hỗ trợ ảnh định dạng PNG, JPG hoặc WebP.', 'err');
  }

  setBusy(submitBtn, true, 'Đang tải…');
  try {
    const dims = await measureImageFile(file);
    const fd = new FormData();
    fd.append('name', name);
    fd.append('file', file, file.name);
    fd.append('width', String(dims.width));
    fd.append('height', String(dims.height));
    const res = await api.post('api/emap/floors', fd);
    const created = normalizeFloor(res?.floor || res);
    closeSheetModal(document.getElementById('emap-upload-dialog'));
    showToast(`Đã tải sơ đồ "${name}".`, 'ok');
    await refreshMapData(created?.id);
  } catch (e) {
    showToast('Lỗi tải sơ đồ: ' + e.message, 'err');
  } finally {
    setBusy(submitBtn, false);
  }
}

async function onDeleteActiveFloor() {
  const fl = activeFloor();
  if (!fl || !isAdmin()) return;
  const ok = await showConfirm(
    'Xóa sơ đồ mặt bằng?',
    `Sơ đồ "${fl.name}" và toàn bộ vị trí camera gắn trên tầng này sẽ bị xóa.`,
    { danger: true, okLabel: 'Xóa tầng' }
  );
  if (!ok) return;
  try {
    await api.del(`api/emap/floors/${encodeURIComponent(fl.id)}`);
    showToast(`Đã xóa sơ đồ "${fl.name}".`, 'ok');
    st.selectedPinId = '';
    st.activeFloorId = '';
    await refreshMapData();
  } catch (e) {
    showToast('Lỗi xóa sơ đồ: ' + e.message, 'err');
  }
}

async function refreshMapData(selectFloorId) {
  const adminActions = document.getElementById('emap-floor-admin-actions');
  if (adminActions) adminActions.hidden = !isAdmin();

  try {
    const [floorsRes, camsRes] = await Promise.all([
      api.get('api/emap/floors').catch(() => []),
      api.get('api/cameras').catch(() => window.__kspCamerasBridge?.getCameras?.() || []),
    ]);
    const rawFloors = Array.isArray(floorsRes) ? floorsRes : (floorsRes?.floors || floorsRes?.items || []);
    st.floors = rawFloors.map(normalizeFloor).filter(Boolean);
    st.cameras = Array.isArray(camsRes) ? camsRes : [];

    if (selectFloorId && st.floors.some(f => f.id === selectFloorId)) {
      st.activeFloorId = selectFloorId;
    } else if (!st.floors.some(f => f.id === st.activeFloorId)) {
      st.activeFloorId = st.floors[0]?.id || '';
    }
    await loadPinsForActiveFloor();
  } catch (e) {
    showToast('Không thể tải dữ liệu E-Map: ' + e.message, 'err');
  }
  renderFloorBar();
  renderMapSvg();
  renderInspector();
  renderPalette();
}

async function loadPinsForActiveFloor() {
  if (!st.activeFloorId) {
    st.pins = [];
    return;
  }
  try {
    const res = await api.get('api/emap/pins', { floor_id: st.activeFloorId });
    const rawPins = Array.isArray(res) ? res : (res?.pins || res?.items || []);
    st.pins = rawPins.map(normalizePin).filter(Boolean);
    if (st.selectedPinId && !activeFloorPins().some(p => p.id === st.selectedPinId)) {
      st.selectedPinId = '';
    }
  } catch (_) {
    st.pins = [];
  }
}

function renderFloorBar() {
  const box = document.getElementById('emap-floor-chips');
  const delBtn = document.getElementById('emap-delete-floor-btn');
  if (!box) return;
  if (!st.floors.length) {
    box.innerHTML = '<span class="muted">Chưa có sơ đồ mặt bằng nào. Hãy bấm <b>+ Tải sơ đồ PNG/JPG</b> để bắt đầu.</span>';
    if (delBtn) delBtn.hidden = true;
    return;
  }
  box.innerHTML = st.floors.map(f => `
    <button type="button" class="emap-floor-chip ${f.id === st.activeFloorId ? 'active' : ''}" data-floor-id="${escapeHtml(f.id)}">
      ${escapeHtml(f.name)}
    </button>
  `).join('');
  box.querySelectorAll('[data-floor-id]').forEach(btn => {
    btn.addEventListener('click', async () => {
      st.activeFloorId = btn.dataset.floorId;
      st.selectedPinId = '';
      await loadPinsForActiveFloor();
      renderFloorBar();
      renderMapSvg();
      renderInspector();
      renderPalette();
    });
  });
  if (delBtn) delBtn.hidden = !isAdmin() || !st.activeFloorId;
}

function clientToNorm(clientX, clientY) {
  const svg = document.getElementById('emap-svg');
  const fl = activeFloor();
  if (!svg || !fl) return null;
  const ctm = svg.getScreenCTM();
  if (!ctm) return null;
  const pt = svg.createSVGPoint();
  pt.x = clientX;
  pt.y = clientY;
  const local = pt.matrixTransform(ctm.inverse());
  const vbH = floorVbHeight(fl);
  return {
    x: clamp(local.x / VB_W, 0.01, 0.99),
    y: clamp(local.y / vbH, 0.01, 0.99),
  };
}

async function placeCameraPin(deviceId, xNorm, yNorm) {
  if (!st.activeFloorId) return showToast('Hãy tải và chọn sơ đồ tầng trước.', 'err');
  const cam = findCam(deviceId);
  const existing = activeFloorPins().find(p => p.device_id === deviceId && p.channel === 0);
  const pin = existing
    ? { ...existing, x_norm: xNorm, y_norm: yNorm }
    : {
        id: `pin_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 6)}`,
        floor_id: st.activeFloorId,
        device_id: deviceId,
        channel: 0,
        label: cam?.name || cam?.host || deviceId,
        x_norm: xNorm,
        y_norm: yNorm,
        angle_deg: 90,
        fov_deg: 75,
        range_norm: 0.16,
        zone_name: '',
      };
  await savePin(pin, true);
}

async function savePin(pin, notify = false) {
  try {
    const res = await api.post('api/emap/pins', {
      id: pin.id,
      floor_id: pin.floor_id,
      device_id: pin.device_id,
      channel: Number(pin.channel || 0),
      label: pin.label || '',
      x_norm: Number(pin.x_norm.toFixed(4)),
      y_norm: Number(pin.y_norm.toFixed(4)),
      angle_deg: Math.round(normAngle(pin.angle_deg)),
      fov_deg: Math.round(clamp(pin.fov_deg, 15, 165)),
      range_norm: Number(clamp(pin.range_norm, 0.05, 0.48).toFixed(4)),
      zone_name: pin.zone_name || '',
    });
    const saved = normalizePin(res?.pin || res || pin);
    const idx = st.pins.findIndex(p => p.id === saved.id);
    if (idx >= 0) st.pins[idx] = saved;
    else st.pins.push(saved);
    st.selectedPinId = saved.id;
    renderMapSvg();
    renderInspector();
    renderPalette();
    if (notify) showToast(`Đã lưu vị trí camera "${pinDisplayName(saved)}".`, 'ok');
  } catch (e) {
    showToast('Lỗi lưu vị trí camera: ' + e.message, 'err');
  }
}

async function deletePin(pinId) {
  const pin = st.pins.find(p => p.id === pinId);
  if (!pin || !isAdmin()) return;
  const ok = await showConfirm('Gỡ camera khỏi bản đồ?', `Gỡ "${pinDisplayName(pin)}" khỏi tầng hiện tại?`, {
    danger: true,
    okLabel: 'Gỡ pin',
  });
  if (!ok) return;
  try {
    await api.del(`api/emap/pins/${encodeURIComponent(pinId)}`);
    st.pins = st.pins.filter(p => p.id !== pinId);
    if (st.selectedPinId === pinId) st.selectedPinId = '';
    showToast('Đã gỡ camera khỏi bản đồ.', 'ok');
    renderMapSvg();
    renderInspector();
    renderPalette();
  } catch (e) {
    showToast('Lỗi gỡ pin: ' + e.message, 'err');
  }
}

function renderMapSvg() {
  const svg = document.getElementById('emap-svg');
  const stageTitle = document.getElementById('emap-stage-title');
  const pinCount = document.getElementById('emap-pin-count');
  const journeyBadge = document.getElementById('emap-journey-badge');
  if (!svg) return;

  const fl = activeFloor();
  const pins = activeFloorPins();
  if (pinCount) pinCount.textContent = `${pins.length} camera`;
  if (journeyBadge) {
    journeyBadge.hidden = st.journeyStops.length === 0;
    journeyBadge.textContent = `${st.journeyStops.length} điểm hành trình`;
  }

  if (!fl) {
    svg.setAttribute('viewBox', `0 0 ${VB_W} 625`);
    svg.innerHTML = `<text x="500" y="310" text-anchor="middle" fill="#94a3b8" font-size="16">Chưa có sơ đồ mặt bằng — tải ảnh PNG/JPG để bắt đầu bố trí camera</text>`;
    if (stageTitle) stageTitle.textContent = 'Chưa chọn sơ đồ mặt bằng';
    return;
  }

  const vbH = floorVbHeight(fl);
  svg.setAttribute('viewBox', `0 0 ${VB_W} ${vbH}`);
  if (stageTitle) {
    stageTitle.textContent = `${fl.name} (${fl.width}×${fl.height}) · Kéo biểu tượng để di chuyển, kéo chấm xanh ở đỉnh nón để xoay hướng FOV`;
  }

  const imgHref = floorImageUrl(fl);
  const floorStops = st.journeyStops.filter(s => !s.floor_id || s.floor_id === fl.id);
  const activeStop = st.journeyIdx >= 0 ? st.journeyStops[st.journeyIdx] : null;

  let defs = `
    <defs>
      <radialGradient id="emapFovGrad" cx="0%" cy="50%" r="100%">
        <stop offset="0%" stop-color="#38bdf8" stop-opacity="0.46"/>
        <stop offset="100%" stop-color="#38bdf8" stop-opacity="0.06"/>
      </radialGradient>
      <radialGradient id="emapFovGradSel" cx="0%" cy="50%" r="100%">
        <stop offset="0%" stop-color="#22c55e" stop-opacity="0.54"/>
        <stop offset="100%" stop-color="#22c55e" stop-opacity="0.08"/>
      </radialGradient>
    </defs>
    <image href="${escapeHtml(imgHref)}" x="0" y="0" width="${VB_W}" height="${vbH}" preserveAspectRatio="none"/>
  `;

  // Layer 1: FOV cones
  const conesHtml = pins.map(p => {
    const cx = p.x_norm * VB_W;
    const cy = p.y_norm * vbH;
    const rad = p.range_norm * VB_W;
    const sel = p.id === st.selectedPinId;
    const d = buildFovPath(cx, cy, rad, p.angle_deg, p.fov_deg);
    return `<path class="emap-fov-cone" d="${d}" fill="url(#${sel ? 'emapFovGradSel' : 'emapFovGrad'})" stroke="${sel ? '#22c55e' : '#38bdf8'}" stroke-opacity="${sel ? '0.85' : '0.45'}" stroke-width="${sel ? '2' : '1.2'}" stroke-dasharray="4 3"/>`;
  }).join('');

  // Layer 2: Cross-camera journey path (#1 -> #2 -> #3)
  let journeyHtml = '';
  if (floorStops.length > 0) {
    if (floorStops.length >= 2) {
      const pts = floorStops.map(s => `${(s.x_norm * VB_W).toFixed(1)},${(s.y_norm * vbH).toFixed(1)}`).join(' ');
      journeyHtml += `<polyline class="emap-journey-line" points="${pts}"/>`;
      for (let i = 1; i < floorStops.length; i++) {
        const prev = floorStops[i - 1];
        const cur = floorStops[i];
        const mx = ((prev.x_norm + cur.x_norm) / 2) * VB_W;
        const my = ((prev.y_norm + cur.y_norm) / 2) * vbH;
        const delta = fmtDelta(cur.ts_unix - prev.ts_unix);
        if (delta) {
          journeyHtml += `
            <rect x="${(mx - 24).toFixed(1)}" y="${(my - 10).toFixed(1)}" width="48" height="18" rx="9" fill="rgba(15,23,42,0.88)" stroke="#f59e0b" stroke-width="1"/>
            <text x="${mx.toFixed(1)}" y="${(my + 3).toFixed(1)}" text-anchor="middle" fill="#fbbf24" font-size="10" font-weight="700">${escapeHtml(delta)}</text>
          `;
        }
      }
    }
    for (const s of floorStops) {
      const sx = s.x_norm * VB_W;
      const sy = s.y_norm * vbH;
      const isCur = activeStop && activeStop.seq === s.seq;
      journeyHtml += `
        <g data-journey-seq="${s.seq}" style="cursor:pointer;">
          ${isCur ? `<circle class="emap-journey-stop-pulse" cx="${sx.toFixed(1)}" cy="${sy.toFixed(1)}" r="16"/>` : ''}
          <circle cx="${sx.toFixed(1)}" cy="${sy.toFixed(1)}" r="${isCur ? '15' : '12'}" fill="${isCur ? '#ef4444' : '#f59e0b'}" stroke="#0f172a" stroke-width="2"/>
          <text x="${sx.toFixed(1)}" y="${(sy + 4).toFixed(1)}" text-anchor="middle" fill="#0f172a" font-size="11" font-weight="800">#${s.seq}</text>
        </g>
      `;
    }
  }

  // Layer 3: Camera pins + FOV rotation handle for selected pin
  const pinsHtml = pins.map(p => {
    const cx = p.x_norm * VB_W;
    const cy = p.y_norm * vbH;
    const sel = p.id === st.selectedPinId;
    const lbl = pinDisplayName(p);
    const shortLbl = lbl.length > 20 ? lbl.slice(0, 19) + '…' : lbl;
    const lblW = Math.max(54, shortLbl.length * 6.8 + 14);
    const rad = p.range_norm * VB_W;
    const angRad = (p.angle_deg * Math.PI) / 180;
    const hx = cx + rad * Math.cos(angRad);
    const hy = cy + rad * Math.sin(angRad);

    const handleHtml = (sel && isAdmin()) ? `
      <line x1="${cx.toFixed(1)}" y1="${cy.toFixed(1)}" x2="${hx.toFixed(1)}" y2="${hy.toFixed(1)}" stroke="#22c55e" stroke-width="2" stroke-dasharray="3 3" pointer-events="none"/>
      <circle class="emap-fov-handle" data-fov-handle="${escapeHtml(p.id)}" cx="${hx.toFixed(1)}" cy="${hy.toFixed(1)}" r="9" fill="#22c55e" stroke="#0f172a" stroke-width="2"/>
    ` : '';

    return `
      ${handleHtml}
      <g class="emap-pin-group ${sel ? 'is-selected' : ''}" data-pin-id="${escapeHtml(p.id)}">
        <circle class="emap-pin-ring" cx="${cx.toFixed(1)}" cy="${cy.toFixed(1)}" r="${sel ? '15' : '12'}" fill="${sel ? '#0284c7' : '#1e293b'}" stroke="${sel ? '#38bdf8' : '#e2e8f0'}" stroke-width="2"/>
        <circle cx="${(cx + 8).toFixed(1)}" cy="${(cy - 8).toFixed(1)}" r="4" fill="#34d399" stroke="#0f172a" stroke-width="1.2"/>
        <text x="${cx.toFixed(1)}" y="${(cy + 4).toFixed(1)}" text-anchor="middle" fill="#f8fafc" font-size="11" font-weight="700" pointer-events="none">C</text>
        <rect class="emap-pin-label-bg" x="${(cx - lblW / 2).toFixed(1)}" y="${(cy + 16).toFixed(1)}" width="${lblW.toFixed(1)}" height="19" rx="5"/>
        <text class="emap-pin-label-txt" x="${cx.toFixed(1)}" y="${(cy + 29).toFixed(1)}" text-anchor="middle">${escapeHtml(shortLbl)}</text>
      </g>
    `;
  }).join('');

  svg.innerHTML = defs + conesHtml + journeyHtml + pinsHtml;

  // Bind pin pointerdown & selection
  svg.querySelectorAll('[data-pin-id]').forEach(el => {
    el.addEventListener('pointerdown', ev => {
      ev.stopPropagation();
      const pinId = el.getAttribute('data-pin-id');
      st.selectedPinId = pinId;
      st.snapNonce = Date.now();
      renderMapSvg();
      renderInspector();
      if (!isAdmin()) return;
      try { svg.setPointerCapture(ev.pointerId); } catch (_) {}
      st.drag = { kind: 'pin', pinId, pointerId: ev.pointerId, moved: false };
    });
  });

  // Bind FOV handle pointerdown
  svg.querySelectorAll('[data-fov-handle]').forEach(el => {
    el.addEventListener('pointerdown', ev => {
      ev.stopPropagation();
      if (!isAdmin()) return;
      const pinId = el.getAttribute('data-fov-handle');
      try { svg.setPointerCapture(ev.pointerId); } catch (_) {}
      st.drag = { kind: 'fov', pinId, pointerId: ev.pointerId, moved: false };
    });
  });

  // Bind journey stop click
  svg.querySelectorAll('[data-journey-seq]').forEach(el => {
    el.addEventListener('click', ev => {
      ev.stopPropagation();
      const seq = Number(el.getAttribute('data-journey-seq'));
      const idx = st.journeyStops.findIndex(s => s.seq === seq);
      if (idx >= 0) focusJourneyStop(idx);
    });
  });
}

function setHud(text) {
  const hud = document.getElementById('emap-hud');
  if (!hud) return;
  if (!text) {
    hud.hidden = true;
    hud.textContent = '';
    return;
  }
  hud.hidden = false;
  hud.textContent = text;
}

function onSvgPointerMove(ev) {
  if (!st.drag || st.drag.pointerId !== ev.pointerId) return;
  const pin = st.pins.find(p => p.id === st.drag.pinId);
  const fl = activeFloor();
  if (!pin || !fl) return;
  const pt = clientToNorm(ev.clientX, ev.clientY);
  if (!pt) return;

  st.drag.moved = true;
  if (st.drag.kind === 'pin') {
    pin.x_norm = pt.x;
    pin.y_norm = pt.y;
    setHud(`Tọa độ: ${(pt.x * 100).toFixed(1)}%, ${(pt.y * 100).toFixed(1)}%`);
  } else if (st.drag.kind === 'fov') {
    const vbH = floorVbHeight(fl);
    const dx = (pt.x - pin.x_norm) * VB_W;
    const dy = (pt.y - pin.y_norm) * vbH;
    const deg = normAngle((Math.atan2(dy, dx) * 180) / Math.PI);
    const range = clamp(Math.hypot(dx, dy) / VB_W, 0.05, 0.48);
    pin.angle_deg = Math.round(deg);
    pin.range_norm = Number(range.toFixed(4));
    setHud(`Hướng: ${pin.angle_deg}° · FOV: ${Math.round(pin.fov_deg)}° · Tầm: ${Math.round(pin.range_norm * 100)}%`);
  }
  renderMapSvg();
}

async function onSvgPointerUp(ev) {
  if (!st.drag || st.drag.pointerId !== ev.pointerId) return;
  const cur = st.drag;
  st.drag = null;
  setHud('');
  const svg = document.getElementById('emap-svg');
  try { svg?.releasePointerCapture(ev.pointerId); } catch (_) {}
  const pin = st.pins.find(p => p.id === cur.pinId);
  if (pin && cur.moved) {
    await savePin(pin, false);
  }
}

function renderInspector() {
  const box = document.getElementById('emap-pin-inspector');
  const title = document.getElementById('emap-inspector-title');
  if (!box) return;
  const pin = selectedPin();
  if (!pin) {
    if (title) title.textContent = 'Thông số Camera & Góc nhìn (FOV)';
    box.innerHTML = '<div class="w4-empty">Bấm vào 1 camera trên bản đồ để xem ảnh nhanh, xoay góc FOV hoặc chỉnh khu vực.</div>';
    return;
  }

  if (title) title.textContent = `Camera: ${pinDisplayName(pin)}`;
  const snapUrl = buildApiUrl('api/snapshot', {
    id: pin.device_id,
    channel: pin.channel,
    stream: 1,
    t: st.snapNonce,
  });
  const canEdit = isAdmin();
  const disabledAttr = canEdit ? '' : 'disabled';

  box.innerHTML = `
    <div class="emap-snap-box">
      <img id="emap-pin-snap-img" src="${escapeHtml(snapUrl)}" alt="${escapeHtml(pinDisplayName(pin))}">
    </div>
    <div class="w4-header-actions">
      <a class="btn btn-sm btn-ghost" href="#review/${encodeURIComponent(pin.device_id)}/${pin.channel}">Xem lại</a>
      <a class="btn btn-sm btn-ghost" href="#cameras/cam/${encodeURIComponent(pin.device_id)}/osd">Chi tiết</a>
      <button type="button" class="btn btn-sm btn-ghost" id="emap-snap-reload">Làm mới ảnh</button>
    </div>
    <div class="emap-range-grid">
      <div class="field field-sm" style="margin:0;">
        <label for="emap-pin-label">Nhãn hiển thị</label>
        <input id="emap-pin-label" value="${escapeHtml(pin.label)}" ${disabledAttr}>
      </div>
      <div class="field field-sm" style="margin:0;">
        <label for="emap-pin-zone">Khu vực (Zone)</label>
        <input id="emap-pin-zone" value="${escapeHtml(pin.zone_name)}" placeholder="VD: Cổng chính" ${disabledAttr}>
      </div>
    </div>
    <div class="emap-slider-row">
      <div class="emap-slider-head"><span>Hướng nhìn (Angle)</span><span id="emap-val-angle">${Math.round(pin.angle_deg)}°</span></div>
      <input id="emap-in-angle" type="range" min="0" max="359" value="${Math.round(pin.angle_deg)}" ${disabledAttr}>
    </div>
    <div class="emap-slider-row">
      <div class="emap-slider-head"><span>Góc mở (FOV)</span><span id="emap-val-fov">${Math.round(pin.fov_deg)}°</span></div>
      <input id="emap-in-fov" type="range" min="15" max="160" value="${Math.round(pin.fov_deg)}" ${disabledAttr}>
    </div>
    <div class="emap-slider-row">
      <div class="emap-slider-head"><span>Tầm phủ (Range)</span><span id="emap-val-range">${Math.round(pin.range_norm * 100)}%</span></div>
      <input id="emap-in-range" type="range" min="5" max="48" value="${Math.round(pin.range_norm * 100)}" ${disabledAttr}>
    </div>
    ${canEdit ? `
      <div class="w4-header-actions" style="justify-content:space-between;">
        <button type="button" class="btn btn-sm btn-primary" id="emap-pin-save">Lưu góc nhìn</button>
        <button type="button" class="btn btn-sm btn-danger" id="emap-pin-del">Gỡ khỏi tầng</button>
      </div>
    ` : ''}
  `;

  const snapImg = document.getElementById('emap-pin-snap-img');
  snapImg?.addEventListener('error', () => {
    const wrap = snapImg.parentElement;
    if (wrap) wrap.innerHTML = '<span>Chưa tải được ảnh snapshot camera</span>';
  });
  document.getElementById('emap-snap-reload')?.addEventListener('click', () => {
    st.snapNonce = Date.now();
    renderInspector();
  });

  if (canEdit) {
    const inAngle = document.getElementById('emap-in-angle');
    const inFov = document.getElementById('emap-in-fov');
    const inRange = document.getElementById('emap-in-range');

    const previewUpdate = () => {
      pin.angle_deg = normAngle(inAngle.value);
      pin.fov_deg = clamp(Number(inFov.value), 15, 160);
      pin.range_norm = clamp(Number(inRange.value) / 100, 0.05, 0.48);
      document.getElementById('emap-val-angle').textContent = `${Math.round(pin.angle_deg)}°`;
      document.getElementById('emap-val-fov').textContent = `${Math.round(pin.fov_deg)}°`;
      document.getElementById('emap-val-range').textContent = `${Math.round(pin.range_norm * 100)}%`;
      renderMapSvg();
    };
    inAngle?.addEventListener('input', previewUpdate);
    inFov?.addEventListener('input', previewUpdate);
    inRange?.addEventListener('input', previewUpdate);

    document.getElementById('emap-pin-save')?.addEventListener('click', () => {
      pin.label = (document.getElementById('emap-pin-label')?.value || '').trim();
      pin.zone_name = (document.getElementById('emap-pin-zone')?.value || '').trim();
      savePin(pin, true);
    });
    document.getElementById('emap-pin-del')?.addEventListener('click', () => deletePin(pin.id));
  }
}

function renderPalette() {
  const box = document.getElementById('emap-cam-palette');
  if (!box) return;
  const q = foldVietnamese((document.getElementById('emap-cam-search')?.value || '').trim().toLowerCase());
  const placed = new Set(activeFloorPins().map(p => p.device_id));
  const list = st.cameras.filter(c => {
    if (!q) return true;
    const hay = foldVietnamese(`${c.name || ''} ${c.host || ''} ${c.id || ''}`.toLowerCase());
    return hay.includes(q);
  });

  if (!list.length) {
    box.innerHTML = '<div class="w4-empty">Không tìm thấy camera phù hợp.</div>';
    return;
  }

  const canEdit = isAdmin();
  box.innerHTML = list.map(c => {
    const isPlaced = placed.has(c.id);
    return `
      <div class="emap-palette-item" draggable="${canEdit ? 'true' : 'false'}" data-palette-cam="${escapeHtml(c.id)}">
        <div class="emap-palette-meta">
          <span class="emap-palette-name">${escapeHtml(c.name || c.host || c.id)}</span>
          <span class="emap-palette-sub">${escapeHtml(c.host || c.id)} · ${escapeHtml(c.vendor || '')}</span>
        </div>
        ${isPlaced
          ? '<span class="w4-pill w4-pill-ok">Đã đặt</span>'
          : (canEdit ? `<button type="button" class="btn btn-sm btn-ghost" data-quick-place="${escapeHtml(c.id)}">+ Đặt</button>` : '')}
      </div>
    `;
  }).join('');

  box.querySelectorAll('[data-palette-cam]').forEach(item => {
    item.addEventListener('dragstart', ev => {
      ev.dataTransfer?.setData('text/kspcam-id', item.dataset.paletteCam);
      ev.dataTransfer?.setData('text/plain', item.dataset.paletteCam);
    });
  });
  box.querySelectorAll('[data-quick-place]').forEach(btn => {
    btn.addEventListener('click', () => {
      const n = activeFloorPins().length;
      const x = clamp(0.18 + ((n % 5) * 0.16), 0.12, 0.88);
      const y = clamp(0.24 + (Math.floor(n / 5) * 0.18), 0.15, 0.85);
      placeCameraPin(btn.dataset.quickPlace, x, y);
    });
  });
}

/* ---------- Cross-Camera Path Replay (#1 -> #2 -> #3) ---------- */

function stopJourneyTimer() {
  if (st.journeyTimer) {
    clearInterval(st.journeyTimer);
    st.journeyTimer = null;
  }
  const btn = document.getElementById('emap-j-play-btn');
  if (btn) btn.textContent = '▶ Phát lại';
}

function clearJourney() {
  stopJourneyTimer();
  st.journeyStops = [];
  st.journeyIdx = -1;
  const snap = document.getElementById('emap-journey-snap');
  if (snap) { snap.hidden = true; snap.innerHTML = ''; }
  renderJourneyList();
  renderMapSvg();
}

async function onSearchJourney(ev) {
  ev.preventDefault();
  stopJourneyTimer();
  const btn = document.getElementById('emap-j-search-btn');
  const plate = (document.getElementById('emap-j-plate')?.value || '').trim();
  const trackId = (document.getElementById('emap-j-track')?.value || '').trim();
  const person = (document.getElementById('emap-j-person')?.value || '').trim();
  const eventType = (document.getElementById('emap-j-type')?.value || '').trim();
  const hours = Number(document.getElementById('emap-j-hours')?.value || 24);
  const maxGap = Number(document.getElementById('emap-j-gap')?.value || 15);

  const nowSec = Math.floor(Date.now() / 1000);
  const fromSec = nowSec - Math.max(1, hours) * 3600;

  setBusy(btn, true, 'Đang tìm…');
  try {
    const res = await api.get('api/emap/journey', {
      plate,
      track_id: trackId,
      person,
      event_type: eventType,
      from: fromSec,
      to: nowSec,
      max_gap_min: maxGap,
    });
    const rawStops = Array.isArray(res) ? res : (res?.stops || res?.items || []);
    st.journeyStops = rawStops.map(normalizeStop);
    st.journeyIdx = st.journeyStops.length ? 0 : -1;
    renderJourneyList();
    if (st.journeyStops.length) {
      await focusJourneyStop(0);
      showToast(`Tìm thấy hành trình ${st.journeyStops.length} điểm dừng.`, 'ok');
    } else {
      renderMapSvg();
      showToast('Không có điểm dừng nào khớp điều kiện trong khoảng thời gian chọn.', 'err');
    }
  } catch (e) {
    showToast('Lỗi truy vấn hành trình: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function focusJourneyStop(idx) {
  if (idx < 0 || idx >= st.journeyStops.length) return;
  st.journeyIdx = idx;
  const stop = st.journeyStops[idx];

  // Auto-switch floor if journey crosses floors
  if (stop.floor_id && stop.floor_id !== st.activeFloorId && st.floors.some(f => f.id === stop.floor_id)) {
    st.activeFloorId = stop.floor_id;
    await loadPinsForActiveFloor();
    renderFloorBar();
  }
  renderMapSvg();
  renderJourneyList();

  const snapBox = document.getElementById('emap-journey-snap');
  if (snapBox) {
    if (stop.snapshot_url) {
      snapBox.hidden = false;
      snapBox.innerHTML = `<img src="${escapeHtml(buildApiUrl(stop.snapshot_url))}" alt="Điểm #${stop.seq}">`;
      snapBox.querySelector('img')?.addEventListener('error', () => { snapBox.hidden = true; });
    } else {
      snapBox.hidden = true;
      snapBox.innerHTML = '';
    }
  }
}

function toggleJourneyPlay() {
  if (!st.journeyStops.length) return;
  if (st.journeyTimer) {
    stopJourneyTimer();
    return;
  }
  const btn = document.getElementById('emap-j-play-btn');
  if (btn) btn.textContent = '⏸ Dừng';
  if (st.journeyIdx < 0 || st.journeyIdx >= st.journeyStops.length - 1) {
    focusJourneyStop(0);
  }
  st.journeyTimer = setInterval(() => {
    const next = st.journeyIdx + 1;
    if (next >= st.journeyStops.length) {
      stopJourneyTimer();
      return;
    }
    focusJourneyStop(next);
  }, 1600);
}

function stepJourney(delta) {
  if (!st.journeyStops.length) return;
  stopJourneyTimer();
  const next = clamp((st.journeyIdx < 0 ? 0 : st.journeyIdx) + delta, 0, st.journeyStops.length - 1);
  focusJourneyStop(next);
}

function renderJourneyList() {
  const list = document.getElementById('emap-journey-list');
  const has = st.journeyStops.length > 0;
  ['emap-j-play-btn', 'emap-j-prev-btn', 'emap-j-next-btn'].forEach(id => {
    const el = document.getElementById(id);
    if (el) el.disabled = !has;
  });
  if (!list) return;
  if (!has) {
    list.innerHTML = '<div class="w4-empty">Chưa có hành trình đang hiển thị.</div>';
    return;
  }
  list.innerHTML = st.journeyStops.map((s, i) => {
    const prev = i > 0 ? st.journeyStops[i - 1] : null;
    const delta = prev ? fmtDelta(s.ts_unix - prev.ts_unix) : 'Khởi điểm';
    const typeLbl = EVENT_TYPE_LABELS[s.event_type] || s.event_type || 'Sự kiện';
    const tsText = s.ts_iso ? formatDateTime(s.ts_iso) : (s.ts_unix ? formatDateTime(s.ts_unix * 1000) : '—');
    return `
      <div class="emap-journey-stop ${i === st.journeyIdx ? 'active' : ''}" data-stop-idx="${i}">
        <span class="emap-stop-num">#${s.seq}</span>
        <div class="emap-stop-body">
          <div class="emap-stop-head">
            <span>${escapeHtml(s.label)}</span>
            <span class="w4-pill">${escapeHtml(delta)}</span>
          </div>
          <div class="emap-stop-meta">${escapeHtml(tsText)} · ${escapeHtml(typeLbl)}${s.plate ? ' · ' + escapeHtml(s.plate) : ''}</div>
          ${s.summary ? `<div class="emap-stop-meta">${escapeHtml(s.summary)}</div>` : ''}
          <div style="margin-top:4px;">
            <a class="btn btn-sm btn-ghost" href="#review/${encodeURIComponent(s.device_id)}/${s.channel}" data-stop-link="1">Xem lại camera</a>
          </div>
        </div>
      </div>
    `;
  }).join('');

  list.querySelectorAll('[data-stop-idx]').forEach(row => {
    row.addEventListener('click', ev => {
      if (ev.target.closest('[data-stop-link]')) return;
      stopJourneyTimer();
      focusJourneyStop(Number(row.dataset.stopIdx));
    });
  });
}

/* ---------- Hierarchical Topology Tree (GET /api/topology) ---------- */

async function loadTopology() {
  const treeEl = document.getElementById('topo-tree');
  if (treeEl) treeEl.innerHTML = '<div class="w4-empty">Đang tải sơ đồ Topology…</div>';
  try {
    st.topology = await api.get('api/topology');
  } catch (e) {
    st.topology = null;
    if (treeEl) treeEl.innerHTML = `<div class="w4-empty">Không thể tải Topology: ${escapeHtml(e.message)}</div>`;
    return;
  }
  renderTopology();
}

function normalizeTopologyGroups(raw) {
  if (!raw) return [];
  const data = raw.root || raw.tree || raw;
  // Format A: Hierarchical tree ({ sites: [...] } or { children: [...] })
  if (Array.isArray(data.sites)) {
    const out = [];
    for (const site of data.sites) {
      const boxes = site.boxes || site.nodes || site.children || [];
      if (boxes.length && (boxes[0].cameras || boxes[0].children)) {
        for (const box of boxes) {
          out.push({
            title: `${site.name || 'Site'} / ${box.name || box.label || box.id || 'Edge Box'}`,
            kind: box.type || 'box',
            status: box.online === false ? 'offline' : 'online',
            meta: box.host || box.ip || box.id || '',
            items: box.cameras || box.children || [],
          });
        }
      } else {
        out.push({
          title: site.name || site.label || 'Site',
          kind: 'site',
          status: 'online',
          meta: site.id || '',
          items: boxes,
        });
      }
    }
    return out;
  }
  if (Array.isArray(data.children)) {
    return [{
      title: data.name || data.label || data.box_id || data.boxId || 'KSP Edge Box',
      kind: data.type || 'box',
      status: 'online',
      meta: data.host || data.box_id || data.boxId || '',
      items: data.children,
    }];
  }
  // Format B: Graph ({ boxId/box_id, nodes: [], edges: [] })
  if (Array.isArray(data.nodes)) {
    const byId = new Map(data.nodes.map(n => [String(n.id), n]));
    const parentOf = new Map();
    for (const e of (data.edges || [])) {
      const from = String(e.from || e.source || '');
      const to = String(e.to || e.target || '');
      if (from && to) parentOf.set(to, from);
    }
    const groups = new Map();
    const boxId = data.box_id || data.boxId || 'KSP Edge Box';
    for (const n of data.nodes) {
      const t = String(n.type || n.kind || '').toLowerCase();
      if (t === 'box' || t === 'site' || t === 'root') continue;
      const pid = parentOf.get(String(n.id));
      const parent = (pid && byId.get(pid)) || null;
      const gKey = parent ? String(parent.id) : boxId;
      if (!groups.has(gKey)) {
        groups.set(gKey, {
          title: parent ? (parent.name || parent.label || parent.id) : boxId,
          kind: parent?.type || 'box',
          status: parent?.online === false ? 'offline' : 'online',
          meta: parent?.host || parent?.ip || '',
          items: [],
        });
      }
      groups.get(gKey).items.push(n);
    }
    return Array.from(groups.values());
  }
  return [];
}

function renderTopology() {
  const kpiEl = document.getElementById('topo-kpis');
  const treeEl = document.getElementById('topo-tree');
  const subEl = document.getElementById('topo-summary-sub');
  if (!treeEl) return;

  const groups = normalizeTopologyGroups(st.topology);
  const allItems = groups.flatMap(g => g.items || []);
  const onlineCount = allItems.filter(x => x.online !== false && x.status !== 'offline').length;
  const offlineCount = allItems.length - onlineCount;
  const aiActive = allItems.filter(x => x.ai_enabled || x.aiActive || x.livehub_active || x.livehubActive).length;

  if (kpiEl) {
    kpiEl.innerHTML = `
      <div class="kpi-card"><div class="kpi-label">Nhóm / Box / NVR</div><div class="kpi-value">${groups.length}</div></div>
      <div class="kpi-card"><div class="kpi-label">Tổng camera &amp; kênh</div><div class="kpi-value">${allItems.length}</div></div>
      <div class="kpi-card"><div class="kpi-label">Trực tuyến / Mất kết nối</div><div class="kpi-value"><span style="color:var(--success)">${onlineCount}</span> / <span style="color:var(--danger)">${offlineCount}</span></div></div>
      <div class="kpi-card"><div class="kpi-label">LiveHub / AI hoạt động</div><div class="kpi-value">${aiActive}</div></div>
    `;
  }
  if (subEl) {
    const boxLbl = st.topology?.box_id || st.topology?.boxId || 'Trạm biên cục bộ';
    subEl.textContent = `Trạm quản lý: ${boxLbl} · Cập nhật ${formatDateTime(new Date(), true)}`;
  }

  const q = foldVietnamese((st.topoSearch || '').trim().toLowerCase());
  const filteredGroups = groups.map(g => {
    const items = (g.items || []).filter(item => {
      const isOn = item.online !== false && item.status !== 'offline';
      if (st.topoFilter === 'online' && !isOn) return false;
      if (st.topoFilter === 'offline' && isOn) return false;
      if (!q) return true;
      const hay = foldVietnamese(`${g.title} ${item.name || ''} ${item.label || ''} ${item.host || ''} ${item.ip || ''} ${item.vendor || ''} ${item.id || ''}`.toLowerCase());
      return hay.includes(q);
    });
    return { ...g, items };
  }).filter(g => g.items.length > 0 || (!q && st.topoFilter === 'all'));

  if (!filteredGroups.length) {
    treeEl.innerHTML = '<div class="w4-empty">Không có thiết bị nào khớp bộ lọc Topology.</div>';
    return;
  }

  treeEl.innerHTML = filteredGroups.map(g => `
    <div class="topo-node">
      <div class="topo-node-head">
        <div class="topo-node-title">
          <span class="topo-dot ${g.status === 'offline' ? 'offline' : 'online'}"></span>
          <span>${escapeHtml(g.title)}</span>
          ${g.meta ? `<span class="muted" style="font-weight:400;font-size:0.78rem;">(${escapeHtml(g.meta)})</span>` : ''}
        </div>
        <span class="w4-pill">${g.items.length} thiết bị</span>
      </div>
      <div class="topo-children">
        ${g.items.map(it => {
          const id = String(it.device_id || it.deviceId || it.id || '');
          const name = String(it.name || it.label || it.host || id || 'Camera');
          const isOn = it.online !== false && it.status !== 'offline';
          const vendor = String(it.vendor || '');
          const host = String(it.host || it.ip || '');
          const liveOn = Boolean(it.livehub_active || it.livehubActive || it.streaming);
          const aiOn = Boolean(it.ai_enabled || it.aiActive || it.ai_status === 'active');
          return `
            <div class="topo-leaf">
              <div class="topo-leaf-top">
                <span class="topo-leaf-name" title="${escapeHtml(name)}">${escapeHtml(name)}</span>
                <span class="topo-dot ${isOn ? 'online' : 'offline'}" title="${isOn ? 'Online' : 'Offline'}"></span>
              </div>
              <div class="topo-leaf-meta">${escapeHtml(host || id)}${vendor ? ' · ' + escapeHtml(vendor) : ''}</div>
              <div class="topo-leaf-badges">
                <span class="w4-pill ${isOn ? 'w4-pill-ok' : 'w4-pill-danger'}">${isOn ? 'Online' : 'Offline'}</span>
                ${liveOn ? '<span class="w4-pill w4-pill-accent">LiveHub</span>' : ''}
                ${aiOn ? '<span class="w4-pill w4-pill-warn">AI Active</span>' : ''}
                ${it.is_nvr || it.isNvr ? '<span class="w4-pill">NVR</span>' : ''}
              </div>
              ${id ? `
                <div style="display:flex;gap:6px;margin-top:2px;">
                  <a class="btn btn-sm btn-ghost" href="#cameras/cam/${encodeURIComponent(id)}/osd">Cấu hình</a>
                  <a class="btn btn-sm btn-ghost" href="#review/${encodeURIComponent(id)}/${Number(it.channel || 0)}">Xem lại</a>
                </div>
              ` : ''}
            </div>
          `;
        }).join('')}
      </div>
    </div>
  `).join('');
}

/* ---------- Lifecycle & Module Registration ---------- */

export function showEmapView(subParts) {
  mountShell();
  st.visible = true;
  if (Array.isArray(subParts) && subParts[0] === 'topology') {
    const btn = rootEl()?.querySelector('[data-emap-mode="topology"]');
    btn?.click();
    return;
  }
  refreshMapData();
}

export function hideEmapView() {
  st.visible = false;
  stopJourneyTimer();
  st.drag = null;
}

export function initEmapView() {
  const km = window.KSPModules;
  if (km && typeof km.registerView === 'function') {
    km.registerView('emap', {
      title: 'Bản đồ E-Map & Topology',
      allowViewer: true,
      navItem: {
        group: 'Giám sát & Phân tích',
        label: 'Bản đồ E-Map',
        short: 'E-Map',
        icon: EMAP_ICON,
        bottom: false,
      },
      show: showEmapView,
      hide: hideEmapView,
    });
    return true;
  }
  return false;
}

if (!initEmapView()) {
  window.addEventListener('DOMContentLoaded', () => {
    if (!initEmapView()) window.addEventListener('load', initEmapView, { once: true });
  }, { once: true });
}
