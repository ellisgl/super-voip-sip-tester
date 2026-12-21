// Small shared UI pieces: toasts, screen-reader announcements, modal dialogs (webviews
// often block confirm/prompt) and the Drawer/Modal frames every panel uses, which make
// them proper dialogs: labelled, focus kept inside, Escape closes, focus given back.
import { createContext } from "preact";
import { useContext, useState, useRef, useId, useLayoutEffect } from "preact/hooks";
import type { ComponentChildren, RefObject } from "preact";

type Toast = { id: number; text: string; kind: "error" | "info" };
type Dialog =
  | { kind: "confirm"; title: string; text: string; ok: string; resolve: (v: boolean) => void }
  | { kind: "prompt"; title: string; text: string; value: string; resolve: (v: string | null) => void };

type UI = {
  toast: (text: string, kind?: "error" | "info") => void;
  confirm: (title: string, text: string, ok?: string) => Promise<boolean>;
  prompt: (title: string, text: string, value?: string) => Promise<string | null>;
  // announce tells a screen reader something that changed outside the focus
  // (registrations, call progress, results). Urgent ones (an incoming call) interrupt.
  announce: (text: string, urgent?: boolean) => void;
};

const Ctx = createContext<UI>(null as unknown as UI);
export const useUI = () => useContext(Ctx);

// Announcer rate-limits what goes to the live regions: at most one polite message every
// ANNOUNCE_MS (later ones are joined into the next), so a busy scenario run doesn't
// flood the screen reader. Exported for tests.
export const ANNOUNCE_MS = 1500;
export class Announcer {
  private queue: string[] = [];
  private last = 0;
  private timer: ReturnType<typeof setTimeout> | null = null;
  constructor(private say: (text: string, urgent: boolean) => void, private now = () => Date.now()) {}
  announce(text: string, urgent = false) {
    if (urgent) return this.say(text, true);
    if (this.queue.includes(text)) return;
    this.queue.push(text);
    const wait = this.last + ANNOUNCE_MS - this.now();
    if (wait <= 0) this.flush();
    else if (!this.timer) this.timer = setTimeout(() => this.flush(), wait);
  }
  private flush() {
    this.timer = null;
    if (!this.queue.length) return;
    // Keep the newest few: older news is stale by now.
    this.say(this.queue.slice(-4).join(". "), false);
    this.queue = [];
    this.last = this.now();
  }
}

// UIProvider holds the toasts, the open dialog and the live regions, and gives them to
// the components below it through useUI.
export function UIProvider({ children }: { children: ComponentChildren }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const [polite, setPolite] = useState("");
  const [urgent, setUrgent] = useState("");
  const seq = useRef(0);
  const announcer = useRef<Announcer | null>(null);
  if (!announcer.current) {
    // A region only speaks when its text changes: clear it first, then set it.
    announcer.current = new Announcer((text, isUrgent) => {
      const set = isUrgent ? setUrgent : setPolite;
      set("");
      setTimeout(() => set(text), 50);
    });
  }

  const ui: UI = {
    toast(text, kind = "error") {
      const id = ++seq.current;
      setToasts((t) => [...t, { id, text, kind }]);
      setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), kind === "error" ? 7000 : 3500);
    },
    confirm: (title, text, ok = "OK") =>
      new Promise((resolve) => setDialog({ kind: "confirm", title, text, ok, resolve })),
    prompt: (title, text, value = "") =>
      new Promise((resolve) => setDialog({ kind: "prompt", title, text, value, resolve })),
    announce: (text, isUrgent) => announcer.current!.announce(text, isUrgent),
  };

  return (
    <Ctx.Provider value={ui}>
      {children}
      <div class="sr-only" aria-live="polite" data-testid="announce">{polite}</div>
      <div class="sr-only" aria-live="assertive" data-testid="announce-urgent">{urgent}</div>
      <div class="toasts" role="status">
        {toasts.map((t) => (
          <div key={t.id} class={`toast ${t.kind}`} role={t.kind === "error" ? "alert" : undefined}>
            <span>{t.text}</span>
            <button class="icon small" aria-label="Dismiss" title="Dismiss" onClick={() => setToasts((x) => x.filter((y) => y.id !== t.id))}>✕</button>
          </div>
        ))}
      </div>
      {dialog && <DialogView d={dialog} close={() => setDialog(null)} />}
    </Ctx.Provider>
  );
}

