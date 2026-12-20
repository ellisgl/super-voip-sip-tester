import { expect, test } from "bun:test";
import { prettyRemote } from "./phone";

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
