# User guide

This guide covers Super VoIP SIP Tester (`svst`): the phone cards, the settings, the
audio check, DTMF, call features, the SIP log, real audio and scenarios.

## Concepts

- **Phone:** one softphone, shown as a card. It registers one account using one
  connection profile and has 1 to 4 **lines** (simultaneous calls).
- **Connection profile:** how to reach the server: address (or a DNS name to look up),
  transport, media type, codecs, TLS, ICE, proxy. Many phones can share a profile.
- **Account:** the extension: user, auth user, domain and display name. The password goes
  in the OS keychain, never in the config files.
- **Workspace:** a saved set of phones. Pick one from the **Workspace** menu at the top, or
  save the current phones under a new name with **Save as…**.

Settings live in your config folder:

| System | Folder |
|---|---|
| Linux | `~/.config/super-voip-sip-tester/` |
| macOS | `~/Library/Application Support/super-voip-sip-tester/` |
| Windows | `%AppData%\super-voip-sip-tester\` |

It holds `config.toml` (profiles and accounts), `workspaces/`, `scenarios/` (your own
scenario files) and `recordings/`. If the system has no keychain (for example, a Linux
desktop without a secret service), passwords go in `passwords.INSECURE.toml` in that
folder, readable only by you. The file name is a reminder that it is plain text.

## The phone card

From top to bottom:

- **Header:** the beacon colour, the name and the identity (`user@domain`). The buttons
  are 📊 diagnostics, ☰ SIP log, ⏻ connect/disconnect and ⚙ settings.
- **Badge:** the registration state and how long the last REGISTER took.
- **Connection line:** transport, media and server, plus how the server was found (DNS
  SRV, proxy). Hover over it to see the local address and the DNS trace.
- **Display:** the current line's status and call timer, then the audio check (see below),
  then the codec, media type and packet counts.
- **Line keys** `L1`…`L4`: the LED shows each line's state. Click a key to select that
  line. **Auto-answer** and **Early** (answer with 183 and early audio first) are
  switches for the whole phone.
- **Dial box and keypad:** when no call is up, type a number or a `sip:` URI and press
  **Call** (or Enter). During a call, the keypad sends DTMF.
- **Call / Hang up (Decline) / Hold (Resume)**, and during a call **Transfer…** and
  **Join L1↔L2**.
- **Quick dial:** one button per other phone in the workspace.

## The audio check

Every phone sends an **ID beacon** by default: a repeating pattern of tones that encodes
the phone and line number. Each phone's beacon uses a different set of tones, marked by
the dot colour on its card. The receiving phone decodes the beacon, and the app compares
what every phone hears:

| Display | Meaning |
|---|---|
| `Rx: hearing Phone 2 L1 ✓` | We hear the beacon of Phone 2, line 1 |
| `Rx: own beacon (echo) ↺` | We hear ourselves: an echo test, or audio looped back |
| `Rx: audio, but no test beacon ⚠` | Audio arrives but carries no beacon: music on hold, an announcement, a far end that isn't one of these phones, or badly distorted audio |
| `Rx: no audio ✗` | Packets arrive but they are silent |
| `Rx: waiting for audio…` | No RTP has arrived yet |
| `Tx: heard by Phone 2 L1 ✓` | The phone we called hears us |
| `Tx: Phone 2 L1 does not hear us ✗` | We hear them but they don't hear us: one-way audio |
| `Tx: far end is not one of these phones` | Nothing can confirm what we send (an external number, an IVR) |
| `Tx: sending WAV (not checked)` | This phone sends a WAV, the microphone or silence instead of the beacon |

A call to a number outside the workspace still shows Rx. For example, the lab's echo test
returns our own beacon.

The display and the 📊 panel also show:

- **MOS:** estimated call quality (E-model) from loss and jitter.
- **Diagnostics (📊):** local and remote RTP addresses; loss, jitter, MOS and RTT in each
  direction (from RTCP); timings (ring, answer, first RTP, first beacon, BYE); DTMF sent
  and received by each method; the session timer. From this panel you can also send a
  test DTMF string and **re-INVITE** to another codec.

## DTMF

The keypad sends each key during a call. Choose how in 📊 → the DTMF menu:

- **RFC 4733:** RTP telephone events (the usual choice).
- **In-band:** tones in the audio.
- **SIP INFO:** `application/dtmf-relay` messages.

The phone at the far end decodes all three at once and shows what arrived by each method.
This reveals PBX conversion problems, for example INFO that is ignored or in-band tones
lost to compression. The default method for a profile is set under its **DTMF** setting.

## Call features

- **Hold / Resume:** re-INVITE with `sendonly`/`sendrecv`. Not available on WebRTC calls
  yet.
- **Transfer… (blind):** sends REFER. The far end calls the number you give and this
  call ends. The display shows the transfer's progress (NOTIFY).
- **Join L1↔L2 (attended):** with calls on two lines, connects the far ends of both
  (REFER with Replaces).
- **Incoming REFER:** a phone that is asked to transfer places the new call on a free line.
- **Re-INVITE:** in 📊, pick a codec and click **Re-INVITE**. The beacon check runs again
  on the new codec.
- **Early media:** with **Early** on, the phone answers incoming calls with
  *183 Session Progress* and sends the beacon before it answers. The caller's display
  shows **EARLY**.
- **Session timers** (RFC 4028): set an interval in the profile's **Advanced** section.
  The phone sends refreshes, and 📊 shows who refreshes and when.

## SIP log

☰ opens the phone's SIP log: every message sent and received, with its full text. Pick a
call to filter by Call-ID, then switch to **Ladder** for a sequence diagram. **Both legs**
merges in the other phone's leg of the same call, through the PBX. **Export .pcap** writes
a Wireshark capture: messages appear as UDP, with TLS and WebSocket already decrypted.
**Export .txt** writes plain text.

## Settings (⚙)

The settings panel edits the phone, its connection profile and its account. **Apply**
re-registers the phone with the new settings, which ends its calls. Changes to the
*Audio* section are the exception: they take effect from the next call without
re-registering.

- **Phone:** name, number of lines, auto-answer, early media.
- **Audio:** see [Real audio](#real-audio).
- **Connection profile:** server and port, or a SIP domain to look up by DNS SRV or NAPTR;
  transport; media (RTP, SRTP-SDES, WebRTC); codecs in order of preference; TLS (CA file,
  client certificate and key, SNI name, skip verification); STUN/TURN servers and
  relay-only for WebRTC. Under **Advanced**: outbound proxy, IPv4/IPv6 only, DNS server,
  bind address, registration expiry and session timer. Profile edits are saved with the
  profile's own **Save** button. **Save as new** makes a copy.
- **Account:** user, auth user (when it differs), domain, display name and password.

Built-in **lab presets** (`lab-…`) match the Docker test lab in `lab/` and are read-only.
[Using the test lab](lab.md) explains how to start the lab and what to try with each preset.

## Real audio

The beacon needs no audio hardware, and it is the only source the app can check
automatically. In the ⚙ **Audio** section you can change what a phone does with sound:

- **Send:**
  - **Test tone:** the ID beacon (the default).
  - **Silence**
  - **WAV file:** any PCM or float WAV, looped and resampled to the codec's rate.
  - **Microphone:** pick an input device or use the system default.
- **Play to speaker:** plays what every line of this phone receives. Several phones can
  share one output; their audio is mixed.
- **Record calls:** writes one stereo WAV per call: left is what the phone sent, right is
  what it received, at 16 kHz. Files go in the folder you choose (by default `recordings/`
  in the config folder) and are named
  `<phone>-L<line>-<date>-<time>-<in|out>-<number>.wav`. The card shows the file name;
  click it to open its folder.

If a device can't be opened, the call goes on without it and the card shows the error.
Builds without cgo (`make PUREGO=1`) have no device support. WAV files, silence and
recording still work there.

## Scenarios

**▶ Scenarios** opens the runner. On the left are the built-in lab examples and your own
files (saved in `scenarios/` in the config folder). Click **New** for a template. The
editor checks the file as you type: click an error to jump to its line. **Run all** or
**Run selected** runs the scenarios. Each step shows ✓ or ✗ live, with what was
observed. Export the results as **HTML** or **JUnit**.

A scenario names its phones: either phones in your workspace (`b: "Phone 2"`) or
*inline* phones made from a profile and an account just for the run. Inline phones
appear as extra cards while the scenario runs and are removed afterwards. Everything a
scenario changes (calls, auto-answer) is put back when it ends.

The format, every action and the variables are documented in
[`scenarios/README.md`](../scenarios/README.md).

### Headless: `svst-cli`

```bash
svst-cli actions                                  # list step actions
svst-cli check my-tests/                          # validate files
svst-cli run -v --junit out/junit.xml --html out/report.html --artifacts out/sip my-tests/
svst-cli run --lab scenarios/                     # the lab examples, using the lab presets
```

`run` uses a temporary copy of your config folder (or `--config DIR`), so your settings and
workspaces never change. Other flags: `--workspace NAME`, `-run REGEXP` (only matching
scenarios), `--timeout`, `--title`, `--debug`. It exits with 0 when every scenario
passes, 1 when one fails, and 2 on a usage error. `--artifacts` saves each scenario's SIP
messages as `.pcap` and `.txt`.

## Troubleshooting

- **401/403 on REGISTER:** check the auth user. Asterisk matches the endpoint by the
  *From* user, while FreeSWITCH matches by the *auth* user.
- **Registered, but calls get 404:** another device may hold the only contact for that
  account (Asterisk's `max_contacts=1`). The app re-registers a workspace phone when a
  scenario's inline phone on the same account goes away.
- **`Rx: no audio` with packets arriving:** usually a transcoding or SRTP key problem on
  the PBX. Try another codec with a re-INVITE.
- **One-way audio (`Tx … does not hear us`):** usually NAT or a wrong `c=` address: compare
  the addresses in 📊 with the SDP in the SIP log.
- **WebRTC:** TURN with credentials is not supported yet. Use STUN or unauthenticated
  TURN.
- **More detail:** start the app with `-debug` to log SIP and media details to stderr.
