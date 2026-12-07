/**
 * Camera Detail — Mạng tab (#ce-panel-network):
 * The single shared network & Wi-Fi editor (ids #net-*, ZERO #ce-net-*),
 * including multi-tier RSSI signal meter chips for Wi-Fi scan results,
 * plus Hikvision/EZVIZ CloseWiFi, EZVIZ Cloud / Hik-Connect, and Ports/MTU/UPnP-NAT.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy, showConfirm } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';

const $ = id => document.getElementById(id);

const CLOUD_NET_MODE_OPTIONS = [
  [0, 'Mặc định (Reserved)'],
  [1, 'Tự động (Auto)'],
  [2, 'Ưu tiên dây LAN'],
  [3, 'Chỉ dây LAN'],
  [4, 'Chỉ Wi-Fi'],
];

let ctx = null;
let device = null;

function isActiveCam(c) {
  return !!(c && ctx && ctx.cam()?.id === c.id);
}

function setMsg(text, cls) {
  const el = $('net-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function setInlineMsg(id, text, cls) {
  const el = $(id);
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function buildIntOptions(options, currentVal) {
  const val = Number(currentVal);
  const hasMatch = options.some(([v]) => v === val);
  const list = hasMatch || !Number.isFinite(val)
    ? options
    : [...options, [val, `Khác (${val})`]];
  return list.map(([v, label]) =>
    `<option value="${v}" ${v === val ? 'selected' : ''}>${escapeHtml(label)}</option>`
  ).join('');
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
    if (!isActiveCam(device)) return;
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

async function disableWiFi() {
  if (!device) return;
  const label = device.name || device.host;
  const ok = await showConfirm(
    'Tắt Wi-Fi (CloseWiFi)',
    `Xác nhận TẮT hoàn toàn Wi-Fi trên camera "${label}"?\n\n⚠️ CẢNH BÁO: Nếu camera CHỈ kết nối qua Wi-Fi (không cắm dây mạng LAN), camera sẽ MẤT KẾT NỐI ngay lập tức và phải cắm dây mạng hoặc reset cứng để kết nối lại!`,
    { danger: true, okLabel: 'Tắt Wi-Fi' },
  );
  if (!ok) return;
  const btn = $('net-wifi-disable-btn');
  setBusy(btn, true, 'Đang tắt Wi-Fi...');
  setMsg('');
  try {
    const res = await api.post('api/wifi', {
      id: device.id,
      interface: $('net-wifi-iface')?.value || 'wlan0',
      disable: true,
      timeoutSeconds: store.timeoutSec(),
    });
    const note = (res && res.note) || 'Đã gửi lệnh tắt Wi-Fi (CloseWiFi).';
    setMsg(note, 'ok');
    showToast(note, 'ok');
  } catch (e) {
    setMsg('Lỗi tắt Wi-Fi: ' + e.message, 'err');
    showToast('Lỗi tắt Wi-Fi: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

/* ==========================================================================
 * Hikvision / EZVIZ: Cloud / Hik-Connect (/api/ezviz-cloud)
 * ========================================================================== */

