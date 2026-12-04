/**
 * RedBida View Entry Point, OTA-MQTT API Lifecycle & Legacy Global Bridge.
 * All API calls use relative paths via core/api.js so Fleet Proxy <base href> works seamlessly.
 */
import { api } from '../../core/api.js';
import { resolveUrl } from '../../core/url.js';
import { store } from '../../core/store.js';
import {
  redbidaState,
  REDBIDA_GRADIENT_PALETTE,
  redbidaTableState,
  redbidaHooks,
  isViewerMode,
  removeVietnameseTones,
  generateSmartHashtags,
  redbidaMeta,
  redbidaSetMessage,
  redbidaSetBusy,
  redbidaUpdateFloatingBar,
  redbidaUpdateMetrics,
  redbidaDiscardAllDrafts,
  redbidaInitPillarButtons,
  redbidaInitToggles,
  redbidaInitMobileSubtabs,
} from './hub.js';
import {
  redbidaAuditGoldenStandard,
  redbidaAutoFixKey,
  redbidaAutoFixAll,
} from './inspector.js';
import {
  redbidaInit20TabEditor,
  redbidaSelect20Tab,
  redbidaSync20TabEditorFromDraft,
} from './matrix20.js';
import {
  redbidaUpdateLiveCanvas,
  redbidaRenderPresetDiff,
  redbidaGeneratePreset,
  redbidaResetPresetForm,
  redbidaInitSwatches,
  redbidaInitPresetInputs,
  redbidaTriggerGo2RTCStream,
} from './preset.js';
import {
  redbidaRenderGroups,
  redbidaHandleSortClick,
  redbidaResetAllFilters,
  redbidaRender,
} from './catalog.js';

export async function redbidaLoadCatalog() {
  if (isViewerMode()) return;
  const payload = await api.get('api/redbida/catalog');
  redbidaState.metas = Array.isArray(payload?.keys) ? payload.keys : [];
  redbidaState.sourceWarning = payload?.sourceAvailable === false
    ? 'Không đọc được thư mục key; đang dùng catalog dự phòng.'
    : '';
  redbidaRenderGroups();
  redbidaUpdateMetrics();
}

export async function redbidaRefresh(confirmDirty = false) {
  if (isViewerMode() || redbidaState.busy) return;
  if (confirmDirty && redbidaState.drafts.size && !window.confirm('Đọc lại sẽ bỏ các thay đổi chưa submit. Tiếp tục?')) return;
  redbidaSetBusy(true);
  try {
    redbidaSetMessage('Đang đọc key từ ota-mqtt…');
    const payload = await api.post('api/redbida/refresh', { keys: redbidaState.metas.map(m => m.key) });
    redbidaState.values.clear();
    const refreshedMeta = new Map();
    (payload?.values || []).forEach(item => {
      redbidaState.values.set(item.key, item);
      if (item.meta) refreshedMeta.set(item.key, item.meta);
    });
    redbidaState.metas = redbidaState.metas.map(meta => refreshedMeta.get(meta.key) || meta);
    redbidaState.drafts.clear();
    redbidaState.results.clear();
    redbidaState.loaded = true;
    const warning = redbidaState.sourceWarning ? ` ${redbidaState.sourceWarning}` : '';
    redbidaSetMessage(`Đã đọc ${redbidaState.values.size} key lúc ${payload?.refreshedAt || ''}.${warning}`, redbidaState.sourceWarning ? '' : 'ok');
    redbidaRender();
    redbidaUpdateMetrics();
    redbidaSync20TabEditorFromDraft();
  } finally {
    redbidaSetBusy(false);
  }
}

export async function redbidaApply() {
  if (isViewerMode() || redbidaState.busy) return;
  if (!redbidaState.drafts.size) {
    redbidaSetMessage('Chưa có thay đổi để submit.', '');
    return;
  }
  const needsConfirm = Array.from(redbidaState.drafts.keys()).some(key => redbidaMeta(key)?.risk === 'confirm-required');
  if (needsConfirm && !window.confirm('Batch có key ảnh hưởng restart/reboot. Xác nhận submit?')) return;
  const changes = Object.fromEntries(redbidaState.drafts.entries());
  redbidaSetBusy(true);
  try {
    redbidaSetMessage('Đang submit tới ota-mqtt…');
    const payload = await api.post('api/redbida/apply', { changes, confirmed: needsConfirm });
    const results = payload?.results || [];
    results.forEach(item => {
      redbidaState.results.set(item.key, item);
      const previous = redbidaState.values.get(item.key) || {};
      if (item.readBack === true && Object.prototype.hasOwnProperty.call(item, 'newValue')) {
        redbidaState.values.set(item.key, { ...previous, key: item.key, value: item.newValue, exists: true, meta: item.meta || previous.meta });
      }
      if (item.applied) redbidaState.drafts.delete(item.key);
    });
    const failed = results.filter(item => item.error || !item.applied);
    const verified = results.filter(item => item.applied).length;
    redbidaSetMessage(failed.length ? `${verified} key đã xác minh, ${failed.length} key lỗi.` : `Đã ghi và đọc lại xác minh ${verified} key.`, failed.length ? 'err' : 'ok');
    redbidaRender();
    redbidaUpdateMetrics();
  } finally {
    redbidaSetBusy(false);
  }
}

