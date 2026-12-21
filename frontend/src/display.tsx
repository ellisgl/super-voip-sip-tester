// Display options and keyboard shortcuts (Phase 9): applying the theme, motion and text
// size to the page, the Display dialog that changes them (saved in config.toml through
// Svc.SetDisplay), the shortcut handler and the "?" list of shortcuts.
import { useEffect, useState } from "preact/hooks";
import { Svc, type ConfigView } from "./api";
import { Modal, isDialogOpen, useAction } from "./ui";

export type Display = ConfigView["display"];

const media = (q: string) => (typeof matchMedia === "function" ? matchMedia(q) : null);

// resolved is what the page shows: the setting, or the system's preference when empty.
export function resolved(d: Display, systemLight: boolean, systemReduce: boolean) {
  return {
    theme: d.theme || (systemLight ? "light" : "dark"),
    motion: d.motion || (systemReduce ? "reduce" : "full"),
    scale: d.scale || 100,
  };
}

// useApplyDisplay puts the settings on <html> (data-theme, data-motion, font size) and
// follows the system's preferences while a setting is empty.
export function useApplyDisplay(d: Display | undefined) {
  useEffect(() => {
    if (!d) return;
    const light = media("(prefers-color-scheme: light)");
    const reduce = media("(prefers-reduced-motion: reduce)");
    const apply = () => {
      const r = resolved(d, !!light?.matches, !!reduce?.matches);
      const html = document.documentElement;
      html.dataset.theme = r.theme;
      html.dataset.motion = r.motion;
      html.style.fontSize = `${(14 * r.scale) / 100}px`;
    };
    apply();
    light?.addEventListener("change", apply);
    reduce?.addEventListener("change", apply);
    return () => {
      light?.removeEventListener("change", apply);
      reduce?.removeEventListener("change", apply);
    };
  }, [d?.theme, d?.motion, d?.scale]);
}

// reducedMotion reports whether motion is off right now (for scrollIntoView and such).
export const reducedMotion = () => document.documentElement.dataset.motion === "reduce";

// DisplayDialog changes the display settings; each change is saved at once.
export function DisplayDialog(props: { display: Display; close: () => void }) {
  const run = useAction();
  const [d, setD] = useState<Display>(props.display);
  const set = (p: Partial<Display>) => {
    const next = { ...d, ...p };
    setD(next);
    run(() => Svc.SetDisplay(next));
  };
  const radios = (name: string, label: string, value: string, opts: [string, string][], on: (v: string) => void) => (
    <fieldset class="radios">
      <legend>{label}</legend>
      {opts.map(([v, l]) => (
        <label key={v} class="check">
          <input type="radio" name={name} value={v} checked={value === v} onChange={() => on(v)} />
          {l}
        </label>
      ))}
    </fieldset>
  );
  return (
    <Modal title="Display" close={props.close}>
      {radios("theme", "Theme", d.theme, [["", "Follow the system"], ["light", "Light"], ["dark", "Dark"]], (v) => set({ theme: v }))}
      {radios("motion", "Motion", d.motion, [["", "Follow the system"], ["reduce", "Reduce (no pulsing or flashing)"], ["full", "Full"]], (v) => set({ motion: v }))}
      <label class="field">
        Text size
        <select value={d.scale || 100} onChange={(e) => set({ scale: Number((e.target as HTMLSelectElement).value) })}>
          {[100, 125, 150, 175, 200].map((n) => <option key={n} value={n}>{n}%</option>)}
        </select>
      </label>
      <label class="check">
        <input type="checkbox" checked={!d.noShortcuts} onChange={(e) => set({ noShortcuts: !(e.target as HTMLInputElement).checked })} />
        Keyboard shortcuts
      </label>
      <div class="modal-buttons">
        <button class="primary" onClick={props.close}>Close</button>
      </div>
    </Modal>
  );
}

// SHORTCUTS lists the keyboard shortcuts. All use Alt, so typing in a field never
// triggers one (WCAG 2.1.4). "Phone" is the selected phone: the card with the focus, or
// the one last used.
export const SHORTCUTS: { keys: string; code: string; what: string }[] = [
  { keys: "Alt+A", code: "KeyA", what: "Answer the phone's incoming call" },
  { keys: "Alt+H", code: "KeyH", what: "Hang up (or decline) the phone's selected line" },
  { keys: "Alt+O", code: "KeyO", what: "Hold or resume the phone's selected line" },
  { keys: "Alt+D", code: "KeyD", what: "Go to the phone's number field" },
  { keys: "Alt+N", code: "KeyN", what: "Next phone" },
  { keys: "Alt+P", code: "KeyP", what: "Previous phone" },
  { keys: "Alt+G", code: "KeyG", what: "The phone's settings" },
  { keys: "Alt+R", code: "KeyR", what: "Scenarios: run the selected ones (all when none is selected)" },
  { keys: "Alt+/", code: "Slash", what: "This list" },
];

