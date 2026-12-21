// What a screen reader hears when a phone changes (Phase 9): registration, call
// progress, audio-check results. main.tsx compares each new phone state with the last
// one and passes these to ui.announce (rate-limited there).
import type { PhoneState } from "./api";
import { lineName, prettyRemote } from "./phone";

export type News = { text: string; urgent: boolean };

// phoneNews lists what changed between a phone's last state (prev, if any) and now.
// The first state of a phone says nothing: the page was just opened.
export function phoneNews(prev: PhoneState | undefined, next: PhoneState, phones: PhoneState[]): News[] {
  if (!prev) return [];
  const out: News[] = [];
  const say = (text: string, urgent = false) => out.push({ text, urgent });
  const name = next.name;

  if (prev.reg !== next.reg) {
    if (next.reg === "registered") say(`${name} registered`);
    else if (next.reg === "failed") say(`${name} registration failed${next.regReason ? `: ${next.regReason}` : ""}`);
    else if (next.reg === "offline") say(`${name} offline`);
  }

  next.lines.forEach((l, i) => {
    const was = prev.lines[i];
    const line = next.lines.length > 1 ? ` line ${i + 1}` : "";
    const remote = prettyRemote(l.remote);
    if (was && was.status !== l.status) {
      switch (l.status) {
        case "ringing":
          say(`${name}${line}: incoming call from ${remote || "unknown"}`, true);
          break;
        case "connected":
          say(was.status === "held" ? `${name}${line}: resumed` : `${name}${line}: connected to ${remote}`);
          break;
        case "held":
          say(`${name}${line}: on hold`);
          break;
        case "idle":
          if (was.status !== "ending") say(`${name}${line}: call ended`);
          break;
        case "ending":
          say(`${name}${line}: call ended`);
          break;
      }
    }
    // Audio check: say when it settles, not on every packet count.
    const a = l.audio, b = was?.audio;
    if (a && (l.status === "connected" || l.early)) {
      const rxNow = a.status === "tone" ? `hears ${a.hearOwn ? "its own echo" : `tone ${a.hearIndex + 1}`}` : a.status;
      const rxWas = b ? (b.status === "tone" ? `hears ${b.hearOwn ? "its own echo" : `tone ${b.hearIndex + 1}`}` : b.status) : "";
      if (rxNow !== rxWas) {
        if (a.status === "tone" && !a.hearOwn) say(`${name}${line}: hears ${lineName(phones, a.hearIndex, a.hearLine)}`);
        else if (a.status === "tone") say(`${name}${line}: audio check, hearing its own echo`);
        else if (a.status === "silent") say(`${name}${line}: audio check, no audio`);
        else if (a.status === "noise") say(`${name}${line}: audio check, audio but no test beacon`);
      }
      if (a.tx !== b?.tx) {
        if (a.tx === "ok") say(`${name}${line}: heard by ${a.txBy}`);
        else if (a.tx === "fail") say(`${name}${line}: ${a.txBy} does not hear us`);
      }
    }
  });
  return out;
}
