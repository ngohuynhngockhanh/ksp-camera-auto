/**
 * RedBida Visual 20-Tab INI Matrix Editor ([C01]..[C20]).
 * Handles INI parsing, serialization, per-table editing, 1-click title sync,
 * stream URL quick copy, and bidirectional Visual <-> Raw INI switching.
 */
import { escapeHtml } from '../../core/dom.js';
import {
  redbidaState,
  redbida20TabsState,
  redbidaHooks,
  getEffectiveValue,
  redbidaSetMessage,
  redbidaUpdateMetrics,
} from './hub.js';

export function parse20TabsIni(iniString, defaultTitle) {
  const title = defaultTitle || 'CX King Luxury';
  const tabMap = new Map();
  const lines = (iniString || '').split('\n');
  let currentSection = null;

  lines.forEach(line => {
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith(';') || trimmed.startsWith('#')) return;
    const secMatch = trimmed.match(/^\[([a-zA-Z0-9_]+)\]$/);
    if (secMatch) {
      currentSection = secMatch[1].toUpperCase();
      if (!tabMap.has(currentSection)) {
        tabMap.set(currentSection, {
          id: currentSection,
          stream_label: 'Video Trực tiếp',
          vid_list_label: 'Danh sách highlight',
          vid_play_label: title,
          list_refresh_label: 'Cập nhật highlight',
        });
      }
      return;
    }
    if (currentSection && trimmed.includes('=')) {
      const eqIdx = trimmed.indexOf('=');
      const k = trimmed.slice(0, eqIdx).trim();
      const v = trimmed.slice(eqIdx + 1).trim();
      const tabObj = tabMap.get(currentSection);
      if (tabObj && Object.prototype.hasOwnProperty.call(tabObj, k)) {
        tabObj[k] = v;
      }
    }
  });

  const tabs = [];
  for (let i = 1; i <= 20; i++) {
    const id = `C${String(i).padStart(2, '0')}`;
    if (tabMap.has(id)) {
      tabs.push(tabMap.get(id));
    } else {
      tabs.push({
        id,
        stream_label: 'Video Trực tiếp',
        vid_list_label: 'Danh sách highlight',
        vid_play_label: title,
        list_refresh_label: 'Cập nhật highlight',
      });
    }
  }
  return tabs;
}

export function serialize20TabsIni(tabs) {
  return tabs.map(t =>
    `[${t.id}]\n` +
    `stream_label=${t.stream_label || 'Video Trực tiếp'}\n` +
    `vid_list_label=${t.vid_list_label || 'Danh sách highlight'}\n` +
    `vid_play_label=${t.vid_play_label || 'CX King Luxury'}\n` +
    `list_refresh_label=${t.list_refresh_label || 'Cập nhật highlight'}`
  ).join('\n\n');
}

export function redbidaPopulate20TabForm(tabId) {
  const tab = redbida20TabsState.tabs.find(t => t.id === tabId);
  if (!tab) return;

  const num = tab.id.replace(/^C/i, '');
  const titleHeader = document.getElementById('redbida-current-tab-title');
  if (titleHeader) titleHeader.textContent = `Cấu hình Bàn ${num} ([${tab.id}])`;

  const playLabelInput = document.getElementById('redbida-tab-play-label');
  const streamLabelInput = document.getElementById('redbida-tab-stream-label');
  const listLabelInput = document.getElementById('redbida-tab-list-label');
  const refreshLabelInput = document.getElementById('redbida-tab-refresh-label');

  if (playLabelInput) playLabelInput.value = tab.vid_play_label || '';
  if (streamLabelInput) streamLabelInput.value = tab.stream_label || 'Video Trực tiếp';
  if (listLabelInput) listLabelInput.value = tab.vid_list_label || 'Danh sách highlight';
  if (refreshLabelInput) refreshLabelInput.value = tab.list_refresh_label || 'Cập nhật highlight';
}

export function redbidaSelect20Tab(tabId) {
  redbida20TabsState.selectedTab = tabId;
  document.querySelectorAll('#redbida-tab-matrix-grid .redbida-matrix-btn').forEach(b => {
    b.classList.toggle('active', b.dataset.tabId === tabId);
  });
  redbidaPopulate20TabForm(tabId);
}

export function redbidaSync20TabEditorFromDraft() {
  const ini = getEffectiveValue('ui_tabs_links');
  const title = getEffectiveValue('ui_title') || 'CX King Luxury';
  redbida20TabsState.tabs = parse20TabsIni(ini, title);
  redbidaPopulate20TabForm(redbida20TabsState.selectedTab);
  const rawTextarea = document.getElementById('redbida-tab-raw-ini');
  if (rawTextarea) rawTextarea.value = ini || '';
}

