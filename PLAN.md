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
- Report upstream to diago: legacy `RTP/SAVPF` profile, WS remote-target pinning (outgoing and incoming), WebRTC DTMF payload type fixed at 101, WebRTC re-INVITE (hold) re-running ICE/DTLS; to sipgo: connection dial timeout
- Linux packaging: releases use the cgo build (GTK4/WebKitGTK 6); the purego build stays experimental
- Code signing: macOS Developer ID and a Windows certificate are optional secrets in `release.yml`; without them macOS builds are ad-hoc signed (Gatekeeper asks once) and Windows shows SmartScreen
