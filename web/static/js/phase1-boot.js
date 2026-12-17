/**
 * Phase 1–4 ESM Bootstrap & Legacy Bridge:
 * Wires AppShell, Dashboard, Cameras, Camera Detail (7 tabs), Bulk/Results/Firmware,
 * Review + Canvas Scrubber, Scan, NVR, Shinobi, Scheduler, Anti-A, Traffic & Admin System Console.
 */
import { store } from './core/store.js';
import { initAppShell } from './components/app-shell.js';
import { abortActiveSseJob } from './components/sse-job-runner.js';
import { initDashboardView, renderDashboard } from './views/dashboard.js';
import { initSystemView, renderSystemView } from './views/system.js';
import {
  initCameraListView,
  renderCameras,
  renderCameraSkeleton,
  renderBulkSelection,
  setCameraViewMode,
  setCameraSelected,
  fmtStreamInfo,
} from './views/cameras-list.js';
import { openCameraForm, openGallery, openQuickPtz } from './views/cameras-modals.js';
import {
  initCameraDetail,
  openCameraDetail,
  closeCameraDetail,
  startDetailLive,
  setPendingDetailChannel,
  rebootDevice,
} from './views/camera-detail.js';
import {
  initBulkView,
  buildTiles,
  checkPasswordBackup,
  renderBulkSummary,
  selectedCameraIds,
  parseChannels,
} from './views/cameras-bulk.js';
import { initResultsView, renderResults } from './views/cameras-results.js';
import { initFirmwareView } from './views/firmware.js';
import { reviewOnShow } from './views/review.js';
import { initScanView, renderScanResults } from './views/scan.js';
import {
  initNvrView,
  renderNvrList,
  nvrStatusLabel,
  loadNvrListHealth,
  saveNvrWatchdog,
  checkNvrHealth,
  openNvrLinkModal,
} from './views/nvr.js';
import {
  initShinobiView,
  renderShinobiView,
  loadShinobiStatus,
  loadShinobiMonitors,
  shinobiSetState,
  shinobiDeleteMonitor,
  openShinobiEditModal,
  openShinobiVideosModal,
} from './views/shinobi.js';
import {
  initSchedulerView,
  renderSchedulerPanel,
  openSchedulerModal,
} from './views/scheduler.js';
import {
  initAntiAView,
  renderAntiAPanel,
  saveAntiAConfig,
  triggerAntiANow,
} from './views/anti-a.js';
import {
  initTrafficView,
  renderTrafficPanel,
  startTrafficStream,
  stopTrafficStream,
} from './views/traffic.js';
import { initHelpView, helpOnShow } from './views/help.js';
import { initRedbidaView, redbidaOnShow } from './views/redbida/index.js';
import { initEventsView, showEventsView, hideEventsView } from './views/events.js';
import { initLiveWallView, registerLiveWallView } from './views/live-wall.js';
import { initEmapView } from './views/emap.js';
import { initAnalyticsView } from './views/analytics.js';
import { initReviewV2 } from './modules/review-v2.js';
import './modules/events-fts.js';
import './modules/audit-kiosk.js';
import './modules/ha-telegram.js';
import './components/talk-audio.js';

const SIDEBAR_COLLAPSED_KEY = 'kspcam_sidebar_collapsed';

function syncSidebarCollapse(collapsed) {
  document.body.classList.toggle('sidebar-collapsed', !!collapsed);
  const btn = document.getElementById('sidebar-collapse-btn');
  if (btn) {
    btn.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
    btn.title = collapsed ? 'Mở rộng thanh bên' : 'Thu gọn thanh bên';
  }
}

