/* ksp-camera-auto — dashboard logic. Vanilla JS, no build step, no deps. */
(function () {
'use strict';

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
  bell: '<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M10 5a2 2 0 1 1 4 0 7 7 0 0 1 4 6v3a4 4 0 0 0 2 3H4a4 4 0 0 0 2-3v-3a7 7 0 0 1 4-6"/><path d="M9 17v1a3 3 0 0 0 6 0v-1"/></svg>',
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
  { group: 'Vận hành', hash: 'events', label: 'Sự kiện', short: 'Sự kiện', icon: ICONS.bell, bottom: false },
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
  if (NAV_ITEMS.some(n => n.hash === h)) return h;
  if (window.KSPModules?.views && window.KSPModules.views[h]) return h;
  return 'dashboard';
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

function currentEventsTab() {
  const parts = normalizedHash().split('/');
  return (parts[0] === 'events' && parts[1]) ? parts[1] : '';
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
  if (hash !== 'events') window.__kspEvents?.hide?.();
  if (hash !== 'automation' && typeof stopTrafficStream === 'function') stopTrafficStream();
  const kspModViews = window.KSPModules?.views || {};
  for (const [k, mod] of Object.entries(kspModViews)) {
    if (k !== hash && typeof mod?.hide === 'function') mod.hide();
  }
  const activeMod = kspModViews[hash];
  // A viewer is locked to the review view (or modular views that explicitly allow viewers) — bounce any other route back.
  if (appRole === 'viewer' && hash !== 'review' && !activeMod?.allowViewer) { location.hash = '#review'; return; }
  if (!appRedbidaEnabled && hash === 'redbida') { location.hash = '#dashboard'; return; }
  document.querySelectorAll('.view').forEach(v => v.classList.toggle('active', v.dataset.view === hash));
  const item = NAV_ITEMS.find(n => n.hash === hash);
  document.getElementById('view-title').textContent = item ? item.label : (activeMod?.title || '');
  document.querySelectorAll('[data-nav-hash]').forEach(el => {
    el.classList.toggle('active', el.dataset.navHash === hash);
  });
  closeDrawer();
  if (hash === 'cameras') renderCameraTask();
  if (hash === 'nvr') window.__kspNvr?.render?.();
  if (hash === 'automation') renderAutomationTask();
  if (hash === 'dashboard') renderDashboard();
  if (hash === 'events' && window.__kspEvents?.show) window.__kspEvents.show(currentEventsTab());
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
  if (activeMod && typeof activeMod.show === 'function') {
    activeMod.show(normalizedHash().split('/').slice(1));
  }
}

// Additive modular view/feature registry for Wave 1/2 views (#live-wall, #emap, #analytics, PWA, etc.).
const kspModules = window.KSPModules = window.KSPModules || {};
kspModules.views = kspModules.views || {};
kspModules.registerView = function registerView(hash, handler) {
  if (!hash || !handler) return;
  kspModules.views[hash] = handler;
  if (handler.navItem && !NAV_ITEMS.some(n => n.hash === hash)) {
    NAV_ITEMS.push(Object.assign({ hash }, handler.navItem));
    if (appRole !== null) buildNav();
  }
  if (currentHash() === hash) setRoute();
};
kspModules.rebuildNav = buildNav;
kspModules.icons = ICONS;

function markReadyIfDone() {
  if (window.__kspAppInitDone && window.__kspModulesReady) {
    window.__kspReady = true;
  }
}
window.__kspReRoute = setRoute;
window.__kspMarkReady = markReadyIfDone;
window.setRoute = setRoute;
window.markReadyIfDone = markReadyIfDone;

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

/* ---------- NVR link & list (delegated to js/views/nvr.js) ---------- */
window.__kspOpsBridge = {
  getCameras: () => cameras,
  loadCameras: () => loadCameras(),
  cameraDetailHash: (id, tab) => cameraDetailHash(id, tab),
  currentDetail: () => currentDetail(),
};

function setCameraSelected(id, selected) { window.__kspCameras?.setSelected?.(id, selected); }

function renderNvrList() {
  if (window.__kspOps?.nvr) return window.__kspOps.nvr.render();
  (window.__kspOpsPending = window.__kspOpsPending || new Set()).add('nvr');
}
function nvrStatusLabel(status) {
  if (window.__kspOps?.nvr?.statusLabel) return window.__kspOps.nvr.statusLabel(status);
  return ({ healthy: 'Tốt', repairing: 'Đang sửa', warning: 'Cảnh báo', critical: 'Lỗi ghi hình', unknown: 'Chưa rõ' })[status] || 'Chưa rõ';
}
async function loadNvrListHealth(id) { return window.__kspOps?.nvr?.loadHealth?.(id); }
async function saveNvrWatchdog(row) { return window.__kspOps?.nvr?.saveWatchdog?.(row); }
async function checkNvrHealth(id, button) { return window.__kspOps?.nvr?.checkHealth?.(id, button); }

function renderBulkSelection() { window.__kspCameras?.renderBulkSelection?.(); }
function openCameraForm(cam) { window.__kspCameras?.openForm?.(cam); }
function openGallery(tiles) { window.__kspCameras?.openGallery?.(tiles); }
function formatBytes(n) {
  if (!n || n < 0) return "0";
  const gb = n / (1024 * 1024 * 1024);
  if (gb >= 1) return gb.toFixed(1) + " GB";
  return (n / (1024 * 1024)).toFixed(0) + " MB";
}

/* ---------- network scan & Shinobi import (delegated to js/views/scan.js) ---------- */

/* ---------- Shinobi NVR Management (delegated to js/views/shinobi.js) ---------- */

function renderShinobiView() {
  if (window.__kspOps?.shinobi) return window.__kspOps.shinobi.render();
  (window.__kspOpsPending = window.__kspOpsPending || new Set()).add('shinobi');
}

function wireShinobiTabEvents() {
  window.__kspOps?.shinobi?.init?.();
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

// ---------- Anti-A Guardian Panel (delegated to js/views/anti-a.js) ----------

function renderAntiAPanel() {
  if (window.__kspOps?.antiA) return window.__kspOps.antiA.render();
  (window.__kspOpsPending = window.__kspOpsPending || new Set()).add('anti-a');
}

function wireAntiAGuardian() {
  window.__kspOps?.antiA?.init?.();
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

// ---------- Network Traffic Inspector (delegated to js/views/traffic.js) ----------

function renderTrafficPanel() {
  if (window.__kspOps?.traffic) return window.__kspOps.traffic.render();
  (window.__kspOpsPending = window.__kspOpsPending || new Set()).add('traffic');
}

function stopTrafficStream() {
  window.__kspOps?.traffic?.stop?.();
}

function wireTrafficInspector() {
  window.__kspOps?.traffic?.init?.();
}


init();
})();
