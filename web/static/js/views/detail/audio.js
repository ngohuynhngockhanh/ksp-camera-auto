/**
 * Camera Detail — Âm thanh tab (#ce-panel-audio):
 * - Hikvision / EZVIZ (Port 8000): Full iVMS-4200 Audio & Alarm Sound editor
 *   via GET/POST api/audio (main/sub stream audio + codec, mic input/volume/noise
 *   filter, speaker volume, two-way talk codec, EZVIZ alarm sound mode).
 * - Dahua / KBVision / Raysharp: Preserves existing probe table + 1-click AAC
 *   enable flow via api/probe & runDeviceJob('api/apply').
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { runDeviceJob } from '../cameras-results.js';

const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);

const STREAM_LABELS = { 0: 'Chính (main)', 1: 'Phụ 1 (sub)', 2: 'Phụ 2 (sub2)' };
const DEFAULT_AUDIO_CODECS = ['AAC', 'G.711U', 'G.711A'];
const MIC_INPUT_OPTIONS = [
  [0, 'Mic tích hợp (Mic-In)'],
  [1, 'Đường vào ngoài (Line-In)'],
];
const ALARM_SOUND_MODES = [
  { value: 0, icon: '🔔', label: 'Tiếng bíp', sub: 'Chế độ 0' },
  { value: 1, icon: '🚨', label: 'Còi hú', sub: 'Chế độ 1' },
  { value: 2, icon: '🔇', label: 'Im lặng', sub: 'Chế độ 2' },
];

let ctx = null;
let hikState = null;
let selectedAlarmMode = null;

function setMsg(text, cls) {
  const el = $('ce-aud-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function isHikvision() {
  const v = (ctx?.cam?.()?.vendor || '').toLowerCase();
  return v === 'hikvision' || v === 'ezviz';
}

function clampInt(v, min, max, fallback = min) {
  const n = parseInt(v, 10);
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

function buildCodecOptions(codecs, current) {
  const list = Array.isArray(codecs) && codecs.length ? [...codecs] : [...DEFAULT_AUDIO_CODECS];
  const cur = current ? String(current) : '';
  if (cur && !list.includes(cur)) list.push(cur);
  return list
    .map(c => `<option value="${escapeHtml(c)}" ${c === cur ? 'selected' : ''}>${escapeHtml(c)}</option>`)
    .join('');
}

function buildMicInputOptions(current) {
  const cur = Number.isFinite(Number(current)) ? Number(current) : 0;
  const opts = [...MIC_INPUT_OPTIONS];
  if (!opts.some(([v]) => v === cur)) opts.push([cur, `Khác (${cur})`]);
  return opts
    .map(([v, label]) => `<option value="${v}" ${v === cur ? 'selected' : ''}>${escapeHtml(label)}</option>`)
    .join('');
}

function syncAlarmButtons(root) {
  if (!root) return;
  root.querySelectorAll('.alarm-sound-btn[data-alarm-mode]').forEach(btn => {
    const mode = parseInt(btn.dataset.alarmMode, 10);
    const active = selectedAlarmMode !== null && mode === selectedAlarmMode;
    btn.classList.toggle('is-active', active);
    btn.setAttribute('aria-pressed', active ? 'true' : 'false');
  });
}

function syncStreamCodecDimming(root) {
  if (!root) return;
  const mainOn = !!$('aud-main-enable')?.checked;
  const subOn = !!$('aud-sub-enable')?.checked;
  root.querySelector('[data-aud-dep="main"]')?.classList.toggle('is-dimmed', !mainOn);
  root.querySelector('[data-aud-dep="sub"]')?.classList.toggle('is-dimmed', !subOn);
}

function renderHikAudio(tile, data) {
  const body = $('ce-aud-body');
  if (!body) return;

  hikState = {
    mainAudioEnabled: !!data.mainAudioEnabled,
    mainAudioCodec: data.mainAudioCodec || 'AAC',
    subAudioEnabled: !!data.subAudioEnabled,
    subAudioCodec: data.subAudioCodec || 'AAC',
    micInputType: clampInt(data.micInputType, 0, 255, 0),
    micVolume: clampInt(data.micVolume, 0, 100, 50),
    noiseFilter: !!data.noiseFilter,
    speakerVolume: clampInt(data.speakerVolume, 0, 100, 50),
    talkCodec: data.talkCodec || 'G.711U',
    alarmSoundMode: (data.alarmSoundMode === 0 || data.alarmSoundMode === 1 || data.alarmSoundMode === 2)
      ? Number(data.alarmSoundMode)
      : null,
    supportedAudioCodecs: Array.isArray(data.supportedAudioCodecs) && data.supportedAudioCodecs.length
      ? data.supportedAudioCodecs
      : DEFAULT_AUDIO_CODECS,
  };
  selectedAlarmMode = hikState.alarmSoundMode;

  const alarmModeText = ALARM_SOUND_MODES.find(m => m.value === selectedAlarmMode)?.label || 'Chưa rõ';

  body.innerHTML = `
    <section class="pf-group" data-testid="hik-audio-streams">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Âm thanh luồng video</h4>
        <span class="pf-group-badge">Kênh K${tile.channel + 1}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row">
          <label class="pf-toggle-row" for="aud-main-enable">
            <input type="checkbox" id="aud-main-enable" data-testid="aud-main-enable" ${hikState.mainAudioEnabled ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật âm thanh luồng chính (Main)</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-aud-dep="main">
          <label for="aud-main-codec">Codec luồng chính</label>
          <select id="aud-main-codec" data-testid="aud-main-codec">
            ${buildCodecOptions(hikState.supportedAudioCodecs, hikState.mainAudioCodec)}
          </select>
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="aud-sub-enable">
            <input type="checkbox" id="aud-sub-enable" data-testid="aud-sub-enable" ${hikState.subAudioEnabled ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật âm thanh luồng phụ (Sub)</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-aud-dep="sub">
          <label for="aud-sub-codec">Codec luồng phụ</label>
          <select id="aud-sub-codec" data-testid="aud-sub-codec">
            ${buildCodecOptions(hikState.supportedAudioCodecs, hikState.subAudioCodec)}
          </select>
        </div>
      </div>
    </section>

    <section class="pf-group" data-testid="hik-audio-mic">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Micro &amp; Lọc ồn</h4>
        <span class="pf-group-badge">Audio In</span>
      </header>
      <div class="pf-group-body">
        <div class="field field-sm pf-row">
          <label for="aud-mic-input">Nguồn vào Micro</label>
          <select id="aud-mic-input" data-testid="aud-mic-input">
            ${buildMicInputOptions(hikState.micInputType)}
          </select>
        </div>
        <div class="pf-row">
          <label class="pf-toggle-row" for="aud-noise-filter">
            <input type="checkbox" id="aud-noise-filter" data-testid="aud-noise-filter" ${hikState.noiseFilter ? 'checked' : ''}>
            <span class="pf-toggle-label">Lọc nhiễu môi trường</span>
          </label>
        </div>
        <div class="field field-sm pf-row pf-row-wide">
          <label for="aud-mic-vol">Âm lượng Mic (0–100)</label>
          <div class="range-row">
            <input type="range" id="aud-mic-vol" data-testid="aud-mic-vol" min="0" max="100" value="${hikState.micVolume}">
            <output class="pf-range-out" id="aud-mic-vol-out" for="aud-mic-vol">${hikState.micVolume}</output>
          </div>
        </div>
      </div>
    </section>

    <section class="pf-group" data-testid="hik-audio-speaker">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Loa &amp; Đàm thoại 2 chiều</h4>
        <span class="pf-group-badge">Audio Out / Talk</span>
      </header>
      <div class="pf-group-body">
        <div class="field field-sm pf-row pf-row-wide">
          <label for="aud-spk-vol">Âm lượng Loa (0–100)</label>
          <div class="range-row">
            <input type="range" id="aud-spk-vol" data-testid="aud-spk-vol" min="0" max="100" value="${hikState.speakerVolume}">
            <output class="pf-range-out" id="aud-spk-vol-out" for="aud-spk-vol">${hikState.speakerVolume}</output>
          </div>
        </div>
        <div class="field field-sm pf-row">
          <label for="aud-talk-codec">Codec đàm thoại 2 chiều</label>
          <select id="aud-talk-codec" data-testid="aud-talk-codec">
            ${buildCodecOptions(hikState.supportedAudioCodecs, hikState.talkCodec)}
          </select>
        </div>
      </div>
    </section>

    <section class="pf-group" data-testid="hik-audio-alarm">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Âm thanh cảnh báo EZVIZ</h4>
        <span class="pf-group-badge" id="aud-alarm-badge">${escapeHtml(alarmModeText)}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row pf-row-wide">
          <div class="alarm-sound-group" role="group" aria-label="Chế độ âm thanh cảnh báo EZVIZ">
            ${ALARM_SOUND_MODES.map(m => `
              <button type="button"
                class="alarm-sound-btn ${selectedAlarmMode === m.value ? 'is-active' : ''}"
                data-alarm-mode="${m.value}"
                data-testid="aud-alarm-mode-${m.value}"
                aria-pressed="${selectedAlarmMode === m.value ? 'true' : 'false'}">
                <span aria-hidden="true">${m.icon}</span>
                <span>${escapeHtml(m.label)} (${m.value})</span>
              </button>
            `).join('')}
          </div>
          <p class="muted" style="margin-top:6px;font-size:0.78rem">Chọn <b>Im lặng (2)</b> để tắt tiếng bíp/còi hú phát ra từ loa camera khi có cảnh báo.</p>
        </div>
      </div>
    </section>

    <div class="sticky-actionbar">
      <button class="btn btn-primary" type="button" id="ce-aud-save" data-testid="detail-save-audio">Lưu cấu hình âm thanh</button>
      <button class="btn btn-secondary" type="button" id="ce-aud-reload">Đọc lại</button>
    </div>
  `;

  syncStreamCodecDimming(body);
  syncAlarmButtons(body);

  body.querySelector('#aud-mic-vol')?.addEventListener('input', ev => {
    const out = $('aud-mic-vol-out');
    if (out) out.textContent = ev.currentTarget.value;
  });
  body.querySelector('#aud-spk-vol')?.addEventListener('input', ev => {
    const out = $('aud-spk-vol-out');
    if (out) out.textContent = ev.currentTarget.value;
  });
  body.querySelector('#aud-main-enable')?.addEventListener('change', () => syncStreamCodecDimming(body));
  body.querySelector('#aud-sub-enable')?.addEventListener('change', () => syncStreamCodecDimming(body));

  body.querySelectorAll('.alarm-sound-btn[data-alarm-mode]').forEach(btn => {
    btn.addEventListener('click', () => {
      selectedAlarmMode = parseInt(btn.dataset.alarmMode, 10);
      syncAlarmButtons(body);
      const badge = $('aud-alarm-badge');
      const m = ALARM_SOUND_MODES.find(x => x.value === selectedAlarmMode);
      if (badge && m) badge.textContent = m.label;
    });
  });

  body.querySelector('#ce-aud-save')?.addEventListener('click', () => onSaveHikAudio(tile));
  body.querySelector('#ce-aud-reload')?.addEventListener('click', () => load(tile));
}

function collectHikAudioDelta() {
  if (!hikState) return {};
  const delta = {};
  const mainAudioEnabled = !!$('aud-main-enable')?.checked;
  const mainAudioCodec = $('aud-main-codec')?.value || hikState.mainAudioCodec;
  const subAudioEnabled = !!$('aud-sub-enable')?.checked;
  const subAudioCodec = $('aud-sub-codec')?.value || hikState.subAudioCodec;
  const micInputType = clampInt($('aud-mic-input')?.value, 0, 255, hikState.micInputType);
  const micVolume = clampInt($('aud-mic-vol')?.value, 0, 100, hikState.micVolume);
  const noiseFilter = !!$('aud-noise-filter')?.checked;
  const speakerVolume = clampInt($('aud-spk-vol')?.value, 0, 100, hikState.speakerVolume);
  const talkCodec = $('aud-talk-codec')?.value || hikState.talkCodec;

  if (mainAudioEnabled !== hikState.mainAudioEnabled) delta.mainAudioEnabled = mainAudioEnabled;
  if (mainAudioCodec !== hikState.mainAudioCodec) delta.mainAudioCodec = mainAudioCodec;
  if (subAudioEnabled !== hikState.subAudioEnabled) delta.subAudioEnabled = subAudioEnabled;
  if (subAudioCodec !== hikState.subAudioCodec) delta.subAudioCodec = subAudioCodec;
  if (micInputType !== hikState.micInputType) delta.micInputType = micInputType;
  if (micVolume !== hikState.micVolume) delta.micVolume = micVolume;
  if (noiseFilter !== hikState.noiseFilter) delta.noiseFilter = noiseFilter;
  if (speakerVolume !== hikState.speakerVolume) delta.speakerVolume = speakerVolume;
  if (talkCodec !== hikState.talkCodec) delta.talkCodec = talkCodec;
  if (selectedAlarmMode !== null && selectedAlarmMode !== hikState.alarmSoundMode) {
    delta.alarmSoundMode = selectedAlarmMode;
  }
  return delta;
}

async function onSaveHikAudio(tile) {
  if (!ctx || ctx.tile !== tile || !hikState) return;
  const delta = collectHikAudioDelta();
  if (!Object.keys(delta).length) {
    setMsg('Không có thay đổi âm thanh nào để lưu.', 'info');
    return;
  }
  const btn = $('ce-aud-save');
  setBusy(btn, true, 'Đang lưu...');
  setMsg('');
  try {
    const res = await api.post('api/audio', {
      id: tile.camId,
      channel: tile.channel,
      timeoutSeconds: store.timeoutSec(),
      ...delta,
    });
    if (!ctx || ctx.tile !== tile) return;
    const cache = bridge().getProbeCache?.();
    if (cache) delete cache[tile.camId];

    if (res && res.audio) {
      renderHikAudio(tile, res.audio);
      const a = res.audio;
      const alarmLabel = ALARM_SOUND_MODES.find(m => m.value === a.alarmSoundMode)?.label;
      const summary = [
        `Main: ${a.mainAudioEnabled ? a.mainAudioCodec : 'Tắt'}`,
        `Mic: ${a.micVolume ?? '—'}%`,
        `Loa: ${a.speakerVolume ?? '—'}%`,
        alarmLabel ? `Cảnh báo: ${alarmLabel}` : null,
      ].filter(Boolean).join(' · ');
      setMsg(`Đã lưu & xác nhận từ camera (${summary}).`, 'ok');
    } else {
      setMsg('Đã lưu cấu hình âm thanh.', 'ok');
      await load(tile);
    }
    showToast('Đã lưu cấu hình âm thanh.', 'ok');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setMsg('Lỗi lưu âm thanh: ' + e.message, 'err');
    showToast('Lỗi lưu âm thanh: ' + e.message, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

async function loadLegacyAudio(tile, fallbackNote = '') {
  const body = $('ce-aud-body');
  if (!tile || !body) return;
  const raw = await api.post('api/probe', { id: tile.camId, timeoutSeconds: store.timeoutSec() });
  if (!ctx || ctx.tile !== tile) return;
  const infos = bridge().rememberProbeResult?.(tile.camId, raw) || (Array.isArray(raw) ? raw : (raw?.streams || []));
  const mine = infos.filter(s => s.channel === tile.channel + 1);
  if (!mine.length) {
    body.innerHTML = '<p class="muted">Không đọc được thông số âm thanh.</p>';
    return;
  }
  const noteHtml = fallbackNote ? `<p class="muted" style="margin-bottom:8px">${escapeHtml(fallbackNote)}</p>` : '';
  body.innerHTML = `${noteHtml}<div class="table-wrap"><table class="mini-table"><thead><tr><th>Stream</th><th>Codec</th><th>Bật</th></tr></thead><tbody>${
    mine.map(s => `<tr><td>${escapeHtml(STREAM_LABELS[s.stream] || String(s.stream))}</td><td>${escapeHtml(s.audioCodec || '—')}</td><td>${s.audioEnable ? '✓' : '—'}</td></tr>`).join('')
  }</tbody></table></div>
  <p class="muted section-gap">Bật âm thanh AAC cho stream chính (chuẩn, iPhone/Android nghe được).</p>
  <button class="btn btn-primary" type="button" id="ce-aud-aac">Bật audio AAC (stream chính)</button>`;
  $('ce-aud-aac')?.addEventListener('click', async ev => {
    const btn = ev.currentTarget;
    btn.disabled = true;
    setMsg('Đang bật...');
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
        setMsg('Đã bật AAC.', 'ok');
        load(tile);
      } else {
        setMsg('Lỗi: ' + ((r && r.err) || 'không rõ'), 'err');
      }
    } catch (e) {
      setMsg('Lỗi: ' + e.message, 'err');
    } finally {
      btn.disabled = false;
    }
  });
}

export async function load(tile) {
  const body = $('ce-aud-body');
  if (!tile || !body) return;
  hikState = null;
  selectedAlarmMode = null;
  body.innerHTML = '<span class="spinner"></span>';
  setMsg('');
  try {
    if (isHikvision()) {
      try {
        const res = await api.get('api/audio', {
          id: tile.camId,
          channel: tile.channel,
          timeoutSeconds: store.timeoutSec(),
        });
        if (!ctx || ctx.tile !== tile) return;
        if (res && (res.vendor === 'hikvision' || 'mainAudioEnabled' in res || 'micVolume' in res)) {
          renderHikAudio(tile, res);
          return;
        }
      } catch (hikErr) {
        if (!ctx || ctx.tile !== tile) return;
        // Graceful fallback on older/HTTP-only Hikvision devices without /api/audio
        try {
          await loadLegacyAudio(tile, `Chế độ âm thanh nâng cao chưa sẵn sàng (${hikErr.message}) — đang dùng chế độ cơ bản.`);
          return;
        } catch (_) {
          body.innerHTML = '';
          setMsg('Lỗi tải âm thanh: ' + hikErr.message, 'err');
          return;
        }
      }
    }
    await loadLegacyAudio(tile);
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    body.innerHTML = '';
    setMsg('Lỗi: ' + e.message, 'err');
  }
}

export function reset() {
  hikState = null;
  selectedAlarmMode = null;
  setMsg('');
  if ($('ce-aud-body')) $('ce-aud-body').innerHTML = '';
}

export function init(detailCtx) {
  ctx = detailCtx;
}
