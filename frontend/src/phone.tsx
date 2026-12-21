// A phone card: registration, lines and calls, dialing and DTMF, audio-check verdicts
// (who hears whom), and the per-call diagnostics. State comes in as props from main.tsx;
// actions call the Go side through Svc.
import { sourceLabel } from "./audio";
import { memo } from "preact/compat";
import { useEffect, useState } from "preact/hooks";
import { DTMF_MODES, Svc, type Audio, type ConfigView, type Line, type PhoneState, type Route } from "./api";
import { useAction, useUI } from "./ui";
import { KeyPanel } from "./emu";

const KEYS = ["1", "2", "3", "4", "5", "6", "7", "8", "9", "*", "0", "#"];
const DTMF_TEST = "1234567890*#";

// clock formats the time since a moment as m:ss (minutes keep counting past 59).
function clock(since: number | undefined, now: number): string {
  if (!since) return "";
  const s = Math.max(0, Math.floor((now - since) / 1000));
  const m = Math.floor(s / 60);
  return `${m}:${String(s % 60).padStart(2, "0")}`;
}

// regBadge is the registration badge's class and text.
function regBadge(p: PhoneState): { cls: string; text: string } {
  switch (p.reg) {
    case "registered":
      return { cls: "ok", text: `Registered${p.regTimeMs ? ` · ${p.regTimeMs} ms` : ""}` };
    case "registering":
      return { cls: "busy", text: p.regReason === "retrying" ? "Retrying…" : "Registering…" };
    case "failed":
      return { cls: "bad", text: `Failed${p.regCode ? " " + p.regCode : ""}${p.regReason ? " · " + p.regReason : ""}` };
    default:
      return { cls: "off", text: p.error ? `Offline · ${p.error}` : "Offline" };
  }
}

// lineName names the phone whose ID tone was heard (tones repeat every 14 phones),
// with its line when known: "Phone 2 L1", or "tone #N" for no phone of ours.
export function lineName(phones: PhoneState[], index: number, line: number): string {
  const who = phones.find((p) => p.index % 14 === index % 14);
  const name = who ? who.name : `tone #${index + 1}`;
  return line >= 0 ? `${name} L${line + 1}` : name;
}

// What we receive, in words.
function rxText(a: Audio, phones: PhoneState[]): { cls: string; text: string } {
  switch (a.status) {
    case "waiting":
      return { cls: "busy", text: "Rx: waiting for audio…" };
    case "silent":
      return { cls: "bad", text: "Rx: no audio ✗" };
    case "noise":
      return { cls: "warn", text: "Rx: audio, but no test beacon ⚠" };
  }
  if (a.hearOwn) return { cls: "warn", text: "Rx: own beacon (echo) ↺" };
  return { cls: "ok", text: `Rx: hearing ${lineName(phones, a.hearIndex, a.hearLine)} ✓` };
}

// Whether the far end hears us (decided by the app from every phone's Rx).
export function txText(a: Audio): { cls: string; text: string } {
  if (a.sourceError) return { cls: "bad", text: `Tx: sending silence (${a.sourceError})` };
  switch (a.tx) {
    case "off":
      return { cls: "muted", text: `Tx: sending ${sourceLabel(a.source)} (not checked)` };
    case "ok":
      return { cls: "ok", text: `Tx: heard by ${a.txBy} ✓` };
    case "echo":
      return { cls: "ok", text: "Tx: echoed back ✓" };
    case "fail":
      return { cls: "bad", text: `Tx: ${a.txBy} does not hear us ✗` };
    case "unknown":
      return { cls: "muted", text: "Tx: far end is not one of these phones" };
  }
  return { cls: "busy", text: "Tx: checking…" };
}

// `"Plain 1001" <sip:1001@host>` -> `Plain 1001 (1001)`; anything else unchanged.
export function prettyRemote(r: string | undefined): string {
  if (!r) return "";
  const m = r.match(/^\s*"?([^"<]*?)"?\s*<sips?:([^@>;]+)/);
  if (!m) return r;
  const [, name, user] = m;
  return name && name !== user ? `${name} (${user})` : user;
}

