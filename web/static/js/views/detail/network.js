/**
 * Camera Detail — Mạng tab (#ce-panel-network):
 * The single shared network & Wi-Fi editor (ids #net-*, ZERO #ce-net-*),
 * including multi-tier RSSI signal meter chips for Wi-Fi scan results,
 * plus Hikvision/EZVIZ, Dahua/KBVision/Imou, Seetong, TVT/Secuvision,
 * Xiongmai/XMEye, Tiandy, Raysharp, Uniview/Uniarch, TP-Link VIGI/Tapo, and
 * Generic ONVIF Cloud/P2P, Ports/MTU/UPnP-NAT, and Network Security toggles.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy, showConfirm } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { isSuiteVendor, isAuthorityErr, isDegradedErr, degradedBannerHtml } from '../../core/vendors.js';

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

function isHikCam(c) {
  const v = (c?.vendor || '').toLowerCase();
  return v === 'hikvision' || v === 'ezviz';
}

function isDahuaCam(c) {
  const v = (c?.vendor || '').toLowerCase();
  return v === 'dahua' || v === 'kbvision' || v === 'imou';
}

function isSeetongCam(c) {
  return (c?.vendor || '').toLowerCase() === 'seetong';
}

function isTVTCam(c) {
  return (c?.vendor || '').toLowerCase() === 'tvt';
}

function isXiongmaiCam(c) {
  return (c?.vendor || '').toLowerCase() === 'xiongmai';
}

function isTiandyCam(c) {
  return (c?.vendor || '').toLowerCase() === 'tiandy';
}

function isRaysharpCam(c) {
  return (c?.vendor || '').toLowerCase() === 'raysharp';
}

function isUniviewCam(c) {
  return (c?.vendor || '').toLowerCase() === 'uniview';
}

function isTPLinkCam(c) {
  return (c?.vendor || '').toLowerCase() === 'tplink';
}

function isONVIFCam(c) {
  return (c?.vendor || '').toLowerCase() === 'onvif';
}

function isWave1Cam(c) {
  return isSuiteVendor(c?.vendor);
}

function isAuthorityDeniedErr(err) {
  if (isAuthorityErr(err)) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return m.includes('ret=107');
}

function renderNetAuthorityNotice(box, label, testId) {
  if (!box) return;
  box.innerHTML = `<div class="ivms-warn-banner" data-testid="${escapeHtml(testId)}"><span aria-hidden="true">🔒</span><div><b>${escapeHtml(label)}:</b> Tài khoản hiện tại không đủ quyền quản trị cho mục này.</div></div>`;
}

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
 * Cloud / P2P Status (Hikvision EZVIZ Cloud & Dahua/Imou P2P Cloud)
 * ========================================================================== */

