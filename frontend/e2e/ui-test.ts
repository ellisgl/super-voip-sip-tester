// End-to-end UI test: drives the real app (built with `-tags server`, so Wails serves it
// over HTTP) in headless Chromium against the lab. Clicks through the phone cards, the
// gear panel and the scenario runner, and saves screenshots for a layout review.
//
//   make ui-test        (starts bin/svst-server, runs this in the lab's Playwright image)
//
// Env: SVST_URL (default http://localhost:34115), SHOTS (screenshot folder, default ./shots).
import { chromium, type Page } from "playwright";

const URL = process.env.SVST_URL ?? "http://localhost:34115";
const SHOTS = process.env.SHOTS ?? "shots";
const T = 20_000;

let step = 0;
const results: string[] = [];
async function check(name: string, fn: () => Promise<void>) {
  step++;
  const t0 = Date.now();
  try {
    await fn();
    results.push(`ok   ${step}. ${name} (${((Date.now() - t0) / 1000).toFixed(1)}s)`);
    console.log(results.at(-1));
  } catch (e) {
    console.log(`FAIL ${step}. ${name}: ${(e as Error).message.split("\n")[0]}`);
    for (const t of await page.locator(".toast").allTextContents()) console.log(`     toast: ${t}`);
    await page.screenshot({ path: `${SHOTS}/FAIL-${step}.png`, fullPage: true }).catch(() => {});
    throw e;
  }
}
// Every screenshot is also an accessibility scan (axe-core, WCAG 2.2 A/AA rules): what
// it finds goes to a11y.json next to the screenshots and into the summary at the end.
// A violation fails the test (PLAN.md 9.1); A11Y_STRICT=0 reports only, for local work.
const shot = async (name: string) => {
  await page.screenshot({ path: `${SHOTS}/${name}.png` });
  await a11y(name);
  await keyboardScan(name);
};

type AxeNode = { target: string[]; failureSummary?: string };
type AxeViolation = { id: string; impact: string; help: string; helpUrl: string; nodes: AxeNode[] };
const a11yFound: { screen: string; violations: AxeViolation[] }[] = [];
const AXE = await Bun.file(import.meta.resolve("axe-core/axe.min.js").replace("file://", "")).text();

// a11y scans the screen in the theme it is in, then in the other one (PLAN.md 9.1).
async function a11y(screen: string) {
  const has = await page.evaluate(() => "axe" in globalThis);
  if (!has) await page.addScriptTag({ content: AXE });
  const theme = await page.evaluate(() => document.documentElement.dataset.theme ?? "dark");
  for (const t of [theme, theme === "dark" ? "light" : "dark"]) {
    await page.evaluate((t) => { document.documentElement.dataset.theme = t; }, t);
    await axeScan(t === theme ? screen : `${screen} (${t})`);
  }
  await page.evaluate((t) => { document.documentElement.dataset.theme = t; }, theme);
}