// lineText is a line's status line: state, remote party, timer.
function lineText(l: Line, now: number): string {
  const remote = prettyRemote(l.remote);
  switch (l.status) {
    case "dialing":
      return `Calling ${remote}…`;
    case "ringback":
      return l.early ? `Early media · ${remote}…` : `Ringing ${remote}…`;
    case "ringing":
      return l.early ? `Incoming (early media): ${remote}` : `Incoming: ${remote}`;
    case "answering":
      return `Answering ${remote}…`;
    case "connected":
      return `${remote}  ${clock(l.since, now)}`;
    case "held":
      return `On hold · ${remote}  ${clock(l.since, now)}`;
    case "ending":
      return "Hanging up…";
  }
  return "Ready";
}

// "dns → 127.0.0.1:5061" when the server was looked up or a proxy is used.
export function routeText(r: Route | null | undefined): string {
  if (!r || r.mode === "direct") return "";
  return `${r.mode === "proxy" ? "via proxy" : "DNS"} → ${r.using}`;
}

// STATUS_WORD is a line state in words, for line keys and screen readers.
export const STATUS_WORD: Record<string, string> = {
  idle: "idle", dialing: "calling", ringback: "ringing out", ringing: "incoming", answering: "answering",
  connected: "in call", held: "on hold", ending: "hanging up",
};

const mosClass = (m: number) => (m >= 4 ? "ok" : m >= 3.6 ? "warn" : "bad");

// cardRenders counts PhoneCard renders, for the UI test's render-rate measurement
// (window.svstCardRenders).
export const cardRenders = { n: 0 };
(globalThis as unknown as { svstCardRenders: typeof cardRenders }).svstCardRenders = cardRenders;

// PhoneCard is one phone. It keeps the selected line, the dial field, whether the
// diagnostics are open and the DTMF mode for the keypad.
type CardProps = {
  state: PhoneState;
  phones: PhoneState[];
  cfg: ConfigView;
  now: number;
  onGear: () => void;
  onLog: (callId: string) => void;
  onFocus?: () => void; // the card (or something in it) got the focus: it is the selected phone
  current?: boolean;
};

// PhoneCard re-renders only when something it shows changed (PLAN.md 8.4): before, every
// phone's update and every clock tick re-rendered all the cards (N² renders for N
// phones in calls).
export const PhoneCard = memo(PhoneCardView, sameCard);

// sameCard compares what a card shows: its own state and the config; the other phones'
// names, numbers and tones (verdicts, quick dial); the DTMF digits received by the lines
// its calls are connected to (diagnostics); and the clock only while one of its lines shows a timer. onGear and
// onLog are new functions on each render but always do the same for this phone.
export function sameCard(a: CardProps, b: CardProps): boolean {
  if (a.state !== b.state || a.cfg !== b.cfg || a.current !== b.current || roster(a.phones) !== roster(b.phones)) return false;
  for (const l of b.state.lines) {
    if (!l.peer) continue;
    // Diagnostics shows the DTMF digits the peer's line received, nothing else of it.
    const digits = (ps: PhoneState[]) => {
      const d = ps.find((p) => p.id === l.peer!.id)?.lines[l.peer!.line]?.dtmf;
      return d ? `${d.rfc4733}|${d.inband}|${d.info}` : "";
    };
    if (digits(a.phones) !== digits(b.phones)) return false;
  }
  const timing = b.state.lines.some((l) => l.since && (l.status === "connected" || l.status === "held"));
  return !timing || Math.floor(a.now / 1000) === Math.floor(b.now / 1000);
}

// roster is the part of the other phones a card shows, as a string to compare.
function roster(phones: PhoneState[]): string {
  return phones.map((p) => `${p.id}|${p.name}|${p.index}|${p.identity}`).join("\n");
}

