/* ksp-camera-auto — dashboard logic. Vanilla JS, no build step, no deps. */

/* ---------- inline icons (Tabler-style, stroke 2, currentColor) ---------- */

const ICONS = {
  home: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M4 10.5 12 4l8 6.5"/><path d="M6 9.5V20h12V9.5"/><path d="M10 20v-6h4v6"/></svg>',
  radar: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 12l6-6"/><path d="M12 3a9 9 0 1 0 9 9"/><path d="M12 7a5 5 0 1 0 5 5"/></svg>',
  camera: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="6" width="12" height="12" rx="2"/><path d="M15 10l6-3v10l-6-3"/></svg>',
  upload: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 21V9"/><path d="M7 14l5-5 5 5"/><path d="M5 21h14"/></svg>',
  dots: '<svg width="20" height="20" viewBox="0 0 24 24" fill="currentColor" stroke="none"><circle cx="5" cy="12" r="1.6"/><circle cx="12" cy="12" r="1.6"/><circle cx="19" cy="12" r="1.6"/></svg>',
  sun: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/></svg>',
  moon: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.8A9 9 0 1 1 11.2 3 7 7 0 0 0 21 12.8z"/></svg>',
  logout: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><path d="M16 17l5-5-5-5"/><path d="M21 12H9"/></svg>',
  edit: '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>',
  reload: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-3-6.7"/><path d="M21 3v6h-6"/></svg>',
  help: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M9.5 9.2a2.6 2.6 0 0 1 5.1.8c0 1.6-2.6 2.2-2.6 3.5"/><path d="M12 17h.01"/></svg>',
  video: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m22 8-6 4 6 4V8Z"/><rect width="14" height="12" x="2" y="6" rx="2"/></svg>',
  settings: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 15.5a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7Z"/><path d="M19.4 15a1.7 1.7 0 0 0 .34 1.88l.06.06-1.8 1.8-.06-.06a1.7 1.7 0 0 0-1.88-.34 1.7 1.7 0 0 0-1.03 1.56V20h-2.55v-.1a1.7 1.7 0 0 0-1.03-1.56 1.7 1.7 0 0 0-1.88.34l-.06.06-1.8-1.8.06-.06A1.7 1.7 0 0 0 8.1 15a1.7 1.7 0 0 0-1.56-1.03H6v-2.55h.1A1.7 1.7 0 0 0 7.66 10a1.7 1.7 0 0 0-.34-1.88l-.06-.06 1.8-1.8.06.06A1.7 1.7 0 0 0 11 6.1a1.7 1.7 0 0 0 1.03-1.56V4h2.55v.1A1.7 1.7 0 0 0 15.6 5.66a1.7 1.7 0 0 0 1.88-.34l.06-.06 1.8 1.8-.06.06A1.7 1.7 0 0 0 18.9 9a1.7 1.7 0 0 0 1.56 1.03h.1v2.55h-.1A1.7 1.7 0 0 0 18.9 15Z"/></svg>',
};

// Nav config shared by sidebar / bottom-nav / drawer. Kho camera / Chỉnh
// hàng loạt / Kết quả live on one page (#cameras) so users don't have to
// jump tabs mid-workflow.
const NAV_ITEMS = [
  { group: 'Vận hành', hash: 'dashboard', label: 'Tổng quan', short: 'Tổng quan', icon: ICONS.home, bottom: true },
  { group: 'Vận hành', hash: 'cameras', label: 'Kho camera', short: 'Camera', icon: ICONS.camera, bottom: true },
  { group: 'Vận hành', hash: 'review', label: 'Xem lại', short: 'Xem lại', icon: ICONS.video, bottom: true },
  { group: 'Vận hành', hash: 'scan', label: 'Quét mạng', short: 'Quét', icon: ICONS.radar, bottom: true },
  { group: 'NVR & Tự động', hash: 'nvr', label: 'Đầu ghi NVR', short: 'Đầu ghi', icon: ICONS.camera, bottom: false },
  { group: 'NVR & Tự động', hash: 'shinobi', label: 'Shinobi NVR', short: 'Shinobi', icon: ICONS.video, bottom: false },
  { group: 'NVR & Tự động', hash: 'import', label: 'Nhập Shinobi', short: 'Nhập', icon: ICONS.upload, bottom: false },
  { group: 'NVR & Tự động', hash: 'automation', label: 'Tự động hóa', short: 'Tự động', icon: ICONS.settings, bottom: false },
  { group: 'Cấu hình', hash: 'redbida', label: 'RedBida / OTA', short: 'RedBida', icon: ICONS.settings, bottom: false },
  { group: 'Cấu hình', hash: 'system', label: 'Hệ thống', short: 'Hệ thống', icon: ICONS.settings, bottom: false },
  { group: 'Cấu hình', hash: 'help', label: 'Trợ giúp', short: 'Trợ giúp', icon: ICONS.help, bottom: false },
];
// Old bookmarks/links to the now-merged or renamed tabs still land somewhere
// sensible. 'cameras/nvr' & 'cameras/devices' moved to #nvr; scheduler/anti-a/
// traffic moved to #automation.
const HASH_ALIASES = {
  bulk: 'cameras/bulk',
  results: 'cameras/results',
  'cameras/nvr': 'nvr',
  'cameras/devices': 'nvr',
  'cameras/scheduler': 'automation/scheduler',
  'cameras/anti-a': 'automation/anti-a',
  'cameras/traffic': 'automation/traffic',
};
const CAMERA_TASKS = ['list', 'bulk', 'results'];
const AUTOMATION_TASKS = ['scheduler', 'anti-a', 'traffic'];
// Tabs of the camera detail page (#cameras/cam/<encodedId>/<tab>).
const DETAIL_TABS = ['osd', 'picture', 'video', 'audio', 'network', 'ptz', 'ai', 'maint'];


/* ---------- state ---------- */

let cameras = [];
const selectedCameraSet = new Set();
const probeCache = {}; // id -> streamInfo[]
let scanResults = [];
let lastRun = null; // { type, total, ok, fail, time }

window.__kspCamerasBridge = {
  getCameras: () => cameras,
  getSelectedSet: () => selectedCameraSet,
  getProbeCache: () => probeCache,
  rememberProbeResult: (id, payload) => rememberProbeResult(id, payload),
  loadCameras: () => loadCameras(),
  gotoDetail: (id, tab) => gotoCameraDetail(id, tab),
  rebootDevice: (c) => window.__kspDetail?.rebootDevice?.(c),
  renderDashboard: () => renderDashboard(),
  setLastRun: (run) => { lastRun = run; renderDashboard(); },
  buildTiles: (ids) => window.__kspBulk?.buildTiles?.(ids) || [],
  startDetailLive: () => window.__kspDetail?.startLive?.(),
  setPendingDetailChannel: (ch) => window.__kspDetail?.setPendingChannel?.(ch),
};

function fmtStreamInfo(list) {
  return window.__kspCameras?.fmtStreamInfo ? window.__kspCameras.fmtStreamInfo(list) : '';
}

function rememberProbeResult(id, payload) {
  const result = Array.isArray(payload) ? { streams: payload } : (payload || {});
  const streams = Array.isArray(result.streams) ? result.streams : [];
  probeCache[id] = streams;
  cameras = cameras.map(c => c.id === id ? Object.assign({}, c, {
    port: result.port || c.port,
    serialNumber: result.serialNumber || c.serialNumber || '',
  }) : c);
  return streams;
}

/* ---------- routing ---------- */

function normalizedHash() {
  let raw = (location.hash || '#dashboard').slice(1);
  if (HASH_ALIASES[raw]) raw = HASH_ALIASES[raw];
  return raw;
}

function currentHash() {
  // Keep only the view part: "#help/wifi" routes to the help view, and
  // help.js reads the article id from the full location.hash itself.
  const h = normalizedHash().split('/')[0];
  return NAV_ITEMS.some(n => n.hash === h) ? h : 'dashboard';
}

// cameraHashParts returns the alias-resolved segments after '#cameras/'.
function cameraHashParts() {
  const parts = normalizedHash().split('/');
  return parts[0] === 'cameras' ? parts.slice(1) : [];
}

function currentAutomationTask() {
  const parts = normalizedHash().split('/');
  return (parts[0] === 'automation' && AUTOMATION_TASKS.includes(parts[1])) ? parts[1] : 'scheduler';
}

// currentDetail parses '#cameras/cam/<encodedId>/<tab>' into {id, tab}, or
// null when the hash addresses a plain task tab instead. Camera ids contain a
// colon (host:port) so they are percent-encoded, same as review.js does.
function currentDetail() {
  const parts = cameraHashParts();
  if (parts[0] !== 'cam' || !parts[1]) return null;
  let id;
  try { id = decodeURIComponent(parts[1]); } catch (e) { id = parts[1]; }
  const tab = DETAIL_TABS.includes(parts[2]) ? parts[2] : 'osd';
  return { id, tab };
}

function currentCameraTask() {
  const parts = cameraHashParts();
  return CAMERA_TASKS.includes(parts[0]) ? parts[0] : 'list';
}

