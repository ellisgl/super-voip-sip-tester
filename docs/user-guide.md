# User guide

This guide covers Super VoIP SIP Tester (`svst`): the phone cards, the settings, the
audio check, DTMF, call features, the SIP log, real audio, emulated desk phones and
scenarios.

## Concepts

- **Phone:** one softphone, shown as a card. It registers one account using one
  connection profile and has 1 to 4 **lines** (simultaneous calls).
- **Connection profile:** how to reach the server: address (or a DNS name to look up),
  transport, media type, codecs, TLS, ICE, proxy. Many phones can share a profile.
- **Account:** the extension: user, auth user, domain and display name. The password goes
  in the OS keychain, never in the config files.
- **Model:** optional. A phone can *act like* a desk phone model (Yealink, Cisco, Polycom…):
  its User-Agent, programmable keys, expansion modules and provisioning files. See
  [Emulated desk phones](#emulated-desk-phones).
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

- **Header:** the beacon colour, the name, the model badge (for an emulated phone) and the identity (`user@domain`). The buttons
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
| `Tx: echoed back ✓` | An echo test returns our own beacon |
| `Tx: checking…` | No verdict yet |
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

## Emulated desk phones

A phone can act like one of these desk phones, to test how a PBX treats them: the
User-Agent the PBX sees, the keys (BLF, presence, speed dial…) and their subscriptions,
check-sync, intercom auto-answer, message waiting and do-not-disturb, and the phone's own
provisioning files.

| Model | Accounts | Programmable keys | Expansion modules | Provisioning files |
|---|---|---|---|---|
| Cisco IP Phone 7940G / 7960G (SIP) | 2 / 6 | line keys | 7960: up to 2 × 7914 (14 keys) | `SIPDefault.cnf`, `SIP<MAC>.cnf` (TFTP) |
| Cisco SPA504G | 4 | line keys | up to 2 × SPA500S (32 keys) | `spa504G.cfg`, then its profile rule |
| Aastra 6730i / 6731i | 6 | 8 | – | `aastra.cfg`, `<model>.cfg`, `<MAC>.cfg` |
| Grandstream GXP2120 | 6 | 7 | up to 2 × GXP extension (56 keys) | `cfg<mac>.xml` or `cfg<mac>` |
| Panasonic KX-HDV230 | 6 | 24 | up to 5 × KX-HDV20 (2 × 20 keys) | `Config<model>.cfg`, `<mac>.cfg` |
| Polycom SoundPoint IP 331 | 2 | line keys | – | `<mac>.cfg` (or `000000000000.cfg`), then its `CONFIG_FILES` |
| VTech VSP715 / 725 / 726 / 736 | 3–4 | 0–12 | – | `<model>.cfg`, `<model>_<MAC>.cfg` |
| Yealink SIP-T28P | 6 | 10 | up to 6 × EXP38 (38) or EXP39 (2 × 20) | `y000000000000.cfg`, `<mac>.cfg` |

The emulation covers what a PBX can see and configure: SIP behaviour, keys and
provisioning. It does not copy any phone's screens, menus or firmware. Product names are
trademarks of their respective companies (see [Trademarks](../README.md#trademarks)) and
are used only to say which phone is meant.

### Setting one up

In ⚙, **Act like** picks the model. The MAC address is generated from the vendor's
prefix (↻ makes a new one); provisioning and check-sync use it. Pick the **expansion
module** and how many, then the **Setup**:

- **Manual:** the phone uses its connection profile and account like any other phone. Add
  keys with **+ Key**: the module (or the phone), the key number, the kind (`line`,
  `blf`, `presence`, `speeddial`, `voicemail`, `park`, `intercom`, `dnd`), the value (an
  extension or number), a label and, for BLF, a pickup prefix (`**` in the lab). **BLF
  list URI** subscribes once to an RFC 4662 list (for example `sip:blf-list@<server>` on
  the lab's Asterisk) instead of once per key.
- **Provisioned:** the server, port, transport, account and keys come from the model's
  files, fetched like the real phone does (see below). The connection profile still
  supplies media and codecs.

![The Model section of the settings panel, with a BLF key](screenshots/04c-gear-model.png)

On the card, a model badge shows next to the name and the **key panel** below the
display: one key per line or programmable key, with its lamp. Lamps differ by shape as
well as colour: idle is a hollow green square, busy a solid red one, held is half filled,
ringing has a ring around it and flashes, and offline has a dashed grey outline. The
panel also has tabs for the expansion modules and their pages, the message-waiting ✉
and a **DND** button. Click a key to use it: BLF, presence and speed
dial keys dial; a flashing BLF key with a pickup prefix picks up the call; line keys
select the line. Below the keys are the subscriptions (dialog, presence,
message-summary) with their state, and the last check-sync the PBX sent.

![An emulated Yealink T28P with its key panel: line keys and a BLF key on Phone 1, busy](screenshots/04d-keypanel.png)

When the PBX sends check-sync (a NOTIFY with `Event: check-sync`), a manual phone
re-registers; a provisioned phone fetches its files again first, and restarts with them
if the PBX asked for a reboot. Calls with `Call-Info: answer-after=0` or an
`Alert-Info` auto-answer tag are answered at once (intercom), as the model does.

### Provisioning

For a provisioned phone, choose how it finds its server:

| Finding the server | Sends | What it does |
|---|---|---|
| **Server URL** | – | `tftp://`, `http://`, `https://`, `ftp://` or `file:///folder/`, like a URL typed into the phone |
| **Import files** | – | the files you name, in the model's order |
| **Simulated DHCP** | nothing | you enter the options a DHCP server would give (66, 150, 160, 43); the phone reads them the way the model does (a bare host in 66 means TFTP; Cisco prefers 150) |
| **This computer's lease** | nothing | the options your computer's own DHCP lease already has (Linux NetworkManager or dhclient, macOS); only there if the OS asked for them |
| **DHCPINFORM probe** | one packet per fetch | asks your network's DHCP server for the options for this model's vendor class (option 60). See below |
| **Lab DHCP** | only on the lab network | a real DHCP DISCOVER with the phone's MAC, only on the lab's isolated network |

**DHCP and your real network.** A real phone gets its server from DHCP. The app does not
copy that on your network: by default it sends no DHCP packets at all. It never sends
DISCOVER, REQUEST, DECLINE or RELEASE on your computer's interfaces, so it can't take an
address, make a lease, or trip DHCP snooping. The **DHCPINFORM probe** is the one
exception, and you opt in to it per phone and interface. It sends a single DHCPINFORM
from your computer's own MAC and IP address. INFORM asks only for options; it allocates
no address and creates no lease (RFC 2131). It runs at most once every 30 seconds per
interface. It needs Linux and raw socket rights: run as root or give the program
`CAP_NET_RAW` (`sudo setcap cap_net_raw+ep /path/to/svst`). Some home routers don't
answer INFORM. **Lab DHCP** refuses to run on any interface that isn't on the lab's
isolated DHCP network ([Using the test lab](lab.md#emulated-desk-phones)).

Under **Server login and TLS**: the login user and password (the password goes in the
keychain; **Save** stores it), a CA file, a client certificate and key for HTTPS, and
skip verification. **Local overrides** are `setting = value` lines applied on top of the
files, in the files' own setting names (`account.1.transport = 2` for a Yealink).

**Apply** (or **Fetch now**) fetches the files and starts the phone. The panel then
shows the result:

- the status (`ok`, `warnings` or `failed`) and where the server came from;
- each file: fetched, missing (optional files may be), or an error. Click a fetched file
  to read it;
- warnings: settings the emulation can't follow, such as a transport it doesn't do or a
  key number the model doesn't have. Settings it doesn't use (ring tones, display,
  firmware) are listed under *remarks*;
- the fetch log.

The card shows the provisioning status above the keys. If the files can't be fetched,
or give no usable account, the phone stays offline and says why.

**Copy to manual** turns a provisioned phone into a manual one: it saves the server as a
connection profile and the account as an account (its password in the keychain), copies
the keys, and switches the phone to manual setup. Use it to keep what a server
provisioned, then change it by hand.

To check a server's files without a phone, use `svst-cli provision`:

```bash
svst-cli provision -models                                   # the models and their files
svst-cli provision -model yealink-t28p -mac 00:15:65:12:34:56 -url http://pbx.example/prov/
svst-cli provision -model cisco-7960 -file SIPDefault.cnf -file SIP000D28123456.cnf -show
svst-cli provision -model polycom-ip331 -dhcp 160=ftp://10.0.0.5/ -v -json
```

It prints the files, the accounts (never the passwords), the keys and the warnings, and
exits with 1 when the files give no usable phone. `-user`, `-password` (or
`$SVST_PROVISION_PASSWORD`), `-ca`, `-cert`, `-key`, `-insecure`, `-set KEY=VALUE` and
`-discovery hostlease|inform|lab -interface IF` work as in the app.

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

Scenarios can make inline emulated phones too (`model:`, `keys:`, or `provisioning:`),
press keys and check lamps, message waiting, subscriptions, check-sync and the
provisioning result.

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

## PBX console

**☎ PBX console** talks to the PBX itself: Asterisk's AMI and ARI, and FreeSWITCH's event
socket. Use it to see what the PBX makes of your phones' calls while they happen.

On the left are the connections. The lab has presets (`Lab Asterisk · AMI`, `… · AMI
(read-only user)`, `… · ARI`, `Lab FreeSWITCH · event socket`); **＋ New connection** adds
your own (host, port, user, password; TLS for AMI and ARI; a Stasis app for ARI). Its
password goes in the OS keychain. To change a preset, **Copy…** it. Pick one and
**Connect**.

- **Commands:** type a command and press Enter (Shift+Enter for a new line, ↑ for
  history), or pick one from **Presets…**. AMI takes a CLI command (`core show
  channels`), an action with fields (`PJSIPShowEndpoint Endpoint=1001`) or `Key: Value`
  lines. The event socket takes an API command (`sofia status`); start with `/` for a raw
  socket command (`/event plain CHANNEL_ANSWER`). ARI takes `METHOD /path key=value…`
  (`GET /channels`).
- **Events:** everything the PBX reports, live. Filter by name or text, show only events
  about your phones, pause, clear, or **Export…** to a text file. An event about one of
  your phones (by Call-ID or channel name) shows a ☎ chip: click it to jump to the phone's
  card.
- **Channels & bridges** (ARI): the PBX's channels, bridges and endpoints, refreshed every
  two seconds. **Hang up** appears when changes are allowed.

Every connection is **read-only** until you tick **Allow changes**: then it only sends
commands that look (`show`/`list` CLI commands, read actions, `GET`), and refuses the
rest (originate, hang up, reload…) with a note. Allowing changes asks first. For a
preset the switch lasts until the app quits; for your own connection it is saved.

![PBX console events: a call's channels on Asterisk, linked to Phone 1 and Phone 2](screenshots/11-pbx-events.png)

![ARI's endpoints in the PBX console](screenshots/12-pbx-ari.png)

Scenarios can use the same connections: `pbx_command` and `expect_pbx_event`
(`scenarios/README.md`).

## Accessibility

The app aims at WCAG 2.2 AA. Everything can be done by keyboard, a screen reader names
every control and hears what changes, and nothing is shown by colour alone.

### Display options

**Display** in the toolbar. Each change is saved at once (`[display]` in `config.toml`):

![The Display dialog](screenshots/14-display.png)

- **Theme:** follow the system, light or dark.
- **Motion:** follow the system, reduce or full. Reduced, the ringing and held lamps stop
  pulsing (they still differ by shape and by their names), and nothing flashes.
- **Text size:** 100 to 200%. The layout reflows; the main view never scrolls sideways.
- **Keyboard shortcuts:** on or off.

![The light theme](screenshots/15-main-light.png)

### Keyboard

Tab and Shift+Tab move between controls, Enter and Space use them. Panels (settings, SIP
log, scenarios, PBX console) and dialogs keep the focus inside until you close them with
**Escape** (or their ✕), then give it back to where you were. In the PBX console and the
SIP log, the arrow keys switch tabs. When a call ends, the focus moves to the number field.

Shortcuts act on the **selected phone**: the card with the focus, or the last one you used
(its border is brighter). All use Alt (Option on macOS), so typing never triggers one.
**?** in the toolbar (or Alt+/) lists them.

| Keys | Does |
|---|---|
| Alt+A | Answer the incoming call (on any line) |
| Alt+H | Hang up or decline the selected line |
| Alt+O | Hold or resume |
| Alt+D | Go to the number field |
| Alt+N / Alt+P | Next / previous phone |
| Alt+G | The phone's settings |
| Alt+R | Scenarios: open the panel; in it, run the selected scenarios (or all) |
| Alt+/ | The list of shortcuts |

### Screen readers

Each phone card is a region named after the phone; line keys, lamps and emulated keys say
their state ("L2 on hold", "1006: busy"). Without moving the focus, a screen reader hears:

- registrations ("Phone 1 registered", "… registration failed: …", "… offline");
- an incoming call, at once ("Phone 2: incoming call from Alice (1001)");
- call progress (connected, on hold, resumed, ended);
- the audio check when it settles ("Phone 1: hears Phone 2 L1", "… heard by Phone 2 L1",
  "… no audio");
- the start and end of a scenario run, with the counts.

Several changes within 1.5 s are read together, so a busy scenario run doesn't flood the
reader. Errors are read as alerts. The manual screen-reader check uses Orca on Linux.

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
- **Emulated phone's keys stay grey:** the PBX refused or didn't answer the SUBSCRIBE.
  The key panel lists each subscription and its state. Asterisk needs `allow_subscribe`
  and a hint for the extension; FreeSWITCH needs presence enabled on the profile.
- **Provisioning fails:** read the file list and the log in ⚙. `svst-cli provision`
  shows the same from the command line. File names are case-sensitive on most servers,
  and some models ask for upper-case MACs (Cisco) and others lower-case.
- **More detail:** start the app with `-debug` to log SIP and media details to stderr.
