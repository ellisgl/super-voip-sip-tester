// The scenario panel: pick or edit a YAML scenario file, check it as you type, run it
// and follow the results step by step (Svc.RunScenarios; progress comes as a
// "scenario:run" event), export reports.
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Svc, normRun, onScenarioRun, type ScenarioCheck, type ScenarioFile, type ScenarioResult, type ScenarioRun, type StepResult } from "./api";
import { Drawer, useAction, useUI } from "./ui";

const NEW_TEXT = `name: My test
phones:
  a: "Phone 1"          # a phone of this workspace (name or ID)
  b: "Phone 2"
  # c: { profile: lab-ast-udp, account: lab-1003, auto_answer: true }  # added for the run
steps:
  - b.auto_answer: false   # answer by hand below (put back after the run)
  - a.dial: \${b.ext}
  - b.expect_ringing
  - b.answer
  - both.expect_audio
  - a.hangup
`;

// Editor state survives closing the panel.
const kept = { file: "", builtin: false, text: NEW_TEXT };

const ICON: Record<string, string> = { pass: "✓", fail: "✗", error: "✗", running: "●", pending: "○", skip: "–" };

// ScenarioPanel keeps the open file, its text (and the saved text, to show unsaved
// changes), the check result, the scenarios picked to run and the run's state.
export function ScenarioPanel(props: { close: () => void }) {
  const run = useAction();
  const ui = useUI();
  const [files, setFiles] = useState<ScenarioFile[]>([]);
  const [file, setFile] = useState(kept.file);
  const [builtin, setBuiltin] = useState(kept.builtin);
  const [text, setText] = useState(kept.text);
  const [saved, setSaved] = useState(kept.text);
  const [check, setCheck] = useState<ScenarioCheck>({ errors: [], scenarios: [] });
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [state, setState] = useState<ScenarioRun>({ running: false, total: 0, results: [] });
  const editor = useRef<HTMLTextAreaElement>(null);

  const reload = async () => setFiles((await Svc.ScenarioFiles()) ?? []);
  useEffect(() => {
    reload();
    Svc.ScenarioState().then((r) => setState(normRun(r)));
    return onScenarioRun(setState);
  }, []);
  useEffect(() => { Object.assign(kept, { file, builtin, text }); }, [file, builtin, text]);

  // Validate as the user types.
  useEffect(() => {
    const t = setTimeout(async () => {
      const c = await Svc.CheckScenarios(text);
      setCheck({ errors: c.errors ?? [], scenarios: c.scenarios ?? [] });
    }, 250);
    return () => clearTimeout(t);
  }, [text]);

  const dirty = text !== saved;
  const open = async (name: string) => {
    if (dirty && !(await ui.confirm("Unsaved changes", "Discard the changes in the editor?", "Discard"))) return;
    const f = files.find((x) => x.name === name);
    if (!f) return;
    setFile(f.name);
    setBuiltin(f.builtin);
    setText(f.text);
    setSaved(f.text);
    setPicked(new Set());
  };
  const newFile = async () => {
    if (dirty && !(await ui.confirm("Unsaved changes", "Discard the changes in the editor?", "Discard"))) return;
    setFile("");
    setBuiltin(false);
    setText(NEW_TEXT);
    setSaved("");
  };
  const saveAs = async () => {
    const name = await ui.prompt("Save scenario file", "File name:", builtin || !file ? (file || "my-test.yaml").replace(/^lab-/, "my-") : file);
    if (!name) return;
    const used = await run(() => Svc.SaveScenarioFile(name, text));
    if (!used) return;
    setFile(used);
    setBuiltin(false);
    setSaved(text);
    await reload();
    ui.toast(`Saved ${used}`, "info");
  };
  const save = async () => {
    if (!file || builtin) return saveAs();
    if ((await run(() => Svc.SaveScenarioFile(file, text))) !== undefined) setSaved(text);
  };
  const remove = async () => {
    if (!file || builtin || !(await ui.confirm("Delete scenario file", `Delete ${file}?`, "Delete"))) return;
    if ((await run(async () => { await Svc.DeleteScenarioFile(file); return true; })) === undefined) return;
    await reload();
    setFile("");
    setSaved("");
  };

  const start = (names: string[]) => run(() => Svc.RunScenarios(text, file, names));
  const exportReport = async (format: string) => {
    const path = await run(() => Svc.ExportScenarioReport(format));
    if (path) ui.toast(`Saved ${path}`, "info");
  };
  const jumpTo = (line: number) => {
    const ta = editor.current;
    if (!ta) return;
    const lines = text.split("\n");
    const pos = lines.slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0);
    ta.focus();
    ta.setSelectionRange(pos, pos + (lines[line - 1]?.length ?? 0));
    ta.scrollTop = Math.max(0, (line - 4) * 18);
  };

  const names = check.scenarios.map((s) => s.name);
  const selected = names.filter((n) => picked.has(n));
  const inline = check.scenarios.some((s) => s.inline);
  const done = state.results.filter((r) => r.status !== "running" && r.status !== "pending");
  const sum = useMemo(() => ({
    pass: done.filter((r) => r.status === "pass").length,
    fail: done.filter((r) => r.status !== "pass").length,
  }), [state]);
  // Announce the end of a run (and each scenario that fails) to screen readers.
  const wasRunning = useRef(false);
  useEffect(() => {
    if (wasRunning.current && !state.running) ui.announce(`Scenario run finished: ${sum.pass} passed${sum.fail ? `, ${sum.fail} failed` : ""}`);
    if (!wasRunning.current && state.running) ui.announce(`Running ${state.total} scenario${state.total === 1 ? "" : "s"}`);
    wasRunning.current = state.running;
  }, [state.running]);

  return (
    <Drawer title={<>▶ Scenarios</>} close={props.close} class="wide scen">

        <div class="log-tools">
          <select aria-label="Scenario file" value={file} onChange={(e) => open((e.target as HTMLSelectElement).value)}>
            {!file && <option value="">(new file)</option>}
            <optgroup label="Examples (lab)">
              {files.filter((f) => f.builtin).map((f) => <option key={f.name} value={f.name}>{f.name}</option>)}
            </optgroup>
            {files.some((f) => !f.builtin) && (
              <optgroup label="My files">
                {files.filter((f) => !f.builtin).map((f) => <option key={f.name} value={f.name}>{f.name}</option>)}
              </optgroup>
            )}
          </select>
          {dirty && <span class="muted">● edited</span>}
          <span class="grow" />
          <button onClick={newFile}>New</button>
          <button onClick={save} disabled={!dirty && !!file && !builtin} title={builtin ? "Examples are read-only: saves a copy" : ""}>Save</button>
          <button onClick={saveAs}>Save as…</button>
          <button class="danger" disabled={!file || builtin} onClick={remove}>Delete</button>
        </div>

        <div class="scen-body">
          <div class="scen-edit">
            <textarea ref={editor} aria-label="Scenario file (YAML)" class="code" spellcheck={false} value={text} onInput={(e) => setText((e.target as HTMLTextAreaElement).value)} />
            {check.errors.length > 0 ? (
              <div class="scen-errors" role="alert">
                {check.errors.map((e) => {
                  const m = e.match(/line (\d+)/);
                  return m
                    ? <div key={e}><button class="plain link" title="Go to this line" onClick={() => jumpTo(Number(m[1]))}>✗ {e}</button></div>
                    : <div key={e}>✗ {e}</div>;
                })}
              </div>
            ) : (
              <details class="hint scen-help">
                <summary>✓ {check.scenarios.length} scenario{check.scenarios.length === 1 ? "" : "s"} · step reference</summary>
                <div><b>Actions</b>: dial, answer, hangup, hold, unhold, send_dtmf, transfer, attended_transfer, reinvite, auto_answer, early_media, wait</div>
                <div><b>Checks</b>: expect_registered, expect_registration, expect_ringing, expect_ringback, expect_connected, expect_held, expect_idle, expect_audio, expect_early_media, expect_dtmf, expect_codec, expect_mos, expect_transfer, expect_timer, expect_sip</div>
                <div><b>PBX</b> (no phone): pbx_command, expect_pbx_event — on a PBX console connection (conn: lab-ast-ami…)</div>
                <div>Variables: <code>{"${b.ext}"}</code>, <code>{"${b.uri}"}</code>, <code>{"${env.NAME}"}</code>. Full reference: scenarios/README.md</div>
              </details>
            )}
          </div>

          <div class="scen-side">
            <div class="scen-list">
              {check.scenarios.map((s) => (
                <label key={s.name} class="check" title={`line ${s.line} · ${s.phones} phones · ${s.steps} steps`}>
                  <input type="checkbox" checked={picked.has(s.name)} onChange={() => {
                    const n = new Set(picked);
                    n.has(s.name) ? n.delete(s.name) : n.add(s.name);
                    setPicked(n);
                  }} />
                  <span class="grow" onDblClick={() => jumpTo(s.line)}>{s.name}</span>
                  <span class="muted">{s.steps} steps</span>
                </label>
              ))}
            </div>
            <div class="buttons">
              {/* Run all turns into Stop (the same button keeps the keyboard focus); Run
                  selected is aria-disabled during a run, not disabled, for the same reason. */}
              <button class={state.running ? "stop" : "primary"} data-shortcut={!state.running && !selected.length ? "run" : undefined}
                disabled={!state.running && (check.errors.length > 0 || !names.length)}
                onClick={() => (state.running ? Svc.StopScenarios() : start([]))}>
                {state.running ? "■ Stop" : `▶ Run all (${names.length})`}
              </button>
              <button data-shortcut={!state.running && selected.length ? "run" : undefined} aria-disabled={state.running}
                disabled={!state.running && (check.errors.length > 0 || !selected.length)}
                onClick={() => { if (!state.running) start(selected); }}>
                Run selected ({selected.length})
              </button>
            </div>
            {inline && <p class="hint">Inline phones are added to this workspace while their scenario runs, then removed.</p>}
            <p class="hint">Named phones are this workspace's: their calls are hung up when a scenario ends.</p>
          </div>
        </div>

        {state.results.length > 0 && (
          <div class="scen-results">
            <div class="log-tools">
              <strong>{state.running ? `Running ${Math.min(state.results.length, state.total)} of ${state.total}…` : "Last run"}</strong>
              <span class="ok">{sum.pass} passed</span>
              {sum.fail > 0 && <span class="bad">{sum.fail} failed</span>}
              <span class="grow" />
              <button disabled={state.running || !done.length} onClick={() => exportReport("html")}>Export HTML</button>
              <button disabled={state.running || !done.length} onClick={() => exportReport("junit")}>Export JUnit</button>
            </div>
            {state.results.map((r, i) => <ResultView key={i} r={r} onLine={jumpTo} />)}
          </div>
        )}
    </Drawer>
  );
}

