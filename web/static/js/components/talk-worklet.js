/**
 * KSP-Cam 2-Way Audio PTT AudioWorkletProcessor (classic AudioWorkletGlobalScope).
 * Captures mono microphone samples at the browser AudioContext sampleRate
 * (typically 48 kHz or 44.1 kHz), downsamples with fractional phase continuity
 * to 8 kHz Int16 PCM (160 samples = 20ms per frame), computes RMS level for VU
 * meters, and transfers zero-copy ArrayBuffers to the main thread.
 */
class KspcamTalkProcessor extends AudioWorkletProcessor {
  constructor(options) {
    super();
    const opts = (options && options.processorOptions) || {};
    this._targetRate = Number(opts.targetRate) > 0 ? Number(opts.targetRate) : 8000;
    this._frameSamples = Number(opts.frameSamples) > 0 ? Number(opts.frameSamples) : 160;
    this._gain = Number(opts.gain) > 0 ? Number(opts.gain) : 1.0;
    this._muted = Boolean(opts.muted);

    this._phase = 0;
    this._lastSample = 0;
    this._outBuf = new Int16Array(this._frameSamples);
    this._outPos = 0;
    this._sumSq = 0;

    this.port.onmessage = (ev) => {
      const msg = ev && ev.data;
      if (!msg || typeof msg !== 'object') return;
      if (msg.type === 'config') {
        if (Number(msg.targetRate) >= 4000 && Number(msg.targetRate) <= 48000) {
          this._targetRate = Number(msg.targetRate);
        }
        if (Number(msg.gain) > 0 && Number(msg.gain) <= 4) {
          this._gain = Number(msg.gain);
        }
        if (typeof msg.muted === 'boolean') {
          this._muted = msg.muted;
        }
      } else if (msg.type === 'reset') {
        this._phase = 0;
        this._outPos = 0;
        this._sumSq = 0;
      }
    };
  }

  process(inputs) {
    const inputList = inputs && inputs[0];
    if (!inputList || inputList.length === 0) {
      return true;
    }
    const ch0 = inputList[0];
    if (!ch0 || ch0.length === 0) {
      return true;
    }

    const srcRate = sampleRate || 48000;
    const step = srcRate / this._targetRate;
    const n = ch0.length;
    const gain = this._muted ? 0 : this._gain;

    let pos = this._phase;
    while (pos < n) {
      const idx = Math.floor(pos);
      const frac = pos - idx;
      const s0 = idx === 0 && pos < 0 ? this._lastSample : ch0[idx];
      const s1 = idx + 1 < n ? ch0[idx + 1] : ch0[n - 1];
      let sample = (s0 + (s1 - s0) * frac) * gain;
      if (sample > 1) sample = 1;
      else if (sample < -1) sample = -1;

      const pcm16 = sample < 0 ? Math.round(sample * 32768) : Math.round(sample * 32767);
      this._outBuf[this._outPos++] = pcm16;
      this._sumSq += sample * sample;

      if (this._outPos >= this._frameSamples) {
        const frame = this._outBuf;
        const rms = Math.sqrt(this._sumSq / this._frameSamples);
        this._outBuf = new Int16Array(this._frameSamples);
        this._outPos = 0;
        this._sumSq = 0;
        this.port.postMessage(
          { type: 'pcm16', buffer: frame.buffer, rms: Math.min(1, rms) },
          [frame.buffer]
        );
      }
      pos += step;
    }

    this._lastSample = ch0[n - 1];
    this._phase = pos - n;
    return true;
  }
}

registerProcessor('kspcam-talk-processor', KspcamTalkProcessor);