// shortcutFor maps a key press to a shortcut's code, or null. Only Alt alone counts.
export function shortcutFor(e: { altKey: boolean; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean; code: string }): string | null {
  if (!e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return null;
  return SHORTCUTS.some((s) => s.code === e.code) ? e.code : null;
}

// useShortcuts runs the shortcuts on the phone cards. Actions press the card's own
// buttons (marked data-shortcut), so a shortcut does exactly what the button does and
// nothing when the button is disabled. Inside a dialog only Alt+/ and the dialog's own
// keys work.
export function useShortcuts(opts: {
  enabled: boolean;
  phoneIds: string[];
  current: string | null;
  setCurrent: (id: string) => void;
  openHelp: () => void;
  openScenarios: () => void;
  say: (text: string) => void;
}) {
  useEffect(() => {
    if (!opts.enabled) return;
    const onKey = (e: KeyboardEvent) => {
      const code = shortcutFor(e);
      if (!code) return;
      if (code === "Slash") {
        e.preventDefault();
        return opts.openHelp();
      }
      if (code === "KeyR") {
        const run = document.querySelector<HTMLButtonElement>('[data-shortcut="run"]:not(:disabled)');
        e.preventDefault();
        if (run) return run.click();
        if (!isDialogOpen()) opts.openScenarios();
        return;
      }
      if (isDialogOpen()) return;
      const ids = opts.phoneIds;
      if (!ids.length) return;
      e.preventDefault();
      const cur = opts.current && ids.includes(opts.current) ? opts.current : ids[0];
      if (code === "KeyN" || code === "KeyP") {
        const i = (ids.indexOf(cur) + (code === "KeyN" ? 1 : ids.length - 1)) % ids.length;
        opts.setCurrent(ids[i]);
        document.getElementById(`card-${ids[i]}`)?.focus();
        return;
      }
      const card = document.getElementById(`card-${cur}`);
      const name: Record<string, string> = { KeyA: "answer", KeyH: "hangup", KeyO: "hold", KeyD: "dial", KeyG: "gear" };
      let el = card?.querySelector<HTMLElement>(`[data-shortcut="${name[code]}"]`);
      // An incoming call on another line: select that line, then answer it.
      const other = code === "KeyA" && !el ? card?.querySelector<HTMLElement>('[data-shortcut="ring"]') : null;
      if (other) {
        other.click();
        return setTimeout(() => card?.querySelector<HTMLElement>('[data-shortcut="answer"]')?.click(), 50);
      }
      if (!el || (el as HTMLButtonElement).disabled) {
        const nothing: Record<string, string> = { KeyA: "No call to answer", KeyH: "No call to hang up", KeyO: "No call to hold", KeyD: "The number field is not available during a call" };
        return opts.say(nothing[code] ?? "Not available");
      }
      if (code === "KeyD") el.focus();
      else el.click();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [opts.enabled, opts.phoneIds.join(","), opts.current]);
}

// ShortcutsDialog is the "?" list.
export function ShortcutsDialog(props: { enabled: boolean; close: () => void }) {
  return (
    <Modal title="Keyboard shortcuts" close={props.close}>
      {!props.enabled && <p class="hint warn">Shortcuts are off (Display settings).</p>}
      <table class="shortcuts">
        <tbody>
          {SHORTCUTS.map((s) => (
            <tr key={s.code}><th scope="row"><kbd>{s.keys}</kbd></th><td>{s.what}</td></tr>
          ))}
          <tr><th scope="row"><kbd>Escape</kbd></th><td>Close a panel or dialog</td></tr>
          <tr><th scope="row"><kbd>Tab</kbd>, <kbd>Shift+Tab</kbd></th><td>Move between controls; in a panel, focus stays inside it</td></tr>
          <tr><th scope="row"><kbd>←</kbd> <kbd>→</kbd></th><td>Switch tabs (PBX console, SIP log)</td></tr>
        </tbody>
      </table>
      <p class="hint">On macOS, Alt is the Option key.</p>
      <div class="modal-buttons">
        <button class="primary" onClick={props.close}>Close</button>
      </div>
    </Modal>
  );
}