function renderEzvizCloudBody(cam, cloud) {
  const box = $('net-ezviz-cloud');
  if (!box || !isActiveCam(cam)) return;

  const isOnline = !!(cloud.online || cloud.devStatus === 1);
  const statusBadge = `<span class="cloud-status-badge ${isOnline ? 'is-online' : 'is-offline'}" data-testid="net-cloud-status">${isOnline ? '● Online' : '○ Offline'}</span>`;
  const verifBadge = cloud.hasVerifCode
    ? '<span class="badge ok">✓ Đã đặt mã xác thực (ẩn)</span>'
    : '<span class="badge">Chưa đặt mã xác thực</span>';

  box.innerHTML = `<section class="pf-group" data-testid="net-ezviz-cloud-card">
    <header class="pf-group-head">
      <h4 class="pf-group-title">Đám mây EZVIZ / Hik-Connect</h4>
      ${statusBadge}
    </header>
    <div class="pf-group-body">
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-cloud-enable">
          <input type="checkbox" id="net-cloud-enable" ${cloud.enabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật dịch vụ Cloud (EZVIZ / Hik-Connect)</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-cloud-timing">
          <input type="checkbox" id="net-cloud-timing" ${cloud.enableTiming ? 'checked' : ''}>
          <span class="pf-toggle-label">Đồng bộ giờ từ Cloud</span>
        </label>
      </div>
      <div class="field pf-row">
        <label for="net-cloud-domain">Máy chủ Cloud (Domain)</label>
        <input id="net-cloud-domain" type="text" maxlength="64" value="${escapeHtml(cloud.domain || '')}" placeholder="litedev.ezvizlife.com">
      </div>
      <div class="field pf-row">
        <label for="net-cloud-netmode">Chế độ mạng Cloud</label>
        <select id="net-cloud-netmode">${buildIntOptions(CLOUD_NET_MODE_OPTIONS, cloud.netMode ?? 1)}</select>
      </div>
      <div class="field pf-row pf-row-wide">
        <label for="net-cloud-verif">Mã xác thực mới (chỉ ghi, không hiển thị lại)</label>
        <div class="row" style="align-items:center">
          <input id="net-cloud-verif" type="password" maxlength="32" autocomplete="new-password" placeholder="Để trống = giữ nguyên mã hiện tại" style="flex:1 1 220px">
          ${verifBadge}
        </div>
      </div>
      <p class="muted pf-row pf-row-wide">Tắt Cloud giúp cô lập camera chạy hoàn toàn trong mạng nội bộ (air-gapped), không kết nối ra máy chủ EZVIZ.</p>
    </div>
    <div class="ivms-card-foot">
      <button class="btn btn-primary btn-sm" type="button" id="net-cloud-save-btn">Lưu cấu hình Cloud</button>
      <button class="btn btn-ghost btn-sm" type="button" id="net-cloud-refresh-btn">Đọc lại</button>
      <span class="msg" id="net-cloud-msg" style="margin:0"></span>
    </div>
  </section>`;

  $('net-cloud-refresh-btn')?.addEventListener('click', () => loadEzvizCloud(cam));

  $('net-cloud-save-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const payload = {
      id: cam.id,
      enabled: !!$('net-cloud-enable')?.checked,
      domain: ($('net-cloud-domain')?.value || '').trim(),
      netMode: parseInt($('net-cloud-netmode')?.value, 10) || 0,
      enableTiming: !!$('net-cloud-timing')?.checked,
      timeoutSeconds: store.timeoutSec(),
    };
    const newCode = ($('net-cloud-verif')?.value || '').trim();
    if (newCode) {
      payload.verifCode = newCode;
    }
    setBusy(btn, true, 'Đang lưu...');
    setInlineMsg('net-cloud-msg', '');
    try {
      const res = await api.post('api/ezviz-cloud', payload);
      if (!isActiveCam(cam)) return;
      showToast('Đã lưu cấu hình Cloud EZVIZ / Hik-Connect.', 'ok');
      if (res && res.cloud) {
        renderEzvizCloudBody(cam, res.cloud);
        setInlineMsg('net-cloud-msg', 'Đã lưu và xác nhận từ camera.', 'ok');
      } else {
        if ($('net-cloud-verif')) $('net-cloud-verif').value = '';
        await loadEzvizCloud(cam);
      }
    } catch (e) {
      if (!isActiveCam(cam)) return;
      setInlineMsg('net-cloud-msg', 'Lỗi lưu Cloud: ' + e.message, 'err');
      showToast('Lỗi lưu Cloud: ' + e.message, 'err');
    } finally {
      if (btn && btn.isConnected) setBusy(btn, false);
    }
  });
}

