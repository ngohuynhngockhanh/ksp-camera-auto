/**
 * AppShell: renders Desktop Sidebar (grouped domains), Sticky Safe-Area Topbar,
 * Mobile 5-slot BottomNav + More Drawer, and Theme/Timeout/Viewer chrome controls.
 */
import { store } from '../core/store.js';
import { resolveUrl } from '../core/url.js';
import { escapeHtml } from '../core/dom.js';
import { openJobRunnerModal, renderJobPill } from './sse-job-runner.js';

export const SHELL_DOMAINS = [
  { group: 'Vận hành', id: 'dashboard', label: 'Tổng quan', hash: 'dashboard', bottom: true },
  { group: 'Vận hành', id: 'cameras', label: 'Kho camera', mobileLabel: 'Camera', hash: 'cameras/list', bottom: true },
  { group: 'Vận hành', id: 'review', label: 'Xem lại', hash: 'review', bottom: true, viewerAllowed: true },
  { group: 'Vận hành', id: 'scan', label: 'Quét mạng', mobileLabel: 'Quét', hash: 'scan', bottom: true },
  { group: 'NVR & Tự động', id: 'nvr', label: 'Đầu ghi NVR', hash: 'nvr' },
  { group: 'NVR & Tự động', id: 'shinobi', label: 'Shinobi NVR', hash: 'shinobi' },
  { group: 'NVR & Tự động', id: 'import', label: 'Nhập Shinobi', hash: 'import', drawerOnly: true },
  { group: 'NVR & Tự động', id: 'automation', label: 'Tự động hóa', hash: 'automation/scheduler' },
  { group: 'Cấu hình', id: 'redbida', label: 'RedBida OTA', hash: 'redbida', requiresRedbida: true },
  { group: 'Cấu hình', id: 'system', label: 'Hệ thống', hash: 'system' },
  { group: 'Cấu hình', id: 'help', label: 'Trợ giúp', hash: 'help' },
];

export function applyTheme(theme) {
  const resolved = theme === 'light' ? 'light' : 'dark';
  document.documentElement.setAttribute('data-theme', resolved);
  try { localStorage.setItem('kspcam-theme', resolved); } catch (_) {}
  store.set('session.theme', resolved);
}

export function applyRoleChrome() {
  const role = store.get('session.role');
  const isViewer = role === 'viewer';
  document.body.classList.toggle('role-viewer', isViewer);
  const badge = document.getElementById('role-badge');
  if (badge) {
    badge.textContent = role ? (isViewer ? 'Viewer' : 'Admin') : '...';
    badge.className = 'badge ' + (isViewer ? 'badge-info' : 'badge-ok');
  }
  // Ensure relative Fleet-Proxy-safe logout URL
  document.querySelectorAll('a.logout-link').forEach(a => {
    a.setAttribute('href', resolveUrl('logout'));
  });
}

export function syncActiveNav(routeTop) {
  document.querySelectorAll('[data-nav-id]').forEach(node => {
    node.classList.toggle('active', node.dataset.navId === routeTop);
  });
}

export function initAppShell() {
  applyTheme(store.get('session.theme'));

  const jobPill = document.getElementById('topbar-job-pill');
  if (jobPill) {
    jobPill.addEventListener('click', openJobRunnerModal);
    store.subscribe(s => s.jobs.active, () => renderJobPill(jobPill));
  }

  store.subscribe(s => s.route.top, top => syncActiveNav(top));
  store.subscribe(s => s.session.role, () => applyRoleChrome());

  // Safe rendering of grouped desktop/drawer navigation when host element opts in
  const host = document.getElementById('drawer-extra-links');
  if (host) {
    const role = store.get('session.role');
    const redbidaOn = store.get('session.redbidaEnabled');
    const items = SHELL_DOMAINS.filter(d => {
      if (role === 'viewer') return d.viewerAllowed;
      if (d.requiresRedbida && !redbidaOn) return false;
      return true;
    });
    host.innerHTML = items.map(d =>
      `<a href="#${escapeHtml(d.hash)}" class="drawer-link" data-nav-id="${escapeHtml(d.id)}">${escapeHtml(d.label)}</a>`
    ).join('');
  }
}
