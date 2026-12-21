// The SIP log viewer: one phone's messages as a list or a ladder diagram, optionally
// with the other leg of the call (the far phone's log). It polls Svc.SIPLog once a second.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Svc, type LogSel, type PhoneState, type SIPMessage } from "./api";
import { Drawer, Tabs, tabId, useAction, useUI } from "./ui";

// The other leg of a call, learned while both phones were connected (the beacon pairs
// them). Kept for the session so both legs can still be shown after the call ends.
type Leg = { phoneId: string; callId: string };
const otherLeg = new Map<string, Leg>(); // "phoneId|callId" -> the other leg

// trackLegs remembers, for every call between two of our phones, the other leg (main.tsx
// calls it on every state change).
export function trackLegs(phones: PhoneState[]) {
  for (const p of phones) {
    for (const l of p.lines) {
      if (!l.callId || !l.peer) continue;
      const pl = phones.find((x) => x.id === l.peer!.id)?.lines[l.peer.line];
      if (!pl?.callId) continue;
      otherLeg.set(`${p.id}|${l.callId}`, { phoneId: l.peer.id, callId: pl.callId });
      otherLeg.set(`${l.peer.id}|${pl.callId}`, { phoneId: p.id, callId: l.callId });
    }
  }
}

type Row = SIPMessage & { phoneId: string };
const MAX = 5000;

// hms formats a microsecond Unix time as HH:MM:SS.mmm.
function hms(us: number): string {
  const d = new Date(us / 1000);
  return d.toTimeString().slice(0, 8) + "." + String(d.getMilliseconds()).padStart(3, "0");
}

// SIPLogView shows a phone's SIP messages (all, or one call's) with the other leg's when
// known. seq is the last message fetched: each poll asks only for newer ones.
export function SIPLogView(props: { phone: PhoneState; phones: PhoneState[]; callId: string; close: () => void }) {
  const { phone, phones } = props;
  const [msgs, setMsgs] = useState<SIPMessage[]>([]);
  const [peerMsgs, setPeerMsgs] = useState<Row[]>([]);
  const [callId, setCallId] = useState(props.callId);
  const [view, setView] = useState<"list" | "ladder">(props.callId ? "ladder" : "list");
  const [both, setBoth] = useState(true);
  const [selected, setSelected] = useState<Row | null>(null);
  const seq = useRef(0);
  const run = useAction();
  const ui = useUI();

  const leg = callId ? otherLeg.get(`${phone.id}|${callId}`) : undefined;
  const peerPhone = leg ? phones.find((p) => p.id === leg.phoneId) : undefined;

  // Poll our log incrementally, and the other leg (if any) as a whole.
  useEffect(() => {
    let stop = false;
    const tick = async () => {
      try {
        const add = (await Svc.SIPLog(phone.id, seq.current, "")) ?? [];
        if (add.length) {
          seq.current = add[add.length - 1].seq;
          setMsgs((m) => [...m, ...add].slice(-MAX));
        }
        if (leg && both) {
          const pm = (await Svc.SIPLog(leg.phoneId, 0, leg.callId)) ?? [];
          setPeerMsgs(pm.map((m) => ({ ...m, phoneId: leg.phoneId })));
        } else setPeerMsgs([]);
      } catch {
        /* phone removed */
      }
      if (!stop) setTimeout(tick, 1000);
    };
    tick();
    return () => {
      stop = true;
    };
  }, [phone.id, leg?.phoneId, leg?.callId, both]);

  // Calls in the log, newest first, labelled by their first request.
  const calls = useMemo(() => {
    const seen = new Map<string, SIPMessage>();
    for (const m of msgs) if (m.callId && !seen.has(m.callId)) seen.set(m.callId, m);
    return [...seen.values()].reverse();
  }, [msgs]);

  const rows: Row[] = useMemo(() => {
    const own = msgs.filter((m) => !callId || m.callId === callId).map((m) => ({ ...m, phoneId: phone.id }));
    return [...own, ...peerMsgs].sort((a, b) => a.time - b.time);
  }, [msgs, peerMsgs, callId]);

  const sel: LogSel[] = [{ phoneId: phone.id, callId }];
  if (leg && both) sel.push({ phoneId: leg.phoneId, callId: leg.callId });
  const exportAs = async (format: string) => {
    const path = await run(() => Svc.ExportSIPLog(sel, format));
    if (path) ui.toast(`Saved ${path}`, "info");
  };
  const clear = async () => {
    if (!(await ui.confirm("Clear SIP log", `Remove every captured message of ${phone.name}?`, "Clear"))) return;
    await run(() => Svc.ClearSIPLog(phone.id));
    seq.current = 0;
    setMsgs([]);
    setSelected(null);
  };
  const names = (id: string) => (id === phone.id ? phone.name : phones.find((p) => p.id === id)?.name ?? id);

  return (
    <Drawer title={<>☰ SIP log · {phone.name}</>} close={props.close} class="wide">
        <div class="log-tools">
          <select aria-label="Call" value={callId} onChange={(e) => { setCallId((e.target as HTMLSelectElement).value); setSelected(null); }}>
            <option value="">All messages ({msgs.length})</option>
            {calls.map((m) => (
              <option key={m.callId} value={m.callId}>
                {hms(m.time)} {m.method || m.summary} · {m.callId.slice(0, 12)}
              </option>
            ))}
          </select>
          <Tabs label="Show as" prefix="log" value={view} onChange={setView} tabs={[
            { id: "list", label: "List" },
            { id: "ladder", label: "Ladder", disabled: !callId, title: callId ? "" : "Pick a call first" },
          ]} />
          {leg && (
            <label class="check" title="Merge the other leg of this call (through the PBX)">
              <input type="checkbox" checked={both} onChange={(e) => setBoth((e.target as HTMLInputElement).checked)} />
              Both legs ({peerPhone?.name ?? "peer"})
            </label>
          )}
          <span class="grow" />
          <button onClick={() => exportAs("pcap")} title="Wireshark capture (messages as UDP, TLS/WS decrypted)">Export .pcap</button>
          <button onClick={() => exportAs("txt")}>Export .txt</button>
          <button class="danger" onClick={clear}>Clear</button>
        </div>

        <div class="log-body" role="tabpanel" aria-labelledby={tabId("log", view)}>
          {view === "list" || !callId ? (
            <div class="log-list">
              {rows.length === 0 && <div class="muted pad1">No messages yet.</div>}
              {rows.map((m) => (
                <button
                  key={`${m.phoneId}-${m.seq}`}
                  class={`plain log-row ${m.dir} ${selected === m ? "sel" : ""} ${m.status >= 400 ? "err" : ""}`}
                  aria-pressed={selected === m}
                  aria-label={`${hms(m.time)} ${m.dir === "out" ? "sent" : "received"} ${m.phoneId !== phone.id ? `by ${names(m.phoneId)} ` : ""}${m.summary}`}
                  onClick={() => setSelected(m)}
                >
                  <span class="t">{hms(m.time)}</span>
                  <span class="d">{m.dir === "out" ? "→" : "←"}</span>
                  {m.phoneId !== phone.id && <span class="who">{names(m.phoneId)}</span>}
                  <span class="s">{m.summary}</span>
                  <span class="c muted" title={m.callId}>{m.callId.slice(0, 8)}</span>
                </button>
              ))}
            </div>
          ) : (
            <Ladder rows={rows} ownId={phone.id} names={names} selected={selected} onSelect={setSelected} />
          )}
          {selected && (
            <div class="log-detail">
              <div class="muted">
                {names(selected.phoneId)} · {selected.dir === "out" ? `${selected.local} → ${selected.remote}` : `${selected.remote} → ${selected.local}`} · {selected.transport}
              </div>
              <pre>{selected.raw}</pre>
            </div>
          )}
        </div>
    </Drawer>
  );
}

