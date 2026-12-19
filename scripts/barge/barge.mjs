// barge.mjs: one barge-in trial through the remote microphone (/api/audio), acting as a phone would: the person's
// question is said, her voice coming back is played out of a queue in real time (never aloud), and what a phone's
// echo canceller leaves of it is mixed back into the microphone at a chosen level (the residue). Then, while she
// speaks, a second clip (the person speaking over her) at a chosen offset and level. Her events are read beside it
// (/api/events). One JSON line: when her voice began, when the clip over her began and ended, when she was cut (the
// socket's {"cut":true}), and the barge events she logged.
//
//   node barge.mjs PANEL_URL --ask ASK.wav [--over OVER.wav] [--at S] [--over-db DBFS] [--residue DBFS|none]
//                  [--ask-db DBFS] [--delay MS] [--listen S] [--wake 1]
//
// --at: seconds after her voice began that the clip over her starts. --over-db / --ask-db: each clip's level, its
// voiced frames' RMS in dBFS (default: as recorded). --residue: her played voice mixed back at this RMS (its voiced
// frames'), dBFS; "none": no echo (default). --delay: the echo's path (default 60 ms). --listen: seconds to wait for
// her voice after the question (default 20), and the trial's end after she stops (4 s). --wake 1: she is woken through
// her panel first (POST /api/do wake), so the wake word is not what is tested.
// WAV clips: 16 kHz mono s16. Nothing is played aloud: the trial is silent.
import { readFileSync } from "node:fs";

const a = process.argv.slice(2);
const opt = { at: 3, residue: "none", delay: 60, listen: 20 };
let panel;
for (let i = 0; i < a.length; i++) {
  if (a[i].startsWith("--")) opt[a[i].slice(2).replace(/-(.)/g, (_, c) => c.toUpperCase())] = a[++i];
  else panel = a[i];
}
if (!panel || !opt.ask) {
  console.error("usage: node barge.mjs PANEL_URL --ask ASK.wav [--over OVER.wav] [--at S] [--over-db DBFS] [--residue DBFS|none] [--ask-db DBFS] [--delay MS] [--listen S]");
  process.exit(2);
}

const FRAME = 320; // 20 ms at 16 kHz
const pcm = (f) => {
  const b = readFileSync(f);
  let o = 12;
  while (o + 8 <= b.length) {
    const id = b.toString("ascii", o, o + 4), n = b.readUInt32LE(o + 4);
    if (id === "fmt " && (b.readUInt16LE(o + 10) !== 1 || b.readUInt32LE(o + 12) !== 16000 || b.readUInt16LE(o + 22) !== 16))
      throw new Error(`${f}: wanted 16 kHz mono 16-bit`);
    if (id === "data") {
      const d = b.subarray(o + 8, o + 8 + n), s = new Float32Array(d.length >> 1);
      for (let i = 0; i < s.length; i++) s[i] = d.readInt16LE(2 * i) / 32768;
      return s;
    }
    o += 8 + n + (n & 1);
  }
  throw new Error(`${f}: no data chunk`);
};
// the RMS of a signal's voiced frames (those within 30 dB of its loudest), in dBFS
const voicedDb = (s) => {
  const fr = [];
  for (let i = 0; i + FRAME <= s.length; i += FRAME) {
    let e = 0;
    for (let j = 0; j < FRAME; j++) e += s[i + j] * s[i + j];
    fr.push(e / FRAME);
  }
  const top = Math.max(...fr, 1e-12), on = fr.filter((e) => e > top / 1000);
  return 10 * Math.log10(on.reduce((x, y) => x + y, 0) / Math.max(on.length, 1) + 1e-12);
};
const atLevel = (s, db) => {
  if (db === undefined) return s;
  const g = 10 ** ((Number(db) - voicedDb(s)) / 20);
  return s.map((v) => Math.max(-1, Math.min(1, v * g)));
};
const ask = atLevel(pcm(opt.ask), opt.askDb);
const over = opt.over ? atLevel(pcm(opt.over), opt.overDb) : null;

if (opt.wake === "1") {
  await fetch(panel + "/api/do", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ action: "wake" }) });
  await new Promise((r) => setTimeout(r, 1500));
}
const t0 = performance.now();
const now = () => (performance.now() - t0) / 1000;
const out = { residue: opt.residue, over_db: opt.overDb ?? null, at: Number(opt.at), events: [] };

// what is kept of an event: its words (heard, kept, novel, said) and levels
const pick = (d) => Object.fromEntries(Object.entries(d).filter(([k]) => ["text", "heard", "kept", "novel", "said", "rms_db", "max_db", "word", "score", "say", "frames", "dropped", "riding", "stop", "wait", "nina"].includes(k)));
// her events, beside the trial
const evs = fetch(panel + "/api/events", { headers: { Accept: "text/event-stream" } }).then(async (r) => {
  const rd = r.body.getReader(), dec = new TextDecoder();
  let buf = "";
  for (;;) {
    const { value, done } = await rd.read();
    if (done) return;
    buf += dec.decode(value, { stream: true });
    let k;
    while ((k = buf.indexOf("\n\n")) >= 0) {
      const blk = buf.slice(0, k);
      buf = buf.slice(k + 2);
      const data = blk.split("\n").filter((l) => l.startsWith("data: ")).map((l) => l.slice(6)).join("\n");
      let d;
      try { d = JSON.parse(data); } catch { continue; }
      const ev = d.ev ?? (blk.match(/^event: (.*)$/m) || [])[1];
      if (/barge|echo|^turn$|^heard$|^said$|reply_done|speak_level|mic_level|interim|outlasted|^stop|late_barge/.test(ev || "")) {
        out.events.push({ t: +now().toFixed(3), ev, ...pick(d), ...(d.why ? { why: d.why } : {}), ...(d.paused_ms !== undefined ? { paused_ms: d.paused_ms } : {}) });
        if (ev === "barge_pause") pausedAt = now();
        if (ev === "barge_resume" || ev === "barge_in") pausedAt = null;
      }
    }
  }
}).catch(() => {});