async function axeScan(screen: string) {
  const violations = (await page.evaluate(async () => {
    const axe = (globalThis as unknown as { axe: { run: (ctx: unknown, opts: unknown) => Promise<{ violations: unknown[] }> } }).axe;
    const r = await axe.run(document, { runOnly: { type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"] } });
    return r.violations;
  })) as AxeViolation[];
  a11yFound.push({ screen, violations });
}

// keyboardScan finds what a mouse can use but a keyboard can't (PLAN.md 9.1): elements
// with a pointer cursor that can't take focus (axe can't see click handlers), and Tab
// stops without a visible focus indicator. Results go into the same report.
async function keyboardScan(screen: string) {
  const unreachable = await page.evaluate(() => {
    const out: string[] = [];
    for (const el of Array.from(document.querySelectorAll<HTMLElement>("body *"))) {
      if (getComputedStyle(el).cursor !== "pointer" || el.closest("button, a[href], input, select, textarea, label, summary")) continue;
      if (el.tabIndex >= 0) continue;
      if (getComputedStyle(el.parentElement!).cursor === "pointer") continue; // count the outermost only
      out.push(`${el.tagName.toLowerCase()}.${[...el.classList].join(".")} "${(el.textContent ?? "").trim().slice(0, 30)}"`);
    }
    return out;
  });
  const noRing: string[] = [];
  // Tab from the start of the page (or of the open dialog), then put the focus back.
  await page.evaluate(() => {
    (globalThis as unknown as { svstScanFrom: Element | null }).svstScanFrom = document.activeElement;
    (document.activeElement as HTMLElement | null)?.blur();
  });
  for (let i = 0; i < 60; i++) {
    await page.keyboard.press("Tab");
    const r = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null;
      if (!el || el === document.body) return null;
      const cs = getComputedStyle(el);
      const ring = (cs.outlineStyle !== "none" && parseFloat(cs.outlineWidth) > 0) || cs.boxShadow !== "none";
      return { ring, what: `${el.tagName.toLowerCase()} "${(el.getAttribute("aria-label") ?? el.textContent ?? el.getAttribute("placeholder") ?? "").trim().slice(0, 30)}"` };
    });
    if (!r) break;
    if (!r.ring) noRing.push(r.what);
  }
  await page.evaluate(() => {
    const el = (globalThis as unknown as { svstScanFrom: HTMLElement | null }).svstScanFrom;
    if (el && el.isConnected && el !== document.body) el.focus();
    else (document.activeElement as HTMLElement | null)?.blur();
  });
  const v: AxeViolation[] = [];
  if (unreachable.length) v.push({ id: "svst-pointer-not-focusable", impact: "serious", help: "Clickable but not reachable by keyboard", helpUrl: "", nodes: unreachable.map((t) => ({ target: [t] })) });
  if (noRing.length) v.push({ id: "svst-no-focus-indicator", impact: "serious", help: "Tab stop without a visible focus indicator", helpUrl: "", nodes: [...new Set(noRing)].map((t) => ({ target: [t] })) });
  a11yFound.push({ screen: `${screen} (keyboard)`, violations: v });
}

// a11yReport writes a11y.json and prints one line per rule: how many elements, on which screens.
async function a11yReport(): Promise<number> {
  await Bun.write(`${SHOTS}/a11y.json`, JSON.stringify(a11yFound, null, 2));
  const rules = new Map<string, { impact: string; help: string; nodes: Set<string>; screens: Set<string> }>();
  for (const { screen, violations } of a11yFound) {
    for (const v of violations) {
      const r = rules.get(v.id) ?? { impact: v.impact, help: v.help, nodes: new Set(), screens: new Set() };
      v.nodes.forEach((n) => r.nodes.add(n.target.join(" ")));
      r.screens.add(screen);
      rules.set(v.id, r);
    }
  }
  console.log(`\naccessibility (axe-core, WCAG 2.2 A/AA): ${rules.size} rules violated over ${a11yFound.length} screens`);
  for (const [id, r] of [...rules].sort((a, b) => b[1].nodes.size - a[1].nodes.size)) {
    console.log(`  ${r.impact.padEnd(8)} ${id}: ${r.nodes.size} elements, ${r.screens.size} screens. ${r.help}`);
  }
  return rules.size;
}

const browser = await chromium.launch();
// Dark like the screenshots in the docs; the Display check switches to light.
const ctx = await browser.newContext({ viewport: { width: 1280, height: 860 }, colorScheme: "dark" });
const page: Page = await ctx.newPage();
const consoleErrors: string[] = [];
page.on("console", (m) => m.type() === "error" && consoleErrors.push(m.text()));
page.on("pageerror", (e) => consoleErrors.push(String(e)));

const card = (name: string) => page.locator("section.card", { has: page.locator("h2.card-name", { hasText: new RegExp(`^${name}$`) }) });
const modalOK = async (value?: string) => {
  const m = page.locator(".modal form");
  await m.waitFor();
  if (value !== undefined) await m.locator("input").fill(value);
  await m.locator("button[type=submit]").click();
  await m.waitFor({ state: "detached" });
};
const toast = page.locator(".toast.error");
// Click a run button and wait for that run to start and finish.
async function runAndWait(panel: ReturnType<Page["locator"]>, button: string | RegExp) {
  await panel.getByRole("button", { name: button }).click();
  await panel.getByRole("button", { name: "■ Stop" }).waitFor({ timeout: T });
  await panel.locator(".scen-results strong", { hasText: "Last run" }).waitFor({ timeout: 90_000 });
}

// tabTo presses Tab until the focused element's name (aria-label, else its text)
// matches, proving it can be reached by keyboard. Fails after max presses.
async function tabTo(name: RegExp, max = 150, back = false) {
  for (let i = 0; i <= max; i++) {
    const got = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null;
      return el && el !== document.body ? (el.getAttribute("aria-label") ?? el.textContent ?? "").trim() : "";
    });
    if (name.test(got)) return;
    await page.keyboard.press(back ? "Shift+Tab" : "Tab");
  }
  throw new Error(`Tab never reached ${name}`);
}
// focusIn reports whether the focus is inside the element matching selector.
// inDialog waits until the focus is inside an open dialog.
const inDialog = () => page.waitForFunction(() => !!document.activeElement?.closest('[role="dialog"]'), null, { timeout: 5000 });
// closed presses Escape and waits for every dialog to go.
const closed = async () => {
  await page.keyboard.press("Escape");
  await page.locator('[role="dialog"]').first().waitFor({ state: "detached" });
  // The focus goes back to what opened the dialog.
  await page.waitForFunction(() => document.activeElement && document.activeElement !== document.body, null, { timeout: 2000 });
};
const focusIn = (selector: string) => page.evaluate((sel) => !!document.activeElement?.closest(sel), selector);
// said is everything the live regions announced so far (collected in the page).
const said = () => page.evaluate(() => (globalThis as unknown as { svstSaid: string[] }).svstSaid.join(" | "));

