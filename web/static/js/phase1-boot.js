/**
 * Phase 1 ESM Bootstrap & Legacy Bridge:
 * Wires AppShell, Dashboard, System telemetry, Sidebar collapse state, and proxy-safe links.
 */
import { store } from './core/store.js';
import { initAppShell } from './components/app-shell.js';
import { initDashboardView, renderDashboard } from './views/dashboard.js';
import { initSystemView, renderSystemView } from './views/system.js';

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
  syncFromBootState();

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