// her voice: 24 kHz s16 frames, queued as a phone's player would, played out at 16 kHz in real time
let queue = new Float32Array(0), playing = false, cutAt = null, voiceAt = null, lastVoice = null, pausedAt = null;
const push = (buf) => {
  const b = Buffer.from(buf), n = b.length >> 1, s = new Float32Array(Math.floor(n * 2 / 3));
  for (let i = 0; i < s.length; i++) { // 24 → 16 kHz, linear
    const x = i * 1.5, j = Math.floor(x), f = x - j;
    const v0 = b.readInt16LE(2 * Math.min(j, n - 1)), v1 = b.readInt16LE(2 * Math.min(j + 1, n - 1));
    s[i] = (v0 * (1 - f) + v1 * f) / 32768;
  }
  const q = new Float32Array(queue.length + s.length);
  q.set(queue);
  q.set(s, queue.length);
  queue = q;
};

const ws = new WebSocket(panel.replace(/^http/, "ws") + "/api/audio");
ws.binaryType = "arraybuffer";
ws.onmessage = (m) => {
  if (typeof m.data !== "string") { push(m.data); return; }
  try {
    const j = JSON.parse(m.data);
    if (j.cut && cutAt === null && voiceAt !== null) cutAt = now(), out.events.push({ t: +cutAt.toFixed(3), ev: "socket_cut" });
    if (j.cut) queue = new Float32Array(0);
  } catch {}
};
ws.onerror = (e) => { console.error("remote mic:", e.message || e); process.exit(1); };

ws.onopen = async () => {
  ws.send(JSON.stringify({ mic: true, voice: true }));
  const delay = Math.round(Number(opt.delay) / 20); // frames of echo path
  const played = []; // what was played, frame by frame, for the echo
  let gain = null, overAt = null, overEnd = null, i = 0, askAt = 0.5;
  let playedRms = []; // her played voice's voiced frames, for the residue's gain
  for (let k = 0; ; k++) {
    const t = k * 0.02;
    // what the phone plays this frame
    let frame = new Float32Array(FRAME);
    if (queue.length >= FRAME) {
      frame = queue.slice(0, FRAME);
      queue = queue.slice(FRAME);
    }
    played.push(frame);
    let e = 0;
    for (const v of frame) e += v * v;
    if (e / FRAME > 1e-6) { // her voice, not the silence a socket may carry between her words (-60 dBFS)
      if (voiceAt === null) voiceAt = t, out.voice_at = +t.toFixed(3);
      lastVoice = t;
    }
    if (e / FRAME > 1e-7) playedRms.push(e / FRAME);
    // the microphone: silence, the question, the clip over her, her echo
    const mic = new Float32Array(FRAME);
    const askI = Math.round((t - askAt) * 16000);
    if (askI >= 0 && askI < ask.length) for (let j = 0; j < FRAME && askI + j < ask.length; j++) mic[j] += ask[askI + j];
    if (over && voiceAt !== null && overAt === null && t >= voiceAt + Number(opt.at)) overAt = t, out.over_at = +t.toFixed(3);
    if (overAt !== null) {
      const oi = Math.round((t - overAt) * 16000);
      if (oi < over.length) for (let j = 0; j < FRAME && oi + j < over.length; j++) mic[j] += over[oi + j];
      else if (overEnd === null) overEnd = t, out.over_end = +t.toFixed(3);
    }
    if (opt.residue !== "none" && k >= delay && playedRms.length > 25) {
      // the residue's gain from her played voice's voiced level so far (a canceller's steady leak)
      const lvl = 10 * Math.log10(playedRms.reduce((x, y) => x + y, 0) / playedRms.length);
      gain = 10 ** ((Number(opt.residue) - lvl) / 20);
      const ef = played[k - delay];
      for (let j = 0; j < FRAME; j++) mic[j] += ef[j] * gain;
    }
    const b = Buffer.alloc(FRAME * 2);
    for (let j = 0; j < FRAME; j++) b.writeInt16LE(Math.round(Math.max(-1, Math.min(1, mic[j])) * 32767), 2 * j);
    ws.send(b);
    // the trial's end: no voice in time, or she has stopped and the clip over her is done
    if (voiceAt === null && t > askAt + ask.length / 16000 + Number(opt.listen)) break;
    // (not while she is paused: she goes on after it, up to the pause's bound)
    const paused = pausedAt !== null && now() - pausedAt < 12;
    if (voiceAt !== null && lastVoice !== null && t - lastVoice > 4 && !paused && (!over || overEnd !== null || overAt === null)) break;
    if (t > 120) break;
    const wait = t0 + (k + 1) * 20 - performance.now();
    if (wait > 0) await new Promise((r) => setTimeout(r, wait));
  }
  ws.send(JSON.stringify({ mic: false, voice: false }));
  out.cut_at = cutAt === null ? null : +cutAt.toFixed(3);
  out.voice_end = lastVoice === null ? null : +lastVoice.toFixed(3);
  if (out.over_at !== undefined && cutAt !== null) {
    out.cut_after_onset_ms = Math.round((cutAt - out.over_at) * 1000);
    if (out.over_end !== undefined) out.cut_after_end_ms = Math.round((cutAt - out.over_end) * 1000);
  }
  out.cut = cutAt !== null;
  setTimeout(() => { console.log(JSON.stringify(out)); ws.close(); process.exit(0); }, 400);
};
