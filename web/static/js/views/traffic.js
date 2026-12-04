/**
 * Phase 4 Network Traffic Inspector View (#automation/traffic & #cameras/traffic).
 * Interface picker, snapshot fetch, and managed api.openEventSource stream with guaranteed teardown.
 */
import { api } from '../core/api.js';
import { escapeHtml } from '../core/dom.js';
import { store } from '../core/store.js';

const bridge = () => window.__kspOpsBridge || window.__kspCamerasBridge || {};

let streamHandle = null;
let isLive = false;
let latestSnapshot = null;
let bound = false;

function formatBps(bps) {
  if (!bps || bps <= 0) return '0.0 Kbps';
  if (bps >= 1000000) return (bps / 1000000).toFixed(2) + ' Mbps';
  return (bps / 1000).toFixed(1) + ' Kbps';
}

function formatBytes(n) {
  const num = Number(n || 0);
  if (num >= 1073741824) return (num / 1073741824).toFixed(2) + ' GB';
  if (num >= 1048576) return (num / 1048576).toFixed(1) + ' MB';
  if (num >= 1024) return (num / 1024).toFixed(1) + ' KB';
  return `${Math.round(num)} B`;
}

export async function loadTrafficInterfaces() {
  const select = document.getElementById('traffic-iface-select');
  if (!select) return;
  try {
    const data = await api.get('api/network/traffic/interfaces');
    const ifaces = data?.interfaces || [];
    const def = data?.default || (ifaces.length > 0 ? ifaces[0] : 'eth0');
    const currentVal = select.value;

    select.innerHTML = ifaces.map(ifi => {
      const isDef = ifi === def ? ' (Mặc định)' : '';
      return `<option value="${escapeHtml(ifi)}">${escapeHtml(ifi)}${isDef}</option>`;
    }).join('');

    if (currentVal && ifaces.includes(currentVal)) select.value = currentVal;
    else if (def) select.value = def;

    store.set('traffic.interfaces', ifaces);
    store.set('traffic.iface', select.value || def);
  } catch (err) {
    console.error('Failed to load interfaces:', err);
  }
}

export function renderTrafficSnapshot(snap) {
  if (!snap) return;
  const rxEl = document.getElementById('traffic-stat-rx');
  const txEl = document.getElementById('traffic-stat-tx');
  const peakEl = document.getElementById('traffic-stat-peak');
  const flowsEl = document.getElementById('traffic-stat-flows');
  const tbody = document.getElementById('traffic-tbody');
  const searchInput = document.getElementById('traffic-search-input');
  const onlyCamsCheck = document.getElementById('traffic-only-cams');

  const stats = snap.stats || {};
  if (rxEl) rxEl.textContent = formatBps(stats.rxRate2sBps ?? stats.rxBps);
  if (txEl) txEl.textContent = formatBps(stats.txRate2sBps ?? stats.txBps);
  if (peakEl) peakEl.textContent = formatBps(stats.peakRateBps ?? stats.peakBps);

  const searchFilter = (searchInput?.value || '').trim().toLowerCase();
  const onlyCams = onlyCamsCheck?.checked === true;

  let flows = Array.isArray(snap.flows) ? snap.flows : [];
  if (onlyCams) flows = flows.filter(f => f.isCamera);
  if (searchFilter) {
    flows = flows.filter(f => {
      const target = `${f.srcHost}:${f.srcPort} ${f.dstHost}:${f.dstPort} ${f.service || ''} ${f.cameraName || ''}`.toLowerCase();
      return target.includes(searchFilter);
    });
  }

  if (flowsEl) {
    const total = stats.activeFlows ?? stats.flowCount ?? flows.length;
    flowsEl.textContent = `${flows.length} / ${total} luồng`;
  }
  if (!tbody) return;

  if (flows.length === 0) {
    tbody.innerHTML = isLive
      ? '<tr><td colspan="7" class="empty-hint">Chưa có luồng dữ liệu nào khớp với bộ lọc trên card mạng này.</td></tr>'
      : '<tr><td colspan="7" class="empty-hint">Bấm "Bật Giám Sát" để bắt đầu theo dõi lưu lượng mạng thời gian thực.</td></tr>';
    return;
  }

  let maxRate = 1000;
  for (const f of flows) {
    if ((f.rate2sBps || 0) > maxRate) maxRate = f.rate2sBps;
  }

  tbody.innerHTML = flows.map(f => {
    const pct = Math.min(100, Math.max(2, ((f.rate2sBps || 0) / maxRate) * 100));
    const camBadge = f.isCamera ? `<span class="iftop-tag-camera">📷 ${escapeHtml(f.cameraName || 'Camera')}</span>` : '';
    const svc = String(f.service || '');
    return `<tr>
      <td data-label="Luồng Kết Nối">
        <div style="display:flex; flex-direction:column; gap:2px;">
          <div>${camBadge}<strong>${escapeHtml(f.srcHost)}:${escapeHtml(String(f.srcPort))}</strong></div>
          <div style="font-size:0.8rem; color:var(--muted, #94a3b8);">⇄ ${escapeHtml(f.dstHost)}:${escapeHtml(String(f.dstPort))}</div>
        </div>
      </td>
      <td data-label="Dịch vụ"><span class="badge ${svc.includes('RTSP') ? 'success' : ''}">${escapeHtml(svc)}</span></td>
      <td data-label="2s Rate" class="rate-cell" style="text-align:right; color:var(--text);">${formatBps(f.rate2sBps)}</td>
      <td data-label="10s Rate" class="rate-cell" style="text-align:right; color:var(--muted);">${formatBps(f.rate10sBps)}</td>
      <td data-label="40s Rate" class="rate-cell" style="text-align:right; color:var(--muted);">${formatBps(f.rate40sBps)}</td>
      <td data-label="Tổng Byte" class="rate-cell" style="text-align:right;">${formatBytes(f.totalBytes)}</td>
      <td data-label="Tỷ lệ Băng Thông">
        <div class="iftop-bar-wrap"><div class="iftop-bar-meter"><div class="iftop-bar-fill" style="width:${pct}%;"></div></div></div>
      </td>
    </tr>`;
  }).join('');
}

