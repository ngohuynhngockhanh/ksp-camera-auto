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
const TRIM_TRIGGER_SEC = 24, TRIM_KEEP_BEHIND_SEC = 12;
const HARD_SEEK_LAG_SEC = 4.5, HARD_SEEK_COOLDOWN_MS = 3500, GAP_HOP_COOLDOWN_MS = 800;
const MSE_WATCHDOG_MS = 1500, MSE_STALL_MS = 4000;
const MAX_RECOVERIES = 3, RECOVERY_WINDOW_MS = 30000, RECOVERY_COOLDOWN_MS = 2000;
const KEYFRAME_REQ_COOLDOWN_MS = 1500, MAX_RAW_DECODE_QUEUE = 8;
const RAW_FALLBACK_REASONS = new Set([
  'unsupported_codec',
  'sourcebuffer_error',
  'sourcebuffer_decode_error',
  'video_decode_error',
  'mse_append_error',
  'mse_stalled',
]);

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

function bytesEqual(a, b) {
  if (!a || !b || a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i++) if (a[i] !== b[i]) return false;
  return true;
}

/**
 * Inspect a fragmented MP4 media segment (moof+mdat) without copying bytes.
 * Extracts trackID (1=video, 2=audio), sync/keyframe flag from trun, and
 * video baseMediaDecodeTime in seconds (90 kHz MPEG timescale).
 */
export function inspectFmp4Chunk(bytes) {
  const fallback = { isVideo: true, isKey: true, ptsSec: null };
  if (!bytes || bytes.byteLength < 16) return fallback;
  const dv = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const moofSize = dv.getUint32(0, false);
  // 0x6d6f6f66 = 'moof'
  if (dv.getUint32(4, false) !== 0x6d6f6f66 || moofSize < 16) return fallback;
  const moofEnd = Math.min(bytes.byteLength, moofSize);

  let trackId = null, baseDt = null, sampleFlags = null;
  for (let pos = 8; pos + 8 <= moofEnd;) {
    const boxSize = dv.getUint32(pos, false);
    const boxType = dv.getUint32(pos + 4, false);
    if (boxSize < 8 || pos + boxSize > moofEnd) break;
    // 0x74726166 = 'traf'
    if (boxType === 0x74726166) {
      const tend = pos + boxSize;
      for (let tpos = pos + 8; tpos + 8 <= tend;) {
        const tSize = dv.getUint32(tpos, false);
        const tType = dv.getUint32(tpos + 4, false);
        if (tSize < 8 || tpos + tSize > tend) break;
        if (tType === 0x74666864 && tpos + 16 <= tend) { // 'tfhd'
          trackId = dv.getUint32(tpos + 12, false);
        } else if (tType === 0x74666474) { // 'tfdt'
          const ver = bytes[tpos + 8];
          if (ver === 1 && tpos + 20 <= tend) baseDt = readUint64BE(bytes, tpos + 12);
          else if (ver === 0 && tpos + 16 <= tend) baseDt = dv.getUint32(tpos + 12, false);
        } else if (tType === 0x7472756e && tpos + 16 <= tend) { // 'trun'
          const flags = (bytes[tpos + 9] << 16) | (bytes[tpos + 10] << 8) | bytes[tpos + 11];
          const sampleCount = dv.getUint32(tpos + 12, false);
          let off = tpos + 16;
          if (flags & 0x000001) off += 4; // data_offset
          if (flags & 0x000004) { // first_sample_flags
            if (off + 4 <= tend) sampleFlags = dv.getUint32(off, false);
          } else if (sampleCount > 0 && (flags & 0x000400)) { // per-sample sample_flags
            if (flags & 0x000100) off += 4; // sample_duration
            if (flags & 0x000200) off += 4; // sample_size
            if (off + 4 <= tend) sampleFlags = dv.getUint32(off, false);
          }
        }
        tpos += tSize;
      }
      break;
    }
    pos += boxSize;
  }

  const isVideo = trackId === null || trackId === 1;
  // ISO 14496-12: bit 16 (0x00010000) is sample_is_non_sync_sample.
  const isKey = sampleFlags === null ? true : ((sampleFlags & 0x00010000) === 0);
  const ptsSec = (isVideo && baseDt !== null) ? (baseDt / 90000) : null;
  return { isVideo, isKey, ptsSec };
}

