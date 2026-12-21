// The PBX console (Phase 7): connections (AMI, ARI, event socket), a command line, the
// live event list (from the batched "pbx" event) and ARI's channel/bridge views.
// `kept` holds what should survive closing and reopening the panel.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import {
  Svc, errText, normPBXEvent, onPBX,
  type ARIViews, type ConfigView, type PBXConn, type PBXConnView, type PBXEvent, type PBXResponse, type PhoneState,
} from "./api";
import { Drawer, Modal, Tabs, tabId, useAction, useUI } from "./ui";

// The PBX console (Phase 7): AMI, ARI and the FreeSWITCH event socket.

const KIND_NAME: Record<string, string> = { ami: "AMI", ari: "ARI", esl: "Event socket" };
const DEFAULT_PORT: Record<string, number> = { ami: 5038, ari: 8088, esl: 8021 };

// Command presets; "change" ones need the connection to allow changes.
const PRESETS: Record<string, { cmd: string; change?: boolean }[]> = {
  ami: [
    { cmd: "core show channels" }, { cmd: "core show version" }, { cmd: "pjsip show endpoints" },
    { cmd: "pjsip show contacts" }, { cmd: "pjsip show registrations" }, { cmd: "CoreShowChannels" },
    { cmd: "PJSIPShowEndpoints" }, { cmd: "PJSIPShowRegistrationsOutbound" }, { cmd: "Status" },
    { cmd: "Originate Channel=Local/9196@lab Application=Wait Data=10 Async=true", change: true },
    { cmd: "Hangup Channel=<channel>", change: true },
  ],
  esl: [
    { cmd: "status" }, { cmd: "show channels" }, { cmd: "show calls" }, { cmd: "show registrations" },
    { cmd: "sofia status" }, { cmd: "sofia status profile trunks" }, { cmd: "sofia status gateway" }, { cmd: "version" },
    { cmd: "originate loopback/9196/default &park", change: true },
    { cmd: "uuid_kill <uuid>", change: true },
  ],
  ari: [
    { cmd: "GET /asterisk/info" }, { cmd: "GET /channels" }, { cmd: "GET /bridges" }, { cmd: "GET /endpoints" },
    { cmd: "GET /applications" }, { cmd: "GET /deviceStates" },
    { cmd: "POST /channels endpoint=Local/9196@lab app=lab-ari", change: true },
    { cmd: "DELETE /channels/<id>", change: true },
  ],
};

const MAX_EVENTS = 3000;

// Kept while the panel is closed: events, the selected connection, history, responses.
type Answer = { cmd: string; at: number; resp?: PBXResponse; error?: string };
const kept = {
  sel: "",
  tab: "console" as "console" | "events" | "views",
  events: new Map<string, PBXEvent[]>(),
  history: [] as string[],
  answers: new Map<string, Answer[]>(),
  filter: "",
};

// hms formats a microsecond Unix time as HH:MM:SS.mmm.
function hms(us: number): string {
  const d = new Date(us / 1000);
  return d.toTimeString().slice(0, 8) + "." + String(d.getMilliseconds()).padStart(3, "0");
}

// addEvents appends a connection's new events to `kept` (by sequence number, so a
// batch seen twice isn't added twice), keeping the last MAX_EVENTS.
function addEvents(id: string, add: PBXEvent[]) {
  const have = kept.events.get(id) ?? [];
  const last = have.length ? have[have.length - 1].seq : 0;
  const fresh = add.filter((e) => e.seq > last);
  if (fresh.length) kept.events.set(id, [...have, ...fresh].slice(-MAX_EVENTS));
}

