// The gear panel: one phone's settings (connection profile, account, lines, audio,
// emulated model). It edits local copies and saves them through Svc when you press Save;
// the Go side then re-applies the phone and a "config" event refreshes everything.
import { useEffect, useState } from "preact/hooks";
import { DTMF_MODES, Svc, type Account, type ConfigView, type PhoneSlot, type PhoneState, type Profile } from "./api";
import { AudioFields } from "./audio";
import { ModelFields } from "./emu";
import { useAction, useUI } from "./ui";

const TRANSPORTS = ["udp", "tcp", "tls", "ws", "wss"] as const;
const MEDIA = [
  ["rtp", "RTP (plain)"],
  ["sdes", "SRTP (SDES)"],
  ["webrtc", "WebRTC (ICE + DTLS-SRTP)"],
] as const;
const DEFAULT_PORT: Record<string, number> = { udp: 5060, tcp: 5060, tls: 5061, ws: 80, wss: 443 };
const LOOKUPS = [
  ["", "Fixed address (host + port)"],
  ["srv", "DNS SRV (_sip._udp, _sips._tcp…)"],
  ["naptr", "DNS NAPTR → SRV (RFC 3263)"],
] as const;
const FAMILIES = [
  ["", "Auto"],
  ["ipv4", "IPv4 only"],
  ["ipv6", "IPv6 only"],
] as const;

const blankProfile = (): Profile =>
  ({ id: "", name: "", server: "", port: 0, transport: "udp", wsPath: "", media: "rtp", codecs: [], caFile: "", tlsInsecure: false, bindIp: "", registerExpiry: 0, dtmfMode: "",
    lookup: "", dnsServer: "", outboundProxy: "", ipFamily: "", tlsClientCert: "", tlsClientKey: "", tlsServerName: "", iceServers: [], iceRelayOnly: false, sessionTimer: 0 }) as Profile;
const blankAccount = (): Account => ({ id: "", name: "", user: "", authUser: "", displayName: "", domain: "" }) as Account;

