/**
 * Camera Detail — Âm thanh tab (#ce-panel-audio):
 * - Hikvision / EZVIZ (Port 8000): Full iVMS-4200 Audio & Alarm Sound editor
 *   via GET/POST api/audio (main/sub stream audio + codec, mic input/volume/noise
 *   filter, speaker volume, two-way talk codec, EZVIZ alarm sound mode).
 * - Dahua / KBVision / Imou (DVRIP :37777): Full SmartPSS Audio editor via
 *   GET/POST api/audio (main/sub audio + codec, Noise Reduction, Mic/LineIn
 *   input selector, Audio Anomaly Detect + sensitivity, mic/speaker volume)
 *   plus Active Deterrence sub-card (white_light & speaker) via GET/POST
 *   api/deterrence, with graceful fallback to legacy probe/AAC when unsupported.
 * - Seetong / Topsee (TCP :8091): G.711 (8000 Hz) audio toggle plus Mic &
 *   Speaker volume controls via GET/POST api/audio, hiding unsupported
 *   Dahua-only noise reduction, audio anomaly, and active deterrence cards.
 * - TVT / Secuvision (NVMS-9000 XML + ONVIF) & Xiongmai / XMEye (Sofia/CGI):
 *   Audio stream/volume/codec via GET/POST api/audio + optional Active Deterrence
 *   via GET/POST api/deterrence (gracefully hidden on false/403/501).
 * - Raysharp / legacy: Preserves existing probe table + 1-click AAC enable.
 */
import { api } from '../../core/api.js';
import { store } from '../../core/store.js';
import { escapeHtml, setBusy } from '../../core/dom.js';
import { showToast } from '../../components/toast.js';
import { runDeviceJob } from '../cameras-results.js';
import { isSuiteVendor, isAuthorityErr, isDegradedErr, degradedBannerHtml } from '../../core/vendors.js';

const bridge = () => window.__kspCamerasBridge || {};
const $ = id => document.getElementById(id);

const STREAM_LABELS = { 0: 'Chính (main)', 1: 'Phụ 1 (sub)', 2: 'Phụ 2 (sub2)' };
const DEFAULT_AUDIO_CODECS = ['AAC', 'G.711U', 'G.711A'];
const MIC_INPUT_OPTIONS = [
  [0, 'Mic tích hợp (Mic-In)'],
  [1, 'Đường vào ngoài (Line-In)'],
];
const DAHUA_INPUT_OPTIONS = [
  ['Mic', 'Micro tích hợp (Mic)'],
  ['LineIn', 'Ngõ vào ngoài (LineIn)'],
];
const ALARM_SOUND_MODES = [
  { value: 0, icon: '🔔', label: 'Tiếng bíp', sub: 'Chế độ 0' },
  { value: 1, icon: '🚨', label: 'Còi hú', sub: 'Chế độ 1' },
  { value: 2, icon: '🔇', label: 'Im lặng', sub: 'Chế độ 2' },
];

let ctx = null;
let audioState = null;
let selectedAlarmMode = null;
let deterrenceState = null;

