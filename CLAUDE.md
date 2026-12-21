# Super VoIP SIP Tester (svst)

Cross-platform SIP/VoIP test app: a configurable number of softphones, each with its own
connection profile (UDP/TCP/TLS/WS/WSS; RTP, SDES-SRTP, WebRTC), with automatic two-way
audio checks. See `PLAN.md` for the design and roadmap.

## Stack
- Go (module `github.com/EllisGL/super-voip-sip-tester`). SIP: `emiago/sipgo`. Dialogs + media (RTP, SRTP, DTLS, ICE): `emiago/diago`.
  pion/webrtc is **not** used: diago has its own WebRTC stack on pion/ice + pion/dtls.
- UI: Wails v3 (services + typed events), frontend Preact + TypeScript built with Bun (`bun install`, `bun run build`; no npm/vite).
  Bindings in `frontend/bindings` are generated (`make bindings`): don't edit them.
- Codecs live in `internal/codec` behind one interface: G.711 (zaf/g711), G.722 (gotranspile/g722),
  G.729A (hunydev/g729, pure Go), Opus (libopus via cgo, `gopkg.in/hraban/opus.v2`; build tag `noopus` or
  CGO_ENABLED=0 disables it).
- License: BSD-3-Clause (`LICENSE`, © EllisGL). Never add GPL dependencies (bcg729 is ruled out).
  After changing dependencies, run `scripts/gen-notices.sh` to regenerate `THIRD_PARTY_NOTICES`.
- Don't add pion/webrtc v4 or bump pion/ice past what diago requires: it breaks the build.

