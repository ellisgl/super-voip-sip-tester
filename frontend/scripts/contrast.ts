// Contrast check for the theme colours in src/style.css (PLAN.md 9.1), WCAG 2.2:
// text 4.5:1 (1.4.3), borders, lamps and focus rings 3:1 against what they sit on
// (1.4.11). axe checks rendered text; this covers the non-text colours, and every
// combination rather than the ones a test run happens to show.
//
//   bun scripts/contrast.ts            report
//   bun scripts/contrast.ts --strict   exit 1 on a failing pair (from step 9d)
const css = await Bun.file(new URL("../src/style.css", import.meta.url)).text();

// Each theme is a block of --name: #hex; variables: :root (dark) and :root[data-theme="light"].
const themes = new Map<string, Record<string, string>>();
for (const m of css.matchAll(/([^{}]*?)\{([^{}]*--[a-z0-9-]+\s*:\s*#[0-9a-fA-F]{3,6}[^{}]*)\}/g)) {
  const vars: Record<string, string> = {};
  for (const v of m[2].matchAll(/--([a-z0-9-]+)\s*:\s*(#[0-9a-fA-F]{3,6})/g)) vars[v[1]] = v[2];
  themes.set(m[1].trim(), vars);
}

function lum(hex: string): number {
  let h = hex.slice(1);
  if (h.length === 3) h = [...h].map((c) => c + c).join("");
  const [r, g, b] = [0, 2, 4].map((i) => {
    const c = parseInt(h.slice(i, i + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
export function ratio(a: string, b: string): number {
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p);
  return (x + 0.05) / (y + 0.05);
}

// What sits on what, and the ratio it needs. --line is for separators only (decorative,
// no ratio); a border that shows where a control is uses --control-line.
const backgrounds = ["bg", "panel", "panel2"];
const checks: [string[], string[], number, string][] = [
  [["text", "muted", "ok", "warn", "bad", "accent"], backgrounds, 4.5, "text"],
  [["text"], ["sel-bg"], 4.5, "text"],
  [["ok"], ["ok-bg"], 4.5, "text"],
  [["bad"], ["bad-bg"], 4.5, "text"],
  [["warn"], ["warn-bg"], 4.5, "text"],
  [["toast-bad"], ["panel2"], 4.5, "text"],
  [["on-accent"], ["accent"], 4.5, "text"],
  [["lcd-text", "ok", "warn", "bad", "busy", "muted"], ["lcd"], 4.5, "text"],
  [["control-line", "focus"], [...backgrounds, "lcd"], 3, "border"],
  [["ok", "warn", "bad", "busy", "accent", "led-off"], backgrounds, 3, "lamp/ring"],
];

let failed = 0;
for (const [name, vars] of themes) {
  console.log(`theme ${name}`);
  for (const [fgs, bgs, need, kind] of checks) {
    for (const fg of fgs) {
      for (const bg of bgs) {
        if (!vars[fg] || !vars[bg]) continue;
        const r = ratio(vars[fg], vars[bg]);
        if (r < need) {
          failed++;
          console.log(`  FAIL ${kind.padEnd(9)} --${fg} on --${bg}: ${r.toFixed(2)}:1 (needs ${need}:1)`);
        }
      }
    }
  }
}
const loose = [...css.replace(/:root[^{]*\{[^}]*\}/g, "").matchAll(/#[0-9a-fA-F]{3,6}\b|rgba?\(/g)].length;
console.log(`${failed} failing pairs; ${loose} colours written outside the theme variables`);
if ((failed || loose) && process.argv.includes("--strict")) process.exit(1);
