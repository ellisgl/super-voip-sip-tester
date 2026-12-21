# Developer guide

This guide explains how the code works and how to change it. For setting up a build
machine, the list of `make` targets and the rules for pull requests, read
[CONTRIBUTING.md](../CONTRIBUTING.md) first. [Using the test lab](lab.md) covers the Docker
PBXs that the integration tests run against, and [PLAN.md](../PLAN.md) records the design
and what each phase found about the SIP stacks.

## Quick tour

```bash
make            # bindings → frontend → bin/svst and bin/svst-cli
make run ARGS=-debug               # the app, with SIP and media logs on stderr
make test       # everything that needs no lab (run before each commit)
make -C lab up && make lab-test    # integration tests against Asterisk and FreeSWITCH
```

The one-paragraph version: the desktop app (`cmd/svst`) and the CLI (`cmd/svst-cli`) are
two front ends on the same core. That core is `internal/app.Manager`, which owns the
config store and one `internal/phone.Phone` per phone card. A phone is a sipgo user agent
plus diago for dialogs and media. Each connected line sends an audio **ID beacon** and
listens for one, and the Manager compares what all phones hear to decide whether audio
works in both directions.

## Reading this code

If Go or TypeScript is new to you, these are the idioms the code leans on, with a place
in the code where each one shows up. Comments in the code explain *why* something is
done; they don't explain the language.

### Go

- **Goroutines and their lifetimes.** `go f()` runs `f` concurrently. Every long-lived
  goroutine here has an owner that stops it and usually waits for it:
  `Phone.ticker` (`internal/phone/phone.go`) runs until the phone's context is
  cancelled, and closes `done` so `Stop` can wait (`<-done`).
- **Channels and `select`.** `select` waits on several channels at once. `Phone.ticker`
  waits for either the context to end or the next tick. `base.emit`
  (`internal/pbxapi/pbxapi.go`) uses `select` with `default` to send without blocking:
  when the UI can't keep up, the event is counted as dropped instead.
- **Closing a channel as a signal.** A closed channel never blocks a receiver, so
  `close(done)` tells every waiter at once. The audio check's `done`, `txDone` and
  `closed` channels (`internal/phone/media.go`) mark the receive loop, the transmit loop
  and the recording ending.
- **`context.Context` cancellation.** Contexts carry deadlines and cancellation down
  call chains. Each phone has one (`p.ctx`), each registration loop and call has its own
  child, and sipgo calls always get a deadline (sipgo has none of its own).
- **`defer`.** It runs when the function returns, whichever way: unlocking
  (`p.mu.Lock(); defer p.mu.Unlock()` in `Phone.State`), closing, stopping tickers.
- **Mutexes.** Each `sync.Mutex` field says what it guards. Callbacks (a phone's
  `notify`) run without the lock, so they can call back into the phone.
- **Interfaces and embedding.** `pbxapi.Client` is an interface with three
  implementations (AMI, ESL, ARI). Each embeds `base`, whose methods (`Events`, `Done`,
  `Err`) then become the client's own.
- **Errors.** Errors are returned, not thrown. `fmt.Errorf("…: %w", err)` wraps one with
  context; `errors.Is(err, ErrNotFound)` (`internal/provision/fetch.go`) checks for a
  known error through the wrapping.
- **Build tags.** Files with `//go:build …` lines are left out of some builds: Opus
  without cgo (`internal/codec/opus_nocgo.go`), audio devices with `noaudio`.

### TypeScript and Preact

- **Components** are functions that return JSX (`PhoneCard` in `frontend/src/phone.tsx`).
  They re-render when their props or state change.
- **`useState`** keeps a component's state between renders. The setter replaces it, or
  takes a function of the old value (`setStates((m) => ({ ...m, [s.id]: s }))` in
  `main.tsx`, which keeps updates in order).
- **`useEffect`** runs after a render, for subscriptions, timers and fetches. The
  function it returns is the cleanup: `PBXPanel` (`pbx.tsx`) unsubscribes from the
  "pbx" event there, and the scenario editor cancels its pending check timer
  (`scenarios.tsx`).