// PBXPanel lists the connections and shows the selected one's console, events or ARI
// views. live holds each connection's state from "pbx" events; tick re-renders when
// events arrive.
export function PBXPanel(props: { cfg: ConfigView; phones: PhoneState[]; close: () => void; onPhone: (id: string) => void }) {
  const run = useAction();
  const ui = useUI();
  const conns = props.cfg.pbx;
  const [sel, setSel] = useState(kept.sel && conns.some((c) => c.conn.id === kept.sel) ? kept.sel : conns[0]?.conn.id ?? "");
  const [tab, setTab] = useState(kept.tab);
  const [live, setLive] = useState<Record<string, { connected: boolean; error: string; dropped: number }>>({});
  const [, setTick] = useState(0);
  const [edit, setEdit] = useState<{ conn: PBXConn; copy: boolean } | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => { kept.sel = sel; kept.tab = tab; }, [sel, tab]);

  // Live state: connection changes and new events arrive as "pbx" events.
  useEffect(() => {
    const off = onPBX((u) => {
      addEvents(u.id, u.events);
      setLive((m) => ({ ...m, [u.id]: { connected: u.connected, error: u.error, dropped: u.dropped } }));
      setTick((t) => t + 1);
    });
    Svc.PBXConnections().then((vs) => {
      const m: Record<string, { connected: boolean; error: string; dropped: number }> = {};
      for (const v of vs ?? []) m[v.conn.id] = { connected: v.connected, error: v.error, dropped: 0 };
      setLive(m);
    });
    return off;
  }, []);

  const view: PBXConnView | undefined = conns.find((c) => c.conn.id === sel);
  const state = (v: PBXConnView) => live[v.conn.id] ?? { connected: v.connected, error: v.error, dropped: 0 };
  const connected = view ? state(view).connected : false;

  // Catch up on events that arrived while the panel was closed.
  useEffect(() => {
    if (!sel || !connected) return;
    const have = kept.events.get(sel) ?? [];
    Svc.PBXEvents(sel, have.length ? have[have.length - 1].seq : 0).then((es) => {
      addEvents(sel, (es ?? []).map(normPBXEvent));
      setTick((t) => t + 1);
    });
  }, [sel, connected]);

  const connect = async () => {
    if (!view) return;
    setBusy(true);
    await run(() => Svc.PBXConnect(view.conn.id));
    setBusy(false);
  };
  const disconnect = () => view && run(() => Svc.PBXDisconnect(view.conn.id));
  const setAllow = async (on: boolean) => {
    if (!view) return;
    if (on && !(await ui.confirm("Allow changes", `Let the console send commands that change ${view.conn.name}'s PBX (originate, hang up, reload…)?`, "Allow changes"))) return;
    await run(() => Svc.PBXSetAllowChanges(view.conn.id, on));
  };
  const remove = async () => {
    if (!view || view.conn.preset || !(await ui.confirm("Delete connection", `Delete ${view.conn.name}?`, "Delete"))) return;
    if ((await run(async () => { await Svc.DeletePBX(view.conn.id); return true; })) && conns[0]) setSel(conns[0].conn.id);
  };
  const newConn = () => setEdit({ conn: { id: "", name: "", kind: "ami" as PBXConn["kind"], host: "", port: 0, user: "", tls: false, caFile: "", insecure: false, app: "", allowChanges: false, preset: false } as PBXConn, copy: false });

  return (
    <Drawer title={<>☎ PBX console</>} close={props.close} class="wide pbx">
        <div class="pbx-body">
          <div class="pbx-conns">
            {conns.map((v) => {
              const s = state(v);
              return (
                <button key={v.conn.id} class={`pbx-conn ${v.conn.id === sel ? "sel" : ""}`} aria-pressed={v.conn.id === sel} onClick={() => setSel(v.conn.id)} title={`${v.conn.host}:${v.conn.port || DEFAULT_PORT[v.conn.kind]}${v.conn.user ? " as " + v.conn.user : ""}`}>
                  <span class={`dot ${s.connected ? "on" : s.error ? "err" : ""}`} />
                  <span class="grow">{v.conn.name}</span>
                  <span class="muted small">{s.connected ? "connected · " : s.error ? "error · " : ""}{v.conn.allowChanges ? "changes" : "read-only"}</span>
                </button>
              );
            })}
            <button onClick={newConn}>＋ New connection</button>
          </div>

          {view ? (
            <div class="pbx-main">
              <div class="log-tools">
                <strong>{KIND_NAME[view.conn.kind]}</strong>
                <span class="muted">{view.conn.host}:{view.conn.port || DEFAULT_PORT[view.conn.kind]}{view.conn.user && ` · ${view.conn.user}`}{view.conn.app && ` · app ${view.conn.app}`}</span>
                {/* One button whose label changes, so the keyboard focus stays on it; busy is
                    aria-disabled (a disabled button would drop the focus). */}
                <button class={connected ? "" : "primary"} aria-disabled={busy} onClick={() => { if (!busy) (connected ? disconnect : connect)(); }}>
                  {connected ? "Disconnect" : busy ? "Connecting…" : "Connect"}
                </button>
                <label class="check" title="Off: only commands that read (show, list, GET…) are sent">
                  <input type="checkbox" checked={view.conn.allowChanges} onChange={(e) => setAllow((e.target as HTMLInputElement).checked)} />
                  Allow changes
                </label>
                <span class="grow" />
                <button onClick={() => setEdit({ conn: { ...view.conn }, copy: view.conn.preset })}>{view.conn.preset ? "Copy…" : "Edit…"}</button>
                {!view.conn.preset && <button class="danger" onClick={remove}>Delete</button>}
              </div>
              {state(view).error && <div class="bad small">{state(view).error}</div>}
              {view.warning && <div class="warn small">⚠ {view.warning}</div>}
              {!view.hasPassword && !view.conn.preset && <div class="warn small">No password stored for this connection.</div>}

              <Tabs label="PBX console view" prefix="pbx" value={tab} onChange={setTab} tabs={[
                { id: "console", label: "Commands" },
                { id: "events", label: `Events (${(kept.events.get(sel) ?? []).length})` },
                ...(view.conn.kind === "ari" ? [{ id: "views" as const, label: "Channels & bridges" }] : []),
              ]} />

              <div role="tabpanel" class="pbx-tab" aria-labelledby={tabId("pbx", tab)}>
                {tab === "console" && <CommandView key={sel} view={view} connected={connected} />}
                {tab === "events" && (
                  <EventsView key={sel} id={sel} events={kept.events.get(sel) ?? []} dropped={state(view).dropped} phones={props.phones} onPhone={props.onPhone}
                    clear={() => { kept.events.set(sel, []); setTick((t) => t + 1); }} />
                )}
                {tab === "views" && view.conn.kind === "ari" && <ARIViewsView key={sel} view={view} connected={connected} />}
              </div>
            </div>
          ) : (
            <div class="empty">No connections.</div>
          )}
        </div>
        {edit && <ConnForm conn={edit.conn} copy={edit.copy} hasPassword={!!view?.hasPassword && !edit.copy && !!edit.conn.id} close={() => setEdit(null)} saved={(id) => { setEdit(null); setSel(id); }} />}
    </Drawer>
  );
}

