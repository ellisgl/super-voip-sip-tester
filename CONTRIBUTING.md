# Contributing

Thanks for helping. This file covers setting up, the code layout, the tests and the rules
for changes. The [developer guide](docs/developer-guide.md) explains the architecture, the
audio check and common changes (UI actions, scenario steps, codecs).
[`PLAN.md`](PLAN.md) has the design, the roadmap and what each phase found about the SIP
stacks and PBXs.

## Setup

- **Go:** the version in `go.mod`.
- **[Bun](https://bun.sh):** builds the frontend. This repository uses Bun only; npm and
  Vite are not used.
- **wails3:** `go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`
- **A C compiler and libopus** (cgo):
  - Ubuntu/Debian: `sudo apt install build-essential pkg-config libopus-dev libgtk-4-dev libwebkitgtk-6.0-dev`
  - macOS: `brew install opus pkg-config`
  - Windows: MSYS2 UCRT64 with `mingw-w64-ucrt-x86_64-{gcc,pkgconf,opus}` (see `.github/workflows/ci.yml`)
- **Docker:** for the test lab (Linux, host networking).

```bash
make            # bindings, frontend, bin/svst and bin/svst-cli
make run        # build and start the app (ARGS="-debug" for SIP/media logs)
make PUREGO=1   # no cgo: no Opus, no audio devices (experimental Wails backend)
```

## Layout

| Path | What |
|---|---|
| `cmd/svst/` | The desktop app (Wails v3). `service.go`, `scenarios.go` and `audio.go` are the UI API, thin wrappers over `internal/app` |
| `cmd/svst-cli/` | Headless scenario runner |
| `cmd/svst-probe/` | Phase 0 probe against the lab (exploratory) |
| `internal/app` | Manager: the config store and the phones; emits `phone:state`, `config` and `pbx` events; cross-phone audio verdicts (`verdict.go`); scenario host; PBX console sessions; provisioned phones |
| `internal/phone` | One SIP phone: registration, lines, calls, media, beacon check, DTMF, RTCP, transfers; emulated desk phones |
| `internal/models`, `internal/provision` | The emulated desk phone catalog; fetching, parsing and interpreting provisioning files, DHCP discovery |
| `internal/pbxapi` | Asterisk AMI and ARI and FreeSWITCH event socket clients, read-only rules |
| `internal/audio` | Real audio: WAV I/O, resampling, sources, recorder, malgo devices (`device.go`, cgo) and a stub (`device_stub.go`) |
| `internal/codec`, `internal/tone` | Codecs behind one interface; the ID beacon and DTMF tones |
| `internal/config` | TOML store, keychain secrets, lab presets |
| `internal/scenario` | YAML scenario parser, engine and reports |
| `internal/sipdns`, `internal/siplog`, `internal/quality` | RFC 3263 lookups, SIP log + pcap, E-model MOS |
| `internal/profiling`, `internal/doccheck` | `SVST_PPROF` profiling; the test that every exported identifier has a doc comment |
| `frontend/src/` | Preact + TypeScript UI. `frontend/bindings/` is generated (`make bindings`): don't edit it |
| `scenarios/` | Example scenarios, embedded in the app |
| `lab/` | Docker Compose Asterisk + FreeSWITCH test lab and provisioning server (development only, not shipped) |
| `build/` | Icons and packaging (nfpm, Info.plist, NSIS) |
| `scripts/` | Packaging, notices, icons, UI test |

## Tests

```bash
make test        # Go unit tests, vet, gofmt, tsc, bun test, scenario validation (no lab needed)
make lint        # govulncheck (known vulnerabilities) and staticcheck; needs frontend/dist (make frontend)
make fuzz        # every Go fuzz target, FUZZTIME each (default 30s); make test runs their seeds
make -C lab up   # start the lab (the first run builds Asterisk: about 12 minutes; see docs/lab.md)
make lab-test    # Go integration tests against the lab, with -race
make scenarios   # the example scenarios through svst-cli; reports in bin/reports/
make ui-test     # the real UI in Wails server mode, clicked through by headless Chromium,
                 # with accessibility (axe-core) and keyboard checks
make -C lab down
```

- Unit tests must pass **without the lab and without any audio device**. Device tests use
  miniaudio's null backend (`SVST_AUDIO_BACKEND=null`).
- Integration tests are named `TestLab…` and skip unless `SVST_LAB=1`.
- Code that reads what a peer, a PBX, a provisioning server or a shared file sends gets
  a fuzz target (`Fuzz…` in a `fuzz_test.go`) that checks it never panics, plus the
  property that matters (e.g. a read-only connection sends one reading command). A
  failing input lands in `testdata/fuzz/`: commit it with the fix, it becomes a seed.
- `make lint` must be clean (CI runs it). If staticcheck is wrong about a line, add a
  `//lint:ignore <check> <why>` comment rather than turning the check off.
- `make ui-test` saves screenshots in `bin/ui-shots/`. `make docs-shots` copies the README
  ones to `docs/screenshots/`.
- Lab-only quirks (FreeSWITCH IPv6 workarounds, sample-rate re-INVITEs) are documented in
  `lab/README.md` and the *Gotchas* in `CLAUDE.md`.

A new feature should come with a unit test, a lab test or scenario when it touches SIP or
media, and a UI test check when it adds controls. New UI follows the accessibility rules
in the [developer guide](docs/developer-guide.md#accessibility-rules-for-new-ui).

## Rules

- **License:** the project is BSD-3-Clause. Dependencies must be MIT, BSD, Apache-2.0,
  ISC, MPL-2.0 or public domain (Unlicense). **No GPL or LGPL**: for example, bcg729 is
  ruled out. After changing dependencies, run `make notices` to regenerate
  `THIRD_PARTY_NOTICES`; it fails on any other license.
- **Don't add pion/webrtc v4, and don't bump pion/ice** past what diago needs: it breaks
  the build. diago has its own WebRTC stack.
- **Passwords never go in TOML.** Use the keychain (`config.Secrets`).
- **sipgo has no dial timeout:** always use your own deadlines.
- **Format:** `gofmt`; TypeScript must pass `tsc --noEmit`.
- Keep the UI API (`cmd/svst`) thin: logic belongs in `internal/`.

## Packaging

```bash
make package-linux    # .deb, .rpm, Arch, .tar.gz in bin/dist/ (Linux)
make package-macos    # .app in a .dmg (macOS; needs dylibbundler)
make package-windows  # NSIS installer + .zip (MSYS2 UCRT64 shell, with nsis)
```

Pushing a tag `v*` runs `.github/workflows/release.yml`, which builds all three and creates
a draft GitHub release. Signing is optional and comes from repository secrets; they are
listed at the top of that file. `make icons` re-renders the icons from
`build/appicon.svg`.

## Pull requests

`main` is protected: every change reaches it through a pull request, and the
maintainer merges it once CI is green.

1. Fork the repository (maintainers: make a branch, e.g. `fix/<what>` or `phase8/<step>`).
2. Commit your change there and push it.
3. Open a pull request against `main`. CI runs on it: `make test` and a build on Linux,
   macOS and Windows (`build (…)`), then the lab job (`lab`: integration tests and the
   example scenarios, lab DHCP and the UI test against the Docker lab). All four must
   pass. A pull request that changes only `.md` files skips the builds and the lab: the
   checks still report, as passed or skipped.
4. If `main` moved on, click **Update branch** (or rebase): the branch has to be up to
   date with `main` before it can be merged. Merged branches are deleted.

- Keep each pull request to one change, and describe how you tested it (unit, lab, UI).
- Force-pushing `main` and deleting it are blocked. Releases are tags (`v*`) on commits
  already in `main`.
- Report bugs with the PBX and its version, the profile (transport, media, codecs), and a
  SIP log export (`.txt` or `.pcap`). Remove passwords and hostnames you don't want to
  share.

## Security

Report vulnerabilities privately, as `SECURITY.md` says, not in a public issue.
