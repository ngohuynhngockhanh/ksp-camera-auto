/**
 * Mobile-first Review View (#review):
 * Canvas Touch TimelineScrubber, Fleet-Proxy-safe API calls, cut touch nudges,
 * vendor-gated exports, and 20-minute-capped fastmp4 QR downloads.
 */
import { api } from '../core/api.js';
import { buildApiUrl } from '../core/url.js';
import { escapeHtml, copyText } from '../core/dom.js';
import { showToast } from '../components/toast.js';
import { openSheetModal, closeSheetModal } from '../components/sheet-modal.js';
import { createTimelineScrubber } from '../components/timeline-scrubber.js';

const PREVIEW_LEN = 120, SPLIT5_MIN = 5, SPLIT5_CAP = 288, FAST_CAP_SEC = 1200;
const VENDORS = new Set(['dahua', 'hikvision', 'tiandy', 'raysharp', 'xiongmai', 'tvt', 'seetong', 'uniview', 'tplink', 'onvif']);
const QUICK = [[20, '20 phút'], [60, '1 giờ'], [180, '3 giờ'], [360, '6 giờ'], [720, '12 giờ'], [1440, '24 giờ'], [2880, '48 giờ']];

let scrubber = null, cam = null, inited = false, winStart = null, winEnd = null;
let draggingPlayhead = false, previewBase = null, maxHours = 72, editingCut = false;
let curSpeed = 1, split5Segments = [], expTimer = null;
const recCache = new Map();