// CommandView is the command line: history (arrow keys), the answers so far, and the
// read-only refusals.
function CommandView(props: { view: PBXConnView; connected: boolean }) {
  const { view } = props;
  const id = view.conn.id;
  const [cmd, setCmd] = useState("");
  const [answers, setAnswers] = useState<Answer[]>(kept.answers.get(id) ?? []);
  const [hpos, setHpos] = useState(-1);
  const [sending, setSending] = useState(false);
  const out = useRef<HTMLDivElement>(null);

  useEffect(() => { kept.answers.set(id, answers.slice(-50)); }, [answers]);
  useEffect(() => { out.current?.scrollTo(0, out.current.scrollHeight); }, [answers.length]);

  const send = async (text = cmd) => {
    text = text.trim();
    if (!text || sending) return;
    kept.history = [text, ...kept.history.filter((h) => h !== text)].slice(0, 100);
    setHpos(-1);
    setSending(true);
    const a: Answer = { cmd: text, at: Date.now() };
    try {
      const r = await Svc.PBXCommand(id, text);
      if (r.refused) a.error = r.refused;
      else a.resp = r;
    } catch (e) {
      a.error = errText(e);
    }
    setSending(false);
    setAnswers((x) => [...x, a]);
  };
  const key = (e: KeyboardEvent) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      send();
    } else if (e.key === "ArrowUp" && !cmd.includes("\n")) {
      const n = Math.min(hpos + 1, kept.history.length - 1);
      if (n >= 0) { setHpos(n); setCmd(kept.history[n]); }
      e.preventDefault();
    } else if (e.key === "ArrowDown" && !cmd.includes("\n")) {
      const n = hpos - 1;
      setHpos(Math.max(n, -1));
      setCmd(n >= 0 ? kept.history[n] : "");
      e.preventDefault();
    }
  };
  const hint = {
    ami: "A CLI command (core show channels), an action with fields (PJSIPShowEndpoint Endpoint=1001), or Key: Value lines.",
    esl: "An API command (status, sofia status). Start with / for a raw event-socket command (/event plain CHANNEL_ANSWER).",
    ari: "METHOD /path key=value… (GET by default; key=value goes in the query string).",
  }[view.conn.kind as string];

  return (
    <div class="pbx-cmd">
      <div class="pbx-out" ref={out}>
        {answers.length === 0 && <div class="muted pad1">{hint}</div>}
        {answers.map((a, i) => (
          <div key={i} class="pbx-answer">
            <div class="log-tools">
              <button class="plain link" onClick={() => setCmd(a.cmd)} title="Edit again"><code>› {a.cmd}</code></button>
              <span class="grow" />
              {a.error ? <span class="pill fail">{a.error.includes("read-only") ? "refused" : "error"}</span> : <span class={`pill ${a.resp?.ok ? "pass" : "fail"}`}>{a.resp?.ok ? "OK" : a.resp?.status ? `HTTP ${a.resp.status}` : "error"}</span>}
            </div>
            {a.error && <div class="bad small">{a.error}</div>}
            {a.resp && <AnswerBody r={a.resp} />}
          </div>
        ))}
      </div>
      <div class="pbx-input">
        <select aria-label="Preset commands" value="" onChange={(e) => { const v = (e.target as HTMLSelectElement).value; if (v) setCmd(v); }}>
          <option value="">Presets…</option>
          {(PRESETS[view.conn.kind] ?? []).map((p) => (
            <option key={p.cmd} value={p.cmd} disabled={p.change && !view.conn.allowChanges}>{p.change ? "✎ " : ""}{p.cmd}</option>
          ))}
        </select>
        <textarea aria-label="Command" class="code" rows={Math.min(6, cmd.split("\n").length)} spellcheck={false} value={cmd} placeholder={props.connected ? "Command (Enter sends, Shift+Enter new line, ↑ history)" : "Connect first"}
          onInput={(e) => setCmd((e.target as HTMLTextAreaElement).value)} onKeyDown={key} />
        <button class="primary" disabled={!props.connected || sending || !cmd.trim()} onClick={() => send()}>{sending ? "…" : "Send"}</button>
      </div>
    </div>
  );
}