export async function redbidaTimeStatus() {
  if (isViewerMode()) return;
  const payload = await api.get('api/redbida/time-status');
  const timeEl = document.getElementById('redbida-time-status');
  const ntpEl = document.getElementById('redbida-ntp-status');
  const nodeEl = document.getElementById('redbida-node-status');
  if (timeEl) timeEl.textContent = payload?.hostTime || '–';
  if (ntpEl) ntpEl.textContent = payload?.ntpSynchronized ? 'NTP tốt' : 'Chưa tin cậy';
  if (nodeEl) nodeEl.textContent = payload?.nodeRedReadOnly ? '2023 chỉ khảo sát' : '–';
}

export async function redbidaUploadLogo(key, fileOrDataUrl) {
  if (isViewerMode()) return null;
  if (!fileOrDataUrl) throw new Error('Chưa chọn tệp logo để tải lên.');
  redbidaSetBusy(true);
  try {
    redbidaSetMessage(`Đang tải logo (${key}) lên Box…`);
    const url = resolveUrl('api/redbida/upload-logo');
    const isBlob = typeof Blob !== 'undefined' && fileOrDataUrl instanceof Blob;
    const init = isBlob
      ? (() => {
        const fd = new FormData();
        fd.append('key', key);
        fd.append('file', fileOrDataUrl, fileOrDataUrl.name || 'logo.png');
        return { method: 'POST', headers: { Accept: 'application/json' }, body: fd };
      })()
      : {
        method: 'POST',
        headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
        body: JSON.stringify({ key, image: String(fileOrDataUrl) }),
      };
    const res = await fetch(url, init);
    if (res.status === 401) {
      location.href = resolveUrl('login');
      throw new Error('unauthorized');
    }
    const text = await res.text();
    let payload = null;
    try { payload = text ? JSON.parse(text) : null; } catch (_) {}
    if (!res.ok) throw new Error(payload?.error || text || `HTTP ${res.status}`);
    const logoUrl = payload?.url || 'logo.png';
    const previous = redbidaState.values.get(key) || {};
    redbidaState.values.set(key, { ...previous, key, value: logoUrl, exists: true });
    redbidaState.drafts.delete(key);
    redbidaState.results.set(key, { key, applied: true, verified: true, newValue: logoUrl });
    redbidaRender();
    redbidaUpdateLiveCanvas(null, null, logoUrl);
    redbidaSetMessage(`Đã tải logo ${key} lên Box (${logoUrl}).`, 'ok');
    return payload;
  } finally {
    redbidaSetBusy(false);
  }
}

// Register cross-module hooks immediately
redbidaHooks.render = redbidaRender;
redbidaHooks.audit = redbidaAuditGoldenStandard;
redbidaHooks.updateLiveCanvas = redbidaUpdateLiveCanvas;
redbidaHooks.sync20Tab = redbidaSync20TabEditorFromDraft;
redbidaHooks.renderPresetDiff = redbidaRenderPresetDiff;
redbidaHooks.apply = redbidaApply;
redbidaHooks.select20Tab = redbidaSelect20Tab;
redbidaHooks.uploadLogo = redbidaUploadLogo;

let domWired = false;
let loadInFlight = null;

