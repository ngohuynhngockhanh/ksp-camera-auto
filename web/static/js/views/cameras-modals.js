/**
 * Phase 2a Modals: Camera Add/Edit Form, Gallery, Lightbox, Quick PTZ, and Zoomed SN QR Sheet.
 * All relative URLs flow through resolveUrl/buildApiUrl for Fleet Proxy safety.
 */
import { api } from '../core/api.js';
import { buildApiUrl, resolveUrl } from '../core/url.js';
import { store } from '../core/store.js';
import { escapeHtml, setBusy, copyText } from '../core/dom.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { createLivePreview, supportsLive } from '../components/live-preview.js';
import { showToast } from '../components/toast.js';
import { defaultPortForVendor, KNOWN_DEFAULT_PORTS, vendorHint, isSuiteVendor } from '../core/vendors.js';

let bridge = () => window.__kspCamerasBridge || {};
let cameraFormMode = 'add';
let editingCameraId = '';
let galleryTiles = [];
let galleryTileURLs = [];
let galleryObjectURLs = [];
let lightboxIdx = null;
let quickPtzCam = null;
let quickPtzLive = null;
let quickPtzActive = null;

const RELOAD_ICON = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-3-6.7"/><path d="M21 3v6h-6"/></svg>';

function syncVendorHint(vendor) {
  const hintEl = document.getElementById('f-vendor-hint');
  if (hintEl) hintEl.textContent = vendorHint(vendor);
}

export function setCameraModalBridge(fn) {
  bridge = fn;
}

export function setCameraFormAddressLocked(lock) {
  const hostEl = document.getElementById('f-host');
  const portEl = document.getElementById('f-port');
  if (hostEl) hostEl.disabled = lock;
  if (portEl) portEl.disabled = lock;
}

export function openCameraForm(cam) {
  cameraFormMode = cam ? 'edit' : 'add';
  editingCameraId = cam ? (cam.id || '') : '';
  const dlg = document.getElementById('camera-form-dialog');
  const msg = document.getElementById('add-msg');
  const locked = document.getElementById('camera-form-locked');
  if (!dlg) return;
  if (msg) { msg.textContent = ''; msg.className = 'msg'; }
  const proxyMsg = document.getElementById('f-proxy-test-msg');
  if (proxyMsg) { proxyMsg.textContent = ''; proxyMsg.className = 'msg'; }
  const titleEl = document.getElementById('camera-form-title');
  if (titleEl) titleEl.textContent = cam ? `Sửa "${cam.name || cam.host}"` : 'Thêm camera';
  const submitBtn = document.getElementById('add-submit-btn');
  if (submitBtn) submitBtn.textContent = cam ? 'Lưu thay đổi' : 'Thêm camera';
  const selectedVendor = cam ? (cam.vendor || 'dahua') : 'dahua';
  const portInput = document.getElementById('f-port');
  document.getElementById('f-name').value = cam ? (cam.name || '') : '';
  document.getElementById('f-host').value = cam ? (cam.host || '') : '';
  if (portInput) {
    portInput.value = cam ? (cam.port || '') : '';
    portInput.placeholder = String(defaultPortForVendor(selectedVendor));
  }
  document.getElementById('f-vendor').value = selectedVendor;
  syncVendorHint(selectedVendor);
  document.getElementById('f-username').value = cam ? (cam.username || '') : '';
  const pw = document.getElementById('f-password');
  pw.value = cam ? (cam.password || '') : '';
  pw.placeholder = cam ? 'để trống = giữ mật khẩu cũ' : '••••••';
  const proxyEl = document.getElementById('f-proxy');
  if (proxyEl) {
    proxyEl.value = cam ? (cam.proxy || '') : '';
  }
  const proxyHint = document.getElementById('f-proxy-hint');
  if (proxyHint) {
    proxyHint.innerHTML = cam?.hasProxyAuth
      ? 'Giữ nguyên <code>***</code> để bảo toàn mật khẩu proxy đã lưu. Để trống để dùng proxy toàn cục hoặc nhập <code>direct</code>.'
      : 'Để trống = dùng proxy toàn cục (nếu bật). Nhập <code>direct</code> để kết nối trực tiếp bỏ qua proxy toàn cục.';
  }
  const isNvrEl = document.getElementById('f-isnvr');
  if (isNvrEl) isNvrEl.checked = cam ? !!cam.isNvr : false;
  setCameraFormAddressLocked(!!cam);
  if (locked) locked.hidden = !cam;
  openSheetModal(dlg, { size: 'md', mobileSheet: true });
  document.getElementById('f-name')?.focus();
}