const $ = (id) => document.getElementById(id);
const pad = (n) => String(n).padStart(2, '0');
const camKey = (c) => `${c.id}@@${Number(c.reviewChannel || 0)}`;
const chVal = () => parseInt($('rv-channel')?.value, 10) || 0;
const timeoutSec = () => {
  const n = parseInt($('g-timeout')?.value, 10);
  if (n > 0) return n;
  try { return parseInt(localStorage.getItem('kspcam-timeout'), 10) || 30; } catch (_) { return 30; }
};
const parseDev = (s) => new Date(String(s).replace(' ', 'T'));
const fmtLocal = (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
const fmtParam = (d) => `${fmtLocal(d)}:${pad(d.getSeconds())}`;
const fmtClock = (d) => `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
const fmtHM = (d) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;
const playbackUrl = (p, extra = {}) => buildApiUrl('api/playback', { id: p.id, channel: p.channel, start: p.start, end: p.end, ...extra });
const curWinMin = () => (winStart && winEnd ? Math.max(1, Math.round((winEnd - winStart) / 60000)) : 60);
const markerTime = (id) => scrubber.getCustomTime(id);

function hashSelection() {
  const p = (location.hash || '').slice(1).split('/');
  if (p[0] !== 'review' || !p[1]) return null;
  try { return { id: decodeURIComponent(p[1]), channel: Math.max(0, parseInt(p[2], 10) || 0) }; } catch (_) { return null; }
}
const updateSharePath = () => { if (cam) history.replaceState(null, '', `#review/${encodeURIComponent(cam.id)}/${chVal()}`); };
function selectCam(next, chOverride) {
  if (!next || camKey(next) === (cam && camKey(cam))) return;
  cam = next; $('rv-cam').value = camKey(next);
  $('rv-channel').value = chOverride !== undefined ? chOverride : Number(next.reviewChannel || 0);
  updateSharePath(); updateDownloadLabel(); load(1440); refreshDays();
}

export function reviewOnShow() {
  if (!inited) { inited = true; init(); return; }
  const cams = window._rvCams;
  if (!cams) return;
  const shared = hashSelection();
  if (shared) {
    const c = cams.find(x => x.id === shared.id && Number(x.reviewChannel || 0) === shared.channel);
    if (c) selectCam(c, shared.channel);
    return;
  }
  if (window._rvPreselect) {
    const c = cams.find(x => x.id === window._rvPreselect);
    window._rvPreselect = null;
    if (c) selectCam(c);
  }
}

async function init() {
  const adv = $('rv-advanced');
  if (adv && window.innerWidth >= 768) adv.open = true;
  try { const cfg = await api.get('api/config'); if (cfg?.maxReviewHours) maxHours = cfg.maxReviewHours; } catch (_) {}

  const sel = $('rv-cam');
  try {
    const devices = ((await api.get('api/cameras')) || []).filter(c => VENDORS.has(c.vendor));
    const cams = [];
    for (const d of devices) {
      if (!d.isNvr) { cams.push({ ...d, reviewChannel: 0 }); continue; }
      try {
        const res = await api.get('api/nvr/channels', { id: d.id, timeoutSeconds: timeoutSec() });
        const chs = (res?.channels || []).filter(x => x.enable !== false);
        if (chs.length) chs.forEach(x => cams.push({ ...d, reviewChannel: Number(x.channel || 0), reviewLabel: `${d.name || d.host} · Kênh ${Number(x.channel || 0) + 1} · ${x.name || x.address || ''}` }));
        else cams.push({ ...d, reviewChannel: 0 });
      } catch (_) { cams.push({ ...d, reviewChannel: 0 }); }
    }
    if (!cams.length) { sel.innerHTML = '<option>Không có camera hỗ trợ xem lại</option>'; return; }
    sel.innerHTML = cams.map(c => {
      const extra = c.channelName || c.nvrName || '';
      return `<option value="${escapeHtml(camKey(c))}">${escapeHtml(c.reviewLabel || ((c.name || c.host) + (extra ? ' - ' + extra : '')))}</option>`;
    }).join('');
    window._rvCams = cams;
    sel.addEventListener('change', () => selectCam(cams.find(c => camKey(c) === sel.value)));
    const shared = hashSelection();
    cam = (shared && cams.find(c => c.id === shared.id && Number(c.reviewChannel || 0) === shared.channel))
      || (window._rvPreselect && cams.find(c => c.id === window._rvPreselect)) || cams[0];
    window._rvPreselect = null;
    sel.value = camKey(cam); $('rv-channel').value = Number(cam.reviewChannel || 0);
    updateSharePath(); updateDownloadLabel();
  } catch (_) { sel.innerHTML = '<option>Lỗi tải camera</option>'; return; }

  $('rv-quick').innerHTML = QUICK.map(([m, t]) => `<button class="btn btn-sm btn-ghost" type="button" data-min="${m}">${t}</button>`).join('');
  $('rv-quick').querySelectorAll('[data-min]').forEach(b => b.addEventListener('click', () => load(parseInt(b.dataset.min, 10))));
  $('rv-reload').addEventListener('click', () => { load(curWinMin()); refreshDays(); });
  $('rv-channel').addEventListener('change', () => { updateSharePath(); load(curWinMin()); refreshDays(); });
  $('rv-copy-link').addEventListener('click', async () => {
    updateSharePath();
    try { await copyText(location.href); showToast('Đã sao chép link đúng camera/kênh.', 'ok'); }
    catch (_) { showToast('Link camera: ' + location.href, 'ok'); }
  });
  $('rv-load-range').addEventListener('click', loadFormRange);
  $('rv-load-day').addEventListener('click', () => loadDay($('rv-date').value));
  buildTimeline(); wireControls(); load(1440); refreshDays();
}

function buildTimeline() {
  scrubber = createTimelineScrubber($('rv-timeline'), { zoomMin: 10e3, zoomMax: maxHours * 3600e3, height: 160 });
  const now = new Date();
  scrubber.setCustomTime(new Date(now.getTime() - 55 * 60000), 'cutStart');
  scrubber.setCustomTime(new Date(now.getTime() - 50 * 60000), 'cutEnd');
  scrubber.setCustomTime(now, 'playhead');
  scrubber.on('timechange', (p) => { if (p.id === 'playhead') draggingPlayhead = true; clampMarkers(p.id); updateRange(); });
  scrubber.on('timechanged', (p) => { clampMarkers(p.id); updateRange(); if (p.id === 'playhead') { draggingPlayhead = false; loadPreview(markerTime('playhead')); } });
  scrubber.on('click', (p) => { if (p.time) { scrubber.setCustomTime(p.time, 'playhead'); loadPreview(p.time); } });
}

function clampMarkers(moved) {
  if (moved !== 'cutStart' && moved !== 'cutEnd') return;
  const a = markerTime('cutStart'), b = markerTime('cutEnd');
  if (a > b) scrubber.setCustomTime(moved === 'cutStart' ? a : b, moved === 'cutStart' ? 'cutEnd' : 'cutStart');
}

function updateRange() {
  let a = markerTime('cutStart'), b = markerTime('cutEnd');
  if (a > b) [a, b] = [b, a];
  const secs = Math.round((b - a) / 1000);
  $('rv-range').textContent = `${fmtClock(a)} → ${fmtClock(b)} (${secs}s${secs > 3600 ? ' ~' + (secs / 3600).toFixed(1) + 'h' : ''})`;
  if (!editingCut) { $('rv-cut-from').value = fmtParam(a); $('rv-cut-to').value = fmtParam(b); }
  return { start: a, end: b };
}

function applyCutInputs() {
  const s = $('rv-cut-from').value, e = $('rv-cut-to').value;
  if (!s || !e || !scrubber) return;
  let a = new Date(s), b = new Date(e);
  if (Number.isNaN(a.getTime()) || Number.isNaN(b.getTime())) return;
  if (a > b) [a, b] = [b, a];
  scrubber.setCustomTime(a, 'cutStart'); scrubber.setCustomTime(b, 'cutEnd');
  if (winStart && winEnd && (a < winStart || b > winEnd)) {
    const padMs = (b - a) * 0.2 || 60000;
    scrubber.setWindow(new Date(a.getTime() - padMs), new Date(b.getTime() + padMs));
  }
  updateRange();
}

function nudgeCut(target, deltaSec) {
  if (!scrubber) return;
  scrubber.setCustomTime(new Date(markerTime(target).getTime() + deltaSec * 1000), target);
  clampMarkers(target); updateRange();
}

function playClip(start, end) {
  if (!cam) return;
  const v = $('rv-video'); previewBase = start;
  v.src = playbackUrl({ id: cam.id, channel: chVal(), start: fmtParam(start), end: fmtParam(end) });
  v.playbackRate = curSpeed; v.play().catch(() => {});
}
const loadPreview = (at) => { const s = at instanceof Date ? at : new Date(at); playClip(s, new Date(s.getTime() + PREVIEW_LEN * 1000)); };
const load = (min) => { const end = new Date(); loadRange(new Date(end.getTime() - min * 60000), end); };

function buildSplit5() {
  if (!cam || !winStart || !winEnd) return showToast('Chưa tải khoảng thời gian nào.', 'err');
  const segMs = SPLIT5_MIN * 60000, count = Math.ceil((winEnd - winStart) / segMs);
  if (count <= 0) return showToast('Khoảng thời gian không hợp lệ.', 'err');
  if (count > SPLIT5_CAP) return showToast(`Khoảng quá lớn (${count} đoạn). Tối đa ${SPLIT5_CAP * SPLIT5_MIN / 60} giờ.`, 'err');
  split5Segments = Array.from({ length: count }, (_, i) => {
    const s = new Date(winStart.getTime() + i * segMs);
    return { start: s, end: new Date(Math.min(s.getTime() + segMs, winEnd.getTime())) };
  });
  const list = $('rv-split5-list'); list.hidden = false;
  list.innerHTML = split5Segments.map((seg, i) => `<button class="btn btn-sm btn-ghost rv-split5-item" type="button" data-idx="${i}">${fmtHM(seg.start)}–${fmtHM(seg.end)}</button>`).join('');
  list.querySelectorAll('.rv-split5-item').forEach(b => b.addEventListener('click', () => loadSplit5(parseInt(b.dataset.idx, 10))));
  showToast(`Đã chia thành ${count} đoạn 5 phút.`, 'ok');
}

function loadSplit5(i) {
  const seg = split5Segments[i];
  if (!seg || !cam) return;
  document.querySelectorAll('#rv-split5-list .rv-split5-item').forEach((b, idx) => { b.classList.toggle('btn-primary', idx === i); b.classList.toggle('btn-ghost', idx !== i); });
  playClip(seg.start, seg.end); scrubber.setCustomTime(seg.start, 'playhead');
}

const loadDay = (d) => { if (d) { const s = new Date(d + 'T00:00:00'); loadRange(s, new Date(Math.min(s.getTime() + 86400e3, Date.now()))); } };
function loadFormRange() {
  const s = $('rv-from').value, e = $('rv-to').value;
  if (!s || !e) return showToast('Chọn giờ bắt đầu và kết thúc.', 'err');
  const start = new Date(s), end = new Date(e);
  if (!(end > start)) return showToast('Kết thúc phải sau bắt đầu.', 'err');
  if (end - start > maxHours * 3600e3) return showToast(`Khoảng tối đa ${maxHours} giờ.`, 'err');
  loadRange(start, end);
}

async function refreshDays() {
  const el = $('rv-days');
  if (!cam || !el) return;
  const end = new Date(), start = new Date(end.getTime() - maxHours * 3600e3);
  try {
    const res = await api.get('api/recordings', { id: cam.id, channel: chVal(), start: fmtParam(start), end: fmtParam(end), timeoutSeconds: timeoutSec() });
    const days = [...new Set(((res?.recordings) || []).map(r => r.startTime.slice(0, 10)))].sort().reverse();
    el.innerHTML = days.length
      ? 'Ngày có bản ghi: ' + days.map(d => `<button class="btn btn-sm btn-ghost" type="button" data-day="${d}">${d.slice(8, 10)}/${d.slice(5, 7)}</button>`).join(' ')
      : `<span class="muted">Không thấy bản ghi trong ${maxHours}h gần đây.</span>`;
    el.querySelectorAll('[data-day]').forEach(b => b.addEventListener('click', () => loadDay(b.dataset.day)));
  } catch (_) { el.innerHTML = ''; }
}

function renderRecs(recs) {
  scrubber.setSegments(recs.map(r => ({ start: parseDev(r.startTime), end: parseDev(r.endTime), isEvent: !!(r.events?.length) })));
  updateRange();
  $('rv-msg').textContent = recs.length ? `${recs.length} đoạn ghi.` : 'Không có bản ghi trong khoảng này.';
  $('rv-msg').className = recs.length ? 'msg ok' : 'msg';
}

async function loadRange(start, end) {
  if (!cam || !scrubber) return;
  winStart = start; winEnd = end; split5Segments = [];
  const s5 = $('rv-split5-list'); if (s5) { s5.hidden = true; s5.innerHTML = ''; }
  $('rv-from').value = fmtLocal(start); $('rv-to').value = fmtLocal(end);
  scrubber.setWindow(start, end);
  const cutLen = Math.min(5 * 60000, (end - start) * 0.1), cutFrom = new Date(start.getTime() + (end - start) * 0.1);
  scrubber.setCustomTime(cutFrom, 'cutStart'); scrubber.setCustomTime(new Date(cutFrom.getTime() + cutLen), 'cutEnd'); scrubber.setCustomTime(start, 'playhead');
  updateRange();
  const ch = chVal(), key = `${cam.id}|${ch}|${fmtParam(start)}|${fmtParam(end)}`;
  if (recCache.has(key)) renderRecs(recCache.get(key));
  else { scrubber.setSegments([]); $('rv-msg').textContent = 'Đang tải danh sách bản ghi…'; $('rv-msg').className = 'msg'; }
  $('rv-timeline').classList.toggle('rv-loading', !recCache.has(key));
  try {
    const res = await api.get('api/recordings', { id: cam.id, channel: ch, start: fmtParam(start), end: fmtParam(end), timeoutSeconds: 15 });
    const recs = res?.recordings || [];
    recCache.set(key, recs);
    if (winStart === start && winEnd === end) renderRecs(recs);
  } catch (e) {
    if (!recCache.has(key)) { $('rv-msg').textContent = 'Lỗi: ' + e.message; $('rv-msg').className = 'msg err'; }
  } finally { $('rv-timeline').classList.remove('rv-loading'); }
}

const cutParams = () => { const { start, end } = updateRange(); return { id: cam.id, channel: chVal(), start: fmtParam(start), end: fmtParam(end), startDate: start, endDate: end }; };
const recordingVendor = () => (!cam ? '' : (cam.nvrId ? ((window._rvCams || []).find(c => c.id === cam.nvrId)?.vendor || '') : cam.vendor));
function updateDownloadLabel() {
  const btn = $('rv-download-dav');
  if (!btn || !cam) return;
  const label = { dahua: 'Tải .dav (gốc)', hikvision: 'Tải gốc IMKH (chỉ VLC, không phát trên ĐT/trình duyệt)' }[recordingVendor()];
  btn.hidden = !label; if (label) btn.textContent = label;
}

function wireControls() {
  const v = $('rv-video');
  v.addEventListener('error', () => { if (v.error?.code === 4 && $('rv-hevc-hint')) $('rv-hevc-hint').hidden = false; });
  ['loadeddata', 'playing'].forEach(ev => v.addEventListener(ev, () => { if ($('rv-hevc-hint')) $('rv-hevc-hint').hidden = true; }));
  $('rv-play').addEventListener('click', () => loadPreview(markerTime('playhead')));
  document.querySelectorAll('#view-review [data-seek]').forEach(b => b.addEventListener('click', () => { v.currentTime = Math.max(0, v.currentTime + parseFloat(b.dataset.seek)); }));
  $('rv-speed').addEventListener('change', (ev) => { curSpeed = parseFloat(ev.target.value) || 1; v.playbackRate = curSpeed; });
  v.addEventListener('timeupdate', () => { if (!draggingPlayhead && previewBase) scrubber.setCustomTime(new Date(previewBase.getTime() + v.currentTime * 1000), 'playhead'); });
  v.addEventListener('ended', () => { if ($('rv-auto').checked && previewBase) loadPreview(new Date(previewBase.getTime() + PREVIEW_LEN * 1000)); });
  ['rv-cut-from', 'rv-cut-to'].forEach(id => {
    const el = $(id);
    el.addEventListener('focus', () => { editingCut = true; });
    el.addEventListener('blur', () => { editingCut = false; });
    el.addEventListener('change', () => { editingCut = false; applyCutInputs(); });
  });
  document.querySelectorAll('#view-review [data-nudge-target]').forEach(b => b.addEventListener('click', () => nudgeCut(b.dataset.nudgeTarget, parseFloat(b.dataset.nudgeSec))));
  $('rv-download').addEventListener('click', () => download('fastmp4'));
  $('rv-download-dav').addEventListener('click', () => download('native'));
  $('rv-split5-btn').addEventListener('click', buildSplit5);
  $('rv-qr').addEventListener('click', showQR);
  $('rv-qr-close').addEventListener('click', () => closeSheetModal($('rv-qr-modal')));
}

function download(format) {
  if (!cam) return;
  const p = cutParams(), rangeSec = (p.endDate - p.startDate) / 1000, rv = recordingVendor();
  if (rangeSec <= 0) return showToast('Chọn đoạn cắt hợp lệ.', 'err');
  if ((format === 'fastmp4' || (format === 'native' && rv === 'tiandy')) && rangeSec > FAST_CAP_SEC)
    return showToast('Tải nhanh tối đa 20 phút mỗi lần — kéo 2 vạch Đầu/Cuối lại gần nhau (tốt nhất 5 phút mỗi clip).', 'err');
  const extra = { format, download: 1 };
  let msg = 'Đang tải… (đoạn dài có thể mất chút thời gian)';
  if (format === 'fastmp4') {
    extra.job = 'j' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    trackExport(extra.job, rangeSec);
    msg = `Đang chuẩn bị clip ${Math.max(1, Math.round(rangeSec / 60))} phút — theo dõi thanh tiến độ bên dưới.`;
  } else if (format === 'native') {
    msg = rv === 'hikvision' ? 'Đang tải bản gốc IMKH (chỉ mở bằng VLC trên máy tính).' : 'Đang tải .dav gốc…';
  }
  window.location.href = playbackUrl(p, extra);
  showToast(msg, 'ok');
}

function trackExport(jobId, rangeSec) {
  const wrap = $('rv-prog'), bar = $('rv-prog-bar'), txt = $('rv-prog-txt');
  const btns = [$('rv-download'), $('rv-download-dav')].filter(Boolean);
  if (!wrap || !bar || !txt) return;
  btns.forEach(b => { b.disabled = true; }); wrap.hidden = false;
  const setPct = (pct) => { bar.style.transform = `scaleX(${Math.max(0, Math.min(100, pct)) / 100})`; };
  setPct(2); txt.textContent = 'Đang kết nối đầu ghi…';
  if (expTimer) clearInterval(expTimer);
  let misses = 0; const t0 = Date.now(), expectSec = Math.max(30, rangeSec / 10 + 25);
  const finish = (m, isErr) => { clearInterval(expTimer); expTimer = null; wrap.hidden = true; btns.forEach(b => { b.disabled = false; }); if (m) showToast(m, isErr ? 'err' : 'ok'); };
  expTimer = setInterval(async () => {
    let st;
    try { st = await api.get('api/export-progress', { job: jobId }); misses = 0; } catch (_) { if (++misses >= 8) finish(null); return; }
    if (st.phase === 'error') return finish('Lỗi tải: ' + (st.error || 'không rõ'), true);
    if (st.phase === 'done') { setPct(100); txt.textContent = 'Xong!'; return setTimeout(() => finish('Clip đã tải xong.'), 1200); }
    if (st.phase === 'concat') { setPct(92); txt.textContent = 'Đang ghép file…'; return; }
    if (st.phase === 'send') { setPct(96); txt.textContent = 'Đang gửi về trình duyệt…'; return; }
    if (st.total > 0) {
      const pct = Math.round(Math.max((st.done / st.total) * 90, Math.min(85, ((Date.now() - t0) / 1000 / expectSec) * 90)));
      setPct(Math.max(2, pct)); txt.textContent = `Đang lấy dữ liệu từ đầu ghi… ${st.done}/${st.total} đoạn (${pct}%)`;
    }
  }, 1000);
}

async function showQR() {
  if (!cam) return;
  const p = cutParams(), rangeSec = (p.endDate - p.startDate) / 1000;
  if (rangeSec <= 0) return showToast('Chọn đoạn cắt hợp lệ.', 'err');
  if (rangeSec > FAST_CAP_SEC) return showToast('QR tải nhanh tối đa 20 phút mỗi lần — hãy thu ngắn đoạn cắt.', 'err');
  try {
    const q = { id: p.id, channel: p.channel, start: p.start, end: p.end, format: 'fastmp4', download: 1 };
    const tok = await api.get('api/playback-token', q);
    const url = buildApiUrl('api/playback', { ...q, exp: tok.exp, token: tok.token });
    const box = $('rv-qr-canvas'); box.innerHTML = '';
    openSheetModal($('rv-qr-modal'), { size: 'sm' });
    try { new window.QRCode(box, { text: url, width: 220, height: 220, correctLevel: window.QRCode.CorrectLevel.L }); }
    catch (_) { box.innerHTML = '<p class="msg err">Link quá dài cho QR.</p>'; }
    const link = $('rv-qr-link'); if (link) { link.href = url; link.textContent = 'Hoặc bấm vào đây để tải trên máy này'; }
  } catch (e) { showToast('Lỗi tạo QR: ' + e.message, 'err'); }
}
