# Super VoIP SIP Tester — Rewrite Plan (Go + Wails)

A cross-platform desktop app for testing SIP/VoIP against PBXs such as Asterisk and
FreeSWITCH. It runs a configurable number of virtual phones, each with its own connection
settings, and checks that calls, audio, DTMF and features actually work, not just that the phones registered.

- **License:** BSD-3-Clause (open source on GitHub)
- **Stack:** Go · [sipgo](https://github.com/emiago/sipgo) (SIP signaling) ·
  [diago](https://github.com/emiago/diago) (RTP/media sessions) ·
  [pion/webrtc](https://github.com/pion/webrtc) (DTLS-SRTP/ICE) · [Wails v2](https://wails.io) (desktop shell)
- **Frontend:** TypeScript, built with Bun (rewritten from scratch; the old Bun prototype was removed)

---

## 1. Goals and non-goals

**Goals**
- Test **every common SIP connection type**, not just WS/WSS.
- **Configure each phone from the UI:** a gear icon on each phone lets you swap its connection
  quickly. Nothing is hard-coded on a server.
- Run a **configurable number of phones** (default 4), each with a configurable number of lines (default 2).
- **Automatic pass/fail checks** using synthetic audio, so no sound hardware is needed.
- **Optional** real microphone and speaker for listening in or talking.
- Repeatable scripted tests, with a headless command-line mode for CI.

**Non-goals (for now)**
- SIP trunk testing (IP-auth, no registration). Keep the config schema open to adding it later.
- Video.
- Acting as a PBX, SIP proxy or load generator beyond a few dozen registrations.

---

## 2. Connection support

### SIP transports
| Transport | Typical PBX port | Notes |
|---|---|---|
| UDP | 5060 | `rport`; CRLF/OPTIONS keepalive |
| TCP | 5060 | Persistent connection; reconnect when it drops |
| TLS | 5061 | Certificate check on/off, custom CA, optional client cert, SNI override |
| WS | Asterisk 8088 / FS 5066 | Configurable path (`/ws`) |
| WSS | Asterisk 8089 / FS 7443 | Same TLS options as TLS |

- IPv4 / IPv6 / auto
- Server address as a fixed `host:port` **or** looked up via DNS SRV/NAPTR
- Optional outbound proxy
- Digest auth (MD5, SHA-256). The auth username can differ from the extension. Optional realm.
- Registration expiry and retry/back-off settings

### Media
| Mode | Use |
|---|---|
| RTP (plain) | Basic UDP/TCP phones |
| SRTP (SDES keys) | TLS phones (`a=crypto`) |
| DTLS-SRTP + ICE + rtcp-mux + AVPF | WebRTC (Asterisk `webrtc=yes`, FreeSWITCH WSS). Uses pion. |

- STUN / TURN servers for each profile
- RTP port range
- Symmetric RTP and NAT media-latching options

### Codecs
Every codec implements one internal `Codec` interface. **All audio is processed at
16 kHz mono PCM internally** so the tone generator and analyzer work the same for every codec.

| Codec | Implementation | Est. effort | Notes |
|---|---|---|---|
| G.711 μ-law / A-law | built-in (diago or our own) | — | Resampled 2× to/from the internal 16 kHz |
| G.722 | pure Go **`gotranspile/g722`** (chosen in Phase 0) | 1–3 days | **Must pass the ITU test vectors.** Advertises an 8000 Hz RTP clock but samples at 16 kHz, so watch the timestamps |
| Opus | libopus via cgo (diago's binding) | 2–4 days | Encoder accepts 16 kHz input; RTP clock is 48 kHz; SDP settings `useinbandfec`, `maxplaybackrate`, `stereo=0`. Pure-Go fallback if Windows cgo is a problem: `thesyncim/gopus` or a libopus port such as `selawe/go-opus-codec` |
| G.729 A/B | pure Go (`hunydev/g729`) | 2–4 days | Not ITU-certified, so it must pass our own cross-tests against Asterisk/FreeSWITCH. Handle `annexb=yes/no` |
| telephone-event | RFC 4733 | — | DTMF |

- Codec order and allowed codecs set per profile
- DTMF method per profile: RFC 4733, SIP INFO, or in-band

### Built-in presets
Asterisk PJSIP UDP 5060 · Asterisk PJSIP TLS 5061 · Asterisk WS 8088 · Asterisk WSS 8089 (WebRTC) ·
FreeSWITCH internal 5060 · FreeSWITCH external 5080 · FreeSWITCH WSS 7443 (WebRTC)

---

## 3. Configuration model

Settings are split so you can mix and match them:

```
ConnectionProfile   server, transport, TLS, NAT/ICE, media mode, codec list, DTMF mode, keepalive
Account             extension/user, auth user, display name, domain, password → OS keychain
PhoneSlot           profile ref + account ref + line count + audio source/sink + auto-answer
Workspace           ordered list of PhoneSlots (+ grid layout), named and saved
```

- Saved as **TOML** in the OS config folder (`os.UserConfigDir()/super-voip-sip-tester/`).
- **Passwords go in the OS keychain** (`zalando/go-keyring`), never in the TOML file. If no keychain is available,
  fall back to a file that is clearly labelled as insecure.
- Import/export of profiles and workspaces, with passwords removed from exports.
- A config version field so the format can be migrated later.

### Gear panel on each phone
1. Click the ⚙ icon on a phone card to open a side panel.
2. Pick a **Profile** and **Account** from dropdowns, or edit them in place / "Duplicate as new".
3. **Apply**: unregister → tear down the transport → rebuild → register. If calls are active, ask the user first.
4. The phone's status badge shows the result immediately, including the SIP response code on failure.

Workspace toolbar: **Add phone · Remove phone · Connect all · Disconnect all · Save/Load workspace**.

Different profiles on different phones is a main use case. For example, phone 1 over WSS/Opus calls
phone 2 over UDP/G.711, which tests the PBX's transport bridging and transcoding.

---

## 4. Testing features

### 4.1 Synthetic audio (no hardware needed; the default)
This builds on the old prototype's "modem handshake" (1200/2200 Hz FSK).

- **Carrier check:** same as today. Is any test signal arriving?
- **ID beacon:** each phone and line sends a repeating pattern of steady tones (Goertzel-detectable, ≥60 ms
  symbols) that encodes its **phone and line ID**. The receiver reports *who* it hears:
  `Rx: Phone 3 / L1 ✓`. This catches routing errors and crossed audio, not just "some audio".
- **Each direction checked separately:** Tx and Rx are reported independently, so one-way audio is
  identified immediately.
- Must be confirmed to survive every codec, especially G.729 and low-bitrate Opus. Tune tone spacing and
  symbol length if needed.

### 4.2 DTMF check
Phone A sends a digit string. Phone B decodes it by both methods: RFC 4733 events and in-band Goertzel detection.
The report shows digits sent vs. received for each method. Catches PBX DTMF-conversion problems.

### 4.3 Call quality numbers (per line, live)
Packet loss · jitter · RTCP round-trip time · estimated MOS (E-model) · negotiated codec · SRTP on/off ·
ICE candidate pair · local/remote RTP address.

### 4.4 SIP log
- A message list for each phone, with full message text and a ladder diagram for each call.
- Filter by Call-ID.
- Export to **.pcap** for Wireshark, and to plain text.

### 4.5 Timing
Time to register (REGISTER→200) · time until the far end rings (INVITE→180/183) · time to connect (INVITE→200) ·
BYE round-trip time.

### 4.6 Call actions
Dial / answer / hang up · hold / resume · auto-answer (per phone) · blind transfer and attended transfer (REFER) ·
re-INVITE / codec change · session timers · early media (183) · feature codes via DTMF (park, pickup, voicemail).

### 4.7 Optional real audio
- **Audio sources:** Test tone (default) · Microphone · WAV file · Silence
- **Audio sinks:** Analyzer (always on) · Speaker (optional) · Record to WAV
- Uses `gen2brain/malgo` (miniaudio, cgo). The device is chosen in the gear panel.
- The app must run and pass every automated test **without any audio device**.
- ✅ Built in Phase 5 (`internal/audio`, per-phone `[audio]` settings): a non-beacon source sets Tx to
  "off" (nothing to check). Devices open on first use and close with their last line: one capture
  device feeds every line that uses it (a ring buffer per line), one playback device mixes every line.
  Recordings are stereo 16 kHz WAV (left sent, right received), one per call. Audio-only setting
  changes don't re-register the phone. Tests use miniaudio's null backend (`SVST_AUDIO_BACKEND=null`).

### 4.8 Scripted tests
YAML scripts, run from the UI or the command line:

```yaml
name: basic call, WSS to UDP
phones:
  a: { profile: lab-ast-wss, account: lab-3001 }   # inline phone, made for the run
  b: "Phone 2"                                      # a workspace phone
steps:
  - a.dial: ${b.ext}
  - b.expect_ringing: { within: 3s }
  - b.answer
  - both.expect_audio: { from: peer, within: 5s }
  - a.send_dtmf: "123#"
  - b.expect_dtmf: { digits: "123#", within: 3s }
  - a.hold
  - wait: 5s
  - a.unhold
  - both.expect_audio
  - a.hangup
```

The command-line runner `svst-cli run --workspace lab --junit out.xml --html out.html scenario.yaml`
exits non-zero on failure. The full format is in `scenarios/README.md` (implemented in Phase 4).

---

## 5. Architecture

```
┌──────────────── Wails frontend (TS, Bun-built) ────────────────┐
│ phone cards · gear panel · SIP log/ladder · stats · scenarios  │
└───────────────▲─────────────────────────────┬──────────────────┘
        events  │ (runtime.EventsEmit)         │ bound Go methods
┌───────────────┴─────────────────────────────▼──────────────────┐
│ app service (Wails bindings)                                    │
│   PhoneManager ── one goroutine (actor) per Phone               │
│       Phone: sipgo UA + transport, registration state machine   │
│         Line[n]: dialog state, media session                    │
│           MediaSession: RTP | SRTP | pion WebRTC                │
│             Codec ⇄ 16 kHz PCM ⇄ AudioSource / AudioSink(s)    │
│   ScenarioRunner · SIPLogger · StatsCollector · ConfigStore     │
└─────────────────────────────────────────────────────────────────┘
```

- **Phones run as actors.** Each phone owns its state and receives commands on a channel. The UI never
  calls SIP code directly. State changes are published as events, which keeps the UI simple and avoids
  data races.
- The **same core** is used by the Wails app and the headless command-line tool.
- Prefer diago for media sessions. Fall back to sipgo with our own RTP/media layer where diago
  doesn't fit (custom codecs, WebRTC via pion).

### Repository layout
Now (✱ = planned, not there yet):
```
super-voip-sip-tester/
├─ cmd/
│  ├─ svst/                 Wails v3 app entry (binary: svst) + PhoneService (UI API)
│  ├─ svst-probe/           Phase 0 probe (register + call matrix against the lab)
│  └─ svst-cli/             headless scenario runner (JUnit/HTML reports)
├─ internal/
│  ├─ app/                  Manager: config store + one phone per workspace slot, events to the UI
│  ├─ phone/                Phone/Line: registration, calls, SIP fix-ups, media + audio check
│  ├─ audio/                real audio: WAV, resampler, sources, recorder, malgo devices
│  ├─ codec/                Codec interface + g711, g722, opus, g729
│  ├─ tone/                 tone generator, Goertzel detector, ID tones
│  ├─ config/               TOML store, keychain, lab presets
│  ├─ sipdns/               RFC 3263 NAPTR/SRV/A lookups
│  ├─ siplog/               message capture, ladder model, pcap export
│  └─ scenario/             YAML parser, step engine, JUnit/HTML reports
├─ scenarios/               example scenarios for the lab (embedded in the app)
├─ .github/workflows/       CI (build matrix, lab integration) and release builds
├─ frontend/                Preact + TS UI, built with `bun build`; Go-embedded (frontend/embed.go)
│  └─ bindings/             generated by `wails3 generate bindings` (make bindings)
├─ lab/                     Docker Compose test lab: Asterisk + FreeSWITCH (§7)
├─ build/                   icons (appicon.svg → all sizes), nfpm, Info.plist, NSIS installer
├─ scripts/                 packaging per OS, notices, icons, UI test
├─ docs/                    user guide, screenshots
├─ site/                    project page (GitHub Pages)
├─ third_party/             hand-maintained license notices
├─ Makefile                 frontend, bindings, app, test, lab-test, notices
├─ LICENSE                  BSD-3-Clause
└─ PLAN.md
```

### Builds and CI
- Wails already needs cgo on Linux (webkit2gtk) and macOS (WebKit). Opus (libopus) and malgo also need cgo.
  **Build natively on each OS** in a GitHub Actions matrix (ubuntu, macos, windows).
- Windows: MinGW toolchain; the installer ships `libopus-0.dll` next to the exe. macOS: Homebrew libopus bundled into the .app with dylibbundler.
  Release builds use the `nolibopusfile` tag (we never read Ogg files), so libopusfile isn't needed.
- The root `Makefile` drives the build (Bun for the frontend, `wails3 generate bindings`, `go build`); no Vite, no Wails Taskfile.
- **Integration tests:** the `lab/` Compose setup (§7), running the scenario suite in CI.

---

## 6. Licensing (BSD-3-Clause)

Every dependency must allow BSD-3 distribution. **Check each one in Phase 0.**

| Dependency | License (verify) | Notes |
|---|---|---|
| sipgo | BSD-2-Clause | ✓ |
| diago | MPL-2.0 | ✓ file-level copyleft; fine as long as we don't modify its files (we don't) |
| pion/ice, pion/dtls, pion/srtp (via diago) | MIT | ✓ (pion/webrtc is not used) |
| Wails | MIT | ✓ |
| libopus | BSD-3-Clause | ✓ (include its notice) |
| malgo / miniaudio | Unlicense / MIT-0 | ✓ |
| go-keyring | MIT | ✓ |
| gotranspile/g722 | BSD + public domain (stated in its README; no LICENSE file) | ✓ accepted. Notice kept in `third_party/g722.txt` |
| hunydev/g729 | MIT | ✓ clean-room G.729A, annexb=no. **bcg729 is ruled out (GPLv3)** |
| zaf/g711 | BSD-3-Clause | ✓ |
| hraban/opus (libopus binding) | MIT | ✓ cgo |

G.729 patents expired in 2017, so there are no royalty concerns.

✅ `LICENSE` (BSD-3-Clause, © 2026 EllisGL) and `THIRD_PARTY_NOTICES` are in the repo.
`scripts/gen-notices.sh` regenerates the notices from `go-licenses` plus `third_party/` (G.722, libopus).
It fails on an unknown or disallowed license (allowed: MIT, BSD-2/3, Apache-2.0, ISC, MPL-2.0).
In CI, run `scripts/gen-notices.sh --check`. Ship `THIRD_PARTY_NOTICES` with every release binary.

---

## 7. Test lab (`lab/`, in this repo)

> **Status: built and working.** `make -C lab up && make -C lab test` → 34/34 checks pass (see `lab/README.md`).
> Asterisk **24.0.0** (Debian 13, from source, with `codec_opus` and G.729) · FreeSWITCH **1.11.5** ·
> reference clients: **baresip 4.14.0** (SIP/RTP/SRTP/codecs) and **headless Chromium + JsSIP 3.15.1** (WebRTC).
> G.729 calls are covered by our own Go probe (`make -C lab probe`, Phase 0): 38/38 calls pass, including G.729 transcoding on both PBXs (FreeSWITCH uses mod_bcg729).
>
> **Findings that affect the app design:**
> - FreeSWITCH uses WebRTC media (DTLS-SRTP + ICE + AVPF) for every phone on WS/WSS. Presets for FreeSWITCH WS/WSS must set media mode = WebRTC.
> - Asterisk serves SIP WebSockets only at `/ws`, so the WS path must be configurable per profile (default `/ws` for Asterisk, `/` for FreeSWITCH).
> - Phones on TCP/TLS must keep the registration connection open and accept incoming requests on it. Neither PBX should need to open a new connection to the phone.
> - The lab CA needs proper `keyUsage`/`basicConstraints`; Go's TLS check is strict too, so the custom-CA option must load the CA as a root.

A dedicated Docker Compose lab with **plain Asterisk and FreeSWITCH**. There's no FreePBX GUI, and
every config file is checked into the repo. The same lab is used for local development and CI.
`lab/` holds only lab configuration; none of it is part of the app or its license.

Your existing setups (`~/Projects/freepbx-learn`, Asterisk 20.27; `~/Projects/aams`,
FreeSWITCH 1.11) stay as they are. Section 7.5 lists what this lab fixes compared to them.

### 7.1 Images
| PBX | Image | Notes |
|---|---|---|
| Asterisk | **Built from source** in `lab/asterisk/Dockerfile` (Debian 13 trixie). `ASTERISK_VERSION` build argument, default **24-current** (latest LTS); 22/20 selectable | Lets us choose modules: `res_pjsip`, `res_http_websocket`, `res_srtp`, `codec_opus`, `codec_g722`. G.729 via the `asterisk-g72x` module (lab only, never shipped with the app) |
| FreeSWITCH | `ghcr.io/patrickbaus/freeswitch-docker:1.11.5` (pinned) plus **mod_bcg729** built on top (`lab/freeswitch/Dockerfile`) | The image you already use. The official SignalWire packages need an access token, so this avoids that. mod_bcg729 replaces the passthrough-only mod_g729 so FreeSWITCH can transcode G.729 (lab only: bcg729 is GPLv3) |

Both images run with **`network_mode: host`** (Linux). This avoids NAT and SDP address problems and
having to publish RTP port ranges. GitHub Actions Linux runners support host networking too.

### 7.2 Ports (no clashes, so both PBXs can run at once)
| | Asterisk | FreeSWITCH |
|---|---|---|
| SIP UDP/TCP | 5060 | 5090 |
| SIP TLS | 5061 | 5091 |
| WS | 8088 (`/ws`) | 5066 |
| WSS | 8089 (`/ws`) | 7443 |
| RTP | 10000–10999 | 20000–20999 |
| Control | AMI 5038 (localhost) | ESL 8021 (localhost) |

These clash with `freepbx-learn` (5060, 8088, 8089) and `aams` (5060, 8021), so don't run them at the same time.
SIP bind address comes from `LAB_BIND_IP` in `lab/.env`, **default `127.0.0.1`**. Set it to a LAN IP to
test from other machines.

### 7.3 Extensions (same numbering on both PBXs)
| Range | Type | Asterisk endpoint settings | Use |
|---|---|---|---|
| 1001–1008 | Plain SIP + RTP | any transport, `media_encryption=no` | UDP/TCP/WS tests, codec tests |
| 2001–2008 | SIP + SDES-SRTP | transport TLS, `media_encryption=sdes` | TLS + SRTP tests |
| 3001–3008 | WebRTC | `webrtc=yes` (DTLS, ICE, AVPF, rtcp-mux) | WS/WSS WebRTC tests |
| 9196 | Echo test | — | Audio check with one phone |
| 9197 | Milliwatt / tone | — | Check receive audio only |
| 9198 | DTMF readback | — | PBX reads back the digits it received |
| 9199 | Hold music | — | Hold/early-media tests |

- Eight of each so up to 8 phones can be configured.
- Calls between ranges are allowed, e.g. 1001 → 3001, so the PBX bridges plain RTP to WebRTC.
- FreeSWITCH negotiates SRTP/DTLS from the call offer, so its users are the same for every type. The
  ranges are kept for symmetry and to make sure the matching media settings are used.
- Codecs allowed on every endpoint: `opus, g722, ulaw, alaw, g729`. Per-test restrictions are made in the
  app, not the PBX.
- Lab passwords are fixed and documented (`lab-<ext>`), because the lab binds to localhost by default.

### 7.4 Certificates
`lab/scripts/gen-certs.sh` (openssl) creates a **lab CA** and server certificates for `127.0.0.1`/`localhost`
and `LAB_HOSTNAME`, written to `lab/certs/` (gitignored). The two PBXs use them for TLS, WSS and DTLS.
This also lets the app's "custom CA" option be tested: trusting the lab CA should pass, and
"verify on" without the CA should fail.
Later: an expired or wrong-name certificate on an extra port, for negative TLS tests.

### 7.5 What this fixes compared to the existing setups
- RTP range matches (host network, 1000 ports per PBX). In `freepbx-learn`, 10000–10200 is configured but only 10000–10020 is published.
- TLS 5061 enabled on Asterisk; TLS, WS and WSS enabled on FreeSWITCH.
- Plain-SIP and SDES extensions exist. In `freepbx-learn`, 1001–1004 are WebRTC-only.
- Opus and G.729 are available on Asterisk.

### 7.6 Layout and commands
```
lab/
├─ compose.yaml
├─ .env.example            LAB_BIND_IP, LAB_HOSTNAME, ASTERISK_VERSION
├─ Makefile                up / down / logs / certs / reset / ast-cli / fs-cli
├─ scripts/gen-certs.sh
├─ certs/                  (generated, gitignored)
├─ asterisk/
│  ├─ Dockerfile
│  └─ etc/                 pjsip.conf, http.conf, rtp.conf, extensions.conf, modules.conf, logger.conf
└─ freeswitch/
   └─ conf/                vars.xml, sip_profiles/internal.xml, directory/, dialplan/
```
- `make -C lab up` / `down` / `logs`
- `make -C lab ast-cli` / `fs-cli` opens the PBX command line
- `pjsip set logger on` / `sofia global siptrace on` are on by default, so the PBX-side SIP log can be compared with the app's log
- CI (Phase 4) builds the lab images with a GitHub Actions cache, runs `make -C lab up UP_BUILD=` (waits for
  the health checks), then `make lab-test` and `make scenarios`.

### 7.7 Later (not now)
- A SIP trunk between Asterisk and FreeSWITCH, for calls between phones on different PBXs
- A coturn container, for TURN/ICE-relay tests
- A packet-loss/jitter container (`tc netem`), to check that the quality numbers are accurate

---

## 8. Roadmap

### Phase 0: Prove the libraries work ✅ (done 2026-12-19)
Probe: `cmd/svst-probe` (`make -C lab probe`). Results against the lab: **register 10/10, calls 37/37** (38/38 since the lab switched to mod_bcg729), every call
with a two-way tone check (caller 700 Hz / callee 1300 Hz, Goertzel, must be > −40 dBFS and 20 dB over our own tone).
- [x] sipgo: REGISTER over UDP, TCP, TLS, WS, WSS against Asterisk **and** FreeSWITCH
- [x] diago: calls between two of our own UAs through each PBX, audio both ways: G.711 µ/A, G.722, **G.729**, Opus, transcoding (Opus→PCMU; G.729→G.722 on Asterisk), TCP, echo
- [x] WebRTC (ICE + DTLS-SRTP, rtcp-mux) over WS and WSS on **both** PBXs, Opus and PCMU, plus mixed calls (UDP RTP ↔ WebRTC) and echo
- [x] SDES-SRTP over TLS (PCMU and Opus), and plain RTP ↔ SDES-SRTP across the PBX
- [~] Opus via cgo: builds and passes on Linux. macOS/Windows need the CI matrix (no cross cgo toolchain here). Without cgo everything else builds (windows/amd64, darwin/arm64, linux/arm64 verified) and Opus is reported unavailable
- [x] License check (`go-licenses`): all MIT/BSD/Apache, plus diago (MPL-2.0, fine unmodified). `LICENSE` + `THIRD_PARTY_NOTICES` added (§6)
- [x] Build the `lab/` Compose setup (§7)
- **Decision:** diago handles SIP dialogs and **all** media transport (RTP, SDES-SRTP, DTLS-SRTP, ICE via pion/ice + pion/dtls). It has its own WebRTC stack, so **pion/webrtc is not needed**. Our own layer: codecs (`internal/codec`, behind one interface), tone generation/detection (`internal/tone`), the per-transport fix-ups below, timeouts, and stats.

**Phase 0 findings (the app must handle these):**
- **Asterisk identifies endpoints by the From user**, FreeSWITCH by the auth user. Accounts need separate *From user* and *auth username* fields (default: same). diago takes the From user from the UserAgent name.
- **FreeSWITCH offers `RTP/SAVPF`** (old WebRTC profile name); diago only accepts `UDP/TLS/RTP/SAVPF`. We rewrite it on incoming SDP. Report upstream to diago.
- **FreeSWITCH's Contact on WS/WSS calls points at its UDP port** (`…:5090;transport=wss`). A WS client must send everything over its one connection (RFC 7118), so we pin the dialog's remote target to the WS server. Browsers do this implicitly.
- **sipgo dials new connections with no timeout**: the case above hung forever in a TLS handshake. The app needs its own deadlines on every SIP operation.
- **Stock FreeSWITCH `mod_g729` is passthrough only**: G.729 works end to end, but FreeSWITCH cannot transcode it (answers, then hangs up with NORMAL_CLEARING). Many real FreeSWITCH installs have this, so the app should show it as a clear diagnosis. The lab now uses `mod_bcg729` instead, so it transcodes G.729 (38/38 probe calls).
- **Dynamic payload types:** a PBX's offer may number Opus differently from us; always use the negotiated receive payload type.
- Phones on TCP/TLS/WS/WSS need **no listener**: both PBXs deliver incoming calls over the registration connection. Only UDP listens.
- `go mod`: diago pins pion/ice v4.3; don't add pion/webrtc v4 (pulls newer pion/stun/ice and breaks the build).

### Phase 1: Core app (MVP) ✅ (done 2026-12-19, GUI verified on Linux)
App: `cmd/svst` (`make`, or `make PUREGO=1` without cgo). Lab tests: `make lab-test`.
- [x] Wails v3 shell, phone card UI: LCD, registration badge, line keys with LEDs, dialpad (DTMF in a call), call/answer/hang-up/hold, quick-dial buttons for the other phones
- [x] Configurable number of phones (1–4 lines each); add/remove; a new phone copies the last profile and takes the next free account
- [x] Config store (`internal/config`): `config.toml` (profiles, accounts) + `workspaces/<name>.toml`, passwords in the OS keychain (clearly labelled `passwords.INSECURE.toml` fallback), lab presets seeded on first run, workspaces save/load
- [x] ⚙ gear panel: phone (name, lines, auto-answer), profile (transport, media, codec order, TLS CA/insecure, WS path, bind IP, expiry), account (user, auth user, domain, password); save / save as new / delete; Apply re-applies live (unregister, rebuild, register) and offers to re-apply other phones using an edited profile/account
- [x] Registration with refresh + retry, dial, answer/decline, hang up, hold/resume, DTMF (RFC 4733) send and receive
- [x] UDP / TCP / TLS / WS / WSS, with RTP, SDES-SRTP and WebRTC media; all codecs from Phase 0
- [x] Audio check: each phone sends its own **ID tone** (500–3100 Hz by position, `internal/tone/id.go`), so the LCD says *which* phone is heard (or "own tone (echo)", "no audio", "audio but no tone"). This is the first half of Phase 2's ID beacon
- Engine (`internal/phone`) lab tests: ast/fs × UDP, TLS+SRTP, WSS WebRTC, WebRTC↔UDP, each with ring, answer, two-way ID tones, DTMF, hold/resume, remote hang-up; plus wrong-password 401. `internal/app` lab test drives the UI API (call, gear switch to TLS+SRTP, call again, add/remove phone). All pass with `-race`.

**Phase 1 findings:**
- **diago's WebRTC DTMF helpers hard-code payload type 101.** Asterisk negotiates 104/106 for telephone-event on WebRTC calls, so we build the RFC 4733 reader/writer from the negotiated payload type ourselves. Report upstream.
- **Hold on WebRTC calls fails in diago:** a re-INVITE re-runs ICE/DTLS on the existing session. The app disables Hold on DTLS-SRTP lines (`ErrHoldWebRTC`) until fixed upstream.
- The WS Contact problem from Phase 0 also hits **incoming** calls: FreeSWITCH's INVITE Contact points at UDP 5090, so the BYE went nowhere. We pin the incoming Contact too, and every hang-up is time-bounded.
- sipgo returns `ErrDialogResponse` both by value and by pointer; error handling checks both.
- diago's `RegisterTransaction` is not safe for concurrent use: stop the refresh (`QualifyLoop`) before sending the unregister.
- Wails v3.1.0 on Linux defaults to GTK4 + WebKitGTK 6 via cgo (needs `libgtk-4-dev libwebkitgtk-6.0-dev`). The experimental `purego` tag builds with `CGO_ENABLED=0` and runs fine here, but drops Opus (no cgo).

### Phase 2: Diagnostics ✅ (done 2026-12-19, GUI verified on Linux)
- [x] ID beacon + separate Tx/Rx checks: a 600 ms cycle of three 200 ms symbols [phone, phone, line] (`internal/tone/beacon.go`); the LCD shows `Rx: hearing Phone 2 L1 ✓` and `Tx: heard by Phone 2 L1 ✓`. The Tx verdict comes from the app (`internal/app/verdict.go`): "ok" when another of our phones hears us, "echo", "fail" (we hear them, they don't hear us, after 2.5 s) or unknown (far end isn't ours). Decoded for all 14 phones × 4 lines through Opus, G.722, PCMU, PCMA and G.729
- [x] DTMF check: send by RFC 4733, in-band tones (`internal/tone/dtmf.go`, Goertzel, survives G.729) or SIP INFO (`application/dtmf-relay`); every line decodes all three at once. The 📊 panel shows sent vs. received per method, for both ends when the peer is one of ours ("Test DTMF" sends `1234567890*#`). Default send mode per profile (`dtmf_mode`)
- [x] RTCP stats (Rx loss/jitter from our RRs, Tx loss/jitter from the far end's RRs, RTT), E-model MOS both ways (`internal/quality`), MOS chip on the LCD and a 📊 stats panel (RTP addresses, loss, jitter, MOS, RTT, RTCP counts)
- [x] SIP message log per phone (`internal/siplog`): list + SVG ladder per Call-ID, optionally merged with the other leg when both are our phones, detail pane, export to `.pcap` (raw IP/UDP, opens in Wireshark/tcpdump) and text through the native save dialog
- [x] Timing: register, ring (INVITE→180/183), answer (INVITE→200), first RTP, beacon detected, BYE round trip
- Lab tests: the engine test now checks beacon line IDs, DTMF by all three methods on both PBXs, RTCP + MOS, timing and the SIP log; the manager test checks the Tx verdicts, peers and both export formats. All pass with `-race`. Frontend has a `bun test` unit test (in `make test`)

**Phase 2 findings:**
- **diago answers DTMF INFO with 406** itself; we take INFO in a server request middleware (`diago.WithServerRequestMiddleware`) first.
- **Asterisk relays INFO DTMF as RFC 4733** to the far leg. **Stock FreeSWITCH answers 200 to INFO but drops it** ("channel was not configured to use INFO DTMF"); the lab test expects that.
- Asterisk replays the last RFC 4733 end packet as an extra digit when it moves from P2P bridging to injecting INFO DTMF; switching DTMF methods needs ~500 ms between them.
- FreeSWITCH sends no 180 when the callee answers at once, so "ring" time can be empty.
- sipgo's message tracer is global (`sip.SIPDebugTracer`), so `siplog.Router` attributes each message to a phone by local address (learned) or user part. TLS is traced as "TCP" and arrives in stream chunks; we reassemble by Content-Length and label with the phone's own transport.
- RTT reads 0–2 ms on localhost (expected). On UDP↔WebRTC calls the PBX sends no RTCP to the WebRTC leg, so its Tx stats stay empty.
- Screenshots of the XWayland webview via `import` can be stale; use spectacle (KWin) instead.

### Phase 3: More connection types ✅ (done 2026-12-19; engine lab-tested, new controls built but not clicked through in the GUI)
- [x] SRTP (SDES) and DTLS-SRTP/ICE (diago's stack, done in Phases 0–1); STUN/TURN servers per profile (`ice_servers`) and relay-only (`ice_relay_only`). **Authenticated TURN is not possible yet** (see findings)
- [x] Codec layer + resampler; G.722, Opus, G.729 (vectors and lab interop, done in Phase 1)
- [x] TLS options: extra CA, client certificate + key (mTLS), certificate check, SNI/name override (`tls_server_name`)
- [x] DNS (`internal/sipdns`, miekg/dns): RFC 3263 NAPTR → SRV (RFC 2782 weights) → A/AAAA, or SRV only; optional DNS server; immediate failover to the next target when one doesn't answer. The card shows `DNS → host:port` with the lookup trace as a tooltip
- [x] IPv6 (`ip_family` auto/ipv4/ipv6; bracketed hosts everywhere) and outbound proxy (pre-loaded `Route`, REGISTER sent to the proxy)
- [x] Early media (both directions: 183 + beacon, then answer; per-phone "Early" switch), re-INVITE (refresh or switch codec, from the 📊 panel), session timers (RFC 4028: we refresh by UPDATE or re-INVITE; incoming refreshes are counted), blind transfer (REFER) and attended transfer (REFER + Replaces), accepting REFER on a free line
- Lab tests: `TestLabRouting` (NAPTR+TLS with a test DNS server, SRV failover, outbound proxy, IPv6 UDP/TCP, mTLS and its rejection), `TestLabCallFeatures` (early media, re-INVITE, blind + attended transfer on both PBXs), `TestLabSessionTimer`, `TestLabReferReceived`. All pass with `-race`. New lab presets: Asterisk UDP IPv6 and Asterisk TLS client certificate (port 5063)

**Phase 3 findings:**
- **diago's `WaitAnswer` after early media races** with the running media session (it re-applies the 2xx SDP). We wait on the sipgo dialog instead and keep the early session; a 2xx SDP that differs from the 183 is logged.
- **diago has no UPDATE support and can't add headers to its 200 OK.** Our request middleware answers in-dialog UPDATE (200 without SDP, 488 with SDP). Incoming calls can't negotiate `Session-Expires`, so on them we only count the far end's refreshes.
- **diago's REFER callback** gives a client dialog that is closed as soon as the callback returns, so the callback blocks for the whole transferred call (sipgo runs each request in its own goroutine).
- **pion's `stun.ParseURI` drops credentials**, and diago passes only URLs, so TURN with username/password can't work through diago v0.42. Validation rejects `user:pass@` URLs instead of failing silently.
- **sipgo joins host and port without brackets** (`Request.Destination`), so IPv6 URI hosts must be bracketed by us; parsed `sip.Uri.Host` keeps the brackets.
- **FreeSWITCH IPv6 calls** failed in the lab with "500 Cannot Get IP Address for Session Description" (sofia-sip's SOA looks for a non-loopback IPv6 address for the `o=` line when the SDP says `::1`), and each IPv6 bridge waited 5 s on a `gethostbyname()` of the dotless contact host. Fixed in the lab (December 2026) with `enable-soa=false` on `internal-ipv6` and a no-DNS `resolv.conf` for the container; FreeSWITCH IPv6 UDP and TCP calls are now tested like Asterisk's.
- Attended transfer `Replaces` uses the pjsip orientation (`callid;to-tag=<remote>;from-tag=<local>`), and both PBXs accept it.

### Phase 4: Automation ✅ (done 2026-12-19; engine, CLI and the UI runner's back end lab-tested, the runner panel not clicked through, CI workflows not run yet)
- [x] YAML scenario engine (`internal/scenario`): workspace phones by name or inline phones (profile + account), 11 actions, 15 expectations with `within` timeouts, current-line tracking, variables (`${b.ext}`, `${env.X}`), several scenarios per file, strict validation with line numbers. Every run hangs up what it left and removes its inline phones (`app.ScenarioHost`)
- [x] UI runner: toolbar **▶ Scenarios**. Lab examples (embedded) plus your own files in `<config>/scenarios/`, a YAML editor with live validation (click an error to jump to its line), run all or selected, stop, live step results, export HTML/JUnit
- [x] `svst-cli` (`run`, `check`, `actions`): private copy of the config (or `--lab`), `--workspace`, `--junit`, `--html`, `--artifacts` (pcap + txt per scenario), `-run` filter, `-v`; exit codes 0/1/2. Builds without cgo (`make PUREGO=1 cli`)
- [x] Reports: JUnit XML (suite per file; failures include the step list, run log and SIP messages) and a self-contained HTML report (light/dark)
- [x] 18 lab scenarios in `scenarios/` (every transport and media type on both PBXs, DTMF, hold, re-INVITE, early media, transfers, mTLS, wrong password); `make scenarios`; `TestLabScenarioExamples` runs them in `make lab-test`
- [x] CI (`.github/workflows/ci.yml`): `make test` + build on Ubuntu, macOS and Windows (MSYS2 MinGW for Opus), and a lab job (cached image builds, `make lab-test`, `make scenarios`, report summary and artifacts). `release.yml`: tag `v*` → archives for the 3 OSes in a draft release. **Not run yet** (no Git remote here)

**Phase 4 findings:**
- **Our Go lab tests checked `HearIndex`, which keeps the last beacon decoded.** The scenario check requires the beacon *now* (status `tone`, packets still arriving); the Go helper does too now.
- That stricter check found a **FreeSWITCH problem**: a second re-INVITE that changes the sample rate (opus → PCMU → G.722, or G.722 → PCMU) leaves the bridged leg hearing noise or its own audio, although FreeSWITCH reports the right codec. Asterisk is fine; lab tests and examples switch between 8 kHz codecs on FreeSWITCH.
- The workspace store writes to disk, so svst-cli works on a temporary copy of the config folder and never changes the user's settings.
- Inline phones get new IDs per run, and removed phones are stopped (unregistered) before the next scenario starts, so consecutive scenarios can reuse the same accounts.

### Phase 5: Real audio and polish (built 2026-12-20; Linux packages installed and run in clean containers, macOS/Windows packaging not run yet)
- [x] malgo mic/speaker, WAV source/record (`internal/audio`; gear panel *Audio* section; recording shown on the card; `TestLabRealAudio` plays a WAV beacon through the lab and decodes both channels of the recording; UI test check)
- [x] Docs, screenshots, contributor guide: `README.md`, `docs/user-guide.md`, `CONTRIBUTING.md`; screenshots come from the UI test (`make docs-shots`)
- [x] Init GIT
- [x] Public GH repo: github.com/ellisgl/super-voip-sip-tester (CI green on all 3 OSes + lab)
- [x] GitHub page: `site/index.html` + `.github/workflows/pages.yml` (live at ellisgl.github.io/super-voip-sip-tester)
- [x] Packaging: `make package-linux` (.deb, .rpm, Arch, .tar.gz via `wails3 tool package`/nfpm; the .deb was installed and run on Ubuntu 24.04, the .rpm on Fedora 42), `make package-macos` (.app + .dmg, ad-hoc signed unless signing secrets are set, optional notarization), `make package-windows` (NSIS installer + .zip; the installer script compiles with makensis). `release.yml` builds all three on a `v*` tag, adds SHA256SUMS and makes a draft release. **AppImage dropped**: WebKitGTK 6 starts helper processes from fixed system paths, so it can't be bundled reliably; the .tar.gz covers other distros
- [x] Tag as beta: `v1.0.0-beta.1` (packages as `1.0.0~beta.1`); draft pre-release with all packages built by `release.yml`

**Phase 5 notes:**
- The beacon stays the only source the app can check. With a WAV, the microphone or silence the far end still identifies what it hears when that is a beacon (the lab test sends a WAV of another phone's beacon), but our own Tx shows "off".
- malgo loads audio backends at run time (ALSA/PulseAudio/CoreAudio/WASAPI), so the binary links no audio libraries and starts on machines without sound.

### Phase 6: Emulated phones (planned 2026-12-20)

**Goal.** A phone card can act like a specific desk phone model. It is set up in one of
two ways (§6.3, *Setup*): **manually**, or **from provisioning files**. With provisioning,
it finds its provisioning server, fetches that model's files by MAC address and builds its
accounts and keys from them. Either way it then behaves like the model on the wire: User-Agent, headers,
check-sync reboots, intercom auto-answer, BLF/MWI subscriptions, line keys and expansion
modules. This tests what a PBX's endpoint manager produces and how the PBX treats each
model, without the hardware.

**Not in scope:** running vendor firmware, SCCP (Cisco 7940/7960 are emulated with their
SIP firmware only), drawings of the phones or vendor logos (model names are used only to
say what we emulate), vendor XML browser and push applications (maybe later), DECT/cordless phones (the VSP600
base was dropped; the VSP736's DECT handset pairing is left out too).

#### 6.1 Models (first set)

These are first notes from memory and a quick search. **Every cell has to be checked
against the admin guide, and if possible a capture from a real phone, before it goes into
the catalog (step 6a).** "?" marks what is still unknown.

| Model | Files it asks for (in order) | Format | Fetch | Line keys | Expansion module | Notes |
|---|---|---|---|---|---|---|
| Cisco 7940 / 7960 (SIP 8.x) | `OS79XX.TXT`, `SIPDefault.cnf`, `SIP<MAC>.cnf` (MAC upper case), `RINGLIST.DAT`, `dialplan.xml` | `key: value` text | TFTP only | 2 / 6 | 7960: 7914 (14 keys, up to 2) on SIP firmware? | DHCP option 150 or 66. No BLF in SIP firmware? |
| Cisco SPA504G | Profile Rule, default `/spa$PSN.cfg`; then whatever the profile points to (often `spa<MAC>.xml`) | XML `<flat-profile>` | TFTP, HTTP, HTTPS | 4 | SPA500S (32 keys, up to 2) | Macros in URLs (`$MA`, `$PSN`); BLF by dialog SUBSCRIBE and BroadSoft lists |
| Aastra 6730i / 6731i | `aastra.cfg`, `<model>.cfg`, `<MAC>.cfg` (later files override earlier) | `key: value` text | TFTP, FTP, HTTP, HTTPS | 6730i ?, 6731i 8 ? | none known (6735i and later have them) | Local changes survive and beat server files; `.tuz` encrypted files exist |
| Grandstream GXP2120 | `cfg<mac>.xml`, then `cfg<mac>` (legacy binary), then a model or `cfg.xml` fallback | XML P-values (`<P47>…`) | TFTP, HTTP, HTTPS | 6 lines + 7 keys ? | GXP-2000EXT ? (1–2) | Legacy binary format is likely out of scope |
| Panasonic KX-HDV230 | `Config{MODEL}.cfg`, `{mac}.cfg` (lower case); URLs set by the admin, with `{mac}`/`{MODEL}` macros | `KEY="value"` text with a fixed header line | TFTP, HTTP, HTTPS, FTP | ? | KX-HDV20 (up to 5; key count ?) | DSS keys are numbered across consoles |
| Polycom SoundPoint IP 331 | `<MAC>.cfg` or `000000000000.cfg` (master), then the files its `CONFIG_FILES` lists, `<MAC>-phone.cfg` | XML attributes (`reg.1.address=…`) | FTP (default), TFTP, HTTP, HTTPS | 2 | none | DHCP option 160 as well as 66; writes logs/overrides back to the server |
| VTech VSP715 / 725 / 726 / 736 | `<model>.cfg`, `<model>_<MAC>.cfg` (upper case) | `module.key = value`? | TFTP, FTP, HTTP, HTTPS | ? | none known | Model numbers to check with the guides |
| Yealink SIP-T28P | `y000000000000.cfg` (common to the T28), `<mac>.cfg` (lower case) | `key = value` with `#!version:1.0.0.1` header | TFTP, FTP, HTTP, HTTPS | 6 + 10 DSS | EXP38 (38 keys) / EXP39 (20 × 2 pages), up to 6 | Optional AES-encrypted files |

Sources so far: [VTech VSP725 file types](https://www.manualslib.com/manual/868717/Vtech-Vsp725.html?page=77),
[Panasonic HDV230 configuration](https://docs.connect.panasonic.com/pcc/support/sipphone/technic/HDV230/configuration.html),
[Grandstream provisioning guide](https://documentation.grandstream.com/knowledge-base/sip-device-provisioning-guide/embed/),
[Aastra 6731i config (FreePBX)](https://community.freepbx.org/t/aastra-6731i-config/21955),
[Aastra expansion keys in EPM](https://community.freepbx.org/t/aastra-536m-expansion-panel-provisioning/6025).

#### 6.2 Finding the provisioning server, and keeping DHCP off the real network

A real phone gets its provisioning URL from DHCP: option 66 (most), 150 (Cisco), 160
(Polycom) or vendor option 43. It also sends a vendor class (option 60, for example
`Cisco Systems, Inc. IP Phone CP-7960`), and many DHCP servers pick the option 66 value
by that class. Copying this exactly means sending DHCP packets with a made-up MAC from
the user's machine, onto the user's network. That can do harm:

- A DISCOVER makes the server **offer and reserve an address**. Many emulated MACs can
  use up a small pool, and every MAC leaves a lease record behind.
- A REQUEST or DECLINE takes an address, or marks one bad, on someone else's server.
- With DHCP snooping or port security, a `chaddr` that isn't the port's real MAC is
  dropped. The switch may log it, or shut the port.
- The DHCP client port (68) belongs to the OS's own DHCP client, and raw sockets need
  root or `CAP_NET_RAW`.

So discovery has modes. The default sends **no DHCP packets at all**:

| Mode | Packets on the network | What it gives | Default |
|---|---|---|---|
| **Fixed URL** | none | The provisioning URL typed in (or the model's default) | yes |
| **Simulated DHCP** | none | You enter the options a DHCP server would give (66, 150, 160, 43, per vendor class). The phone then follows the same parsing and fallbacks as the real thing (TFTP host vs URL, option precedence per model) | |
| **Host lease** | none | Reads the options the OS already got for its own lease. Linux: NetworkManager / systemd-networkd / dhclient lease files. macOS: `ipconfig getpacket <if>`. Windows: `DhcpRequestParams`, which may itself send an INFORM: check that. Only works if the OS asked for option 66, and it never shows the vendor-class answer | |
| **INFORM probe** | 1 DHCPINFORM per press, from the host's real MAC and IP, with the model's option 60 | The server's answer for that vendor class. INFORM (RFC 2131 §3.4) **allocates nothing and creates no lease**. Opt-in per interface, with a warning; needs privileges for port 68; some home routers ignore INFORM | |
| **Lab DHCP** | only on an isolated network | DISCOVER/OFFER exactly like the phone (fake MAC, option 60), but only against the lab's DHCP server on an `internal: true` Docker network or a network namespace. The client runs inside the lab (a `svst-cli` container), so nothing reaches the LAN. Never sends REQUEST | |

Rules for the code:
- No DISCOVER/REQUEST/DECLINE/RELEASE on a host interface, ever. The real DHCP handshake only
  exists in the lab mode, and the code refuses to run it unless the interface belongs to the
  lab network.
- Active probes are rate-limited (one per press, never one per phone at connect time) and
  logged in the provisioning log, like SIP messages.
- The UI says which mode found the URL, so a result from "Simulated" is never mistaken for
  what the network really says.
- Scenarios can use Manual, Simulated and Lab modes; CI uses Lab mode.

#### 6.3 Design

- **`internal/models`: the catalog.** One entry per model, as data (embedded YAML or Go):
  - provisioning: the file names, their order and macros, the MAC case, protocols, DHCP
    options and the vendor class
  - SIP identity: the User-Agent template, Allow/Supported/Accept headers, Contact
    parameters, Remote-Party-ID or P-Asserted-Identity, registration habits (expiry,
    re-register timing)
  - behaviour: the auto-answer/intercom triggers (`Alert-Info`, `Call-Info: answer-after`),
    what check-sync does (fetch again, then reboot or not)
  - keys: line keys, DSS/BLF keys, and expansion modules (keys × pages, how many can attach)
- **`internal/provision`:**
  - fetchers for HTTP/HTTPS (basic/digest auth, client certificate), TFTP
    (`pin/tftp`, MIT) and FTP (`jlaffaye/ftp`, ISC)
  - URL macro expansion and discovery (§6.2; `insomniacslk/dhcp`, BSD-3, for the lab and
    INFORM modes)
  - one parser per format family (Cisco `.cnf`, SPA flat-profile XML, Aastra, Grandstream
    P-values, Panasonic, Polycom XML, VTech, Yealink)
  - each parser produces a common `Provisioned` result: server, transport, accounts,
    codecs, keys and expansion-module keys, plus **warnings** for settings we don't
    understand, missing required ones and bad values. This doubles as the "validate the
    PBX's files" report
  - every request, response and parse result goes to a per-phone provisioning log (shown
    and exported like the SIP log)
- **Setup: manual or provisioned.** Every model phone has a `setup` of `manual` or
  `provisioned`.
  - **Manual:** like using the phone's own web page. You pick the model, MAC and expansion
    modules, give each line key a profile + account (our normal ones), and assign the DSS,
    BLF and expansion keys in the gear panel. It is all saved in the workspace TOML, so it
    needs no provisioning server. The model's SIP identity and behaviour still apply.
    Check-sync on a manual phone is logged and, as the model would, causes a re-register or
    restart, but no fetch.
  - **Provisioned:** accounts and keys come from the files (§6.2, §6.3 `internal/provision`)
    and show read-only on the card. **Fetch now** and check-sync fetch them again.
  - **Import file:** a provisioned phone can also load a vendor file from disk instead of a
    server (same parser and warnings), for testing a file before it's deployed.
  - **Local overrides:** real phones keep some local changes over the server's (Aastra
    does). A provisioned phone can override single settings in the gear panel. Overrides
    are listed, can be cleared, and follow the model's precedence rules.
  - **Convert:** "Copy to manual" turns the provisioned result into a manual setup (minus
    passwords, which you then enter: they go to the keychain).
- **Config:** `PhoneSlot` gets `model`, `mac`, `expansion` (module type and count), `setup`,
  `keys` (manual key assignments) and `provisioning` (mode, URL, DHCP options for
  Simulated, the probe interface, overrides).
  - Profiles and accounts that come from provisioning live **in memory**.
  - **Passwords from provisioning files never go to TOML**; provisioning-server
    credentials go to the keychain.
  - A slot with no `model` is today's generic phone, unchanged.
- **`internal/phone`:**
  - per-model hooks for the headers on REGISTER, INVITE and the 200
  - out-of-dialog NOTIFY in `requestMiddleware`: `check-sync`/`resync` runs provisioning
    again, then restarts the phone if the model reboots
  - intercom auto-answer
  - a **subscription manager** for `dialog` (RFC 4235, BLF), `presence` and
    `message-summary` (RFC 3842, MWI), including RFC 4662 resource lists. Neither sipgo nor
    diago has SUBSCRIBE dialogs, so we build them on sipgo client transactions, with
    refresh, 481 recovery and a deadline on every step
  - `Key{Kind: line|blf|speeddial|park|dnd|…, Value, Label, Lamp}` in `State`
- **UI:**
  - the normal phone card with a model badge and the MAC
  - a key panel: line and DSS keys with lamp states (idle, ringing, busy, held), and
    expansion modules as pages that you can press
  - a *Model* section in the gear panel: model, MAC, expansion modules, **Manual /
    Provisioned**; for manual, the line and key assignments
  - a *Provisioning* section in the gear panel: mode, URL or DHCP fields, **Fetch now**, **Import file**, overrides, the
    last result, the file list (view the raw file), and warnings
  - an "Add phone" choice for the model
- **Scenarios:**
  - inline phones can name a `model` and `mac`, and either `keys` (manual) or
    `provisioning`
  - new steps: `provision`, `press_key`, `expect_provisioned`, `expect_key: {key, lamp}`,
    `expect_mwi`, `expect_subscription`, `expect_auto_answer`

#### 6.4 Lab

**Decision (2026-12-20):** many features, low overhead. **No FreePBX and no FusionPBX**:
not in the lab, not as an option. Provisioning files are **written by hand** as templates,
which is less "friendly" than a GUI endpoint manager but simpler, exact and reviewable in
git. (No commercial Endpoint Manager is available anyway, and OSS Endpoint Manager is
unmaintained and broken on FreePBX 17.) So the lab uses **one PBX-neutral provisioning
service of our own, plus each PBX's built-in tools**. That covers every model
in §6.1 on both Asterisk and FreeSWITCH, runs in CI, and needs no license.

Provisioning files hardly depend on the PBX: they name a server, a port, a transport and
the accounts. The lab already has the same extensions (1001–1008) on both PBXs. So each
model is rendered twice, once per PBX, from the same template:

```
lab/provd/devices.yaml     model × PBX → MAC, accounts per line, BLF/speed-dial/expansion keys
lab/provd/templates/       one template per model (Cisco .cnf, SPA XML, Aastra, Grandstream,
                           Panasonic, Polycom, VTech, Yealink): written by us from the admin guides
        ↓ provd renders them for the lab host and serves them
TFTP :6969 · HTTP :8780 · HTTPS :8781 (optional client cert) · FTP :2121 · DHCP (isolated network only)
(:69/:8088/:8089 were the first plan; 8088/8089 are Asterisk's WS/WSS, and 69 needs root on the host)
```

- **`provd`** is a small Go program in `lab/provd/`, with its own `go.mod`, so it isn't part
  of the app or its dependencies. Why our own instead of dnsmasq + nginx + vsftpd:
  - one container, one config
  - every request is logged with its file name and whether it was found, and the tests read
    that log over HTTP (`/_log`). So a lab test can check that the phone asked for
    `SIPDefault.cnf` and then `SIP<MAC>.cnf`, not only that it got configured
  - protocol options can be switched per test (auth on/off, case of the MAC in file names,
    a missing file, a broken file)
  - its libraries: `pin/tftp` (MIT) and `insomniacslk/dhcp` server4 (BSD-3); FTP is a small
    hand-written server (passive mode, RETR/SIZE) rather than a library
- **Templates are ours, written by hand** from the vendors' admin guides and example files:
  short, commented, one per model, with only the settings the tests need. The
  same rendered files are the **golden test files** for the parsers' unit tests, so unit
  tests and lab tests use the same data.
- **DHCP** runs as a second `provd` instance on an `internal: true` Docker network, never on
  the host network. It answers by vendor class (option 60), with options 66, 150, 160 and 43
  per model. The lab DHCP tests run `svst-cli` in a container on that network (§6.2).
- **Asterisk:**
  - `hint`s on the lab extensions (BLF), plus `presence`
  - `app_voicemail` boxes for MWI
  - a paging/intercom extension (`Alert-Info` and `Call-Info` answer-after)
  - `pjsip_notify.conf` for check-sync (`pjsip send notify <type> endpoint <ext>`; the
    sample file has `aastra-check-cfg`, `polycom-check-cfg`, `sipura-check-cfg`,
    `linksys-cold-restart`, `cisco-check-cfg`; we add entries for Yealink, Grandstream,
    Panasonic and VTech)
  - `res_phoneprov` + `res_pjsip_phoneprov_provider`, now `noload`: Asterisk only ships a
    Polycom profile. We test that one as is (our IP 331 against Asterisk's own provisioning)
    and can add profiles for the others
- **FreeSWITCH:**
  - `manage-presence` on (it's `false` now) for BLF and presence
  - `mod_voicemail` for MWI
  - an intercom extension
  - check-sync through `sofia profile internal check_sync <user>@<domain>`
- **Not in the lab, by decision:** FreePBX (with or without Endpoint Manager) and FusionPBX.
  Users who run them point an emulated phone at their own server (Fixed URL), or import the
  files they generate.

Coverage this gives, for each of the 8 model families (Cisco 7940/7960, SPA504G, Aastra
6730i/6731i, GXP2120, KX-HDV230, IP 331, the VSP desk phones, T28P) × both PBXs:

| What | Covered by |
|---|---|
| Discovery (DHCP 66/150/160/43, vendor class) | `provd` DHCP on the isolated network |
| Fetch over each protocol the model supports | `provd` TFTP/HTTP/HTTPS/FTP |
| File names, order, MAC case, fallbacks | `provd` request log |
| Parsing, warnings | golden files (unit) + the same files in the lab |
| A PBX's own provisioning | Asterisk res_phoneprov (Polycom) |
| Registration and calls with the model's headers | Asterisk + FreeSWITCH |
| Check-sync | `pjsip send notify` / `sofia … check_sync` |
| BLF, presence, MWI, intercom | hints, voicemail, paging extension on both PBXs |
| Expansion-module keys | keys in `devices.yaml` → templates → BLF on both PBXs |

#### 6.5 Steps

- [x] **6a Research and fixtures:** fill in §6.1 from the admin guides; collect the vendors' example files and admin-guide parameter lists. No real phones, so User-Agent and header habits come from the manuals and public captures, marked *from docs* in the catalog
- [x] **6b Models + manual setup:** the catalog, `model`/`mac`/`setup`/`keys` in the config, the gear panel *Model* section, catalog-driven headers, check-sync (re-register/restart), intercom auto-answer. Lab: intercom extensions and check-sync (`pjsip_notify.conf`, `sofia … check_sync`) on both PBXs. Lab tests that the PBX sees the right User-Agent and headers per model
- [x] **6c Keys:** subscription manager (BLF, presence, MWI, resource lists), line and DSS keys, expansion modules, key panel UI, scenario steps (`press_key`, `expect_key`, `expect_mwi`, …). Lab: hints/presence and voicemail on Asterisk, `manage-presence` and `mod_voicemail` on FreeSWITCH. Lab tests against both PBXs
- [x] **6d Lab provisioning:** `lab/provd` (TFTP/HTTP/HTTPS/FTP, request log), templates + `devices.yaml` for every model × both PBXs (these are also the golden files), Asterisk res_phoneprov on
- [x] **6e Provisioning engine:** fetchers, macros, parsers, warnings, provisioning log; Fixed URL + Simulated + Host lease modes, file import, overrides, "Copy to manual"; gear panel *Provisioning* section; check-sync fetches again; `svst-cli provision` for a validate-only report. Unit tests on fixtures; lab tests against `provd` and Asterisk's res_phoneprov
- [x] **6f DHCP:** lab mode (isolated network, container client), then the INFORM probe with its opt-in and privilege checks. Lab tests only; no unit test touches a real interface
- [x] **6g Docs:** user guide (models, manual vs provisioned setup, provisioning modes, the DHCP safety notes), developer guide (adding a model), scenario format

Phase 6 shipped in v1.1.0-beta.1. Where it differs from the plan above: provd's ports (see
§6.4); Asterisk res_phoneprov needs an endpoint with a fixed transport, so the lab has a
UDP-only extension 1009 for it; the DHCPINFORM probe is Linux-only (raw packet sockets,
so the OS's DHCP client keeps port 68) and rate-limited to one per 30 s per interface;
lab DHCP also refuses interfaces with a default route.

#### 6.6 Open questions and risks

- **Accuracy without hardware.** The catalog is only as good as its sources. Captures from real phones would help most. Mark each catalog field as *verified* or *from docs*.
- **Vendor device certificates.** Some PBXs/endpoint managers trust only the vendor's factory certificate for HTTPS provisioning (Polycom, Yealink, Cisco). We can't have those. Such setups will fail by design; the warning should say so.
- **Encrypted files** (Yealink AES, Aastra `.tuz`, Grandstream legacy binary): support the ones with published, keyed formats; report the others as "encrypted, not supported".
- **Grandstream and VTech key layouts** and the 7914-on-SIP-firmware question are unconfirmed.
- **Templates written from the manuals** may differ from what endpoint managers (FreePBX EPM, FusionPBX, 3CX) really produce. The parsers must therefore be lenient: unknown settings are warnings, not errors. If someone shares real endpoint-manager output for one of these models later, add it as a golden file.
- **Trademarks:** use model names only to describe compatibility ("behaves like a Yealink SIP-T28P"), with no logos or faceplates. Add a note to the README.

### Phase 7: Developer helpers (planned 2026-12-20, target v1.2.0-beta.1)

Two things for people who build PBX setups, not only test phones against them:

1. **Trunks between the lab PBXs.** Asterisk and FreeSWITCH connected by SIP trunks over
   each transport, with dial plans that route between them. This tests calls that cross a
   PBX-to-PBX hop: transcoding, SRTP on one side and RTP on the other, DTMF, transfers.
2. **The PBXs' control APIs.** Asterisk AMI and ARI, and the FreeSWITCH event socket
   (ESL), reachable from outside the containers, plus a **PBX console** panel in the app
   to send commands and watch events next to the phones.

#### 7.1 Trunks and routing

Both PBXs use host networking on one IP, so a trunk can't be identified by source IP
alone (the phones come from the same address). Trunks therefore authenticate:

- **FreeSWITCH → Asterisk:** gateways on a separate FreeSWITCH SIP profile, `trunks`
  (5092 UDP/TCP, 5093 TLS), **register** to Asterisk as `fs-trunk-<t>` with a password;
  Asterisk has one endpoint per transport. The `internal` profile the phones use is not
  touched, so trunk settings can't change the phone tests.
- **Asterisk → FreeSWITCH:** Asterisk sends to the `trunks` profile with `outbound_auth`
  as FreeSWITCH users `ast-trunk-<t>`. Calls arrive in the `trunks` dial plan context, never
  in the phones' `default` context.
- A trunk header (`X-Lab-Trunk: udp|tcp|tls|srtp`) is added on each hop and logged, so a test can
  tell which trunk carried a call.

| Trunk `<t>` | Transport | Media | Asterisk side | FreeSWITCH side |
|---|---|---|---|---|
| `udp` | UDP | RTP | 5060 → 5092 | 5092 → 5060 |
| `tcp` | TCP | RTP | 5060 → 5092 | 5092 → 5060 |
| `tls` | TLS | SRTP (SDES) | 5061 → 5093 | 5093 → 5061 |
| `g729` | UDP | RTP, G.729 only | forces transcoding on both PBXs | |

Routing (the same on both PBXs, so a scenario can be mirrored):

| Dial | Route |
|---|---|
| `6<n>100x` | to the other PBX's `100x` over trunk `n`: 1 UDP, 2 TCP, 3 TLS+SRTP, 4 G.729 |
| `69196` … `69199` | the other PBX's echo, tone, DTMF readback, hold music (over UDP) |
| `7100x` | a two-hop loop: to the other PBX, and back to this PBX's `100x` (two trunk hops, for latency and re-INVITE tests) |

Things to test with it (scenarios `lab-trunks.yaml`): a call per trunk with the audio
check both ways; codec change mid-call across the hop; DTMF (RFC 4733 and INFO) across
the hop; blind and attended transfer of a cross-PBX call; hold and resume; BLF on the
other PBX's extension (presence doesn't cross trunks: document it, don't fake it).

#### 7.2 PBX APIs in the lab

| API | Now | Phase 7 |
|---|---|---|
| Asterisk AMI | 127.0.0.1:5038, user `lab` / `lab-ami` | `LAB_BIND_IP:5038`, the same user, plus a read-only user `lab-ro` |
| Asterisk ARI | off | `res_ari*` + `res_stasis*` on, `ari.conf` user `lab` / `lab-ari`, on the existing HTTP server (8088, `/ari`), a `lab-ari` Stasis app and an extension (`9190`) that sends calls into it |
| FreeSWITCH ESL | 127.0.0.1:8021, password `ClueCon` | `LAB_BIND_IP:8021`, ACL for the lab network |

These are lab passwords. When `LAB_BIND_IP` isn't loopback, `docs/lab.md` warns that
anyone who can reach the host can control the PBXs.

#### 7.3 PBX console in the app

- **Config:** a new `[[pbx]]` list in `config.toml`: name, kind (`ami`, `ari`, `esl`), host,
  port, user, TLS. Passwords in the keychain like accounts. Lab presets (`lab-ast-ami`,
  `lab-ast-ari`, `lab-fs-esl`) with their passwords in memory, read-only like the other presets.
- **Clients** in a new `internal/pbxapi` (no new dependencies if possible):
  - AMI: TCP, `Action:` blocks, responses matched by `ActionID`, events as maps
  - ESL: TCP, `auth`, `api`/`bgapi`, `event plain ALL` (or a filter)
  - ARI: REST (`net/http`) plus the events WebSocket (`gobwas/ws`, already in the module
    graph through diago)
- **Panel** (a drawer like the SIP log, opened from the top bar): pick a connection,
  connect, a command line with history and completions for common commands (AMI, ESL),
  the response, and a live event list with a filter, pause and export to text.
- **Read-only by default:** a connection starts read-only (AMI: only actions that read;
  ESL: `api` commands on an allow list such as `show`, `status`, `sofia status`; ARI:
  GET only) with a per-connection **Allow changes** switch. The lab presets have it on.
- **ARI: built-in views, no raw console (for now):** channels, bridges and endpoints as
  live tables, updated from the ARI events WebSocket, with a few actions on a row
  (hang up a channel, when changes are allowed). Presets for
  the commands the lab docs mention: `pjsip show contacts`, check-sync per model, MWI,
  `core show channels`, `sofia status`, originate a call to a phone.
- **Linking to phones:** events that name a channel or a call ID link to the phone card and
  its SIP log entry when one of our phones is on that call.
- **Scenarios** (optional, cheap once the clients exist): a `pbx` target with `ami`,
  `esl` and `ari` actions and an `expect_pbx_event` check, so scenarios can trigger
  check-sync and MWI or originate calls without shelling out.

#### 7.4 Steps

- [x] **7a Trunks:** pjsip trunk endpoints and registrations, the FreeSWITCH `trunks` profile (5092/5093) and gateways, the `trunks` contexts, `6<n>`/`7` routing on both PBXs; `make -C lab smoke` checks that the trunks are registered; lab tests and `scenarios/lab-trunks.yaml` (call per trunk, codec change, DTMF, transfers)
- [x] **7b Lab APIs:** bind AMI/ESL on `LAB_BIND_IP`, enable ARI with a Stasis test app, a read-only AMI user; `make -C lab status` shows them; docs/lab.md section with examples (`curl` for ARI, `nc`/`fs_cli` for AMI/ESL)
- [x] **7c `internal/pbxapi`:** AMI, ESL and ARI clients; unit tests against in-process fake servers; lab tests against both PBXs
- [x] **7d Config + service:** `[[pbx]]` connections, keychain passwords, lab presets, Manager methods (connect, command, events as Wails events), bindings
- [x] **7e PBX console panel:** UI, command presets, event filter, read-only switch, ARI views (channels, bridges, endpoints), phone/call links; UI test
- [x] **7f Scenario steps:** `pbx_command` and `expect_pbx_event` (global steps naming a console connection), `scenarios/lab-pbx.yaml`; the emulated-phone lab test sends its FreeSWITCH events through `internal/pbxapi`
- [x] **7g Docs + release:** user guide (PBX console), lab guide (trunks, APIs), developer guide; tag `v1.2.0-beta.1`

#### 7.5 Decisions (2026-12-20)

- FreeSWITCH trunks get their own SIP profile, `trunks` (5092/5093): it keeps trunk
  calls and settings away from the phones' `internal` profile and its tests.
- The console is read-only by default, with a per-connection switch (on for the lab presets).
- ARI gets built-in views (channels, bridges, endpoints), not a raw REST console, for now.

Phase 7 shipped in v1.2.0-beta.1. Where it differs from the plan above: the lab presets
start read-only too (the switch lasts until the app quits; saved connections keep it);
besides the built-in views, ARI also takes `METHOD /path` commands on the console's
command line (read-only: `GET` only), which `pbx_command` uses; the scenario steps are
global (`pbx_command`, `expect_pbx_event`, naming a connection) rather than
`pbx.ami`/`pbx.esl`/`pbx.ari` targets. Found on the way: Asterisk 24 can leave a Stasis
app stuck if the events WebSocket closes while it is writing (the client closes in a
quiet moment); FreeSWITCH's core DB (`show channels`, registrations) lags, hence
`pbx_command … within`; subscription NOTIFYs are now applied in CSeq order.

### Phase 8: Code / DX enhancement (planned 2026-12-20, target v1.2.0-beta.2)

No new features: make the code easier to read, safer and faster, and change how it gets
onto `main`.

1. **Comments** so people new to Go or TypeScript can follow the code.
2. **Bugs and security issues:** found with tools, fuzzing and a review.
3. **Optimizations:** profile the usual workloads and fix what is hot.
4. **Protect `main`:** every change goes through a pull request with green CI.

Where things stand (2026-12-20): about 19,000 lines of Go (not counting tests), with about
1,050 comment lines; every `internal/` package has a package doc, the `cmd/` programs
don't. About 2,500 lines of TS/TSX with 39 comment lines. `go vet` is the only static
analysis. `main` has no protection.

#### 8.1 Protecting `main`

A repository ruleset on `main`:
- changes come through a pull request; no approval required (a solo maintainer can't
  approve their own PR)
- required status checks: `build (ubuntu-24.04)`, `build (macos-15)`,
  `build (windows-2022)`, `lab`; the branch must be up to date before merging
- no force-pushes, no deletion
- bypass: the repository admin (the owner), for emergencies

Done 2026-12-20: ruleset "Protect main" (admins bypass), merged branches are deleted,
PRs get an "Update branch" button. From then on work happens on branches (`phase8/<step>`, `fix/<what>`), each a PR that the
owner merges. CI already runs on pull requests (`ci.yml`): check that it does for PRs
from branches of this repository. Tags (`v*`) and `release.yml` are unchanged.
CONTRIBUTING.md says how to send a PR.

#### 8.2 Comments

- **Every package, file and exported identifier** gets a doc comment that says what it is
  for, not what its name already says. Add package docs to `cmd/svst`, `cmd/svst-cli`,
  `cmd/svst-probe` and `lab/provd`.
- **"Why" comments** on the code a newcomer would trip over: goroutines and their
  lifetimes (who stops them, what they wait on), locks and what they guard, channels that
  close, the diago/sipgo/Asterisk/FreeSWITCH quirks (link the CLAUDE.md gotcha), timeouts.
- **Frontend:** a header comment on each `src/` file and component, the state each
  component keeps, how Wails events and bindings reach it.
- **Not** line-by-line explanations of the language: a **"Reading this code"** section in
  the developer guide covers the Go and TypeScript idioms the code uses (goroutines,
  channels and `select`, `context` cancellation, `defer`, interfaces and embedding, error
  wrapping; Preact components, hooks, `useEffect` cleanups), with pointers into the code
  where each shows up.
- Check with `go doc` that every package reads as a whole; a test fails when an exported
  identifier in `internal/` has no doc comment (small, in `make test`).

#### 8.3 Bugs and security

**Tools** (pinned versions, permissive licenses, `make lint` and a CI step):
- `govulncheck` (Go team, BSD-3): known vulnerabilities in the code paths we use.
- `staticcheck` (MIT): bugs and dead code. Fix what it finds; any suppression gets a
  comment saying why.
- `bun x tsc --noEmit` already runs; add `noUnusedLocals`/`noUnusedParameters` if they
  turn up nothing alarming.

**Fuzz tests** (Go native fuzzing, short runs in `make test`, longer ones by hand) for
everything that parses what a PBX or a file sends us: dialog-info, PIDF, message-summary
and multipart NOTIFY bodies; provisioning file parsers for each model; AMI blocks, ESL
events, ARI JSON; `CheckReadOnly` (no input that it allows may be a write: e.g. several
`Action:` lines, CLI commands with `;` or newlines); the scenario parser and `${…}`
expansion.

**Review**, with findings fixed or written down:
- **Secrets:** passwords only in the keychain or memory; never in logs, SIP log exports,
  reports, scenario artifacts or error messages (check `Authorization` headers in pcap and
  text exports).
- **TLS:** where `Insecure` can be set and that the UI shows it; CA/cert file loading.
- **Files:** paths from scenario files, `file://` provisioning, `-file` in svst-cli, saving
  scenario files (no writing outside the config folder), report and export paths.
- **Network:** server mode (`-tags server`) binds where, with what access; provd and the
  lab only on `LAB_BIND_IP`; the DHCP safety rules still hold (test it).
- **PBX console:** read-only rules (with the fuzz test above), ARI/AMI credentials over
  plain HTTP/TCP: warn in the UI when a non-lab connection has no TLS.
- **Concurrency:** `go test -race` over the whole lab suite (it already runs), plus a
  look at every goroutine that outlives a call or phone (the Phase 7 fixes found two).
- **Dependencies:** `go list -m -u all`; update what is safe (not pion/ice past diago's,
  no pion/webrtc v4), `make notices`.

#### 8.4 Optimizations

No numeric target: profile the usual workloads and fix what stands out.
- Workloads: the example scenarios (`make scenarios`), 16 phones in calls at once with
  the beacon check, the PBX console with a busy event stream, the UI with 16 cards.
- Tools: `pprof` (CPU, heap, goroutines; an opt-in `SVST_PPROF=localhost:6060` in the app
  and svst-cli), Go benchmarks for the hot paths found (beacon/DTMF detection, codecs,
  resampler, SIP log), the browser's profiler for renders (a phone state update should
  re-render one card, not all).
- Record before/after numbers in the PR and in the developer guide.

#### 8.5 Steps

- [x] **8a Protect `main`:** the ruleset (8.1); check CI on a PR from a branch; CONTRIBUTING.md
- [x] **8b Tooling:** `make lint` (govulncheck, staticcheck) and the CI step; fix what they find
- [x] **8c Fuzz tests:** parsers and `CheckReadOnly`; fix what they find
- [x] **8d Security review:** the 8.3 list; fixes, and notes for what stays. Fixed: a
  provisioning server could make us read local files (chased `file://` names); digest
  responses in SIP exports (redacted); passwords in provisioning URLs shown and logged;
  exports world-readable; insecure TLS not visible (phone card, PBX console, provisioning
  note); PBX connections without TLS now warned about; provisioning HTTPS without a TLS
  minimum. Checked, fine: lab and provd listen on `LAB_BIND_IP` only; server mode is
  localhost with a Host guard; recordings, scenario saves and exports can't be steered
  elsewhere; goroutines end with their call or phone. Deps: gobwas/ws v1.6.1, pion/rtcp
  v1.2.21. What stays: `SECURITY.md` (Known limits).
- [x] **8e Comments, Go:** package/file/exported docs, "why" comments; the doc-comment test
- [x] **8f Comments, frontend + guide:** TS comments; "Reading this code" in the developer guide
- [x] **8g Profiling and optimizations:** pprof hook, benchmarks, fixes with numbers.
  Goertzel bank (detectors 2.7–3.6× faster), memoized phone cards; numbers in the
  developer guide (Performance)
- [ ] **8h Release:** full test runs, tag `v1.2.0-beta.2`

Each step is one or more PRs. 8a comes first, so everything after it goes through PRs.

#### 8.6 Decisions (2026-12-20)

- Comments explain purpose and the non-obvious "why"; the language itself is covered once,
  in the developer guide, not inline.
- Tools: govulncheck and staticcheck (not gosec), plus fuzz tests and a manual review.
- `main`: PR + all CI jobs green, no approval required, the owner can bypass.
- Optimizations: profile and fix, no numeric target.

### Phase 9: a11y checks and fixes (shipped in v1.2.0)

Planned 2026-12-20. Make the app usable by keyboard and screen reader, and readable for
people who need more contrast, larger text or less motion. Target: **WCAG 2.2 AA**.

Where things stand (2026-12-20): about 2,400 lines of TSX. 86 real `<button>`s and 75
`<label>`s, but no ARIA attributes or roles at all. 14 clickable `<div>`/`<span>`s can't
be reached by keyboard. Icon buttons are named only by `title`. Lamps, LEDs and
registration badges show state by color alone. Nothing announces an incoming call, a
registration change or a test result. Only a dark theme; sizes in `px`; no
`prefers-reduced-motion`. The UI test (Playwright, headless Chromium) covers 21 checks.

#### 9.1 Checks
- **axe-core in the UI test** (MPL-2.0, test-only dev dependency, not shipped; check it
  against the no-GPL rule and add it to `THIRD_PARTY_NOTICES` only if bundled, which it
  isn't). Run it on every screen the UI test visits (main, phone card in a call, gear
  panel and its tabs, scenarios, PBX console, emulated phone keys, dialogs), in both
  themes. Any violation at the WCAG 2.2 A/AA tags fails the UI test, so CI.
  An exception needs a comment saying why.
- **Keyboard checks in the UI test:** reach and use the main controls with Tab, Enter,
  Space and Escape only (dial and answer, hang up, open and close the gear panel, run a
  scenario, connect a PBX console), with visible focus at each step. Dialogs and panels
  trap focus and give it back when closed.
- **Contrast:** axe covers text. Also check non-text contrast (3:1: borders, lamps, focus
  rings, LEDs) with a small script over the theme variables, for both themes.
- **Orca (Linux) by hand**, with the app built for real (WebKitGTK exposes the page over
  AT-SPI): the walkthrough in 9.5. Findings go into fixes or notes.

#### 9.2 Fixes (expected, from the survey)
- **Semantics:** clickable `div`/`span`s become `<button>`s (or get role, tabindex and
  key handlers where a button can't fit); icon buttons get `aria-label`; groups get
  headings or `aria-label` (each phone card is a region named after the phone); the
  gear panel, scenario panel and PBX console are dialogs (`role="dialog"`, labelled,
  focus trapped, Escape closes); tabs use the tab pattern; form errors are tied to
  their fields (`aria-describedby`, `aria-invalid`).
- **State not by color alone:** lamps, LEDs, registration badges and audio-check results
  also carry text or a shape (and an accessible name such as "BLF 1006: busy").
- **Announcements:** one polite live region for registration changes, call progress and
  test results; an assertive one for an incoming call. Rate-limited, so a busy
  scenario run doesn't flood the reader.
- **Focus:** a visible focus ring everywhere (`:focus-visible`, 3:1 against both
  themes); focus moves somewhere sensible when a panel opens or a phone is removed.
- **Names and language:** `lang` on the document, page titles per view, links that say
  where they go.

#### 9.3 Display options (settings, saved in the config)
- **Light theme:** follow the system (`prefers-color-scheme`), with an override (system,
  light, dark). Both themes meet the contrast checks; the theme variables in `style.css`
  become the only place colors live.
- **Reduced motion:** honor `prefers-reduced-motion`, with an override. Ringing and held
  lamps stop pulsing and show steady colors plus text. (Today's fastest pulse, 0.4 s
  alternate, is under 3 flashes a second, so 2.3.1 is met already.)
- **Text size:** a UI scale setting (100–200%). Sizes move from `px` to `rem` so that the
  scale, and browser zoom in server mode, work; the layout reflows at 200% without
  horizontal scrolling for the main view (1.4.10 at a 320-px-wide window is a stretch
  goal: the phone grid already goes to one column when narrow).
- **Keyboard shortcuts:** documented, all with a modifier, so typing in a field never
  triggers one (2.1.4). For the selected phone: answer, hang up, hold, focus the dial
  field; next/previous phone; open the gear panel; run the selected scenario. A "?"
  button lists them. Shortcuts can be turned off.

#### 9.4 Docs
User guide: an "Accessibility" section (shortcuts, display options, what a screen reader
announces). Developer guide: how the a11y checks run and the rules for new UI (real
buttons, a label for every control, no color-only state, add the screen to the axe
list). README: a line in Features. `SECURITY.md` is unaffected.

#### 9.5 Orca walkthrough (manual, recorded in the PR)
Start the app with Orca on; add a phone and register it; dial between two phones, answer
by keyboard, hear the audio-check result announced; hang up; open the gear panel and
change the codec; run a scenario and hear the result; open the PBX console, connect a lab
preset and run a command; switch theme and text size. Note what Orca reads at each step.

#### 9.6 Steps
- [x] **9a Checks first:** axe-core and keyboard checks in the UI test, run as a report
  only, to list every finding; the non-text contrast script. Baseline (2026-12-20, 17
  screens): axe color-contrast 15 elements, target-size 12, select-name 6, label 1,
  scrollable-region-focusable 1; 24 clickable elements a keyboard can't reach; no Tab
  stop without a focus ring; contrast script: `--bad` text on `--panel2` 4.35:1,
  `--line` borders 1.2–1.5:1 (needs 3:1 where a border identifies a control), 11
  colours outside the theme variables
- [x] **9b Semantics and keyboard:** buttons, labels, dialogs, tabs, focus handling.
  `Drawer`/`Modal`/`Tabs` in `ui.tsx`; focus kept in the card when a call ends
- [x] **9c State and announcements:** no color-only state; live regions (`announce.ts`,
  rate-limited `Announcer`)
- [x] **9d Themes and contrast:** theme variables, light theme, focus rings, contrast
  script passing in both themes (`--control-line` for control borders; `make test`)
- [x] **9e Motion and text size:** reduced motion; `rem` and the UI scale setting
  (`[display]` in config.toml; no sideways scroll at 200%, checked in the UI test)
- [x] **9f Keyboard shortcuts:** the shortcuts, the "?" list, the off switch (Alt+…)
- [x] **9g Gate and docs:** Orca walkthrough done by hand 2026-12-21: OK for now, issues to be raised as found.
  Result: 0 axe violations over 63 scans (both themes), 23 UI checks. axe violations now fail the UI test (CI); the Orca
  walkthrough; user and developer guide; screenshots refreshed (`make docs-shots`, both
  themes where useful)
- [x] **9h Release:** full test runs passed; tagged `v1.2.0` (a normal release, not beta.3)

Each step is a branch and a PR with green CI, as in Phase 8.

#### 9.7 Decisions (2026-12-20)
- Target WCAG 2.2 AA.
- Automated checks: axe-core in the UI test, failing CI on violations (from 9g; report
  only while the fixes land).
- Screen reader tested by hand: Orca on Linux.
- Display options: light theme, reduced motion, text size, keyboard shortcuts.

---

## 9. Risks

| Risk | Mitigation |
|---|---|
| diago doesn't fit custom codecs / WebRTC | ✅ Phase 0: it fits; we encode/decode ourselves and hand diago payloads. Fall back to sipgo + our own media layer if that changes |
| diago is young and moves fast (MPL, v0.x API churn) | Pin the version; keep diago behind our own `phone`/`media` packages; upstream our fixes |
| sipgo ↔ pion glue for WebRTC SDP is fiddly | ✅ Phase 0: diago's WebRTC stack works against both PBXs (with two fix-ups) |
| Pure-Go G.722/G.729 correctness | ITU vectors + cross-tests against PBX-side codecs; codecs are swappable behind the interface |
| Windows cgo toolchain | Static libopus in CI; pure-Go Opus fallback |
| ID beacon distorted by low-bitrate codecs | Tune symbols; fall back to a carrier-only check for that codec |
| Dependency license surprises | Checked in Phase 0; `go-licenses` in CI |

---

## 10. Open items
- PBX versions: lab runs **Asterisk 24.0.0** and **FreeSWITCH 1.11.5**. Your FreePBX install is on 20.x; set `ASTERISK_VERSION=20-current` to test against that series.
- Asterisk's `codec_opus` is a closed binary from Digium (x86_64 only). If arm64 matters (Apple Silicon Docker), use the open-source `asterisk-opus` module instead
- Exact ID beacon encoding (decide after testing against codecs)
- Pure-Go Opus fallback: none yet (a no-cgo build has no Opus). Decide whether that is acceptable or worth a decoder-only fallback
- Report upstream to diago: `RegisterTransaction.doRequest` reads a nil response when sipgo's `Client.Do` returns (nil, nil) (a transaction that ended without one; we recover, `noPanic` in `internal/phone/phone.go`); legacy `RTP/SAVPF` profile, WS remote-target pinning (outgoing and incoming), WebRTC DTMF payload type fixed at 101, WebRTC re-INVITE (hold) re-running ICE/DTLS; to sipgo: connection dial timeout
- Linux packaging: releases use the cgo build (GTK4/WebKitGTK 6); the purego build stays experimental
- Code signing: macOS Developer ID and a Windows certificate are optional secrets in `release.yml`; without them macOS builds are ad-hoc signed (Gatekeeper asks once) and Windows shows SmartScreen
- See about getting sponsorship from (OK - I know that's a bit of a reach, but might as well put it out in the universe):
  - [ ] Aastra Technologies / Mitel Networks Corporation
  - [ ] Cisco Systems, Inc.
  - [ ] Grandstream Networks
  - [ ] Polycom / HP Inc.
  - [ ] Yealink Network Technology Co., Ltd
  - [ ] Panasonic
  - [ ] Sangoma
  - [ ] SignalWire