export function createLivePlayer(opts) {
  const { video, canvas, onMeta, onStats, onActive, onFallback, onEnded } = opts;

  let ws = null, ms = null, sb = null, objectUrl = null, decoder = null;
  let audioCtx = null, nextAudioTime = 0, connectTimer = null, watchdogTimer = null;
  let mode = null, mimeType = '', lastMeta = null, pendingInit = null, lastInitBytes = null;
  let muted = true, active = false, fallbackFired = false, stopped = true;
  let hasDecodedFrame = false, mseNeedKey = false;
  let rawNeedKey = true, rawConfiguring = false, pendingRawFrames = [], lastRawCfgBytes = null;
  let lastRawTs = 0;
  let resetOnInit = false, mseQueue = [], videoKeyTimes = [];
  let msGen = 0, wcGen = 0;
  let currentStartArgs = null, triedRawFallback = false;
  let lastHardSeekAt = 0, lastGapHopAt = 0, lastKeyReqAt = 0, lastTrimAt = 0;
  let lastChunkAt = 0, lastProgressTime = -1, lastProgressAt = 0, stallNudged = false;
  let mseRecoveryTimes = [], rawRecoveryTimes = [], lastRecoveryMsGen = -1;
  let detachVideoListeners = null;

  const clearConnectTimer = () => { if (connectTimer) { clearTimeout(connectTimer); connectTimer = null; } };
  const stopMseWatchdog = () => { if (watchdogTimer) { clearInterval(watchdogTimer); watchdogTimer = null; } };
  const sendJSON = obj => { if (ws?.readyState === WebSocket.OPEN) { try { ws.send(JSON.stringify(obj)); } catch (_) {} } };

  function requestKeyFrameThrottled(force = false) {
    const now = Date.now();
    if (!force && now - lastKeyReqAt < KEYFRAME_REQ_COOLDOWN_MS) return;
    lastKeyReqAt = now;
    sendJSON({ cmd: 'keyframe' });
  }

  function recordVideoKeyTime(ptsSec) {
    if (ptsSec === null || !Number.isFinite(ptsSec)) return;
    if (videoKeyTimes.length && ptsSec <= videoKeyTimes[videoKeyTimes.length - 1] + 0.01) {
      if (ptsSec < videoKeyTimes[videoKeyTimes.length - 1] - 1.0) videoKeyTimes = [ptsSec];
      return;
    }
    videoKeyTimes.push(ptsSec);
    if (videoKeyTimes.length > 48) videoKeyTimes.shift();
  }

  function closeSocket() {
    if (ws) { ws.onmessage = ws.onerror = ws.onclose = null; try { ws.close(1000, 'stop'); } catch (_) {} ws = null; }
  }

  function closeMediaSource() {
    msGen++; mseQueue = []; sb = null; mimeType = ''; pendingInit = null;
    videoKeyTimes = [];
    lastHardSeekAt = 0; lastGapHopAt = 0; lastTrimAt = 0;
    lastProgressTime = -1; lastProgressAt = Date.now(); stallNudged = false;
    if (detachVideoListeners) { detachVideoListeners(); detachVideoListeners = null; }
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

  function tryRawFallback(reason) {
    if (
      mode === 'fmp4'
      && !triedRawFallback
      && RAW_FALLBACK_REASONS.has(reason)
      && currentStartArgs
      && supportsWebCodecs()
      && Boolean(canvas)
    ) {
      triedRawFallback = true;
      active = false;
      hasDecodedFrame = false;
      mseNeedKey = false;
      lastInitBytes = null;
      clearConnectTimer();
      stopMseWatchdog();
      closeSocket();
      closeMediaSource();
      closeDecoder();
      lastMeta = null;
      resetOnInit = false;
      openSocket(currentStartArgs, 'raw');
      return true;
    }
    return false;
  }

  function failToFallback(reason) {
    if (fallbackFired || stopped) return;
    if (!active && tryRawFallback(reason)) return;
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

  /**
   * Compute a GOP-safe trim cut point so sb.remove(start, cut) NEVER deletes the
   * active GOP's keyframe (critical for Tiandy/HEVC 2s-8s GOPs).
   */
  function safeTrimEnd(start, cur, minKeepBehind) {
    let cut = cur - minKeepBehind;
    if (videoKeyTimes.length > 0) {
      let activeKey = null;
      for (let i = videoKeyTimes.length - 1; i >= 0; i--) {
        if (videoKeyTimes[i] <= cur + 0.05) { activeKey = videoKeyTimes[i]; break; }
      }
      if (activeKey !== null) cut = Math.min(cut, activeKey - 0.1);
      // Prefer trimming cleanly at an earlier keyframe boundary so only dead GOPs are removed.
      let snapKey = null;
      for (let i = videoKeyTimes.length - 1; i >= 0; i--) {
        if (videoKeyTimes[i] <= cut && videoKeyTimes[i] > start + 0.5) { snapKey = videoKeyTimes[i]; break; }
      }
      if (snapKey !== null) cut = snapKey - 0.05;
    }
    return cut > start + 0.5 ? cut : -1;
  }

  function catchupAndTrim(force = false) {
    if (!video || !sb || sb.updating || !video.buffered?.length) return;
    const len = video.buffered.length;
    const firstStart = video.buffered.start(0);
    const lastStart = video.buffered.start(len - 1);
    const lastEnd = video.buffered.end(len - 1);
    const cur = video.currentTime;
    const now = Date.now();

    // 1. Safe buffer trim: keep >=12s behind playback and NEVER evict the active GOP keyframe.
    if (cur - firstStart > TRIM_TRIGGER_SEC && now - lastTrimAt >= 1000) {
      const cut = safeTrimEnd(firstStart, cur, TRIM_KEEP_BEHIND_SEC);
      if (cut > firstStart + 0.5) {
        try {
          lastTrimAt = now;
          sb.remove(firstStart, cut);
          while (videoKeyTimes.length && videoKeyTimes[0] < cut) videoKeyTimes.shift();
          return;
        } catch (_) {}
      }
    }

    if (video.seeking && !force) return;

    // 2. Cursor strictly before first buffered range (e.g., mid-stream join with tfdt > 0):
    //    land at firstStart (the IDR keyframe), NOT end - 0.15 (mid-GOP P-frame).
    if (cur < firstStart - 0.05) {
      if (force || now - lastGapHopAt >= GAP_HOP_COOLDOWN_MS) {
        lastGapHopAt = now;
        const firstEnd = video.buffered.end(0);
        const target = (firstEnd - firstStart > 0.05) ? firstStart + 0.01 : firstStart;
        try { video.currentTime = target; } catch (_) {}
        if (video.playbackRate !== 1) video.playbackRate = 1;
      }
      return;
    }

    // 3. Disjoint buffered ranges: gently hop across any micro-gap without jumping into mid-GOP.
    if (len > 1) {
      for (let i = 0; i < len - 1; i++) {
        const rEnd = video.buffered.end(i);
        const nextStart = video.buffered.start(i + 1);
        if (cur >= rEnd - 0.08 && cur < nextStart) {
          if (force || now - lastGapHopAt >= GAP_HOP_COOLDOWN_MS) {
            lastGapHopAt = now;
            const nextEnd = video.buffered.end(i + 1);
            const target = (nextEnd - nextStart > 0.05) ? nextStart + 0.01 : nextStart;
            try { video.currentTime = target; } catch (_) {}
            if (video.playbackRate !== 1) video.playbackRate = 1;
          }
          return;
        }
      }
    }

    // 4. Live-edge drift control: smooth playbackRate catchup first; keyframe-aligned hard seek
    //    only on severe lag (>4.5s) or explicit catchup() after tab resume.
    const lag = lastEnd - cur;
    if ((force && lag > 1.0) || (lag > HARD_SEEK_LAG_SEC && now - lastHardSeekAt >= HARD_SEEK_COOLDOWN_MS)) {
      let keyTarget = null;
      for (let i = videoKeyTimes.length - 1; i >= 0; i--) {
        const kt = videoKeyTimes[i];
        if (kt >= lastStart && kt <= lastEnd - 0.05 && kt > cur + 0.25) {
          keyTarget = kt;
          break;
        }
      }
      if (keyTarget !== null) {
        lastHardSeekAt = now;
        try { video.currentTime = keyTarget; } catch (_) {}
        if (video.playbackRate !== 1) video.playbackRate = 1;
      } else if (force || lag > 8.0) {
        lastHardSeekAt = now;
        try { video.currentTime = Math.max(lastStart, lastEnd - 0.25); } catch (_) {}
        if (video.playbackRate !== 1) video.playbackRate = 1;
        requestKeyFrameThrottled();
      } else {
        // Inside a long GOP (e.g. 8s HEVC) with no newer IDR yet: accelerate smoothly & ask for IDR.
        if (video.playbackRate !== 1.25) video.playbackRate = 1.25;
        requestKeyFrameThrottled();
      }
    } else if (lag > 1.8) {
      if (video.playbackRate !== 1.2) video.playbackRate = 1.2;
    } else if (lag > 0.6) {
      if (video.playbackRate !== 1.08) video.playbackRate = 1.08;
    } else if (lag < 0.35 && video.playbackRate !== 1) {
      video.playbackRate = 1;
    }
  }

  function recoverMse(reason) {
    if (stopped || fallbackFired || mode !== 'fmp4') return;
    if (!active) { failToFallback(reason); return; }
    if (msGen === lastRecoveryMsGen) return;

    const now = Date.now();
    mseRecoveryTimes = mseRecoveryTimes.filter(t => now - t < RECOVERY_WINDOW_MS);
    if (hasDecodedFrame && mseRecoveryTimes.length && now - mseRecoveryTimes[mseRecoveryTimes.length - 1] < RECOVERY_COOLDOWN_MS) {
      return;
    }

    // Startup decode failure before any frame ever rendered (e.g. HEVC HW decode rejected after isTypeSupported=true).
    if (!hasDecodedFrame && (reason === 'sourcebuffer_decode_error' || reason === 'video_decode_error' || reason === 'mse_append_error')) {
      if (tryRawFallback(reason)) return;
      if (mseRecoveryTimes.length >= 1) {
        failToFallback(reason);
        return;
      }
    }

    if (mseRecoveryTimes.length < MAX_RECOVERIES && lastInitBytes && (mimeType || lastMeta)) {
      lastRecoveryMsGen = msGen;
      mseRecoveryTimes.push(now);
      const targetMime = mimeType || buildMime(lastMeta);
      const initCopy = lastInitBytes;
      mseNeedKey = true;
      openMediaSource(targetMime, initCopy);
      requestKeyFrameThrottled(true);
      return;
    }

    if (tryRawFallback(reason)) return;
    failToFallback(reason);
  }

  function startMseWatchdog() {
    stopMseWatchdog();
    lastProgressTime = video ? video.currentTime : -1;
    lastProgressAt = Date.now();
    stallNudged = false;
    watchdogTimer = setInterval(() => {
      if (stopped || !active || mode !== 'fmp4' || !video) return;
      if (document.hidden || video.paused) {
        lastProgressAt = Date.now();
        stallNudged = false;
        return;
      }
      if (video.error) {
        recoverMse('video_decode_error');
        return;
      }
      if (ms && ms.readyState === 'closed' && !pendingInit) {
        recoverMse('mse_append_error');
        return;
      }
      const cur = video.currentTime;
      const now = Date.now();
      if (cur > lastProgressTime + 0.01) {
        lastProgressTime = cur;
        lastProgressAt = now;
        stallNudged = false;
        if (video.readyState >= 2) hasDecodedFrame = true;
        return;
      }
      // Chunks are actively arriving over WS, yet playback cursor has been frozen for >=4s.
      const hasBuf = Boolean(video.buffered?.length);
      const stallLimit = hasBuf ? MSE_STALL_MS : MSE_STALL_MS + 2000;
      if (now - lastChunkAt < 2500 && now - lastProgressAt >= stallLimit) {
        if (!stallNudged && hasBuf) {
          stallNudged = true;
          lastProgressAt = now;
          catchupAndTrim(true);
          video.play().catch(() => {});
          requestKeyFrameThrottled(true);
        } else {
          stallNudged = false;
          lastProgressAt = now;
          recoverMse('mse_stalled');
        }
      }
    }, MSE_WATCHDOG_MS);
  }

  function flushMseQueue() {
    if (!sb || sb.updating || !mseQueue.length || (ms && ms.readyState !== 'open')) return;
    const item = mseQueue.shift();
    try {
      sb.appendBuffer(item.data);
      if (item.isVideo && item.isKey && item.ptsSec !== null) recordVideoKeyTime(item.ptsSec);
    } catch (err) {
      if (err?.name === 'QuotaExceededError' && video?.buffered?.length) {
        mseQueue.unshift(item);
        try {
          const s = video.buffered.start(0);
          let cut = safeTrimEnd(s, video.currentTime, 4);
          if (cut <= s && video.currentTime - s > 2) cut = video.currentTime - 1;
          if (cut > s) {
            sb.remove(s, cut);
            while (videoKeyTimes.length && videoKeyTimes[0] < cut) videoKeyTimes.shift();
            return;
          }
        } catch (_) {}
      }
      recoverMse('mse_append_error');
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

    const onVideoError = () => {
      if (stopped || myGen !== msGen) return;
      recoverMse('video_decode_error');
    };
    const onVideoPlaying = () => {
      if (stopped || myGen !== msGen) return;
      if (video.readyState >= 2) hasDecodedFrame = true;
      lastProgressTime = video.currentTime;
      lastProgressAt = Date.now();
      stallNudged = false;
    };
    video.addEventListener('error', onVideoError);
    video.addEventListener('playing', onVideoPlaying);
    video.addEventListener('loadeddata', onVideoPlaying);
    detachVideoListeners = () => {
      video.removeEventListener('error', onVideoError);
      video.removeEventListener('playing', onVideoPlaying);
      video.removeEventListener('loadeddata', onVideoPlaying);
    };

    const localMs = new MSClass();
    ms = localMs;
    localMs.addEventListener('sourceopen', () => {
      if (stopped || myGen !== msGen || ms !== localMs) return;
      try { sb = localMs.addSourceBuffer(targetMime); } catch (_) { recoverMse('sourcebuffer_error'); return; }
      const localSb = sb;
      localSb.addEventListener('updateend', () => {
        if (stopped || myGen !== msGen || sb !== localSb) return;
        catchupAndTrim(); flushMseQueue();
        if (active && video?.paused && !document.hidden) video.play().catch(() => {});
      });
      localSb.addEventListener('error', () => {
        if (stopped || myGen !== msGen || sb !== localSb) return;
        recoverMse('sourcebuffer_decode_error');
      });
      if (pendingInit) {
        mseQueue.unshift({ data: pendingInit, isInit: true, isVideo: false, isKey: false, ptsSec: null });
        pendingInit = null;
      }
      flushMseQueue();
      if (active && video?.paused && !document.hidden) video.play().catch(() => {});
    }, { once: true });

    if (window.ManagedMediaSource && localMs instanceof window.ManagedMediaSource) video.srcObject = localMs;
    else { objectUrl = URL.createObjectURL(localMs); video.src = objectUrl; }
  }

  function handleFmp4(tag, bytes) {
    const payload = bytes.subarray(1);
    if (tag === TAG_FMP4_INIT) {
      const targetMime = buildMime(lastMeta);
      if (!ms || ms.readyState === 'closed' || mimeType !== targetMime || resetOnInit) {
        resetOnInit = false;
        lastInitBytes = payload.slice();
        openMediaSource(targetMime, lastInitBytes);
        return;
      }
      // Suppress duplicate identical init segments mid-stream (prevents unnecessary MSE decoder reset).
      if (bytesEqual(payload, lastInitBytes)) return;
      lastInitBytes = payload.slice();
      if (!sb) {
        pendingInit = lastInitBytes;
        return;
      }
      mseQueue.push({ data: lastInitBytes, isInit: true, isVideo: false, isKey: false, ptsSec: null });
      flushMseQueue();
      return;
    }
    if (tag !== TAG_FMP4_CHUNK) return;

    lastChunkAt = Date.now();
    const info = inspectFmp4Chunk(payload);
    if (mseNeedKey) {
      if (info.isVideo) {
        if (!info.isKey) return;
        mseNeedKey = false;
      }
    }

    if (!active) {
      active = true;
      clearConnectTimer();
      if (video) { video.hidden = false; video.play().catch(() => {}); }
      if (canvas) canvas.hidden = true;
      onActive?.('fmp4');
      startMseWatchdog();
    } else if (video?.paused && !document.hidden) {
      video.play().catch(() => {});
    }

    if (mseQueue.length >= MAX_MSE_QUEUE) {
      // Never discard a queued init segment or leave orphaned delta frames on overflow.
      let lastInitIdx = -1;
      let lastKeyIdx = -1;
      for (let i = mseQueue.length - 1; i >= 0; i--) {
        if (lastKeyIdx === -1 && mseQueue[i].isVideo && mseQueue[i].isKey) lastKeyIdx = i;
        if (lastInitIdx === -1 && mseQueue[i].isInit) lastInitIdx = i;
      }
      const kept = [];
      if (lastInitIdx !== -1 && (lastKeyIdx === -1 || lastInitIdx < lastKeyIdx)) {
        kept.push(mseQueue[lastInitIdx]);
      }
      if (lastKeyIdx !== -1) {
        for (let i = lastKeyIdx; i < mseQueue.length; i++) kept.push(mseQueue[i]);
      } else if (!(info.isVideo && info.isKey)) {
        mseQueue = kept;
        mseNeedKey = true;
        requestKeyFrameThrottled();
        flushMseQueue();
        return;
      }
      mseQueue = kept;
    }
    mseQueue.push({ data: payload, isInit: false, isVideo: info.isVideo, isKey: info.isKey, ptsSec: info.ptsSec });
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

  function recoverWebCodecs() {
    if (stopped || fallbackFired || mode !== 'raw') return;
    if (!active) { failToFallback('webcodecs_decode_error'); return; }
    const now = Date.now();
    rawRecoveryTimes = rawRecoveryTimes.filter(t => now - t < RECOVERY_WINDOW_MS);
    if (rawRecoveryTimes.length && now - rawRecoveryTimes[rawRecoveryTimes.length - 1] < 1500) return;
    if (rawRecoveryTimes.length < MAX_RECOVERIES && lastRawCfgBytes) {
      rawRecoveryTimes.push(now);
      rawNeedKey = true;
      configureWebCodecs(lastRawCfgBytes, true);
      requestKeyFrameThrottled(true);
      return;
    }
    failToFallback('webcodecs_decode_error');
  }

  async function configureWebCodecs(cfgBytes, forceReconfigure = false) {
    if (!supportsWebCodecs() || !canvas) { failToFallback('no_webcodecs'); return; }
    if (!forceReconfigure && decoder && decoder.state === 'configured' && bytesEqual(cfgBytes, lastRawCfgBytes)) {
      return;
    }
    let cfg;
    try { cfg = JSON.parse(new TextDecoder().decode(cfgBytes)); } catch (_) { return; }
    lastRawCfgBytes = cfgBytes.slice();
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
      error() {
        if (stopped || myGen !== wcGen) return;
        recoverWebCodecs();
      },
    });
    decoder = localDec;
    try { localDec.configure(decCfg); } catch (_) {
      rawConfiguring = false; pendingRawFrames = [];
      if (!active) failToFallback('unsupported_webcodecs');
      else recoverWebCodecs();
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
    // Backpressure: drop stale deltas when HW/SW VideoDecoder queue backs up; await next IDR.
    if (!isKey && typeof decoder.decodeQueueSize === 'number' && decoder.decodeQueueSize > MAX_RAW_DECODE_QUEUE) {
      rawNeedKey = true;
      requestKeyFrameThrottled();
      return;
    }
    rawNeedKey = false;
    let ts = readUint64BE(bytes, 1);
    if (!Number.isFinite(ts) || ts < 0) ts = lastRawTs + 40000;
    lastRawTs = ts;
    try {
      decoder.decode(new window.EncodedVideoChunk({
        type: isKey ? 'key' : 'delta', timestamp: ts, data: bytes.subarray(9),
      }));
    } catch (_) {
      rawNeedKey = true;
      requestKeyFrameThrottled();
      if (decoder && decoder.state === 'closed') recoverWebCodecs();
    }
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
    stopMseWatchdog();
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
      stopped = false; fallbackFired = false; active = false; hasDecodedFrame = false;
      mseNeedKey = false; lastMeta = null; resetOnInit = false;
      lastInitBytes = null; lastRawCfgBytes = null; lastRawTs = 0;
      mseRecoveryTimes = []; rawRecoveryTimes = []; lastRecoveryMsGen = -1;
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
      lastInitBytes = null;
      lastRawCfgBytes = null;
      mseNeedKey = false;
      videoKeyTimes = [];
      lastProgressTime = -1;
      lastProgressAt = Date.now();
      stallNudged = false;
      sendJSON({ cmd: 'switch_stream', stream });
    },
    requestKeyFrame() { sendJSON({ cmd: 'keyframe' }); },
    extend() { sendJSON({ cmd: 'extend' }); },
    catchup() { catchupAndTrim(true); sendJSON({ cmd: 'keyframe' }); },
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
      stopped = true; active = false; hasDecodedFrame = false;
      mseNeedKey = false; resetOnInit = false;
      lastInitBytes = null; lastRawCfgBytes = null; lastRawTs = 0;
      mseRecoveryTimes = []; rawRecoveryTimes = []; lastRecoveryMsGen = -1;
      currentStartArgs = null; triedRawFallback = false;
      clearConnectTimer();
      stopMseWatchdog();
      closeSocket();
      closeMediaSource(); closeDecoder(); closeAudio();
      if (video) video.hidden = true;
      if (canvas) canvas.hidden = true;
      mode = null;
    },
  };
  return ctrl;
}