function setCameraTask(task) {
  location.hash = '#cameras/' + (CAMERA_TASKS.includes(task) ? task : 'list');
}

function cameraDetailHash(id, tab) {
  return '#cameras/cam/' + encodeURIComponent(id) + '/' + (DETAIL_TABS.includes(tab) ? tab : 'osd');
}

function gotoCameraDetail(id, tab) { location.hash = cameraDetailHash(id, tab); }

function renderCameraTask() {
  const detail = currentDetail();
  const task = currentCameraTask();
  // Detail mode takes over the whole camera workspace: task panels, the tab
  // strip and the page heading all step aside so one camera fills the screen.
  document.querySelectorAll('[data-camera-panel]').forEach(el => {
    el.hidden = !!detail || el.dataset.cameraPanel !== task;
  });
  document.getElementById('camera-detail').hidden = !detail;
  document.getElementById('camera-task-tabs').hidden = !!detail;
  document.querySelector('#view-cameras .page-heading').hidden = !!detail;
  document.querySelectorAll('[data-camera-task]').forEach(el => {
    const active = !detail && el.dataset.cameraTask === task;
    el.classList.toggle('active', active);
    if (active) el.setAttribute('aria-current', 'page');
    else el.removeAttribute('aria-current');
  });
  if (detail) { window.__kspDetail?.open?.(detail); return; }
  window.__kspDetail?.close?.();
  if (task === 'bulk') renderBulkSelection();
}

function renderAutomationTask() {
  const task = currentAutomationTask();
  document.querySelectorAll('[data-automation-panel]').forEach(el => {
    el.hidden = el.dataset.automationPanel !== task;
  });
  document.querySelectorAll('[data-automation-task]').forEach(el => {
    const active = el.dataset.automationTask === task;
    el.classList.toggle('active', active);
    if (active) el.setAttribute('aria-current', 'page');
    else el.removeAttribute('aria-current');
  });
  if (task === 'scheduler' && typeof renderSchedulerPanel === 'function') renderSchedulerPanel();
  if (task === 'anti-a') renderAntiAPanel();
  if (task === 'traffic') renderTrafficPanel();
  if (task !== 'traffic' && typeof stopTrafficStream === 'function') stopTrafficStream();
}

function setRoute() {
  if (resolveLegacyHash()) return;
  let hash = currentHash();
  if (hash !== 'cameras') window.__kspDetail?.close?.();
  if (hash !== 'automation' && typeof stopTrafficStream === 'function') stopTrafficStream();
  // A viewer is locked to the review view — bounce any other route back.
  if (appRole === 'viewer' && hash !== 'review') { location.hash = '#review'; return; }
  if (!appRedbidaEnabled && hash === 'redbida') { location.hash = '#dashboard'; return; }
  document.querySelectorAll('.view').forEach(v => v.classList.toggle('active', v.dataset.view === hash));
  const item = NAV_ITEMS.find(n => n.hash === hash);
  document.getElementById('view-title').textContent = item ? item.label : '';
  document.querySelectorAll('[data-nav-hash]').forEach(el => {
    el.classList.toggle('active', el.dataset.navHash === hash);
  });
  closeDrawer();
  if (hash === 'cameras') renderCameraTask();
  if (hash === 'nvr') window.__kspNvr?.render?.();
  if (hash === 'automation') renderAutomationTask();
  if (hash === 'dashboard') renderDashboard();
  if (hash === 'system' && window.__kspSystem?.show) window.__kspSystem.show();
  if (hash === 'shinobi') renderShinobiView();
  if (hash === 'redbida') {
    if (window.redbidaOnShow) window.redbidaOnShow();
    else window.addEventListener('load', () => { if (window.redbidaOnShow) window.redbidaOnShow(); }, { once: true });
  }
  if (hash === 'review') {
    // reviewOnShow may not exist yet if review.js is still loading (a viewer is
    // forced here during init, before the later <script> runs) — retry on load.
    if (window.reviewOnShow) window.reviewOnShow();
    else window.addEventListener('load', () => { if (window.reviewOnShow) window.reviewOnShow(); }, { once: true });
  }
}

function markReadyIfDone() {
  if (window.__kspAppInitDone && window.__kspModulesReady) {
    window.__kspReady = true;
  }
}
window.__kspReRoute = setRoute;
window.__kspMarkReady = markReadyIfDone;

function goto(hash) { location.hash = '#' + hash; }

/* ---------- nav rendering (sidebar / bottom-nav / drawer) ---------- */

// appRole gates the UI fail-closed until /api/config returns.
let appRole = null;
let appRedbidaEnabled = false;
function navItems() {
  if (appRole !== 'admin') return NAV_ITEMS.filter(n => n.hash === 'review');
  return NAV_ITEMS.filter(n => n.hash !== 'redbida' || appRedbidaEnabled);
}

function buildNav() {
  const items = navItems();
  const sidebar = document.getElementById('sidebar-nav');
  let lastGroup = '';
  sidebar.innerHTML = items.map(n => {
    const hdr = (n.group && n.group !== lastGroup)
      ? `<div class="nav-section-title">${escapeHtml(n.group)}</div>`
      : '';
    lastGroup = n.group || lastGroup;
    return `${hdr}<a class="nav-link" href="#${n.hash}" data-nav-hash="${n.hash}">${n.icon}<span class="nav-label">${n.label}</span></a>`;
  }).join('');

  const bottomnav = document.getElementById('bottomnav');
  bottomnav.innerHTML = items.filter(n => n.bottom !== false).map(n => `
    <a class="bottomnav-item" href="#${n.hash}" data-nav-hash="${n.hash}">${n.icon}<span>${n.short || n.label}</span></a>
  `).join('') + `
    <button class="bottomnav-item" id="drawer-open-btn" type="button">${ICONS.dots}<span>Menu</span></button>
  `;

  const drawer = document.getElementById('drawer-nav');
  drawer.innerHTML = items.filter(n => n.bottom === false).map(n => `
    <a class="drawer-item" href="#${n.hash}" data-nav-hash="${n.hash}">${n.icon}<span>${n.label}</span></a>
  `).join('') + `
    <button class="drawer-item" id="drawer-theme-btn" type="button">${ICONS.moon}<span>Đổi giao diện sáng/tối</span></button>
    <a class="drawer-item logout-link" href="${new URL('logout', document.baseURI).toString()}">${ICONS.logout}<span>Đăng xuất</span></a>
  `;
}

function openDrawer() {
  document.getElementById('drawer').classList.add('open');
  document.getElementById('drawer-backdrop').classList.add('open');
}
function closeDrawer() {
  document.getElementById('drawer').classList.remove('open');
  document.getElementById('drawer-backdrop').classList.remove('open');
}

/* ---------- theme ---------- */

function effectiveTheme() {
  const attr = document.documentElement.getAttribute('data-theme');
  if (attr) return attr;
  return window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
}
function setTheme(t) {
  document.documentElement.setAttribute('data-theme', t);
  localStorage.setItem('kspcam-theme', t);
}
function toggleTheme() { setTheme(effectiveTheme() === 'dark' ? 'light' : 'dark'); }

/* ---------- dashboard ---------- */

function renderDashboard() {
  window.__kspBootState = Object.assign(window.__kspBootState || {}, {
    role: appRole, redbidaEnabled: appRedbidaEnabled, cameras, lastRun,
  });
  if (window.__kspDashboard?.render) {
    window.__kspDashboard.render({ cameras, lastRun });
    return;
  }
  const totalEl = document.getElementById('stat-total');
  const dahuaEl = document.getElementById('stat-dahua');
  const hikEl = document.getElementById('stat-hik');
  if (totalEl) totalEl.textContent = cameras.length;
  if (dahuaEl) dahuaEl.textContent = cameras.filter(c => c.vendor === 'dahua').length;
  if (hikEl) hikEl.textContent = cameras.filter(c => c.vendor === 'hikvision').length;
}

/* ---------- cameras table (delegated to js/views/cameras-list.js) ---------- */

function renderCameraSkeleton() { window.__kspCameras?.renderSkeleton?.(); }
function setCameraViewMode(mode) { window.__kspCameras?.setViewMode?.(mode); }
function renderCameras() { window.__kspCameras?.render?.(); }

async function loadCameras() {
  renderCameraSkeleton();
  try {
    cameras = await api('/api/cameras');
    window.__kspCamerasLoaded = true;
    for (const id of selectedCameraSet) if (!cameras.some(c => c.id === id)) selectedCameraSet.delete(id);
    renderCameras();
    renderBulkSelection();
    window.__kspBulk?.checkPasswordBackup?.();
    setRoute();
  } catch (e) {
    document.getElementById('cam-tbody').innerHTML =
      `<tr><td colspan="7"><span class="msg err">Lỗi tải danh sách: ${escapeHtml(e.message)}</span></td></tr>`;
  }
}