## Layout
- `cmd/svst/`: the Wails app; `service.go` is the UI API (thin wrapper over `internal/app.Manager`).
- `cmd/svst-cli/`: headless scenario runner (`run`, `check`, `actions`, `provision`), JUnit/HTML reports. Works on a temp copy of the config.
- `cmd/svst-probe/`: Phase 0 probe (register + call matrix against the lab). Exploratory, not the app.
- `internal/app`: Manager (config store + phones, emits `phone:state` / `config` events).
- `internal/phone`: one SIP phone (registration, lines, calls, media, beacon audio check, DTMF, RTCP, timing); emulated desk phones in `emulation.go`, `subs.go`, `events.go`.
- `internal/models`: emulated desk phone catalog (Phase 6). `internal/provision`: fetch/parse/interpret provisioning files, DHCP discovery; golden files in `testdata/` come from `make -C lab provd-golden`. `internal/app/provision.go` wires it to provisioned slots.
- `internal/app/verdict.go`: cross-phone Tx verdicts ("heard by Phone N") and peers, added to states before they're emitted.
- `internal/config`: TOML store + keychain secrets + lab presets. Passwords never go in TOML.
- `internal/sipdns`: RFC 3263 NAPTR/SRV/A lookups (miekg/dns), with `dnstest` for an in-process DNS server in tests. `internal/phone/route.go` turns it into direct/dns/proxy routing.
- `internal/scenario`: YAML scenario parser (`scenario.go`, action specs), engine (`run.go`, talks to a `Host`), reports. `internal/app/scenario.go` is the Host on the Manager (inline phones, cleanup). Format: `scenarios/README.md`.
- `scenarios/`: lab example scenarios, embedded in the app (`scenarios.FS`).
- `internal/codec`, `internal/tone`: reusable codec, ID beacon and DTMF tone code (unit tested).
- `internal/audio`: real audio (WAV I/O, resampler, sources, recorder; malgo devices in `device.go`, cgo, with a no-cgo/`noaudio` stub). Per-phone settings are `config.Audio` (`[phones.audio]`); `internal/phone/lineaudio.go` opens them per call.
- `internal/pbxapi`: AMI, ARI and event-socket clients + read-only rules; `internal/app/pbx.go` is the PBX console (sessions, events linked to phones, `[[pbx]]` connections in `internal/config/pbx.go`, lab presets read-only by default); UI in `frontend/src/pbx.tsx`; scenario steps `pbx_command` / `expect_pbx_event`.
- `internal/profiling`: `SVST_PPROF` (loopback only) serves pprof in the app and svst-cli. `internal/doccheck`: the test that every exported identifier in `internal/` has a doc comment.
- `internal/quality`: E-model MOS. `internal/siplog`: per-phone SIP log (routes sipgo's global tracer), pcap/text export.
- `frontend/`: `src/` (main, phone card, gear panel; `ui.tsx` Drawer/Modal/Tabs/announcer, `display.tsx` theme/motion/text size/shortcuts, `announce.ts` screen-reader news), `bindings/` (generated), `dist/` (build output, embedded). Accessibility rules for new UI: developer guide; the UI test fails on axe violations, `make test` on theme contrast.
- `lab/`: Docker Compose Asterisk + FreeSWITCH test lab and reference clients. See `lab/README.md`. `lab/provd/` is the provisioning server (own Go module; TFTP 6969, HTTP 8780, HTTPS 8781, FTP 2121; lab DHCP on the isolated `svst-labdhcp` network).
- `build/`: icons (`appicon.svg`, rendered by `make icons`), nfpm config, macOS Info.plist/entitlements, NSIS installer. `scripts/package-*.sh` use them.
- Docs: `README.md`, `docs/user-guide.md` (screenshots from `make docs-shots`), `docs/developer-guide.md`, `docs/lab.md`, `CONTRIBUTING.md`; project page in `site/` (`pages.yml`).

## Commands
- `make` (cgo: needs `libgtk-4-dev libwebkitgtk-6.0-dev`) or `make PUREGO=1` (no cgo, no Opus): builds `bin/svst`
- `make fuzz` (FUZZTIME per target): Go fuzz targets over everything that reads peer/PBX/file input; failing inputs in `testdata/fuzz/` are seeds, commit them.
- `make lint`: govulncheck + staticcheck (pinned, `go run`), also over `lab/provd`; CI runs it.
- `make test` (Go tests, vet, gofmt, tsc, `bun test`, scenario validation; add `PUREGO=1` without the GTK headers), `make lab-test` (engine + manager + example scenarios against the lab, `-race`)
- `make cli` → `bin/svst-cli`; `make scenarios` runs `scenarios/` against the lab, reports in `bin/reports/`
- CI: `.github/workflows/ci.yml` (3-OS build + lab job), `release.yml` (tags `v*`, draft release)
- `make notices`: regenerate `THIRD_PARTY_NOTICES` (also update `third_party/preact.txt` when Preact changes)
- `make -C lab up` / `make -C lab down`: start/stop the PBXs (host networking, `LAB_BIND_IP`, default 127.0.0.1)
- `make -C lab probe ARGS="-pbx asterisk -filter webrtc -v"`: our stack against the lab
- `make -C lab test`: every lab check (reference clients + probe + `dhcptest`)
- `make -C lab dhcptest`: emulated phones' DHCP discovery, in a container on the isolated lab network
- `make package-linux` / `package-macos` / `package-windows`: installers in `bin/dist/` (each on its own OS; `release.yml` on tags `v*`)
- `make docs-shots`: UI test, then copy the README screenshots to `docs/screenshots/`
- `make social-preview`: render `build/social-preview.svg` to `site/social-preview.png` (GitHub social preview, site og:image)

## Gotchas (found in Phases 0–2, details in PLAN.md §8)
- Asterisk matches endpoints by From user, FreeSWITCH by auth user.
- FreeSWITCH: legacy `RTP/SAVPF` in WebRTC SDP; Contact on WS calls points at its UDP port; stock mod_g729 can't transcode (the lab uses mod_bcg729, which can).
- sipgo has no dial timeout: always use our own deadlines.
- When you run the probe in the background, kill the built binary, not only `go run`.
- diago's WebRTC DTMF uses payload type 101 regardless of negotiation: use our own reader/writer (`internal/phone/media.go`).
- diago answers INFO with 406: our `infoMiddleware` must see it first. Stock FreeSWITCH ignores INFO DTMF; Asterisk turns it into RFC 4733.
- sipgo's tracer is process-global: only `siplog.Install()` sets it; register each phone with the Router.
- WebRTC hold (re-INVITE) is broken in diago: Hold returns `ErrHoldWebRTC`.
- sipgo's `Client.Do` can return (nil, nil) when a transaction ends without a response; diago's register transaction then panics on the nil response. Call it through `noPanic` (`internal/phone/phone.go`).
- Stop a phone's registration loop before unregistering (diago's RegisterTransaction isn't concurrency-safe).
- IPv6: sipgo doesn't bracket hosts in `Destination`; always build URI hosts with `uriHost()`.
- Early media: don't call diago's `DialogClientSession.WaitAnswer` on a running media session (race); wait on the embedded sipgo dialog.
- diago has no UPDATE and no headers on its 200: `requestMiddleware` (`internal/phone/calls.go`) answers UPDATE and counts session refreshes.
- diago's `OnRefer` closes the dialog when the callback returns: keep the callback blocked for the call.
- diago/pion drop TURN credentials: only unauthenticated TURN works.
- FreeSWITCH IPv6 calls need `enable-soa=false` on `internal-ipv6` and the no-DNS `lab/freeswitch/resolv.conf` (lab/README.md). Bind-mounted single files keep the old inode: after `sed -i`, recreate the container.
- FreeSWITCH loses bridged audio after a second sample-rate-changing re-INVITE: switch between 8 kHz codecs there.
- Audio checks must require `Audio.Status == "tone"`: `HearIndex` keeps the last beacon decoded.
- Real audio: tests must not need a sound card; use `SVST_AUDIO_BACKEND=null` (miniaudio's null backend). A non-beacon source makes Tx "off".
- Builds use the `nolibopusfile` tag (Makefile `GOTAGS`): only libopus is linked.
- DHCP safety: never send DISCOVER/REQUEST/DECLINE/RELEASE on a host interface. Lab DHCP only on `LabDHCPSubnet`; INFORM is opt-in, one packet. No unit test sends DHCP.
- Asterisk shows a contact's User-Agent only in `pjsip show contact`; its MWI needs `mailboxes` on the AOR; `res_pjsip_phoneprov_provider` needs an endpoint with a fixed transport.
- FreeSWITCH presence NOTIFY bodies are ISO-8859-1: decode with a charset reader. Its check-sync is a reboot.
- Asterisk 24 ARI: closing the events WebSocket while Asterisk is still writing events (or with a reset) can leave the Stasis app stuck: every later connection to it hangs until Asterisk restarts. `pbxapi` closes in a quiet moment with a close frame; tests wait for StasisEnd first. Don't probe ARI with curl.
- gobwas/ws `Dial` can return frames read with the handshake in its `bufio.Reader`: read it before the conn (`pbxapi/ari.go`), or ARI's first event is lost.
- FreeSWITCH's `show channels`/`show calls` come from its core DB, written asynchronously: right after CHANNEL_ANSWER the call may not be listed yet.
- Lab trunks (Phase 7): FreeSWITCH profile `trunks` (5092/5093) registers gateways `ast-<t>` to Asterisk endpoints `fs-<t>`; Asterisk dials `PJSIP/<num>@fs-<t>` (the registered contact) and authenticates as FS user `ast-<t>` (`user_context` trunks). A pre-dial handler variable needs the `_` prefix to reach the callee channel.
