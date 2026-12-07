/**
 * Camera Detail — Video (#ce-panel-video) & Audio (#ce-panel-audio) tabs.
 * Reads via POST api/probe (+ api/fps-capability) and writes via runDeviceJob('api/apply').
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml } from '../../core/dom.js';
import { runDeviceJob } from '../cameras-results.js';
import { isDegradedErr, isAuthorityErr, degradedBannerHtml } from '../../core/vendors.js';

const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);

const STREAM_LABELS = { 0: 'Chính (main)', 1: 'Phụ 1 (sub)', 2: 'Phụ 2 (sub2)' };
const CODECS = ['H.265', 'H.264', 'H.264H', 'H.264B', 'MJPG'];

let ctx = null;
let fpsCapTimer = null;

function setMsg(id, text, cls) {
  const el = $(id);
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

async function refreshFpsCapability(tile, fs, stream) {
  const input = fs.querySelector('.cv-fps');
  const hint = fs.querySelector('.cv-fps-hint');
  if (!input || !hint) return;
  const body = {
    id: tile.camId, channel: tile.channel, stream,
    width: parseInt(fs.querySelector('.cv-w').value, 10) || 0,
    height: parseInt(fs.querySelector('.cv-h').value, 10) || 0,
    codec: fs.querySelector('.cv-codec').value,
    timeoutSeconds: store.timeoutSec(),
  };
  try {
    const cap = await api.post('api/fps-capability', body);
    if (!ctx || ctx.tile !== tile || !fs.isConnected) return;
    const max = parseInt(cap.maxFps, 10) || Math.max(parseInt(input.value, 10) || 0, 20);
    input.max = max;
    if ((parseInt(input.value, 10) || 0) > max) input.value = max;
    hint.textContent = `Tối đa ${max} FPS${cap.source === 'fallback' ? ' (fallback)' : ''}`;
  } catch (_) {
    if (!fs.isConnected) return;
    const fallback = Math.max(parseInt(input.value, 10) || 0, 20);
    input.max = fallback;
    hint.textContent = `Tối đa ${fallback} FPS (fallback)`;
  }
}

async function saveVideoStream(tile, stream, btn) {
  const fs = $('ce-vid-body')?.querySelector(`.ce-vid-stream[data-stream="${stream}"]`);
  if (!fs) return;
  const profile = {
    setResolution: true,
    width: parseInt(fs.querySelector('.cv-w').value, 10) || 0,
    height: parseInt(fs.querySelector('.cv-h').value, 10) || 0,
    setCodec: true,
    codec: fs.querySelector('.cv-codec').value,
    codecProfile: '',
    setFps: true,
    fps: parseInt(fs.querySelector('.cv-fps').value, 10) || 0,
    setBitrate: true,
    bitrate: parseInt(fs.querySelector('.cv-br').value, 10) || 0,
    bitrateMode: fs.querySelector('.cv-brmode').value,
    setGop: true,
    gop: parseInt(fs.querySelector('.cv-gop').value, 10) || 0,
    setSmartCodec: true,
    smartCodec: fs.querySelector('.cv-smart').checked,
    streams: [stream],
    channels: [tile.channel],
  };
  btn.disabled = true;
  setMsg('ce-vid-msg', 'Đang lưu...');
  try {
    const res = await runDeviceJob({
      path: 'api/apply',
      title: `Lưu Video K${tile.channel + 1}`,
      total: 1,
      openSheet: false,
      body: { deviceIds: [tile.camId], profile, timeoutSeconds: store.timeoutSec() },
    });
    const r = res && res[0];
    const bad = r && r.steps ? r.steps.filter(s => !s.ok) : [];
    if (r && r.ok && !bad.length) {
      setMsg('ce-vid-msg', `Đã lưu stream ${stream}.`, 'ok');
      await loadVideo(tile);
    } else {
      const detail = bad.map(s => s.step + (s.err ? ` (${s.err})` : '')).join('; ') || (r && r.err) || 'không rõ';
      setMsg('ce-vid-msg', 'Một số bước lỗi: ' + detail, 'err');
    }
  } catch (e) {
    setMsg('ce-vid-msg', 'Lỗi: ' + e.message, 'err');
  } finally {
    btn.disabled = false;
  }
}

export async function loadVideo(tile) {
  const body = $('ce-vid-body');
  if (!tile || !body) return;
  body.innerHTML = '<span class="spinner"></span>';
  setMsg('ce-vid-msg', '');
  try {
    const raw = await api.post('api/probe', { id: tile.camId, timeoutSeconds: store.timeoutSec() });
    if (!ctx || ctx.tile !== tile) return;
    const infos = bridge().rememberProbeResult?.(tile.camId, raw) || (Array.isArray(raw) ? raw : (raw?.streams || []));
    let mine = infos.filter(s => s.channel === tile.channel + 1);
    if (!mine.length && tile.channel === 0) {
      mine = infos.filter(s => s.channel === 0);
    }
    if (!mine.length) {
      body.innerHTML = '<p class="muted">Không đọc được thông số video cho kênh này.</p>';
      return;
    }
    body.innerHTML = mine.map(s => {
      const st = s.stream;
      const codecList = s.compression && !CODECS.includes(s.compression) ? [s.compression, ...CODECS] : CODECS;
      return `<fieldset class="ce-vid-stream" data-stream="${st}">
        <legend>${escapeHtml(STREAM_LABELS[st] || ('Stream ' + st))}</legend>
        <div class="row">
          <div class="field field-sm"><label>Rộng</label><input type="number" class="cv-w"></div>
          <div class="field field-sm"><label>Cao</label><input type="number" class="cv-h"></div>
          <div class="field field-sm"><label>Codec</label><select class="cv-codec">${codecList.map(c => `<option>${escapeHtml(c)}</option>`).join('')}</select></div>
          <div class="field field-sm"><label>FPS</label><input type="number" class="cv-fps" min="1" step="1"><span class="muted cv-fps-hint"></span></div>
        </div>
        <div class="row">
          <div class="field field-sm"><label>Bitrate (Kbps)</label><input type="number" class="cv-br"></div>
          <div class="field field-sm"><label>Kiểu</label><select class="cv-brmode"><option value="">(giữ)</option><option>CBR</option><option>VBR</option></select></div>
          <div class="field field-sm"><label>GOP (I-frame)</label><input type="number" class="cv-gop"></div>
        </div>
        <label class="checkbox-row"><input type="checkbox" class="cv-smart"> Smart Codec (H.26x+)</label>
        <button class="btn btn-primary" type="button" data-save-stream="${st}">Lưu stream này</button>
      </fieldset>`;
    }).join('');
    mine.forEach(s => {
      const fs = body.querySelector(`.ce-vid-stream[data-stream="${s.stream}"]`);
      if (!fs) return;
      fs.querySelector('.cv-w').value = s.width || '';
      fs.querySelector('.cv-h').value = s.height || '';
      fs.querySelector('.cv-codec').value = s.compression || 'H.265';
      fs.querySelector('.cv-fps').value = s.fps || 20;
      fs.querySelector('.cv-br').value = s.bitrateKbps || '';
      fs.querySelector('.cv-brmode').value = s.bitrateMode || '';
      fs.querySelector('.cv-gop').value = s.gop || '';
      fs.querySelector('.cv-smart').checked = !!s.smartCodec;
      refreshFpsCapability(tile, fs, s.stream);
      fs.querySelectorAll('.cv-w,.cv-h,.cv-codec').forEach(el => el.addEventListener('change', () => {
        clearTimeout(fpsCapTimer);
        fpsCapTimer = setTimeout(() => refreshFpsCapability(tile, fs, s.stream), 250);
      }));
    });
    body.querySelectorAll('[data-save-stream]').forEach(btn =>
      btn.addEventListener('click', () => saveVideoStream(tile, parseInt(btn.dataset.saveStream, 10), btn)));
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    if (isDegradedErr(e)) {
      body.innerHTML = degradedBannerHtml('Cấu hình Video', isAuthorityErr(e) ? 'authority' : 'unsupported', 'video-degraded-notice');
      setMsg('ce-vid-msg', '');
    } else {
      body.innerHTML = '';
      setMsg('ce-vid-msg', 'Lỗi: ' + e.message, 'err');
    }
  }
}

export async function loadAudio(tile) {
  const body = $('ce-aud-body');
  if (!tile || !body) return;
  body.innerHTML = '<span class="spinner"></span>';
  setMsg('ce-aud-msg', '');
  try {
    const raw = await api.post('api/probe', { id: tile.camId, timeoutSeconds: store.timeoutSec() });
    if (!ctx || ctx.tile !== tile) return;
    const infos = bridge().rememberProbeResult?.(tile.camId, raw) || (Array.isArray(raw) ? raw : (raw?.streams || []));
    const mine = infos.filter(s => s.channel === tile.channel + 1);
    if (!mine.length) {
      body.innerHTML = '<p class="muted">Không đọc được thông số âm thanh.</p>';
      return;
    }
    body.innerHTML = `<table class="mini-table"><thead><tr><th>Stream</th><th>Codec</th><th>Bật</th></tr></thead><tbody>${
      mine.map(s => `<tr><td>${escapeHtml(STREAM_LABELS[s.stream] || String(s.stream))}</td><td>${escapeHtml(s.audioCodec || '—')}</td><td>${s.audioEnable ? '✓' : '—'}</td></tr>`).join('')
    }</tbody></table>
    <p class="muted section-gap">Bật âm thanh AAC cho stream chính (chuẩn, iPhone/Android nghe được).</p>
    <button class="btn btn-primary" type="button" id="ce-aud-aac">Bật audio AAC (stream chính)</button>`;
    $('ce-aud-aac')?.addEventListener('click', async ev => {
      const btn = ev.currentTarget;
      btn.disabled = true;
      setMsg('ce-aud-msg', 'Đang bật...');
      try {
        const res = await runDeviceJob({
          path: 'api/apply',
          title: `Bật AAC K${tile.channel + 1}`,
          total: 1,
          openSheet: false,
          body: {
            deviceIds: [tile.camId],
            profile: { setAudioAAC: true, streams: [0], channels: [tile.channel] },
            timeoutSeconds: store.timeoutSec(),
          },
        });
        const r = res && res[0];
        if (r && r.ok) {
          setMsg('ce-aud-msg', 'Đã bật AAC.', 'ok');
          loadAudio(tile);
        } else {
          setMsg('ce-aud-msg', 'Lỗi: ' + ((r && r.err) || 'không rõ'), 'err');
        }
      } catch (e) {
        setMsg('ce-aud-msg', 'Lỗi: ' + e.message, 'err');
      } finally {
        btn.disabled = false;
      }
    });
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    if (isDegradedErr(e)) {
      body.innerHTML = degradedBannerHtml('Âm thanh', isAuthorityErr(e) ? 'authority' : 'unsupported', 'audio-degraded-notice');
      setMsg('ce-aud-msg', '');
    } else {
      body.innerHTML = '';
      setMsg('ce-aud-msg', 'Lỗi: ' + e.message, 'err');
    }
  }
}

export function reset() {
  clearTimeout(fpsCapTimer);
  fpsCapTimer = null;
  setMsg('ce-vid-msg', '');
  setMsg('ce-aud-msg', '');
  if ($('ce-vid-body')) $('ce-vid-body').innerHTML = '';
  if ($('ce-aud-body')) $('ce-aud-body').innerHTML = '';
}

export function init(detailCtx) {
  ctx = detailCtx;
}
