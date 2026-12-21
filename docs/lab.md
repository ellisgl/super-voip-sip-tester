# Using the test lab

The repository comes with a small telephone lab: **Asterisk** and **FreeSWITCH** in Docker,
with every SIP transport turned on (UDP, TCP, TLS, WS, WSS), plain RTP, SDES-SRTP and
WebRTC media, a set of test extensions, and echo, tone, DTMF and hold-music numbers.

Use it to try Super VoIP SIP Tester without a real PBX, to learn what a working call looks
like before you test your own system, or to develop the app. The app comes ready to use
with it: the first time it starts, it creates two phones that register to the lab.

This page is the walkthrough. [`lab/README.md`](../lab/README.md) is the reference:
versions, every endpoint and extension, what was verified, and lab quirks.

> The lab is for testing on your own machine or network. Every password is public
> (`lab-<extension>`), and the lab is not hardened. Don't expose it to the internet.
> Nothing in `lab/` is part of the app's packages. The lab images build in G.729 and
> Digium's Opus module; their licenses are not the app's.

## What you need

- **Linux**, with Docker Engine and the Compose plugin (`docker compose version` works).
  The containers use host networking, which is what keeps SIP and RTP addresses simple.
  On macOS or Windows, run the lab on a Linux machine or VM and connect to it over the
  network (see [Lab on another machine](#lab-on-another-machine)).
- `make`, `openssl` (for the certificates) and `python3` (for the `smoke` test).
- A clone of the repository: `git clone https://github.com/ellisgl/super-voip-sip-tester`.
- About 4 GB of disk space for the two PBX images (about 9 GB with the test-client images),
  and internet access for the first build.
- Nothing else listening on the [lab ports](#ports) (another PBX or softphone on 5060, for
  example).

## Quick start

Run these from the repository root:

```bash
make -C lab up       # first run: makes certificates and builds Asterisk (about 12 minutes)
make -C lab smoke    # optional: registers over every transport on both PBXs (seconds)
```

`up` waits until both PBXs are healthy, then prints their transports. Example:

```
== Asterisk transports
Transport:  transport-tcp             tcp      0      0  127.0.0.1:5060
Transport:  transport-tls             tls      0      0  127.0.0.1:5061
Transport:  transport-udp             udp      0      0  127.0.0.1:5060
...
== Asterisk HTTP (WS/WSS)
Server Enabled and Bound to 127.0.0.1:8088
HTTPS Server Enabled and Bound to 127.0.0.1:8089
== FreeSWITCH profile
BIND-URL         	sip:mod_sofia@127.0.0.1:5090;transport=udp,tcp
TLS-BIND-URL     	sips:mod_sofia@127.0.0.1:5091;transport=tls
...
```

Later runs of `up` start in a few seconds. The lab keeps running (and restarts with Docker)
until you stop it with `make -C lab down`.

## Your first call

1. Start the app. On the first start it makes a workspace with two phones:
   *Phone 1* (extension 1001) and *Phone 2* (1002, auto-answer), both on **Lab Asterisk · UDP**.
   Both badges should turn to *Registered*.
2. On Phone 1, click the **Phone 2** quick-dial button (or type `1002` and press **Call**).
3. Phone 2 answers by itself. Within a second or two, both cards should show:
   - `Rx: hearing Phone 2 L1 ✓` on Phone 1 and `Rx: hearing Phone 1 L1 ✓` on Phone 2
   - `Tx: heard by …` on both

   That is a two-way audio check passing through the PBX.
4. Click **Hang up**.

If you already used the app and changed the workspace, add the phones yourself:
**＋ Add phone**, then in ⚙ pick a **Lab …** connection profile and a **Lab 1001 (plain)**,
**Lab 1002 (plain)**… account.

## Things to try

Pick profiles and accounts in each phone's ⚙ settings. All the lab presets start with
**Lab**, and they are read-only: use **Save as new** to make a copy you can change.

### Every transport and media type

| Profile | Use with accounts | What it tests |
|---|---|---|
| Lab Asterisk / FreeSWITCH · UDP | 1001–1008 | Plain SIP over UDP, RTP |
| Lab … · TCP | 1001–1008 | SIP over TCP |
| Lab … · TLS + SRTP | 2001–2008 | SIP over TLS, SDES-SRTP media, certificate check against the lab CA |
| Lab … · WS WebRTC | 3001–3008 | SIP over WebSocket, DTLS-SRTP + ICE |
| Lab … · WSS WebRTC | 3001–3008 | The same over secure WebSocket |
| Lab Asterisk / FreeSWITCH · UDP IPv6 | 1001–1008 | IPv6 (`[::1]:5060` / `[::1]:5090`) |
| Lab Asterisk · TLS client certificate | 1001–1008 | TLS where the server requires a client certificate (mutual TLS) |
| any | Lab 1008 (wrong password) | A registration that must fail with 401/403 |

The two PBXs bridge between media types, so mixed calls work too. For example, a UDP phone
on 1001 can call a WebRTC phone on 3001.

### Service numbers

Dial these from any lab phone, on either PBX:

| Number | What you get | What the card shows |
|---|---|---|
| `9196` | Echo test | `Rx: own beacon (echo) ↺` |
| `9197` | A steady 1004 Hz tone | `Rx: audio, but no test beacon ⚠` (audio arrives; it just isn't a beacon) |
| `9198` | DTMF readback: key in digits, end with `#`, and the PBX sends them back | The received digits in 📊 |
| `9199` | Hold music | `Rx: audio, but no test beacon ⚠` |

### Codecs, features and scenarios

- **Codecs:** both PBXs offer Opus, G.722, G.711 μ-law/A-law and G.729. Change a profile's
  codec order to force one, or **re-INVITE** to another codec from the 📊 panel during a call.
- **Hold, blind transfer, attended transfer (Join):** see [Call features](user-guide.md#call-features).
- **SIP log (☰):** every message of every call, exportable as `.pcap` for Wireshark.
- **Scenarios:** **▶ Scenarios** lists the lab examples (registration, calls, DTMF,
  features). Run them in the app, or headless:

  ```bash
  make cli
  bin/svst-cli run --lab scenarios/
  ```

### Trunks between the PBXs

Asterisk and FreeSWITCH are joined by one SIP trunk per transport, so you can test calls
that cross a PBX-to-PBX hop. Dial from a phone on either PBX:

| Dial | Goes to |
|---|---|
| `61` + `100x` | the other PBX's `100x` over the **UDP** trunk |
| `62` + `100x` | … over the **TCP** trunk |
| `63` + `100x` | … over the **TLS** trunk, with SDES-SRTP media on the hop |
| `64` + `100x` | … over the **G.729-only** trunk (both PBXs transcode) |
| `69196` … `69199` | the other PBX's echo, tone, DTMF readback and hold music |
| `7` + `100x` | out to the other PBX and back to this PBX's `100x` (two hops) |

For example, Phone 1 on `Lab Asterisk · UDP` (1001) dials `611002` to reach a phone
registered as 1002 on `Lab FreeSWITCH · UDP`. The callee's INVITE carries `X-Lab-Trunk:
udp` (see it in the ☰ SIP log; scenarios check it with `expect_sip`). Hold, re-INVITE,
DTMF and transfers work across the hop: `scenarios/lab-trunks.yaml` tries each.

How it's built: FreeSWITCH's separate `trunks` profile (UDP/TCP 5092, TLS 5093) registers a
gateway per trunk to Asterisk, and Asterisk sends its calls back through those
registrations. `make -C lab status` lists the gateways, and `make -C lab smoke` checks
that all four are registered. Presence and BLF don't cross the trunks.

### PBX APIs (AMI, ARI, event socket)

Both PBXs' control interfaces are open on the lab address, for the app's **☎ PBX
console** ([user guide](user-guide.md#pbx-console)) and your own tools:

| Interface | Address | Login |
|---|---|---|
| Asterisk AMI | `127.0.0.1:5038` | `lab` / `lab-ami` (everything); `lab-ro` / `lab-ro` (read and events only: no `Originate`, no `Command`) |
| Asterisk ARI | `http://127.0.0.1:8088/ari` | `lab` / `lab-ari`; Stasis app `lab-ari` (dial `9190` to send a call into it) |
| FreeSWITCH event socket | `127.0.0.1:8021` | password `ClueCon`; only from the lab network (ACL `lab_esl`) |

The app has a preset for each (`Lab Asterisk · AMI`, `… · AMI (read-only user)`,
`… · ARI`, `Lab FreeSWITCH · event socket`), read-only until you switch on **Allow
changes**. Scenarios use them with `pbx_command` and `expect_pbx_event`
(`scenarios/lab-pbx.yaml`). `make -C lab status` checks all three. They listen on
`LAB_BIND_IP` with lab passwords: don't expose the lab to a network you don't trust.
If connecting to ARI hangs while `GET /asterisk/info` answers, Asterisk has left the
Stasis app stuck after an earlier connection (seen on Asterisk 24):
`docker restart svst-asterisk`.

### Emulated desk phones

`make -C lab up` also starts **provd**, the lab's provisioning server. It serves every
model's files, written from the hand-made templates in `lab/provd/templates/`, for
13 lab devices (`lab/provd/devices.yaml`) on both PBXs:

| | Address |
|---|---|
| Asterisk files | `tftp://LAB_BIND_IP:6969/ast/`, `http://LAB_BIND_IP:8780/ast/`, `https://LAB_BIND_IP:8781/ast/`, `ftp://LAB_BIND_IP:2121/ast/` |
| FreeSWITCH files | the same with `/fs/` |
| Request log | `http://LAB_BIND_IP:8780/_log` (or `make -C lab provd-log`) |
| Devices and MACs | `http://LAB_BIND_IP:8780/_devices` |

Each device's MAC is the vendor prefix, then `a0` (Asterisk) or `f0` (FreeSWITCH), `00`
and the device number: the Yealink T28P on Asterisk is `00:15:65:a0:00:0d`. Most devices
register 1005, with a BLF key on 1006, a speed dial to 9196 and module keys. To try one,
pick the model in ⚙, enter its MAC, choose **Provisioned** and the server URL
`http://LAB_BIND_IP:8780/ast/`, then **Apply**.

Asterisk's own provisioning (`res_phoneprov`) runs too, with its stock Polycom
templates: a Polycom IP 331 with MAC `00:04:f2:ab:00:09` gets extension 1009 from
`http://LAB_BIND_IP:8088/phoneprov/`.

What the PBXs do for emulated phones:

| | Asterisk | FreeSWITCH |
|---|---|---|
| BLF and presence | hints for 1001–1008; a BLF list `sip:blf-list@LAB_BIND_IP` | presence on the `internal` profile |
| Directed pickup | `**` + extension (`**1006`) | – |
| Intercom (auto-answer) | `8` + extension (`81006`) | `8` + extension |
| Voicemail (message waiting) | `9195` leaves a message for the caller's mailbox | send a `MESSAGE_WAITING` event over the event socket (as `internal/phone/lab6_test.go` does) |
| Check-sync | `make -C lab ast-cli`, then `pjsip send notify yealink-check-cfg endpoint 1005` (also `cisco-`, `polycom-`, `grandstream-`… see `pjsip_notify.conf`) | `sofia profile internal check_sync 1005@LAB_BIND_IP` |

**Lab DHCP.** The emulated phones' real DHCP (DISCOVER with the phone's MAC and vendor
class, and DHCPINFORM) only runs on an isolated Docker network, `svst-labdhcp`
(172.31.69.0/24, `internal: true`: no route out and not your LAN). A second provd
answers DHCP there, per vendor class, and serves the files on the standard ports. The
client is `svst-cli` in a container on that network:

```bash
make -C lab dhcptest     # every model by DHCP, one INFORM, and the safety checks
```

It checks that no lab client ever sends REQUEST, DECLINE or RELEASE, and that lab DHCP
refuses an interface outside the lab network.

### TLS and WSS with an installed app

The TLS and WSS presets check the server certificate against `lab/certs/ca.crt`, and the
client-certificate preset also uses `lab/certs/client.crt` and `client.key`. The app looks
for this relative path in the current folder, next to the program, and in your
[config folder](user-guide.md#concepts). When the app runs from the repository (`make run`)
it finds the files. An installed app does not, so copy them into the config folder once:

```bash
mkdir -p ~/.config/super-voip-sip-tester/lab/certs        # Linux; see the guide for macOS/Windows
cp lab/certs/{ca.crt,client.crt,client.key} ~/.config/super-voip-sip-tester/lab/certs/
```

Copy them again after `make -C lab certs FORCE=1` or `make -C lab reset`, which make new
certificates.

To see a certificate failure on purpose, use a copy of a TLS profile with the CA file
cleared: the connection must fail.

## Lab on another machine

To reach the lab from other computers (the app on a Mac or Windows PC, or a desk phone),
run it on a Linux machine and bind it to that machine's LAN address:

1. On the lab machine, create `lab/.env` from the example and set the address:

   ```bash
   cp lab/.env.example lab/.env
   # edit lab/.env:  LAB_BIND_IP=192.168.1.50   (the lab machine's IP, not 0.0.0.0)
   make -C lab certs FORCE=1     # new server certificate that includes that IP
   make -C lab restart
   ```

2. Open the [lab ports](#ports) in the lab machine's firewall, including both RTP ranges.
3. On the other computer, in the app: make a copy of each lab profile you want
   (**Save as new**) and change its server from `127.0.0.1` to the lab IP. For TLS and WSS,
   copy `lab/certs/ca.crt` (and the client certificate files, if you use them) from the lab
   machine and point the profile's CA file at the copy.

`LAB_BIND_IP` is both where the PBXs listen and the address they put in SIP Contact
headers and SDP, which is why `0.0.0.0` doesn't work.

## Settings (`lab/.env`)

Copy `lab/.env.example` to `lab/.env` and change what you need. Run `make -C lab restart`
afterwards.

| Variable | Default | Meaning |
|---|---|---|
| `LAB_BIND_IP` | `127.0.0.1` | Address to listen on and advertise. Run `make -C lab certs FORCE=1` after changing it |
| `LAB_BIND_IP6` | `::1` | IPv6 address. It is built into the Asterisk image: rebuild after changing it |
| `LAB_HOSTNAME` | `pbx.lab.local` | Extra name in the server certificate |
| `ASTERISK_VERSION` | `24-current` | `24-current`, `22-current`, `20-current` or an exact release such as `20.22.0`. Changing it rebuilds Asterisk |
| `WITH_G729` | `1` | Build G.729 into Asterisk (`0` to leave it out) |
| `FREESWITCH_IMAGE` | `ghcr.io/patrickbaus/freeswitch-docker:1.11.5` | FreeSWITCH base image |
| `BARESIP_VERSION` | `v4.14.0` | baresip version for the `calltest` client |

## Ports

| | Asterisk | FreeSWITCH |
|---|---|---|
| SIP UDP and TCP | 5060 | 5090 |
| SIP TLS | 5061 (and 5063 with client certificate) | 5091 |
| SIP WS / WSS | 8088 / 8089 (path `/ws`) | 5066 / 7443 |
| RTP (UDP) | 10000–10999 | 20000–20999 |
| Trunks to the other PBX | (calls out through FreeSWITCH's registrations) | `trunks` profile: 5092 UDP/TCP, 5093 TLS |
| Provisioning (provd) | TFTP 6969, HTTP 8780, HTTPS 8781, FTP 2121 (passive 2122–2130) | same server, `/fs/` |
| Provisioning (res_phoneprov) | HTTP 8088, `/phoneprov/` | – |
| Control APIs | AMI 5038; ARI on 8088 (`/ari`) | event socket 8021 |

The lab DHCP server uses no host ports: it lives on its own isolated Docker network.

## Watching what happens

```bash
make -C lab logs       # follow both PBXs' logs
make -C lab status     # transports and profile state
make -C lab ast-cli    # Asterisk console;  type: pjsip set logger on
make -C lab fs-cli     # FreeSWITCH console; type: sofia global siptrace on
```

The app's own ☰ SIP log shows the same messages from the phone's side.

## Automated checks

These test the lab itself and the app's SIP stack against it. They are mostly for
development.

```bash
make -C lab test         # the five lab checks below, smoke to dhcptest (about 5 minutes)
make -C lab smoke        # REGISTER over every transport on both PBXs, and the trunks
make -C lab calltest     # calls between two baresip clients, with audio checks
make -C lab webrtctest   # WebRTC calls between two headless Chromium pages (JsSIP)
make -C lab probe        # the app's SIP stack: registrations and a call matrix (needs Go)
make -C lab dhcptest     # emulated phones' DHCP discovery on the isolated lab network (needs Go)
make lab-test            # the Go integration tests and example scenarios, with -race
```

Pass options with `ARGS`, for example
`make -C lab calltest ARGS='--only asterisk --filter opus -v'` or
`make -C lab probe ARGS="-pbx freeswitch -filter webrtc -v"`.
The first `calltest` and `webrtctest` runs build their client images.

## Stopping, resetting, updating

```bash
make -C lab down         # stop the PBXs (images and certificates are kept)
make -C lab reset        # stop everything and delete the certificates
make -C lab build        # rebuild all images, e.g. after changing versions in .env
```

## Troubleshooting

- **`address already in use` on `up`, or phones stay unregistered:** something else uses a
  lab port. Find it with `sudo ss -lunpt | grep -E ':(5060|5061|5090|5091|5092|5093|8088|8089|8780|6969)\b'`.
- **TLS or WSS phones fail but UDP works:** the app can't find `lab/certs/ca.crt` (see
  [TLS and WSS with an installed app](#tls-and-wss-with-an-installed-app)), or the
  certificates were made again after you copied them.
- **Works locally, not from another machine:** `LAB_BIND_IP` is still `127.0.0.1`, the
  certificates weren't made again after changing it, or the firewall blocks SIP or the
  RTP ranges.
- **Registered but `Rx: waiting for audio…`:** usually a firewall dropping RTP, or an app
  profile whose bind address isn't reachable from the lab.
- **FreeSWITCH IPv6 calls fail with "500 Cannot Get IP Address for Session Description",
  or take 5 s to ring:** the lab's FreeSWITCH config works around both (see
  [`lab/README.md`](../lab/README.md#lab-behaviors-worth-knowing-they-also-affect-the-app)).
  If you see them, pull the latest `lab/` and run `make -C lab up` again.
- **Garbled audio on FreeSWITCH after several codec changes:** a FreeSWITCH problem with a
  second re-INVITE that changes the sample rate. Switch between 8 kHz codecs there, or
  use Asterisk.
- **The Asterisk build fails while downloading:** the Asterisk download site may be busy;
  run `make -C lab up` again, or set an exact `ASTERISK_VERSION`.
- **A provisioned phone fails with "not found":** check the MAC (`_devices` lists them) and
  the folder (`/ast/` or `/fs/`). `make -C lab provd-log` shows each request and its answer.

More lab behaviours that also affect real PBXs are listed in
[`lab/README.md`](../lab/README.md#lab-behaviors-worth-knowing-they-also-affect-the-app).