export function initRedbidaDom() {
  if (domWired || isViewerMode()) return;
  if (!document.getElementById('view-redbida')) return;
  domWired = true;

  document.getElementById('redbida-refresh')?.addEventListener('click', () => redbidaRefresh(true).catch(err => redbidaSetMessage(err.message, 'err')));
  document.getElementById('redbida-apply')?.addEventListener('click', () => redbidaApply().catch(err => redbidaSetMessage(err.message, 'err')));
  document.getElementById('redbida-time-refresh')?.addEventListener('click', () => redbidaTimeStatus().catch(err => redbidaSetMessage(err.message, 'err')));
  document.getElementById('redbida-preset-gen-btn')?.addEventListener('click', redbidaGeneratePreset);
  document.getElementById('redbida-preset-reset-btn')?.addEventListener('click', redbidaResetPresetForm);
  document.getElementById('redbida-search')?.addEventListener('input', redbidaRender);
  document.getElementById('redbida-group')?.addEventListener('change', () => {
    redbidaRender();
    const groupVal = document.getElementById('redbida-group')?.value || '';
    document.querySelectorAll('#redbida-group-pills button').forEach(p => {
      p.classList.toggle('active', p.dataset.pillGroup === groupVal);
    });
  });
  document.getElementById('redbida-dirty-only')?.addEventListener('change', redbidaRender);
  document.getElementById('redbida-autofix-all-btn')?.addEventListener('click', redbidaAutoFixAll);
  document.getElementById('redbida-audit-btn')?.addEventListener('click', redbidaAuditGoldenStandard);
  document.getElementById('redbida-floating-apply')?.addEventListener('click', () => redbidaApply().catch(err => redbidaSetMessage(err.message, 'err')));
  document.getElementById('redbida-floating-discard')?.addEventListener('click', redbidaDiscardAllDrafts);
  document.getElementById('redbida-reset-filters-btn')?.addEventListener('click', redbidaResetAllFilters);

  document.querySelectorAll('.redbida-th-sort-row th.sortable').forEach(th => {
    th.addEventListener('click', () => {
      const col = th.dataset.sortCol;
      if (col) redbidaHandleSortClick(col);
    });
  });

  ['group', 'key', 'risk', 'current', 'draft', 'status'].forEach(col => {
    const el = document.getElementById(`redbida-col-filter-${col}`);
    if (!el) return;
    const onColFilter = () => {
      redbidaTableState.colFilters[col] = el.value;
      redbidaRender();
    };
    el.addEventListener('input', onColFilter);
    el.addEventListener('change', onColFilter);
  });

  redbidaInitSwatches();
  redbidaInitPresetInputs();
  redbidaInitPillarButtons();
  redbidaInitToggles();
  redbidaInitMobileSubtabs();
  redbidaInit20TabEditor();
  redbidaAuditGoldenStandard();
  redbidaUpdateLiveCanvas();
}

export async function redbidaOnShow() {
  if (isViewerMode()) return;
  initRedbidaDom();
  if (redbidaState.loaded) return;
  if (loadInFlight) return loadInFlight;
  loadInFlight = (async () => {
    try {
      await redbidaLoadCatalog();
      await redbidaRefresh();
      await redbidaTimeStatus();
    } catch (err) {
      redbidaSetMessage('Lỗi RedBida: ' + err.message, 'err');
    } finally {
      loadInFlight = null;
    }
  })();
  return loadInFlight;
}

export function initRedbidaView() {
  if (isViewerMode()) return;
  initRedbidaDom();
  const isRedbidaActive = document.getElementById('view-redbida')?.classList.contains('active') ||
    (location.hash || '').slice(1).split('/')[0] === 'redbida';
  const enabled = store.get('session.redbidaEnabled') || window.__kspBootState?.redbidaEnabled === true;
  if (isRedbidaActive && enabled) {
    redbidaOnShow();
  }
}

export function exposeLegacyRedbidaGlobals() {
  Object.assign(window, {
    redbidaOnShow,
    redbidaGeneratePreset,
    redbidaResetPresetForm,
    redbidaTriggerGo2RTCStream,
    redbidaRenderPresetDiff,
    redbidaInitSwatches,
    redbidaInitPillarButtons,
    redbidaInitToggles,
    redbidaLoadCatalog,
    redbidaRefresh,
    redbidaApply,
    redbidaTimeStatus,
    redbidaUploadLogo,
    removeVietnameseTones,
    generateSmartHashtags,
    redbidaAuditGoldenStandard,
    redbidaAutoFixKey,
    redbidaAutoFixAll,
    redbidaUpdateFloatingBar,
    redbidaDiscardAllDrafts,
    redbidaTableState,
    redbidaHandleSortClick,
    redbidaResetAllFilters,
    redbidaState,
    REDBIDA_GRADIENT_PALETTE,
  });
}

// Re-export legacy globals immediately upon module load so tests & app.js find them synchronously
exposeLegacyRedbidaGlobals();

export * from './hub.js';
export * from './inspector.js';
export * from './matrix20.js';
export * from './preset.js';
export * from './catalog.js';
