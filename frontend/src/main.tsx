// The app's root: loads the configuration and phone states, keeps them current from the
// Wails events ("config", "phone:state"), and lays out the phone cards and the panels
// (gear, SIP log, scenarios, PBX console).
import { render } from "preact";
import { useEffect, useMemo, useRef, useState } from "preact/hooks";
import { Svc, loadConfig, loadPhones, onConfig, onPhoneState, type ConfigView, type PhoneState } from "./api";
import { UIProvider, useAction, useUI } from "./ui";
import { PhoneCard } from "./phone";
import { GearPanel } from "./gear";
import { SIPLogView, trackLegs } from "./siplog";
import { ScenarioPanel } from "./scenarios";
import { PBXPanel } from "./pbx";
import { phoneNews } from "./announce";
import { DisplayDialog, ShortcutsDialog, reducedMotion, useApplyDisplay, useShortcuts } from "./display";

// App keeps the configuration, every phone's latest state (by ID) and which panel is
// open. A one-second clock (now) drives the call timers.
function App() {
  const [cfg, setCfg] = useState<ConfigView | null>(null);
  const [states, setStates] = useState<Record<string, PhoneState>>({});
  const [gear, setGear] = useState<string | null>(null);
  const [log, setLog] = useState<{ id: string; callId: string } | null>(null);
  const [now, setNow] = useState(Date.now());
  const [scen, setScen] = useState(false);
  const [pbx, setPbx] = useState(false);
  const [display, setDisplay] = useState(false);
  const [help, setHelp] = useState(false);
  const [current, setCurrent] = useState<string | null>(null);
  const run = useAction();
  const ui = useUI();
  // The last state of each phone, to announce what changed (screen readers).
  const last = useRef<Record<string, PhoneState>>({});

  useEffect(() => {
    const offs = [
      onConfig(setCfg),
      onPhoneState((s) => {
        setStates((m) => ({ ...m, [s.id]: s }));
        const prev = last.current[s.id];
        last.current[s.id] = s;
        for (const n of phoneNews(prev, s, Object.values(last.current))) ui.announce(n.text, n.urgent);
      }),
    ];
    const load = async () => {
      try {
        const [c, ps] = await Promise.all([loadConfig(), loadPhones()]);
        setCfg(c);
        setStates(Object.fromEntries(ps.map((p) => [p.id, p])));
        for (const p of ps) last.current[p.id] = p;
      } catch {
        setTimeout(load, 300); // service still starting
      }
    };
    load();
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => {
      offs.forEach((f) => f());
      clearInterval(t);
    };
  }, []);

  const slots = cfg?.workspace.phones ?? [];
  const phones = useMemo(() => slots.map((s) => states[s.id]).filter(Boolean) as PhoneState[], [slots, states]);
  useEffect(() => trackLegs(phones), [phones]);
  const busy = phones.some((p) => p.lines.some((l) => l.status !== "idle"));
  useApplyDisplay(cfg?.display);
  useShortcuts({
    enabled: !!cfg && !cfg.display.noShortcuts,
    phoneIds: phones.map((p) => p.id),
    current,
    setCurrent,
    openHelp: () => setHelp(true),
    openScenarios: () => setScen(true),
    say: (t) => ui.announce(t, true),
  });

  if (!cfg) return <div class="loading">Starting…</div>;

  const switchWorkspace = async (name: string) => {
    if (name === cfg.workspace.name) return;
    if (busy && !(await ui.confirm("Switch workspace", "Calls are active. Hang them up and switch?", "Switch"))) return;
    await run(() => Svc.LoadWorkspace(name));
  };
  // From a PBX event: close the console and point at the phone's card.
  const showPhone = (id: string) => {
    setPbx(false);
    setTimeout(() => {
      const el = document.getElementById(`card-${id}`);
      if (!el) return;
      el.scrollIntoView({ behavior: reducedMotion() ? "auto" : "smooth", block: "center" });
      el.focus();
      setCurrent(id);
      el.classList.remove("flash");
      void el.offsetWidth;
      el.classList.add("flash");
    }, 50);
  };
  const saveAs = async () => {
    const name = await ui.prompt("Save workspace", "Name for this set of phones:", cfg.workspace.name);
    if (name) await run(() => Svc.SaveWorkspaceAs(name));
  };

  return (
    <div class="app">
      <header class="toolbar">
        <h1>Super VoIP SIP Tester</h1>
        <div class="group">
          <label class="muted" for="workspace">Workspace</label>
          <select id="workspace" value={cfg.workspace.name} onChange={(e) => switchWorkspace((e.target as HTMLSelectElement).value)}>
            {(cfg.workspaces.includes(cfg.workspace.name) ? cfg.workspaces : [cfg.workspace.name, ...cfg.workspaces]).map((n) => (
              <option key={n} value={n}>{n}</option>
            ))}
          </select>
          <button onClick={saveAs}>Save as…</button>
        </div>
        <div class="group">
          <button class="primary" onClick={() => run(() => Svc.AddPhone())}>＋ Add phone</button>
          <button onClick={() => run(() => Svc.ConnectAll())}>Connect all</button>
          <button onClick={() => run(() => Svc.DisconnectAll())}>Disconnect all</button>
        </div>
        <div class="group">
          <button onClick={() => setScen(true)}>▶ Scenarios</button>
          <button onClick={() => setPbx(true)}>☎ PBX console</button>
        </div>
        <div class="group">
          <button onClick={() => setDisplay(true)} title="Theme, motion, text size, shortcuts">Display</button>
          <button class="icon" onClick={() => setHelp(true)} title="Keyboard shortcuts (Alt+/)" aria-label="Keyboard shortcuts">?</button>
        </div>
      </header>
      {cfg.insecureSecrets && (
        <div class="banner warn">
          No OS keychain found: passwords are stored unencrypted in {cfg.configDir}/passwords.INSECURE.toml
        </div>
      )}
      <main class="grid" aria-label="Phones">
        {phones.map((p) => (
          <PhoneCard key={p.id} state={p} phones={phones} cfg={cfg} now={now} onGear={() => setGear(p.id)} onLog={(callId) => setLog({ id: p.id, callId })}
            current={p.id === (current ?? phones[0]?.id)} onFocus={() => setCurrent(p.id)} />
        ))}
        {phones.length === 0 && <div class="empty">No phones. Click “Add phone”.</div>}
      </main>
      {scen && <ScenarioPanel close={() => setScen(false)} />}
      {pbx && <PBXPanel cfg={cfg} phones={phones} close={() => setPbx(false)} onPhone={showPhone} />}
      {log && states[log.id] && <SIPLogView phone={states[log.id]} phones={phones} callId={log.callId} close={() => setLog(null)} />}
      {gear && cfg && states[gear] && (
        <GearPanel cfg={cfg} state={states[gear]} slot={slots.find((s) => s.id === gear)!} close={() => setGear(null)} />
      )}
      {display && <DisplayDialog display={cfg.display} close={() => setDisplay(false)} />}
      {help && <ShortcutsDialog enabled={!cfg.display.noShortcuts} close={() => setHelp(false)} />}
    </div>
  );
}

render(
  <UIProvider>
    <App />
  </UIProvider>,
  document.getElementById("app")!,
);