function setMsg(text, cls) {
  const el = $('ce-aud-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function setDetMsg(text, cls) {
  const el = $('ce-det-msg');
  if (!el) return;
  el.textContent = text || '';
  el.className = 'msg' + (cls ? ' ' + cls : '');
}

function vendorLower() {
  return (ctx?.cam?.()?.vendor || '').toLowerCase();
}

function isHikvision() {
  const v = vendorLower();
  return v === 'hikvision' || v === 'ezviz';
}

function isDahua() {
  const v = vendorLower();
  return v === 'dahua' || v === 'kbvision' || v === 'imou';
}

function isSeetong() {
  return vendorLower() === 'seetong';
}

function isTVT() {
  return vendorLower() === 'tvt';
}

function isXiongmai() {
  return vendorLower() === 'xiongmai';
}

function isWave1Suite() {
  return isSuiteVendor(vendorLower());
}

function supportsAdvancedAudio() {
  return isHikvision() || isDahua() || isSeetong() || isTVT() || isXiongmai() || isWave1Suite();
}

function supportsDeterrence() {
  const v = vendorLower();
  return isDahua() || isTVT() || isXiongmai() || v === 'tiandy' || v === 'raysharp' || v === 'uniview' || v === 'tplink';
}

function isAuthorityDeniedErr(err) {
  if (isAuthorityErr(err)) return true;
  const m = String(err?.message || err || '').toLowerCase();
  return m.includes('ret=107');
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

function buildDahuaInputOptions(current) {
  const cur = current ? String(current) : 'Mic';
  const opts = [...DAHUA_INPUT_OPTIONS];
  if (!opts.some(([v]) => v.toLowerCase() === cur.toLowerCase())) {
    opts.push([cur, cur]);
  }
  return opts
    .map(([v, label]) => `<option value="${escapeHtml(v)}" ${v.toLowerCase() === cur.toLowerCase() ? 'selected' : ''}>${escapeHtml(label)}</option>`)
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
  const anomOn = !!$('aud-detect-enable')?.checked;
  root.querySelectorAll('[data-aud-dep="anomaly"]').forEach(el => el.classList.toggle('is-dimmed', !anomOn));
}

function ensureDeterrenceHost() {
  let host = $('ce-aud-deterrence-host');
  if (!host) {
    const body = $('ce-aud-body');
    if (!body) return null;
    host = document.createElement('div');
    host.id = 'ce-aud-deterrence-host';
    host.className = 'section-gap';
    body.appendChild(host);
  }
  return host;
}

function renderDeterrenceCard(tile, data) {
  const host = ensureDeterrenceHost();
  if (!host) return;
  const supLight = !!(data && data.supportedLight);
  const supSpeaker = !!(data && data.supportedSpeaker);
  if (!supLight && !supSpeaker) {
    deterrenceState = null;
    host.innerHTML = '';
    return;
  }

  deterrenceState = {
    supportedLight: supLight,
    supportedSpeaker: supSpeaker,
    lightOn: !!data.lightOn,
    speakerOn: !!data.speakerOn,
  };

  const lightRow = supLight
    ? `<div class="pf-row smartpss-det-row" data-testid="det-light-row">
        <div class="smartpss-det-meta">
          <strong>🔦 Đèn chớp cảnh báo (White Light)</strong>
          <span class="badge ${deterrenceState.lightOn ? 'warn' : ''}" id="det-light-badge" data-testid="det-light-badge">${deterrenceState.lightOn ? 'Đang BẬT' : 'Đang TẮT'}</span>
        </div>
        <button type="button" class="btn btn-sm ${deterrenceState.lightOn ? 'btn-danger' : 'btn-primary'}" id="det-light-toggle" data-testid="det-light-toggle" data-det-target="white_light">
          ${deterrenceState.lightOn ? 'Tắt đèn chớp' : 'Bật đèn chớp'}
        </button>
      </div>`
    : `<div class="pf-row smartpss-det-row is-unsupported" data-testid="det-light-row">
        <div class="smartpss-det-meta">
          <strong>🔦 Đèn chớp cảnh báo (White Light)</strong>
          <span class="badge">Không hỗ trợ</span>
        </div>
        <button type="button" class="btn btn-sm btn-ghost" id="det-light-toggle" data-testid="det-light-toggle" disabled>Không khả dụng</button>
      </div>`;

  const speakerRow = supSpeaker
    ? `<div class="pf-row smartpss-det-row" data-testid="det-speaker-row">
        <div class="smartpss-det-meta">
          <strong>📢 Loa hú răn đe (Speaker / Siren)</strong>
          <span class="badge ${deterrenceState.speakerOn ? 'warn' : ''}" id="det-speaker-badge" data-testid="det-speaker-badge">${deterrenceState.speakerOn ? 'Đang BẬT' : 'Đang TẮT'}</span>
        </div>
        <button type="button" class="btn btn-sm ${deterrenceState.speakerOn ? 'btn-danger' : 'btn-primary'}" id="det-speaker-toggle" data-testid="det-speaker-toggle" data-det-target="speaker">
          ${deterrenceState.speakerOn ? 'Tắt loa hú' : 'Bật loa hú'}
        </button>
      </div>`
    : `<div class="pf-row smartpss-det-row is-unsupported" data-testid="det-speaker-row">
        <div class="smartpss-det-meta">
          <strong>📢 Loa hú răn đe (Speaker / Siren)</strong>
          <span class="badge">Không hỗ trợ</span>
        </div>
        <button type="button" class="btn btn-sm btn-ghost" id="det-speaker-toggle" data-testid="det-speaker-toggle" disabled>Không khả dụng</button>
      </div>`;

  const detVendorLabel = isTVT()
    ? 'TVT / Secuvision'
    : (isXiongmai() ? 'Xiongmai / XMEye' : 'Dahua/KBVision/Imou');

  host.innerHTML = `
    <section class="pf-group" data-testid="dahua-deterrence-card">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Răn đe chủ động (Active Deterrence)</h4>
        <span class="pf-group-badge">Kênh K${tile.channel + 1}</span>
      </header>
      <div class="pf-group-body">
        ${lightRow}
        ${speakerRow}
        <p class="muted pf-row pf-row-wide" style="font-size:0.78rem">Kích hoạt tức thời đèn chớp hoặc loa hú cảnh báo trên các dòng camera ${escapeHtml(detVendorLabel)} có hỗ trợ phần cứng răn đe chủ động.</p>
      </div>
      <div class="ivms-card-foot">
        <button type="button" class="btn btn-ghost btn-sm" id="ce-det-refresh">Đọc lại trạng thái</button>
        <span class="msg" id="ce-det-msg" style="margin:0"></span>
      </div>
    </section>
  `;

  host.querySelectorAll('[data-det-target]').forEach(btn => {
    btn.addEventListener('click', () => onToggleDeterrence(tile, btn.dataset.detTarget, btn));
  });
  $('ce-det-refresh')?.addEventListener('click', () => refreshDeterrence(tile));
}

async function refreshDeterrence(tile) {
  if (!ctx || ctx.tile !== tile || !supportsDeterrence()) return;
  try {
    const res = await api.get('api/deterrence', {
      id: tile.camId,
      channel: tile.channel,
      timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    renderDeterrenceCard(tile, res || {});
  } catch (_) {
    if (!ctx || ctx.tile !== tile) return;
    const host = $('ce-aud-deterrence-host');
    if (host) host.innerHTML = '';
  }
}

async function onToggleDeterrence(tile, target, btn) {
  if (!ctx || ctx.tile !== tile || !deterrenceState) return;
  const nextEnable = target === 'white_light' ? !deterrenceState.lightOn : !deterrenceState.speakerOn;
  const label = target === 'white_light' ? 'Đèn chớp cảnh báo' : 'Loa hú răn đe';
  setBusy(btn, true, 'Đang gửi...');
  setDetMsg('');
  try {
    const res = await api.post('api/deterrence', {
      id: tile.camId,
      channel: tile.channel,
      target,
      enable: nextEnable,
      timeoutSeconds: store.timeoutSec(),
    });
    if (!ctx || ctx.tile !== tile) return;
    const nextData = (res && (res.deterrence || res)) || {};
    const merged = {
      supportedLight: nextData.supportedLight !== undefined ? !!nextData.supportedLight : deterrenceState.supportedLight,
      supportedSpeaker: nextData.supportedSpeaker !== undefined ? !!nextData.supportedSpeaker : deterrenceState.supportedSpeaker,
      lightOn: nextData.lightOn !== undefined
        ? !!nextData.lightOn
        : (target === 'white_light' ? nextEnable : deterrenceState.lightOn),
      speakerOn: nextData.speakerOn !== undefined
        ? !!nextData.speakerOn
        : (target === 'speaker' ? nextEnable : deterrenceState.speakerOn),
    };
    renderDeterrenceCard(tile, merged);
    const doneText = `Đã ${nextEnable ? 'BẬT' : 'TẮT'} ${label}.`;
    setDetMsg(doneText, 'ok');
    showToast(doneText, 'ok');
  } catch (e) {
    if (!ctx || ctx.tile !== tile) return;
    setDetMsg(`Lỗi điều khiển ${label}: ${e.message}`, 'err');
    showToast(`Lỗi điều khiển ${label}: ${e.message}`, 'err');
  } finally {
    if (btn && btn.isConnected) setBusy(btn, false);
  }
}

function renderAdvancedAudio(tile, data, detData = null) {
  const body = $('ce-aud-body');
  if (!body) return;

  const seetong = isSeetong() || String(data.vendor || '').toLowerCase() === 'seetong';
  const tvt = !seetong && (isTVT() || String(data.vendor || '').toLowerCase() === 'tvt');
  const xiongmai = !seetong && !tvt && (isXiongmai() || String(data.vendor || '').toLowerCase() === 'xiongmai');
  const suite = !seetong && !tvt && !xiongmai && (isWave1Suite() || isSuiteVendor(data.vendor));
  const dahua = !seetong && !tvt && !xiongmai && !suite && (isDahua() || String(data.vendor || '').toLowerCase() === 'dahua');
  const hik = !dahua && !seetong && !tvt && !xiongmai && !suite && isHikvision();

  const resolvedNoise = data.noiseReduction !== undefined ? !!data.noiseReduction : !!data.noiseFilter;
  const resolvedInputType = data.inputType
    ? String(data.inputType)
    : (Number(data.micInputType) === 1 ? 'LineIn' : 'Mic');
  const hasAnomalyFields = data.audioDetectEnabled !== undefined || data.anomalyDetect !== undefined || data.anomalySensitive !== undefined;
  const hasAnomalySection = dahua && data.audioDetectSupported !== false && (data.audioDetectSupported === true || hasAnomalyFields);
  const sampleRate = clampInt(data.sampleRate, 8000, 48000, 8000);
  const showSubAudio = seetong
    ? (data.subAudioSupported === true || data.subAudioEnabled === true || Boolean(data.subAudioCodec))
    : data.subAudioSupported !== false;
  const showMicInput = (seetong || tvt || xiongmai || suite)
    ? (data.micInputSupported === true || Boolean(data.inputType))
    : data.micInputSupported !== false;
  const showNoiseFilter = (data.noiseFilterSupported === false || data.noiseReductionSupported === false)
    ? false
    : ((seetong || tvt || xiongmai || suite)
      ? (data.noiseFilterSupported === true || data.noiseReduction !== undefined || data.noiseFilter === true)
      : true);
  const showSpeaker = data.hasPlay !== false && data.speakerSupported !== false;
  const defaultCodecs = seetong ? ['G.711'] : DEFAULT_AUDIO_CODECS;

  audioState = {
    dahua,
    hik,
    seetong,
    tvt,
    xiongmai,
    sampleRate,
    showSubAudio,
    showMicInput,
    showNoiseFilter,
    showSpeaker,
    mainAudioEnabled: !!data.mainAudioEnabled,
    mainAudioCodec: data.mainAudioCodec || (seetong ? 'G.711' : 'AAC'),
    subAudioEnabled: !!data.subAudioEnabled,
    subAudioCodec: data.subAudioCodec || (seetong ? 'G.711' : 'AAC'),
    micInputType: clampInt(data.micInputType, 0, 255, resolvedInputType.toLowerCase() === 'linein' ? 1 : 0),
    inputType: resolvedInputType,
    micVolume: clampInt(data.micVolume, 0, 100, 50),
    noiseFilter: resolvedNoise,
    speakerVolume: clampInt(data.speakerVolume, 0, 100, 50),
    talkCodec: data.talkCodec || (hik ? 'G.711U' : ''),
    alarmSoundMode: (hik && (data.alarmSoundMode === 0 || data.alarmSoundMode === 1 || data.alarmSoundMode === 2))
      ? Number(data.alarmSoundMode)
      : null,
    audioDetectEnabled: !!data.audioDetectEnabled,
    anomalyDetect: !!data.anomalyDetect,
    anomalySensitive: clampInt(data.anomalySensitive, 0, 100, 50),
    hasAnomalySection,
    supportedAudioCodecs: Array.isArray(data.supportedAudioCodecs) && data.supportedAudioCodecs.length
      ? data.supportedAudioCodecs
      : defaultCodecs,
  };
  selectedAlarmMode = audioState.alarmSoundMode;

  const alarmModeText = ALARM_SOUND_MODES.find(m => m.value === selectedAlarmMode)?.label || 'Chưa rõ';

  const micInputFieldHtml = !showMicInput
    ? ''
    : ((dahua || Boolean(data.inputType))
      ? `<div class="field field-sm pf-row">
          <label for="aud-input-type">Ngõ vào âm thanh (Input)</label>
          <select id="aud-input-type" data-testid="aud-input-type">
            ${buildDahuaInputOptions(audioState.inputType)}
          </select>
        </div>`
      : `<div class="field field-sm pf-row">
          <label for="aud-mic-input">Nguồn vào Micro</label>
          <select id="aud-mic-input" data-testid="aud-mic-input">
            ${buildMicInputOptions(audioState.micInputType)}
          </select>
        </div>`);

  const noiseFilterFieldHtml = showNoiseFilter
    ? `<div class="pf-row">
        <label class="pf-toggle-row" for="aud-noise-filter">
          <input type="checkbox" id="aud-noise-filter" data-testid="aud-noise-filter" ${audioState.noiseFilter ? 'checked' : ''}>
          <span class="pf-toggle-label">${dahua ? 'Lọc nhiễu âm thanh (Noise Reduction)' : 'Lọc nhiễu môi trường'}</span>
        </label>
      </div>`
    : '';

  const subAudioFieldsHtml = showSubAudio
    ? `<div class="pf-row">
        <label class="pf-toggle-row" for="aud-sub-enable">
          <input type="checkbox" id="aud-sub-enable" data-testid="aud-sub-enable" ${audioState.subAudioEnabled ? 'checked' : ''}>
          <span class="pf-toggle-label">Bật âm thanh luồng phụ (Sub)</span>
        </label>
      </div>
      <div class="field field-sm pf-row" data-aud-dep="sub">
        <label for="aud-sub-codec">Codec luồng phụ</label>
        <select id="aud-sub-codec" data-testid="aud-sub-codec">
          ${buildCodecOptions(audioState.supportedAudioCodecs, audioState.subAudioCodec)}
        </select>
      </div>`
    : '';

  const talkCodecFieldHtml = (hik || audioState.talkCodec)
    ? `<div class="field field-sm pf-row">
        <label for="aud-talk-codec">Codec đàm thoại 2 chiều</label>
        <select id="aud-talk-codec" data-testid="aud-talk-codec">
          ${buildCodecOptions(audioState.supportedAudioCodecs, audioState.talkCodec || 'G.711U')}
        </select>
      </div>`
    : '';

  const speakerSectionHtml = showSpeaker
    ? `<section class="pf-group" data-testid="hik-audio-speaker">
        <header class="pf-group-head">
          <h4 class="pf-group-title">${seetong ? 'Loa (Audio Out)' : 'Loa &amp; Đàm thoại 2 chiều'}</h4>
          <span class="pf-group-badge">${seetong ? 'Audio Out' : 'Audio Out / Talk'}</span>
        </header>
        <div class="pf-group-body">
          <div class="field field-sm pf-row pf-row-wide">
            <label for="aud-spk-vol">Âm lượng Loa (0–100)</label>
            <div class="range-row">
              <input type="range" id="aud-spk-vol" data-testid="aud-spk-vol" min="0" max="100" value="${audioState.speakerVolume}">
              <output class="pf-range-out" id="aud-spk-vol-out" for="aud-spk-vol">${audioState.speakerVolume}</output>
            </div>
          </div>
          ${talkCodecFieldHtml}
        </div>
      </section>`
    : '';

  const seetongAudioHint = seetong
    ? `<p class="muted pf-row pf-row-wide" style="font-size:0.78rem">Seetong hỗ trợ âm thanh chuẩn <b>G.711 (${sampleRate} Hz)</b> cho mic thu và loa phát.</p>`
    : '';

  const anomalySectionHtml = hasAnomalySection
    ? `<section class="pf-group" data-testid="dahua-audio-anomaly">
        <header class="pf-group-head">
          <h4 class="pf-group-title">Phát hiện âm thanh bất thường (Audio Anomaly Detect)</h4>
          <span class="pf-group-badge" id="aud-anomaly-badge">${audioState.audioDetectEnabled ? 'Đang BẬT' : 'Đang TẮT'}</span>
        </header>
        <div class="pf-group-body">
          <div class="pf-row">
            <label class="pf-toggle-row" for="aud-detect-enable">
              <input type="checkbox" id="aud-detect-enable" data-testid="aud-detect-enable" ${audioState.audioDetectEnabled ? 'checked' : ''}>
              <span class="pf-toggle-label">Bật giám sát âm thanh (Audio Detect)</span>
            </label>
          </div>
          <div class="pf-row" data-aud-dep="anomaly">
            <label class="pf-toggle-row" for="aud-anomaly-detect">
              <input type="checkbox" id="aud-anomaly-detect" data-testid="aud-anomaly-detect" ${audioState.anomalyDetect ? 'checked' : ''}>
              <span class="pf-toggle-label">Phát hiện tiếng ồn / âm thanh đột biến</span>
            </label>
          </div>
          <div class="field field-sm pf-row pf-row-wide" data-aud-dep="anomaly">
            <label for="aud-anomaly-sens">Độ nhạy phát hiện âm thanh bất thường (0–100)</label>
            <div class="range-row">
              <input type="range" id="aud-anomaly-sens" data-testid="aud-anomaly-sens" min="0" max="100" value="${audioState.anomalySensitive}">
              <output class="pf-range-out" id="aud-anomaly-sens-out" for="aud-anomaly-sens">${audioState.anomalySensitive}</output>
            </div>
          </div>
        </div>
      </section>`
    : '';

  const ezvizAlarmSectionHtml = hik
    ? `<section class="pf-group" data-testid="hik-audio-alarm">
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
      </section>`
    : '';

  body.innerHTML = `
    <section class="pf-group" data-testid="hik-audio-streams">
      <header class="pf-group-head">
        <h4 class="pf-group-title">Âm thanh luồng video</h4>
        <span class="pf-group-badge">${seetong ? `Kênh K${tile.channel + 1} · ${sampleRate} Hz` : `Kênh K${tile.channel + 1}`}</span>
      </header>
      <div class="pf-group-body">
        <div class="pf-row">
          <label class="pf-toggle-row" for="aud-main-enable">
            <input type="checkbox" id="aud-main-enable" data-testid="aud-main-enable" ${audioState.mainAudioEnabled ? 'checked' : ''}>
            <span class="pf-toggle-label">Bật âm thanh luồng chính (Main)</span>
          </label>
        </div>
        <div class="field field-sm pf-row" data-aud-dep="main">
          <label for="aud-main-codec">Codec luồng chính</label>
          <select id="aud-main-codec" data-testid="aud-main-codec">
            ${buildCodecOptions(audioState.supportedAudioCodecs, audioState.mainAudioCodec)}
          </select>
        </div>
        ${subAudioFieldsHtml}
        ${seetongAudioHint}
      </div>
    </section>

    <section class="pf-group" data-testid="hik-audio-mic">
      <header class="pf-group-head">
        <h4 class="pf-group-title">${showNoiseFilter ? 'Micro &amp; Lọc nhiễu' : 'Micro (Audio In)'}</h4>
        <span class="pf-group-badge">${seetong ? `${sampleRate} Hz` : 'Audio In'}</span>
      </header>
      <div class="pf-group-body">
        ${micInputFieldHtml}
        ${noiseFilterFieldHtml}
        <div class="field field-sm pf-row pf-row-wide">
          <label for="aud-mic-vol">Âm lượng Mic (0–100)</label>
          <div class="range-row">
            <input type="range" id="aud-mic-vol" data-testid="aud-mic-vol" min="0" max="100" value="${audioState.micVolume}">
            <output class="pf-range-out" id="aud-mic-vol-out" for="aud-mic-vol">${audioState.micVolume}</output>
          </div>
        </div>
      </div>
    </section>

    ${speakerSectionHtml}

    ${anomalySectionHtml}
    ${ezvizAlarmSectionHtml}

    <div class="sticky-actionbar">
      <button class="btn btn-primary" type="button" id="ce-aud-save" data-testid="detail-save-audio">Lưu cấu hình âm thanh</button>
      <button class="btn btn-secondary" type="button" id="ce-aud-reload">Đọc lại</button>
    </div>

    <div id="ce-aud-deterrence-host" class="section-gap"></div>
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
  body.querySelector('#aud-anomaly-sens')?.addEventListener('input', ev => {
    const out = $('aud-anomaly-sens-out');
    if (out) out.textContent = ev.currentTarget.value;
  });
  body.querySelector('#aud-main-enable')?.addEventListener('change', () => syncStreamCodecDimming(body));
  body.querySelector('#aud-sub-enable')?.addEventListener('change', () => syncStreamCodecDimming(body));
  body.querySelector('#aud-detect-enable')?.addEventListener('change', ev => {
    const badge = $('aud-anomaly-badge');
    if (badge) badge.textContent = ev.currentTarget.checked ? 'Đang BẬT' : 'Đang TẮT';
    syncStreamCodecDimming(body);
  });

  body.querySelectorAll('.alarm-sound-btn[data-alarm-mode]').forEach(btn => {
    btn.addEventListener('click', () => {
      selectedAlarmMode = parseInt(btn.dataset.alarmMode, 10);
      syncAlarmButtons(body);
      const badge = $('aud-alarm-badge');
      const m = ALARM_SOUND_MODES.find(x => x.value === selectedAlarmMode);
      if (badge && m) badge.textContent = m.label;
    });
  });

  body.querySelector('#ce-aud-save')?.addEventListener('click', () => onSaveAdvancedAudio(tile));
  body.querySelector('#ce-aud-reload')?.addEventListener('click', () => load(tile));

  if (detData) {
    renderDeterrenceCard(tile, detData);
  }
}

function collectAudioDelta() {
  if (!audioState) return {};
  const delta = {};
  const mainAudioEnabled = !!$('aud-main-enable')?.checked;
  const mainAudioCodec = $('aud-main-codec')?.value || audioState.mainAudioCodec;
  const micVolume = clampInt($('aud-mic-vol')?.value, 0, 100, audioState.micVolume);

  if (mainAudioEnabled !== audioState.mainAudioEnabled) delta.mainAudioEnabled = mainAudioEnabled;
  if (mainAudioCodec !== audioState.mainAudioCodec) delta.mainAudioCodec = mainAudioCodec;
  if ($('aud-sub-enable')) {
    const subAudioEnabled = !!$('aud-sub-enable').checked;
    if (subAudioEnabled !== audioState.subAudioEnabled) delta.subAudioEnabled = subAudioEnabled;
  }
  if ($('aud-sub-codec')) {
    const subAudioCodec = $('aud-sub-codec').value || audioState.subAudioCodec;
    if (subAudioCodec !== audioState.subAudioCodec) delta.subAudioCodec = subAudioCodec;
  }
  if (micVolume !== audioState.micVolume) delta.micVolume = micVolume;
  if ($('aud-noise-filter')) {
    const noiseFilter = !!$('aud-noise-filter').checked;
    if (noiseFilter !== audioState.noiseFilter) {
      delta.noiseFilter = noiseFilter;
      if (audioState.dahua) delta.noiseReduction = noiseFilter;
    }
  }
  if ($('aud-spk-vol')) {
    const speakerVolume = clampInt($('aud-spk-vol').value, 0, 100, audioState.speakerVolume);
    if (speakerVolume !== audioState.speakerVolume) delta.speakerVolume = speakerVolume;
  }

  if ($('aud-input-type')) {
    const inputType = $('aud-input-type').value || audioState.inputType;
    if (inputType !== audioState.inputType) {
      delta.inputType = inputType;
      delta.micInputType = inputType.toLowerCase() === 'linein' ? 1 : 0;
    }
  } else if ($('aud-mic-input')) {
    const micInputType = clampInt($('aud-mic-input').value, 0, 255, audioState.micInputType);
    if (micInputType !== audioState.micInputType) delta.micInputType = micInputType;
  }
  if (audioState.dahua && audioState.hasAnomalySection) {
    const audioDetectEnabled = !!$('aud-detect-enable')?.checked;
    const anomalyDetect = !!$('aud-anomaly-detect')?.checked;
    const anomalySensitive = clampInt($('aud-anomaly-sens')?.value, 0, 100, audioState.anomalySensitive);
    if (audioDetectEnabled !== audioState.audioDetectEnabled) delta.audioDetectEnabled = audioDetectEnabled;
    if (anomalyDetect !== audioState.anomalyDetect) delta.anomalyDetect = anomalyDetect;
    if (anomalySensitive !== audioState.anomalySensitive) delta.anomalySensitive = anomalySensitive;
  }

  const talkEl = $('aud-talk-codec');
  if (talkEl) {
    const talkCodec = talkEl.value || audioState.talkCodec;
    if (talkCodec !== audioState.talkCodec) delta.talkCodec = talkCodec;
  }
  if (audioState.hik && selectedAlarmMode !== null && selectedAlarmMode !== audioState.alarmSoundMode) {
    delta.alarmSoundMode = selectedAlarmMode;
  }
  return delta;
}

async function onSaveAdvancedAudio(tile) {
  if (!ctx || ctx.tile !== tile || !audioState) return;
  const delta = collectAudioDelta();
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
      const prevDet = deterrenceState ? { ...deterrenceState } : null;
      renderAdvancedAudio(tile, res.audio, prevDet);
      const a = res.audio;
      const alarmLabel = audioState?.hik ? ALARM_SOUND_MODES.find(m => m.value === a.alarmSoundMode)?.label : null;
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

async function loadLegacyAudio(tile, fallbackNote = '', detData = null) {
  const body = $('ce-aud-body');
  if (!tile || !body) return;
  const raw = await api.post('api/probe', { id: tile.camId, timeoutSeconds: store.timeoutSec() });
  if (!ctx || ctx.tile !== tile) return;
  const infos = bridge().rememberProbeResult?.(tile.camId, raw) || (Array.isArray(raw) ? raw : (raw?.streams || []));
  const mine = infos.filter(s => s.channel === tile.channel + 1);
  if (!mine.length) {
    body.innerHTML = '<p class="muted">Không đọc được thông số âm thanh.</p><div id="ce-aud-deterrence-host" class="section-gap"></div>';
    if (detData) renderDeterrenceCard(tile, detData);
    return;
  }
  const noteHtml = fallbackNote ? `<p class="muted" style="margin-bottom:8px">${escapeHtml(fallbackNote)}</p>` : '';
  body.innerHTML = `${noteHtml}<div class="table-wrap"><table class="mini-table"><thead><tr><th>Stream</th><th>Codec</th><th>Bật</th></tr></thead><tbody>${
    mine.map(s => `<tr><td>${escapeHtml(STREAM_LABELS[s.stream] || String(s.stream))}</td><td>${escapeHtml(s.audioCodec || '—')}</td><td>${s.audioEnable ? '✓' : '—'}</td></tr>`).join('')
  }</tbody></table></div>
  <p class="muted section-gap">Bật âm thanh AAC cho stream chính (chuẩn, iPhone/Android nghe được).</p>
  <button class="btn btn-primary" type="button" id="ce-aud-aac">Bật audio AAC (stream chính)</button>
  <div id="ce-aud-deterrence-host" class="section-gap"></div>`;
  if (detData) renderDeterrenceCard(tile, detData);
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
  audioState = null;
  selectedAlarmMode = null;
  deterrenceState = null;
  body.innerHTML = '<span class="spinner"></span>';
  setMsg('');
  try {
    if (supportsAdvancedAudio()) {
      const params = {
        id: tile.camId,
        channel: tile.channel,
        timeoutSeconds: store.timeoutSec(),
      };
      const reqs = [api.get('api/audio', params)];
      if (supportsDeterrence()) reqs.push(api.get('api/deterrence', params));
      const [audRes, detRes] = await Promise.allSettled(reqs);
      if (!ctx || ctx.tile !== tile) return;

      const detData = (detRes && detRes.status === 'fulfilled' && detRes.value && typeof detRes.value === 'object')
        ? detRes.value
        : null;

      if (audRes.status === 'fulfilled' && audRes.value && typeof audRes.value === 'object' && audRes.value.supported !== false) {
        const v = audRes.value;
        if (v.vendor === 'hikvision' || v.vendor === 'dahua' || v.vendor === 'seetong' || v.vendor === 'tvt' || v.vendor === 'xiongmai' || isSuiteVendor(v.vendor) || 'mainAudioEnabled' in v || 'micVolume' in v) {
          renderAdvancedAudio(tile, v, detData);
          return;
        }
      }

      if ((isTVT() || isXiongmai() || isWave1Suite()) && audRes.status === 'rejected' && isDegradedErr(audRes.reason)) {
        const authDenied = isAuthorityDeniedErr(audRes.reason);
        const banner = authDenied
          ? `<div class="ivms-warn-banner" data-testid="audio-authority-notice"><span aria-hidden="true">🔒</span><div><b>Âm thanh (Audio):</b> Tài khoản hiện tại không đủ quyền quản trị cho mục này.</div></div>`
          : degradedBannerHtml('Âm thanh (Audio)', 'unsupported', 'audio-unsupported-notice');
        body.innerHTML = `${banner}<div id="ce-aud-deterrence-host" class="section-gap"></div>`;
        if (detData) renderDeterrenceCard(tile, detData);
        return;
      }

      if (isWave1Suite() && audRes.status === 'fulfilled' && audRes.value?.supported === false) {
        body.innerHTML = `${degradedBannerHtml('Âm thanh (Audio)', 'unsupported', 'audio-unsupported-notice')}<div id="ce-aud-deterrence-host" class="section-gap"></div>`;
        if (detData) renderDeterrenceCard(tile, detData);
        return;
      }

      if (isSeetong() && (audRes.status === 'rejected' || audRes.value?.supported === false)) {
        body.innerHTML = '<p class="muted" data-testid="aud-unsupported-note">Thiết bị Seetong này không hỗ trợ điều chỉnh âm thanh qua TCP 8091.</p>';
        return;
      }

      // Graceful fallback when /api/audio returns 404/501 or is unavailable on older firmware
      const fallbackNote = isHikvision() && audRes.status === 'rejected'
        ? `Chế độ âm thanh nâng cao chưa sẵn sàng (${audRes.reason?.message || 'không hỗ trợ'}) — đang dùng chế độ cơ bản.`
        : '';
      try {
        await loadLegacyAudio(tile, fallbackNote, detData);
        return;
      } catch (legacyErr) {
        if (!ctx || ctx.tile !== tile) return;
        body.innerHTML = '<div id="ce-aud-deterrence-host"></div>';
        if (detData) renderDeterrenceCard(tile, detData);
        setMsg('Lỗi tải âm thanh: ' + (audRes.status === 'rejected' ? audRes.reason?.message : legacyErr.message), 'err');
        return;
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
  audioState = null;
  selectedAlarmMode = null;
  deterrenceState = null;
  setMsg('');
  if ($('ce-aud-body')) $('ce-aud-body').innerHTML = '';
}

export function init(detailCtx) {
  ctx = detailCtx;
}
