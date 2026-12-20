// Runs inside headless Chromium: one JsSIP WebRTC phone per page.
// Sends a sine tone (WebAudio) and measures what it receives.
import JsSIP from "jssip";

type Cfg = { wsUrl: string; uri: string; password: string; tone: number; autoAnswer: boolean };

const state = {
  registered: false,
  established: false,
  ended: false,
  error: "" as string,
  codec: "" as string,
  dtls: "" as string,
};

let ua: JsSIP.UA;
let session: any = null;
let ctx: AudioContext;
let local: MediaStream;
let analyser: AnalyserNode | null = null;

function attachRemote(pc: RTCPeerConnection) {
  pc.addEventListener("track", (ev) => {
    const stream = ev.streams[0] ?? new MediaStream([ev.track]);
    // Chromium only pulls WebRTC audio into WebAudio while a media element plays it
    const sink = document.createElement("audio");
    sink.srcObject = stream;
    sink.muted = true;
    sink.play().catch(() => {});
    const src = ctx.createMediaStreamSource(stream);
    analyser = ctx.createAnalyser();
    analyser.fftSize = 8192;
    src.connect(analyser);
  });
}

function watch(s: any) {
  session = s;
  s.on("peerconnection", (e: any) => attachRemote(e.peerconnection));
  s.on("confirmed", () => (state.established = true));
  s.on("accepted", () => (state.established = true));
  s.on("ended", () => (state.ended = true));
  s.on("failed", (e: any) => {
    state.ended = true;
    state.error = `failed: ${e.cause}`;
  });
}

async function start(cfg: Cfg) {
  ctx = new AudioContext();
  await ctx.resume();
  const osc = ctx.createOscillator();
  osc.frequency.value = cfg.tone;
  const gain = ctx.createGain();
  gain.gain.value = 0.3;
  const dest = ctx.createMediaStreamDestination();
  osc.connect(gain).connect(dest);
  osc.start();
  local = dest.stream;

  ua = new JsSIP.UA({
    sockets: [new JsSIP.WebSocketInterface(cfg.wsUrl)],
    uri: cfg.uri,
    password: cfg.password,
    register: true,
    session_timers: false,
  });
  ua.on("registered", () => (state.registered = true));
  ua.on("registrationFailed", (e: any) => (state.error = `registration failed: ${e.cause}`));
  ua.on("newRTCSession", (e: any) => {
    if (e.session.direction !== "incoming") return;
    watch(e.session);
    if (cfg.autoAnswer) e.session.answer({ mediaStream: local, pcConfig: { iceServers: [] } });
  });
  ua.start();
}

function call(target: string) {
  const s = ua.call(target, { mediaStream: local, pcConfig: { iceServers: [] } });
  watch(s);
  if (s.connection) attachRemote(s.connection);
}

function hangup() {
  try {
    session?.terminate();
  } catch {}
}

// dBFS at each requested frequency (peak within +-15 Hz)
function measure(freqs: number[]): number[] {
  if (!analyser) return freqs.map(() => -200);
  const bins = new Float32Array(analyser.frequencyBinCount);
  analyser.getFloatFrequencyData(bins);
  const hz = ctx.sampleRate / analyser.fftSize;
  return freqs.map((f) => {
    let best = -200;
    for (let i = Math.floor((f - 15) / hz); i <= Math.ceil((f + 15) / hz); i++) best = Math.max(best, bins[i] ?? -200);
    return best;
  });
}

async function stats() {
  const pc: RTCPeerConnection | undefined = session?.connection;
  if (!pc) return;
  const report = await pc.getStats();
  report.forEach((r: any) => {
    if (r.type === "codec" && r.mimeType?.startsWith("audio/")) state.codec ||= r.mimeType;
    if (r.type === "transport") state.dtls = `${r.dtlsState}/${r.srtpCipher ?? ""}`;
  });
}

function stop() {
  hangup();
  try {
    ua?.stop();
  } catch {}
}

(window as any).lab = { start, call, hangup, measure, stats, stop, state };