export function revokeGalleryURLs() {
  galleryObjectURLs.forEach(u => URL.revokeObjectURL(u));
  galleryObjectURLs = [];
}

export function openGallery(tiles) {
  if (!tiles?.length) { showToast('Không có kênh/camera nào để xem hình.', 'err'); return; }
  galleryTiles = tiles;
  galleryTileURLs = tiles.map(() => null);
  revokeGalleryURLs();
  const grid = document.getElementById('gallery-grid');
  const dlg = document.getElementById('gallery-dialog');
  if (!grid || !dlg) return;
  grid.innerHTML = tiles.map((t, i) => `
    <div class="gallery-tile gallery-tile-loading" data-idx="${i}">
      <div class="gallery-tile-img-wrap"><span class="spinner"></span></div>
      <div class="gallery-tile-label">${escapeHtml(t.camName)} · K${t.channel + 1} ${escapeHtml(t.streamLabel)}</div>
      <button class="btn btn-secondary btn-block" type="button" data-gallery-edit="${i}">Sửa tên &amp; OSD</button>
    </div>
  `).join('');
  openSheetModal(dlg, { size: 'wide', mobileSheet: true, onClose: revokeGalleryURLs });
  loadGalleryTilesBatched(tiles);
}

async function loadGalleryTilesBatched(tiles) {
  const BATCH_SIZE = 4;
  const dlg = document.getElementById('gallery-dialog');
  for (let i = 0; i < tiles.length; i += BATCH_SIZE) {
    if (!dlg?.open) return;
    const batch = tiles.slice(i, i + BATCH_SIZE);
    await Promise.all(batch.map((t, j) => loadGalleryTile(i + j, t, false)));
  }
}

export async function loadGalleryTile(i, t, cacheBust) {
  const tile = document.querySelector(`#gallery-grid .gallery-tile[data-idx="${i}"]`);
  if (!tile) return;
  const wrap = tile.querySelector('.gallery-tile-img-wrap');
  tile.classList.remove('gallery-tile-error');
  tile.classList.add('gallery-tile-loading');
  galleryTileURLs[i] = null;
  wrap.innerHTML = '<span class="spinner"></span>';

  const url = buildApiUrl('api/snapshot', {
    id: t.camId,
    channel: t.channel,
    stream: t.stream,
    timeoutSeconds: store.timeoutSec(),
    ...(cacheBust ? { _r: Date.now() } : {}),
  });
  try {
    const resp = await fetch(url, { credentials: 'same-origin' });
    if (resp.status === 401) { location.href = resolveUrl('login'); return; }
    if (!resp.ok) {
      const text = await resp.text().catch(() => '');
      let msg = text || resp.statusText;
      try { const j = JSON.parse(text); if (j && j.error) msg = j.error; } catch (_) {}
      throw new Error(msg);
    }
    const blob = await resp.blob();
    const objUrl = URL.createObjectURL(blob);
    galleryObjectURLs.push(objUrl);
    galleryTileURLs[i] = objUrl;
    wrap.innerHTML = `<img src="${objUrl}" alt="${escapeHtml(t.camName)} K${t.channel + 1} ${escapeHtml(t.streamLabel)}">` +
      `<button class="gallery-tile-reload" type="button" data-tile-reload="${i}" title="Tải lại" aria-label="Tải lại ảnh">${RELOAD_ICON}</button>`;
    tile.classList.remove('gallery-tile-loading');
    if (document.getElementById('lightbox-dialog')?.open && lightboxIdx === i) {
      document.getElementById('lightbox-img').src = objUrl;
    }
  } catch (e) {
    tile.classList.remove('gallery-tile-loading');
    tile.classList.add('gallery-tile-error');
    wrap.innerHTML = `<div class="gallery-tile-err-msg">${escapeHtml(e.message)}</div><div class="gallery-tile-retry">Bấm để thử lại</div>`;
  }
}