function renderEzvizCloudBody(cam, cloud) {
  const box = $('net-ezviz-cloud');
  if (!box || !isActiveCam(cam)) return;
  if (cloud && cloud.supported === false) {
    box.innerHTML = '';
    return;
  }

  const dahua = isDahuaCam(cam);
  const hik = isHikCam(cam);
  const seetong = isSeetongCam(cam);
  const tvt = isTVTCam(cam);
  const xiongmai = isXiongmaiCam(cam);
  const tiandy = isTiandyCam(cam);
  const raysharp = isRaysharpCam(cam);
  const uniview = isUniviewCam(cam);
  const tplink = isTPLinkCam(cam);
  const enabled = cloud.enabled !== undefined ? !!cloud.enabled : !!cloud.enable;
  const domain = cloud.domain ?? cloud.rsServerIP ?? '';
  const enableTiming = cloud.enableTiming !== undefined ? !!cloud.enableTiming : !!cloud.timeSync;
  const rawStatus = String(cloud.status || cloud.natStatus || '').toLowerCase();
  const isOnline = !!(cloud.online || cloud.devStatus === 1 || rawStatus === 'conneted' || rawStatus === 'connected' || rawStatus === 'online');
  const titleText = seetong
    ? 'Seetong P2P Cloud'
    : (tvt
      ? 'TVT P2P / NAT Cloud'
      : (xiongmai
        ? 'XMEye / iCSee P2P Cloud'
        : (tiandy
          ? 'Tiandy EasyLive / P2P Cloud'
          : (raysharp
            ? 'Raysharp / Lorex P2P Cloud'
            : (uniview
              ? 'Uniview EZCloud / EZView'
              : (tplink
                ? 'TP-Link Cloud (Tapo / VIGI)'
                : (dahua ? 'Dahua / Imou P2P Cloud' : 'EZVIZ Cloud / Hik-Connect')))))));
  const statusBadge = `<span class="cloud-status-badge ${isOnline ? 'is-online' : 'is-offline'}" data-testid="net-cloud-status">${isOnline ? '● Online' : '○ Offline'}</span>`;
  const authBadge = cloud.authorityLimited
    ? '<span class="badge warn" data-testid="net-cloud-authority-limited">🔒 Giới hạn quyền</span>'
    : '';
  const verifBadge = cloud.hasVerifCode
    ? '<span class="badge ok">✓ Đã đặt mã xác thực (ẩn)</span>'
    : '<span class="badge">Chưa đặt mã xác thực</span>';

  const hikOnlyFields = hik
    ? `<div class="field pf-row">
        <label for="net-cloud-netmode">Chế độ mạng Cloud</label>
        <select id="net-cloud-netmode">${buildIntOptions(CLOUD_NET_MODE_OPTIONS, cloud.netMode ?? 1)}</select>
      </div>
      <div class="field pf-row pf-row-wide">
        <label for="net-cloud-verif">Mã xác thực mới (chỉ ghi, không hiển thị lại)</label>
        <div class="row" style="align-items:center">
          <input id="net-cloud-verif" type="password" maxlength="32" autocomplete="new-password" placeholder="Để trống = giữ nguyên mã hiện tại" style="flex:1 1 220px">
          ${verifBadge}
        </div>
      </div>`
    : '';

  const domainPlaceholder = dahua
    ? 'devaccess.easy4ipcloud.com'
    : (seetong
      ? 'seetong'
      : (tvt
        ? 'nat.autonat.com'
        : (xiongmai
          ? 'xmeye.net'
          : (tiandy
            ? 'easylive.tiandy.com'
            : (raysharp
              ? 'p2p.raysharp.cn'
              : (uniview
                ? 'en.ezcloud.uniview.com'
                : (tplink ? 'tplinkcloud.com' : 'litedev.ezvizlife.com')))))));

  const p2pVendor = seetong || tvt || xiongmai || tiandy || raysharp || uniview || tplink;
  const domainFieldHtml = (!seetong || domain)
    ? `<div class="field pf-row">
        <label for="net-cloud-domain">${p2pVendor ? 'Máy chủ / Mã Cloud P2P' : 'Máy chủ Cloud (Domain)'}</label>
        <input id="net-cloud-domain" type="text" maxlength="64" value="${escapeHtml(domain)}" placeholder="${escapeHtml(domainPlaceholder)}">
      </div>`
    : '';

  const enableLabel = seetong
    ? 'Bật dịch vụ Seetong P2P Cloud'
    : (tvt
      ? 'Bật dịch vụ TVT P2P / NAT Cloud'
      : (xiongmai
        ? 'Bật dịch vụ XMEye / iCSee P2P Cloud'
        : (tiandy
          ? 'Bật dịch vụ Tiandy EasyLive / P2P Cloud'
          : (raysharp
            ? 'Bật dịch vụ Raysharp P2P Cloud'
            : (uniview
              ? 'Bật dịch vụ Uniview EZCloud'
              : (tplink
                ? 'Bật dịch vụ TP-Link Cloud (Tapo / VIGI)'
                : (dahua ? 'Bật dịch vụ Cloud / P2P (DMSS / Imou)' : 'Bật dịch vụ Cloud (EZVIZ / Hik-Connect)')))))));

  const noteText = seetong
    ? 'Tắt Seetong P2P Cloud giúp cô lập camera chạy hoàn toàn trong mạng nội bộ (air-gapped), không kết nối ra máy chủ P2P bên ngoài.'
    : (tvt
      ? 'Tắt TVT P2P / NAT Cloud giúp cô lập đầu ghi/camera chạy hoàn toàn trong mạng nội bộ (air-gapped); mã bảo mật P2P không bao giờ hiển thị lại.'
      : (xiongmai
        ? 'Tắt XMEye / iCSee P2P Cloud (NAT) giúp cô lập thiết bị chạy hoàn toàn trong mạng nội bộ (air-gapped).'
        : (tiandy || raysharp || uniview || tplink
          ? `Tắt ${titleText} giúp cô lập thiết bị chạy hoàn toàn trong mạng nội bộ (air-gapped); mã liên kết/QR Cloud không bao giờ lộ qua API.`
          : (dahua
            ? 'Tắt P2P Cloud (Easy4ip / Imou / DMSS) giúp cô lập camera/đầu ghi chạy hoàn toàn trong mạng nội bộ (air-gapped).'
            : 'Tắt Cloud giúp cô lập camera chạy hoàn toàn trong mạng nội bộ (air-gapped), không kết nối ra máy chủ EZVIZ.'))));

  box.innerHTML = `<section class="pf-group" data-testid="net-ezviz-cloud-card">
    <header class="pf-group-head">
      <h4 class="pf-group-title" data-testid="net-cloud-title">${escapeHtml(titleText)}</h4>
      <div class="row" style="gap:6px;margin:0">${authBadge}${statusBadge}</div>
    </header>
    <div class="pf-group-body">
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-cloud-enable">
          <input type="checkbox" id="net-cloud-enable" data-testid="net-cloud-enable" ${enabled ? 'checked' : ''}>
          <span class="pf-toggle-label">${escapeHtml(enableLabel)}</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-cloud-timing">
          <input type="checkbox" id="net-cloud-timing" ${enableTiming ? 'checked' : ''}>
          <span class="pf-toggle-label">Đồng bộ giờ từ Cloud</span>
        </label>
      </div>
      ${domainFieldHtml}
      ${hikOnlyFields}
      <p class="muted pf-row pf-row-wide">${escapeHtml(noteText)}</p>
    </div>
    <div class="ivms-card-foot">
      <button class="btn btn-primary btn-sm" type="button" id="net-cloud-save-btn" data-testid="net-cloud-save-btn">Lưu cấu hình Cloud</button>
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
      enableTiming: !!$('net-cloud-timing')?.checked,
      timeoutSeconds: store.timeoutSec(),
    };
    if ($('net-cloud-domain')) {
      payload.domain = ($('net-cloud-domain').value || '').trim();
    }
    if (hik) {
      payload.netMode = parseInt($('net-cloud-netmode')?.value, 10) || 0;
      const newCode = ($('net-cloud-verif')?.value || '').trim();
      if (newCode) payload.verifCode = newCode;
    }
    setBusy(btn, true, 'Đang lưu...');
    setInlineMsg('net-cloud-msg', '');
    try {
      const res = await api.post('api/ezviz-cloud', payload);
      if (!isActiveCam(cam)) return;
      showToast(`Đã lưu cấu hình ${titleText}.`, 'ok');
      if (res && res.cloud) {
        renderEzvizCloudBody(cam, res.cloud);
        setInlineMsg('net-cloud-msg', 'Đã lưu và xác nhận từ thiết bị.', 'ok');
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
  const tvtOrXm = isTVTCam(cam) || isXiongmaiCam(cam) || isWave1Cam(cam);
  const silentErr = isDahuaCam(cam) || isSeetongCam(cam) || tvtOrXm;
  if (!silentErr) {
    box.innerHTML = '<p class="muted">Đang đọc trạng thái Cloud EZVIZ / Hik-Connect...</p>';
  }
  try {
    const cloud = await api.get('api/ezviz-cloud', { id: cam.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(cam) || !$('net-ezviz-cloud')) return;
    renderEzvizCloudBody(cam, cloud || {});
  } catch (e) {
    if (!isActiveCam(cam) || !$('net-ezviz-cloud')) return;
    if (tvtOrXm && isAuthorityDeniedErr(e)) {
      const label = isTVTCam(cam)
        ? 'TVT P2P / NAT Cloud'
        : (isXiongmaiCam(cam) ? 'XMEye / iCSee P2P Cloud' : 'Dịch vụ Cloud / P2P');
      renderNetAuthorityNotice(box, label, 'net-cloud-authority-notice');
    } else if (silentErr) {
      box.innerHTML = '';
    } else {
      box.innerHTML = `<p class="muted">Cấu hình đám mây EZVIZ / Hik-Connect không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
    }
  }
}

