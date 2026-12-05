/**
 * Camera Detail — Mạng tab (#ce-panel-network):
 * The single shared network & Wi-Fi editor (ids #net-*, ZERO #ce-net-*),
 * including multi-tier RSSI signal meter chips for Wi-Fi scan results.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy, showConfirm } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';

const $ = id => document.getElementById(id);
let ctx = null;
let device = null;

function setMsg(text, cls) {
  const el = $('net-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

export function reset() {
  device = null;
  setMsg('');
  if ($('net-body')) $('net-body').innerHTML = '';
}

function renderWifiChips(devices) {
  const results = $('net-wifi-scan-results');
  if (!results) return;
  if (!devices.length) {
    results.innerHTML = '<p class="muted">Không tìm thấy mạng Wi-Fi nào.</p>';
    return;
  }
  results.innerHTML = '<div class="chip-list">' + devices.map(d => {
    const q = d.linkQuality || 0;
    const cls = q >= 70 ? 'active-high' : q >= 40 ? 'active-med' : 'active-low';
    const h1 = q >= 25 ? cls : '';
    const h2 = q >= 50 ? cls : '';
    const h3 = q >= 75 ? cls : '';
    const h4 = q >= 90 ? cls : '';
    return `<button type="button" class="chip chip-btn wifi-rssi-meter" data-wifi-ssid="${escapeHtml(d.ssid)}">
      <span class="wifi-signal-bars">
        <span class="wifi-signal-bar ${h1}" style="height:4px"></span>
        <span class="wifi-signal-bar ${h2}" style="height:7px"></span>
        <span class="wifi-signal-bar ${h3}" style="height:10px"></span>
        <span class="wifi-signal-bar ${h4}" style="height:14px"></span>
      </span>
      <span>${escapeHtml(d.ssid)}</span>
      <span class="muted mono">(${q}%)</span>
    </button>`;
  }).join('') + '</div>';
  results.querySelectorAll('[data-wifi-ssid]').forEach(el => {
    el.addEventListener('click', () => {
      if ($('net-wifi-ssid')) $('net-wifi-ssid').value = el.dataset.wifiSsid;
    });
  });
}

async function scanWiFi() {
  if (!device) return;
  const btn = $('net-wifi-scan-btn');
  const results = $('net-wifi-scan-results');
  setBusy(btn, true, 'Đang quét...');
  if (results) results.innerHTML = '<p class="muted">Đang quét Wi-Fi (có thể mất vài giây)...</p>';
  try {
    const res = await api.post('api/wifi-scan', { id: device.id, timeoutSeconds: store.timeoutSec() });
    if (!ctx || ctx.cam()?.id !== device.id) return;
    renderWifiChips((res && res.devices) || []);
  } catch (e) {
    if (results) results.innerHTML = `<p class="msg err">Lỗi quét: ${escapeHtml(e.message)}</p>`;
  } finally {
    setBusy(btn, false);
  }
}

async function saveStaticIP() {
  if (!device) return;
  const label = device.name || device.host;
  const ok = await showConfirm('Đổi cấu hình mạng',
    `Xác nhận đổi cấu hình mạng camera "${label}"? Nếu IP/gateway sai, camera có thể mất kết nối và cần vào tận nơi để sửa lại.`,
    { danger: true, okLabel: 'Đổi IP' });
  if (!ok) return;
  const btn = $('net-save-btn');
  const body = {
    id: device.id,
    interface: $('net-iface').value,
    dhcpEnable: $('net-dhcp').checked,
    ipAddress: $('net-ip').value.trim(),
    subnetMask: $('net-mask').value.trim(),
    gateway: $('net-gw').value.trim(),
    dns: [$('net-dns1').value.trim(), $('net-dns2').value.trim()].filter(Boolean),
    timeoutSeconds: store.timeoutSec(),
  };
  setBusy(btn, true, 'Đang lưu...');
  setMsg('');
  try {
    const res = await api.post('api/network', body);
    const note = (res && res.note) || 'Đã lưu cấu hình mạng.';
    setMsg(note, 'ok');
    showToast(note, 'ok');
  } catch (e) {
    setMsg('Lỗi: ' + e.message, 'err');
    showToast('Lỗi lưu mạng: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

async function saveWiFi() {
  if (!device) return;
  const ssid = $('net-wifi-ssid').value.trim();
  if (!ssid) { showToast('Cần nhập SSID.', 'err'); return; }
  const label = device.name || device.host;
  const ok = await showConfirm('Đổi Wi-Fi',
    `Xác nhận đổi Wi-Fi camera "${label}" sang SSID "${ssid}"? Nếu sai, camera có thể mất kết nối.`,
    { danger: true, okLabel: 'Đổi Wi-Fi' });
  if (!ok) return;
  const btn = $('net-wifi-save-btn');
  setBusy(btn, true, 'Đang lưu...');
  setMsg('');
  try {
    const res = await api.post('api/wifi', {
      id: device.id,
      interface: $('net-wifi-iface').value,
      ssid,
      password: $('net-wifi-pass').value,
      timeoutSeconds: store.timeoutSec(),
    });
    const note = (res && res.note) || 'Đã lưu Wi-Fi.';
    setMsg(note, 'ok');
    showToast(note, 'ok');
  } catch (e) {
    setMsg('Lỗi: ' + e.message, 'err');
    showToast('Lỗi lưu Wi-Fi: ' + e.message, 'err');
  } finally {
    setBusy(btn, false);
  }
}

function renderBody(net, wifi) {
  const body = $('net-body');
  if (!body) return;
  const ifaceNames = Object.keys((net && net.interfaces) || {});
  if (!ifaceNames.length) {
    body.innerHTML = '<p class="muted">Không đọc được interface mạng nào.</p>';
    return;
  }
  const defaultIface = (net.defaultInterface && net.interfaces[net.defaultInterface]) ? net.defaultInterface : ifaceNames[0];
  const iface = net.interfaces[defaultIface];
  const dns = Array.isArray(iface.DnsServers) ? iface.DnsServers : [];

  let html = ifaceNames.length > 1
    ? `<div class="field field-sm"><label for="net-iface">Interface</label><select id="net-iface">${ifaceNames.map(n => `<option value="${escapeHtml(n)}" ${n === defaultIface ? 'selected' : ''}>${escapeHtml(n)}</option>`).join('')}</select></div>`
    : `<input type="hidden" id="net-iface" value="${escapeHtml(defaultIface)}">`;

  html += `
    <div class="checkbox-row"><input type="checkbox" id="net-dhcp" ${iface.DhcpEnable ? 'checked' : ''}><label for="net-dhcp">Dùng DHCP (tự động lấy IP)</label></div>
    <div class="setting-body row" id="net-static-fields" ${iface.DhcpEnable ? 'hidden' : ''}>
      <div class="field field-sm"><label for="net-ip">Địa chỉ IP</label><input id="net-ip" value="${escapeHtml(iface.IPAddress || '')}" placeholder="192.168.1.10"></div>
      <div class="field field-sm"><label for="net-mask">Subnet mask</label><input id="net-mask" value="${escapeHtml(iface.SubnetMask || '')}" placeholder="255.255.255.0"></div>
      <div class="field field-sm"><label for="net-gw">Gateway</label><input id="net-gw" value="${escapeHtml(iface.DefaultGateway || '')}" placeholder="192.168.1.1"></div>
      <div class="field field-sm"><label for="net-dns1">DNS 1</label><input id="net-dns1" value="${escapeHtml(dns[0] || '')}" placeholder="8.8.8.8"></div>
      <div class="field field-sm"><label for="net-dns2">DNS 2</label><input id="net-dns2" value="${escapeHtml(dns[1] || '')}" placeholder="1.1.1.1"></div>
    </div>
    <p class="muted" id="net-macmtu">MAC: ${escapeHtml(iface.PhysicalAddress || '–')} · MTU: ${escapeHtml(String(iface.MTU == null ? '–' : iface.MTU))}</p>
    <div class="checkbox-row"><input type="checkbox" id="net-confirm-risk"><label for="net-confirm-risk">Tôi hiểu đổi IP/gateway sai có thể khiến camera mất kết nối, phải vào tận nơi để sửa lại.</label></div>
    <button class="btn btn-danger" type="button" id="net-save-btn" disabled>Lưu cấu hình mạng</button>
    <div class="card-title section-gap">Wi-Fi</div>`;

  const wifiNames = wifi ? Object.keys(wifi) : [];
  if (!wifiNames.length) {
    html += '<p class="muted" id="net-wifi-unsupported">Thiết bị không có/không đọc được cấu hình Wi-Fi (có thể không có ăng-ten Wi-Fi hoặc chỉ đang kết nối HTTP cổng 80).</p>';
  } else {
    const wifiIfaceName = wifiNames[0];
    const wifiIface = wifi[wifiIfaceName] || {};
    const wifiMetaParts = [];
    if (wifiIface.Status === 1 || wifiIface.Connected === true) wifiMetaParts.push('Trạng thái: Đã kết nối');
    else if (wifiIface.Status === 3) wifiMetaParts.push('Trạng thái: Đang kết nối...');
    else if (wifiIface.Status === 2 || wifiIface.Connected === false) wifiMetaParts.push('Trạng thái: Chưa kết nối');
    const secLabel = wifiIface.Encryption || wifiIface.EncryptionType || '';
    if (secLabel) wifiMetaParts.push(`Bảo mật: ${secLabel}`);
    if (wifiIface.IPAddress) wifiMetaParts.push(`IP Wi-Fi: ${wifiIface.IPAddress}`);
    const wifiMetaHtml = wifiMetaParts.length
      ? `<p class="muted" id="net-wifi-meta">${escapeHtml(wifiMetaParts.join(' · '))}</p>`
      : '';
    html += `<input type="hidden" id="net-wifi-iface" value="${escapeHtml(wifiIfaceName)}">
      ${wifiMetaHtml}
      <div class="field field-sm"><label for="net-wifi-ssid">SSID</label><input id="net-wifi-ssid" value="${escapeHtml(wifiIface.SSID || '')}"></div>
      <div class="field field-sm"><label for="net-wifi-pass">Mật khẩu Wi-Fi (để trống = giữ nguyên)</label><input id="net-wifi-pass" type="text" placeholder="nhập mật khẩu Wi-Fi mới"></div>
      <div class="row"><button class="btn btn-secondary" type="button" id="net-wifi-scan-btn">Quét Wi-Fi</button></div>
      <div id="net-wifi-scan-results"></div>
      <div class="checkbox-row"><input type="checkbox" id="net-wifi-confirm-risk"><label for="net-wifi-confirm-risk">Tôi hiểu đổi Wi-Fi sai có thể khiến camera mất kết nối.</label></div>
      <button class="btn btn-danger" type="button" id="net-wifi-save-btn" disabled>Lưu Wi-Fi</button>`;
  }
  body.innerHTML = html;

  const dhcpCb = $('net-dhcp');
  dhcpCb?.addEventListener('change', () => { $('net-static-fields').hidden = dhcpCb.checked; });

  const ifaceSel = $('net-iface');
  if (ifaceSel && ifaceSel.tagName === 'SELECT') {
    ifaceSel.addEventListener('change', () => {
      const ic = net.interfaces[ifaceSel.value] || {};
      const idns = Array.isArray(ic.DnsServers) ? ic.DnsServers : [];
      dhcpCb.checked = !!ic.DhcpEnable;
      $('net-static-fields').hidden = !!ic.DhcpEnable;
      $('net-ip').value = ic.IPAddress || '';
      $('net-mask').value = ic.SubnetMask || '';
      $('net-gw').value = ic.DefaultGateway || '';
      $('net-dns1').value = idns[0] || '';
      $('net-dns2').value = idns[1] || '';
      if ($('net-macmtu')) $('net-macmtu').textContent = `MAC: ${ic.PhysicalAddress || '–'} · MTU: ${ic.MTU == null ? '–' : ic.MTU}`;
    });
  }
  const netConfirm = $('net-confirm-risk');
  const netSaveBtn = $('net-save-btn');
  netConfirm?.addEventListener('change', () => { netSaveBtn.disabled = !netConfirm.checked; });
  netSaveBtn?.addEventListener('click', saveStaticIP);

  if (wifiNames.length) {
    const wifiConfirm = $('net-wifi-confirm-risk');
    const wifiSaveBtn = $('net-wifi-save-btn');
    wifiConfirm?.addEventListener('change', () => { wifiSaveBtn.disabled = !wifiConfirm.checked; });
    wifiSaveBtn?.addEventListener('click', saveWiFi);
    $('net-wifi-scan-btn')?.addEventListener('click', scanWiFi);
  }
}

export async function load(cam) {
  if (!cam) return;
  device = cam;
  const body = $('net-body');
  setMsg('');
  if (body) body.innerHTML = '<p class="muted">Đang tải cấu hình mạng...</p>';
  try {
    const params = { id: cam.id, timeoutSeconds: store.timeoutSec() };
    const net = await api.get('api/network', params);
    let wifi = null;
    try { wifi = await api.get('api/wifi', params); } catch (_) { /* no Wi-Fi radio */ }
    if (!ctx || ctx.cam()?.id !== cam.id) return;
    renderBody(net, wifi);
  } catch (e) {
    if (!ctx || ctx.cam()?.id !== cam.id) return;
    if (body) body.innerHTML = '';
    setMsg('Lỗi tải cấu hình mạng: ' + e.message, 'err');
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
}
