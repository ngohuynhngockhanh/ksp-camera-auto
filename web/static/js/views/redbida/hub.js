/**
 * RedBida Shared State, Constants, Pure Helpers, Knowledge Hub & Mobile Sub-Tabs.
 * Node-RED 2023 is survey-only; all mutations flow through OTA-MQTT APIs.
 */
import { store } from '../../core/store.js';

export const redbidaState = {
  metas: [],
  values: new Map(),
  drafts: new Map(),
  results: new Map(),
  loaded: false,
  sourceWarning: '',
  busy: false,
};

export const REDBIDA_GRADIENT_PALETTE = [
  {
    id: 'royal-deep-blue',
    name: 'Royal Deep Blue Glow',
    desc: 'Xanh Hoàng Gia Sâu Thẳm',
    css: 'linear-gradient(135deg, #0b192c 0%, #1e3e62 50%, #000000 100%)',
    swatch: 'linear-gradient(135deg, #0b192c 0%, #1e3e62 50%, #000000 100%)',
  },
  {
    id: 'midnight-emerald',
    name: 'Midnight Emerald Cyber',
    desc: 'Ngọc Lục Bảo Cyber',
    css: 'linear-gradient(135deg, #051f20 0%, #0b2b26 40%, #163832 70%, #001414 100%)',
    swatch: 'linear-gradient(135deg, #051f20 0%, #0b2b26 40%, #163832 70%, #001414 100%)',
  },
  {
    id: 'cyberpunk-neon',
    name: 'Cyberpunk Neon',
    desc: 'Tím Dạ Quang Cyberpunk',
    css: 'linear-gradient(135deg, #1f1035 0%, #341247 45%, #0d0221 100%)',
    swatch: 'linear-gradient(135deg, #1f1035 0%, #341247 45%, #0d0221 100%)',
  },
  {
    id: 'golden-velvet',
    name: 'Golden Velvet',
    desc: 'Nhung Vàng Sang Trọng',
    css: 'linear-gradient(135deg, #2b1e05 0%, #4a3508 50%, #171003 100%)',
    swatch: 'linear-gradient(135deg, #2b1e05 0%, #4a3508 50%, #171003 100%)',
  },
  {
    id: 'obsidian-carbon',
    name: 'Obsidian Carbon',
    desc: 'Than Chì Carbon Lịch Lãm',
    css: 'linear-gradient(135deg, #121212 0%, #242424 50%, #0a0a0a 100%)',
    swatch: 'linear-gradient(135deg, #121212 0%, #242424 50%, #0a0a0a 100%)',
  },
  {
    id: 'crimson-elegance',
    name: 'Crimson Elegance',
    desc: 'Đỏ Rượu Vang Quý Phái',
    css: 'linear-gradient(135deg, #2c0b0e 0%, #52151c 50%, #140507 100%)',
    swatch: 'linear-gradient(135deg, #2c0b0e 0%, #52151c 50%, #140507 100%)',
  },
  {
    id: 'sapphire-blue',
    name: 'Sapphire Blue',
    desc: 'Lam Ngọc Tinh Tế',
    css: 'linear-gradient(135deg, #0a1128 0%, #1c2541 50%, #000814 100%)',
    swatch: 'linear-gradient(135deg, #0a1128 0%, #1c2541 50%, #000814 100%)',
  },
  {
    id: 'ruby-luxury',
    name: 'Ruby Luxury',
    desc: 'Hồng Ngọc Ruby Đẳng Cấp',
    css: 'linear-gradient(135deg, #3d0c11 0%, #68131d 50%, #200407 100%)',
    swatch: 'linear-gradient(135deg, #3d0c11 0%, #68131d 50%, #200407 100%)',
  },
];

export const redbida20TabsState = {
  selectedTab: 'C01',
  tabs: [],
  viewMode: 'visual',
};

export const redbidaTableState = {
  sortCol: 'group',
  sortDir: 'asc',
  colFilters: {
    group: '',
    key: '',
    risk: '',
    current: '',
    draft: '',
    status: '',
  },
};

/**
 * Late-bound cross-module hooks registered by redbida/index.js so sub-modules
 * stay decoupled with zero circular initialization hazards.
 */