export function openQuickSnapshot(c, id) {
  lightboxIdx = null;
  const snapUrl = buildApiUrl('api/snapshot', {
    id, channel: 0, stream: 0, timeoutSeconds: store.timeoutSec(), _r: Date.now(),
  });
  const lb = document.getElementById('lightbox-dialog');
  const img = document.getElementById('lightbox-img');
  const lbl = document.getElementById('lightbox-label');
  if (lb && img && lbl) {
    lbl.textContent = `Snapshot: ${c ? (c.name || c.host) : id} — ${new Date().toLocaleTimeString('vi-VN')}`;
    img.src = snapUrl;
    openSheetModal(lb, { size: 'wide', mobileSheet: true });
  }
}

export function openLightbox(i) {
  const url = galleryTileURLs[i];
  if (!url) return;
  lightboxIdx = i;
  const t = galleryTiles[i];
  document.getElementById('lightbox-img').src = url;
  document.getElementById('lightbox-label').textContent = `${t.camName} · K${t.channel + 1} ${t.streamLabel}`;
  openSheetModal(document.getElementById('lightbox-dialog'), { size: 'wide', mobileSheet: true });
}

export function openSerialQRSheet(c) {
  if (!c?.serialNumber) return;
  const dlg = document.getElementById('sn-qr-dialog');
  const titleEl = document.getElementById('sn-qr-title');
  const boxEl = document.getElementById('sn-qr-box');
  const codeEl = document.getElementById('sn-qr-code-text');
  if (!dlg || !boxEl || !codeEl) return;
  if (titleEl) titleEl.textContent = `Serial & QR — ${c.name || c.host}`;
  codeEl.textContent = c.serialNumber;
  boxEl.innerHTML = '';
  if (typeof window.QRCode !== 'undefined') {
    new window.QRCode(boxEl, {
      text: c.serialNumber,
      width: 200,
      height: 200,
      correctLevel: window.QRCode.CorrectLevel.M,
    });
  }
  openSheetModal(dlg, { size: 'sm', mobileSheet: true });
}

function defaultChannelForCam(c) {
  return c && !c.nvrId && Number(c.nvrChannel) > 1
    ? Math.max(0, Number(c.nvrChannel) - 1)
    : 0;
}

function sendQuickPTZ(code, start) {
  if (!quickPtzCam) return;
  const speed = parseInt(document.getElementById('quick-ptz-speed')?.value, 10) || 5;
  api.post('api/ptz', {
    id: quickPtzCam.id,
    channel: defaultChannelForCam(quickPtzCam),
    code,
    speed,
    start,
    timeoutSeconds: store.timeoutSec(),
  }).catch(() => {});
}

export function openQuickPtz(c) {
  quickPtzLive?.stop();
  quickPtzCam = c;
  const ch = defaultChannelForCam(c);
  const dlg = document.getElementById('quick-ptz-dialog');
  if (!dlg) return;
  const title = document.getElementById('quick-ptz-title');
  if (title) {
    const chTag = ch > 0 ? ` (Kênh ${ch + 1})` : '';
    title.textContent = `Điều khiển PTZ nhanh — ${c.name || c.host}${chTag}`;
  }
  const liveStart = document.getElementById('quick-ptz-live-start');
  if (liveStart) {
    const liveOk = supportsLive(c.vendor);
    liveStart.disabled = !liveOk;
    liveStart.title = liveOk ? '' : `Hãng ${c.vendor} chỉ hỗ trợ ảnh chụp (Snapshot), chưa hỗ trợ xem trực tiếp.`;
  }
  const wrap = document.getElementById('quick-ptz-img-wrap');
  if (wrap) {
    const snapUrl = buildApiUrl('api/snapshot', { id: c.id, channel: ch, stream: 1, _r: Date.now() });
    wrap.innerHTML = `<img src="${snapUrl}" alt="${escapeHtml(c.name || c.host)}">`;
  }
  openSheetModal(dlg, {
    size: 'wide',
    mobileSheet: true,
    onClose: () => {
      quickPtzLive?.stop();
      quickPtzCam = null;
      quickPtzActive = null;
    },
  });
}

