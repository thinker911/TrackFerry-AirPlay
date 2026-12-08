import { api } from './api';

/** One tone per device: four frequencies a phone microphone can still tell apart. */
export const MEASURE_HZ = [1000, 1600, 2500, 3500];

export interface Want { id: string; name: string; airplay: boolean }

export interface Measured { id: string; name: string; airplay: boolean; hz: number; onsetMs: number; deltaMs: number }

/** Records the room and returns the samples, mono, at the context's rate. */
async function capture(ms: number): Promise<{ data: Float32Array; rate: number }> {
  const stream = await navigator.mediaDevices.getUserMedia({
    audio: { echoCancellation: false, noiseSuppression: false, autoGainControl: false },
  });
  try {
    const chunks: Blob[] = [];
    const rec = new MediaRecorder(stream);
    rec.ondataavailable = (e) => { if (e.data.size) chunks.push(e.data); };
    const stopped = new Promise<void>((done) => { rec.onstop = () => done(); });
    rec.start();
    await new Promise((done) => setTimeout(done, ms));
    rec.stop();
    await stopped;
    const ctx = new AudioContext();
    try {
      const buf = await ctx.decodeAudioData(await new Blob(chunks).arrayBuffer());
      // A phone records in stereo; the room is the same on both sides, so one is enough.
      return { data: buf.getChannelData(0), rate: buf.sampleRate };
    } finally { void ctx.close(); }
  } finally {
    stream.getTracks().forEach((t) => t.stop());
  }
}

/** Energy of one frequency over a window: a Goertzel filter, which is all a click needs. */
function energyAt(x: Float32Array, rate: number, hz: number, start: number, n: number): number {
  const w = (2 * Math.PI * hz) / rate;
  const c = 2 * Math.cos(w);
  let s1 = 0, s2 = 0;
  const end = Math.min(x.length, start + n);
  for (let i = start; i < end; i++) {
    const s0 = x[i] + c * s1 - s2;
    s2 = s1;
    s1 = s0;
  }
  return Math.max(0, s1 * s1 + s2 * s2 - c * s1 * s2);
}

/** Where a frequency first becomes loud: the arrival of that device's clicks. */
function onsetMs(x: Float32Array, rate: number, hz: number): number {
  const hop = Math.round(rate * 0.005);
  const win = Math.round(rate * 0.02);
  const frames: number[] = [];
  for (let i = 0; i + win < x.length; i += hop) frames.push(energyAt(x, rate, hz, i, win));
  const peak = Math.max(...frames);
  if (!(peak > 0)) return NaN;
  const gate = peak * 0.3;
  const first = frames.findIndex((v) => v > gate);
  if (first < 0) return NaN;
  return (first * hop * 1000) / rate;
}

/**
 * Plays one click track per device at the same wall-clock instant and records the room.
 * The difference between arrivals is what the delay knob is meant to remove.
 */
export async function measureGroup(
  wants: Want[],
  stage: (text: string) => void,
): Promise<Measured[]> {
  const chosen = wants.slice(0, MEASURE_HZ.length);
  if (chosen.length < 2) throw new Error('至少要有两台设备才能比对');
  stage('准备录音，请把手机放在能同时听到它们的地方…');
  const start = (await api.syncStart(undefined, 1600)).start_at_ms;
  const recording = capture(4200);
  await new Promise((done) => setTimeout(done, 250));
  stage('正在播放测试音…');
  await Promise.all(chosen.map((w, i) => api.syncBeep(w.id, MEASURE_HZ[i], start)));
  const { data, rate } = await recording;
  stage('正在计算差值…');
  const found = chosen.map((w, i) => ({ w, hz: MEASURE_HZ[i], onset: onsetMs(data, rate, MEASURE_HZ[i]) }));
  const heard = found.filter((f) => Number.isFinite(f.onset));
  if (heard.length < 2) throw new Error('没听清测试音，把手机靠近设备、音量调大后重试');
  const earliest = Math.min(...heard.map((f) => f.onset));
  return heard.map((f) => ({
    id: f.w.id, name: f.w.name, airplay: f.w.airplay, hz: f.hz,
    onsetMs: Math.round(f.onset), deltaMs: Math.round(f.onset - earliest),
  }));
}

/**
 * Writes the measurement back: what arrives late is started earlier. A HomePod's lateness
 * is its own buffering, so it is kept as latency; anything else is trimmed with the knob.
 */
export async function applyMeasured(results: Measured[]): Promise<void> {
  const now = await api.syncOffsets();
  for (const r of results) {
    if (r.deltaMs <= 0) continue;
    if (r.airplay) {
      const was = now.latency[r.id] ?? 0;
      await api.setSyncLatency(r.id, Math.min(10000, was + r.deltaMs));
    } else {
      const was = now.offsets[r.id] ?? 0;
      await api.setSyncOffset(r.id, Math.max(-10000, was - r.deltaMs));
    }
  }
}