/* ==========================================================================
 * Service Ports, MTU & UPnP / NAT (/api/network-advanced)
 * ========================================================================== */

function renderUpnpMappingsTable(mappings) {
  if (!Array.isArray(mappings) || !mappings.length) return '';
  const rows = mappings.map(m => {
    const st = String(m.status || '').trim();
    const ok = st.toLowerCase() === 'ok' || st.toLowerCase() === 'mapped' || st.toLowerCase() === 'success' || st.toLowerCase() === 'active';
    return `<tr>
      <td>${escapeHtml(m.serviceName || '—')}</td>
      <td class="mono">${escapeHtml(m.protocol || 'TCP')}</td>
      <td class="mono">${escapeHtml(String(m.innerPort ?? '—'))}</td>
      <td class="mono">${escapeHtml(String(m.outerPort ?? '—'))}</td>
      <td>${st ? `<span class="badge ${ok ? 'ok' : ''}">${escapeHtml(st)}</span>` : '—'}</td>
    </tr>`;
  }).join('');
  return `<div class="pf-row pf-row-wide" data-testid="net-upnp-mappings">
    <div style="font-size:0.82rem;font-weight:600;margin-bottom:6px">Bảng ánh xạ cổng UPnP đang hoạt động</div>
    <div class="table-wrap">
      <table class="mini-table">
        <thead><tr><th>Dịch vụ</th><th>Giao thức</th><th>Cổng trong</th><th>Cổng ngoài</th><th>Trạng thái</th></tr></thead>
        <tbody>${rows}</tbody>
      </table>
    </div>
  </div>`;
}

