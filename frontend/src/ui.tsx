// Small shared UI pieces: toasts and modal dialogs (webviews often block confirm/prompt).
import { createContext } from "preact";
import { useContext, useState, useRef, useEffect } from "preact/hooks";
import type { ComponentChildren } from "preact";

type Toast = { id: number; text: string; kind: "error" | "info" };
type Dialog =
  | { kind: "confirm"; title: string; text: string; ok: string; resolve: (v: boolean) => void }
  | { kind: "prompt"; title: string; text: string; value: string; resolve: (v: string | null) => void };

type UI = {
  toast: (text: string, kind?: "error" | "info") => void;
  confirm: (title: string, text: string, ok?: string) => Promise<boolean>;
  prompt: (title: string, text: string, value?: string) => Promise<string | null>;
};

const Ctx = createContext<UI>(null as unknown as UI);
export const useUI = () => useContext(Ctx);

// UIProvider holds the toasts and the open dialog, and gives them to the components below
// it through useUI.
export function UIProvider({ children }: { children: ComponentChildren }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const [dialog, setDialog] = useState<Dialog | null>(null);
  const seq = useRef(0);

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
  };

  return (
    <Ctx.Provider value={ui}>
      {children}
      <div class="toasts">
        {toasts.map((t) => (
          <div key={t.id} class={`toast ${t.kind}`} onClick={() => setToasts((x) => x.filter((y) => y.id !== t.id))}>
            {t.text}
          </div>
        ))}
      </div>
      {dialog && <DialogView d={dialog} close={() => setDialog(null)} />}
    </Ctx.Provider>
  );
}

// DialogView is the modal for confirm/prompt/alert: Enter (the form's submit) accepts;
// Cancel or a click outside cancels. (No Escape yet: Phase 9.)
function DialogView({ d, close }: { d: Dialog; close: () => void }) {
  const [value, setValue] = useState(d.kind === "prompt" ? d.value : "");
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => input.current?.focus(), []);
  const done = (ok: boolean) => {
    if (d.kind === "confirm") d.resolve(ok);
    else d.resolve(ok ? value.trim() || null : null);
    close();
  };
  return (
    <div class="modal-back" onClick={() => done(false)}>
      <form
        class="modal"
        onClick={(e) => e.stopPropagation()}
        onSubmit={(e) => {
          e.preventDefault();
          done(true);
        }}
      >
        <h3>{d.title}</h3>
        <p>{d.text}</p>
        {d.kind === "prompt" && (
          <input ref={input} value={value} onInput={(e) => setValue((e.target as HTMLInputElement).value)} />
        )}
        <div class="modal-buttons">
          <button type="button" onClick={() => done(false)}>Cancel</button>
          <button type="submit" class="primary">{d.kind === "confirm" ? d.ok : "OK"}</button>
        </div>
      </form>
    </div>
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
