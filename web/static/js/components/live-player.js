/**
 * LivePlayer: 3-tier realtime camera player over GET /api/live/ws.
 *   Tier 1: WS fMP4 (0x01/0x02) -> <video> via MSE or iOS 17.1+ ManagedMediaSource
 *   Tier 2: WS Raw (0x10/0x11/0x12) -> WebCodecs VideoDecoder + <canvas> (HTTPS)
 *   Sidecar: G.711A/U (0x03/0x04) ITU-T LUT -> WebAudio AudioBufferSourceNode
 *   Tier 3: Automatic onFallback() to legacy /api/live MJPEG on WS/codec failure.
 */
import { buildWsUrl } from '../core/url.js';

const TAG_FMP4_INIT = 0x01, TAG_FMP4_CHUNK = 0x02, TAG_G711A = 0x03, TAG_G711U = 0x04;
const TAG_RAW_CONFIG = 0x10, TAG_RAW_KEY = 0x11, TAG_RAW_DELTA = 0x12;
const MAX_MSE_QUEUE = 60, CONNECT_TIMEOUT_MS = 8000;
const RAW_FALLBACK_REASONS = new Set(['unsupported_codec', 'sourcebuffer_error', 'sourcebuffer_decode_error']);

// ITU-T G.711 A-law and mu-law -> Float32 PCM lookup tables.
const ALAW_LUT = new Float32Array(256);
const ULAW_LUT = new Float32Array(256);
for (let i = 0; i < 256; i++) {
  const a = i ^ 0x55, ae = (a >> 4) & 7, am = a & 15;
  const av = ae ? (((am << 4) + 0x108) << (ae - 1)) : ((am << 4) + 8);
  ALAW_LUT[i] = ((a & 0x80) ? av : -av) / 32768;
  const u = ~i & 0xff, ue = (u >> 4) & 7, um = u & 15;
  const uv = (((um << 3) + 0x84) << ue) - 0x84;
  ULAW_LUT[i] = ((u & 0x80) ? -uv : uv) / 32768;
}

export function supportsMse() {
  return typeof window !== 'undefined' && Boolean(window.ManagedMediaSource || window.MediaSource);
}

export function supportsWebCodecs() {
  return typeof window !== 'undefined' && Boolean(
    window.isSecureContext && typeof window.VideoDecoder === 'function' && typeof window.EncodedVideoChunk === 'function',
  );
}

