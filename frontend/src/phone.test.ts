// Unit tests (bun test) for phone.tsx's text helpers and card memo comparison.
import { expect, test } from "bun:test";
import type { ConfigView, PhoneState } from "./api";
import { prettyRemote, sameCard } from "./phone";

test("prettyRemote", () => {
  expect(prettyRemote('"Plain 1001" <sip:1001@127.0.0.1>')).toBe("Plain 1001 (1001)");
  expect(prettyRemote("<sip:1002@pbx;transport=tcp>")).toBe("1002");
  expect(prettyRemote('"1003" <sips:1003@pbx>')).toBe("1003");
  expect(prettyRemote("1004")).toBe("1004");
  expect(prettyRemote(undefined)).toBe("");
});

import { routeText } from "./phone";

test("routeText", () => {
  expect(routeText(undefined)).toBe("");
  expect(routeText({ mode: "direct", targets: [], using: "127.0.0.1:5060", trace: [] })).toBe("");
  expect(routeText({ mode: "dns", targets: [], using: "127.0.0.1:5061", trace: [] })).toBe("DNS → 127.0.0.1:5061");
  expect(routeText({ mode: "proxy", targets: [], using: "10.0.0.1:5060", trace: [] })).toBe("via proxy → 10.0.0.1:5060");
});

import { txText } from "./phone";
import type { Audio } from "./api";

test("txText for non-beacon sources", () => {
  const base = { tx: "off", source: "wav" } as unknown as Audio;
  expect(txText(base).text).toBe("Tx: sending WAV (not checked)");
  expect(txText({ ...base, sourceError: "no such file" } as Audio).cls).toBe("bad");
  expect(txText({ ...base, tx: "ok", txBy: "Phone 2 L1", source: "tone" } as Audio).text).toContain("heard by Phone 2 L1");
});

// A phone state with one line; peer links it to another phone's line.
function ph(id: string, status = "idle", peer?: { id: string; line: number }, since = 0): PhoneState {
  return { id, name: id, index: 0, identity: `${id}@lab`, lines: [{ index: 0, status, peer, since, dtmf: { rfc4733: "", inband: "", info: "" } }] } as unknown as PhoneState;
}

test("sameCard: re-render only for what the card shows", () => {
  const cfg = {} as ConfigView;
  const fn = () => {};
  const props = (state: PhoneState, phones: PhoneState[], now: number) => ({ state, phones, cfg, now, onGear: fn, onLog: () => {} });
  const a = ph("a"), b = ph("b");
  // Another phone's update, idle card, clock tick: no re-render.
  const b2 = ph("b", "ringing");
  expect(sameCard(props(a, [a, b], 1000), props(a, [a, b2], 5000))).toBe(true);
  // Own state changed.
  const a2 = ph("a", "dialing");
  expect(sameCard(props(a, [a, b], 0), props(a2, [a2, b], 0))).toBe(false);
  // A renamed phone (quick-dial button, verdict names).
  const bRenamed = { ...b, name: "Bee" };
  expect(sameCard(props(a, [a, b], 0), props(a, [a, bRenamed], 0))).toBe(false);
  // In a call: the clock matters per second, and so does the peer's line.
  const ac = ph("a", "connected", { id: "b", line: 0 }, 1);
  const bc = ph("b", "connected", { id: "a", line: 0 }, 1);
  expect(sameCard(props(ac, [ac, bc], 1000), props(ac, [ac, bc], 1900))).toBe(true);
  expect(sameCard(props(ac, [ac, bc], 1000), props(ac, [ac, bc], 2000))).toBe(false);
  // The peer's other changes don't matter; the DTMF digits it received do.
  const bc2 = ph("b", "held", { id: "a", line: 0 }, 1);
  expect(sameCard(props(ac, [ac, bc], 1000), props(ac, [ac, bc2], 1000))).toBe(true);
  const bc3 = ph("b", "connected", { id: "a", line: 0 }, 1);
  (bc3.lines[0] as unknown as { dtmf: { rfc4733: string } }).dtmf.rfc4733 = "5";
  expect(sameCard(props(ac, [ac, bc], 1000), props(ac, [ac, bc3], 1000))).toBe(false);
});

