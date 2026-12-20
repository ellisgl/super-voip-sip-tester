// svst lab WebRTC reference test: two JsSIP phones in headless Chromium call each other
// over WS/WSS with DTLS-SRTP + ICE (the 3xxx WebRTC extensions). Each phone sends its own tone
// (caller 700 Hz, callee 1300 Hz); each must hear the other's. Echo cases: caller hears itself.
//
// Usage: bun src/webrtc-test.ts [--host 127.0.0.1] [--only asterisk|freeswitch] [--filter text] [--secs 4] [-v]
import { chromium, type Page } from "playwright";

const args = process.argv.slice(2);
const opt = (name: string, def = "") => {
  const i = args.indexOf(`--${name}`);
  return i >= 0 ? args[i + 1] : def;
};
const host = opt("host", process.env.LAB_BIND_IP || "127.0.0.1");
const only = opt("only");
const filter = opt("filter");
const secs = Number(opt("secs", "4"));
const verbose = args.includes("-v") || args.includes("--verbose");

const WS: Record<string, Record<string, string>> = {
  asterisk: { ws: `ws://${host}:8088/ws`, wss: `wss://${host}:8089/ws` },
  freeswitch: { ws: `ws://${host}:5066`, wss: `wss://${host}:7443` },
};
const TONE = { caller: 700, callee: 1300 };

type Case = { name: string; pbx: string; transport: string; caller: string; callee?: string; dial: string };
const cases: Case[] = [];
for (const pbx of ["asterisk", "freeswitch"]) {
  cases.push(
    { name: `${pbx} wss webrtc`, pbx, transport: "wss", caller: "3001", callee: "3005", dial: "3005" },
    { name: `${pbx} ws webrtc`, pbx, transport: "ws", caller: "3002", callee: "3006", dial: "3006" },
    { name: `${pbx} wss webrtc echo 9196`, pbx, transport: "wss", caller: "3003", dial: "9196" },
  );
}

const pageJs = await Bun.file(new URL("../dist/page.js", import.meta.url)).text();

const browser = await chromium.launch({
  args: [
    "--use-fake-ui-for-media-stream",
    "--autoplay-policy=no-user-gesture-required",
    "--allow-loopback-in-peer-connection",
    // one flag: a second --disable-features would override the first
    "--disable-features=WebRtcHideLocalIpsWithMdns,LocalNetworkAccessChecks",
    "--ignore-certificate-errors", // lab CA is checked by `make smoke`; this client is a media reference
  ],
});

async function phone(role: "caller" | "callee", c: Case, ext: string): Promise<Page> {
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  if (verbose) {
    page.on("console", (m) => console.log(`    [${role}] ${m.type()}: ${m.text()}`));
    page.on("pageerror", (e) => console.log(`    [${role}] pageerror: ${e.message}`));
  }
  await page.goto("about:blank");
  await page.addScriptTag({ content: pageJs });
  await page.evaluate(
    (cfg) => (window as any).lab.start(cfg),
    {
      wsUrl: WS[c.pbx][c.transport],
      uri: `sip:${ext}@${host}`,
      password: `lab-${ext}`,
      tone: TONE[role],
      autoAnswer: role === "callee",
    },
  );
  return page;
}

const state = (p: Page) => p.evaluate(() => (window as any).lab.state);
async function until(p: Page, key: string, ms = 10000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    const s = await state(p);
    if (s[key]) return true;
    if (s.error) throw new Error(s.error);
    await Bun.sleep(100);
  }
  return false;
}
// returns [dB at wanted tone, dB at the other tone]
const level = (p: Page, want: number, other: number) =>
  p.evaluate(([w, o]) => (window as any).lab.measure([w, o]), [want, other]);

async function run(c: Case): Promise<[boolean, string]> {
  const pages: Page[] = [];
  try {
    const caller = await phone("caller", c, c.caller);
    pages.push(caller);
    const callee = c.callee ? await phone("callee", c, c.callee) : undefined;
    if (callee) pages.push(callee);
    for (const p of pages) if (!(await until(p, "registered"))) return [false, "registration timeout"];
    await caller.evaluate((t) => (window as any).lab.call(t), `sip:${c.dial}@${host}`);
    for (const p of pages) if (!(await until(p, "established"))) return [false, "call not established"];
    await Bun.sleep(secs * 1000);

    const notes: string[] = [];
    let ok = true;
    const check = async (p: Page, who: string, want: number, other: number) => {
      const [w, o] = await level(p, want, other);
      const good = w > -70 && w - o > 20;
      ok &&= good;
      notes.push(`${who} hears ${want}Hz ${w.toFixed(0)}dB (other ${o.toFixed(0)}dB)`);
    };
    if (callee) {
      await check(caller, "caller", TONE.callee, TONE.caller);
      await check(callee, "callee", TONE.caller, TONE.callee);
    } else {
      await check(caller, "caller", TONE.caller, TONE.callee);
    }
    await caller.evaluate(() => (window as any).lab.stats());
    const s = await state(caller);
    notes.push(`codec ${s.codec || "?"}`, `dtls ${s.dtls || "?"}`);
    if (!String(s.dtls).startsWith("connected")) ok = false;
    return [ok, notes.join("; ")];
  } catch (e) {
    return [false, String(e)];
  } finally {
    for (const p of pages) {
      await p.evaluate(() => (window as any).lab.stop()).catch(() => {});
      await p.context().close().catch(() => {});
    }
  }
}

const selected = cases.filter((c) => (!only || c.pbx === only) && c.name.includes(filter));
let failed = 0;
for (const c of selected) {
  const t0 = Date.now();
  const [ok, detail] = await run(c);
  if (!ok) failed++;
  console.log(`${ok ? "PASS" : "FAIL"}  ${c.name.padEnd(30)} ${((Date.now() - t0) / 1000).toFixed(1)}s  ${detail}`);
}
console.log(`\n${selected.length - failed}/${selected.length} passed`);
await browser.close();
process.exit(failed ? 1 : 0);
