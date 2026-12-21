// Emulated phones (Phase 6): the key panel on a phone card and the Model section of the
// gear panel.
import { useState } from "preact/hooks";
import { Svc, type ConfigView, type PhoneSlot, type PhoneState } from "./api";
import { Modal, useAction, useUI } from "./ui";
import type * as phone from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/phone/models";
import type * as config from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/config/models";
import type * as models from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/models/models";

export type Model = models.Model;
export type KeyState = phone.KeyState;
export type ConfigKey = config.Key;

export const KEY_KINDS = [
  ["line", "Line"],
  ["blf", "BLF (busy lamp)"],
  ["presence", "Presence"],
  ["speeddial", "Speed dial"],
  ["voicemail", "Voicemail"],
  ["park", "Park"],
  ["intercom", "Intercom"],
  ["dnd", "DND"],
] as const;

// Kinds that need a value (a number or a line).
const NEEDS_VALUE = new Set(["line", "blf", "presence", "speeddial", "park", "intercom"]);

// The emulated phone catalog from the config (null entries dropped).
export function modelList(cfg: ConfigView): Model[] {
  return ((cfg as unknown as { models?: (Model | null)[] | null }).models ?? []).filter((m): m is Model => !!m);
}

// Tooltip text for a key: its function, target and lamp state.
export function keyTitle(k: KeyState): string {
  const kind = KEY_KINDS.find(([v]) => v === k.kind)?.[1] ?? k.kind;
  return [`${kind}${k.value ? ` ${k.value}` : ""}`, k.lamp && `lamp: ${k.lamp}`, k.detail].filter(Boolean).join("\n");
}

// LAMP_WORD is a lamp state in words (key names for screen readers; the lamp's shape
// and colour show it visually).
export const LAMP_WORD: Record<string, string> = {
  idle: "idle", on: "on", ringing: "ringing", busy: "busy", held: "held", offline: "offline", error: "error",
};

// keyName is a key's accessible name: its label and its lamp, e.g. "1006: busy".
export function keyName(k: KeyState | undefined, i: number): string {
  if (!k) return `Key ${i}: not assigned`;
  const label = k.label || k.value || k.kind;
  return k.lamp ? `${label}: ${LAMP_WORD[k.lamp] ?? k.lamp}` : label;
}

// The lamp class of a key, for CSS (.lamp.idle, .lamp.ringing…).
export function lampClass(k: KeyState | undefined): string {
  return k?.lamp ? `lamp ${k.lamp}` : "lamp";
}

// ---- key panel on the phone card ----