- **`useRef`** holds a value that survives renders without causing one: the last SIP log
  sequence number fetched (`siplog.tsx`), a scroll position, a DOM element.
- **Talking to Go.** `frontend/bindings/` is generated from the Go service (`make
  bindings`); `src/api.ts` wraps it as `Svc`. Go pushes changes as Wails events
  (`onPhoneState`, `onConfig`, `onPBX`, `onScenarioRun`); the components subscribe in a
  `useEffect`.

## Directory structure

```
super-voip-sip-tester/
├─ cmd/                    programs (package main); keep them thin
│  ├─ svst/                the desktop app: Wails setup (main.go) and the UI API
│  │                       (service.go, scenarios.go, audio.go)
│  ├─ svst-cli/            headless scenario runner: run, check, actions, provision; JUnit/HTML reports
│  └─ svst-probe/          register + call matrix against the lab, without the app (exploratory)
├─ internal/               the core, shared by all three programs
│  ├─ app/                 Manager: config + phones, events, who-hears-whom verdicts, scenario host
│  ├─ phone/               one softphone: registration, routing, lines, calls, media, audio check,
│  │                       emulated desk phones (emulation.go, subs.go, events.go)
│  ├─ models/              catalog of emulated desk phone models (keys, modules, files, behaviour)
│  ├─ provision/           fetch (TFTP/HTTP(S)/FTP/file), parse and interpret provisioning files;
│  │                       DHCP discovery (simulated, host lease, INFORM, lab); testdata/ golden files
│  ├─ config/              data model, TOML store, keychain passwords, lab presets
│  ├─ codec/               G.711, G.722, G.729A, Opus behind one interface
│  ├─ tone/                ID beacon, tone and DTMF generators and detectors (Goertzel)
│  ├─ audio/               real audio: WAV, resampler, sources, recorder, sound devices (cgo)
│  ├─ scenario/            YAML parser, step engine, JUnit/HTML reports
│  ├─ sipdns/              RFC 3263 NAPTR/SRV/A lookups; dnstest/ is a DNS server for tests
│  ├─ siplog/              per-phone SIP message log, text and pcap export
│  ├─ pbxapi/              PBX control clients: Asterisk AMI and ARI, FreeSWITCH event socket;
│  │                       read-only rules (CheckReadOnly)
│  ├─ quality/             E-model MOS from RTCP numbers
│  ├─ profiling/           SVST_PPROF: pprof on a loopback address
│  └─ doccheck/            test that every exported identifier in internal/ has a doc comment
├─ frontend/               the UI
│  ├─ src/                 Preact + TypeScript sources and *.test.ts (bun test)
│  ├─ bindings/            GENERATED by `make bindings` from cmd/svst: don't edit
│  ├─ e2e/ui-test.ts       Playwright UI test (make ui-test)
│  ├─ scripts/contrast.ts  theme colour contrast check (part of make test)
│  ├─ dist/                build output, embedded by embed.go (git-ignored)
│  └─ index.html, package.json, bun.lock, tsconfig.json
├─ scenarios/              example scenarios for the lab; embed.go puts them in the app;
│                          README.md is the scenario file format reference
├─ lab/                    Docker test lab (development only, not shipped); see docs/lab.md
│  ├─ compose.yaml, Makefile, README.md
│  ├─ asterisk/            image build + etc/ config (pjsip.conf, extensions.conf, …)
│  ├─ freeswitch/          image build + conf/ (sip_profiles, directory, dialplan) + resolv.conf
│  ├─ baresip/             reference SIP client for `make -C lab calltest`
│  ├─ webrtc/              reference WebRTC client (Chromium + JsSIP via Playwright);
│  │                       its image also runs our UI test
│  ├─ provd/               provisioning server for emulated phones (TFTP, HTTP(S), FTP, lab DHCP);
│  │                       its own Go module; templates/ per file format, devices.yaml
│  ├─ asterisk/phoneprov/  static files for Asterisk's res_phoneprov (Polycom)
│  ├─ scripts/             gen-certs.sh (test CA and certs), smoke.py, dhcptest.sh
│  └─ certs/               generated by `make -C lab certs` (git-ignored)
├─ build/                  packaging sources
│  ├─ appicon.svg          the icon; `make icons` renders appicon.png and every OS format
│  ├─ social-preview.svg   GitHub / og:image card; `make social-preview`
│  ├─ linux/               nfpm config, .desktop file, icon
│  ├─ darwin/              Info.plist, entitlements, icons.icns
│  └─ windows/             NSIS installer script, manifest, icon.ico, version info
├─ scripts/                package-{linux,macos,windows}.sh, gen-notices.sh, gen-icons.sh,
│                          ui-test.sh, junit-summary.py (CI summaries)
├─ docs/                   user guide, developer guide, lab guide, screenshots/ (make docs-shots)
├─ site/                   project page on GitHub Pages (index.html, social-preview.png)
├─ third_party/            license texts that `make notices` can't get from Go modules
├─ .github/workflows/      ci.yml (3-OS build + lab job), release.yml (tags v*), pages.yml
├─ bin/                    build output (git-ignored): svst, svst-cli, svst-server,
│                          dist/ packages, reports/, ui-shots/
├─ Makefile                every build, test and packaging target
├─ go.mod, go.sum
├─ THIRD_PARTY_NOTICES     GENERATED by `make notices`
├─ PLAN.md                 design, roadmap, findings
├─ CLAUDE.md               short project notes and gotchas (also read by Claude Code)
└─ README.md, CONTRIBUTING.md, LICENSE
```