// AnswerBody shows one answer: its text, or its fields as a table.
function AnswerBody(props: { r: PBXResponse }) {
  const { r } = props;
  const fields = Object.entries(r.fields ?? {}).filter(([k]) => k !== "ActionID" && k !== "Response");
  const events = r.events ?? [];
  return (
    <div>
      {r.text && <pre>{r.text}</pre>}
      {!r.text && fields.length > 0 && <pre>{fields.map(([k, v]) => `${k}: ${v}`).join("\n")}</pre>}
      {events.length > 0 && (
        <details open={events.length <= 5}>
          <summary>{events.length} item{events.length === 1 ? "" : "s"}</summary>
          {events.map((e, i) => <pre key={i}>{e.raw}</pre>)}
        </details>
      )}
    </div>
  );
}

// EventsView is the live event list: a filter, "only my phones", pause (a frozen copy
// while new events keep arriving), and the expanded event. It follows the end unless
// you scrolled up.
function EventsView(props: { id: string; events: PBXEvent[]; dropped: number; phones: PhoneState[]; onPhone: (id: string) => void; clear: () => void }) {
  const run = useAction();
  const ui = useUI();
  const [filter, setFilter] = useState(kept.filter);
  const [paused, setPaused] = useState<PBXEvent[] | null>(null);
  const [mine, setMine] = useState(false);
  const [open, setOpen] = useState<number | null>(null);
  const list = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);

  useEffect(() => { kept.filter = filter; }, [filter]);
  const shown = useMemo(() => {
    const f = filter.toLowerCase();
    return (paused ?? props.events).filter((e) => (!mine || e.phones.length > 0) && (!f || (e.name + "\n" + e.raw).toLowerCase().includes(f)));
  }, [props.events, paused, filter, mine]);
  useEffect(() => {
    if (atEnd.current && list.current) list.current.scrollTop = list.current.scrollHeight;
  }, [shown.length]);
  const names = useMemo(() => new Map(props.phones.map((p) => [p.id, p.name])), [props.phones]);
  const sel = open !== null ? shown.find((e) => e.seq === open) : undefined;
  const exportEvents = async () => {
    const path = await run(() => Svc.ExportPBXEvents(props.id, filter));
    if (path) ui.toast(`Saved ${path}`, "info");
  };

  return (
    <div class="log-body">
      <div class="log-tools">
        <input class="grow" aria-label="Filter events" placeholder="Filter (name or text)" value={filter} onInput={(e) => setFilter((e.target as HTMLInputElement).value)} />
        <label class="check"><input type="checkbox" checked={mine} onChange={() => setMine(!mine)} /> Our phones only</label>
        <button onClick={() => setPaused(paused ? null : props.events)}>{paused ? "▶ Resume" : "❚❚ Pause"}</button>
        <button onClick={props.clear}>Clear</button>
        <button onClick={exportEvents}>Export…</button>
        <span class="muted small">{shown.length} shown{props.dropped > 0 && ` · ${props.dropped} dropped`}</span>
      </div>
      <div class="log-list" ref={list} onScroll={(e) => {
        const el = e.target as HTMLDivElement;
        atEnd.current = el.scrollTop + el.clientHeight >= el.scrollHeight - 20;
      }}>
        {shown.map((e) => (
          <div key={e.seq} class={`log-row ${open === e.seq ? "sel" : ""}`}>
            <button class="plain log-main" aria-expanded={open === e.seq} onClick={() => setOpen(open === e.seq ? null : e.seq)}>
              <span class="t">{hms(e.time)}</span>
              <span class="d">{e.name}</span>
              <span class="s muted">{summary(e)}</span>
            </button>
            {e.phones.map((p) => (
              <button key={p} class="plain who link" title="Show this phone" onClick={() => props.onPhone(p)}>☎ {names.get(p) ?? p}</button>
            ))}
          </div>
        ))}
        {shown.length === 0 && <div class="muted pad1">{props.events.length ? "No event matches the filter." : "No events yet."}</div>}
      </div>
      {sel && (
        <div class="log-detail">
          <strong>{sel.name}</strong> <span class="muted">{hms(sel.time)}</span>
          <pre>{sel.raw}</pre>
        </div>
      )}
    </div>
  );
}

