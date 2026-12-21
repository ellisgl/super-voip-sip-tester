// Real-audio settings for a phone (the gear panel's Audio section): what a line sends
// (beacon, silence, a WAV file, a microphone), playback and recording. Device lists come
// from the Go side (Svc.AudioDevices).
import { useEffect, useState } from "preact/hooks";
import { Svc, type PhoneSlot } from "./api";
import { useAction } from "./ui";

export type AudioSettings = PhoneSlot["audio"];
type Info = { available: boolean; devices: { name: string; input: boolean; default: boolean }[]; error?: string; recordDir: string };

export const SOURCES = [
  ["", "Test tone (ID beacon, checked automatically)"],
  ["silence", "Silence"],
  ["wav", "WAV file (loops)"],
  ["mic", "Microphone"],
] as const;

/** sourceLabel is the short name shown on a line ("" for the beacon). */
export function sourceLabel(src: string | undefined): string {
  switch (src) {
    case "silence": return "silence";
    case "wav": return "WAV";
    case "mic": return "mic";
  }
  return "";
}

// Default audio settings: send the beacon, no devices, no recording.
export function blankAudio(): AudioSettings {
  return { source: "", wavFile: "", input: "", speaker: false, output: "", record: false, recordDir: "" } as AudioSettings;
}

/** The gear panel's Audio section. */
export function AudioFields(props: { value: AudioSettings | undefined; onChange: (a: AudioSettings) => void }) {
  const a = { ...blankAudio(), ...(props.value ?? {}) } as AudioSettings;
  const set = <K extends keyof AudioSettings>(k: K, v: AudioSettings[K]) => props.onChange({ ...a, [k]: v });
  const run = useAction();
  const [info, setInfo] = useState<Info | null>(null);
  useEffect(() => {
    Svc.AudioDevices().then((i) => setInfo({ ...i, devices: i.devices ?? [] } as Info)).catch(() => setInfo(null));
  }, []);
  const inputs = info?.devices.filter((d) => d.input) ?? [];
  const outputs = info?.devices.filter((d) => !d.input) ?? [];
  const noDevices = info && !info.available ? "This build has no audio device support." : info?.error;
  const val = (e: Event) => (e.target as HTMLInputElement).value;
  const checked = (e: Event) => (e.target as HTMLInputElement).checked;

  const deviceSelect = (list: Info["devices"], v: string, on: (v: string) => void) => (
    <select value={v} onChange={(e) => on(val(e))} disabled={!info?.available}>
      <option value="">System default</option>
      {list.map((d) => <option key={d.name} value={d.name}>{d.name}{d.default ? " (default)" : ""}</option>)}
      {v && !list.some((d) => d.name === v) && <option value={v}>{v} (not found)</option>}
    </select>
  );

  return (
    <fieldset class="audio-fields">
      <legend>Audio</legend>
      <label>Send
        <select value={a.source === "tone" ? "" : a.source} onChange={(e) => set("source", val(e))}>
          {SOURCES.map(([v, l]) => <option key={v} value={v} disabled={v === "mic" && info !== null && !info.available}>{l}</option>)}
        </select>
      </label>
      {a.source === "wav" && (
        <div class="row">
          <label class="grow">WAV file<input value={a.wavFile} placeholder="/path/to/audio.wav" onInput={(e) => set("wavFile", val(e))} /></label>
          <button class="pick" onClick={() => run(async () => { const p = await Svc.PickWAV(); if (p) set("wavFile", p); })}>Browse…</button>
        </div>
      )}
      {a.source === "mic" && <label>Microphone{deviceSelect(inputs, a.input, (v) => set("input", v))}</label>}
      {a.source && a.source !== "tone" && (
        <p class="hint">With anything but the test tone, the far end can't confirm it hears this phone: Tx shows "off".</p>
      )}
      <div class="row">
        <label class="check"><input type="checkbox" checked={a.speaker} disabled={info !== null && !info.available} onChange={(e) => set("speaker", checked(e))} />Play to speaker</label>
        {a.speaker && <label class="grow">Output{deviceSelect(outputs, a.output, (v) => set("output", v))}</label>}
      </div>
      <div class="row">
        <label class="check" title="Stereo WAV per call: left = sent, right = received (16 kHz)">
          <input type="checkbox" checked={a.record} onChange={(e) => set("record", checked(e))} />Record calls
        </label>
      </div>
      {a.record && (
        <div class="row">
          <label class="grow">Recordings folder<input value={a.recordDir} placeholder={info?.recordDir ?? "recordings"} onInput={(e) => set("recordDir", val(e))} /></label>
          <button class="pick" onClick={() => run(async () => { const p = await Svc.PickFolder(); if (p) set("recordDir", p); })}>Browse…</button>
        </div>
      )}
      {noDevices && <p class="hint">Devices: {noDevices} The tone, silence and WAV sources and recording still work.</p>}
      <p class="hint">Audio changes apply from the next call; they don't re-register the phone.</p>
    </fieldset>
  );
}