// resolveLegacyHash rewrites the one deep link that can't be a static alias:
// '#cameras/devices/nvr-storage' meant "open the first NVR's storage page".
// It runs from setRoute (not just at boot, as it used to), so pasting the link
// into an already-loaded tab works instead of silently doing nothing. Returns
// true when it redirected — the caller should stop and wait for the new hash.
function resolveLegacyHash() {
  const raw = (location.hash || '').slice(1);
  if (raw !== 'cameras/devices/nvr-storage') return false;
  const nvr = cameras.find(x => x.isNvr);
  if (!nvr) {
    // Inventory not loaded yet: loadCameras() calls setRoute again once it is.
    if (cameras.length) { location.hash = '#nvr'; return true; }
    return false;
  }
  location.hash = cameraDetailHash(nvr.id, 'maint');
  return true;
}


function setCameraSelected(id, selected) { window.__kspCameras?.setSelected?.(id, selected); }
function renderBulkSelection() { window.__kspCameras?.renderBulkSelection?.(); }
function openCameraForm(cam) { window.__kspCameras?.openForm?.(cam); }
function openGallery(tiles) { window.__kspCameras?.openGallery?.(tiles); }
function formatBytes(n) {
  if (!n || n < 0) return "0";
  const gb = n / (1024 * 1024 * 1024);
  if (gb >= 1) return gb.toFixed(1) + " GB";
  return (n / (1024 * 1024)).toFixed(0) + " MB";
}

/* ---------- network scan ---------- */

// Discovery payloads are intentionally best-effort.  ONVIF devices often
// omit a vendor/port, and Dahua OEMs such as Lechange are variously reported
// as "LC", "Lechange", or "Dahua".  Normalize only the aliases we can map
// safely so the add-to-inventory and credential-test paths receive a vendor
// the backend understands.
function scanVendorClass(value) {
  const text = String(value == null ? '' : value).trim().toLocaleLowerCase();
  if (!text) return '';
  if (/(^|[^a-z0-9])(dahua|kbvision|lechange|imou)([^a-z0-9]|$)/.test(text) ||
      /(^|[^a-z0-9])ipc[-_](?:h|c|f|a|b|k|p|w)[a-z0-9_-]*/.test(text) ||
      /(^|[^a-z0-9])lc(?:[-_\s]|$)/.test(text) ||
      (/(^|[^a-z0-9])ip[_-]?camera([^a-z0-9]|$)/.test(text) &&
        /(^|[^a-z0-9])general([^a-z0-9]|$)/.test(text))) return 'dahua';
  if (/(^|[^a-z0-9])hikvision([^a-z0-9]|$)/.test(text) || text === 'hik' || text.startsWith('hik-')) return 'hikvision';
  if (/(^|[^a-z0-9])tiandy([^a-z0-9]|$)/.test(text)) return 'tiandy';
  if (/(^|[^a-z0-9])(raysharp|advantech|n10256|vc31)([^a-z0-9]|$)/.test(text)) return 'raysharp';
  if (/(^|[^a-z0-9])(xiongmai|xmeye|icsee|vitacam|jftech|sofia)([^a-z0-9]|$)/.test(text)) return 'xiongmai';
  if (/(^|[^a-z0-9])(tvt|nvms|secuvision|nvr-08|td-33|td-31)([^a-z0-9]|$)/.test(text)) return 'tvt';
  return '';
}

function scanPortNumber(value) {
  const n = Number.parseInt(value, 10);
  return Number.isInteger(n) && n > 0 && n <= 65535 ? n : 0;
}

function normalizeScanResult(raw) {
  const result = raw && typeof raw === 'object' ? Object.assign({}, raw) : {};
  const hints = [result.vendor, result.model, result.name, result.manufacturer, result.deviceType, result.via];
  let vendor = scanVendorClass(result.vendor);
  if (!vendor) vendor = scanVendorClass(hints.join(' '));
  const reportedPort = scanPortNumber(result.port);
  // A private Dahua/Hik port is a stronger signal than an absent vendor.
  if (!vendor && [37777, 37778, 8888].includes(reportedPort)) vendor = 'dahua';
  if (!vendor && reportedPort === 8000) vendor = 'hikvision';
  if (!vendor && reportedPort === 34567) vendor = 'xiongmai';
  if (!vendor) vendor = String(result.vendor == null ? '' : result.vendor).trim();
  let port = reportedPort;
  if (!port && vendor === 'dahua') port = 37777;
  if (!port && vendor === 'hikvision') port = 8000;
  if (!port && vendor === 'xiongmai') port = 34567;
  if (!port && vendor === 'tvt') port = 80;
  return Object.assign(result, { vendor, port });
}

function scanResultList(payload) {
  if (Array.isArray(payload)) return payload;
  if (!payload || typeof payload !== 'object') return [];
  for (const key of ['devices', 'results', 'data']) {
    if (Array.isArray(payload[key])) return payload[key];
  }
  return [];
}

function renderScanResults() {
  const tbody = document.getElementById('scan-tbody');
  if (!scanResults.length) {
    tbody.innerHTML = '<tr><td colspan="9" class="empty-hint">Chưa quét.</td></tr>';
  } else {
    tbody.innerHTML = scanResults.map((r, i) => `
      <tr>
        <td><input type="checkbox" class="scan-cb" data-scan-idx="${i}" aria-label="Chọn ${escapeHtml(r.ip)}"></td>
        <td data-label="IP">${escapeHtml(r.ip)}</td>
        <td data-label="Cổng">${r.port ? escapeHtml(String(r.port)) : ''}</td>
        <td data-label="Hãng">${escapeHtml(r.vendor || '')}</td>
        <td data-label="Model">${escapeHtml(r.model || '')}</td>
        <td data-label="MAC">${escapeHtml(r.mac || '')}</td>
        <td data-label="Nguồn">${escapeHtml(r.via || '')}</td>
        <td data-label="Trạng thái" id="scan-status-${i}"></td>
        <td class="actions-cell"><button class="btn btn-secondary" data-scan-add="${i}">Thêm vào kho</button></td>
      </tr>
    `).join('');
  }
  updateScanTrySelection();
}

// updateScanTrySelection enables/disables the bulk try-password button and
// updates its selected-count label based on how many .scan-cb rows are
// ticked — mirrors the existing selectedCameraIds()/bulk-selected pattern
// used by the camera table.
function updateScanTrySelection() {
  const n = document.querySelectorAll('.scan-cb:checked').length;
  document.getElementById('scan-try-btn').disabled = n === 0;
  document.getElementById('scan-try-count').textContent = n ? `${n} thiết bị đã chọn` : '';
}