// ResultView is one scenario's result; failed ones start open.
function ResultView(props: { r: ScenarioResult; onLine: (l: number) => void }) {
  const { r } = props;
  const [open, setOpen] = useState(r.status !== "pass");
  useEffect(() => setOpen(r.status !== "pass"), [r.status]);
  return (
    <div class={`scen-result ${r.status}`}>
      <button class="plain scen-rhead" aria-expanded={open} onClick={() => setOpen(!open)}>
        <span class={`pill ${r.status}`}>{r.status}</span>
        <strong class="grow">{r.name}</strong>
        <span class="muted">{r.status === "running" ? "" : `${(r.ms / 1000).toFixed(1)} s`}</span>
      </button>
      {open && (
        <div class="scen-steps">
          {r.error && <div class="bad">{r.error}</div>}
          {r.phones.length > 0 && (
            <div class="muted small">{r.phones.map((p) => `${p.alias} = ${p.name} <${p.identity}>`).join(" · ")}</div>
          )}
          {r.steps.map((s, i) => <StepView key={i} s={s} onLine={props.onLine} />)}
          {r.log.length > 0 && (
            <details>
              <summary>Run log</summary>
              <pre>{r.log.join("\n")}</pre>
            </details>
          )}
        </div>
      )}
    </div>
  );
}

// StepView is one step's line; clicking it jumps to the step in the editor.
function StepView(props: { s: StepResult; onLine: (l: number) => void }) {
  const { s } = props;
  return (
    <div class={`scen-step ${s.status}`}>
      <span class={`st ${s.status}`} aria-hidden="true">{ICON[s.status] ?? "?"}</span>
      <span class="sr-only">{s.status}:</span>
      <button class="plain link" title={`Go to line ${s.line}`} onClick={() => props.onLine(s.line)}><code>{s.text}</code></button>
      {(s.status === "pass" || s.status === "fail") && <span class="muted">{(s.ms / 1000).toFixed(2)} s</span>}
      {s.error ? <div class="bad sub">{s.error}</div> : s.detail ? <div class="muted sub">{s.detail}</div> : null}
    </div>
  );
}
