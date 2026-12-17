/**
 * Pure-Go 2-Way Audio Push-to-Talk (PTT) & Multi-Camera Broadcast Controller.
 * Connects browser AudioWorklet (8 kHz mono Int16 PCM) to WS /api/talk/ws and
 * supports 587 Hz deterrence tone broadcasts via POST /api/talk/tone.
 */

const WORKLET_URL = '/js/components/talk-worklet.js';
const WORKLET_NAME = 'kspcam-talk-processor';
const DEFAULT_RATE = 8000;
const DEFAULT_FRAME_SAMPLES = 160; // 20ms @ 8 kHz

function buildTalkWSURL({ ids, channel = 0, codec = 'pcm16', rate = DEFAULT_RATE, transport = '' }) {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const params = new URLSearchParams();
  params.set('ids', ids.join(','));
  params.set('channel', String(channel));
  params.set('codec', codec);
  params.set('rate', String(rate));
  if (transport) params.set('transport', transport);
  return `${proto}//${window.location.host}/api/talk/ws?${params.toString()}`;
}

function downsampleFloat32ToInt16(input, srcRate, dstRate) {
  if (!input || !input.length) return new Int16Array(0);
  const ratio = srcRate / dstRate;
  const outLen = Math.max(1, Math.floor(input.length / ratio));
  const out = new Int16Array(outLen);
  for (let i = 0; i < outLen; i++) {
    const pos = i * ratio;
    const idx = Math.floor(pos);
    const frac = pos - idx;
    const s0 = input[idx] || 0;
    const s1 = input[Math.min(idx + 1, input.length - 1)] || 0;
    let v = s0 + (s1 - s0) * frac;
    if (v > 1) v = 1;
    else if (v < -1) v = -1;
    out[i] = v < 0 ? Math.round(v * 32768) : Math.round(v * 32767);
  }
  return out;
}

/**
 * Queries GET /api/talk/capabilities for a configured camera.
 */