function PhoneCardView(props: CardProps) {
  const { state: p, phones, cfg, now } = props;
  cardRenders.n++;
  const [sel, setSel] = useState(0);
  const [dial, setDial] = useState("");
  const [diag, setDiag] = useState(false);
  const slot = cfg.workspace.phones.find((s) => s.id === p.id);
  const profile = cfg.profiles.find((x) => x.id === slot?.profileId);
  const [dtmfMode, setDtmfMode] = useState<string>(profile?.dtmfMode || "rfc4733");
  const run = useAction();
  const ui = useUI();

  const lineIdx = Math.min(sel, p.lines.length - 1);
  const line = p.lines[lineIdx];
  const ringing = p.lines.find((l) => l.status === "ringing");
  const active = line.status !== "idle";
  const inCall = line.status === "connected" || line.status === "held";
  const badge = regBadge(p);
  const online = p.reg !== "offline";
  const webrtc = line.audio?.media === "dtls-srtp";
  const showAudio = inCall || (line.early && !!line.audio);
  // Another line of ours with an answered call: candidates for an attended transfer.
  const joinable = p.lines.filter((l) => l.index !== lineIdx && (l.status === "connected" || l.status === "held"));
  const mos = line.quality?.rxMos ?? 0;

  const call = async (target: string) => {
    target = target.trim();
    if (!target) return;
    // The number field is disabled during the call: keep the keyboard focus in the card.
    const fromField = (document.activeElement as HTMLElement | null)?.dataset.shortcut === "dial";
    const used = await run(() => Svc.Dial(p.id, lineIdx, target));
    if (used !== undefined) {
      setSel(used);
      setDial("");
      if (fromField) setTimeout(() => document.querySelector<HTMLElement>(`#card-${p.id} [data-shortcut="hangup"]`)?.focus(), 50);
    }
  };
  const sendDTMF = (digits: string) => run(() => Svc.SendDTMF(p.id, lineIdx, digits, dtmfMode));
  const key = (k: string) => {
    if (inCall) sendDTMF(k);
    else setDial((d) => d + k);
  };
  const transfer = async () => {
    const choices = others.map((o) => o.identity.split("@")[0]).join(", ");
    const target = await ui.prompt("Transfer", `Transfer L${lineIdx + 1} to (number or sip:uri)${choices ? ` – e.g. ${choices}` : ""}:`, "");
    if (target?.trim()) run(() => Svc.Transfer(p.id, lineIdx, target.trim()));
  };
  const power = async () => {
    if (online) {
      if (p.lines.some((l) => l.status !== "idle") && !(await ui.confirm("Disconnect", `${p.name} has active calls. Hang up and disconnect?`, "Disconnect"))) return;
      run(() => Svc.Disconnect(p.id));
    } else run(() => Svc.Connect(p.id));
  };

  const others = phones.filter((o) => o.id !== p.id);

  // When a call ends, the focused Hang up / Hold button is disabled and the browser drops
  // the focus to the page: put it on the number field instead (2.4.3).
  useEffect(() => {
    if (active) return;
    const el = document.activeElement as HTMLButtonElement | null;
    const card = document.getElementById(`card-${p.id}`);
    if (el === document.body || (el && card?.contains(el) && el.disabled)) {
      if (el === document.body && !card?.dataset.lastFocus) return;
      card?.querySelector<HTMLElement>('[data-shortcut="dial"]')?.focus();
    }
  }, [active]);

  return (
    <section id={`card-${p.id}`} class={`card ${ringing ? "ringing" : ""} ${props.current ? "current" : ""}`} aria-labelledby={`name-${p.id}`} tabIndex={-1} onFocusIn={(e) => { (e.currentTarget as HTMLElement).dataset.lastFocus = "1"; props.onFocus?.(); }}
      onFocusOut={(e) => {
        // Focus moved somewhere else (not dropped to nowhere): this card no longer had it last.
        const to = e.relatedTarget as Node | null;
        if (to && !(e.currentTarget as HTMLElement).contains(to)) delete (e.currentTarget as HTMLElement).dataset.lastFocus;
      }}>
      <div class="card-head">
        <div class="title">
          <span class="tone-dot" aria-hidden="true" title={`Beacon ${p.toneHz} Hz`} style={{ background: toneColor(p.index) }} />
          <h2 class="card-name" id={`name-${p.id}`}>{p.name}</h2>
          {p.emulation && <span class="model-badge" title={`${p.emulation.userAgent}\nMAC ${p.emulation.mac}\n${p.emulation.setup === "provisioned" ? "Provisioned" : "Manual setup"}`}>{p.emulation.name}</span>}
          <span class="muted">{p.identity}</span>
        </div>
        <div class="head-buttons">
          <button class={`icon ${diag ? "on" : ""}`} title="Diagnostics" aria-label={`Diagnostics, ${p.name}`} aria-pressed={diag} onClick={() => setDiag(!diag)}>📊</button>
          <button class="icon" title="SIP log" aria-label={`SIP log, ${p.name}`} onClick={() => props.onLog(line.callId ?? "")}>☰</button>
          <button class={`icon ${online ? "on" : ""}`} title={online ? "Disconnect" : "Connect"} aria-label={`${online ? "Disconnect" : "Connect"} ${p.name}`} onClick={power}>⏻</button>
          <button class="icon" title="Settings" data-shortcut="gear" aria-label={`Settings, ${p.name}`} onClick={props.onGear}>⚙</button>
        </div>
      </div>
      <div class={`badge ${badge.cls}`} title={badge.text}>{badge.text}</div>
      <div class="conn muted" title={[p.localAddr && `local ${p.localAddr}`, ...(p.route?.trace ?? [])].filter(Boolean).join("\n")}>
        {p.connection}
        {routeText(p.route) && <span> · {routeText(p.route)}</span>}
      </div>

      <div class="lcd">
        <div class="lcd-main">
          <span class="lcd-text" title={line.remote}>{lineText(line, now)}</span>
          {line.early && <span class="mos warn" title="Audio before the answer (183 Session Progress)">EARLY</span>}
          {inCall && mos > 0 && <span class={`mos ${mosClass(mos)}`} title="Estimated MOS of what we receive (E-model)">MOS {mos.toFixed(1)}</span>}
        </div>
        {line.audio && showAudio && (() => {
          const rx = rxText(line.audio, phones);
          const tx = txText(line.audio);
          return (
            <>
              <div class={`lcd-audio ${rx.cls}`}>{rx.text}</div>
              <div class={`lcd-audio ${tx.cls}`}>{tx.text}</div>
              <div class="lcd-small">
                {line.audio.codec.toUpperCase()} · {line.audio.media} · tx {line.audio.txPackets} / rx {line.audio.rxPackets}
              </div>
            </>
          );
        })()}
        {inCall && (line.dtmf.rfc4733 || line.dtmf.inband || line.dtmf.info) && (
          <div class="lcd-small">DTMF in: {[line.dtmf.rfc4733 && `${line.dtmf.rfc4733} (RTP)`, line.dtmf.inband && `${line.dtmf.inband} (tones)`, line.dtmf.info && `${line.dtmf.info} (INFO)`].filter(Boolean).join(" · ")}</div>
        )}
        {line.transfer && <div class="lcd-small">{line.transfer}</div>}
        {line.audioError && <div class="lcd-small bad" title={line.audioError}>Audio: {line.audioError}</div>}
        {line.recording && (
          <div class="lcd-small">
            {active ? "● Recording " : "Recorded "}
            <button class="plain rec-link" title={`Show ${line.recording} in the file manager`} onClick={() => run(() => Svc.ShowFile(line.recording!))}>
              {line.recording.split(/[\\/]/).pop()}
            </button>
          </div>
        )}
        {!active && line.last && <div class="lcd-small">Last call: {line.last}</div>}
      </div>

      {p.emulation && <KeyPanel state={p} onLine={setSel} />}

      <div class="lines" role="group" aria-label="Lines">
        {p.lines.map((l) => (
          <button key={l.index} class={`line-key ${l.index === lineIdx ? "sel" : ""}`} onClick={() => setSel(l.index)} title={l.status}
            aria-pressed={l.index === lineIdx} aria-label={`L${l.index + 1} ${STATUS_WORD[l.status] ?? l.status}`}>
            <span class={`led ${l.status}`} aria-hidden="true" />L{l.index + 1}
            {l.status !== "idle" && l.index !== lineIdx && <span class="line-word"> {STATUS_WORD[l.status] ?? l.status}</span>}
          </button>
        ))}
        <label class="auto" title="Answer incoming calls automatically">
          <input type="checkbox" checked={!!slot?.autoAnswer} onChange={(e) => run(() => Svc.SetAutoAnswer(p.id, (e.target as HTMLInputElement).checked))} />
          Auto-answer
        </label>
        <label class="auto" title="Answer with 183 + test beacon first (auto-answer waits 3 s)">
          <input type="checkbox" checked={!!slot?.earlyMedia} onChange={(e) => run(() => Svc.SetEarlyMedia(p.id, (e.target as HTMLInputElement).checked))} />
          Early
        </label>
      </div>

      <form class="dial" onSubmit={(e) => { e.preventDefault(); if (!active) call(dial); }}>
        <input
          aria-label={`Number to dial, ${p.name}`}
          data-shortcut="dial"
          placeholder={inCall ? "Dialpad sends DTMF" : "Number or sip:uri"}
          value={dial}
          disabled={inCall}
          onInput={(e) => setDial((e.target as HTMLInputElement).value)}
        />
        {dial && !inCall && <button type="button" class="icon" title="Clear" aria-label="Clear the number" onClick={() => setDial("")}>⌫</button>}
      </form>

      <div class="pad" role="group" aria-label={inCall ? "Dialpad (sends DTMF)" : "Dialpad"}>
        {KEYS.map((k) => (
          <button key={k} aria-label={k === "*" ? "star" : k === "#" ? "pound" : k} onClick={() => key(k)}>{k}</button>
        ))}
      </div>

      <div class="actions">
        {line.status === "ringing" ? (
          <button class="go" data-shortcut="answer" onClick={() => run(() => Svc.Answer(p.id, lineIdx))}>Answer</button>
        ) : (
          <button class="go" disabled={active || !dial.trim() || p.reg === "offline"} onClick={() => call(dial)}>Call</button>
        )}
        <button class="stop" data-shortcut="hangup" disabled={!active} onClick={() => run(() => Svc.Hangup(p.id, lineIdx))}>
          {line.status === "ringing" ? "Decline" : "Hang up"}
        </button>
        <button
          disabled={!inCall || webrtc}
          data-shortcut="hold"
          title={webrtc ? "Hold is not supported on WebRTC calls yet" : ""}
          onClick={() => run(() => Svc.Hold(p.id, lineIdx, line.status !== "held"))}
        >
          {line.status === "held" ? "Resume" : "Hold"}
        </button>
      </div>
      {inCall && (
        <div class="actions">
          <button title="Blind transfer (REFER): the far end calls someone else" onClick={transfer}>Transfer…</button>
          {joinable.map((o) => (
            <button key={o.index} title={`Attended transfer: connect this call's far end with L${o.index + 1}'s (REFER with Replaces)`}
              onClick={() => run(() => Svc.AttendedTransfer(p.id, lineIdx, o.index))}>
              Join L{lineIdx + 1}↔L{o.index + 1}
            </button>
          ))}
        </div>
      )}

      {ringing && ringing.index !== lineIdx && (
        <button class="ring-alert" data-shortcut="ring" onClick={() => setSel(ringing.index)}>Incoming on L{ringing.index + 1}: {prettyRemote(ringing.remote)}</button>
      )}

      {diag && (
        <Diagnostics line={line} phones={phones} dtmfMode={dtmfMode} setDtmfMode={setDtmfMode} onTest={() => sendDTMF(DTMF_TEST)}
          codecs={cfg.codecs.filter((c) => c.available).map((c) => c.name)} webrtc={webrtc}
          onReinvite={(codec) => run(() => Svc.Reinvite(p.id, lineIdx, codec))} />
      )}

      {others.length > 0 && (
        <div class="quick" role="group" aria-label="Quick dial">
          <span class="muted" aria-hidden="true">Call</span>
          {others.map((o) => {
            const user = o.identity.split("@")[0];
            return (
              <button key={o.id} disabled={p.reg === "offline"} title={`Dial ${user}`} aria-label={`Call ${o.name} (${user})`} onClick={() => call(user)}>
                <span class="tone-dot" aria-hidden="true" style={{ background: toneColor(o.index) }} />
                {o.name}
              </button>
            );
          })}
        </div>
      )}
    </section>
  );
}