async function loadEzvizCloud(cam) {
  const box = $('net-ezviz-cloud');
  if (!box || !isActiveCam(cam)) return;
  box.innerHTML = '<p class="muted">Đang đọc trạng thái Cloud EZVIZ / Hik-Connect...</p>';
  try {
    const cloud = await api.get('api/ezviz-cloud', { id: cam.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(cam) || !$('net-ezviz-cloud')) return;
    renderEzvizCloudBody(cam, cloud || {});
  } catch (e) {
    if (!isActiveCam(cam) || !$('net-ezviz-cloud')) return;
    box.innerHTML = `<p class="muted">Cấu hình đám mây EZVIZ / Hik-Connect không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
  }
}

/* ==========================================================================
 * Hikvision / EZVIZ: Service Ports, MTU & UPnP/NAT (/api/network-advanced)
 * ========================================================================== */

function renderNetworkAdvancedBody(cam, adv) {
  const box = $('net-advanced');
  if (!box || !isActiveCam(cam)) return;

  const orig = {
    rtspPort: Number(adv.rtspPort || 554),
    httpPort: Number(adv.httpPort || 80),
    sdkPort: Number(adv.sdkPort || 8000),
    mtu: Number(adv.mtu || 1500),
    upnpEnabled: !!adv.upnpEnabled,
    natEnabled: !!adv.natEnabled,
  };

  box.innerHTML = `<section class="pf-group" data-testid="net-advanced-card">
    <header class="pf-group-head">
      <h4 class="pf-group-title">Cổng dịch vụ, MTU &amp; UPnP / NAT</h4>
      <span class="pf-group-badge">Ports &amp; NAT</span>
    </header>
    <div class="pf-group-body">
      <div class="pf-row pf-row-wide ivms-warn-banner">
        <span aria-hidden="true">⚠️</span>
        <div><b>Lưu ý:</b> Đổi cổng dịch vụ (RTSP / HTTP / SDK) sẽ cần <b>khởi động lại camera</b> để có hiệu lực. Nếu đổi cổng SDK, nhớ cập nhật lại cổng trong Kho camera.</div>
      </div>
      <div class="field pf-row">
        <label for="net-adv-rtsp">Cổng RTSP</label>
        <input id="net-adv-rtsp" type="number" min="1" max="65535" value="${orig.rtspPort}">
      </div>
      <div class="field pf-row">
        <label for="net-adv-http">Cổng HTTP / ISAPI</label>
        <input id="net-adv-http" type="number" min="1" max="65535" value="${orig.httpPort}">
      </div>
      <div class="field pf-row">
        <label for="net-adv-sdk">Cổng SDK (Port 8000)</label>
        <input id="net-adv-sdk" type="number" min="1" max="65535" value="${orig.sdkPort}">
      </div>
      <div class="field pf-row">
        <label for="net-adv-mtu">MTU (500–9676)</label>
        <input id="net-adv-mtu" type="number" min="500" max="9676" value="${orig.mtu}">
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-adv-upnp">
          <input type="checkbox" id="net-adv-upnp" ${orig.upnpEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật UPnP (tự phát hiện mạng)</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-adv-nat">
          <input type="checkbox" id="net-adv-nat" ${orig.natEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật ánh xạ cổng NAT</span>
        </label>
      </div>
    </div>
    <div class="ivms-card-foot">
      <button class="btn btn-primary btn-sm" type="button" id="net-adv-save-btn">Lưu cổng &amp; UPnP/NAT</button>
      <button class="btn btn-ghost btn-sm" type="button" id="net-adv-refresh-btn">Đọc lại</button>
      <span class="msg" id="net-adv-msg" style="margin:0"></span>
    </div>
  </section>`;

  $('net-adv-refresh-btn')?.addEventListener('click', () => loadNetworkAdvanced(cam));

  $('net-adv-save-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const rtspPort = parseInt($('net-adv-rtsp')?.value, 10);
    const httpPort = parseInt($('net-adv-http')?.value, 10);
    const sdkPort = parseInt($('net-adv-sdk')?.value, 10);
    const mtu = parseInt($('net-adv-mtu')?.value, 10);
    const upnpEnabled = !!$('net-adv-upnp')?.checked;
    const natEnabled = !!$('net-adv-nat')?.checked;

    const validPort = p => Number.isFinite(p) && p >= 1 && p <= 65535;
    if (!validPort(rtspPort) || !validPort(httpPort) || !validPort(sdkPort)) {
      setInlineMsg('net-adv-msg', 'Cổng RTSP / HTTP / SDK phải nằm trong khoảng 1–65535.', 'err');
      return;
    }
    if (!Number.isFinite(mtu) || mtu < 500 || mtu > 9676) {
      setInlineMsg('net-adv-msg', 'MTU phải nằm trong khoảng 500–9676.', 'err');
      return;
    }

    const payload = { id: cam.id, timeoutSeconds: store.timeoutSec() };
    let changed = 0;
    let portChanged = false;
    if (rtspPort !== orig.rtspPort) { payload.rtspPort = rtspPort; changed++; portChanged = true; }
    if (httpPort !== orig.httpPort) { payload.httpPort = httpPort; changed++; portChanged = true; }
    if (sdkPort !== orig.sdkPort) { payload.sdkPort = sdkPort; changed++; portChanged = true; }
    if (mtu !== orig.mtu) { payload.mtu = mtu; changed++; }
    if (upnpEnabled !== orig.upnpEnabled) { payload.upnpEnabled = upnpEnabled; changed++; }
    if (natEnabled !== orig.natEnabled) { payload.natEnabled = natEnabled; changed++; }

    if (!changed) {
      setInlineMsg('net-adv-msg', 'Không có thay đổi nào để lưu.');
      return;
    }

    if (portChanged) {
      const ok = await showConfirm(
        'Đổi cổng dịch vụ camera',
        `Xác nhận thay đổi cổng dịch vụ cho "${cam.name || cam.host}"? Đổi cổng sẽ cần khởi động lại camera để áp dụng (và cập nhật lại cổng trong Kho camera nếu đổi cổng SDK).`,
        { danger: true, okLabel: 'Lưu đổi cổng' },
      );
      if (!ok) return;
    }

    setBusy(btn, true, 'Đang lưu...');
    setInlineMsg('net-adv-msg', '');
    try {
      const res = await api.post('api/network-advanced', payload);
      if (!isActiveCam(cam)) return;
      const needReboot = !!(res && res.rebootRecommended) || portChanged;
      const doneMsg = needReboot
        ? 'Đã lưu cổng/MTU. Đổi cổng cần khởi động lại camera (tab Bảo trì) để có hiệu lực.'
        : 'Đã lưu cấu hình MTU & UPnP/NAT.';
      showToast(doneMsg, 'ok');
      if (res && res.networkAdvanced) {
        renderNetworkAdvancedBody(cam, res.networkAdvanced);
        setInlineMsg('net-adv-msg', doneMsg, needReboot ? 'warn' : 'ok');
      } else {
        setInlineMsg('net-adv-msg', doneMsg, needReboot ? 'warn' : 'ok');
      }
    } catch (e) {
      if (!isActiveCam(cam)) return;
      setInlineMsg('net-adv-msg', 'Lỗi lưu cổng/MTU/NAT: ' + e.message, 'err');
      showToast('Lỗi lưu cổng/MTU/NAT: ' + e.message, 'err');
    } finally {
      if (btn && btn.isConnected) setBusy(btn, false);
    }
  });
}

async function loadNetworkAdvanced(cam) {
  const box = $('net-advanced');
  if (!box || !isActiveCam(cam)) return;
  box.innerHTML = '<p class="muted">Đang đọc cổng dịch vụ, MTU &amp; UPnP/NAT...</p>';
  try {
    const adv = await api.get('api/network-advanced', { id: cam.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(cam) || !$('net-advanced')) return;
    renderNetworkAdvancedBody(cam, adv || {});
  } catch (e) {
    if (!isActiveCam(cam) || !$('net-advanced')) return;
    box.innerHTML = `<p class="muted">Cấu hình cổng/MTU/UPnP-NAT không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
  }
}

/* ==========================================================================
 * Existing Ethernet + Wi-Fi Body Renderer
 * ========================================================================== */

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
  const isHik = !!(device && device.vendor === 'hikvision');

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
    const wifiUnsupportedMsg = isHik
      ? 'Thiết bị không có/không đọc được cấu hình Wi-Fi (camera chỉ dùng mạng dây LAN hoặc chưa hỗ trợ Wi-Fi qua cổng hiện tại).'
      : 'Thiết bị không có/không đọc được cấu hình Wi-Fi (có thể không có ăng-ten Wi-Fi hoặc chưa mở cổng HTTP 80).';
    html += `<p class="muted" id="net-wifi-unsupported">${wifiUnsupportedMsg}</p>`;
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
    const closeWifiBtn = isHik
      ? '<button class="btn btn-ghost" type="button" id="net-wifi-disable-btn" title="Tắt hoàn toàn kết nối Wi-Fi (CloseWiFi)">Tắt Wi-Fi (CloseWiFi)</button>'
      : '';
    html += `<input type="hidden" id="net-wifi-iface" value="${escapeHtml(wifiIfaceName)}">
      ${wifiMetaHtml}
      <div class="field field-sm"><label for="net-wifi-ssid">SSID</label><input id="net-wifi-ssid" value="${escapeHtml(wifiIface.SSID || '')}"></div>
      <div class="field field-sm"><label for="net-wifi-pass">Mật khẩu Wi-Fi (để trống = giữ nguyên)</label><input id="net-wifi-pass" type="text" placeholder="nhập mật khẩu Wi-Fi mới"></div>
      <div class="row"><button class="btn btn-secondary" type="button" id="net-wifi-scan-btn">Quét Wi-Fi</button></div>
      <div id="net-wifi-scan-results"></div>
      <div class="checkbox-row"><input type="checkbox" id="net-wifi-confirm-risk"><label for="net-wifi-confirm-risk">Tôi hiểu đổi Wi-Fi sai có thể khiến camera mất kết nối.</label></div>
      <div class="row">
        <button class="btn btn-danger" type="button" id="net-wifi-save-btn" disabled>Lưu Wi-Fi</button>
        ${closeWifiBtn}
      </div>`;
  }

  if (isHik) {
    html += '<div id="net-ezviz-cloud" class="section-gap"></div>';
    html += '<div id="net-advanced" class="section-gap"></div>';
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
    $('net-wifi-disable-btn')?.addEventListener('click', disableWiFi);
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
    if (!isActiveCam(cam)) return;
    renderBody(net, wifi);
    if (cam.vendor === 'hikvision') {
      await Promise.allSettled([
        loadEzvizCloud(cam),
        loadNetworkAdvanced(cam),
      ]);
    }
  } catch (e) {
    if (!isActiveCam(cam)) return;
    if (body) body.innerHTML = '';
    setMsg('Lỗi tải cấu hình mạng: ' + e.message, 'err');
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
}