export const redbidaHooks = {
  render: null,
  audit: null,
  updateLiveCanvas: null,
  sync20Tab: null,
  renderPresetDiff: null,
  apply: null,
  select20Tab: null,
  uploadLogo: null,
};

export function isViewerMode() {
  return store.get('session.role') === 'viewer' || document.body.classList.contains('role-viewer');
}

export function removeVietnameseTones(str) {
  if (!str || typeof str !== 'string') return '';
  return str
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .replace(/[đĐ]/g, m => (m === 'đ' ? 'd' : 'D'));
}

export function sanitizeCleanTitle(title) {
  return removeVietnameseTones(title).replace(/[^a-zA-Z0-9]/g, '');
}

export function generateSmartHashtags(title) {
  const clean = sanitizeCleanTitle(title);
  const prefix = 'Tìm hiểu thêm tại BilliardLive.IO.VN\n';
  if (!clean) return `${prefix}#BILLIARDSlive #INUTlive #highlightsports`;
  return `${prefix}#${clean} #BILLIARDSlive #INUTlive #highlightsports`;
}

export function redbidaMeta(key) {
  return redbidaState.metas.find(m => m.key === key) || null;
}

export function redbidaSetMessage(text, kind) {
  const el = document.getElementById('redbida-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = text ? `msg ${kind || ''}` : 'msg';
}

export function redbidaValueText(value) {
  if (value === undefined) return '—';
  if (typeof value === 'string') {
    const match = value.match(/^data:(image\/(?:png|jpeg|webp));base64,(.*)$/s);
    if (match) {
      const bytes = Math.max(0, Math.floor(match[2].length * 3 / 4));
      return `[${match[1]} data URL · ${(bytes / 1024).toFixed(1)} KiB]`;
    }
    return value;
  }
  try { return JSON.stringify(value); } catch (e) { return String(value); }
}

export function redbidaSetBusy(busy) {
  redbidaState.busy = busy;
  ['redbida-refresh', 'redbida-apply', 'redbida-preset-gen-btn', 'redbida-autofix-all-btn', 'redbida-audit-btn'].forEach(id => {
    const button = document.getElementById(id);
    if (button) button.disabled = busy;
  });
}

export function redbidaValuesEqual(left, right) {
  try { return JSON.stringify(left) === JSON.stringify(right); } catch (e) { return left === right; }
}

export function getEffectiveValue(key) {
  if (redbidaState.drafts.has(key)) {
    return redbidaState.drafts.get(key);
  }
  const item = redbidaState.values.get(key);
  return item ? item.value : undefined;
}

export function redbidaUpdateFloatingBar() {
  const bar = document.getElementById('redbida-floating-bar');
  const countEl = document.getElementById('redbida-floating-count');
  const btnCountEl = document.getElementById('redbida-floating-btn-count');
  if (!bar) return;
  const count = redbidaState.drafts.size;
  if (count > 0) {
    if (countEl) countEl.textContent = String(count);
    if (btnCountEl) btnCountEl.textContent = String(count);
    bar.style.display = 'block';
  } else {
    bar.style.display = 'none';
  }
}

export function redbidaUpdateMetrics() {
  const draftCountEl = document.getElementById('redbida-draft-count');
  if (draftCountEl) draftCountEl.textContent = String(redbidaState.drafts.size);
  const keyCountEl = document.getElementById('redbida-key-count');
  if (keyCountEl) keyCountEl.textContent = String(redbidaState.metas.length || 0);
  const brokerStatusEl = document.getElementById('redbida-broker-status');
  if (brokerStatusEl) brokerStatusEl.textContent = '127.0.0.1:12369';
  redbidaHooks.audit?.();
  redbidaUpdateFloatingBar();
}

export function redbidaDiscardAllDrafts() {
  if (!redbidaState.drafts.size) return;
  if (!window.confirm(`Bạn có chắc muốn hủy toàn bộ ${redbidaState.drafts.size} thay đổi chưa lưu?`)) return;
  redbidaState.drafts.clear();
  redbidaState.results.clear();
  redbidaHooks.render?.();
  redbidaUpdateMetrics();
  redbidaSetMessage('Đã hủy toàn bộ thay đổi chưa lưu.', '');
}

export function redbidaMatchGroup(target) {
  if (!target) return '';
  const select = document.getElementById('redbida-group');
  if (!select) return '';
  const options = Array.from(select.options).map(o => o.value);
  if (options.includes(target)) return target;

  const norm = s => s.toLowerCase().replace(/&/g, '/').replace(/\s+/g, '');
  const targetNorm = norm(target);
  for (const opt of options) {
    if (opt && norm(opt) === targetNorm) return opt;
  }
  if (targetNorm.includes('stream') || targetNorm.includes('video')) {
    const found = options.find(o => norm(o).includes('stream') || norm(o).includes('video') || norm(o) === 'livestream');
    if (found) return found;
  }
  if (targetNorm.includes('sched') || targetNorm.includes('maint')) {
    const found = options.find(o => norm(o).includes('sched') || norm(o).includes('maint'));
    if (found) return found;
  }
  if (targetNorm.includes('brand') || targetNorm.includes('logo')) {
    const found = options.find(o => norm(o).includes('brand') || norm(o).includes('logo'));
    if (found) return found;
  }
  if (targetNorm.includes('sec') || targetNorm.includes('cred') || targetNorm.includes('shinobi')) {
    const found = options.find(o => norm(o).includes('sec') || norm(o).includes('cred'));
    if (found) return found;
  }
  return '';
}

export function redbidaInitPillarButtons() {
  document.querySelectorAll('.redbida-pillar-btn').forEach(btn => {
    btn.addEventListener('click', () => {
      const targetGroup = btn.dataset.filterGroup || btn.dataset.pillar;
      const matched = redbidaMatchGroup(targetGroup);
      const select = document.getElementById('redbida-group');
      if (select && matched) {
        select.value = matched;
        redbidaHooks.render?.();
        document.querySelectorAll('#redbida-group-pills button').forEach(p => {
          p.classList.toggle('active', p.dataset.pillGroup === matched);
        });
        document.getElementById('redbida-table')?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
      }
    });
  });

  document.querySelectorAll('#redbida-group-pills button').forEach(pill => {
    pill.addEventListener('click', () => {
      document.querySelectorAll('#redbida-group-pills button').forEach(p => p.classList.remove('active'));
      pill.classList.add('active');
      const groupVal = pill.dataset.pillGroup || '';
      const select = document.getElementById('redbida-group');
      if (select) select.value = groupVal;
      redbidaHooks.render?.();
    });
  });
}

function togglePanelDisplay(id, visibleDisplay = 'block') {
  const el = document.getElementById(id);
  if (!el) return;
  const isHidden = el.style.display === 'none' || getComputedStyle(el).display === 'none';
  el.style.display = isHidden ? visibleDisplay : 'none';
}

export function redbidaInitToggles() {
  document.getElementById('redbida-toggle-preset')?.addEventListener('click', () => togglePanelDisplay('redbida-preset-panel'));
  document.getElementById('redbida-toggle-hub')?.addEventListener('click', () => togglePanelDisplay('redbida-knowledge-hub'));
  document.getElementById('redbida-toggle-inspector')?.addEventListener('click', () => togglePanelDisplay('redbida-inspector-panel'));
  document.getElementById('redbida-toggle-20tabs')?.addEventListener('click', () => togglePanelDisplay('redbida-20tab-panel'));
  document.getElementById('redbida-toggle-checklist')?.addEventListener('click', () => togglePanelDisplay('redbida-checklist-items', 'grid'));
}

const SUBTAB_TARGETS = {
  catalog: 'redbida-catalog-section',
  inspector: 'redbida-inspector-panel',
  preset: 'redbida-preset-panel',
  matrix20: 'redbida-20tab-panel',
  hub: 'redbida-knowledge-hub',
};

export function redbidaInitMobileSubtabs() {
  const bar = document.getElementById('redbida-mobile-subtabs');
  if (!bar) return;
  bar.addEventListener('click', (ev) => {
    const btn = ev.target.closest('[data-redbida-subtab]');
    if (!btn) return;
    const key = btn.dataset.redbidaSubtab;
    const targetId = SUBTAB_TARGETS[key];
    bar.querySelectorAll('[data-redbida-subtab]').forEach(el => {
      const active = el === btn;
      el.classList.toggle('active', active);
      el.setAttribute('aria-selected', active ? 'true' : 'false');
    });
    const target = targetId ? document.getElementById(targetId) : null;
    if (target) {
      if (target.style.display === 'none') target.style.display = 'block';
      target.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
  });
}