// Ladder: our phone on the left, the other leg's phone on the right, remote addresses between.
function Ladder(props: { rows: Row[]; ownId: string; names: (id: string) => string; selected: Row | null; onSelect: (m: Row) => void }) {
  const { rows, ownId } = props;
  const peerId = rows.find((r) => r.phoneId !== ownId)?.phoneId;
  const remotes: string[] = [];
  for (const r of rows) if (!remotes.includes(r.remote)) remotes.push(r.remote);
  const cols = [ownId, ...remotes.map((a) => "addr:" + a), ...(peerId ? [peerId] : [])];
  const colW = 210, rowH = 30, top = 44, left = 96;
  const x = (c: string) => left + cols.indexOf(c) * colW + colW / 2;
  const width = left + cols.length * colW;
  const height = top + rows.length * rowH + 20;
  const label = (c: string) => (c.startsWith("addr:") ? c.slice(5) : props.names(c));
  return (
    <div class="ladder">
      <svg width={width} height={height}>
        {cols.map((c) => (
          <g key={c}>
            <text x={x(c)} y={18} class="lh">{label(c)}</text>
            <line x1={x(c)} y1={28} x2={x(c)} y2={height} class="life" />
          </g>
        ))}
        {rows.map((m, i) => {
          const y = top + i * rowH + 14;
          const a = m.phoneId, b = "addr:" + m.remote;
          const [from, to] = m.dir === "out" ? [a, b] : [b, a];
          const x1 = x(from), x2 = x(to);
          const dirn = x2 > x1 ? 1 : -1;
          const cls = `arrow ${m.status >= 400 ? "err" : m.status >= 200 ? "ok" : m.status > 0 ? "prov" : "req"} ${props.selected === m ? "sel" : ""}`;
          return (
            <g key={`${m.phoneId}-${m.seq}`} class={cls} onClick={() => props.onSelect(m)} tabIndex={0} role="button"
              aria-pressed={props.selected === m} aria-label={`${hms(m.time)} ${label(from)} to ${label(to)}: ${m.summary}`}
              onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); props.onSelect(m); } }}>
              <rect x={Math.min(x1, x2)} y={y - 16} width={Math.abs(x2 - x1)} height={rowH - 4} class="hit" />
              <text x={8} y={y + 4} class="tm">{hms(m.time).slice(3)}</text>
              <line x1={x1} y1={y} x2={x2 - dirn * 6} y2={y} />
              <polygon points={`${x2},${y} ${x2 - dirn * 8},${y - 4} ${x2 - dirn * 8},${y + 4}`} />
              <text x={(x1 + x2) / 2} y={y - 5} class="lbl">{m.summary.length > 34 ? m.summary.slice(0, 33) + "…" : m.summary}</text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}
