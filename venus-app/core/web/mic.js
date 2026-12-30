'use strict';

// Runs on the audio thread. Sends 32 ms of 16 kHz mono S16_LE at a time.
registerProcessor('venus-mic', class extends AudioWorkletProcessor {
  constructor() { super(); this.pcm = new Int16Array(512); this.n = 0; this.sum = 0; }
  process([input]) {
    for (const s of input[0] || []) {
      const v = Math.max(-1, Math.min(1, s));
      this.pcm[this.n++] = Math.round(v * 32767);
      this.sum += v * v;
      if (this.n === this.pcm.length) {
        this.port.postMessage({ pcm: this.pcm.slice(), level: Math.sqrt(this.sum / this.n) });
        this.n = 0; this.sum = 0;
      }
    }
    return true;
  }
});