// The emulated phone's keys on its card, with lamps; keeps the expansion module and
// page shown. Pressing a line key selects that line (onLine).
export function KeyPanel(props: { state: PhoneState; onLine: (line: number) => void }) {
  const emu = props.state.emulation!;
  const run = useAction();
  const [mod, setMod] = useState(0); // 0 = the phone body
  const [page, setPage] = useState(0);
  const keys = emu.keys ?? [];
  const modules = emu.modules ?? [];
  const m = mod > 0 ? modules.find((x) => x.index === mod) : undefined;
  const perPage = m ? m.keys : emu.bodyKeys;
  const pages = m ? Math.max(1, m.pages) : 1;
  const first = page * perPage + 1;
  const slots = Array.from({ length: perPage }, (_, i) => first + i);
  const find = (i: number) => keys.find((k) => k.module === mod && k.index === i);

  const press = async (i: number) => {
    const used = await run(() => Svc.PressKey(props.state.id, mod, i));
    if (used !== undefined && used >= 0) props.onLine(used);
  };
  const mwi = emu.mwi;

  return (
    <div class="keypanel">
      <div class="keypanel-head">
        {(modules.length > 0) && (
          <div class="tabs" role="group" aria-label="Key module">
            <button class={mod === 0 ? "sel" : ""} aria-pressed={mod === 0} onClick={() => { setMod(0); setPage(0); }}>Phone</button>
            {modules.map((x) => (
              <button key={x.index} class={mod === x.index ? "sel" : ""} aria-pressed={mod === x.index} title={x.name} onClick={() => { setMod(x.index); setPage(0); }}>
                Module {x.index}
              </button>
            ))}
          </div>
        )}
        <span class="grow" />
        {mwi && (
          <span class={`mwi ${mwi.waiting ? "on" : ""}`} title={`Message waiting: ${mwi.waiting ? "yes" : "no"}${mwi.account ? ` (${mwi.account})` : ""}`}>
            <span aria-hidden="true">✉ {mwi.new}/{mwi.old}</span>
            <span class="sr-only">Messages{mwi.waiting ? " waiting" : ""}: {mwi.new} new, {mwi.old} old</span>
          </span>
        )}
        <button class={`icon small ${emu.dnd ? "on dnd" : ""}`} title="Do not disturb" aria-pressed={emu.dnd} onClick={() => run(() => Svc.SetDND(props.state.id, !emu.dnd))}>
          DND
        </button>
      </div>
      <div class="keys" role="group" aria-label="Programmable keys">
        {slots.map((i) => {
          const k = find(i);
          const unused = !k || (k.kind === "line" && k.detail === "not a line of this phone");
          return (
            <button key={i} class={`key ${unused ? "unused" : ""}`} disabled={!k} title={k ? keyTitle(k) : `Key ${i}: not assigned`} aria-label={keyName(k, i)} onClick={() => press(i)}>
              <span class={lampClass(k)} aria-hidden="true" />
              <span class="key-label">{k ? k.label || k.value || k.kind : i}</span>
            </button>
          );
        })}
      </div>
      {pages > 1 && (
        <div class="pages">
          {Array.from({ length: pages }, (_, i) => (
            <button key={i} class={`icon small ${i === page ? "on" : ""}`} aria-pressed={i === page} onClick={() => setPage(i)}>Page {i + 1}</button>
          ))}
        </div>
      )}
      {(emu.subs?.length ?? 0) > 0 && (
        <div class="lcd-small muted subs">
          {emu.subs!.map((s, i) => (
            <span key={i} class={s.status === "active" ? "" : "bad"} title={[s.reason, s.code && `SIP ${s.code}`, `${s.notifies} NOTIFY`].filter(Boolean).join(" · ")}>
              {s.event}:{s.target} {s.status}
            </span>
          ))}
        </div>
      )}
      {emu.provision && (
        <div class={`lcd-small prov-line ${emu.provision.status}`} title={emu.provision.error || emu.provision.url}>
          Provisioning: {emu.provision.status}{emu.provision.error ? ` – ${emu.provision.error}` : ""}
        </div>
      )}
      {emu.checkSync && (
        <div class="lcd-small muted">
          check-sync ×{emu.checkSync.count}: {emu.checkSync.event} → {emu.checkSync.action}
        </div>
      )}
    </div>
  );
}

// ---- Model section of the gear panel ----