// Card renders per second over 5 s (PLAN.md 8.4: an update should re-render one card).
async function renderRate(): Promise<string> {
  const n = () => page.evaluate(() => (globalThis as unknown as { svstCardRenders: { n: number } }).svstCardRenders.n);
  const a = await n();
  await page.waitForTimeout(5000);
  return (((await n()) - a) / 5).toFixed(1);
}

try {
  await check("app loads; both phones register", async () => {
    await page.goto(URL);
    await card("Phone 1").locator(".badge.ok").waitFor({ timeout: T });
    await card("Phone 2").locator(".badge.ok").waitFor({ timeout: T });
    console.log(`  card renders: ${await renderRate()} /s with both phones idle`);
    await shot("01-main");
    await page.evaluate(() => {
      const g = globalThis as unknown as { svstSaid: string[] };
      g.svstSaid = [];
      new MutationObserver(() => {
        for (const el of document.querySelectorAll("[aria-live]")) if (el.textContent) g.svstSaid.push(el.textContent);
      }).observe(document.body, { subtree: true, childList: true, characterData: true });
    });
  });

  await check("keyboard only: dial, answer, hang up; announcements; panels trap and return focus", async () => {
    const p1 = card("Phone 1"), p2 = card("Phone 2");
    const number = ((await p1.getByRole("button", { name: /Call Phone 2/ }).getAttribute("title")) ?? "").replace("Dial ", "");
    await page.evaluate(() => {
    const el = (globalThis as unknown as { svstScanFrom: HTMLElement | null }).svstScanFrom;
    if (el && el.isConnected && el !== document.body) el.focus();
    else (document.activeElement as HTMLElement | null)?.blur();
  });
    await tabTo(/^Number to dial, Phone 1$/);
    await page.keyboard.type(number);
    await page.keyboard.press("Enter");
    await Promise.race([
      p2.locator(".lcd-text", { hasText: "Incoming" }).waitFor({ timeout: T }),
      p1.locator(".lcd-audio.ok", { hasText: "Rx: hearing Phone 2" }).waitFor({ timeout: T }),
    ]);
    if (await p2.locator(".lcd-text", { hasText: "Incoming" }).count()) {
      await page.keyboard.press("Alt+KeyN"); // to Phone 2
      if (!(await focusIn("#card-phone-2"))) throw new Error("Alt+N did not move to Phone 2");
      await page.keyboard.press("Alt+KeyA");
    }
    await p1.locator(".lcd-audio.ok", { hasText: "Rx: hearing Phone 2" }).waitFor({ timeout: T });
    await page.keyboard.press("Alt+KeyH");
    await p1.locator(".lcd-text", { hasText: "Ready" }).waitFor({ timeout: T });
    await page.waitForTimeout(2000); // the announcer joins news for 1.5 s
    const heard = await said();
    for (const want of [/connected to/, /hears Phone/, /call ended/]) {
      if (!want.test(heard)) throw new Error(`not announced: ${want} (announced: ${heard})`);
    }

    // Settings panel: Alt+G opens it, Tab stays inside, Escape closes, focus goes back.
    await page.keyboard.press("Alt+KeyG");
    const dlg = page.locator('[role="dialog"]');
    await dlg.waitFor();
    for (let i = 0; i < 80; i++) {
      await page.keyboard.press("Tab");
      if (!(await focusIn('[role="dialog"]'))) throw new Error(`focus left the settings panel after ${i + 1} Tabs`);
    }
    await page.keyboard.press("Escape");
    await dlg.waitFor({ state: "detached" });
    await page.waitForFunction(() => !!document.activeElement?.closest("section.card"), null, { timeout: 2000 })
      .catch(() => { throw new Error("focus did not go back to the phone card"); });

    // Shortcut list and Display dialog.
    await page.keyboard.press("Alt+Slash");
    await page.locator('[role="dialog"]', { hasText: "Keyboard shortcuts" }).waitFor();
    await inDialog();
    await shot("13-shortcuts");
    await closed();
    await tabTo(/^Display$/, 60, true); // back from the phone card to the toolbar
    await page.keyboard.press("Enter");
    await inDialog();
    await shot("14-display");
    // Focus starts on the theme's checked radio: ArrowDown moves System -> Light.
    await page.keyboard.press("ArrowDown");
    await page.waitForFunction(() => document.documentElement.dataset.theme === "light");
    await closed();
    await shot("15-main-light");
    await tabTo(/^Display$/, 10, true);
    await page.keyboard.press("Enter");
    await inDialog();
    await page.keyboard.press("ArrowUp"); // back to System
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
    await closed();

    // PBX console by keyboard: open, pick the AMI preset, connect, disconnect, close.
    await tabTo(/PBX console/, 10, true); // just before Display in the toolbar
    await page.keyboard.press("Enter");
    await inDialog();
    await tabTo(/^Lab Asterisk · AMI/);
    await page.keyboard.press("Enter");
    await tabTo(/^Connect$/);
    await page.keyboard.press("Enter");
    await page.locator('[role="dialog"]').getByRole("button", { name: "Disconnect" }).waitFor({ timeout: T });
    await tabTo(/^Disconnect$/);
    await page.keyboard.press("Enter");
    await page.locator('[role="dialog"]').getByRole("button", { name: "Connect", exact: true }).waitFor({ timeout: T });
    await closed();

    // Scenarios: Alt+R opens the panel when none is open.
    await page.keyboard.press("Alt+KeyR");
    await page.locator("div.drawer.scen").waitFor();
    await inDialog();
    await closed();
  });

  await check("call with the quick-dial button; Rx/Tx verdicts on both cards", async () => {
    await card("Phone 1").getByRole("button", { name: "Phone 2" }).click();
    await card("Phone 1").locator(".lcd-audio.ok", { hasText: "Rx: hearing Phone 2" }).waitFor({ timeout: T });
    await card("Phone 1").locator(".lcd-audio.ok", { hasText: "Tx: heard by Phone 2" }).waitFor({ timeout: T });
    await card("Phone 2").locator(".lcd-audio.ok", { hasText: "Rx: hearing Phone 1" }).waitFor({ timeout: T });
    await card("Phone 2").locator(".lcd-audio.ok", { hasText: "Tx: heard by Phone 1" }).waitFor({ timeout: T });
    await shot("01b-call");
    console.log(`  card renders: ${await renderRate()} /s with both phones in a call`);
  });

  await check("diagnostics panel: re-INVITE to PCMU from the codec picker", async () => {
    const c = card("Phone 1");
    await c.getByTitle("Diagnostics").click();
    await c.locator(".diag").waitFor();
    await c.locator(".diag select[title='Codec to switch to']").selectOption("pcmu");
    await c.getByRole("button", { name: "Re-INVITE" }).click();
    await c.locator(".lcd-small", { hasText: /^PCMU/ }).waitFor({ timeout: T });
    await c.locator(".lcd-audio.ok", { hasText: "Rx: hearing Phone 2" }).waitFor({ timeout: T });
    await shot("02-call-diagnostics");
    await c.getByTitle("Diagnostics").click();
  });

  await check("hold and resume", async () => {
    const c = card("Phone 1");
    await c.getByRole("button", { name: "Hold" }).click();
    await c.locator(".lcd-text", { hasText: "On hold" }).waitFor({ timeout: T });
    await c.getByRole("button", { name: "Resume" }).click();
    await c.locator(".lcd-text:not(:has-text('On hold'))").waitFor({ timeout: T });
  });

  await check("blind transfer through the Transfer… prompt (to the echo test)", async () => {
    const c = card("Phone 1");
    await c.getByRole("button", { name: "Transfer…" }).click();
    await modalOK("9196");
    await c.locator(".lcd-small", { hasText: "Last call:" }).waitFor({ timeout: T });
    // Phone 2 is now in a call with the echo test, hearing its own beacon.
    await card("Phone 2").locator(".lcd-audio", { hasText: "own beacon" }).waitFor({ timeout: T });
    await card("Phone 2").getByRole("button", { name: "Hang up" }).click();
    await card("Phone 2").locator(".lcd-text", { hasText: "Ready" }).waitFor({ timeout: T });
  });

  await check("early media switch on the card; ringback shows EARLY", async () => {
    const p2 = card("Phone 2");
    await p2.getByLabel("Early").check();
    await card("Phone 1").getByRole("button", { name: "Phone 2" }).click();
    await card("Phone 1").locator(".mos", { hasText: "EARLY" }).waitFor({ timeout: T });
    await shot("03-early-media");
    await card("Phone 1").locator(".lcd-audio.ok", { hasText: "Tx: heard by Phone 2" }).waitFor({ timeout: T });
    await card("Phone 1").getByRole("button", { name: "Hang up" }).click();
    await p2.getByLabel("Early").uncheck();
    await card("Phone 1").locator(".lcd-text", { hasText: "Ready" }).waitFor({ timeout: T });
  });

  await check("gear panel: DNS, proxy, TLS and ICE fields follow the choices", async () => {
    await card("Phone 1").getByTitle("Settings").click();
    const d = page.locator("div.drawer");
    await d.waitFor();
    await d.locator("label", { hasText: "Find the server by" }).locator("select").selectOption("naptr");
    await d.locator("label", { hasText: "SIP domain" }).waitFor();
    if (await d.locator("label.narrow", { hasText: "Port" }).count()) throw new Error("port field shown with a DNS lookup");
    await d.locator("label", { hasText: "Transport" }).locator("select").selectOption("tls");
    await d.locator("label", { hasText: "Client certificate" }).waitFor();
    await d.locator("label", { hasText: "Certificate name (SNI)" }).waitFor();
    await d.locator("label", { hasText: "Media" }).locator("select").selectOption("webrtc");
    await d.locator("label", { hasText: "STUN / TURN servers" }).waitFor();
    await d.locator("summary", { hasText: "Advanced" }).click();
    await d.locator("label", { hasText: "Outbound proxy" }).waitFor();
    await d.locator("label", { hasText: "Session timer" }).waitFor();
    await shot("04-gear");
    await d.getByRole("button", { name: "Cancel" }).click();
    await d.waitFor({ state: "detached" });
  });

  await check("gear audio: send silence and record; the card shows the recording", async () => {
    const p2 = card("Phone 2");
    await p2.getByTitle("Settings").click();
    const d = page.locator("div.drawer");
    await d.waitFor();
    const send = d.locator("fieldset.audio-fields label", { hasText: "Send" }).locator("select");
    await send.selectOption("wav");
    await d.locator(".audio-fields input[placeholder='/path/to/audio.wav']").waitFor();
    await send.selectOption("silence");
    await d.locator(".audio-fields .hint", { hasText: "Tx shows" }).waitFor();
    await d.getByLabel("Record calls").check();
    await d.locator(".audio-fields label", { hasText: "Recordings folder" }).waitFor();
    await shot("04b-gear-audio");
    await d.getByRole("button", { name: "Apply" }).click();
    await d.waitFor({ state: "detached" });

    await card("Phone 1").getByRole("button", { name: "Phone 2" }).click();
    await p2.locator(".lcd-audio", { hasText: "Tx: sending silence (not checked)" }).waitFor({ timeout: T });
    await p2.locator(".lcd-small", { hasText: "● Recording" }).waitFor({ timeout: T });
    await card("Phone 1").locator(".lcd-audio.bad", { hasText: "Rx: no audio" }).waitFor({ timeout: T });
    await card("Phone 1").getByRole("button", { name: "Hang up" }).click();
    await p2.locator(".lcd-small", { hasText: /Recorded .*\.wav/ }).waitFor({ timeout: T });

    // Back to the test tone, no recording.
    await p2.getByTitle("Settings").click();
    await d.waitFor();
    await send.selectOption("");
    await d.getByLabel("Record calls").uncheck();
    await d.getByRole("button", { name: "Apply" }).click();
    await d.waitFor({ state: "detached" });
  });

  await check("emulated phone: Phone 2 acts like a Yealink T28P with a BLF key on Phone 1", async () => {
    const p1 = card("Phone 1");
    const p2 = card("Phone 2");
    const ext1 = (await p1.locator(".title .muted").textContent())!.split("@")[0];
    await p2.getByTitle("Settings").click();
    const d = page.locator("div.drawer");
    await d.waitFor();
    await d.locator("label", { hasText: "Act like" }).locator("select").selectOption("yealink-t28p");
    await d.locator("label", { hasText: "Expansion module" }).waitFor();
    await d.getByRole("button", { name: "+ Key" }).click();
    const row = d.locator(".keyrow").first();
    await row.locator("input.grow").fill(ext1);
    await row.locator("input.lbl").fill("Phone 1");
    await shot("04c-gear-model");
    await d.getByRole("button", { name: "Apply" }).click();
    await d.waitFor({ state: "detached" });

    await p2.locator(".model-badge", { hasText: "SIP-T28P" }).waitFor({ timeout: T });
    await p2.locator(".badge.ok").waitFor({ timeout: T });
    const blf = p2.locator(".keys .key", { hasText: "Phone 1" });
    await blf.locator(".lamp.idle").waitFor({ timeout: T });
    await p1.getByRole("button", { name: "Phone 2" }).click();
    await blf.locator(".lamp.busy, .lamp.ringing").first().waitFor({ timeout: T });
    await shot("04d-keypanel");
    await p1.getByRole("button", { name: "Hang up" }).click();
    await blf.locator(".lamp.idle").waitFor({ timeout: T });
    await p2.getByRole("button", { name: "DND" }).click();
    await p2.locator("button.dnd").waitFor({ timeout: T });
    await p2.getByRole("button", { name: "DND" }).click();

    // Back to a generic softphone.
    await p2.getByTitle("Settings").click();
    await d.waitFor();
    await d.locator("label", { hasText: "Act like" }).locator("select").selectOption("");
    await d.getByRole("button", { name: "Apply" }).click();
    await d.waitFor({ state: "detached" });
    await p2.locator(".badge.ok").waitFor({ timeout: T });
    if (await p2.locator(".keypanel").count()) throw new Error("key panel still shown");
  });

  await check("provisioned phone: Phone 2 fetches a Yealink T28P's files from lab/provd", async () => {
    const p2 = card("Phone 2");
    const host = process.env.LAB_BIND_IP ?? "127.0.0.1";
    await p2.getByTitle("Settings").click();
    const d = page.locator("div.drawer");
    await d.waitFor();
    await d.locator("label", { hasText: "Act like" }).locator("select").selectOption("yealink-t28p");
    await d.locator("label", { hasText: "MAC address" }).locator("input").fill("00:15:65:a0:00:0d");
    await d.locator("label", { hasText: "Setup" }).locator("select").selectOption("provisioned");
    await d.locator("label", { hasText: "Server URL" }).locator("input").fill(`http://${host}:8780/ast/`);
    await d.getByRole("button", { name: "Apply" }).click();
    await d.waitFor({ state: "detached" });
    await p2.locator(".prov-line.ok").waitFor({ timeout: T });
    await p2.locator(".badge.ok").waitFor({ timeout: T });
    await p2.locator(".title .muted", { hasText: "1005@" }).waitFor({ timeout: T });
    await p2.locator(".keys .key", { hasText: "Sales" }).waitFor();

    await p2.getByTitle("Settings").click();
    await d.waitFor();
    await d.locator(".prov-files button", { hasText: "001565a0000d.cfg" }).click();
    await page.locator(".modal.file-view pre", { hasText: "#!version:1.0.0.1" }).waitFor();
    await shot("04e-provisioned");
    await page.locator(".modal.file-view").getByRole("button", { name: "Close" }).click();
    await d.locator("summary", { hasText: "remark(s)" }).waitFor();

    // Back to the generic phone on its own account.
    await d.locator("label", { hasText: "Act like" }).locator("select").selectOption("");
    await d.getByRole("button", { name: "Apply" }).click();
    await d.waitFor({ state: "detached" });
    await p2.locator(".title .muted", { hasText: "1002@" }).waitFor({ timeout: T });
    await p2.locator(".badge.ok").waitFor({ timeout: T });
  });

  const panel = page.locator("div.drawer.scen");
  await check("scenario panel opens with the lab examples", async () => {
    await page.getByRole("button", { name: "▶ Scenarios" }).click();
    await panel.waitFor();
    await panel.locator(".scen-help summary", { hasText: "✓" }).waitFor();
    await panel.locator(".log-tools select option", { hasText: "lab-registration.yaml" }).waitFor({ state: "attached" });
    const opts = await panel.locator(".log-tools select option").allTextContents();
    for (const f of ["lab-calls.yaml", "lab-dtmf.yaml", "lab-features.yaml", "lab-registration.yaml"])
      if (!opts.includes(f)) throw new Error(`missing example ${f}: ${opts}`);
    await shot("05-scenarios-new");
  });

  await check("live validation; clicking an error selects its line", async () => {
    await panel.locator(".log-tools select").selectOption("lab-dtmf.yaml");
    const ed = panel.locator("textarea.code");
    await panel.locator(".scen-list label", { hasText: "FreeSWITCH DTMF" }).waitFor();
    const text = await ed.inputValue();
    await ed.fill(text + "  - a.fly\n");
    const err = panel.locator(".scen-errors .link", { hasText: 'unknown action "fly"' });
    await err.waitFor();
    await panel.locator("span.muted", { hasText: "edited" }).waitFor();
    if (!(await panel.getByRole("button", { name: /Run all/ }).isDisabled())) throw new Error("Run all enabled with errors");
    await shot("06-scenarios-error");
    await err.click();
    const sel = await ed.evaluate((t: HTMLTextAreaElement) => t.value.slice(t.selectionStart, t.selectionEnd));
    if (sel.trim() !== "- a.fly") throw new Error(`selected ${JSON.stringify(sel)}`);
    await ed.fill(text);
    await panel.locator(".scen-help summary", { hasText: "✓ 2 scenarios" }).waitFor();
  });

  await check("run all of lab-dtmf.yaml: inline phones appear, then go", async () => {
    const sawInline = page.locator("section.card").nth(2).waitFor({ timeout: T }); // inline phones added
    await runAndWait(panel, "▶ Run all (2)");
    await sawInline;
    const pills = await panel.locator(".scen-rhead .pill").allTextContents();
    if (pills.join() !== "pass,pass") throw new Error(`results ${pills}`);
    await panel.locator(".scen-results .ok", { hasText: "2 passed" }).waitFor();
    if (!(await panel.getByRole("button", { name: "Export HTML" }).isEnabled())) throw new Error("export disabled");
    await page.waitForFunction(() => document.querySelectorAll("section.card").length === 2, null, { timeout: T });
  });

  await check("expand a passed result: steps and run log", async () => {
    await panel.locator(".scen-rhead", { hasText: "Asterisk DTMF" }).click();
    await panel.locator(".scen-step.pass code", { hasText: "b.expect_dtmf" }).first().waitFor();
    await panel.locator(".scen-steps details summary", { hasText: "Run log" }).click();
    await panel.locator(".scen-steps pre", { hasText: "phone a = A" }).waitFor();
    await shot("07-scenarios-results");
  });

  await check("run selected (Early media) and stop a run", async () => {
    await panel.locator(".log-tools select").selectOption("lab-features.yaml");
    await panel.locator(".scen-list label", { hasText: "Early media" }).locator("input").check();
    await runAndWait(panel, "Run selected (1)");
    if ((await panel.locator(".scen-rhead .pill").allTextContents()).join() !== "pass") throw new Error("early media scenario failed");
    await panel.getByRole("button", { name: /Run all/ }).click();
    await panel.locator(".scen-step.pass").first().waitFor({ timeout: T });
    await panel.getByRole("button", { name: "■ Stop" }).click();
    await panel.locator(".scen-results strong", { hasText: "Last run" }).waitFor({ timeout: 30_000 });
    const first = await panel.locator(".scen-rhead .pill").first().textContent();
    if (first !== "fail") throw new Error(`stopped scenario shows ${first}`);
    await page.waitForFunction(() => document.querySelectorAll("section.card").length === 2, null, { timeout: T });
  });

  await check("New file template runs on Phone 1 and Phone 2; save, run, delete", async () => {
    await panel.getByRole("button", { name: "New" }).click();
    await page.waitForTimeout(200);
    if (await page.locator(".modal form").count()) await modalOK(); // discard edits, if asked
    await panel.locator(".scen-help summary", { hasText: "✓ 1 scenario" }).waitFor();
    await panel.getByRole("button", { name: "Save as…" }).click();
    await modalOK("ui-test");
    await panel.locator(".log-tools select optgroup[label='My files'] option", { hasText: "ui-test.yaml" }).waitFor({ state: "attached" });
    await runAndWait(panel, /Run all/);
    const pill = await panel.locator(".scen-rhead .pill").first().textContent();
    if (pill !== "pass") {
      throw new Error(`template scenario: ${pill}: ${await panel.locator(".scen-steps .bad").first().textContent()}`);
    }
    // auto-answer on Phone 2 is back on after the run
    await page.getByRole("button", { name: "Close", exact: true }).first().click();
    if (!(await card("Phone 2").getByLabel("Auto-answer").isChecked())) throw new Error("Phone 2 auto-answer not restored");
    await page.getByRole("button", { name: "▶ Scenarios" }).click();
    await panel.getByRole("button", { name: "Delete" }).click();
    await modalOK();
    await page.waitForFunction(() => !document.querySelector("optgroup[label='My files']"), null, { timeout: T });
  });

  const pbx = page.locator("div.drawer.pbx");
  const pbxConn = (name: string) => pbx.locator(".pbx-conn", { hasText: new RegExp(`^${name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}`) });
  const pbxSend = async (cmd: string) => {
    await pbx.locator(".pbx-input textarea").fill(cmd);
    await pbx.locator(".pbx-input textarea").press("Enter");
  };

  await check("PBX console: AMI CLI command; read-only connections refuse changes", async () => {
    await page.getByTitle("Close").first().click(); // the scenario panel
    await page.getByRole("button", { name: "☎ PBX console" }).click();
    await pbxConn("Lab Asterisk · AMI").first().click();
    await pbx.getByRole("button", { name: "Connect", exact: true }).click();
    await pbx.getByRole("button", { name: "Disconnect" }).waitFor({ timeout: T });
    await pbxSend("core show version");
    await pbx.locator(".pbx-answer pre", { hasText: "Asterisk" }).waitFor({ timeout: T });
    await pbxSend("Originate Channel=Local/9196@lab Application=Wait Data=1");
    await pbx.locator(".pbx-answer .bad", { hasText: "read-only" }).waitFor({ timeout: T });
    await shot("10-pbx-console");
  });

  await check("PBX console: a call's AMI events link to the phone card", async () => {
    await page.getByTitle("Close").first().click();
    await card("Phone 1").getByRole("button", { name: "Phone 2" }).click();
    await card("Phone 1").locator(".lcd-audio.ok", { hasText: "Rx: hearing Phone 2" }).waitFor({ timeout: T });
    await page.getByRole("button", { name: "☎ PBX console" }).click();
    await pbx.getByRole("tab", { name: /^Events/ }).click();
    await pbx.getByPlaceholder("Filter (name or text)").fill("Newchannel");
    const chip = pbx.locator(".log-row .who", { hasText: "Phone 1" }).first();
    await chip.waitFor({ timeout: T });
    await shot("11-pbx-events");
    await chip.click();
    await pbx.waitFor({ state: "detached" });
    await page.locator("section.card.flash").waitFor({ timeout: T });
    await card("Phone 1").getByRole("button", { name: "Hang up" }).click();
    await card("Phone 1").locator(".lcd-text", { hasText: "Ready" }).waitFor({ timeout: T });
  });

  await check("PBX console: ARI endpoints and the FreeSWITCH event socket", async () => {
    await page.getByRole("button", { name: "☎ PBX console" }).click();
    await pbxConn("Lab Asterisk · ARI").click();
    await pbx.getByRole("button", { name: "Connect", exact: true }).click();
    await pbx.getByRole("button", { name: "Disconnect" }).waitFor({ timeout: T });
    await pbx.getByRole("tab", { name: "Channels & bridges" }).click();
    await pbx.locator(".pbx-views tr", { hasText: "PJSIP/1001" }).locator("td.ok", { hasText: "online" }).waitFor({ timeout: T });
    await shot("12-pbx-ari");
    await pbx.getByRole("button", { name: "Disconnect" }).click();
    await pbxConn("Lab FreeSWITCH · event socket").click();
    await pbx.getByRole("button", { name: "Connect", exact: true }).click();
    await pbx.getByRole("button", { name: "Disconnect" }).waitFor({ timeout: T });
    await pbx.getByRole("tab", { name: "Commands" }).click();
    await pbxSend("sofia status");
    await pbx.locator(".pbx-answer pre", { hasText: "trunks::ast-udp" }).waitFor({ timeout: T });
    await pbx.getByRole("button", { name: "Disconnect" }).click();
    await pbxConn("Lab Asterisk · AMI").first().click();
    await pbx.getByRole("button", { name: "Disconnect" }).click();
    await page.getByTitle("Close").first().click();
    await pbx.waitFor({ state: "detached" });
    await page.getByRole("button", { name: "▶ Scenarios" }).click(); // for the narrow layout below
  });

  await check("text size 200%: the main view reflows without scrolling sideways", async () => {
    await page.getByTitle("Close (Escape)").first().click(); // the scenario panel
    await page.evaluate(() => { document.documentElement.style.fontSize = "28px"; });
    await page.waitForTimeout(300);
    const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    await shot("16-main-200");
    await page.evaluate(() => { document.documentElement.style.fontSize = "14px"; });
    await page.getByRole("button", { name: "▶ Scenarios" }).click(); // for the narrow layout below
    if (over > 0) throw new Error(`the page scrolls sideways by ${over} px at 200%`);
  });

  await check("narrow window layout", async () => {
    await page.setViewportSize({ width: 760, height: 900 });
    await page.waitForTimeout(300);
    await shot("08-scenarios-narrow");
    await page.getByTitle("Close").first().click();
    await shot("09-main-narrow");
  });

  await check("no browser errors and no error toasts", async () => {
    const real = consoleErrors.filter((e) => !/favicon/.test(e));
    if (real.length) throw new Error(real.join(" | "));
    if (await toast.count()) throw new Error(`toast: ${await toast.first().textContent()}`);
  });
  const violated = await a11yReport();
  if (violated && process.env.A11Y_STRICT !== "0") throw new Error(`${violated} accessibility rules violated`);
  console.log(`\nUI test passed (${results.length} checks)`);
} catch {
  console.log(`\nUI test FAILED${consoleErrors.length ? `; browser errors: ${consoleErrors.join(" | ")}` : ""}`);
  process.exitCode = 1;
} finally {
  await browser.close();
}