test("phoneNews: what a screen reader hears", async () => {
  const { phoneNews } = await import("./announce");
  const line = (status: string, extra: object = {}) => ({ index: 0, status, remote: '"Bob" <sip:1002@lab>', dtmf: { rfc4733: "", inband: "", info: "" }, ...extra });
  const st = (reg: string, lines: object[]) => ({ id: "a", name: "Phone 1", index: 0, reg, lines }) as unknown as PhoneState;
  const p2 = { id: "b", name: "Phone 2", index: 1, lines: [] } as unknown as PhoneState;
  const texts = (a: PhoneState | undefined, b: PhoneState) => phoneNews(a, b, [b, p2]).map((n) => `${n.urgent ? "!" : ""}${n.text}`);

  expect(texts(undefined, st("registered", [line("idle")]))).toEqual([]);
  expect(texts(st("registering", [line("idle")]), st("registered", [line("idle")]))).toEqual(["Phone 1 registered"]);
  expect(texts(st("registered", [line("idle")]), st("registered", [line("ringing")]))).toEqual(["!Phone 1: incoming call from Bob (1002)"]);
  expect(texts(st("registered", [line("ringing")]), st("registered", [line("connected")]))).toEqual(["Phone 1: connected to Bob (1002)"]);
  const heard = line("connected", { audio: { status: "tone", hearIndex: 1, hearLine: 0, hearOwn: false, tx: "ok", txBy: "Phone 2 L1" } });
  expect(texts(st("registered", [line("connected", { audio: { status: "waiting", tx: "" } })]), st("registered", [heard]))).toEqual([
    "Phone 1: hears Phone 2 L1", "Phone 1: heard by Phone 2 L1",
  ]);
  // Packet counts change all the time: nothing new to say.
  expect(texts(st("registered", [heard]), st("registered", [{ ...heard }]))).toEqual([]);
  expect(texts(st("registered", [line("connected")]), st("registered", [line("idle")]))).toEqual(["Phone 1: call ended"]);
});

test("Announcer: rate-limited, urgent goes at once", async () => {
  const { Announcer, ANNOUNCE_MS } = await import("./ui");
  let t = 10_000;
  const said: string[] = [];
  const a = new Announcer((text, urgent) => said.push(`${urgent ? "!" : ""}${text}`), () => t);
  a.announce("one");
  a.announce("two");
  a.announce("two");
  a.announce("ring", true);
  expect(said).toEqual(["one", "!ring"]);
  t += ANNOUNCE_MS;
  await new Promise((r) => setTimeout(r, ANNOUNCE_MS + 50));
  expect(said).toEqual(["one", "!ring", "two"]);
});

test("shortcuts need Alt alone", async () => {
  const { shortcutFor } = await import("./display");
  const k = (code: string, m: Partial<{ altKey: boolean; ctrlKey: boolean; metaKey: boolean; shiftKey: boolean }> = {}) =>
    shortcutFor({ altKey: false, ctrlKey: false, metaKey: false, shiftKey: false, code, ...m });
  expect(k("KeyA")).toBeNull();
  expect(k("KeyA", { altKey: true })).toBe("KeyA");
  expect(k("KeyA", { altKey: true, ctrlKey: true })).toBeNull();
  expect(k("KeyZ", { altKey: true })).toBeNull();
});

test("display settings: empty follows the system", async () => {
  const { resolved } = await import("./display");
  const none = { theme: "", motion: "", scale: 0, noShortcuts: false };
  expect(resolved(none, true, false)).toEqual({ theme: "light", motion: "full", scale: 100 });
  expect(resolved(none, false, true)).toEqual({ theme: "dark", motion: "reduce", scale: 100 });
  expect(resolved({ ...none, theme: "dark", motion: "full", scale: 150 }, true, true)).toEqual({ theme: "dark", motion: "full", scale: 150 });
});