const ms = (v: number | undefined) => (v ? `${v} ms` : "–");
const pct = (v: number) => `${v.toFixed(1)}%`;

// Diagnostics is a call's detail view: codec (and switching it), quality, timing, RTCP.
function Diagnostics(props: {
  line: Line;
  phones: PhoneState[];
  dtmfMode: string;
  setDtmfMode: (m: string) => void;
  onTest: () => void;
  codecs: string[];
  webrtc: boolean;
  onReinvite: (codec: string) => void;
}) {
  const { line, phones } = props;
  const [codec, setCodec] = useState("");
  const tm = line.timer;
  const q = line.quality;
  const t = line.timing;
  const inCall = line.status === "connected" || line.status === "held";
  // DTMF as received by the phone at the other end, when it is one of ours.
  const peer = line.peer ? phones.find((p) => p.id === line.peer!.id)?.lines[line.peer.line] : undefined;
  return (
    <div class="diag">
      <table>
        <tbody>
          {q && (
            <>
              <tr><th>RTP</th><td colSpan={2}>{q.local || "?"} ⇄ {q.remote || "?"}</td></tr>
              <tr><th></th><th>Rx (we get)</th><th>Tx (far end gets)</th></tr>
              <tr><th>Loss</th><td>{q.rtcpSent ? `${pct(q.rxLossPct)} (${q.rxLost})` : "–"}</td><td>{q.rtcpRecv ? `${pct(q.txLossPct)} (${q.txLost})` : "no RTCP"}</td></tr>
              <tr><th>Jitter</th><td>{q.rtcpSent ? `${q.rxJitterMs.toFixed(1)} ms` : "–"}</td><td>{q.rtcpRecv ? `${q.txJitterMs.toFixed(1)} ms` : "–"}</td></tr>
              <tr><th>MOS</th><td class={q.rxMos ? mosClass(q.rxMos) : ""}>{q.rxMos ? q.rxMos.toFixed(2) : "–"}</td><td class={q.txMos ? mosClass(q.txMos) : ""}>{q.txMos ? q.txMos.toFixed(2) : "–"}</td></tr>
              <tr><th>RTT</th><td colSpan={2}>{q.rtcpRecv ? `${q.rttMs.toFixed(2)} ms` : "–"} <span class="muted">· RTCP sent {q.rtcpSent} / received {q.rtcpRecv}</span></td></tr>
            </>
          )}
          {!q && <tr><td colSpan={3} class="muted">{inCall ? "Waiting for media…" : "Stats appear during a call; timings stay after it."}</td></tr>}
          <tr><th>Timing</th><td colSpan={2}>ring {ms(t.ringMs)} · answer {ms(t.answerMs)} · first RTP {ms(t.firstRtpMs)} · beacon {ms(t.toneMs)} · BYE {ms(t.byeMs)}</td></tr>
          {tm && (
            <tr><th>Session timer</th><td colSpan={2} class={tm.error ? "bad" : ""}>
              {tm.expires ? `${tm.expires} s · refreshed by ${tm.refresher === "us" ? `us (${tm.method})` : "the far end"} · ${tm.refreshes} refresh${tm.refreshes === 1 ? "" : "es"}` : ""}
              {tm.error && ` ${tm.error}`}
            </td></tr>
          )}
          <tr><th>DTMF</th><td colSpan={2}>sent <code>{line.dtmf.sent || "–"}</code></td></tr>
          <tr><th></th><th>We received</th><th>{line.peer ? `${line.peer.name} L${line.peer.line + 1} received` : "Far end received"}</th></tr>
          <tr><th>RTP</th><td><code>{line.dtmf.rfc4733 || "–"}</code></td><td><code>{peer ? peer.dtmf.rfc4733 || "–" : "?"}</code></td></tr>
          <tr><th>Tones</th><td><code>{line.dtmf.inband || "–"}</code></td><td><code>{peer ? peer.dtmf.inband || "–" : "?"}</code></td></tr>
          <tr><th>INFO</th><td><code>{line.dtmf.info || "–"}</code></td><td><code>{peer ? peer.dtmf.info || "–" : "?"}</code></td></tr>
        </tbody>
      </table>
      <div class="diag-dtmf">
        <select aria-label="DTMF method" value={props.dtmfMode} onChange={(e) => props.setDtmfMode((e.target as HTMLSelectElement).value)} title="How the dialpad sends DTMF">
          {DTMF_MODES.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
        </select>
        <button disabled={line.status !== "connected"} onClick={props.onTest} title={`Send ${DTMF_TEST}`}>Test DTMF</button>
      </div>
      <div class="diag-dtmf">
        <select aria-label="Codec to switch to" value={codec} onChange={(e) => setCodec((e.target as HTMLSelectElement).value)} title="Codec to switch to">
          <option value="">same codecs (refresh)</option>
          {props.codecs.map((c) => <option key={c} value={c}>switch to {c.toUpperCase()}</option>)}
        </select>
        <button disabled={line.status !== "connected" || props.webrtc} title={props.webrtc ? "re-INVITE is not supported on WebRTC calls yet" : "Send a re-INVITE"}
          onClick={() => props.onReinvite(codec)}>Re-INVITE</button>
      </div>
    </div>
  );
}

// A stable colour per phone index, shared by the card dot and quick-dial buttons.
export function toneColor(i: number): string {
  return `hsl(${(i * 67) % 360} 70% 60%)`;
}