async function runScan(body, btn) {
  const msg = document.getElementById('scan-msg');
  msg.textContent = ''; msg.className = 'msg';
  setBusy(btn, true, 'Đang quét...');
  try {
    const payload = await api('/api/scan', { method: 'POST', body: JSON.stringify(body) });
    scanResults = scanResultList(payload).map(normalizeScanResult);
    renderScanResults();
    msg.textContent = scanResults.length ? `Tìm thấy ${scanResults.length} thiết bị.` : 'Không tìm thấy thiết bị nào.';
    msg.className = scanResults.length ? 'msg ok' : 'msg';
  } catch (e) {
    msg.textContent = 'Lỗi quét: ' + e.message;
    msg.className = 'msg err';
    showToast('Lỗi quét: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

document.getElementById('scan-lan-btn').addEventListener('click', () => {
  runScan({ method: 'all' }, document.getElementById('scan-lan-btn'));
});

document.getElementById('scan-nmap-btn').addEventListener('click', () => {
  const subnet = document.getElementById('scan-subnet').value.trim();
  const msg = document.getElementById('scan-msg');
  if (!/^\d{1,3}(\.\d{1,3}){3}\/\d{1,2}$/.test(subnet)) {
    msg.textContent = 'Nhập subnet dạng CIDR, ví dụ 192.168.1.0/24.';
    msg.className = 'msg err';
    return;
  }
  runScan({ method: 'nmap', subnet }, document.getElementById('scan-nmap-btn'));
});

document.getElementById('scan-tbody').addEventListener('click', async (ev) => {
  const btn = ev.target.closest('button[data-scan-add]');
  if (!btn) return;
  const index = parseInt(btn.dataset.scanAdd, 10);
  const r = scanResults[index];
  if (!r) return;
  const status = document.getElementById('scan-status-' + index);
  const username = document.getElementById('scan-try-user').value.trim();
  const password = document.getElementById('scan-try-pass').value;
  setBusy(btn, true, 'Đang lưu...');
  try {
    await api('/api/cameras', {
      method: 'POST',
      body: JSON.stringify({
        name: r.model || r.name || '',
        host: r.ip || '',
        port: r.port || 0,
        vendor: r.vendor || '',
        username,
        password,
      }),
    });
    if (status) status.innerHTML = '<span class="badge ok">Đã lưu</span>';
    showToast('Đã thêm/cập nhật camera trong kho.', 'ok');
    // Refresh the hidden inventory view without leaving the scan workflow.
    await loadCameras();
  } catch (e) {
    if (status) status.innerHTML = `<span class="badge fail">Lỗi: ${escapeHtml(e.message)}</span>`;
    showToast('Lỗi lưu camera: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
});
document.getElementById('scan-tbody').addEventListener('change', (ev) => {
  if (ev.target.classList.contains('scan-cb')) updateScanTrySelection();
});
document.getElementById('scan-select-all').addEventListener('change', (ev) => {
  document.querySelectorAll('.scan-cb').forEach(cb => { cb.checked = ev.target.checked; });
  updateScanTrySelection();
});

/* ---------- Thử mật khẩu hàng loạt (Quét mạng) ---------- */

const scanTryProgress = progressBar('scan-try-progress');
const setScanTryProgress = (index, total, label) => scanTryProgress.set(index, total, label);

// scanStatusBadge renders one row's Trạng thái cell: green "OK" on success,
// red with the error (title tooltip) on failure.
function scanStatusBadge(ev) {
  if (ev.ok) return '<span class="badge ok">OK</span>';
  const err = String((ev && (ev.err || ev.error || ev.message || ev.detail)) || '').trim();
  const title = err ? ` title="${escapeHtml(err)}"` : '';
  const detail = err ? `<span class="scan-status-error">: ${escapeHtml(err)}</span>` : '';
  return `<span class="badge fail"${title}>Lỗi</span>${detail}`;
}

document.getElementById('scan-try-btn').addEventListener('click', async () => {
  const idxs = Array.from(document.querySelectorAll('.scan-cb:checked')).map(cb => parseInt(cb.dataset.scanIdx, 10));
  if (!idxs.length) return;
  const username = document.getElementById('scan-try-user').value.trim();
  const password = document.getElementById('scan-try-pass').value;
  if (!username) { showToast('Cần nhập tài khoản.', 'err'); return; }

  const targets = idxs.map(i => {
    const r = scanResults[i];
    return { ip: r.ip, vendor: r.vendor || '', port: r.port || 0, label: r.model || r.mac || '' };
  });
  // idxByIP maps back to the scanResults index so a "result" event (keyed by
  // ip) can find its row again — two selected rows could share an IP only if
  // the same device showed up via two discovery methods, in which case both
  // get updated together, which is harmless.
  const idxByIP = {};
  idxs.forEach(i => {
    const ip = scanResults[i].ip;
    (idxByIP[ip] = idxByIP[ip] || []).push(i);
  });

  const btn = document.getElementById('scan-try-btn');
  const msg = document.getElementById('scan-try-msg');
  msg.textContent = ''; msg.className = 'msg';
  idxs.forEach(i => { document.getElementById('scan-status-' + i).innerHTML = ''; });
  setBusy(btn, true, 'Đang thử...');
  let okCount = 0;
  try {
    const resp = await fetch('/api/scan/try-password', {
      method: 'POST', headers: jsonHeaders,
      body: JSON.stringify({ targets, username, password, timeoutSeconds: timeoutSec() }),
    });
    if (resp.status === 401) { location.href = '/login'; return; }
    if (!resp.ok || !resp.body) {
      const text = await resp.text().catch(() => '');
      let m = text || resp.statusText;
      try { const j = JSON.parse(text); if (j && j.error) m = j.error; } catch (e) { /* not JSON */ }
      throw new Error(m);
    }
    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buf = '';
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      buf += decoder.decode(value, { stream: true });
      const parts = buf.split('\n\n');
      buf = parts.pop();
      for (const part of parts) {
        const line = part.split('\n').find(l => l.startsWith('data: '));
        if (!line) continue;
        let ev;
        try { ev = JSON.parse(line.slice(6)); } catch (e) { continue; }
        if (ev.type === 'start') {
          setScanTryProgress(ev.index, ev.total, `Đang thử ${ev.index}/${ev.total}: ${ev.ip}`);
        } else if (ev.type === 'result') {
          if (ev.ok) okCount++;
          (idxByIP[ev.ip] || []).forEach(i => {
            const cell = document.getElementById('scan-status-' + i);
            if (cell) cell.innerHTML = scanStatusBadge(ev);
          });
        } else if (ev.type === 'done') {
          setScanTryProgress(null);
        }
      }
    }
    msg.textContent = `Xong: ${okCount}/${idxs.length} đăng nhập được.`;
    msg.className = okCount ? 'msg ok' : 'msg';
  } catch (e) {
    msg.textContent = 'Lỗi: ' + e.message;
    msg.className = 'msg err';
    showToast('Lỗi thử mật khẩu: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
    setScanTryProgress(null);
  }
});

/* ---------- Shinobi import ---------- */

document.getElementById('imp-file').addEventListener('change', (ev) => {
  const f = ev.target.files && ev.target.files[0];
  if (!f) return;
  const reader = new FileReader();
  reader.onload = () => {
    document.getElementById('imp-json').value = reader.result || '';
    const m = document.getElementById('imp-msg');
    m.className = 'msg'; m.textContent = `Đã nạp file "${f.name}". Bấm "Nhập vào kho".`;
  };
  reader.onerror = () => {
    const m = document.getElementById('imp-msg');
    m.className = 'msg err'; m.textContent = 'Không đọc được file.';
  };
  reader.readAsText(f);
});

document.getElementById('imp-btn').addEventListener('click', async () => {
  const msg = document.getElementById('imp-msg');
  const raw = document.getElementById('imp-json').value.trim();
  if (!raw) { msg.className = 'msg err'; msg.textContent = 'Dán JSON Shinobi vào đã.'; return; }
  const btn = document.getElementById('imp-btn');
  setBusy(btn, true, 'Đang nhập...');
  msg.className = 'msg'; msg.textContent = 'Đang nhập...';
  try {
    const res = await api('/api/import', {
      method: 'POST',
      body: JSON.stringify({
        json: raw,
        hikPort: parseInt(document.getElementById('imp-hik-port').value, 10) || 80,
        dahuaPort: parseInt(document.getElementById('imp-dahua-port').value, 10) || 37777,
      }),
    });
    const n = (res.added || []).length;
    msg.className = 'msg ok';
    msg.textContent = `Đã nhập ${n} camera` + (res.skipped ? `, bỏ qua ${res.skipped} (thiếu host).` : '.');
    showToast(`Đã nhập ${n} camera.`, 'ok');
    document.getElementById('imp-json').value = '';
    await loadCameras();
  } catch (e) {
    msg.className = 'msg err';
    msg.textContent = 'Lỗi: ' + e.message;
    showToast('Lỗi: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
});

/* ---------- Shinobi NVR Management ---------- */

let shinobiStatusCache = null;
let shinobiMonitorsCache = [];

async function renderShinobiView() {
  await Promise.all([loadShinobiStatus(), loadShinobiMonitors()]);
  populateShinobiPresetDropdown();
}

async function loadShinobiStatus() {
  const statBadge = document.getElementById('shinobi-stat-badge');
  const statUrl = document.getElementById('shinobi-stat-url');
  const statGroup = document.getElementById('shinobi-stat-group');
  const statCount = document.getElementById('shinobi-stat-count');
  const dashLink = document.getElementById('shinobi-open-dashboard');
  const msg = document.getElementById('shinobi-status-msg');

  if (!statBadge) return;
  statBadge.className = 'badge';
  statBadge.textContent = 'Đang kiểm tra…';
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }

  try {
    const st = await api('/api/shinobi/status');
    shinobiStatusCache = st;
    if (!st.configured) {
      statBadge.className = 'badge badge-warn';
      statBadge.textContent = 'Chưa cấu hình';
      statUrl.textContent = '(trống trong config.yaml)';
      statGroup.textContent = '–';
      statCount.textContent = '0';
      dashLink.style.display = 'none';
      if (msg) {
        msg.className = 'msg info';
        msg.textContent = 'Shinobi chưa được cấu hình API URL / API Key trong file config.yaml.';
      }
    } else if (st.connected) {
      statBadge.className = 'badge badge-ok';
      statBadge.textContent = 'Đã kết nối ●';
      statUrl.textContent = st.apiUrl || '–';
      statGroup.textContent = st.groupKey || '–';
      statCount.textContent = String(st.monitorCount || 0);
      dashLink.style.display = 'inline-block';
      dashLink.href = st.apiUrl || '#';
    } else {
      statBadge.className = 'badge badge-err';
      statBadge.textContent = 'Mất kết nối ●';
      statUrl.textContent = st.apiUrl || '–';
      statGroup.textContent = st.groupKey || '–';
      statCount.textContent = '–';
      dashLink.style.display = 'inline-block';
      dashLink.href = st.apiUrl || '#';
      if (msg && st.error) {
        msg.className = 'msg err';
        msg.textContent = 'Không kết nối được tới Shinobi API: ' + st.error;
      }
    }
  } catch (err) {
    statBadge.className = 'badge badge-err';
    statBadge.textContent = 'Lỗi kết nối';
    if (msg) {
      msg.className = 'msg err';
      msg.textContent = 'Lỗi truy vấn trạng thái: ' + err.message;
    }
  }
}

async function loadShinobiMonitors() {
  const tbody = document.getElementById('shinobi-tbody');
  if (!tbody) return;
  tbody.innerHTML = '<tr><td colspan="8" class="empty-hint">Đang tải danh sách monitor…</td></tr>';

  try {
    const mons = await api('/api/shinobi/monitors');
    shinobiMonitorsCache = Array.isArray(mons) ? mons : [];
    renderShinobiMonitorsTable(shinobiMonitorsCache);
  } catch (err) {
    tbody.innerHTML = `<tr><td colspan="8" class="empty-hint" style="color:var(--err);">Lỗi tải monitors: ${escapeHtml(err.message)}</td></tr>`;
  }
}

function renderShinobiMonitorsTable(mons) {
  const tbody = document.getElementById('shinobi-tbody');
  if (!tbody) return;
  if (!mons || mons.length === 0) {
    tbody.innerHTML = '<tr><td colspan="8" class="empty-hint">Chưa có monitor nào trên Shinobi. Bấm "+ Thêm Monitor mới" hoặc "Đồng bộ từ KSP-Cam sang Shinobi".</td></tr>';
    return;
  }

  tbody.innerHTML = mons.map(m => {
    const mode = m.mode || 'idle';
    let modeBadge = '<span class="badge">' + escapeHtml(mode) + '</span>';
    if (mode === 'record') modeBadge = '<span class="badge badge-ok">Ghi hình (record)</span>';
    else if (mode === 'start') modeBadge = '<span class="badge badge-ok">Xem (start)</span>';
    else if (mode === 'stop') modeBadge = '<span class="badge badge-warn">Tắt (stop)</span>';

    const vcodec = (m.details && m.details.vcodec) || 'copy';
    const host = m.host || (m.details && m.details.auto_host ? m.details.auto_host.split('@')[1] || m.details.auto_host : '–');
    const port = m.port || (m.details && m.details.port) || '554';

    return `<tr>
      <td><code>${escapeHtml(m.mid)}</code></td>
      <td><strong>${escapeHtml(m.name || m.mid)}</strong></td>
      <td>${escapeHtml(host)}</td>
      <td>${escapeHtml(port)}</td>
      <td>${modeBadge}</td>
      <td><code>${escapeHtml(vcodec)}</code></td>
      <td><span class="muted">${escapeHtml(m.type || 'h264')}</span></td>
      <td style="text-align:right;">
        <div class="row" style="justify-content:flex-end;gap:0.35rem;">
          <button class="btn btn-xs btn-secondary" onclick="shinobiSetState('${escapeHtml(m.mid)}', 'record')" title="Bật ghi hình">Ghi</button>
          <button class="btn btn-xs btn-secondary" onclick="shinobiSetState('${escapeHtml(m.mid)}', 'start')" title="Xem luồng">Xem</button>
          <button class="btn btn-xs btn-secondary" onclick="shinobiSetState('${escapeHtml(m.mid)}', 'stop')" title="Dừng stream">Tắt</button>
          <button class="btn btn-xs btn-secondary" onclick="openShinobiVideosModal('${escapeHtml(m.mid)}')" title="Xem video đã lưu">Video</button>
          <button class="btn btn-xs btn-secondary" onclick="openShinobiEditModal('${escapeHtml(m.mid)}')" title="Chỉnh sửa">${ICONS.edit || 'Sửa'}</button>
          <button class="btn btn-xs btn-danger" onclick="shinobiDeleteMonitor('${escapeHtml(m.mid)}')" title="Xóa monitor">✕</button>
        </div>
      </td>
    </tr>`;
  }).join('');
}

async function shinobiSetState(mid, state) {
  try {
    await api('/api/shinobi/monitors', {
      method: 'POST',
      body: JSON.stringify({ action: 'state', monitorId: mid, state: state }),
    });
    showToast(`Đã chuyển monitor ${mid} sang chế độ ${state}`, 'ok');
    await loadShinobiMonitors();
    await loadShinobiStatus();
  } catch (err) {
    showToast(`Lỗi đổi trạng thái: ${err.message}`, 'err');
  }
}

async function shinobiDeleteMonitor(mid) {
  const confirmed = await showConfirm('Xóa Monitor Shinobi', `Bạn có chắc muốn xóa monitor "${mid}" khỏi Shinobi?`, { danger: true, okLabel: 'Xóa Monitor' });
  if (!confirmed) return;
  try {
    await api('/api/shinobi/monitors', {
      method: 'POST',
      body: JSON.stringify({ action: 'delete', monitorId: mid }),
    });
    showToast(`Đã xóa monitor ${mid}`, 'ok');
    await loadShinobiMonitors();
    await loadShinobiStatus();
  } catch (err) {
    showToast(`Lỗi xóa monitor: ${err.message}`, 'err');
  }
}

function populateShinobiPresetDropdown() {
  const select = document.getElementById('mon-preset');
  if (!select) return;
  select.innerHTML = '<option value="">-- Chọn camera trong kho để tự điền --</option>' +
    cameras.map(c => `<option value="${escapeHtml(c.id)}">${escapeHtml(c.name || c.id)} (${escapeHtml(c.host)} - ${escapeHtml(c.vendor)})</option>`).join('');

  select.onchange = () => {
    const dev = cameras.find(c => c.id === select.value);
    if (!dev) return;
    const sanitizedHost = dev.host.replace(/[^a-zA-Z0-9_-]/g, '_');
    const mid = dev.nvrChannel > 0 ? `cam_${sanitizedHost}_c${dev.nvrChannel}` : `cam_${sanitizedHost}_${dev.port || 37777}`;
    let path = `/cam/realmonitor?channel=${dev.nvrChannel || 1}&subtype=0`;
    if (dev.vendor === 'hikvision') {
      path = `/Streaming/Channels/${(dev.nvrChannel || 1) * 100 + 1}`;
    }

    document.getElementById('mon-mid').value = mid;
    document.getElementById('mon-name').value = dev.name || dev.id;
    document.getElementById('mon-host').value = dev.host;
    document.getElementById('mon-port').value = '554';
    document.getElementById('mon-path').value = path;
    document.getElementById('mon-user').value = dev.username || 'admin';
    document.getElementById('mon-pass').value = dev.password || '';
    document.getElementById('mon-mode').value = 'record';
    document.getElementById('mon-vcodec').value = 'copy';
  };
}

function openShinobiEditModal(mid) {
  const dlg = document.getElementById('shinobi-edit-modal');
  const title = document.getElementById('shinobi-edit-title');
  const form = document.getElementById('shinobi-edit-form');
  const msg = document.getElementById('shinobi-modal-msg');
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }

  populateShinobiPresetDropdown();

  if (mid) {
    title.textContent = `Chỉnh sửa Monitor: ${mid}`;
    const m = shinobiMonitorsCache.find(x => x.mid === mid);
    if (m) {
      document.getElementById('mon-mid').value = m.mid;
      document.getElementById('mon-mid').readOnly = true;
      document.getElementById('mon-name').value = m.name || m.mid;
      document.getElementById('mon-host').value = m.host || '';
      document.getElementById('mon-port').value = m.port || (m.details && m.details.port) || '554';
      document.getElementById('mon-path').value = m.path || '';
      document.getElementById('mon-user').value = (m.details && m.details.muser) || '';
      document.getElementById('mon-pass').value = (m.details && m.details.mpass) || '';
      document.getElementById('mon-mode').value = m.mode || 'record';
      document.getElementById('mon-vcodec').value = (m.details && m.details.vcodec) || 'copy';
    }
  } else {
    title.textContent = 'Thêm Monitor mới';
    form.reset();
    document.getElementById('mon-mid').readOnly = false;
    document.getElementById('mon-port').value = '554';
    document.getElementById('mon-mode').value = 'record';
    document.getElementById('mon-vcodec').value = 'copy';
  }

  openDialog(dlg);
}

async function openShinobiVideosModal(mid) {
  const dlg = document.getElementById('shinobi-videos-modal');
  const title = document.getElementById('shinobi-videos-title');
  const tbody = document.getElementById('shinobi-videos-tbody');
  title.textContent = `Video đã ghi hình: ${mid}`;
  tbody.innerHTML = '<tr><td colspan="5" class="empty-hint">Đang tải danh sách video…</td></tr>';
  openDialog(dlg);

  try {
    const videos = await api(`/api/shinobi/videos?mid=${encodeURIComponent(mid)}&limit=50`);
    if (!videos || videos.length === 0) {
      tbody.innerHTML = '<tr><td colspan="5" class="empty-hint">Chưa có video bản ghi nào được lưu trên Shinobi.</td></tr>';
      return;
    }

    tbody.innerHTML = videos.map(v => {
      const timeStr = v.time ? new Date(v.time).toLocaleString('vi-VN') : '–';
      const endStr = v.end ? new Date(v.end).toLocaleTimeString('vi-VN') : '–';
      const sizeMB = v.size > 0 ? (v.size / (1024 * 1024)).toFixed(1) + ' MB' : '–';
      const href = v.href || (shinobiStatusCache && shinobiStatusCache.apiUrl ? `${shinobiStatusCache.apiUrl}${v.href}` : '#');

      return `<tr>
        <td><code>${escapeHtml(v.filename || v.mid)}</code></td>
        <td>${escapeHtml(timeStr)}</td>
        <td>${escapeHtml(endStr)}</td>
        <td>${escapeHtml(sizeMB)}</td>
        <td>
          <a class="btn btn-xs btn-secondary" href="${escapeHtml(href)}" target="_blank" rel="noopener">Tải video ↗</a>
        </td>
      </tr>`;
    }).join('');
  } catch (err) {
    tbody.innerHTML = `<tr><td colspan="5" class="empty-hint" style="color:var(--err);">Lỗi tải video: ${escapeHtml(err.message)}</td></tr>`;
  }
}

function wireShinobiTabEvents() {
  const refreshBtn = document.getElementById('shinobi-refresh-btn');
  if (refreshBtn) refreshBtn.addEventListener('click', renderShinobiView);

  const checkBtn = document.getElementById('shinobi-check-conn-btn');
  if (checkBtn) checkBtn.addEventListener('click', loadShinobiStatus);

  const addBtn = document.getElementById('shinobi-add-btn');
  if (addBtn) addBtn.addEventListener('click', () => openShinobiEditModal(null));

  const editClose = document.getElementById('shinobi-edit-close');
  if (editClose) editClose.addEventListener('click', () => closeDialog(document.getElementById('shinobi-edit-modal')));

  const editCancel = document.getElementById('shinobi-modal-cancel');
  if (editCancel) editCancel.addEventListener('click', () => closeDialog(document.getElementById('shinobi-edit-modal')));

  const vidsClose = document.getElementById('shinobi-videos-close');
  if (vidsClose) vidsClose.addEventListener('click', () => closeDialog(document.getElementById('shinobi-videos-modal')));

  // Manual Trigger 1: Push Sync (cameras.yaml -> Shinobi)
  const syncToBtn = document.getElementById('shinobi-sync-to-btn');
  if (syncToBtn) {
    syncToBtn.addEventListener('click', async () => {
      const msg = document.getElementById('shinobi-sync-msg');
      setBusy(syncToBtn, true, 'Đang đồng bộ sang Shinobi…');
      if (msg) { msg.textContent = ''; msg.className = 'msg'; }
      try {
        const report = await api('/api/shinobi/sync-to-shinobi', { method: 'POST' });
        const errCount = (report.errors && report.errors.length) || 0;
        let txt = `Đồng bộ sang Shinobi thành công: Tạo mới ${report.created || 0}, Cập nhật ${report.updated || 0}, Giữ nguyên ${report.unchanged || 0}.`;
        if (errCount > 0) txt += ` (Gặp ${errCount} lỗi: ${report.errors.join('; ')})`;
        if (msg) {
          msg.className = errCount > 0 ? 'msg warn' : 'msg ok';
          msg.textContent = txt;
        }
        showToast(txt, errCount > 0 ? 'warn' : 'ok');
        await renderShinobiView();
      } catch (err) {
        if (msg) {
          msg.className = 'msg err';
          msg.textContent = 'Lỗi đồng bộ sang Shinobi: ' + err.message;
        }
        showToast('Lỗi đồng bộ: ' + err.message, 'err');
      } finally {
        setBusy(syncToBtn, false);
      }
    });
  }

  // Manual Trigger 2: Pull Sync (Shinobi -> cameras.yaml)
  const syncFromBtn = document.getElementById('shinobi-sync-from-btn');
  if (syncFromBtn) {
    syncFromBtn.addEventListener('click', async () => {
      const msg = document.getElementById('shinobi-sync-msg');
      setBusy(syncFromBtn, true, 'Đang đồng bộ về KSP-Cam…');
      if (msg) { msg.textContent = ''; msg.className = 'msg'; }
      try {
        const report = await api('/api/shinobi/sync-from-shinobi', { method: 'POST' });
        const errCount = (report.errors && report.errors.length) || 0;
        let txt = `Đồng bộ từ Shinobi về KSP-Cam thành công: Thêm mới ${report.added || 0}, Đã có/Bỏ qua ${report.skipped || 0}.`;
        if (errCount > 0) txt += ` (Gặp ${errCount} lỗi: ${report.errors.join('; ')})`;
        if (msg) {
          msg.className = errCount > 0 ? 'msg warn' : 'msg ok';
          msg.textContent = txt;
        }
        showToast(txt, errCount > 0 ? 'warn' : 'ok');
        await loadCameras();
        await renderShinobiView();
      } catch (err) {
        if (msg) {
          msg.className = 'msg err';
          msg.textContent = 'Lỗi đồng bộ từ Shinobi: ' + err.message;
        }
        showToast('Lỗi đồng bộ: ' + err.message, 'err');
      } finally {
        setBusy(syncFromBtn, false);
      }
    });
  }

  // Form Submit Add/Edit
  const editForm = document.getElementById('shinobi-edit-form');
  if (editForm) {
    editForm.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const modalMsg = document.getElementById('shinobi-modal-msg');
      const submitBtn = document.getElementById('shinobi-modal-submit');
      if (modalMsg) { modalMsg.textContent = ''; modalMsg.className = 'msg'; }

      const mid = document.getElementById('mon-mid').value.trim();
      const name = document.getElementById('mon-name').value.trim();
      const host = document.getElementById('mon-host').value.trim();
      const port = document.getElementById('mon-port').value.trim() || '554';
      const path = document.getElementById('mon-path').value.trim();
      const user = document.getElementById('mon-user').value.trim();
      const pass = document.getElementById('mon-pass').value.trim();
      const mode = document.getElementById('mon-mode').value;
      const vcodec = document.getElementById('mon-vcodec').value;

      let autoHost = `rtsp://${host}:${port}${path}`;
      if (user && pass) {
        autoHost = `rtsp://${encodeURIComponent(user)}:${encodeURIComponent(pass)}@${host}:${port}${path}`;
      } else if (user) {
        autoHost = `rtsp://${encodeURIComponent(user)}@${host}:${port}${path}`;
      }

      const mon = {
        mid: mid,
        name: name,
        type: 'h264',
        mode: mode,
        host: host,
        port: port,
        protocol: 'rtsp',
        path: path,
        ext: 'mp4',
        details: {
          auto_host: autoHost,
          muser: user,
          mpass: pass,
          port: port,
          protocol: 'rtsp',
          stream_type: 'mp4',
          stream_flv_type: 'ws',
          vcodec: vcodec,
          acodec: 'copy',
          stream_acodec: 'copy',
          record_vcodec: vcodec,
          record_acodec: 'copy',
          cust_input: '',
          cust_stream: '',
          cust_record: '-tag:v hvc1 -segment_format_options movflags=+faststart',
          wall_clock_timestamp_ignore: '0',
          snap: '0',
          detector: '0',
          input_maps: '',
          input_map_choices: {
            stream: [],
            snap: [],
            record: [],
            record_timelapse: [],
            detector: [],
            detector_object: [],
            detector_sip_buffer: [],
          },
        },
      };

      const isEdit = document.getElementById('mon-mid').readOnly;
      const action = isEdit ? 'edit' : 'add';

      setBusy(submitBtn, true);
      try {
        await api('/api/shinobi/monitors', {
          method: 'POST',
          body: JSON.stringify({ action: action, monitorId: mid, monitor: mon }),
        });
        showToast(isEdit ? `Đã cập nhật monitor ${mid}` : `Đã thêm monitor ${mid}`, 'ok');
        closeDialog(document.getElementById('shinobi-edit-modal'));
        await renderShinobiView();
      } catch (err) {
        if (modalMsg) {
          modalMsg.className = 'msg err';
          modalMsg.textContent = 'Lỗi: ' + err.message;
        }
      } finally {
        setBusy(submitBtn, false);
      }
    });
  }
}

/* ---------- init ---------- */

async function init() {
  // Learn the session role first fail-closed so the nav/views can be gated for a viewer.
  try {
    const cfg = await api('/api/config');
    appRole = (cfg && cfg.role === 'admin') ? 'admin' : 'viewer';
    appRedbidaEnabled = cfg?.redbidaEnabled === true;
  } catch (e) {
    appRole = 'viewer';
    appRedbidaEnabled = false;
  }
  window.__kspBootState = Object.assign(window.__kspBootState || {}, {
    role: appRole, redbidaEnabled: appRedbidaEnabled, cameras, lastRun,
  });
  if (window.__kspCore?.store) {
    window.__kspCore.store.set('session.redbidaEnabled', appRedbidaEnabled);
    window.__kspCore.store.set('session.role', appRole);
  }
  try {
    const savedHash = sessionStorage.getItem('kspcam_return_hash');
    if (savedHash && (!location.hash || location.hash === '#dashboard')) {
      sessionStorage.removeItem('kspcam_return_hash');
      location.hash = savedHash;
    }
  } catch (_) {}
  if (appRole === 'viewer') {
    document.body.classList.add('role-viewer');
    if (currentHash() !== 'review') location.hash = '#review';
  }
  buildNav();
  document.getElementById('topbar-back')?.addEventListener('click', () => {
    if (history.length > 1) history.back();
    else goto('cameras/list');
  });
  wireShinobiTabEvents();

  const themeBtn = document.getElementById('theme-toggle');
  themeBtn.innerHTML = `<span class="icon-sun">${ICONS.sun}</span><span class="icon-moon">${ICONS.moon}</span>`;
  themeBtn.addEventListener('click', toggleTheme);

  document.addEventListener('click', (ev) => {
    const goBtn = ev.target.closest('[data-goto]');
    if (goBtn) { goto(goBtn.dataset.goto); return; }
    if (ev.target.closest('#drawer-open-btn')) { openDrawer(); return; }
    if (ev.target.closest('#drawer-theme-btn')) { toggleTheme(); return; }
    if (ev.target.closest('.drawer-item[href^="#"]')) { closeDrawer(); return; }
  });
  document.getElementById('drawer-backdrop').addEventListener('click', closeDrawer);

  wireSettingsPopover();
  wireAntiAGuardian();
  wireTrafficInspector();

  window.addEventListener('hashchange', setRoute);
  setRoute();

  if (appRole !== 'viewer') await loadCameras();
  // Boot barrier for e2e: wait for both app.js and ESM modules to land.
  window.__kspAppInitDone = true;
  markReadyIfDone();
}

// ---------- Anti-A Guardian Panel Logic ----------

function formatDateTime(isoString) {
  if (!isoString) return '—';
  try {
    const d = new Date(isoString);
    if (isNaN(d.getTime())) return String(isoString);
    const pad = n => String(n).padStart(2, '0');
    const hours = pad(d.getHours());
    const mins = pad(d.getMinutes());
    const secs = pad(d.getSeconds());
    const day = pad(d.getDate());
    const month = pad(d.getMonth() + 1);
    const year = d.getFullYear();
    return `${hours}:${mins}:${secs} ${day}/${month}/${year}`;
  } catch (e) {
    return String(isoString);
  }
}

async function renderAntiAPanel() {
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
    const res = await fetch('/api/anti-a');
    if (!res.ok) throw new Error(await res.text());
    const data = await res.json();

    if (badge) {
      badge.textContent = data.running ? '🟢 Đang bảo vệ' : '⚪ Đã tắt';
      badge.className = data.running ? 'badge success' : 'badge';
    }
    if (runningText) {
      runningText.textContent = data.running ? 'Hoạt động (Active)' : 'Đã tạm dừng (Disabled)';
      runningText.style.color = data.running ? 'var(--success, #10b981)' : 'var(--muted, #94a3b8)';
    }
    if (lastCheck) {
      lastCheck.textContent = data.lastCheck ? formatDateTime(data.lastCheck) : 'Chưa quét';
    }
    if (nextCheck) {
      nextCheck.textContent = data.nextCheck ? formatDateTime(data.nextCheck) : '—';
    }
    if (infractionsCount) {
      infractionsCount.textContent = `${data.infractionsCount} lần`;
      infractionsCount.style.color = data.infractionsCount > 0 ? 'var(--danger, #ef4444)' : 'var(--success, #10b981)';
    }
    if (msgEl && data.statusMessage) {
      msgEl.textContent = data.statusMessage;
      msgEl.className = data.infractionsCount > 0 ? 'msg warn' : 'msg info';
    }

    if (enableToggle) enableToggle.value = data.enabled ? 'true' : 'false';
    if (intervalInput) intervalInput.value = data.intervalMinutes || 30;
    if (modeSelect) modeSelect.value = data.mode || 'random';

    if (tbody) {
      const logs = data.recentLogs || [];
      if (logs.length === 0) {
        tbody.innerHTML = '<tr><td colspan="6" class="empty-hint">Chưa có vi phạm nào được ghi nhận. Hệ thống đang bảo vệ an toàn.</td></tr>';
      } else {
        tbody.innerHTML = logs.map(log => {
          const statusClass = log.success ? 'badge success' : 'badge danger';
          const statusText = log.success ? 'Thành công' : 'Thất bại';
          return `<tr>
            <td data-label="Thời gian">${escapeHtml(formatDateTime(log.timestamp))}</td>
            <td data-label="Camera"><strong>${escapeHtml(log.cameraName || log.cameraId)}</strong></td>
            <td data-label="Host">${escapeHtml(log.host || '—')}</td>
            <td data-label="Codec">${escapeHtml(log.detectedCodec || '—')} ${log.smartCodec ? '(SmartCodec)' : '(Tắt Smart)'}</td>
            <td data-label="Hành động">${escapeHtml(log.actionTaken || '—')}</td>
            <td data-label="Kết quả"><span class="${statusClass}">${statusText}</span> ${log.error ? `<br><small class="muted">${escapeHtml(log.error)}</small>` : ''}</td>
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

async function saveAntiAConfig() {
  const enableToggle = document.getElementById('anti-a-enabled-toggle');
  const intervalInput = document.getElementById('anti-a-interval-input');
  const modeSelect = document.getElementById('anti-a-mode-select');
  const msgEl = document.getElementById('anti-a-msg');

  const enabled = enableToggle?.value === 'true';
  const intervalMinutes = parseInt(intervalInput?.value, 10) || 30;
  const mode = modeSelect?.value || 'random';

  try {
    if (msgEl) {
      msgEl.textContent = 'Đang lưu cấu hình...';
      msgEl.className = 'msg info';
    }
    const res = await fetch('/api/anti-a', {
      method: 'POST',
      headers: jsonHeaders,
      body: JSON.stringify({
        enabled: enabled,
        intervalMinutes: intervalMinutes,
        mode: mode,
      }),
    });
    if (!res.ok) throw new Error(await res.text());
    if (msgEl) {
      msgEl.textContent = 'Đã lưu cấu hình Anti-A Guardian thành công!';
      msgEl.className = 'msg success';
    }
    await renderAntiAPanel();
  } catch (err) {
    if (msgEl) {
      msgEl.textContent = 'Lỗi lưu cấu hình: ' + err.message;
      msgEl.className = 'msg err';
    }
  }
}

async function triggerAntiANow() {
  const btn = document.getElementById('anti-a-trigger-btn');
  const msgEl = document.getElementById('anti-a-msg');

  if (btn) {
    btn.disabled = true;
    btn.textContent = '⏳ Đang quét & khóa...';
  }

  try {
    if (msgEl) {
      msgEl.textContent = 'Đang kích hoạt quét và khóa toàn bộ camera về H.265+ / AAC...';
      msgEl.className = 'msg info';
    }
    const res = await fetch('/api/anti-a/trigger', {
      method: 'POST',
      headers: jsonHeaders,
      body: JSON.stringify({}),
    });
    if (!res.ok) throw new Error(await res.text());
    const data = await res.json();
    if (msgEl) {
      msgEl.textContent = `⚡ Hoàn tất: Đã kiểm tra và khóa ${data.enforced} camera về H.265 + Smart Codec + Audio AAC!`;
      msgEl.className = 'msg success';
    }
    await renderAntiAPanel();
  } catch (err) {
    if (msgEl) {
      msgEl.textContent = 'Lỗi kích hoạt Anti-A: ' + err.message;
      msgEl.className = 'msg err';
    }
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.textContent = '⚡ Quét & Khóa Toàn Bộ Ngay';
    }
  }
}

function wireAntiAGuardian() {
  document.getElementById('anti-a-save-btn')?.addEventListener('click', saveAntiAConfig);
  document.getElementById('anti-a-trigger-btn')?.addEventListener('click', triggerAntiANow);
  document.getElementById('anti-a-refresh-logs-btn')?.addEventListener('click', renderAntiAPanel);
}

// The per-device timeout is global (every API call reads it), so it lives in a
// topbar popover rather than buried at the bottom of the bulk-edit card, and
// persists across reloads.
function wireSettingsPopover() {
  const btn = document.getElementById('settings-toggle');
  const pop = document.getElementById('settings-popover');
  const input = document.getElementById('g-timeout');
  const saved = parseInt(localStorage.getItem(TIMEOUT_KEY), 10);
  if (saved > 0) input.value = saved;
  input.addEventListener('change', () => {
    const v = parseInt(input.value, 10);
    if (v > 0) localStorage.setItem(TIMEOUT_KEY, String(v));
  });
  btn.addEventListener('click', (ev) => {
    ev.stopPropagation();
    pop.hidden = !pop.hidden;
    btn.setAttribute('aria-expanded', pop.hidden ? 'false' : 'true');
  });
  document.addEventListener('click', (ev) => {
    if (pop.hidden || pop.contains(ev.target) || ev.target === btn) return;
    pop.hidden = true;
    btn.setAttribute('aria-expanded', 'false');
  });
}

// ---------- Network Traffic Inspector (iftop) Logic ----------

let trafficEventSource = null;
let trafficIsLive = false;
let trafficLatestSnapshot = null;

function formatBps(bps) {
  if (!bps || bps <= 0) return '0.0 Kbps';
  if (bps >= 1000000) {
    return (bps / 1000000).toFixed(2) + ' Mbps';
  }
  return (bps / 1000).toFixed(1) + ' Kbps';
}

async function renderTrafficPanel() {
  await loadTrafficInterfaces();
  if (!trafficIsLive) {
    // If not live, fetch a point-in-time snapshot to show initial data
    fetchTrafficSnapshot();
  }
}

async function loadTrafficInterfaces() {
  const select = document.getElementById('traffic-iface-select');
  if (!select) return;

  try {
    const res = await fetch('/api/network/traffic/interfaces');
    if (!res.ok) throw new Error(await res.text());
    const data = await res.json();
    const ifaces = data.interfaces || [];
    const def = data.default || (ifaces.length > 0 ? ifaces[0] : 'eth0');

    const currentVal = select.value;
    select.innerHTML = ifaces.map(ifi => {
      const isDef = ifi === def ? ' (Mặc định)' : '';
      return `<option value="${escapeHtml(ifi)}">${escapeHtml(ifi)}${isDef}</option>`;
    }).join('');

    if (currentVal && ifaces.includes(currentVal)) {
      select.value = currentVal;
    } else if (def) {
      select.value = def;
    }
  } catch (err) {
    console.error('Failed to load interfaces:', err);
  }
}

async function fetchTrafficSnapshot() {
  const select = document.getElementById('traffic-iface-select');
  const iface = select ? select.value : '';

  try {
    const res = await fetch('/api/network/traffic/snapshot?iface=' + encodeURIComponent(iface));
    if (!res.ok) throw new Error(await res.text());
    const snap = await res.json();
    trafficLatestSnapshot = snap;
    renderTrafficSnapshot(snap);
  } catch (err) {
    console.error('Failed to fetch snapshot:', err);
  }
}

function startTrafficStream() {
  stopTrafficStream();

  const select = document.getElementById('traffic-iface-select');
  const iface = select ? select.value : '';
  const toggleBtn = document.getElementById('traffic-toggle-btn');
  const badge = document.getElementById('traffic-status-badge');

  trafficIsLive = true;
  if (toggleBtn) {
    toggleBtn.textContent = '⏹️ Dừng Giám Sát';
    toggleBtn.className = 'btn btn-danger';
  }
  if (badge) {
    badge.textContent = '🟢 Đang chạy Live';
    badge.className = 'badge success';
  }

  const url = '/api/network/traffic/stream?iface=' + encodeURIComponent(iface);
  trafficEventSource = new EventSource(url);

  trafficEventSource.onmessage = (ev) => {
    try {
      const snap = JSON.parse(ev.data);
      trafficLatestSnapshot = snap;
      renderTrafficSnapshot(snap);
    } catch (err) {
      console.error('Error parsing traffic SSE data:', err);
    }
  };

  trafficEventSource.onerror = (err) => {
    console.warn('Traffic SSE connection error/closed:', err);
    if (trafficIsLive) {
      if (badge) {
        badge.textContent = '🟡 Đang kết nối lại...';
        badge.className = 'badge warn';
      }
    }
  };
}

function stopTrafficStream() {
  if (trafficEventSource) {
    trafficEventSource.close();
    trafficEventSource = null;
  }
  trafficIsLive = false;

  const toggleBtn = document.getElementById('traffic-toggle-btn');
  const badge = document.getElementById('traffic-status-badge');
  if (toggleBtn) {
    toggleBtn.textContent = '🟢 Bật Giám Sát';
    toggleBtn.className = 'btn btn-primary';
  }
  if (badge) {
    badge.textContent = '⚪ Đã dừng';
    badge.className = 'badge';
  }
}

function renderTrafficSnapshot(snap) {
  if (!snap) return;

  const rxEl = document.getElementById('traffic-stat-rx');
  const txEl = document.getElementById('traffic-stat-tx');
  const peakEl = document.getElementById('traffic-stat-peak');
  const flowsEl = document.getElementById('traffic-stat-flows');
  const tbody = document.getElementById('traffic-tbody');
  const searchInput = document.getElementById('traffic-search-input');
  const onlyCamsCheck = document.getElementById('traffic-only-cams');

  if (rxEl) rxEl.textContent = formatBps(snap.stats?.rxRate2sBps);
  if (txEl) txEl.textContent = formatBps(snap.stats?.txRate2sBps);
  if (peakEl) peakEl.textContent = formatBps(snap.stats?.peakRateBps);

  const searchFilter = (searchInput?.value || '').trim().toLowerCase();
  const onlyCams = onlyCamsCheck?.checked === true;

  let flows = snap.flows || [];
  if (onlyCams) {
    flows = flows.filter(f => f.isCamera);
  }
  if (searchFilter) {
    flows = flows.filter(f => {
      const target = `${f.srcHost}:${f.srcPort} ${f.dstHost}:${f.dstPort} ${f.service} ${f.cameraName || ''}`.toLowerCase();
      return target.includes(searchFilter);
    });
  }

  if (flowsEl) {
    flowsEl.textContent = `${flows.length} / ${snap.stats?.activeFlows || flows.length} luồng`;
  }

  if (!tbody) return;

  if (flows.length === 0) {
    if (!trafficIsLive) {
      tbody.innerHTML = '<tr><td colspan="7" class="empty-hint">Bấm "Bật Giám Sát" để bắt đầu theo dõi lưu lượng mạng thời gian thực.</td></tr>';
    } else {
      tbody.innerHTML = '<tr><td colspan="7" class="empty-hint">Chưa có luồng dữ liệu nào khớp với bộ lọc trên card mạng này.</td></tr>';
    }
    return;
  }

  // Calculate max rate for percentage bar
  let maxRate = 1000;
  for (const f of flows) {
    if (f.rate2sBps > maxRate) maxRate = f.rate2sBps;
  }

  tbody.innerHTML = flows.map(f => {
    const pct = Math.min(100, Math.max(2, (f.rate2sBps / maxRate) * 100));
    const camBadge = f.isCamera ? `<span class="iftop-tag-camera">📷 ${escapeHtml(f.cameraName || 'Camera')}</span>` : '';
    
    return `<tr>
      <td data-label="Luồng Kết Nối">
        <div style="display: flex; flex-direction: column; gap: 2px;">
          <div>${camBadge}<strong>${escapeHtml(f.srcHost)}:${f.srcPort}</strong></div>
          <div style="font-size: 0.8rem; color: var(--muted, #94a3b8);">⇄ ${escapeHtml(f.dstHost)}:${f.dstPort}</div>
        </div>
      </td>
      <td data-label="Dịch vụ">
        <span class="badge ${f.service.includes('RTSP') ? 'success' : ''}">${escapeHtml(f.service)}</span>
      </td>
      <td data-label="2s Rate" class="rate-cell" style="text-align: right; color: var(--text);">${formatBps(f.rate2sBps)}</td>
      <td data-label="10s Rate" class="rate-cell" style="text-align: right; color: var(--muted);">${formatBps(f.rate10sBps)}</td>
      <td data-label="40s Rate" class="rate-cell" style="text-align: right; color: var(--muted);">${formatBps(f.rate40sBps)}</td>
      <td data-label="Tổng Byte" class="rate-cell" style="text-align: right;">${formatBytes(f.totalBytes)}</td>
      <td data-label="Tỷ lệ Băng Thông">
        <div class="iftop-bar-wrap">
          <div class="iftop-bar-meter">
            <div class="iftop-bar-fill" style="width: ${pct}%;"></div>
          </div>
        </div>
      </td>
    </tr>`;
  }).join('');
}

function wireTrafficInspector() {
  document.getElementById('traffic-toggle-btn')?.addEventListener('click', () => {
    if (trafficIsLive) {
      stopTrafficStream();
    } else {
      startTrafficStream();
    }
  });

  document.getElementById('traffic-iface-select')?.addEventListener('change', () => {
    if (trafficIsLive) {
      startTrafficStream();
    } else {
      fetchTrafficSnapshot();
    }
  });

  document.getElementById('traffic-search-input')?.addEventListener('input', () => {
    if (trafficLatestSnapshot) {
      renderTrafficSnapshot(trafficLatestSnapshot);
    }
  });

  document.getElementById('traffic-only-cams')?.addEventListener('change', () => {
    if (trafficLatestSnapshot) {
      renderTrafficSnapshot(trafficLatestSnapshot);
    }
  });

  document.getElementById('detail-traffic-shortcut-btn')?.addEventListener('click', () => {
    const detail = currentDetail();
    let searchIP = '';
    if (detail && detail.id) {
      const dev = cameras.find(c => c.id === detail.id);
      if (dev && dev.host) searchIP = dev.host;
    }
    location.hash = '#automation/traffic';
    const searchInput = document.getElementById('traffic-search-input');
    if (searchInput && searchIP) {
      searchInput.value = searchIP;
    }
    startTrafficStream();
  });
}


init();
