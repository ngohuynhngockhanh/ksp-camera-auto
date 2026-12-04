/**
 * Unified KPI Grid replacing 5 duplicated stat-card systems.
 */
import { escapeHtml } from '../core/dom.js';

/**
 * Render KPI cards into `container`.
 * @param {HTMLElement} container
 * @param {Array<{ id?: string, label: string, value: string|number, sub?: string, tone?: 'ok'|'warn'|'err'|'info' }>} items
 */
export function renderKpiGrid(container, items) {
  if (!container) return;
  container.classList.add('kpi-grid');
  container.innerHTML = items.map(item => {
    const idAttr = item.id ? ` id="${escapeHtml(item.id)}"` : '';
    const toneCls = item.tone ? ` kpi-tone-${escapeHtml(item.tone)}` : '';
    const subHtml = item.sub ? `<div class="kpi-sub">${escapeHtml(item.sub)}</div>` : '';
    return `<div class="kpi-card${toneCls}">
      <div class="kpi-label">${escapeHtml(item.label)}</div>
      <div class="kpi-value"${idAttr}>${escapeHtml(item.value)}</div>
      ${subHtml}
    </div>`;
  }).join('');
}