// The open dialogs, innermost last: only it reacts to Escape and Tab.
const dialogs: HTMLElement[] = [];

// isDialogOpen reports whether a dialog or panel is open (shortcuts for the phone cards
// are off then).
export const isDialogOpen = () => dialogs.length > 0;
const FOCUSABLE = 'button:not(:disabled), [href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"]), summary';

// focusables lists what Tab can reach in el, in order, visible ones only.
export function focusables(el: HTMLElement): HTMLElement[] {
  return Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((x) => x.offsetParent !== null || x === document.activeElement);
}

// useDialog makes ref a modal dialog while mounted: focus moves into it (to the element
// with data-autofocus, else the first field or button after the close button), Tab and
// Shift+Tab stay inside, Escape calls close, and focus goes back where it was on unmount.
export function useDialog(ref: RefObject<HTMLElement | null>, close: () => void) {
  const closeRef = useRef(close);
  closeRef.current = close;
  // Layout effect: the focus is inside before the dialog is painted, so a key pressed
  // right after opening it goes to the dialog.
  useLayoutEffect(() => {
    const el = ref.current!;
    const before = document.activeElement as HTMLElement | null;
    dialogs.push(el);
    const all = focusables(el);
    let first = el.querySelector<HTMLElement>("[data-autofocus]") ?? all.find((x) => !x.matches(".dialog-close")) ?? all[0] ?? el;
    // A radio group is entered at its checked radio.
    if (first instanceof HTMLInputElement && first.type === "radio") {
      first = el.querySelector<HTMLElement>(`input[type="radio"][name="${first.name}"]:checked`) ?? first;
    }
    first.focus();
    const onKey = (e: KeyboardEvent) => {
      if (dialogs[dialogs.length - 1] !== el) return;
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        closeRef.current();
      } else if (e.key === "Tab") {
        const f = focusables(el);
        if (!f.length) return e.preventDefault();
        const i = f.indexOf(document.activeElement as HTMLElement);
        if (e.shiftKey && i <= 0) {
          e.preventDefault();
          f[f.length - 1].focus();
        } else if (!e.shiftKey && (i === f.length - 1 || i < 0)) {
          e.preventDefault();
          f[0].focus();
        }
      }
    };
    document.addEventListener("keydown", onKey, true);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      dialogs.splice(dialogs.indexOf(el), 1);
      // After the dialog's nodes are gone (removing them can move the focus).
      setTimeout(() => {
        if (before && before.isConnected && before !== document.body) before.focus();
      }, 0);
    };
  }, []);
}

// Drawer is a side panel (gear, SIP log, scenarios, PBX console) as a modal dialog:
// a heading that names it, a Close button, Escape, focus kept inside.
export function Drawer(props: { title: ComponentChildren; close: () => void; class?: string; children: ComponentChildren }) {
  const ref = useRef<HTMLDivElement>(null);
  const id = useId();
  useDialog(ref, props.close);
  return (
    <div class="drawer-back" onClick={props.close}>
      <div ref={ref} class={`drawer ${props.class ?? ""}`} role="dialog" aria-modal="true" aria-labelledby={id} tabIndex={-1} onClick={(e) => e.stopPropagation()}>
        <div class="drawer-head">
          <h2 id={id}>{props.title}</h2>
          <button class="icon dialog-close" onClick={props.close} aria-label="Close" title="Close (Escape)">✕</button>
        </div>
        {props.children}
      </div>
    </div>
  );
}