The dependencies run one way: `cmd/` imports `internal/`, and `internal/app` imports the
other packages. `internal/phone` doesn't know about the Manager, the UI or scenarios, and
`codec`, `tone`, `audio`, `quality`, `siplog` and `sipdns` know nothing about calls
(only `sipdns` imports `config`, for its transport, lookup and IP family types). Keep it that
way: if a lower package needs something from a higher one, pass in a callback or an
interface (as `phone.New` takes `notify`, and the scenario engine takes a `Host`).

A few files are generated or ignored. Don't edit them by hand:

| Path | Made by | In git |
|---|---|---|
| `frontend/bindings/` | `make bindings` (part of `make`) | yes |
| `frontend/dist/`, `frontend/node_modules/` | `bun run build`, `bun install` | no |
| `THIRD_PARTY_NOTICES` | `make notices` | yes |
| `build/appicon.png`, `build/linux/svst.png`, `build/windows/icon.ico`, `build/darwin/icons.icns`, `cmd/svst/icon.png` | `make icons` (from `build/appicon.svg`) | yes |
| `site/social-preview.png` | `make social-preview` | yes |
| `docs/screenshots/` | `make docs-shots` | yes |
| `lab/certs/` | `make -C lab certs` (and `up`) | no |
| `internal/provision/testdata/{ast,fs}/` | `make -C lab provd-golden` (from `lab/provd/templates`) | yes |
| `bin/` | every build | no |

## Architecture

```
 frontend/src (Preact)          cmd/svst-cli
   │ bound methods ▲ events         │
   ▼               │                ▼
 cmd/svst PhoneService ─────► internal/app.Manager ◄──── internal/scenario (engine, via Host)
                                │        │
                 internal/config.Store   │  one per phone card
                 (TOML + keychain)       ▼
                              internal/phone.Phone ── sipgo UA + diago
                                │ lines[n]: dialog, callMedia, audioCheck
                                ▼
                internal/codec · internal/tone · internal/audio · internal/siplog
```

### The phone (`internal/phone`)

A `Phone` holds its state behind one mutex (`p.mu`). Every change ends in `p.changed()`,
which takes a `State` snapshot and passes it to the `notify` callback given to
`phone.New`. Nothing outside the package reads a phone's fields; callers get snapshots
(`State()`) or the callback.