function decodeBase64(str) {
  const bin = atob(str || '');
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function readUint64BE(bytes, off) {
  const dv = new DataView(bytes.buffer, bytes.byteOffset + off, 8);
  return dv.getUint32(0, false) * 4294967296 + dv.getUint32(4, false);
}

export function createLivePlayer(opts) {
  const { video, canvas, onMeta, onStats, onActive, onFallback, onEnded } = opts;

  let ws = null, ms = null, sb = null, objectUrl = null, decoder = null;
  let audioCtx = null, nextAudioTime = 0, connectTimer = null;
  let mode = null, mimeType = '', lastMeta = null, pendingInit = null;
  let muted = true, active = false, fallbackFired = false, stopped = true;
  let rawNeedKey = true, rawConfiguring = false, pendingRawFrames = [];
  let resetOnInit = false, mseQueue = [];
  let msGen = 0, wcGen = 0;
  let currentStartArgs = null, triedRawFallback = false;

  const clearConnectTimer = () => { if (connectTimer) { clearTimeout(connectTimer); connectTimer = null; } };
  const sendJSON = obj => { if (ws?.readyState === WebSocket.OPEN) { try { ws.send(JSON.stringify(obj)); } catch (_) {} } };

  function closeSocket() {
    if (ws) { ws.onmessage = ws.onerror = ws.onclose = null; try { ws.close(1000, 'stop'); } catch (_) {} ws = null; }
  }

  function closeMediaSource() {
    msGen++; mseQueue = []; sb = null; mimeType = ''; pendingInit = null;
    if (ms) { try { if (ms.readyState === 'open') ms.endOfStream(); } catch (_) {} ms = null; }
    if (objectUrl) { try { URL.revokeObjectURL(objectUrl); } catch (_) {} objectUrl = null; }
    if (video) {
      try { video.pause(); } catch (_) {}
      video.srcObject = null; video.removeAttribute('src');
      try { video.load(); } catch (_) {}
    }
  }
  function closeDecoder() {
    wcGen++;
    rawConfiguring = false;
    pendingRawFrames = [];
    if (decoder) { try { if (decoder.state !== 'closed') decoder.close(); } catch (_) {} decoder = null; }
    rawNeedKey = true;
  }
  function closeAudio() {
    if (audioCtx) { try { audioCtx.close(); } catch (_) {} audioCtx = null; }
    nextAudioTime = 0;
  }
  function failToFallback(reason) {
    if (fallbackFired || stopped) return;
    if (
      mode === 'fmp4'
      && !active
      && !triedRawFallback
      && RAW_FALLBACK_REASONS.has(reason)
      && currentStartArgs
      && supportsWebCodecs()
      && Boolean(canvas)
    ) {
      triedRawFallback = true;
      clearConnectTimer();
      closeSocket();
      closeMediaSource();
      closeDecoder();
      lastMeta = null;
      resetOnInit = false;
      openSocket(currentStartArgs, 'raw');
      return;
    }
    fallbackFired = true; ctrl.stop(); onFallback?.(reason);
  }
  function handleDisconnect(reason) {
    if (stopped) return;
    if (!active) { failToFallback(reason); return; }
    ctrl.stop(); onEnded?.(reason);
  }

  function buildMime(meta) {
    const v = meta?.codecString || 'avc1.42E01E';
    return meta?.audioMime ? `video/mp4; codecs="${v}, ${meta.audioMime}"` : `video/mp4; codecs="${v}"`;
  }

  function catchupAndTrim() {
    if (!video || !sb || sb.updating || !video.buffered?.length) return;
    const start = video.buffered.start(0);
    const end = video.buffered.end(video.buffered.length - 1);
    const cur = video.currentTime;
    if (cur - start > 10) {
      try { sb.remove(start, cur - 2); return; } catch (_) {}
    }
    const lag = end - cur;
    if (cur < start || lag > 1.2) {
      try { video.currentTime = Math.max(start, end - 0.15); } catch (_) {}
      if (video.playbackRate !== 1) video.playbackRate = 1;
    } else if (lag > 0.5) {
      if (video.playbackRate !== 1.15) video.playbackRate = 1.15;
    } else if (video.playbackRate !== 1) {
      video.playbackRate = 1;
    }
  }

  function flushMseQueue() {
    if (!sb || sb.updating || !mseQueue.length || (ms && ms.readyState !== 'open')) return;
    const chunk = mseQueue.shift();
    try {
      sb.appendBuffer(chunk);
    } catch (err) {
      if (err?.name === 'QuotaExceededError' && video?.buffered?.length) {
        mseQueue.unshift(chunk);
        try {
          const s = video.buffered.start(0), cut = Math.max(s + 0.5, video.currentTime - 1);
          if (cut > s) sb.remove(s, cut);
          return;
        } catch (_) {}
      }
      if (!active) failToFallback('mse_append_error');
    }
  }

  function openMediaSource(targetMime, initBytes) {
    const MSClass = window.ManagedMediaSource || window.MediaSource;
    if (!MSClass || !video) { failToFallback('no_mse'); return; }
    if (typeof MSClass.isTypeSupported === 'function' && !MSClass.isTypeSupported(targetMime)) {
      failToFallback('unsupported_codec');
      return;
    }
    closeMediaSource();
    const myGen = ++msGen;
    mimeType = targetMime;
    pendingInit = initBytes;

    // Mandatory order for iOS 17.1+ ManagedMediaSource: configure video flags BEFORE src/srcObject.
    video.disableRemotePlayback = true; video.playsInline = true; video.autoplay = true; video.muted = muted;

    const localMs = new MSClass();
    ms = localMs;
    localMs.addEventListener('sourceopen', () => {
      if (stopped || myGen !== msGen || ms !== localMs) return;
      try { sb = localMs.addSourceBuffer(targetMime); } catch (_) { failToFallback('sourcebuffer_error'); return; }
      const localSb = sb;
      localSb.addEventListener('updateend', () => {
        if (stopped || myGen !== msGen || sb !== localSb) return;
        catchupAndTrim(); flushMseQueue();
        if (active && video?.paused) video.play().catch(() => {});
      });
      localSb.addEventListener('error', () => {
        if (stopped || myGen !== msGen || sb !== localSb) return;
        if (!active) failToFallback('sourcebuffer_decode_error');
      });
      if (pendingInit) { mseQueue.unshift(pendingInit); pendingInit = null; }
      flushMseQueue();
      if (active && video?.paused) video.play().catch(() => {});
    }, { once: true });

    if (window.ManagedMediaSource && localMs instanceof window.ManagedMediaSource) video.srcObject = localMs;
    else { objectUrl = URL.createObjectURL(localMs); video.src = objectUrl; }
  }

  function handleFmp4(tag, bytes) {
    const payload = bytes.subarray(1);
    if (tag === TAG_FMP4_INIT) {
      const targetMime = buildMime(lastMeta);
      if (!ms || mimeType !== targetMime || resetOnInit) {
        resetOnInit = false;
        openMediaSource(targetMime, payload);
        return;
      }
      mseQueue.push(payload);
      flushMseQueue();
      return;
    }
    if (tag !== TAG_FMP4_CHUNK) return;
    if (!active) {
      active = true;
      clearConnectTimer();
      if (video) { video.hidden = false; video.play().catch(() => {}); }
      if (canvas) canvas.hidden = true;
      onActive?.('fmp4');
    } else if (video?.paused) {
      video.play().catch(() => {});
    }
    if (mseQueue.length >= MAX_MSE_QUEUE) mseQueue.splice(0, mseQueue.length - 10);
    mseQueue.push(payload);
    flushMseQueue();
  }

  function handleG711(bytes, isULaw) {
    if (muted || bytes.length <= 9) return;
    const AC = window.AudioContext || window.webkitAudioContext;
    if (!AC) return;
    if (!audioCtx) { try { audioCtx = new AC(); } catch (_) { return; } }
    if (audioCtx.state === 'suspended') audioCtx.resume().catch(() => {});
    const raw = bytes.subarray(9), sr = lastMeta?.sampleRate > 0 ? lastMeta.sampleRate : 8000;
    const lut = isULaw ? ULAW_LUT : ALAW_LUT;
    const buf = audioCtx.createBuffer(1, raw.length, sr);
    const ch = buf.getChannelData(0);
    for (let i = 0; i < raw.length; i++) ch[i] = lut[raw[i]];
    const src = audioCtx.createBufferSource();
    src.buffer = buf;
    src.connect(audioCtx.destination);
    const now = audioCtx.currentTime;
    if (nextAudioTime < now || nextAudioTime > now + 0.35) nextAudioTime = now + 0.02;
    src.start(nextAudioTime);
    nextAudioTime += buf.duration;
  }

  async function configureWebCodecs(cfgBytes) {
    if (!supportsWebCodecs() || !canvas) { failToFallback('no_webcodecs'); return; }
    let cfg;
    try { cfg = JSON.parse(new TextDecoder().decode(cfgBytes)); } catch (_) { return; }
    const decCfg = { codec: cfg.videoCodec, codedWidth: cfg.width, codedHeight: cfg.height, optimizeForLatency: true };
    if (cfg.descriptionBase64) decCfg.description = decodeBase64(cfg.descriptionBase64);
    const myGen = ++wcGen;
    rawConfiguring = true;
    pendingRawFrames = [];
    try {
      const sup = await window.VideoDecoder.isConfigSupported(decCfg);
      if (stopped || myGen !== wcGen) return;
      if (!sup?.supported) { rawConfiguring = false; pendingRawFrames = []; failToFallback('unsupported_webcodecs'); return; }
    } catch (_) {
      if (!stopped && myGen === wcGen) { rawConfiguring = false; pendingRawFrames = []; failToFallback('unsupported_webcodecs'); }
      return;
    }

    if (decoder) { try { if (decoder.state !== 'closed') decoder.close(); } catch (_) {} decoder = null; }
    const ctx2d = canvas.getContext('2d');
    const localDec = new window.VideoDecoder({
      output(frame) {
        try {
          if (!stopped && myGen === wcGen && ctx2d) {
            if (canvas.width !== frame.displayWidth || canvas.height !== frame.displayHeight) {
              canvas.width = frame.displayWidth;
              canvas.height = frame.displayHeight;
            }
            ctx2d.drawImage(frame, 0, 0);
            if (!active) {
              active = true; clearConnectTimer();
              canvas.hidden = false;
              if (video) video.hidden = true;
              onActive?.('raw');
            }
          }
        } finally { frame.close(); }
      },
      error() { if (!stopped && myGen === wcGen && !active) failToFallback('webcodecs_decode_error'); },
    });
    decoder = localDec;
    try { localDec.configure(decCfg); } catch (_) {
      rawConfiguring = false; pendingRawFrames = [];
      if (!active) failToFallback('unsupported_webcodecs');
      return;
    }
    rawNeedKey = true;
    rawConfiguring = false;
    const queued = pendingRawFrames;
    pendingRawFrames = [];
    for (const frameBytes of queued) decodeRawFrame(frameBytes[0], frameBytes);
  }

  function decodeRawFrame(tag, bytes) {
    if ((tag !== TAG_RAW_KEY && tag !== TAG_RAW_DELTA) || !decoder || decoder.state !== 'configured' || bytes.length <= 9) return;
    const isKey = tag === TAG_RAW_KEY;
    if (rawNeedKey && !isKey) return;
    rawNeedKey = false;
    try {
      decoder.decode(new window.EncodedVideoChunk({
        type: isKey ? 'key' : 'delta', timestamp: readUint64BE(bytes, 1), data: bytes.subarray(9),
      }));
    } catch (_) {}
  }

  function handleRaw(tag, bytes) {
    if (tag === TAG_RAW_CONFIG) { configureWebCodecs(bytes.subarray(1)); return; }
    if ((tag !== TAG_RAW_KEY && tag !== TAG_RAW_DELTA) || bytes.length <= 9) return;
    if (rawConfiguring) {
      const copy = bytes.slice();
      if (tag === TAG_RAW_KEY) pendingRawFrames = [copy];
      else if (pendingRawFrames.length < 30) pendingRawFrames.push(copy);
      return;
    }
    decodeRawFrame(tag, bytes);
  }

  function openSocket(args, targetMode) {
    closeSocket();
    clearConnectTimer();
    mode = targetMode;
    lastMeta = null;
    resetOnInit = false;

    let sock;
    try { sock = new WebSocket(buildWsUrl('api/live/ws', { id: args.id, channel: args.channel, stream: args.stream, mode })); }
    catch (_) { failToFallback('ws_ctor_error'); return; }
    ws = sock;
    sock.binaryType = 'arraybuffer';
    connectTimer = setTimeout(() => { if (!active && !stopped && ws === sock) failToFallback('connect_timeout'); }, CONNECT_TIMEOUT_MS);

    sock.onmessage = ev => {
      if (stopped || ws !== sock) return;
      if (typeof ev.data === 'string') {
        let msg;
        try { msg = JSON.parse(ev.data); } catch (_) { return; }
        if (msg.type === 'meta') { lastMeta = msg; onMeta?.(msg); }
        else if (msg.type === 'stats') onStats?.(msg);
        else if (msg.type === 'error') handleDisconnect(msg.code || 'ws_server_error');
        return;
      }
      const bytes = new Uint8Array(ev.data);
      if (!bytes.length) return;
      const tag = bytes[0];
      if (tag === TAG_G711A || tag === TAG_G711U) handleG711(bytes, tag === TAG_G711U);
      else if (mode === 'raw') handleRaw(tag, bytes);
      else handleFmp4(tag, bytes);
    };
    sock.onerror = () => { if (ws === sock) handleDisconnect('ws_error'); };
    sock.onclose = () => { if (ws === sock) handleDisconnect('ws_closed'); };
  }

  const ctrl = {
    start({ id, channel = 0, stream = 1, mode: reqMode = 'fmp4' }) {
      ctrl.stop();
      stopped = false; fallbackFired = false; active = false; lastMeta = null; resetOnInit = false;
      currentStartArgs = { id, channel, stream };
      triedRawFallback = false;
      let initialMode;
      if (reqMode === 'raw' && supportsWebCodecs()) initialMode = 'raw';
      else if (supportsMse()) initialMode = 'fmp4';
      else if (supportsWebCodecs()) initialMode = 'raw';
      else { failToFallback('no_mse_or_webcodecs'); return; }

      openSocket(currentStartArgs, initialMode);
    },
    switchStream(stream) {
      if (currentStartArgs) currentStartArgs.stream = stream;
      resetOnInit = true;
      sendJSON({ cmd: 'switch_stream', stream });
    },
    requestKeyFrame() { sendJSON({ cmd: 'keyframe' }); },
    extend() { sendJSON({ cmd: 'extend' }); },
    catchup() { catchupAndTrim(); sendJSON({ cmd: 'keyframe' }); },
    setMuted(nextMuted) {
      muted = Boolean(nextMuted);
      if (video) video.muted = muted;
      if (!muted) {
        const AC = window.AudioContext || window.webkitAudioContext;
        if (AC && !audioCtx) { try { audioCtx = new AC(); } catch (_) {} }
        if (audioCtx?.state === 'suspended') audioCtx.resume().catch(() => {});
      }
    },
    isMuted: () => muted,
    isActive: () => active,
    activeMode: () => (active ? mode : null),
    activeElement: () => (active ? (mode === 'raw' ? canvas : video) : null),
    stop() {
      stopped = true; active = false; resetOnInit = false;
      currentStartArgs = null; triedRawFallback = false;
      clearConnectTimer();
      closeSocket();
      closeMediaSource(); closeDecoder(); closeAudio();
      if (video) video.hidden = true;
      if (canvas) canvas.hidden = true;
      mode = null;
    },
  };
  return ctrl;
}