// The gear panel's Model section: which desk phone to emulate, its MAC, setup
// (manual or provisioned) and, for manual setup, its key assignments.
export function ModelFields(props: { cfg: ConfigView; slot: PhoneSlot; setSlot: (s: PhoneSlot) => void; state: PhoneState; saved: PhoneSlot }) {
  const { slot, setSlot } = props;
  const list = modelList(props.cfg);
  const model = list.find((m) => m.id === slot.model);
  const mods = model?.modules ?? [];
  const keys: ConfigKey[] = slot.keys ?? [];
  const val = (e: Event) => (e.target as HTMLInputElement).value;
  const setKeys = (k: ConfigKey[]) => setSlot({ ...slot, keys: k });
  const setKey = (i: number, patch: Partial<ConfigKey>) => setKeys(keys.map((k, j) => (j === i ? { ...k, ...patch } : k)));

  const pickModel = (id: string) => {
    const m = list.find((x) => x.id === id);
    // A new model gets a new MAC (with its vendor prefix) and no modules.
    setSlot({ ...slot, model: id, mac: "", moduleType: m?.modules?.[0]?.id ?? "", modules: 0 });
  };
  const modType = mods.find((x) => x.id === slot.moduleType) ?? mods[0];
  const modulePositions = (n: number) => (modType ? modType.keys * Math.max(1, modType.pages) : 0) * (n > 0 ? 1 : 0);
  const bodyKeys = model ? model.lineKeys + model.keys : 0;
  const maxIndex = (module: number) => (module === 0 ? bodyKeys : modulePositions(module));
  const nextFree = (): ConfigKey => {
    for (let module = 0; module <= (slot.modules || 0); module++) {
      for (let i = module === 0 ? (model?.lineKeys ?? 0) + 1 : 1; i <= maxIndex(module); i++) {
        if (!keys.some((k) => k.module === module && k.index === i)) return { module, index: i, kind: "blf" as ConfigKey["kind"], value: "", label: "", pickup: "" };
      }
    }
    return { module: 0, index: 1, kind: "blf" as ConfigKey["kind"], value: "", label: "", pickup: "" };
  };

  return (
    <fieldset>
      <legend>Model</legend>
      <label>Act like
        <select value={slot.model ?? ""} onChange={(e) => pickModel(val(e))}>
          <option value="">Generic softphone (no emulation)</option>
          {list.map((m) => <option key={m.id} value={m.id}>{m.vendor} {m.name}</option>)}
        </select>
      </label>
      {model && (
        <>
          <p class="hint">
            {model.lineKeys} line keys, {model.keys} programmable · sends “{model.userAgent.replace("{fw}", model.firmware).replace("{mac}", (slot.mac || "").replace(/:/g, "").toLowerCase())}”
            {model.notes && <><br />{model.notes}</>}
          </p>
          <div class="row">
            <label class="grow">MAC address<input value={slot.mac ?? ""} placeholder={`generated (${model.oui.match(/../g)?.join(":")}:…)`} onInput={(e) => setSlot({ ...slot, mac: val(e) })} /></label>
            <button class="icon small" title="New MAC" aria-label="Generate a new MAC address" onClick={() => setSlot({ ...slot, mac: "" })}>↻</button>
          </div>
          {mods.length > 0 && (
            <div class="row">
              <label class="grow">Expansion module
                <select value={slot.moduleType || mods[0].id} onChange={(e) => setSlot({ ...slot, moduleType: val(e) })}>
                  {mods.map((x) => <option key={x.id} value={x.id}>{x.name} ({x.keys}{x.pages > 1 ? `×${x.pages}` : ""} keys)</option>)}
                </select>
              </label>
              <label class="narrow">Count
                <select value={slot.modules || 0} onChange={(e) => setSlot({ ...slot, modules: Number(val(e)) })}>
                  {Array.from({ length: model.maxModules + 1 }, (_, n) => <option key={n} value={n}>{n}</option>)}
                </select>
              </label>
            </div>
          )}
          <label>Setup
            <select value={slot.setup ?? ""} onChange={(e) => setSlot({ ...slot, setup: val(e) as PhoneSlot["setup"] })}>
              <option value="">Manual (profile, account and keys here)</option>
              <option value="provisioned">Provisioned (fetch the phone's config files)</option>
            </select>
          </label>
          {slot.setup !== "provisioned" && (
            <>
              <div class="keyedit">
                <span class="label">Keys (line keys not listed here follow the phone's lines)</span>
                {keys.map((k, i) => (
                  <div key={i} class="keyrow">
                    <select title="Module" aria-label={`Key ${i + 1}: module`} value={k.module} onChange={(e) => setKey(i, { module: Number(val(e)) })}>
                      <option value={0}>Phone</option>
                      {Array.from({ length: slot.modules || 0 }, (_, n) => <option key={n} value={n + 1}>Mod {n + 1}</option>)}
                    </select>
                    <input class="idx" type="number" min={1} max={maxIndex(k.module) || undefined} title="Key position" aria-label={`Key ${i + 1}: position`} value={k.index} onInput={(e) => setKey(i, { index: Number(val(e)) || 1 })} />
                    <select title="Function" aria-label={`Key ${i + 1}: function`} value={k.kind} onChange={(e) => setKey(i, { kind: val(e) as ConfigKey["kind"] })}>
                      {KEY_KINDS.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
                    </select>
                    <input class="grow" aria-label={`Key ${i + 1}: value`} placeholder={k.kind === "line" ? "line 1…" : NEEDS_VALUE.has(k.kind) ? "number" : k.kind === "voicemail" ? "voicemail number" : ""}
                      value={k.value} onInput={(e) => setKey(i, { value: val(e) })} />
                    <input class="lbl" aria-label={`Key ${i + 1}: label`} placeholder="label" value={k.label} onInput={(e) => setKey(i, { label: val(e) })} />
                    {k.kind === "blf" && <input class="pick" aria-label={`Key ${i + 1}: pickup prefix`} title="Pickup prefix (pressing a ringing BLF key dials prefix + number)" placeholder="**" value={k.pickup} onInput={(e) => setKey(i, { pickup: val(e) })} />}
                    <button class="icon small" title="Remove" aria-label={`Remove key ${i + 1}`} onClick={() => setKeys(keys.filter((_, j) => j !== i))}>✕</button>
                  </div>
                ))}
                <button class="small" onClick={() => setKeys([...keys, nextFree()])}>+ Key</button>
              </div>
              <label title="Subscribe to one RFC 4662 resource list for all BLF keys (Asterisk resource_list) instead of one subscription per key">
                BLF list URI<input value={slot.blfList ?? ""} placeholder="none (one SUBSCRIBE per key)" onInput={(e) => setSlot({ ...slot, blfList: val(e) })} />
              </label>
            </>
          )}
          {slot.setup === "provisioned" && <p class="hint">Server, port, transport, account and keys come from the files; the connection profile below only supplies media and codecs.</p>}
          {slot.setup === "provisioned" && (
            <ProvisioningFields slot={slot} setSlot={setSlot} model={model} cfg={props.cfg} state={props.state}
              dirty={JSON.stringify(slot) !== JSON.stringify(props.saved)} />
          )}
        </>
      )}
    </fieldset>
  );
}

const DISCOVERY = [
  ["", "Fixed URL (no DHCP)"],
  ["file", "Import file"],
  ["simulated", "Simulated DHCP options"],
  ["hostlease", "This computer's DHCP lease (read only)"],
  ["inform", "DHCPINFORM probe (sends one packet)"],
  ["lab", "Lab DHCP (isolated Docker network only)"],
] as const;

// The provisioning settings of an emulated phone (server discovery, URL, credentials,
// overrides) and the last run's result and files.
export function ProvisioningFields(props: { slot: PhoneSlot; setSlot: (s: PhoneSlot) => void; model: Model; cfg: ConfigView; state: PhoneState; dirty: boolean }) {
  const { slot, setSlot, model } = props;
  const run = useAction();
  const ui = useUI();
  const [password, setPassword] = useState<string | null>(null);
  const hasPw = !!props.cfg.hasPassword["provisioning:" + slot.id];
  const [viewing, setViewing] = useState<{ name: string; text: string } | null>(null);
  const pv = slot.provisioning ?? ({} as PhoneSlot["provisioning"]);
  const P = (patch: Partial<PhoneSlot["provisioning"]>) => setSlot({ ...slot, provisioning: { ...pv, ...patch } });
  const val = (e: Event) => (e.target as HTMLInputElement).value;
  const files = (model.provisioning?.files ?? []).join(", ");
  const opts = pv.dhcpOptions ?? [];
  return (
    <div class="prov">
      <label>Find the config by
        <select value={pv.discovery ?? ""} onChange={(e) => P({ discovery: val(e) as PhoneSlot["provisioning"]["discovery"] })}>
          {DISCOVERY.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
        </select>
      </label>
      {(pv.discovery === "" || pv.discovery === undefined) && (
        <label>Server URL<input value={pv.url ?? ""} placeholder="tftp://host/ · http(s)://host/path/ · ftp://host/" onInput={(e) => P({ url: val(e) })} /></label>
      )}
      {pv.discovery === "file" && (
        <label>Files (one per line)
          <LinesArea value={(pv.files ?? []).join("\n")} placeholder="/path/to/y000000000000.cfg" onCommit={(t) => P({ files: t.split("\n").map((s) => s.trim()).filter(Boolean) })} />
        </label>
      )}
      {pv.discovery === "simulated" && (
        <div class="keyedit">
          <span class="label">DHCP options the phone “receives” (66, 150, 160, 43…)</span>
          {opts.map((o, i) => (
            <div key={i} class="keyrow">
              <input class="idx" type="number" aria-label={`DHCP option ${i + 1}: code`} value={o.code} onInput={(e) => P({ dhcpOptions: opts.map((x, j) => (j === i ? { ...x, code: Number(val(e)) } : x)) })} />
              <input class="grow" aria-label={`DHCP option ${i + 1}: value`} value={o.value} placeholder="192.0.2.10 or http://host/" onInput={(e) => P({ dhcpOptions: opts.map((x, j) => (j === i ? { ...x, value: val(e) } : x)) })} />
              <button class="icon small" title="Remove" aria-label={`Remove DHCP option ${i + 1}`} onClick={() => P({ dhcpOptions: opts.filter((_, j) => j !== i) })}>✕</button>
            </div>
          ))}
          <button class="small" onClick={() => P({ dhcpOptions: [...opts, { code: model.provisioning?.dhcpOptions?.[0] ?? 66, value: "" }] })}>+ Option</button>
        </div>
      )}
      {(pv.discovery === "hostlease" || pv.discovery === "inform" || pv.discovery === "lab") && (
        <label>Interface<input value={pv.interface ?? ""} placeholder={pv.discovery === "hostlease" ? "automatic (default route)" : "required, e.g. eth0"} onInput={(e) => P({ interface: val(e) })} /></label>
      )}
      {pv.discovery === "inform" && <p class="hint warn">Sends one DHCPINFORM from this computer's own address on this interface, at most one every 30 s. It never asks for an address and creates no lease. Linux only; needs root or CAP_NET_RAW.</p>}
      {pv.discovery === "lab" && <p class="hint warn">Full DHCP DISCOVER with the phone's MAC, only on the lab's isolated network ({"172.31.69.0/24"}); refused on any other interface. Meant for the lab's svst-cli container (docs/lab.md).</p>}
      <p class="hint">Files this model asks for: {files || "–"}</p>
      <details>
        <summary>Server login and TLS</summary>
        <div class="row">
          <label class="grow">User<input value={pv.user ?? ""} placeholder={model.provisioning?.ftpUser || "none"} onInput={(e) => P({ user: val(e) })} /></label>
          <label class="grow">Password
            <input type="password" value={password ?? ""} placeholder={hasPw ? "stored in keychain" : model.provisioning?.ftpPassword ? "model default" : "none"}
              onInput={(e) => setPassword(val(e))} />
          </label>
          <button class="small" disabled={password === null} title="Store in the keychain (empty deletes it)"
            onClick={async () => { await run(() => Svc.SetProvisioningPassword(slot.id, password ?? "")); setPassword(null); }}>Save</button>
        </div>
        <label>Extra CA file (PEM)<input value={pv.caFile ?? ""} onInput={(e) => P({ caFile: val(e) })} /></label>
        <div class="row">
          <label class="grow">Client certificate<input value={pv.clientCert ?? ""} onInput={(e) => P({ clientCert: val(e) })} /></label>
          <label class="grow">Client key<input value={pv.clientKey ?? ""} onInput={(e) => P({ clientKey: val(e) })} /></label>
        </div>
        <label class="check"><input type="checkbox" checked={!!pv.insecure} onChange={(e) => P({ insecure: (e.target as HTMLInputElement).checked })} />Skip certificate verification</label>
      </details>
      <ProvisionResult state={props.state} dirty={props.dirty}
        fetch={() => run(() => Svc.Provision(slot.id))}
        view={async (name) => {
          const text = await run(() => Svc.ProvisionFile(slot.id, name));
          if (text !== undefined) setViewing({ name, text });
        }}
        copy={async () => {
          if (await ui.confirm("Copy to manual", "Save the provisioned server and account as a profile and account (the password goes to the keychain), copy the keys, and switch this phone to manual setup?", "Copy"))
            run(() => Svc.CopyToManual(slot.id));
        }} />
      {viewing && <FileView name={viewing.name} text={viewing.text} close={() => setViewing(null)} />}
      <label>Local overrides (key = value, one per line)
        <LinesArea value={(pv.overrides ?? []).map((o) => `${o.key} = ${o.value}`).join("\n")} placeholder="account.1.sip_server.1.address = 192.0.2.5"
          onCommit={(t) => P({ overrides: parseOverrides(t) })} />
      </label>
    </div>
  );
}

// "key = value" lines → settings (lines without "=" are ignored).
export function parseOverrides(text: string): { key: string; value: string }[] {
  return text
    .split("\n")
    .map((l) => l.split("="))
    .filter((p) => p.length >= 2 && p[0].trim())
    .map(([k, ...v]) => ({ key: k.trim(), value: v.join("=").trim() }));
}

// A textarea that keeps what is typed and hands it over when it loses focus.
function LinesArea(props: { value: string; placeholder?: string; onCommit: (text: string) => void }) {
  const [text, setText] = useState<string | null>(null);
  return (
    <textarea rows={2} value={text ?? props.value} placeholder={props.placeholder}
      onInput={(e) => setText((e.target as HTMLTextAreaElement).value)}
      onBlur={() => { if (text !== null) props.onCommit(text); setText(null); }} />
  );
}

// The last provisioning run: status, files (view the raw file), notes, actions.
function ProvisionResult(props: { state: PhoneState; dirty: boolean; fetch: () => void; view: (name: string) => void; copy: () => void }) {
  const pv = props.state.emulation?.provision;
  const notes = pv?.warnings ?? [];
  const problems = notes.filter((n) => n.level !== "info");
  const info = notes.filter((n) => n.level === "info");
  const note = (n: phone.ProvisionNote, i: number) => (
    <li key={i} class={n.level}>
      {n.file && <code>{n.file}{n.line ? `:${n.line}` : ""}</code>} {n.key && <code>{n.key}</code>} {n.message}
    </li>
  );
  return (
    <div class="prov-result">
      <div class="row">
        <button class="small" disabled={props.dirty || pv?.status === "fetching"} title={props.dirty ? "Apply the changes first" : "Fetch the files now and restart the phone with them"}
          onClick={props.fetch}>Fetch now</button>
        <button class="small" disabled={!pv || pv.status === "failed" || pv.status === "fetching"} onClick={props.copy}>Copy to manual</button>
        {pv && <span class={`prov-status ${pv.status}`}>{pv.status}</span>}
      </div>
      {!pv && <p class="hint">Not fetched yet: Apply, or Fetch now.</p>}
      {pv && (
        <>
          <p class="hint">
            {pv.source}{pv.url && <> · <code>{pv.url}</code></>} · {pv.accounts} account(s), {pv.keys} key(s)
            {pv.error && <><br /><span class="bad">{pv.error}</span></>}
          </p>
          <ul class="prov-files">
            {(pv.files ?? []).map((f) => (
              <li key={f.url} class={f.status}>
                <span class="prov-file-status">{f.status}</span>
                {f.status === "ok" ? <button class="plain link" title="View the file" onClick={() => props.view(f.name)}>{f.name}</button> : <span>{f.name}</span>}
                {f.status === "ok" && <span class="muted"> {f.size} B</span>}
                {f.error && <span class="bad"> {f.error}</span>}
              </li>
            ))}
          </ul>
          {problems.length > 0 && <ul class="prov-notes">{problems.map(note)}</ul>}
          {info.length > 0 && (
            <details>
              <summary>{info.length} remark(s): settings not used by the emulation…</summary>
              <ul class="prov-notes">{info.map(note)}</ul>
            </details>
          )}
          {(pv.log?.length ?? 0) > 0 && (
            <details>
              <summary>Log</summary>
              <pre class="prov-log">{pv.log!.join("\n")}</pre>
            </details>
          )}
        </>
      )}
    </div>
  );
}

// A fetched provisioning file, read-only, in a dialog.
function FileView(props: { name: string; text: string; close: () => void }) {
  return (
    <Modal title={props.name} close={props.close} class="file-view">
      {/* tabIndex: a keyboard user can scroll a long file. */}
      <pre tabIndex={0} aria-label={`Contents of ${props.name}`}>{props.text}</pre>
      <div class="modal-buttons">
        <button class="primary" onClick={props.close}>Close</button>
      </div>
    </Modal>
  );
}
