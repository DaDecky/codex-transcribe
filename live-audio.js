class LiveAudioCapture extends AudioWorkletProcessor {
  constructor() {
    super();
    this.buffer = new Float32Array(2048);
    this.remaining = sampleRate * 60;
    this.length = 0;
    this.stopped = false;
    this.port.onmessage = () => {
      if (!this.stopped) this.send(true);
    };
  }

  send(final) {
    const samples = final ? this.buffer.slice(0, this.length) : this.buffer;
    this.port.postMessage({samples, final}, [samples.buffer]);
    this.length = 0;
    if (final) this.stopped = true;
    else this.buffer = new Float32Array(2048);
  }

  process(inputs) {
    const input = inputs[0][0];
    if (this.stopped) return false;
    if (!input) return true;
    const length = Math.min(input.length, this.remaining);
    for (let offset = 0; offset < length;) {
      const count = Math.min(length - offset, this.buffer.length - this.length);
      this.buffer.set(input.subarray(offset, offset + count), this.length);
      this.length += count;
      offset += count;
      if (this.length === this.buffer.length) this.send(false);
    }
    this.remaining -= length;
    if (!this.remaining) this.send(true);
    return !this.stopped;
  }
}

registerProcessor("live-audio-capture", LiveAudioCapture);
