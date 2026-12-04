/**
 * Phase 1 + 2a + 2b ESM Bootstrap & Legacy Bridge:
 * Wires AppShell, Dashboard, System, Camera List/Modals, Camera Detail (7 tabs),
 * Bulk/Results/Firmware (SSEJobRunner), and NVR view cleanly with zero boot races.
 */
import { store } from './core/store.js';
import { initAppShell } from './components/app-shell.js';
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
import { initNvrView, renderNvrList } from './views/nvr.js';
import { reviewOnShow } from './views/review.js';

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

function syncFromBootState() {
  const b = window.__kspBootState;
  if (b) {
    if (b.redbidaEnabled !== undefined) store.set('session.redbidaEnabled', !!b.redbidaEnabled);
    if (b.role) store.set('session.role', b.role);
    renderDashboard({ cameras: b.cameras || [], lastRun: b.lastRun || null });
  }
}

function boot() {
  initAppShell();
  initDashboardView();
  initSystemView();
  initCameraListView();
  initCameraDetail();
  initBulkView();
  initResultsView();
  initFirmwareView();
  initNvrView();
  syncFromBootState();
  const h = (location.hash || '').replace(/^#/, '');
  if (h === 'review' || h.startsWith('review/') || document.getElementById('view-review')?.classList.contains('active')) {
    reviewOnShow();
  }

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
