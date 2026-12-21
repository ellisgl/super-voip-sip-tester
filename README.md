# Super VoIP SIP Tester

A desktop app for testing SIP servers and PBXs (Asterisk, FreeSWITCH, FreePBX, hosted
VoIP). It runs as many softphones as you need, each with its own connection settings, and
checks that calls, audio, DTMF and call features actually work. A phone that registers is
not enough.

![Two phones in a call, each confirming it hears the other](docs/screenshots/01b-call.png)

Each phone sends an **ID beacon**: a short tone pattern that encodes the phone and the line.
The phone at the other end decodes it, so the app reports *who* hears *whom* in each
direction: `Rx: hearing Phone 2 L1 ✓`, `Tx: heard by Phone 2 L1 ✓`. One-way audio,
crossed calls and silent transcoding failures show up at once, with no headset needed.

## Features

- **Any number of phones**, up to 4 lines each, saved as workspaces.
- **Transports:** UDP, TCP, TLS (including client certificates and SNI), WS and WSS.
  Servers can be found by DNS NAPTR/SRV (RFC 3263), with an outbound proxy, IPv4 or IPv6.
- **Media:** RTP, SRTP (SDES) and WebRTC (ICE + DTLS-SRTP, STUN/TURN).
- **Codecs:** G.711 µ-law/A-law, G.722, G.729A, Opus.
- **Automatic two-way audio check** on every call, for every codec.
- **DTMF** sent and checked three ways: RFC 4733, in-band tones and SIP INFO.
- **Call features:** hold/resume, blind and attended transfer, re-INVITE codec change,
  early media (183), session timers, auto-answer.
- **Diagnostics:** loss, jitter, RTT and estimated MOS from RTCP; ring, answer and
  first-audio timings; a per-phone SIP log with **pcap** export for Wireshark.
- **Real audio (optional):** send a WAV file, your microphone or silence instead of the
  beacon; play calls to a speaker; record each call to a stereo WAV (left: sent, right:
  received). The app works without any audio device.
- **Emulated desk phones (beta):** a phone can act like a Cisco 7940/7960 or SPA504G,
  Aastra 6730i/6731i, Grandstream GXP2120, Panasonic KX-HDV230, Polycom IP 331, VTech
  VSP7xx or Yealink T28P: its User-Agent, BLF/presence/speed-dial keys and expansion
  modules, message waiting, DND, intercom auto-answer and check-sync. Set it up by hand
  or let it **provision itself** from the PBX's config files (TFTP, HTTP(S), FTP), with
  safe DHCP discovery that never takes an address on your network.
- **PBX console (beta):** Asterisk AMI and ARI and the FreeSWITCH event socket in the
  app: commands, live events linked to your phones, ARI channels and bridges. Read-only
  unless you allow changes.
- **Accessible:** usable by keyboard and screen reader (WCAG 2.2 AA, checked by axe-core
  in CI), with a light theme, reduced motion, text size up to 200% and keyboard shortcuts.
- **Scenarios:** YAML scripts (call, expect audio, DTMF, transfer, PBX commands and
  events, …) run from the app or headless with `svst-cli`, with JUnit and HTML reports
  for CI.
- **Passwords stay out of config files:** they go in the OS keychain.

| | |
|---|---|
| ![Diagnostics](docs/screenshots/02-call-diagnostics.png) | ![Connection settings](docs/screenshots/04-gear.png) |
| Call diagnostics: RTCP, timings, DTMF, re-INVITE | Each phone's connection profile and account |
| ![Scenario results](docs/screenshots/07-scenarios-results.png) | ![Audio settings](docs/screenshots/04b-gear-audio.png) |
| Scenario runner with step results and run log | Real audio: WAV, microphone, speaker, recording |

## Install