// Modal is a centred dialog; title is its heading and name. With onSubmit its body is a
// form (Enter submits).
export function Modal(props: { title: ComponentChildren; close: () => void; class?: string; onSubmit?: () => void; children: ComponentChildren }) {
  const ref = useRef<HTMLDivElement>(null);
  const id = useId();
  useDialog(ref, props.close);
  const body = (
    <>
      <h3 id={id}>{props.title}</h3>
      {props.children}
    </>
  );
  return (
    <div class="modal-back" onClick={props.close}>
      <div ref={ref} class={`modal ${props.class ?? ""}`} role="dialog" aria-modal="true" aria-labelledby={id} tabIndex={-1} onClick={(e) => e.stopPropagation()}>
        {props.onSubmit ? (
          <form class="modal-form" onSubmit={(e) => { e.preventDefault(); props.onSubmit!(); }}>{body}</form>
        ) : body}
      </div>
    </div>
  );
}

// DialogView is the modal for confirm/prompt: Enter (the form's submit) accepts;
// Cancel, Escape or a click outside cancels.
function DialogView({ d, close }: { d: Dialog; close: () => void }) {
  const [value, setValue] = useState(d.kind === "prompt" ? d.value : "");
  const done = (ok: boolean) => {
    if (d.kind === "confirm") d.resolve(ok);
    else d.resolve(ok ? value.trim() || null : null);
    close();
  };
  return (
    <Modal title={d.title} close={() => done(false)} onSubmit={() => done(true)}>
      <p id="dialog-text">{d.text}</p>
      {d.kind === "prompt" && (
        <input data-autofocus aria-labelledby="dialog-text" value={value} onInput={(e) => setValue((e.target as HTMLInputElement).value)} />
      )}
      <div class="modal-buttons">
        <button type="button" onClick={() => done(false)}>Cancel</button>
        <button type="submit" class="primary" data-autofocus={d.kind === "confirm" ? true : undefined}>{d.kind === "confirm" ? d.ok : "OK"}</button>
      </div>
    </Modal>
  );
}

// Run an async action and show its error as a toast.
export function useAction() {
  const ui = useUI();
  return async <T,>(fn: () => Promise<T>): Promise<T | undefined> => {
    try {
      return await fn();
    } catch (e) {
      const msg = e && typeof e === "object" && "message" in e ? String((e as { message: unknown }).message) : String(e);
      ui.toast(msg);
      return undefined;
    }
  };
}

// Tabs is the tab pattern: one Tab stop for the row, arrow keys (and Home/End) move
// between tabs and select them; ids lets each panel point back at its tab
// (role="tabpanel", aria-labelledby={tabId(prefix, value)}).
export function Tabs<T extends string>(props: {
  label: string;
  prefix: string;
  value: T;
  onChange: (v: T) => void;
  tabs: { id: T; label: ComponentChildren; disabled?: boolean; title?: string }[];
}) {
  const ref = useRef<HTMLDivElement>(null);
  const on = props.tabs.filter((t) => !t.disabled);
  const move = (e: KeyboardEvent) => {
    const i = on.findIndex((t) => t.id === props.value);
    const next = e.key === "ArrowRight" ? on[(i + 1) % on.length] : e.key === "ArrowLeft" ? on[(i - 1 + on.length) % on.length]
      : e.key === "Home" ? on[0] : e.key === "End" ? on[on.length - 1] : null;
    if (!next) return;
    e.preventDefault();
    props.onChange(next.id);
    setTimeout(() => ref.current?.querySelector<HTMLElement>(`#${tabId(props.prefix, next.id)}`)?.focus(), 0);
  };
  return (
    <div ref={ref} class="seg" role="tablist" aria-label={props.label} onKeyDown={move}>
      {props.tabs.map((t) => (
        <button key={t.id} id={tabId(props.prefix, t.id)} role="tab" aria-selected={t.id === props.value} tabIndex={t.id === props.value ? 0 : -1}
          class={t.id === props.value ? "sel" : ""} disabled={t.disabled} title={t.title} onClick={() => props.onChange(t.id)}>
          {t.label}
        </button>
      ))}
    </div>
  );
}

// tabId is the id of a Tabs tab, for its panel's aria-labelledby.
export const tabId = (prefix: string, id: string) => `tab-${prefix}-${id}`;