// The most telling fields of an event, for its row.
function summary(e: PBXEvent): string {
  const f = e.fields;
  const pick = ["Channel", "channel.name", "Channel-Name", "Endpoint", "endpoint.resource", "Peer", "ChannelStateDesc", "Channel-State",
    "Answer-State", "Cause", "Hangup-Cause", "cause_txt", "Status", "ContactStatus", "Exten", "Caller-Destination-Number", "bridge.id", "Application"];
  const out: string[] = [];
  for (const k of pick) if (f[k] && out.length < 4) out.push(`${k.split(".")[0]}=${f[k]}`);
  return out.join("  ");
}

// ARIViewsView shows ARI's channels, bridges and endpoints, refreshed every few
// seconds while auto is on.
function ARIViewsView(props: { view: PBXConnView; connected: boolean }) {
  const run = useAction();
  const ui = useUI();
  const id = props.view.conn.id;
  const [v, setV] = useState<ARIViews | null>(null);
  const [err, setErr] = useState("");
  const [auto, setAuto] = useState(true);

  const load = async () => {
    try {
      const x = await Svc.PBXViews(id);
      setV({ channels: x.channels ?? [], bridges: x.bridges ?? [], endpoints: x.endpoints ?? [] });
      setErr("");
    } catch (e) {
      setErr(errText(e));
    }
  };
  useEffect(() => {
    if (!props.connected) return;
    load();
    if (!auto) return;
    const t = setInterval(load, 2000);
    return () => clearInterval(t);
  }, [props.connected, auto]);

  const hangup = async (ch: string, name: string) => {
    if (!(await ui.confirm("Hang up", `Hang up ${name}?`, "Hang up"))) return;
    await run(() => Svc.PBXCommand(id, `DELETE /channels/${encodeURIComponent(ch)}`));
    load();
  };

  if (!props.connected) return <div class="muted pad1">Connect to see the channels, bridges and endpoints.</div>;
  return (
    <div class="pbx-views">
      <div class="log-tools">
        <button onClick={load}>↻ Refresh</button>
        <label class="check"><input type="checkbox" checked={auto} onChange={() => setAuto(!auto)} /> Every 2 s</label>
        {err && <span class="bad small">{err}</span>}
      </div>
      {v && (
        <>
          <h4>Channels ({v.channels.length})</h4>
          <table class="diag">
            <thead><tr><th>Name</th><th>State</th><th>Caller</th><th>Connected</th><th>Dialplan</th><th /></tr></thead>
            <tbody>
              {v.channels.map((c) => (
                <tr key={c.id} title={c.id}>
                  <td>{c.name}</td><td>{c.state}</td><td>{c.caller}</td><td>{c.connected}</td><td>{c.dialplan}</td>
                  <td>{props.view.conn.allowChanges && <button class="danger small" onClick={() => hangup(c.id, c.name)}>Hang up</button>}</td>
                </tr>
              ))}
              {v.channels.length === 0 && <tr><td colSpan={6} class="muted">No channels</td></tr>}
            </tbody>
          </table>
          <h4>Bridges ({v.bridges.length})</h4>
          <table class="diag">
            <thead><tr><th>ID</th><th>Name</th><th>Type</th><th>Technology</th><th>Channels</th></tr></thead>
            <tbody>
              {v.bridges.map((b) => (
                <tr key={b.id}><td>{b.id}</td><td>{b.name}</td><td>{b.type}</td><td>{b.technology}</td>
                  <td>{(b.channels ?? []).map((c) => v.channels.find((x) => x.id === c)?.name ?? c).join(", ")}</td></tr>
              ))}
              {v.bridges.length === 0 && <tr><td colSpan={5} class="muted">No bridges</td></tr>}
            </tbody>
          </table>
          <h4>Endpoints ({v.endpoints.length})</h4>
          <table class="diag">
            <thead><tr><th>Endpoint</th><th>State</th><th>Channels</th></tr></thead>
            <tbody>
              {v.endpoints.map((e) => (
                <tr key={e.technology + e.resource}><td>{e.technology}/{e.resource}</td><td class={e.state === "online" ? "ok" : "muted"}>{e.state}</td><td>{(e.channels ?? []).length || ""}</td></tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </div>
  );
}

// ConnForm adds or edits a PBX connection (a copy of a lab preset starts from it). The
// password is only sent when setPassword is on.
function ConnForm(props: { conn: PBXConn; copy: boolean; hasPassword: boolean; close: () => void; saved: (id: string) => void }) {
  const run = useAction();
  const [c, setC] = useState<PBXConn>({ ...props.conn, name: props.copy ? `${props.conn.name} (copy)` : props.conn.name });
  const [pw, setPw] = useState("");
  const [setPassword, setSetPassword] = useState(!props.hasPassword);
  const upd = (p: Partial<PBXConn>) => setC({ ...c, ...p });
  const str = (k: keyof PBXConn) => ({ value: String(c[k] ?? ""), onInput: (e: Event) => upd({ [k]: (e.target as HTMLInputElement).value } as Partial<PBXConn>) });
  const save = async () => {
    const saved = await run(() => Svc.SavePBX({ ...c, id: props.copy ? "" : c.id, preset: false, port: Number(c.port) || 0 }, pw, setPassword));
    if (saved) props.saved(saved.id);
  };
  return (
    <Modal title={props.conn.id && !props.copy ? "Edit connection" : "New PBX connection"} close={props.close} onSubmit={save}>
        <label>Name <input {...str("name")} placeholder="e.g. Office PBX AMI" /></label>
        <div class="row">
          <label>Kind
            <select aria-label="Kind" value={c.kind} onChange={(e) => upd({ kind: (e.target as HTMLSelectElement).value as PBXConn["kind"], tls: false })}>
              <option value="ami">Asterisk AMI</option>
              <option value="ari">Asterisk ARI</option>
              <option value="esl">FreeSWITCH event socket</option>
            </select>
          </label>
        </div>
        <div class="row">
          <label class="grow">Host <input {...str("host")} placeholder="pbx.example.com" /></label>
          <label class="narrow">Port <input type="number" value={c.port || ""} placeholder={String(DEFAULT_PORT[c.kind])} onInput={(e) => upd({ port: Number((e.target as HTMLInputElement).value) })} /></label>
        </div>
        {c.kind !== "esl" && <label>User <input {...str("user")} /></label>}
        <label>Password
          {props.hasPassword && !setPassword ? (
            <button type="button" onClick={() => setSetPassword(true)}>Change stored password…</button>
          ) : (
            <input type="password" value={pw} onInput={(e) => setPw((e.target as HTMLInputElement).value)} placeholder={props.copy ? "the preset's password is not copied" : ""} />
          )}
        </label>
        {c.kind === "ari" && <label>Stasis app (events of this app) <input {...str("app")} placeholder="optional" /></label>}
        {c.kind !== "esl" && (
          <>
            <label class="check"><input type="checkbox" checked={c.tls} onChange={() => upd({ tls: !c.tls })} /> TLS {c.kind === "ari" ? "(HTTPS / WSS)" : ""}</label>
            {c.tls && (
              <>
                <label>CA file <input {...str("caFile")} placeholder="system roots when empty" /></label>
                <label class="check"><input type="checkbox" checked={c.insecure} onChange={() => upd({ insecure: !c.insecure })} /> Don't verify the certificate</label>
              </>
            )}
          </>
        )}
        <label class="check"><input type="checkbox" checked={c.allowChanges} onChange={() => upd({ allowChanges: !c.allowChanges })} /> Allow changes (off: read-only commands only)</label>
        <p class="hint">The password goes in the OS keychain, never in config.toml.</p>
        <div class="modal-buttons">
          <button type="button" onClick={props.close}>Cancel</button>
          <button type="submit" class="primary">Save</button>
        </div>
    </Modal>
  );
}