Download the package for your system from the
[releases](https://github.com/EllisGL/super-voip-sip-tester/releases) page.

| System | Package | Notes |
|---|---|---|
| Ubuntu 24.04+, Debian 13+ | `.deb` | `sudo apt install ./svst_*.deb` |
| Fedora 40+ | `.rpm` | `sudo dnf install ./svst_*.rpm` |
| Arch | `.pkg.tar.zst` | `sudo pacman -U svst_*.pkg.tar.zst` |
| Other Linux | `.tar.gz` | needs GTK 4, WebKitGTK 6.0 and libopus |
| macOS 11+ (Apple Silicon) | `.dmg` | Not notarized: the first time, open it, then allow it in System Settings → Privacy & Security → **Open Anyway** (or run `xattr -dr com.apple.quarantine "/Applications/Super VoIP SIP Tester.app"`) |
| Windows 10/11 (64-bit) | `-setup.exe` or `.zip` | Needs the WebView2 runtime (Windows 11 and up-to-date Windows 10 have it) |

Every package also includes `svst-cli`, the headless scenario runner.

## Quick start

1. Start the app and click **⚙** on *Phone 1*.
2. Under **Connection profile**, pick or create a profile: the server, transport and media.
   Under **Account**, enter the extension and password. Click **Apply**.
3. Set up *Phone 2* the same way with a second extension, and tick **Auto-answer**.
4. On Phone 1, click the **Phone 2** quick-dial button (or type the extension and press
   **Call**). Within a second both cards should show `Rx ✓` and `Tx ✓`.

The [user guide](docs/user-guide.md) covers each panel, the audio check, DTMF,
transfers, the SIP log, real audio and scenarios.

No PBX to test against? The repository includes a Docker lab with Asterisk and FreeSWITCH
(every transport, SRTP, WebRTC, echo and tone numbers), and the app's first-run phones are
set up for it. See [Using the test lab](docs/lab.md).

## Scenarios and CI

```yaml
name: Basic call, WSS to UDP
phones:
  a: { profile: my-pbx-wss, account: ext-201 }
  b: { profile: my-pbx-udp, account: ext-202, auto_answer: true }
steps:
  - a.dial: ${b.ext}
  - both.expect_audio
  - a.send_dtmf: { digits: "123#", mode: rfc4733 }
  - b.expect_dtmf: "123#"
  - a.hangup
```

```bash
svst-cli check my-tests/                         # validate
svst-cli run --junit report.xml --html report.html my-tests/
```

`svst-cli` works on a temporary copy of your settings, so a run never changes them. It
exits with 0 when every scenario passes, 1 when one fails, and 2 on a usage error. See
[`scenarios/README.md`](scenarios/README.md) for the full format.

## Building from source

Needs Go (see `go.mod`), [Bun](https://bun.sh), `wails3`
(`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`), a C compiler and libopus.
On Linux, also `libgtk-4-dev libwebkitgtk-6.0-dev`.

```bash
make          # bin/svst and bin/svst-cli
make test     # unit tests, vet, gofmt, TypeScript, scenario validation
make PUREGO=1 # no cgo: no Opus and no audio devices
```

[CONTRIBUTING.md](CONTRIBUTING.md) explains the layout, the Docker [test lab](docs/lab.md)
(Asterisk + FreeSWITCH) and the integration and UI tests. The
[developer guide](docs/developer-guide.md) explains how the code works and how to extend it.

## Security

What the app does with passwords, certificates and untrusted input, and how to report a
vulnerability: [SECURITY.md](SECURITY.md).

## Alternatives

- [LosaTerm · Voip Terminal](https://github.com/Losavoip/losatermvoip)

## License

BSD-3-Clause © EllisGL. Third-party licenses are in
[`THIRD_PARTY_NOTICES`](THIRD_PARTY_NOTICES). The test lab in `lab/` is development
infrastructure only and is not shipped.

### Trademarks

Cisco® is a registered trademark of Cisco Systems, Inc. Aastra™ is a trademark of Mitel
Networks Corporation. Grandstream™ is a trademark of Grandstream Networks, Inc.
Panasonic® is a registered trademark of Panasonic Holdings Corporation. Polycom® and
SoundPoint® are registered trademarks of HP Inc. VTech® is a registered trademark of
VTech Holdings Limited. Yealink® is a registered trademark of Yealink Network Technology
Co., Ltd. All other trademarks belong to their respective owners. Model names are used
only to say which phone an emulated phone behaves like.
