// Thin wrapper over the generated Wails bindings.
import { Events } from "@wailsio/runtime";
import * as Svc from "../bindings/github.com/EllisGL/super-voip-sip-tester/cmd/svst/phoneservice";
import * as Ev from "../bindings/events";
import type * as phone from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/phone/models";
import type * as config from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/config/models";
import type * as app from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/app/models";
import type * as siplog from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/siplog/models";

export { Svc };
export type Line = phone.Line;
export type Audio = phone.Audio;
export type Quality = phone.Quality;
export type Timing = phone.Timing;
export type DTMF = phone.DTMF;
export type SessionTimer = phone.SessionTimer;
export type Route = phone.Route;
export type SIPMessage = siplog.Message;
export type LogSel = app.LogSel;

export const DTMF_MODES = [
  ["rfc4733", "RFC 4733 (RTP events)"],
  ["inband", "In-band (audio tones)"],
  ["info", "SIP INFO"],
] as const;
export type Account = config.Account;
export type PhoneSlot = config.PhoneSlot;

// Go slices can arrive as JSON null; these types and normalizers guarantee arrays.
export type Profile = Omit<config.Profile, "codecs" | "iceServers"> & { codecs: string[]; iceServers: string[] };
export type PhoneState = Omit<phone.State, "lines"> & { lines: Line[] };
export type ConfigView = Omit<app.ConfigView, "profiles" | "accounts" | "workspace" | "workspaces" | "codecs" | "hasPassword" | "pbx"> & {
  pbx: app.PBXConnView[];
  profiles: Profile[];
  accounts: Account[];
  workspace: Omit<config.Workspace, "phones"> & { phones: PhoneSlot[] };
  workspaces: string[];
  codecs: app.CodecInfo[];
  hasPassword: Record<string, boolean>;
};

export function normPhone(s: phone.State): PhoneState {
  return { ...s, lines: s.lines ?? [] };
}

export function normConfig(c: app.ConfigView): ConfigView {
  return {
    ...c,
    profiles: (c.profiles ?? []).map((p) => ({ ...p, codecs: p.codecs ?? [], iceServers: p.iceServers ?? [] })),
    accounts: c.accounts ?? [],
    workspace: { ...c.workspace, phones: c.workspace.phones ?? [] },
    workspaces: c.workspaces ?? [],
    codecs: c.codecs ?? [],
    hasPassword: (c.hasPassword ?? {}) as Record<string, boolean>,
    pbx: c.pbx ?? [],
  };
}

export async function loadConfig(): Promise<ConfigView> {
  return normConfig(await Svc.Config());
}

export async function loadPhones(): Promise<PhoneState[]> {
  return ((await Svc.Phones()) ?? []).map(normPhone);
}

export function onPhoneState(cb: (s: PhoneState) => void): () => void {
  return Events.On(Ev.PhoneState, (e) => cb(normPhone(e.data as phone.State)));
}

export function onConfig(cb: (c: ConfigView) => void): () => void {
  return Events.On(Ev.Config, (e) => cb(normConfig(e.data as app.ConfigView)));
}

// ---- scenarios ----
import type * as svst from "../bindings/github.com/EllisGL/super-voip-sip-tester/cmd/svst/models";
import type * as scen from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/scenario/models";
export type ScenarioFile = svst.ScenarioFile;
export type ScenarioCheck = { errors: string[]; scenarios: svst.ScenarioSummary[] };
export type StepResult = scen.StepResult;
export type ScenarioResult = Omit<scen.Result, "phones" | "steps" | "log"> & { phones: scen.PhoneInfo[]; steps: StepResult[]; log: string[] };
export type ScenarioRun = { running: boolean; total: number; results: ScenarioResult[] };

export function normRun(r: svst.ScenarioRun | null | undefined): ScenarioRun {
  return {
    running: !!r?.running,
    total: r?.total ?? 0,
    results: (r?.results ?? []).map((x) => ({ ...x, phones: x.phones ?? [], steps: x.steps ?? [], log: x.log ?? [] })),
  };
}

export function onScenarioRun(cb: (r: ScenarioRun) => void): () => void {
  return Events.On(Ev.ScenarioRun, (e) => cb(normRun(e.data as svst.ScenarioRun)));
}

export function errText(e: unknown): string {
  if (e && typeof e === "object" && "message" in e) return String((e as { message: unknown }).message);
  return String(e);
}

// ---- PBX console ----
import type * as svstModels from "../bindings/github.com/EllisGL/super-voip-sip-tester/cmd/svst/models";
import type * as pbxapi from "../bindings/github.com/EllisGL/super-voip-sip-tester/internal/pbxapi/models";
export type PBXConn = config.PBXConn;
export type PBXConnView = app.PBXConnView;
export type PBXEvent = Omit<app.PBXEvent, "fields" | "phones"> & { fields: Record<string, string>; phones: string[] };
export type PBXUpdate = Omit<app.PBXUpdate, "events"> & { events: PBXEvent[] };
export type PBXResponse = svstModels.PBXAnswer;
export type ARIViews = { channels: pbxapi.ARIChannel[]; bridges: pbxapi.ARIBridge[]; endpoints: pbxapi.ARIEndpoint[] };

export function normPBXEvent(e: app.PBXEvent): PBXEvent {
  return { ...e, fields: (e.fields ?? {}) as Record<string, string>, phones: e.phones ?? [] };
}

export function onPBX(cb: (u: PBXUpdate) => void): () => void {
  return Events.On(Ev.Pbx, (e) => {
    const u = e.data as app.PBXUpdate;
    cb({ ...u, events: (u.events ?? []).map(normPBXEvent) });
  });
}