window.__kspCore = { store };
window.__kspDashboard = { render: renderDashboard };
window.__kspSystem = { show: renderSystemView };
window.__kspEvents = { show: showEventsView, hide: hideEventsView };
window.__kspHelp = { show: helpOnShow };
window.__kspRedbida = { show: redbidaOnShow };
window.helpOnShow = helpOnShow;
window.redbidaOnShow = redbidaOnShow;
window.__kspCameras = {
  render: renderCameras,
  renderSkeleton: renderCameraSkeleton,
  renderBulkSelection,
  setViewMode: setCameraViewMode,
  setSelected: setCameraSelected,
  fmtStreamInfo,
  openForm: openCameraForm,
  openGallery,
  openQuickPtz,
};
window.__kspDetail = {
  open: openCameraDetail,
  close: closeCameraDetail,
  startLive: startDetailLive,
  setPendingChannel: setPendingDetailChannel,
  rebootDevice,
};
window.__kspBulk = {
  buildTiles,
  checkPasswordBackup,
  renderSummary: renderBulkSummary,
  selectedCameraIds,
  parseChannels,
  renderResults,
};
window.__kspNvr = {
  render: renderNvrList,
};
window.reviewOnShow = reviewOnShow;
window.__kspOps = {
  scan: { init: initScanView, render: renderScanResults },
  nvr: {
    init: initNvrView,
    render: renderNvrList,
    statusLabel: nvrStatusLabel,
    loadHealth: loadNvrListHealth,
    saveWatchdog: saveNvrWatchdog,
    checkHealth: checkNvrHealth,
    openLinkModal: openNvrLinkModal,
  },
  shinobi: {
    init: initShinobiView,
    render: renderShinobiView,
    loadStatus: loadShinobiStatus,
    loadMonitors: loadShinobiMonitors,
    setState: shinobiSetState,
    deleteMonitor: shinobiDeleteMonitor,
    openEditModal: openShinobiEditModal,
    openVideosModal: openShinobiVideosModal,
  },
  scheduler: {
    init: initSchedulerView,
    render: renderSchedulerPanel,
    openModal: openSchedulerModal,
  },
  antiA: {
    init: initAntiAView,
    render: renderAntiAPanel,
    saveConfig: saveAntiAConfig,
    triggerNow: triggerAntiANow,
  },
  traffic: {
    init: initTrafficView,
    render: renderTrafficPanel,
    start: startTrafficStream,
    stop: stopTrafficStream,
  },
  system: {
    init: initSystemView,
    show: renderSystemView,
  },
  events: {
    init: initEventsView,
    show: showEventsView,
    hide: hideEventsView,
  },
};
window.renderSchedulerPanel = renderSchedulerPanel;
window.openSchedulerModal = openSchedulerModal;

function syncFromBootState() {
  const b = window.__kspBootState;
  if (b) {
    if (b.redbidaEnabled !== undefined) store.set('session.redbidaEnabled', !!b.redbidaEnabled);
    if (b.role) store.set('session.role', b.role);
    renderDashboard({ cameras: b.cameras || [], lastRun: b.lastRun || null });
  }
}

function flushPendingOps() {
  const pending = window.__kspOpsPending;
  const rendered = new Set();
  if (pending && pending.size) {
    for (const key of pending) rendered.add(key);
    pending.clear();
  }
  const isAdmin = (store.get('session.role') || window.__kspBootState?.role) === 'admin';
  if (isAdmin) {
    if (document.getElementById('view-system')?.classList.contains('active')) rendered.add('system');
    if (document.getElementById('view-events')?.classList.contains('active')) rendered.add('events');
    if (document.getElementById('view-nvr')?.classList.contains('active')) rendered.add('nvr');
    const schedPanel = document.getElementById('camera-task-scheduler');
    if (document.getElementById('view-automation')?.classList.contains('active') && schedPanel && !schedPanel.hidden) {
      rendered.add('scheduler');
    }
  }
  if (rendered.has('nvr')) renderNvrList();
  if (rendered.has('shinobi')) renderShinobiView();
  if (rendered.has('anti-a')) renderAntiAPanel();
  if (rendered.has('traffic')) renderTrafficPanel();
  if (rendered.has('scheduler')) renderSchedulerPanel();
  if (rendered.has('system')) renderSystemView();
  if (rendered.has('events')) {
    const evSub = (location.hash || '').replace(/^#/, '').split('/')[1] || '';
    showEventsView(evSub);
  }
}

function boot() {
  initAppShell();
  initDashboardView();
  initSystemView();
  initEventsView();
  initCameraListView();
  initCameraDetail();
  initBulkView();
  initResultsView();
  initFirmwareView();
  initScanView();
  initNvrView();
  initShinobiView();
  initSchedulerView();
  initAntiAView();
  initTrafficView();
  syncFromBootState();
  initHelpView();
  initRedbidaView();
  registerLiveWallView();
  initLiveWallView();
  initEmapView();
  initAnalyticsView();
  initReviewV2();
  const h = (location.hash || '').replace(/^#/, '');
  if (h === 'review' || h.startsWith('review/') || document.getElementById('view-review')?.classList.contains('active')) {
    reviewOnShow();
  }
  if (h === 'help' || h.startsWith('help/') || document.getElementById('view-help')?.classList.contains('active')) {
    helpOnShow();
  }
  if (h === 'redbida' || h.startsWith('redbida/') || document.getElementById('view-redbida')?.classList.contains('active')) {
    redbidaOnShow();
  }
  flushPendingOps();

  document.getElementById('sse-job-cancel')?.addEventListener('click', abortActiveSseJob);

  const savedCollapsed = localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === '1';
  syncSidebarCollapse(savedCollapsed);
  document.getElementById('sidebar-collapse-btn')?.addEventListener('click', () => {
    const next = !document.body.classList.contains('sidebar-collapsed');
    syncSidebarCollapse(next);
    try { localStorage.setItem(SIDEBAR_COLLAPSED_KEY, next ? '1' : '0'); } catch (_) {}
  });

  window.__kspModulesReady = true;
  if (window.__kspCamerasLoaded) {
    renderCameras();
    renderBulkSelection();
    checkPasswordBackup();
    window.__kspReRoute?.();
  }
  window.__kspMarkReady?.();
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', boot);
} else {
  boot();
}