function wireHoldPTZ(btn, getCode) {
  btn.addEventListener('pointerdown', ev => {
    ev.preventDefault();
    try { btn.setPointerCapture?.(ev.pointerId); } catch (_) {}
    quickPtzActive = getCode(btn);
    if (quickPtzActive) sendQuickPTZ(quickPtzActive, true);
  });
  const stop = () => {
    if (!quickPtzActive) return;
    const code = quickPtzActive;
    quickPtzActive = null;
    sendQuickPTZ(code, false);
  };
  btn.addEventListener('pointerup', stop);
  btn.addEventListener('pointercancel', stop);
}

export function initCameraModals() {
  document.getElementById('camera-add-open')?.addEventListener('click', () => openCameraForm(null));
  document.getElementById('camera-form-cancel')?.addEventListener('click',
    () => closeSheetModal(document.getElementById('camera-form-dialog')));
  document.getElementById('camera-form-unlock')?.addEventListener('click', () => {
    setCameraFormAddressLocked(false);
    const m = document.getElementById('add-msg');
    if (m) {
      m.className = 'msg';
      m.textContent = 'Lưu với địa chỉ mới sẽ tạo một camera mới; camera cũ vẫn còn trong kho.';
    }
  });

  document.getElementById('f-vendor')?.addEventListener('change', ev => {
    const vendor = ev.currentTarget.value;
    const defPort = defaultPortForVendor(vendor);
    syncVendorHint(vendor);
    const portEl = document.getElementById('f-port');
    if (!portEl) return;
    portEl.placeholder = String(defPort);
    if (!portEl.disabled) {
      const cur = portEl.value.trim();
      if (!cur || KNOWN_DEFAULT_PORTS.has(cur)) {
        portEl.value = String(defPort);
      }
    }
  });

  document.getElementById('f-proxy-test-btn')?.addEventListener('click', async () => {
    const btn = document.getElementById('f-proxy-test-btn');
    const msg = document.getElementById('f-proxy-test-msg');
    const proxyVal = (document.getElementById('f-proxy')?.value || '').trim();
    const hostVal = (document.getElementById('f-host')?.value || '').trim();
    const portVal = parseInt(document.getElementById('f-port')?.value, 10) || 0;
    const target = hostVal && portVal > 0 ? `${hostVal}:${portVal}` : '';
    if (msg) { msg.textContent = ''; msg.className = 'msg'; }
    setBusy(btn, true, 'Đang kiểm tra...');
    try {
      const res = await api.post('api/proxy/test', {
        proxy: proxyVal,
        target,
        deviceId: editingCameraId,
      });
      if (res?.ok) {
        const detail = res.egressIp ? `IP thoát: ${res.egressIp}` : `Đích: ${res.target || 'OK'}`;
        if (msg) {
          msg.className = 'msg ok';
          msg.textContent = `Proxy OK (${res.elapsedMs ?? 0}ms) · ${detail}`;
        }
        showToast(`Kiểm tra proxy thành công (${res.elapsedMs ?? 0}ms).`, 'ok');
      } else {
        const errTxt = res?.error || 'Không kết nối được proxy';
        if (msg) {
          msg.className = 'msg err';
          msg.textContent = `Lỗi proxy: ${errTxt}`;
        }
        showToast('Kiểm tra proxy thất bại: ' + errTxt, 'err');
      }
    } catch (e) {
      if (msg) {
        msg.className = 'msg err';
        msg.textContent = 'Lỗi kiểm tra proxy: ' + e.message;
      }
      showToast('Lỗi kiểm tra proxy: ' + e.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  });

  document.getElementById('add-form')?.addEventListener('submit', async ev => {
    ev.preventDefault();
    const msg = document.getElementById('add-msg');
    if (msg) { msg.textContent = ''; msg.className = 'msg'; }
    const vendor = document.getElementById('f-vendor').value;
    const body = {
      name: document.getElementById('f-name').value.trim(),
      host: document.getElementById('f-host').value.trim(),
      port: parseInt(document.getElementById('f-port').value, 10) || ((vendor === 'seetong' || isSuiteVendor(vendor)) ? defaultPortForVendor(vendor) : 0),
      vendor,
      username: document.getElementById('f-username').value,
      password: document.getElementById('f-password').value,
      isNvr: document.getElementById('f-isnvr') ? document.getElementById('f-isnvr').checked : false,
    };
    const proxyInput = document.getElementById('f-proxy');
    if (proxyInput) {
      body.proxy = proxyInput.value.trim();
    }
    if (cameraFormMode === 'edit' && editingCameraId && document.getElementById('f-host')?.disabled) {
      body.id = editingCameraId;
    }
    const btn = document.getElementById('add-submit-btn');
    setBusy(btn, true, 'Đang lưu...');
    try {
      await api.post('api/cameras', body);
      showToast(cameraFormMode === 'edit' ? 'Đã lưu thay đổi.' : 'Đã thêm camera.', 'ok');
      closeSheetModal(document.getElementById('camera-form-dialog'));
      await bridge().loadCameras?.();
    } catch (e) {
      if (msg) { msg.textContent = 'Lỗi: ' + e.message; msg.className = 'msg err'; }
      showToast('Lỗi: ' + e.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  });

  document.getElementById('gallery-grid')?.addEventListener('click', ev => {
    const editBtn = ev.target.closest('[data-gallery-edit]');
    if (editBtn) {
      const tile = galleryTiles[parseInt(editBtn.dataset.galleryEdit, 10)];
      closeSheetModal(document.getElementById('gallery-dialog'));
      bridge().setPendingDetailChannel?.(tile?.channel || 0);
      if (tile) bridge().gotoDetail?.(tile.camId, 'osd');
      return;
    }
    const reloadBtn = ev.target.closest('[data-tile-reload]');
    if (reloadBtn) {
      const i = parseInt(reloadBtn.dataset.tileReload, 10);
      loadGalleryTile(i, galleryTiles[i], true);
      return;
    }
    const errTile = ev.target.closest('.gallery-tile.gallery-tile-error');
    if (errTile && ev.target.closest('.gallery-tile-img-wrap')) {
      const i = parseInt(errTile.dataset.idx, 10);
      loadGalleryTile(i, galleryTiles[i], true);
      return;
    }
    const img = ev.target.closest('.gallery-tile-img-wrap img');
    if (img) {
      const tile = img.closest('.gallery-tile');
      if (tile) openLightbox(parseInt(tile.dataset.idx, 10));
    }
  });

  document.getElementById('gallery-close')?.addEventListener('click', () => closeSheetModal(document.getElementById('gallery-dialog')));
  document.getElementById('lightbox-reload')?.addEventListener('click', () => {
    if (lightboxIdx == null) return;
    loadGalleryTile(lightboxIdx, galleryTiles[lightboxIdx], true);
  });
  document.getElementById('lightbox-close')?.addEventListener('click', () => closeSheetModal(document.getElementById('lightbox-dialog')));

  document.getElementById('sn-qr-close')?.addEventListener('click', () => closeSheetModal(document.getElementById('sn-qr-dialog')));
  document.getElementById('sn-qr-copy')?.addEventListener('click', async () => {
    const sn = document.getElementById('sn-qr-code-text')?.textContent || '';
    if (sn && await copyText(sn)) showToast('Đã sao chép Serial Number.', 'ok');
  });

  const ptzDlg = document.getElementById('quick-ptz-dialog');
  if (ptzDlg) {
    quickPtzLive = createLivePreview({
      img: document.getElementById('quick-ptz-live'),
      video: document.getElementById('quick-ptz-live-video'),
      canvas: document.getElementById('quick-ptz-live-canvas'),
      start: document.getElementById('quick-ptz-live-start'),
      stop: document.getElementById('quick-ptz-live-stop'),
      status: document.getElementById('quick-ptz-live-status'),
    }, () => quickPtzCam ? { id: quickPtzCam.id, channel: defaultChannelForCam(quickPtzCam), vendor: quickPtzCam.vendor } : null);

    document.getElementById('quick-ptz-close')?.addEventListener('click', () => {
      quickPtzLive?.stop();
      closeSheetModal(ptzDlg);
    });
    document.getElementById('quick-ptz-goto-detail')?.addEventListener('click', () => {
      if (!quickPtzCam) return;
      const id = quickPtzCam.id;
      const ch = defaultChannelForCam(quickPtzCam);
      quickPtzLive?.stop();
      closeSheetModal(ptzDlg);
      bridge().setPendingDetailChannel?.(ch);
      bridge().gotoDetail?.(id, 'ptz');
    });

    const pad = document.getElementById('quick-ptz-pad');
    if (pad) {
      pad.addEventListener('pointerdown', ev => {
        const btn = ev.target.closest('[data-ptz]');
        if (!btn) return;
        ev.preventDefault();
        try { btn.setPointerCapture?.(ev.pointerId); } catch (_) {}
        quickPtzActive = btn.dataset.ptz;
        sendQuickPTZ(quickPtzActive, true);
      });
      const stopPad = () => {
        if (!quickPtzActive) return;
        const code = quickPtzActive;
        quickPtzActive = null;
        sendQuickPTZ(code, false);
      };
      pad.addEventListener('pointerup', stopPad);
      pad.addEventListener('pointercancel', stopPad);
    }

    ptzDlg.querySelectorAll('.quick-ptz-controls button[data-ptz]').forEach(btn => {
      if (!btn.closest('#quick-ptz-pad')) wireHoldPTZ(btn, el => el.dataset.ptz);
    });
  }

  window.addEventListener('keydown', ev => {
    if (['INPUT', 'TEXTAREA', 'SELECT'].includes(ev.target.tagName)) return;
    if (!document.getElementById('quick-ptz-dialog')?.open || !quickPtzCam) return;
    const map = { ArrowUp: 'Up', KeyW: 'Up', w: 'Up', W: 'Up', ArrowDown: 'Down', KeyS: 'Down', s: 'Down', S: 'Down', ArrowLeft: 'Left', KeyA: 'Left', a: 'Left', A: 'Left', ArrowRight: 'Right', KeyD: 'Right', d: 'Right', D: 'Right' };
    const code = map[ev.code] || map[ev.key];
    if (code && !ev.repeat) {
      ev.preventDefault();
      quickPtzActive = code;
      sendQuickPTZ(code, true);
    }
  });
  window.addEventListener('keyup', ev => {
    if (['INPUT', 'TEXTAREA', 'SELECT'].includes(ev.target.tagName)) return;
    if (!document.getElementById('quick-ptz-dialog')?.open || !quickPtzCam) return;
    const map = { ArrowUp: 'Up', KeyW: 'Up', w: 'Up', W: 'Up', ArrowDown: 'Down', KeyS: 'Down', s: 'Down', S: 'Down', ArrowLeft: 'Left', KeyA: 'Left', a: 'Left', A: 'Left', ArrowRight: 'Right', KeyD: 'Right', d: 'Right', D: 'Right' };
    const code = map[ev.code] || map[ev.key];
    if (code) {
      quickPtzActive = null;
      sendQuickPTZ(code, false);
    }
  });
}