function renderNetworkAdvancedBody(cam, adv) {
  const box = $('net-advanced');
  if (!box || !isActiveCam(cam)) return;
  if (adv && adv.supported === false) {
    box.innerHTML = '';
    return;
  }

  const dahua = isDahuaCam(cam);
  const hik = isHikCam(cam);
  const seetong = isSeetongCam(cam);
  const tvt = isTVTCam(cam);
  const xiongmai = isXiongmaiCam(cam);
  const tiandy = isTiandyCam(cam);
  const raysharp = isRaysharpCam(cam);
  const uniview = isUniviewCam(cam);
  const tplink = isTPLinkCam(cam);
  const onvif = isONVIFCam(cam);
  const wave1 = isWave1Cam(cam);
  const mtuMin = seetong ? 576 : 500;
  const mtuMax = seetong ? 1500 : 9676;
  const defaultSdkPort = seetong
    ? 8091
    : (xiongmai
      ? 34567
      : (tvt
        ? 6036
        : (tiandy
          ? 3001
          : (tplink ? 2020 : (raysharp || uniview || onvif ? 0 : 8000)))));
  const orig = {
    rtspPort: Number(adv.rtspPort || 554),
    httpPort: Number(adv.httpPort || adv.webPort || 80),
    httpsPort: Number(adv.httpsPort || 443),
    sdkPort: Number(adv.sdkPort || defaultSdkPort),
    dvripPort: Number(adv.dvripPort || adv.tcpPort || adv.sdkPort || 37777),
    mtu: Number(adv.mtu || (seetong ? 1470 : 1500)),
    upnpEnabled: !!(adv.upnpEnabled ?? adv.upnpEnable),
    natEnabled: !!adv.natEnabled,
  };
  const showHttps = tvt || wave1 || Number(adv.httpsPort) > 0;
  const showPrimaryPort = !onvif && (!(raysharp || uniview) || orig.sdkPort > 0);
  const showUpnp = (!seetong && !onvif) || adv.upnpSupported === true || adv.upnpEnabled === true;
  const showNat = hik || (!seetong && !onvif && 'natEnabled' in adv);
  const mappingsHtml = renderUpnpMappingsTable(adv.upnpMappings);

  const primaryPortField = !showPrimaryPort
    ? ''
    : (dahua
      ? `<div class="field pf-row">
          <label for="net-adv-dvrip">Cổng DVRIP (TCP)</label>
          <input id="net-adv-dvrip" data-testid="net-adv-dvrip" type="number" min="1" max="65535" value="${orig.dvripPort}">
        </div>`
      : (seetong
        ? `<div class="field pf-row">
            <label for="net-adv-sdk">Cổng điều khiển Seetong (TCP 8091)</label>
            <input id="net-adv-sdk" data-testid="net-adv-seetong" type="number" min="1" max="65535" value="${orig.sdkPort}">
          </div>`
        : (tvt
          ? `<div class="field pf-row">
              <label for="net-adv-sdk">Cổng dữ liệu TVT (NetPort)</label>
              <input id="net-adv-sdk" data-testid="net-adv-tvt" type="number" min="1" max="65535" value="${orig.sdkPort}">
            </div>`
          : (xiongmai
            ? `<div class="field pf-row">
                <label for="net-adv-sdk">Cổng Sofia / Media (TCP 34567)</label>
                <input id="net-adv-sdk" data-testid="net-adv-xiongmai" type="number" min="1" max="65535" value="${orig.sdkPort}">
              </div>`
            : (tiandy
              ? `<div class="field pf-row">
                  <label for="net-adv-sdk">Cổng dữ liệu Tiandy (TCP 3001)</label>
                  <input id="net-adv-sdk" data-testid="net-adv-tiandy" type="number" min="1" max="65535" value="${orig.sdkPort}">
                </div>`
              : (tplink
                ? `<div class="field pf-row">
                    <label for="net-adv-sdk">Cổng ONVIF TP-Link (2020)</label>
                    <input id="net-adv-sdk" data-testid="net-adv-tplink" type="number" min="1" max="65535" value="${orig.sdkPort}">
                  </div>`
                : (raysharp || uniview
                  ? `<div class="field pf-row">
                      <label for="net-adv-sdk">${uniview ? 'Cổng LAPI / SDK Uniview' : 'Cổng Media / Client Raysharp'}</label>
                      <input id="net-adv-sdk" data-testid="net-adv-${uniview ? 'uniview' : 'raysharp'}" type="number" min="1" max="65535" value="${orig.sdkPort}">
                    </div>`
                  : `<div class="field pf-row">
                      <label for="net-adv-sdk">Cổng SDK (Port 8000)</label>
                      <input id="net-adv-sdk" type="number" min="1" max="65535" value="${orig.sdkPort}">
                    </div>`)))))));

  const httpsPortField = showHttps
    ? `<div class="field pf-row">
        <label for="net-adv-https">Cổng HTTPS</label>
        <input id="net-adv-https" data-testid="net-adv-https" type="number" min="1" max="65535" value="${orig.httpsPort}">
      </div>`
    : '';

  const upnpToggleHtml = showUpnp
    ? `<div class="pf-row">
        <label class="pf-toggle-row" for="net-adv-upnp">
          <input type="checkbox" id="net-adv-upnp" ${orig.upnpEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật UPnP (tự phát hiện mạng)</span>
        </label>
      </div>`
    : '';

  const natToggleHtml = showNat
    ? `<div class="pf-row">
        <label class="pf-toggle-row" for="net-adv-nat">
          <input type="checkbox" id="net-adv-nat" ${orig.natEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật ánh xạ cổng NAT</span>
        </label>
      </div>`
    : '';

  const portSummaryLabel = dahua
    ? 'RTSP / HTTP / DVRIP'
    : (seetong
      ? 'RTSP / HTTP / Seetong 8091'
      : (tvt
        ? 'HTTP / HTTPS / RTSP / NetPort'
        : (xiongmai
          ? 'Sofia 34567 / HTTP / RTSP'
          : (onvif
            ? 'HTTP / HTTPS / RTSP'
            : (tplink
              ? 'HTTPS / HTTP / RTSP / ONVIF 2020'
              : (wave1 ? 'HTTP / HTTPS / RTSP' : 'RTSP / HTTP / SDK'))))));
  const primaryPortLabel = dahua
    ? 'DVRIP'
    : (seetong
      ? 'Seetong'
      : (tvt
        ? 'NetPort'
        : (xiongmai
          ? 'Sofia 34567'
          : (tiandy ? 'Tiandy 3001' : (tplink ? 'ONVIF 2020' : (wave1 ? 'HTTP/HTTPS' : 'SDK'))))));
  const cardTitle = seetong ? 'Cổng luồng dịch vụ &amp; MTU (Stream Ports)' : 'Cổng dịch vụ, MTU &amp; UPnP / NAT';
  const cardBadge = adv.authorityLimited
    ? '<span class="badge warn" data-testid="net-adv-authority-limited">🔒 Giới hạn quyền</span>'
    : `<span class="pf-group-badge">${seetong ? 'Stream Ports' : 'Ports &amp; UPnP'}</span>`;
  const saveLabel = seetong ? 'Lưu cổng &amp; MTU' : 'Lưu cổng &amp; UPnP/MTU';

  box.innerHTML = `<section class="pf-group" data-testid="net-advanced-card">
    <header class="pf-group-head">
      <h4 class="pf-group-title">${cardTitle}</h4>
      ${cardBadge}
    </header>
    <div class="pf-group-body">
      <div class="pf-row pf-row-wide ivms-warn-banner">
        <span aria-hidden="true">⚠️</span>
        <div><b>Lưu ý:</b> Đổi cổng dịch vụ (${portSummaryLabel}) sẽ cần <b>khởi động lại thiết bị</b> để có hiệu lực. Nếu đổi cổng kết nối chính, nhớ cập nhật lại cổng trong Kho camera.</div>
      </div>
      <div class="field pf-row">
        <label for="net-adv-rtsp">Cổng RTSP</label>
        <input id="net-adv-rtsp" data-testid="net-adv-rtsp" type="number" min="1" max="65535" value="${orig.rtspPort}">
      </div>
      <div class="field pf-row">
        <label for="net-adv-http">${(dahua || seetong || tvt || xiongmai || wave1) ? 'Cổng HTTP / Web' : 'Cổng HTTP / ISAPI'}</label>
        <input id="net-adv-http" data-testid="net-adv-http" type="number" min="1" max="65535" value="${orig.httpPort}">
      </div>
      ${httpsPortField}
      ${primaryPortField}
      <div class="field pf-row">
        <label for="net-adv-mtu">MTU (${mtuMin}–${mtuMax})</label>
        <input id="net-adv-mtu" data-testid="net-adv-mtu" type="number" min="${mtuMin}" max="${mtuMax}" value="${orig.mtu}">
      </div>
      ${upnpToggleHtml}
      ${natToggleHtml}
      ${mappingsHtml}
    </div>
    <div class="ivms-card-foot">
      <button class="btn btn-primary btn-sm" type="button" id="net-adv-save-btn" data-testid="net-adv-save-btn">${saveLabel}</button>
      <button class="btn btn-ghost btn-sm" type="button" id="net-adv-refresh-btn">Đọc lại</button>
      <span class="msg" id="net-adv-msg" style="margin:0"></span>
    </div>
  </section>`;

  $('net-adv-refresh-btn')?.addEventListener('click', () => loadNetworkAdvanced(cam));

  $('net-adv-save-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    const rtspPort = parseInt($('net-adv-rtsp')?.value, 10);
    const httpPort = parseInt($('net-adv-http')?.value, 10);
    const httpsPort = showHttps ? parseInt($('net-adv-https')?.value, 10) : orig.httpsPort;
    const primaryPort = !showPrimaryPort
      ? orig.sdkPort
      : (dahua
        ? parseInt($('net-adv-dvrip')?.value, 10)
        : parseInt($('net-adv-sdk')?.value, 10));
    const mtu = parseInt($('net-adv-mtu')?.value, 10);
    const upnpEnabled = showUpnp ? !!$('net-adv-upnp')?.checked : orig.upnpEnabled;
    const natEnabled = showNat ? !!$('net-adv-nat')?.checked : orig.natEnabled;

    const validPort = p => Number.isFinite(p) && p >= 1 && p <= 65535;
    if (!validPort(rtspPort) || !validPort(httpPort) || (showPrimaryPort && !validPort(primaryPort)) || (showHttps && !validPort(httpsPort))) {
      setInlineMsg('net-adv-msg', `Cổng RTSP / HTTP / ${primaryPortLabel} phải nằm trong khoảng 1–65535.`, 'err');
      return;
    }
    if (!Number.isFinite(mtu) || mtu < mtuMin || mtu > mtuMax) {
      setInlineMsg('net-adv-msg', `MTU phải nằm trong khoảng ${mtuMin}–${mtuMax}.`, 'err');
      return;
    }

    const payload = { id: cam.id, timeoutSeconds: store.timeoutSec() };
    let changed = 0;
    let portChanged = false;
    if (rtspPort !== orig.rtspPort) { payload.rtspPort = rtspPort; changed++; portChanged = true; }
    if (httpPort !== orig.httpPort) { payload.httpPort = httpPort; changed++; portChanged = true; }
    if (showHttps && httpsPort !== orig.httpsPort) { payload.httpsPort = httpsPort; changed++; portChanged = true; }
    if (showPrimaryPort && dahua) {
      if (primaryPort !== orig.dvripPort) {
        payload.dvripPort = primaryPort;
        payload.sdkPort = primaryPort;
        changed++;
        portChanged = true;
      }
    } else if (showPrimaryPort && primaryPort !== orig.sdkPort) {
      payload.sdkPort = primaryPort;
      changed++;
      portChanged = true;
    }
    if (mtu !== orig.mtu) { payload.mtu = mtu; changed++; }
    if (showUpnp && upnpEnabled !== orig.upnpEnabled) { payload.upnpEnabled = upnpEnabled; changed++; }
    if (showNat && natEnabled !== orig.natEnabled) { payload.natEnabled = natEnabled; changed++; }

    if (!changed) {
      setInlineMsg('net-adv-msg', 'Không có thay đổi nào để lưu.');
      return;
    }

    if (portChanged) {
      const ok = await showConfirm(
        'Đổi cổng dịch vụ thiết bị',
        `Xác nhận thay đổi cổng dịch vụ cho "${cam.name || cam.host}"? Đổi cổng sẽ cần khởi động lại thiết bị để áp dụng (và cập nhật lại cổng trong Kho camera nếu đổi cổng ${primaryPortLabel}).`,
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
        ? 'Đã lưu cổng/MTU. Đổi cổng cần khởi động lại thiết bị (tab Bảo trì) để có hiệu lực.'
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
  const tvtOrXm = isTVTCam(cam) || isXiongmaiCam(cam) || isWave1Cam(cam);
  const silentErr = isDahuaCam(cam) || isSeetongCam(cam) || tvtOrXm;
  if (!silentErr) {
    box.innerHTML = '<p class="muted">Đang đọc cổng dịch vụ, MTU &amp; UPnP/NAT...</p>';
  }
  try {
    const adv = await api.get('api/network-advanced', { id: cam.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(cam) || !$('net-advanced')) return;
    renderNetworkAdvancedBody(cam, adv || {});
  } catch (e) {
    if (!isActiveCam(cam) || !$('net-advanced')) return;
    if (tvtOrXm && isAuthorityDeniedErr(e)) {
      renderNetAuthorityNotice(box, 'Cổng dịch vụ, MTU & UPnP', 'net-adv-authority-notice');
    } else if (silentErr) {
      box.innerHTML = '';
    } else {
      box.innerHTML = `<p class="muted">Cấu hình cổng/MTU/UPnP-NAT không khả dụng trên thiết bị này (${escapeHtml(e.message)}).</p>`;
    }
  }
}

/* ==========================================================================
 * Dahua / KBVision / Imou: Network Services Security (/api/security)
 * Uses distinct #net-sec-* IDs so there is zero DOM ID collision with maint.js.
 * ========================================================================== */

function renderDahuaNetSecurityBody(cam, sec) {
  const box = $('net-security');
  if (!box || !isActiveCam(cam)) return;
  if (sec && sec.supported === false) {
    box.innerHTML = '';
    return;
  }

  const deviceName = sec.deviceName ?? sec.machineName ?? '';
  const loginLock = !!(sec.loginLockEnabled ?? sec.lockLoginEnable);
  const onvif = !!(sec.onvifEnabled ?? sec.onvifEnable);
  const cgi = !!(sec.cgiEnabled ?? sec.cgiEnable);
  const sshSupported = sec.sshSupported !== false;
  const ssh = sshSupported && !!(sec.sshEnabled ?? sec.sshEnable);
  const telnet = !!(sec.telnetEnabled ?? sec.telnetEnable);
  const accessFilter = !!(sec.accessFilterEnabled ?? sec.accessFilterEnable);
  const limited = !!sec.authorityLimited;
  const denied = Array.isArray(sec.deniedTables) ? sec.deniedTables : [];

  const tvt = isTVTCam(cam);
  const xiongmai = isXiongmaiCam(cam);
  const tiandy = isTiandyCam(cam);
  const raysharp = isRaysharpCam(cam);
  const uniview = isUniviewCam(cam);
  const tplink = isTPLinkCam(cam);
  const onvifCam = isONVIFCam(cam);
  const badgeText = tvt
    ? 'TVT Security'
    : (xiongmai
      ? 'XMEye Security'
      : (tiandy
        ? 'Tiandy Security'
        : (raysharp
          ? 'Raysharp Security'
          : (uniview
            ? 'Uniview Security'
            : (tplink ? 'TP-Link Security' : (onvifCam ? 'ONVIF Security' : 'DVRIP Security'))))));
  const secTitle = tvt
    ? 'Bảo mật Dịch vụ Mạng (BlackAndWhiteList / ONVIF / PasswordSec)'
    : (xiongmai
      ? 'Bảo mật Dịch vụ Mạng (NetIPFilter / Khóa đăng nhập)'
      : (tiandy
        ? 'Bảo mật Dịch vụ Mạng (Tiandy IPFilter / Telnet / Auth)'
        : (raysharp
          ? 'Bảo mật Dịch vụ Mạng (Raysharp IPFilter / ONVIF / RTSP)'
          : (uniview
            ? 'Bảo mật Dịch vụ Mạng (Uniview IPFilter / Khóa đăng nhập)'
            : (tplink
              ? 'Bảo mật Dịch vụ Mạng (TP-Link Security / ONVIF)'
              : (onvifCam
                ? 'Bảo mật & Khám phá Mạng (ONVIF Discovery / Hostname)'
                : 'Bảo mật Dịch vụ Mạng (ONVIF / CGI / SSH / Telnet / AccessFilter)'))))));

  const authBadge = limited
    ? '<span class="badge warn" data-testid="net-sec-authority-limited">🔒 Giới hạn quyền (Authority Limited)</span>'
    : `<span class="pf-group-badge">${escapeHtml(badgeText)}</span>`;

  const limitedBanner = limited
    ? `<div class="pf-row pf-row-wide ivms-warn-banner" data-testid="net-sec-authority-banner">
        <span aria-hidden="true">🔒</span>
        <div><b>Tài khoản hiện tại bị giới hạn quyền quản trị:</b> Một số bảng cấu hình không thể đọc/ghi${denied.length ? ` (${escapeHtml(denied.join(', '))})` : ''}. Hãy dùng tài khoản <code>admin</code> để thay đổi đầy đủ.</div>
      </div>`
    : '';

  box.innerHTML = `<section class="pf-group" data-testid="net-security-card">
    <header class="pf-group-head">
      <h4 class="pf-group-title">${escapeHtml(secTitle)}</h4>
      ${authBadge}
    </header>
    <div class="pf-group-body">
      ${limitedBanner}
      <div class="field pf-row pf-row-wide">
        <label for="net-sec-device-name">Tên thiết bị (Device Name)</label>
        <input id="net-sec-device-name" type="text" maxlength="64" value="${escapeHtml(deviceName)}" placeholder="vd: NVR Tầng 1">
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-sec-onvif">
          <input type="checkbox" id="net-sec-onvif" data-testid="net-sec-onvif" ${onvif ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật dịch vụ ONVIF</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-sec-cgi">
          <input type="checkbox" id="net-sec-cgi" data-testid="net-sec-cgi" ${cgi ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật HTTP CGI API</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-sec-ssh">
          <input type="checkbox" id="net-sec-ssh" data-testid="net-sec-ssh" ${ssh ? 'checked' : ''} ${sshSupported ? '' : 'disabled'}>
          <span class="pf-toggle-label">Mở dịch vụ SSH</span>
        </label>
        ${sshSupported ? '' : '<div class="muted" data-testid="net-sec-ssh-hint" style="margin-top:4px;font-size:0.75rem">Không hỗ trợ trên firmware Tiandy NVSS</div>'}
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-sec-telnet">
          <input type="checkbox" id="net-sec-telnet" data-testid="net-sec-telnet" ${telnet ? 'checked' : ''}>
          <span class="pf-toggle-label">Mở dịch vụ Telnet</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-sec-access-filter">
          <input type="checkbox" id="net-sec-access-filter" data-testid="net-sec-access-filter" ${accessFilter ? 'checked' : ''}>
          <span class="pf-toggle-label">Bộ lọc truy cập IP (Access Filter)</span>
        </label>
      </div>
      <div class="pf-row">
        <label class="pf-toggle-row" for="net-sec-login-lock">
          <input type="checkbox" id="net-sec-login-lock" data-testid="net-sec-login-lock" ${loginLock ? 'checked' : ''}>
          <span class="pf-toggle-label">Khóa đăng nhập sai (Login Lock)</span>
        </label>
      </div>
      <div class="pf-row pf-row-wide ivms-warn-banner" id="net-sec-warn-banner" hidden></div>
    </div>
    <div class="ivms-card-foot">
      <button class="btn btn-primary btn-sm" type="button" id="net-sec-save-btn" data-testid="net-sec-save-btn">Lưu bảo mật dịch vụ</button>
      <button class="btn btn-ghost btn-sm" type="button" id="net-sec-refresh-btn">Đọc lại</button>
      <span class="msg" id="net-sec-msg" style="margin:0"></span>
    </div>
  </section>`;

  const syncWarn = () => {
    const banner = $('net-sec-warn-banner');
    if (!banner) return;
    const notes = [];
    if ($('net-sec-ssh')?.checked || $('net-sec-telnet')?.checked) {
      notes.push('Nên TẮT SSH/Telnet khi không chẩn đoán kỹ thuật để giảm bề mặt tấn công mạng.');
    }
    if (notes.length) {
      banner.hidden = false;
      banner.innerHTML = `<span aria-hidden="true">⚠️</span><div>${notes.map(n => `<div>${escapeHtml(n)}</div>`).join('')}</div>`;
    } else {
      banner.hidden = true;
      banner.innerHTML = '';
    }
  };
  $('net-sec-ssh')?.addEventListener('change', syncWarn);
  $('net-sec-telnet')?.addEventListener('change', syncWarn);
  syncWarn();

  $('net-sec-refresh-btn')?.addEventListener('click', () => loadDahuaNetSecurity(cam));

  $('net-sec-save-btn')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    setBusy(btn, true, 'Đang lưu...');
    setInlineMsg('net-sec-msg', '');
    try {
      const payload = {
        id: cam.id,
        deviceName: ($('net-sec-device-name')?.value || '').trim(),
        loginLockEnabled: !!$('net-sec-login-lock')?.checked,
        onvifEnabled: !!$('net-sec-onvif')?.checked,
        cgiEnabled: !!$('net-sec-cgi')?.checked,
        telnetEnabled: !!$('net-sec-telnet')?.checked,
        accessFilterEnabled: !!$('net-sec-access-filter')?.checked,
        timeoutSeconds: store.timeoutSec(),
      };
      if (sshSupported) {
        payload.sshEnabled = !!$('net-sec-ssh')?.checked;
      }
      const res = await api.post('api/security', payload);
      if (!isActiveCam(cam)) return;
      showToast('Đã lưu cấu hình bảo mật dịch vụ.', 'ok');
      if (res && res.security) {
        renderDahuaNetSecurityBody(cam, res.security);
        setInlineMsg('net-sec-msg', 'Đã lưu và xác nhận từ thiết bị.', 'ok');
      } else {
        await loadDahuaNetSecurity(cam);
      }
    } catch (e) {
      if (!isActiveCam(cam)) return;
      setInlineMsg('net-sec-msg', 'Lỗi lưu bảo mật: ' + e.message, 'err');
      showToast('Lỗi lưu bảo mật: ' + e.message, 'err');
    } finally {
      if (btn && btn.isConnected) setBusy(btn, false);
    }
  });
}

async function loadDahuaNetSecurity(cam) {
  const box = $('net-security');
  if (!box || !isActiveCam(cam)) return;
  try {
    const sec = await api.get('api/security', { id: cam.id, timeoutSeconds: store.timeoutSec() });
    if (!isActiveCam(cam) || !$('net-security')) return;
    renderDahuaNetSecurityBody(cam, sec || {});
  } catch (e) {
    if (!isActiveCam(cam) || !$('net-security')) return;
    if ((isTVTCam(cam) || isXiongmaiCam(cam) || isWave1Cam(cam)) && isAuthorityDeniedErr(e)) {
      renderNetAuthorityNotice(box, 'Bảo mật Dịch vụ Mạng', 'net-sec-authority-notice');
    } else {
      box.innerHTML = '';
    }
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
  const isHik = isHikCam(device);
  const isDahua = isDahuaCam(device);
  const isSeetong = isSeetongCam(device);
  const isTVT = isTVTCam(device);
  const isXiongmai = isXiongmaiCam(device);
  const isWave1 = isWave1Cam(device);
  const isUniview = isUniviewCam(device);
  const isTPLink = isTPLinkCam(device);
  const isONVIF = isONVIFCam(device);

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
    <button class="btn btn-danger" type="button" id="net-save-btn" disabled>Lưu cấu hình mạng</button>`;

  const wifiNames = (wifi && wifi.supported !== false) ? Object.keys(wifi) : [];
  if ((!isSeetong && !isTVT && !isXiongmai && !isWave1) || wifiNames.length > 0) {
    html += '<div class="card-title section-gap">Wi-Fi</div>';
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
      const closeWifiBtn = (isHik || isUniview || isTPLink)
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
  }

  if (isHik || isDahua || isSeetong || isTVT || isXiongmai || isWave1) {
    if (!isONVIF) html += '<div id="net-ezviz-cloud" class="section-gap"></div>';
    html += '<div id="net-advanced" class="section-gap"></div>';
  }
  if (isDahua || isTVT || isXiongmai || isWave1) {
    html += '<div id="net-security" class="section-gap"></div>';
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
    if (!isSeetongCam(cam) && !isTVTCam(cam) && !isONVIFCam(cam)) {
      try { wifi = await api.get('api/wifi', params); } catch (_) { /* no Wi-Fi radio */ }
    }
    if (!isActiveCam(cam)) return;
    renderBody(net, wifi);
    if (isHikCam(cam) || isSeetongCam(cam)) {
      await Promise.allSettled([
        loadEzvizCloud(cam),
        loadNetworkAdvanced(cam),
      ]);
    } else if (isONVIFCam(cam)) {
      await Promise.allSettled([
        loadNetworkAdvanced(cam),
        loadDahuaNetSecurity(cam),
      ]);
    } else if (isDahuaCam(cam) || isTVTCam(cam) || isXiongmaiCam(cam) || isWave1Cam(cam)) {
      await Promise.allSettled([
        loadEzvizCloud(cam),
        loadNetworkAdvanced(cam),
        loadDahuaNetSecurity(cam),
      ]);
    }
  } catch (e) {
    if (!isActiveCam(cam)) return;
    if ((isTVTCam(cam) || isXiongmaiCam(cam) || isWave1Cam(cam)) && isDegradedErr(e)) {
      if (body) body.innerHTML = degradedBannerHtml('Cấu hình Mạng', isAuthorityDeniedErr(e) ? 'authority' : 'unsupported', 'net-degraded-notice');
      setMsg('');
      return;
    }
    if (body) body.innerHTML = '';
    setMsg('Lỗi tải cấu hình mạng: ' + e.message, 'err');
  }
}

export function init(detailCtx) {
  ctx = detailCtx;
}