// GearPanel edits one phone. slot, prof and acct are working copies; the password is
// only sent when it was touched (pwTouched), so an empty field doesn't clear it.
export function GearPanel(props: { cfg: ConfigView; state: PhoneState; slot: PhoneSlot; close: () => void }) {
  const { cfg, state } = props;
  const run = useAction();
  const ui = useUI();

  const [slot, setSlot] = useState<PhoneSlot>({ ...props.slot });
  const [prof, setProf] = useState<Profile>(() => cfg.profiles.find((p) => p.id === props.slot.profileId) ?? blankProfile());
  const [acct, setAcct] = useState<Account>(() => cfg.accounts.find((a) => a.id === props.slot.accountId) ?? blankAccount());
  const [password, setPassword] = useState("");
  const [pwTouched, setPwTouched] = useState(false);

  // Keep the forms in step when another save changes the config underneath us.
  useEffect(() => {
    const p = cfg.profiles.find((x) => x.id === slot.profileId);
    if (p) setProf((cur) => (cur.id === p.id ? cur : p));
    const a = cfg.accounts.find((x) => x.id === slot.accountId);
    if (a) setAcct((cur) => (cur.id === a.id ? cur : a));
  }, [cfg]);

  const pickProfile = (id: string) => {
    setSlot({ ...slot, profileId: id });
    setProf(cfg.profiles.find((p) => p.id === id) ?? blankProfile());
  };
  const pickAccount = (id: string) => {
    setSlot({ ...slot, accountId: id });
    setAcct(cfg.accounts.find((a) => a.id === id) ?? blankAccount());
    setPassword("");
    setPwTouched(false);
  };

  const profDirty = JSON.stringify(prof) !== JSON.stringify(cfg.profiles.find((p) => p.id === prof.id));
  const acctDirty = JSON.stringify(acct) !== JSON.stringify(cfg.accounts.find((a) => a.id === acct.id)) || pwTouched;

  // Offer to re-apply other phones that use what we just saved.
  const reapplyOthers = async (affected: string[], what: string) => {
    const others = affected.filter((id) => id !== state.id);
    if (others.length === 0) return;
    const names = others.map((id) => cfg.workspace.phones.find((s) => s.id === id)?.name ?? id).join(", ");
    if (await ui.confirm("Re-apply", `${names} also use this ${what}. Re-apply them now? Active calls on them will end.`, "Re-apply")) {
      for (const id of others) await run(() => Svc.Reapply(id));
    }
  };

  const saveProfile = async (asNew: boolean) => {
    const p = { ...prof, id: asNew ? "" : prof.id };
    if (asNew) {
      const name = await ui.prompt("New profile", "Name for the new profile:", prof.name + " (copy)");
      if (!name) return;
      p.name = name;
    }
    const r = await run(() => Svc.SaveProfile(p as unknown as Parameters<typeof Svc.SaveProfile>[0]));
    if (!r) return;
    setProf({ ...p, id: r.id });
    setSlot((s) => ({ ...s, profileId: r.id }));
    ui.toast(`Profile “${p.name}” saved`, "info");
    if (!asNew) await reapplyOthers(r.affected ?? [], "profile");
  };

  const saveAccount = async (asNew: boolean) => {
    const a = { ...acct, id: asNew ? "" : acct.id };
    const r = await run(() => Svc.SaveAccount(a, password, pwTouched));
    if (!r) return;
    setAcct({ ...a, id: r.id });
    setSlot((s) => ({ ...s, accountId: r.id }));
    setPwTouched(false);
    setPassword("");
    ui.toast(`Account “${a.name || a.user}” saved`, "info");
    if (!asNew) await reapplyOthers(r.affected ?? [], "account");
  };

  const deleteProfile = async () => {
    if (!(await ui.confirm("Delete profile", `Delete “${prof.name}”?`, "Delete"))) return;
    await run(() => Svc.DeleteProfile(prof.id));
  };
  const deleteAccount = async () => {
    if (!(await ui.confirm("Delete account", `Delete “${acct.name}” and its stored password?`, "Delete"))) return;
    await run(() => Svc.DeleteAccount(acct.id));
  };

  const apply = async () => {
    if (profDirty || acctDirty) {
      if (!(await ui.confirm("Unsaved changes", "The profile or account has unsaved edits. Apply without them?", "Apply anyway"))) return;
    }
    const audioOnly = JSON.stringify({ ...slot, audio: null }) === JSON.stringify({ ...props.slot, audio: null });
    const busy = !audioOnly && state.lines.some((l) => l.status !== "idle");
    if (busy && !(await ui.confirm("Apply settings", `${state.name} has active calls. Applying unregisters and reconnects, ending them.`, "Apply"))) return;
    const ok = await run(async () => {
      await Svc.ConfigurePhone(slot);
      return true;
    });
    if (ok) props.close();
  };

  const remove = async () => {
    if (!(await ui.confirm("Remove phone", `Remove ${state.name} from this workspace?`, "Remove"))) return;
    if (await run(async () => { await Svc.RemovePhone(state.id); return true; })) props.close();
  };

  const codecs = prof.codecs?.length ? prof.codecs : cfg.codecs.map((c) => c.name);
  const enabled = new Set(prof.codecs?.length ? prof.codecs : cfg.codecs.map((c) => c.name));
  const allCodecs = [...codecs, ...cfg.codecs.map((c) => c.name).filter((n) => !codecs.includes(n))];
  const setCodecs = (list: string[]) => setProf({ ...prof, codecs: list });
  const toggleCodec = (n: string) => {
    const on = allCodecs.filter((c) => (c === n ? !enabled.has(c) : enabled.has(c)));
    setCodecs(on);
  };
  const moveCodec = (n: string) => {
    const list = allCodecs.filter((c) => enabled.has(c));
    const i = list.indexOf(n);
    if (i > 0) [list[i - 1], list[i]] = [list[i], list[i - 1]];
    setCodecs(list);
  };

  const P = <K extends keyof Profile>(k: K, v: Profile[K]) => setProf({ ...prof, [k]: v });
  const A = <K extends keyof Account>(k: K, v: Account[K]) => setAcct({ ...acct, [k]: v });
  const val = (e: Event) => (e.target as HTMLInputElement).value;
  const secure = prof.transport === "tls" || prof.transport === "wss";
  const ws = prof.transport === "ws" || prof.transport === "wss";

  return (
    <div class="drawer-back" onClick={props.close}>
      <aside class="drawer" onClick={(e) => e.stopPropagation()}>
        <div class="drawer-head">
          <h2>⚙ {state.name}</h2>
          <button class="icon" onClick={props.close} title="Close">✕</button>
        </div>

        <fieldset>
          <legend>Phone</legend>
          <label>Name<input value={slot.name} onInput={(e) => setSlot({ ...slot, name: val(e) })} /></label>
          <div class="row">
            <label>Lines
              <select value={slot.lines} onChange={(e) => setSlot({ ...slot, lines: Number(val(e)) })}>
                {[1, 2, 3, 4].map((n) => <option key={n} value={n}>{n}</option>)}
              </select>
            </label>
            <label class="check"><input type="checkbox" checked={slot.autoAnswer} onChange={(e) => setSlot({ ...slot, autoAnswer: (e.target as HTMLInputElement).checked })} />Auto-answer</label>
            <label class="check" title="Answer incoming calls with 183 Session Progress and the test beacon first (auto-answer then waits 3 s)">
              <input type="checkbox" checked={!!slot.earlyMedia} onChange={(e) => setSlot({ ...slot, earlyMedia: (e.target as HTMLInputElement).checked })} />Early media
            </label>
          </div>
          <p class="hint">Test tone {state.toneHz} Hz (set by the phone's position).</p>
        </fieldset>

        <ModelFields cfg={cfg} slot={slot} setSlot={setSlot} state={state} saved={props.slot} />

        <AudioFields value={slot.audio} onChange={(audio) => setSlot({ ...slot, audio })} />

        <fieldset>
          <legend>Connection profile</legend>
          <select value={slot.profileId} onChange={(e) => pickProfile(val(e))}>
            {cfg.profiles.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
          <label>Name<input value={prof.name} onInput={(e) => P("name", val(e))} /></label>
          <div class="row">
            <label class="grow">{prof.lookup ? "SIP domain" : "Server"}<input value={prof.server} placeholder={prof.lookup ? "example.com" : "pbx.example.com"} onInput={(e) => P("server", val(e))} /></label>
            {!prof.lookup && (
              <label class="narrow">Port<input type="number" value={prof.port || ""} placeholder={String(DEFAULT_PORT[prof.transport])} onInput={(e) => P("port", Number(val(e)) || 0)} /></label>
            )}
          </div>
          <label>Find the server by
            <select value={prof.lookup} onChange={(e) => P("lookup", val(e) as Profile["lookup"])}>
              {LOOKUPS.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
            </select>
          </label>
          <div class="row">
            <label>Transport
              <select value={prof.transport} onChange={(e) => P("transport", val(e) as Profile["transport"])}>
                {TRANSPORTS.map((t) => <option key={t} value={t}>{t.toUpperCase()}</option>)}
              </select>
            </label>
            <label class="grow">Media
              <select value={prof.media} onChange={(e) => P("media", val(e) as Profile["media"])}>
                {MEDIA.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
              </select>
            </label>
          </div>
          <label>DTMF (dialpad default)
            <select value={prof.dtmfMode || "rfc4733"} onChange={(e) => P("dtmfMode", val(e) as Profile["dtmfMode"])}>
              {DTMF_MODES.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
            </select>
          </label>
          {ws && (
            <label>WebSocket path<input value={prof.wsPath} placeholder="/ (Asterisk uses /ws)" onInput={(e) => P("wsPath", val(e))} /></label>
          )}
          {prof.media === "sdes" && !secure && <p class="hint warn">SDES keys travel in the SDP: use TLS so they are not sent in clear text.</p>}
          {prof.media !== "webrtc" && ws && <p class="hint">FreeSWITCH always uses WebRTC media for WS/WSS phones.</p>}
          <div class="codecs">
            <span class="label">Codecs (offer order)</span>
            {allCodecs.map((n) => {
              const info = cfg.codecs.find((c) => c.name === n);
              return (
                <div key={n} class={`codec ${enabled.has(n) ? "" : "off"}`}>
                  <label class="check">
                    <input type="checkbox" checked={enabled.has(n)} disabled={!info?.available} onChange={() => toggleCodec(n)} />
                    {n.toUpperCase()}
                    {!info?.available && <span class="muted"> (not in this build)</span>}
                  </label>
                  {enabled.has(n) && <button class="icon small" title="Move up" onClick={() => moveCodec(n)}>↑</button>}
                </div>
              );
            })}
          </div>
          {secure && (
            <>
              <label>Extra CA file (PEM)<input value={prof.caFile} placeholder="system roots only" onInput={(e) => P("caFile", val(e))} /></label>
              <label class="check"><input type="checkbox" checked={prof.tlsInsecure} onChange={(e) => P("tlsInsecure", (e.target as HTMLInputElement).checked)} />Skip certificate verification (insecure)</label>
              <div class="row">
                <label class="grow">Client certificate (PEM)<input value={prof.tlsClientCert} placeholder="none" onInput={(e) => P("tlsClientCert", val(e))} /></label>
                <label class="grow">Client key (PEM)<input value={prof.tlsClientKey} placeholder="none" onInput={(e) => P("tlsClientKey", val(e))} /></label>
              </div>
              <label>Certificate name (SNI)<input value={prof.tlsServerName} placeholder="the server or proxy name" onInput={(e) => P("tlsServerName", val(e))} /></label>
            </>
          )}
          {prof.media === "webrtc" && (
            <>
              <label>STUN / TURN servers (one per line)
                <textarea
                  rows={2}
                  value={prof.iceServers.join("\n")}
                  placeholder={"stun:stun.example.org:3478\nturn:turn.example.org:3478?transport=udp"}
                  onInput={(e) => P("iceServers", (e.target as HTMLTextAreaElement).value.split("\n").map((s) => s.trim()).filter(Boolean))}
                />
              </label>
              <p class="hint">TURN servers that need a username and password are not supported yet.</p>
              <label class="check"><input type="checkbox" checked={prof.iceRelayOnly} onChange={(e) => P("iceRelayOnly", (e.target as HTMLInputElement).checked)} />Relay (TURN) candidates only</label>
            </>
          )}
          <details>
            <summary>Advanced</summary>
            <div class="row">
              <label class="grow">Local address<input value={prof.bindIp} placeholder="automatic" onInput={(e) => P("bindIp", val(e))} /></label>
              <label class="narrow">Expiry (s)<input type="number" value={prof.registerExpiry || ""} placeholder="300" onInput={(e) => P("registerExpiry", Number(val(e)) || 0)} /></label>
            </div>
            <div class="row">
              <label class="grow">Outbound proxy<input value={prof.outboundProxy} placeholder="none (host[:port])" onInput={(e) => P("outboundProxy", val(e))} /></label>
              <label>IP version
                <select value={prof.ipFamily} onChange={(e) => P("ipFamily", val(e) as Profile["ipFamily"])}>
                  {FAMILIES.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
                </select>
              </label>
            </div>
            <div class="row">
              <label class="grow">DNS server<input value={prof.dnsServer} placeholder="system resolver (ip[:port])" onInput={(e) => P("dnsServer", val(e))} /></label>
              <label class="narrow" title="RFC 4028 Session-Expires in seconds (0 = off, at least 90)">Session timer (s)
                <input type="number" value={prof.sessionTimer || ""} placeholder="off" onInput={(e) => P("sessionTimer", Number(val(e)) || 0)} />
              </label>
            </div>
          </details>
          <div class="buttons">
            <button disabled={!profDirty || !prof.id} onClick={() => saveProfile(false)}>Save</button>
            <button onClick={() => saveProfile(true)}>Save as new…</button>
            <button class="danger" disabled={!prof.id} onClick={deleteProfile}>Delete</button>
          </div>
        </fieldset>

        <fieldset>
          <legend>Account</legend>
          <select value={slot.accountId} onChange={(e) => pickAccount(val(e))}>
            {cfg.accounts.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
          </select>
          <div class="row">
            <label class="grow">Name<input value={acct.name} onInput={(e) => A("name", val(e))} /></label>
            <label class="grow">User / extension<input value={acct.user} onInput={(e) => A("user", val(e))} /></label>
          </div>
          <div class="row">
            <label class="grow">Auth user<input value={acct.authUser} placeholder="same as user" onInput={(e) => A("authUser", val(e))} /></label>
            <label class="grow">Display name<input value={acct.displayName} onInput={(e) => A("displayName", val(e))} /></label>
          </div>
          <label>Domain<input value={acct.domain} placeholder="same as server" onInput={(e) => A("domain", val(e))} /></label>
          <label>Password
            <input
              type="password"
              value={password}
              placeholder={cfg.hasPassword[acct.id] ? "stored in keychain (unchanged)" : "not set"}
              onInput={(e) => { setPassword(val(e)); setPwTouched(true); }}
            />
          </label>
          <div class="buttons">
            <button disabled={!acctDirty || !acct.id} onClick={() => saveAccount(false)}>Save</button>
            <button onClick={() => saveAccount(true)}>Save as new</button>
            <button class="danger" disabled={!acct.id} onClick={deleteAccount}>Delete</button>
          </div>
        </fieldset>

        <div class="drawer-foot">
          <button class="danger" onClick={remove}>Remove phone</button>
          <span class="grow" />
          <button onClick={props.close}>Cancel</button>
          <button class="primary" onClick={apply}>Apply</button>
        </div>
      </aside>
    </div>
  );
}