export async function fetchTrafficSnapshot() {
  const iface = document.getElementById('traffic-iface-select')?.value || '';
  try {
    const snap = await api.get('api/network/traffic/snapshot', { iface });
    latestSnapshot = snap;
    store.set('traffic.snapshot', snap);
    renderTrafficSnapshot(snap);
  } catch (err) {
    console.error('Failed to fetch traffic snapshot:', err);
  }
}

export function stopTrafficStream() {
  if (streamHandle) {
    streamHandle.close();
    streamHandle = null;
  }
  isLive = false;
  store.set('traffic.streaming', false);
  const toggleBtn = document.getElementById('traffic-toggle-btn');
  const badge = document.getElementById('traffic-status-badge');
  if (toggleBtn) {
    toggleBtn.textContent = '🟢 Bật Giám Sát';
    toggleBtn.className = 'btn btn-primary';
  }
  if (badge) {
    badge.textContent = '⚪ Đã dừng';
    badge.className = 'badge';
  }
}

export function startTrafficStream() {
  stopTrafficStream();
  const iface = document.getElementById('traffic-iface-select')?.value || '';
  const toggleBtn = document.getElementById('traffic-toggle-btn');
  const badge = document.getElementById('traffic-status-badge');

  isLive = true;
  store.set('traffic.iface', iface);
  store.set('traffic.streaming', true);

  if (toggleBtn) {
    toggleBtn.textContent = '⏹️ Dừng Giám Sát';
    toggleBtn.className = 'btn btn-danger';
  }
  if (badge) {
    badge.textContent = '🟢 Đang chạy Live';
    badge.className = 'badge success';
  }

  streamHandle = api.openEventSource('api/network/traffic/stream', {
    params: { iface },
    onMessage(ev) {
      try {
        const snap = JSON.parse(ev.data);
        latestSnapshot = snap;
        store.set('traffic.snapshot', snap);
        renderTrafficSnapshot(snap);
      } catch (err) {
        console.error('Error parsing traffic SSE data:', err);
      }
    },
    onReconnect() {
      if (isLive && badge) {
        badge.textContent = '🟢 Đang chạy Live';
        badge.className = 'badge success';
      }
    },
    onError() {
      if (isLive && badge) {
        badge.textContent = '🟡 Đang kết nối lại...';
        badge.className = 'badge warn';
      }
    },
  });
}

export async function renderTrafficPanel() {
  await loadTrafficInterfaces();
  if (!isLive) await fetchTrafficSnapshot();
}

export function initTrafficView() {
  if (bound) return;
  bound = true;

  document.getElementById('traffic-toggle-btn')?.addEventListener('click', () => {
    if (isLive) stopTrafficStream();
    else startTrafficStream();
  });

  document.getElementById('traffic-iface-select')?.addEventListener('change', () => {
    if (isLive) startTrafficStream();
    else fetchTrafficSnapshot();
  });

  document.getElementById('traffic-search-input')?.addEventListener('input', () => {
    if (latestSnapshot) renderTrafficSnapshot(latestSnapshot);
  });

  document.getElementById('traffic-only-cams')?.addEventListener('change', () => {
    if (latestSnapshot) renderTrafficSnapshot(latestSnapshot);
  });

  document.getElementById('detail-traffic-shortcut-btn')?.addEventListener('click', () => {
    const detail = bridge().currentDetail?.();
    let searchIP = '';
    if (detail?.id) {
      const dev = (bridge().getCameras?.() || []).find(c => c.id === detail.id);
      if (dev?.host) searchIP = dev.host;
    }
    location.hash = '#cameras/traffic';
    const searchInput = document.getElementById('traffic-search-input');
    if (searchInput && searchIP) searchInput.value = searchIP;
    startTrafficStream();
  });

  window.addEventListener('hashchange', () => {
    if (!isLive) return;
    const h = (location.hash || '').replace(/^#/, '');
    if (h !== 'cameras/traffic' && h !== 'automation/traffic') stopTrafficStream();
  });

  window.addEventListener('beforeunload', stopTrafficStream);
}