export function redbidaInit20TabEditor() {
  const matrixWrap = document.getElementById('redbida-tab-matrix-grid');
  if (!matrixWrap) return;

  const currentIni = getEffectiveValue('ui_tabs_links');
  const title = getEffectiveValue('ui_title') || 'CX King Luxury';
  redbida20TabsState.tabs = parse20TabsIni(currentIni, title);

  matrixWrap.innerHTML = redbida20TabsState.tabs.map(t => {
    const isActive = t.id === redbida20TabsState.selectedTab;
    const num = t.id.replace(/^C/i, '');
    return `<button type="button" class="redbida-matrix-btn ${isActive ? 'active' : ''}" data-tab-id="${escapeHtml(t.id)}">
      <span class="redbida-matrix-num">Bàn ${escapeHtml(num)}</span>
      <span class="redbida-matrix-code">${escapeHtml(t.id)}</span>
    </button>`;
  }).join('');

  matrixWrap.querySelectorAll('.redbida-matrix-btn').forEach(btn => {
    btn.addEventListener('click', () => redbidaSelect20Tab(btn.dataset.tabId));
  });

  redbidaPopulate20TabForm(redbida20TabsState.selectedTab);

  const playLabelInput = document.getElementById('redbida-tab-play-label');
  const streamLabelInput = document.getElementById('redbida-tab-stream-label');
  const listLabelInput = document.getElementById('redbida-tab-list-label');
  const refreshLabelInput = document.getElementById('redbida-tab-refresh-label');

  const onTabFieldChange = () => {
    const curTab = redbida20TabsState.tabs.find(t => t.id === redbida20TabsState.selectedTab);
    if (!curTab) return;
    if (playLabelInput) curTab.vid_play_label = playLabelInput.value;
    if (streamLabelInput) curTab.stream_label = streamLabelInput.value;
    if (listLabelInput) curTab.vid_list_label = listLabelInput.value;
    if (refreshLabelInput) curTab.list_refresh_label = refreshLabelInput.value;

    const newIni = serialize20TabsIni(redbida20TabsState.tabs);
    redbidaState.drafts.set('ui_tabs_links', newIni);
    redbidaState.results.delete('ui_tabs_links');

    const rawTextarea = document.getElementById('redbida-tab-raw-ini');
    if (rawTextarea) rawTextarea.value = newIni;
    const rowTextarea = document.querySelector('[data-red-key="ui_tabs_links"]');
    if (rowTextarea) rowTextarea.value = newIni;

    redbidaHooks.render?.();
    redbidaUpdateMetrics();
  };

  playLabelInput?.addEventListener('input', onTabFieldChange);
  streamLabelInput?.addEventListener('input', onTabFieldChange);
  listLabelInput?.addEventListener('input', onTabFieldChange);
  refreshLabelInput?.addEventListener('input', onTabFieldChange);

  document.getElementById('redbida-tab-sync-title-btn')?.addEventListener('click', () => {
    const effTitle = getEffectiveValue('ui_title') || document.getElementById('redbida-preset-title')?.value?.trim() || 'CX King Luxury';
    redbida20TabsState.tabs.forEach(t => { t.vid_play_label = effTitle; });
    const newIni = serialize20TabsIni(redbida20TabsState.tabs);
    redbidaState.drafts.set('ui_tabs_links', newIni);
    redbidaState.results.delete('ui_tabs_links');

    if (playLabelInput) playLabelInput.value = effTitle;
    const rawTextarea = document.getElementById('redbida-tab-raw-ini');
    if (rawTextarea) rawTextarea.value = newIni;
    const rowTextarea = document.querySelector('[data-red-key="ui_tabs_links"]');
    if (rowTextarea) rowTextarea.value = newIni;

    redbidaHooks.render?.();
    redbidaUpdateMetrics();
    redbidaSetMessage(`Đã đồng bộ tên quán "${effTitle}" cho toàn bộ 20 bàn bida.`, 'ok');
  });

  document.getElementById('redbida-tab-copy-url-btn')?.addEventListener('click', () => {
    const tabId = redbida20TabsState.selectedTab;
    const num = parseInt(tabId.replace(/^C/i, ''), 10) || 1;
    const url = `rtsp://${location.hostname || '127.0.0.1'}:554/cam/realmonitor?channel=${num}&subtype=0`;
    if (navigator.clipboard) {
      navigator.clipboard.writeText(url).then(() => {
        redbidaSetMessage(`Đã sao chép Stream URL cho Bàn ${num} (${url}) vào clipboard.`, 'ok');
      }).catch(() => {
        redbidaSetMessage(`Stream URL: ${url}`, 'ok');
      });
    } else {
      redbidaSetMessage(`Stream URL: ${url}`, 'ok');
    }
  });

  document.getElementById('redbida-tab-view-toggle')?.addEventListener('click', () => {
    const visualWrap = document.getElementById('redbida-tab-visual-wrap');
    const rawWrap = document.getElementById('redbida-tab-raw-wrap');
    const toggleBtn = document.getElementById('redbida-tab-view-toggle');
    if (!visualWrap || !rawWrap) return;

    if (redbida20TabsState.viewMode === 'visual') {
      redbida20TabsState.viewMode = 'raw';
      visualWrap.style.display = 'none';
      rawWrap.style.display = 'block';
      if (toggleBtn) toggleBtn.textContent = '🎛️ Xem Giao Diện Trực Quan';
      const rawTextarea = document.getElementById('redbida-tab-raw-ini');
      if (rawTextarea) rawTextarea.value = serialize20TabsIni(redbida20TabsState.tabs);
    } else {
      redbida20TabsState.viewMode = 'visual';
      visualWrap.style.display = 'block';
      rawWrap.style.display = 'none';
      if (toggleBtn) toggleBtn.textContent = '🔄 Xem Mã INI Gốc';

      const rawTextarea = document.getElementById('redbida-tab-raw-ini');
      if (rawTextarea) {
        redbida20TabsState.tabs = parse20TabsIni(rawTextarea.value, getEffectiveValue('ui_title'));
        redbidaPopulate20TabForm(redbida20TabsState.selectedTab);
      }
    }
  });

  document.getElementById('redbida-tab-raw-ini')?.addEventListener('input', (e) => {
    const val = e.target.value;
    redbidaState.drafts.set('ui_tabs_links', val);
    redbidaState.results.delete('ui_tabs_links');
    redbida20TabsState.tabs = parse20TabsIni(val, getEffectiveValue('ui_title'));
    const rowTextarea = document.querySelector('[data-red-key="ui_tabs_links"]');
    if (rowTextarea) rowTextarea.value = val;
    redbidaHooks.render?.();
    redbidaUpdateMetrics();
  });
}
