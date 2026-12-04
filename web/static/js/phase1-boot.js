/**
 * Phase 1 ESM Bootstrap & Legacy Bridge:
 * Wires AppShell, Dashboard, System telemetry, Sidebar collapse state, and proxy-safe links.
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
  syncFromBootState();
  if (window.__kspCamerasLoaded) {
    renderCameras();
    renderBulkSelection();
  }

  const savedCollapsed = localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === '1';
  syncSidebarCollapse(savedCollapsed);
  document.getElementById('sidebar-collapse-btn')?.addEventListener('click', () => {
    const next = !document.body.classList.contains('sidebar-collapsed');
    syncSidebarCollapse(next);
    try { localStorage.setItem(SIDEBAR_COLLAPSED_KEY, next ? '1' : '0'); } catch (_) {}
  });
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', boot);
} else {
  boot();
}