| File | What it does |
|---|---|
| `phone.go` | `Start`/`Stop`: builds the sipgo UA and diago for the profile, the registration loop, a 500 ms ticker for live stats |
| `route.go` | Direct, DNS (RFC 3263 through `internal/sipdns`) or outbound-proxy routing; picks the local address; fails over to the next target |
| `line.go` | Lines: `Dial`, incoming calls, `Answer`, `Hangup`, `Hold`, `SendDTMF`; `inCall` runs a call until it ends |
| `calls.go` | REFER transfers, re-INVITE, RFC 4028 session timers, and `requestMiddleware` (INFO DTMF and UPDATE, which diago can't handle) |
| `media.go` | `callMedia` wraps diago's RTP/SRTP or WebRTC session; `startAudio` runs the transmit and receive loops of the audio check; RTCP |
| `lineaudio.go` | Real audio for a call: WAV or microphone source, speaker, recording |
| `sip.go` | TLS and WebRTC config, plus fix-ups for things PBXs send that diago rejects |
| `state.go` | The `State` types the UI and scenarios see (JSON tags are the TypeScript field names) |
| `emulation.go` | Emulated desk phones: User-Agent, keys and lamps, key presses, DND, check-sync, intercom auto-answer |
| `subs.go`, `events.go` | SUBSCRIBE dialogs (dialog, presence, message-summary, RFC 4662 lists) and their NOTIFY bodies |

Each call runs in its own goroutines with its own context. A line's context is cancelled
when the call ends, and the phone's context when the phone stops. sipgo has no dial
timeout, so every network wait needs its own deadline (`registerTimeout`,
`hangupTimeout`, `boundedHangup`).

### The Manager (`internal/app`)

`Manager` keeps the workspace's phones in step with the config. `sync` creates phones for
new slots and stops removed ones. `ConfigurePhone` rebuilds a phone with `Phone.Apply`, or
only swaps its audio settings when nothing else changed. A profile or account edit
returns the IDs of the phones that use it, and the UI offers to `Reapply` them. The
Manager's methods (`Dial`, `Answer`, `SaveProfile`, …) are the whole API; `cmd/svst/service.go` only forwards them to the UI, and the
scenario engine reaches them through `ScenarioHost`.

`onState` is every phone's `notify`. It stores the latest snapshot of each phone and
then emits `decorate(st, all)`, from `verdict.go`. One phone only knows what it hears.
`decorate` looks at every phone to fill in `Audio.Tx` ("heard by Phone 2 L1", echo,
fail, unknown) and `Line.Peer`.

### PBX console (`internal/pbxapi`, `internal/app/pbx.go`)

`pbxapi.Dial` returns one `Client` for AMI, ARI or the event socket: `Command` sends one
command and waits for its answer, `Events` is the stream of everything else (a buffered
channel; when it's full, events are counted in `Dropped`, not blocked on). AMI matches
answers by `ActionID` and collects list actions until their `…Complete` event; the event
socket sends `api` commands and reads `event plain ALL`; ARI is REST plus the events
WebSocket (flattened to dotted fields such as `channel.id`). `CheckReadOnly` is the
allowlist a read-only connection must pass: read AMI actions and `show`/`list` CLI
commands, read-only event-socket APIs, and only `GET` for ARI. Add to it with care: a
new entry lets a read-only connection send that command.

The Manager keeps one session per connected `[[pbx]]` connection or lab preset
(`config.LabPBXConns`). It keeps the last 3000 events, links each to our phones
(`eventPhones`: SIP Call-ID first, then `PJSIP/<user>-` or `sofia/…/<user>@` channel
names), and emits the new ones as one `pbx` event every 200 ms. Scenarios reach it
through `ScenarioHost`'s `scenario.PBXHost` methods. Unit tests use in-process fake
servers; `TestLabAPIs` and `TestLabPBXConsole` run against the lab.

### UI (`cmd/svst`, `frontend/`)

- `PhoneService` is a Wails service. Wails generates TypeScript for each exported method
  and each type they use, in `frontend/bindings/` (`make bindings`; don't edit them).
- Events are registered in `cmd/svst/main.go` with `application.RegisterEvent`:
  `phone:state` (`phone.State`), `config` (`app.ConfigView`), `pbx` (`app.PBXUpdate`) and
  `scenario:run`.
- `frontend/src/api.ts` wraps the bindings. Go nil slices arrive as `null`, so the
  `norm…` functions turn them into arrays.
- The frontend has no router or store library: `main.tsx` keeps the state and passes it
  down to `phone.tsx` (phone cards), `gear.tsx` (settings), `audio.tsx` (its Audio
  section), `emu.tsx` (emulated phones), `scenarios.tsx`, `siplog.tsx`, `pbx.tsx` and
  `display.tsx` (display options and shortcuts). `ui.tsx` has the shared pieces (toasts,
  the screen-reader announcer, `Drawer`, `Modal`, `Tabs`), and `announce.ts` decides what
  a phone change says to a screen reader.
- `bun build` bundles `frontend/index.html` into `frontend/dist/`, which
  `frontend/embed.go` embeds in the binary.

### Config (`internal/config`)

- The config folder is `os.UserConfigDir()/super-voip-sip-tester` (`-config DIR` changes
  it). It holds `config.toml` (profiles, accounts and the active workspace) and
  `workspaces/<name>.toml` (phone slots).
- **Passwords go in the OS keychain** (`secrets.go`, go-keyring), keyed by account ID. They
  never go in TOML. Tests use an in-memory `Secrets`.
- `presets.go` seeds a new config with the lab profiles and accounts. A config that
  already exists doesn't get new presets.

### SIP log (`internal/siplog`)

sipgo's tracer is process-global. `siplog.Install()` sets it once, and returns a `Router`
that attributes each message to a phone by its local address, so each phone registers
with the Router when it starts. The same messages feed the UI's log and ladder, the
`.txt`/`.pcap` exports and the scenario reports.

## How the audio check works

1. **Transmit.** `startAudio` encodes 20 ms frames from a `tone.Beacon` for this phone's
   index and line. The beacon is three 200 ms symbols, repeated: the phone tone twice,
   then the line tone. The tones are 500–3100 Hz, 200 Hz apart (`tone.IDFreqs`), so
   they survive narrowband codecs.
2. **Receive.** Decoded frames go to a `tone.BeaconDetector` (Goertzel filters on 100 ms
   blocks). It reports which phone and line it hears, the level, and a status:
   `waiting`, `silent`, `noise` or `tone`.
3. **Verdict.** `app.decorate` finds which of our phones hears this line's beacon and sets
   `Audio.Tx`. Until a call is `verdictGrace` old, "not heard" isn't counted as a
   failure.

When you change any of this, remember:

- `HearIndex` keeps the last beacon decoded. An audio check must also require
  `Audio.Status == "tone"`.
- A WAV file, the microphone or silence as the source means there is no beacon, so `Tx`
  is "off".
- DTMF uses its own reader and writer (`media.go`, `tone/dtmf.go`) because diago's
  WebRTC DTMF ignores the negotiated payload type.

## Common changes

### Add a UI action

1. Add the behaviour to `internal/phone` (or `internal/config`), with a unit test.
2. Add a `Manager` method in `internal/app/manager.go` that finds the phone and calls it.
3. Add a one-line `PhoneService` method in `cmd/svst/service.go`.
4. `make bindings`, then call `Svc.YourMethod` from the frontend.
5. If the action shows up in the UI, add a check to `frontend/e2e/ui-test.ts`.

### Add a scenario step

1. Add the action and its arguments to the spec table in `internal/scenario/scenario.go`.
   The parser checks argument names and types against it, and `svst-cli actions` lists
   it.
2. Handle it in `internal/scenario/run.go`. An `expect_*` step polls `Host.Phones()` until
   its condition holds or `within` runs out. If it needs a new phone operation, add that
   to the `Host` interface, `app.ScenarioHost` and the `fake` host in `scenario_test.go`.
3. Document it in `scenarios/README.md`, and add an example under `scenarios/` if it
   needs the lab. `make test` validates every example (`svst-cli check scenarios`).

### Add a codec

1. Add a file in `internal/codec` that calls `register(Codec{…})` from `init`, with the
   SDP name, payload type, RTP clock rate, PCM rate and encoder/decoder constructors.
2. If it needs cgo, add a no-cgo build that leaves the constructors nil (see
   `opus_cgo.go` / `opus_nocgo.go`). `Available()` then reports false, and the UI greys it
   out.
3. Check the license (no GPL or LGPL), then run `make notices`.
4. Extend `codec_test.go`, and add the codec to a lab scenario (`expect_codec`).

### Add a config field

Add it to the struct in `internal/config/model.go` with a `toml` and a `json` tag. Make
sure a zero value means "the old behaviour", because existing config files won't have the
field. Then run `make bindings` and add the control to `gear.tsx`. A field that changes how
a phone connects takes effect through `Phone.Apply` (see `Manager.ConfigurePhone`);
audio-only fields skip the re-register.

### Emulated phones and provisioning

A model is data in `internal/models/catalog.go`: identity (User-Agent, MAC prefix), key
and module counts, provisioning (file names with `{mac}`, `{MAC}`, `{MODEL}` macros, `?`
for optional files and `|` for alternatives, protocols, DHCP options, vendor class), and
how it reacts to check-sync and intercom. None of these phones were available: every
value comes from vendor documentation or is an assumption, and `Verified` lists the
fields taken from documentation (PLAN.md §6.1).

At run time:

- `internal/phone` acts on `phone.Emulation` (keys, BLF list, DND). It doesn't know where
  they came from.
- `internal/provision.Run` turns a model, a MAC and `config.Provisioning` into a `Result`:
  discovery (`discover.go`, `lease.go`, `dhcp*.go`), fetching (`fetch.go`), parsing per
  file format (`parse.go`: key/value, flat XML, attribute XML) and interpreting per
  vendor (`interpret.go`) into accounts, keys and notes. Settings nobody reads become
  *info* notes, so the result also lists what the emulation ignores.
- `internal/app/provision.go` runs it for provisioned slots, turns the result into the
  phone's profile, account and keys (`Result.Profile`), and refetches on check-sync.

**Add a model** of an existing file format:

1. Add it to `catalog.go`, with `Verified` for what you checked in the vendor's guide.
   `models_test.go` checks the catalog's consistency.
2. Add a device to `lab/provd/devices.yaml`, then `make -C lab provd-golden` and commit
   the new golden files. `TestGolden` (`internal/provision`) checks that each one parses
   to the device's accounts and keys, and `TestLabProvisioning` (`internal/app`) that it
   registers from provd over TFTP, HTTP, HTTPS and FTP.
3. Add a row to the model table in [user-guide.md](user-guide.md#emulated-desk-phones).

**Add a file format:** a `models.Format`, a `lab/provd/templates/<format>/` folder
(hand-written templates, data from `devices.yaml`, helpers in `render.go`), a case in
`parseFile` and an interpreter in `interpret.go` (use `Settings.Use`, so unused
settings are reported, and `addKey` for range checks).

**DHCP rules:** no unit test may send a DHCP packet. The app sends no DHCP unless the user
picks DHCPINFORM (one packet, rate-limited) or lab DHCP, which refuses any interface not
on `LabDHCPSubnet` or with a default route. Test DHCP changes with
`make -C lab dhcptest`, which runs `svst-cli` in a container on the isolated network.

### Add a lab preset

Add the profile to `internal/config/presets.go`, then update the count in
`TestSeedAndReload` and the presets table in [docs/lab.md](lab.md).

## Testing

| Level | Where | Runs |
|---|---|---|
| Unit | `*_test.go` next to the code | `make test`, no network and no sound card |
| Integration | `TestLab…` in `internal/phone`, `internal/app` | `make lab-test` (`SVST_LAB=1`, `-race`, `-p 1`) |
| Scenarios | `scenarios/*.yaml` | `make scenarios` → `bin/reports/` |
| UI | `frontend/e2e/ui-test.ts` | `make ui-test`: the app in Wails server mode, headless Chromium in the lab's Playwright image; axe-core (WCAG 2.2 AA) and keyboard checks on every screenshot |
| Frontend logic | `frontend/src/*.test.ts` | `bun test` (part of `make test`) |
| Fuzz | `fuzz_test.go` in pbxapi, provision, phone, siplog, codec, scenario | seeds in `make test`; `make fuzz` explores (`FUZZTIME`, default 30s per target) |
| Static analysis | govulncheck, staticcheck (pinned in the Makefile), `go vet`, `tsc` (strict, no unused locals/parameters) | `make lint` (CI, Linux), `make test` |
| Provisioning | `internal/provision` golden files; `TestLabProvisioning`; `make -C lab dhcptest` | `make test`, `make lab-test`, the lab |

Some practical points:

- Run one integration test with
  `SVST_LAB=1 go test -race ./internal/phone -run 'TestLabRouting/fs_ipv6' -v -count=1`.
- Lab tests share the lab's extensions (1001–1008), so they can't run in parallel with
  each other or with the app connected to the lab.
- Audio device tests use miniaudio's null backend (`SVST_AUDIO_BACKEND=null`).
- `make PUREGO=1 test` checks the build without cgo, which is also what compiles the stub
  files such as `internal/audio/device_stub.go`. Your editor's language server builds
  with cgo, so it reports those files as excluded; that is expected.

## Accessibility rules for new UI

The UI test fails on any axe-core violation of the WCAG 2.2 A/AA rules, in both themes,
and on clickable elements a keyboard can't reach (`keyboardScan`). `make test` fails when
a theme colour pair is below its contrast ratio (`frontend/scripts/contrast.ts`). For new
UI:

- **Real controls.** Something you click is a `<button>` (a `button.plain` looks like
  text) or a link to a real place. No `onClick` on a `div` or `span`.
- **A name for every control.** A `<label>` around the field, or `aria-label` when there
  is no visible label; icon buttons get `aria-label` as well as `title`. The visible text
  must be part of the name (2.5.3).
- **No state by colour alone.** Add a word (visible or `.sr-only`) or a shape; put the
  state in the accessible name ("L1 in call").
- **Panels and dialogs** use `Drawer` and `Modal` from `ui.tsx` (focus trap, Escape, focus
  given back). Tabs use `Tabs` (`role="tab"`, arrow keys).
- **Colours** only as theme variables in `style.css`, in both themes; sizes in `rem`.
- **Something that changes outside the focus** and matters: `ui.announce(text)` (or
  `urgent`), or add a case to `phoneNews` in `announce.ts` (unit tested).
- **A new screen** gets a `shot()` in `frontend/e2e/ui-test.ts`, which also scans it.
  `A11Y_STRICT=0 make ui-test` reports without failing while you work.

## Debugging

- **SIP traffic:** start the app with `-debug`, or open a phone's SIP log and export a
  `.pcap` for Wireshark. In tests, a phone's `SIPLog()` has every message.
- **PBX side:**
  - Asterisk: `make -C lab logs` and `make -C lab ast-cli` (the Asterisk console).
  - FreeSWITCH: `make -C lab fs-cli`, then `sofia profile internal siptrace on`.
  - More in [docs/lab.md](lab.md#watching-what-happens).
- **The probe:** `make -C lab probe ARGS="-pbx asterisk -filter webrtc -v"` runs the
  register and call matrix without the app. It is the quickest way to check whether a
  problem is in our code or in the lab.
- **Profiling:** set `SVST_PPROF=localhost:6060` (loopback addresses only) for the app
  or svst-cli, then `go tool pprof http://localhost:6060/debug/pprof/profile?seconds=30`
  (or `/heap`, `/goroutine?debug=1`). See *Performance* below for what was measured.
- **Known traps:** the *Gotchas* section of [CLAUDE.md](../CLAUDE.md) and §8 of
  [PLAN.md](../PLAN.md) list the sipgo, diago and PBX quirks found so far, with the
  workarounds. Read them before you debug something odd in transfers, hold, WebRTC,
  IPv6 or DTMF.

## Performance

Measured in Phase 8 (2026-12-20, one laptop, Asterisk lab, Opus calls), with
`SVST_PPROF` and Go benchmarks (`go test -bench Detector ./internal/tone`):

- **The example scenarios** (`make scenarios`) are I/O-bound: the process used 4% of one
  core. Libopus (through cgo) was the largest part, then the tone detectors.
- **16 phones in 8 calls** with the beacon check: 23% of one core before the fix. The
  Goertzel filters behind the beacon and in-band DTMF detectors (`tone.Power`) took 40%
  of that.
  - The fix (`internal/tone/goertzel.go`): coefficients computed once, each block
    converted to float once, and four filters run at once over it. One Goertzel filter
    is a chain where each step waits for the last, so four chains keep the CPU busy.
    Results are identical (tested against `Power`).
  - Per second of received audio: beacon detector 2.33 → 0.86 ms at 48 kHz (2.7×), 0.39
    → 0.14 ms at 8 kHz; DTMF detector 1.34 → 0.37 ms at 48 kHz (3.6×), 0.22 → 0.06 ms at
    8 kHz. No allocations.
  - With 16 phones the filters went from 2.32 s to 0.64 s of CPU in a 25 s profile.
    Libopus is now most of what is left.
- **UI renders.** Every phone update and every clock tick re-rendered every card. Now
  `PhoneCard` is memoized (`sameCard` in `frontend/src/phone.tsx` lists what a card
  depends on). Measured by the UI test (two phones): 2 → 0 card renders/s while idle, 10
  → 6 in a call. Each phone in a call sends about 2 updates a second, so 16 phones in
  calls go from about 528 to about 48 card renders/s.
- **Not changed:**
  - `Beacon.Fill` calls `math.Sin` per sample (about 0.1% of a core per phone). A
    rotating phasor would be faster, but it would change the beacon we send.
  - The PBX console re-renders up to 3000 event rows per batch: a candidate if a busy
    PBX makes the console slow, not measured yet.

## Dependencies

- Go modules: check the license first (MIT, BSD, Apache-2.0, ISC, MPL-2.0 or public
  domain), then `go get`, `go mod tidy`, `make notices`.
- Don't add pion/webrtc v4, and don't bump pion/ice past what diago requires.
- When you bump sipgo or diago, run the full lab suite (`make lab-test`, `make
  scenarios`, `make -C lab test`). Several workarounds depend on their internals: search
  for `diago` and `sipgo` in the comments.
- Frontend packages: `bun add` in `frontend/`. When Preact changes, also update
  `third_party/preact.txt`.

## Releasing

1. Make sure CI is green on `main`.
2. Tag and push: `git tag -a v1.2.3 -m v1.2.3 && git push origin v1.2.3`. A tag with a
   suffix (`v1.3.0-beta.1`) makes the draft a pre-release; untick that before publishing
   if it should be a normal release.
3. `release.yml` builds the Linux, macOS and Windows packages and creates a **draft**
   release with `SHA256SUMS`.
4. Check the draft, edit the notes, and publish it.

macOS builds are signed ad hoc unless the `MACOS_*` secrets are set; the list is at the top
of `release.yml`. Package versions come from the tag (`PKG_VERSION` in the Makefile:
`v1.0.0-beta.1` becomes `1.0.0~beta.1`, so it sorts before `1.0.0`).