export async function getTalkCapabilities(deviceId, channel = 0) {
  const params = new URLSearchParams({ id: String(deviceId || ''), channel: String(channel || 0) });
  const res = await fetch(`/api/talk/capabilities?${params.toString()}`, {
    method: 'GET',
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data;
}

/**
 * Triggers POST /api/talk/tone to broadcast a 587 Hz deterrence alert tone across 1..N cameras.
 */
export async function broadcastTalkTone({
  ids,
  channel = 0,
  freqHz = 587,
  durationMs = 1500,
  transport = '',
} = {}) {
  const list = Array.isArray(ids) ? ids.filter(Boolean) : ids ? [String(ids)] : [];
  if (!list.length) {
    throw new Error('Cần chọn ít nhất 1 camera để phát âm báo');
  }
  const res = await fetch('/api/talk/tone', {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
    body: JSON.stringify({
      ids: list,
      channel: Number(channel) || 0,
      freqHz: Number(freqHz) || 587,
      durationMs: Number(durationMs) || 1500,
      transport: transport || '',
    }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok && !data.results) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data;
}

/**
 * TalkAudioController manages live microphone capture -> WebSocket PTT fan-out.
 */
export class TalkAudioController {
  constructor(opts = {}) {
    this._onStateChange = typeof opts.onStateChange === 'function' ? opts.onStateChange : null;
    this._onLevel = typeof opts.onLevel === 'function' ? opts.onLevel : null;
    this._onTargets = typeof opts.onTargets === 'function' ? opts.onTargets : null;
    this._onError = typeof opts.onError === 'function' ? opts.onError : null;

    this._state = 'idle'; // idle | connecting | talking | error
    this._ws = null;
    this._audioCtx = null;
    this._mediaStream = null;
    this._sourceNode = null;
    this._workletNode = null;
    this._fallbackNode = null;
    this._muted = false;
    this._gain = 1.0;
    this._activeTargets = [];
  }

  get state() {
    return this._state;
  }

  get targets() {
    return this._activeTargets.slice();
  }

  _setState(next, detail = '') {
    this._state = next;
    if (this._onStateChange) {
      this._onStateChange(next, detail);
    }
  }

  setMuted(muted) {
    this._muted = Boolean(muted);
    if (this._workletNode && this._workletNode.port) {
      this._workletNode.port.postMessage({ type: 'config', muted: this._muted });
    }
  }

  setGain(gain) {
    const g = Number(gain);
    if (!Number.isFinite(g) || g <= 0 || g > 4) return;
    this._gain = g;
    if (this._workletNode && this._workletNode.port) {
      this._workletNode.port.postMessage({ type: 'config', gain: this._gain });
    }
  }

  async start({ ids, channel = 0, rate = DEFAULT_RATE, transport = '' } = {}) {
    const list = Array.isArray(ids) ? ids.filter(Boolean) : ids ? [String(ids)] : [];
    if (!list.length) {
      throw new Error('Vui lòng chọn ít nhất 1 camera để đàm thoại');
    }
    if (this._state === 'talking' || this._state === 'connecting') {
      await this.stop();
    }
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
      const err = new Error('Trình duyệt không hỗ trợ micro (yêu cầu HTTPS hoặc localhost)');
      this._emitError(err);
      throw err;
    }

    this._setState('connecting', `Đang kết nối loa tới ${list.length} camera...`);

    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: {
          channelCount: 1,
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        },
        video: false,
      });
      this._mediaStream = stream;

      const wsURL = buildTalkWSURL({ ids: list, channel, codec: 'pcm16', rate, transport });
      const ws = new WebSocket(wsURL);
      ws.binaryType = 'arraybuffer';
      this._ws = ws;

      await new Promise((resolve, reject) => {
        let settled = false;
        const timer = setTimeout(() => {
          if (!settled) {
            settled = true;
            reject(new Error('Hết thời gian kết nối kênh đàm thoại'));
          }
        }, 12000);

        ws.onerror = () => {
          if (!settled) {
            settled = true;
            clearTimeout(timer);
            reject(new Error('Không mở được WebSocket đàm thoại /api/talk/ws'));
          }
        };
        ws.onclose = (ev) => {
          if (!settled) {
            settled = true;
            clearTimeout(timer);
            reject(new Error(ev.reason || 'Kết nối đàm thoại đã đóng'));
            return;
          }
          if (this._state === 'talking') {
            this.stop();
          }
        };
        ws.onmessage = (ev) => {
          if (typeof ev.data !== 'string') return;
          let msg = null;
          try {
            msg = JSON.parse(ev.data);
          } catch (_) {
            return;
          }
          if (!msg || typeof msg !== 'object') return;
          if (Array.isArray(msg.targets)) {
            this._activeTargets = msg.targets;
            if (this._onTargets) this._onTargets(msg.targets);
          }
          if (msg.type === 'ready' && !settled) {
            settled = true;
            clearTimeout(timer);
            resolve(msg);
          } else if (msg.type === 'error') {
            const err = new Error(msg.message || msg.code || 'Lỗi kênh đàm thoại');
            if (!settled) {
              settled = true;
              clearTimeout(timer);
              reject(err);
            } else {
              this._emitError(err);
            }
          }
        };
      });

      const AudioCtx = window.AudioContext || window.webkitAudioContext;
      const ctx = new AudioCtx();
      if (ctx.state === 'suspended') {
        await ctx.resume();
      }
      this._audioCtx = ctx;
      this._sourceNode = ctx.createMediaStreamSource(stream);

      if (ctx.audioWorklet && typeof AudioWorkletNode !== 'undefined') {
        await ctx.audioWorklet.addModule(WORKLET_URL);
        const node = new AudioWorkletNode(ctx, WORKLET_NAME, {
          numberOfInputs: 1,
          numberOfOutputs: 0,
          channelCount: 1,
          processorOptions: {
            targetRate: rate,
            frameSamples: DEFAULT_FRAME_SAMPLES,
            gain: this._gain,
            muted: this._muted,
          },
        });
        node.port.onmessage = (ev) => {
          const msg = ev && ev.data;
          if (!msg || msg.type !== 'pcm16') return;
          if (this._onLevel && typeof msg.rms === 'number') {
            this._onLevel(msg.rms);
          }
          if (this._ws && this._ws.readyState === WebSocket.OPEN && msg.buffer) {
            this._ws.send(msg.buffer);
          }
        };
        this._workletNode = node;
        this._sourceNode.connect(node);
      } else {
        // Fallback when AudioWorklet is unavailable on legacy HTTP contexts.
        const proc = ctx.createScriptProcessor(2048, 1, 1);
        proc.onaudioprocess = (ev) => {
          if (this._muted || !this._ws || this._ws.readyState !== WebSocket.OPEN) return;
          const raw = ev.inputBuffer.getChannelData(0);
          let sumSq = 0;
          for (let i = 0; i < raw.length; i++) sumSq += raw[i] * raw[i];
          if (this._onLevel) this._onLevel(Math.min(1, Math.sqrt(sumSq / raw.length)));
          const pcm = downsampleFloat32ToInt16(raw, ctx.sampleRate, rate);
          if (pcm.byteLength > 0) {
            this._ws.send(pcm.buffer);
          }
        };
        this._fallbackNode = proc;
        this._sourceNode.connect(proc);
        proc.connect(ctx.destination);
      }

      this._setState('talking', `Đang phát giọng nói tới ${this._activeTargets.filter((t) => t.ok).length} camera`);
    } catch (err) {
      await this.stop();
      this._emitError(err);
      throw err;
    }
  }

  sendTone(freqHz = 587, durationMs = 1500) {
    if (this._ws && this._ws.readyState === WebSocket.OPEN) {
      this._ws.send(JSON.stringify({ cmd: 'tone', freqHz, durationMs }));
    }
  }

  async stop() {
    if (this._workletNode) {
      try {
        this._workletNode.port.onmessage = null;
        this._workletNode.disconnect();
      } catch (_) {}
      this._workletNode = null;
    }
    if (this._fallbackNode) {
      try {
        this._fallbackNode.onaudioprocess = null;
        this._fallbackNode.disconnect();
      } catch (_) {}
      this._fallbackNode = null;
    }
    if (this._sourceNode) {
      try {
        this._sourceNode.disconnect();
      } catch (_) {}
      this._sourceNode = null;
    }
    if (this._audioCtx) {
      try {
        await this._audioCtx.close();
      } catch (_) {}
      this._audioCtx = null;
    }
    if (this._mediaStream) {
      try {
        for (const track of this._mediaStream.getTracks()) track.stop();
      } catch (_) {}
      this._mediaStream = null;
    }
    if (this._ws) {
      try {
        if (this._ws.readyState === WebSocket.OPEN) {
          this._ws.send(JSON.stringify({ cmd: 'stop' }));
        }
        this._ws.close();
      } catch (_) {}
      this._ws = null;
    }
    if (this._onLevel) this._onLevel(0);
    this._setState('idle', '');
  }

  _emitError(err) {
    const msg = err && err.message ? err.message : String(err || 'Lỗi âm thanh');
    this._setState('error', msg);
    if (this._onError) this._onError(err);
  }
}

export function createTalkController(opts = {}) {
  return new TalkAudioController(opts);
}

/**
 * Mounts a self-contained Push-to-Talk + 587 Hz Deterrence Tone widget into container.
 * Uses safe DOM creation (zero innerHTML interpolation).
 */
export function mountTalkControls(container, { getTargetIds, channel = 0, onNotice } = {}) {
  if (!container) return null;
  container.textContent = '';

  const wrap = document.createElement('div');
  wrap.className = 'talk-controls';

  const pttBtn = document.createElement('button');
  pttBtn.type = 'button';
  pttBtn.className = 'btn btn-primary talk-ptt-btn';
  pttBtn.textContent = 'Nhấn nói (PTT)';

  const toneBtn = document.createElement('button');
  toneBtn.type = 'button';
  toneBtn.className = 'btn btn-warn talk-tone-btn';
  toneBtn.textContent = 'Còi răn đe 587 Hz';

  const vuBar = document.createElement('div');
  vuBar.className = 'talk-vu-bar';
  const vuFill = document.createElement('div');
  vuFill.className = 'talk-vu-fill';
  vuFill.style.width = '0%';
  vuBar.appendChild(vuFill);

  const statusEl = document.createElement('span');
  statusEl.className = 'talk-status-text';
  statusEl.textContent = 'Sẵn sàng đàm thoại 2 chiều';

  wrap.append(pttBtn, toneBtn, vuBar, statusEl);
  container.appendChild(wrap);

  const ctrl = new TalkAudioController({
    onStateChange: (state, detail) => {
      pttBtn.classList.toggle('is-talking', state === 'talking');
      pttBtn.textContent = state === 'talking' ? 'Đang phát (Nhấn dừng)' : state === 'connecting' ? 'Đang kết nối...' : 'Nhấn nói (PTT)';
      statusEl.textContent = detail || (state === 'idle' ? 'Sẵn sàng đàm thoại 2 chiều' : state);
    },
    onLevel: (rms) => {
      const pct = Math.min(100, Math.round(rms * 240));
      vuFill.style.width = `${pct}%`;
    },
    onError: (err) => {
      if (onNotice) onNotice(err.message || String(err), 'error');
    },
  });

  const resolveIds = () => {
    if (typeof getTargetIds === 'function') {
      const ids = getTargetIds();
      return Array.isArray(ids) ? ids.filter(Boolean) : [];
    }
    return [];
  };

  pttBtn.addEventListener('click', async () => {
    if (ctrl.state === 'talking' || ctrl.state === 'connecting') {
      await ctrl.stop();
      return;
    }
    const ids = resolveIds();
    if (!ids.length) {
      statusEl.textContent = 'Chưa chọn camera mục tiêu';
      return;
    }
    try {
      await ctrl.start({ ids, channel });
    } catch (_) {}
  });

  toneBtn.addEventListener('click', async () => {
    const ids = resolveIds();
    if (!ids.length) {
      statusEl.textContent = 'Chưa chọn camera mục tiêu';
      return;
    }
    toneBtn.disabled = true;
    statusEl.textContent = `Đang phát âm báo 587 Hz tới ${ids.length} camera...`;
    try {
      const res = await broadcastTalkTone({ ids, channel, freqHz: 587, durationMs: 1500 });
      const okCount = (res.results || []).filter((r) => r.ok).length;
      const msg = `Đã phát còi 587 Hz tới ${okCount}/${ids.length} camera`;
      statusEl.textContent = msg;
      if (onNotice) onNotice(msg, okCount > 0 ? 'success' : 'error');
    } catch (err) {
      statusEl.textContent = err.message || 'Lỗi phát âm báo';
      if (onNotice) onNotice(statusEl.textContent, 'error');
    } finally {
      toneBtn.disabled = false;
    }
  });

  return {
    controller: ctrl,
    destroy: () => {
      ctrl.stop();
      container.textContent = '';
    },
  };
}

// Expose decoupled global hook so Live Wall and detail views can integrate PTT
// without tight static import coupling.
if (typeof window !== 'undefined') {
  window.KSPTalkAudio = {
    TalkAudioController,
    createTalkController,
    mountTalkControls,
    broadcastTalkTone,
    getTalkCapabilities,
  };
}
