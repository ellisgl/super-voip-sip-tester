# svst lab

Docker Compose setup with **Asterisk** and **FreeSWITCH**, with every SIP transport enabled, plus two reference
test clients and a provisioning server (`provd/`) for the emulated desk phones. It is used to develop and test Super VoIP SIP Tester. This is lab-only infrastructure: nothing in `lab/`
is shipped with the app, and lab images may include GPL or closed modules such as G.729 and Digium's Opus.

Requires Linux with Docker. Every container uses **host networking**.

New to the lab? Start with the walkthrough in [docs/lab.md](../docs/lab.md): first call, what to try,
using the lab from another machine, and troubleshooting. This page is the reference.

```bash
make -C lab up          # generate certs (first run), build Asterisk, start both PBXs and provd, show status
make -C lab test        # smoke + calltest + webrtctest + probe + dhcptest (about 5 minutes)
make -C lab smoke       # REGISTER with digest auth over every transport on both PBXs
make -C lab calltest    # baresip SIP calls with audio checks (codecs, transcoding, SRTP, echo)
make -C lab webrtctest  # headless Chromium + JsSIP WebRTC calls over WS/WSS
make -C lab probe       # our own Go stack (cmd/svst-probe): 10 registrations + 38 calls incl. G.729 and WebRTC; needs Go + libopus-dev
make -C lab dhcptest    # emulated phones' DHCP discovery, on the isolated lab network
make -C lab logs        # follow PBX logs
make -C lab ast-cli     # Asterisk CLI      (pjsip set logger on)
make -C lab fs-cli      # FreeSWITCH CLI    (sofia global siptrace on)
make -C lab down
make -C lab reset       # down + delete generated certs
```

Pass options to a test with `ARGS`, e.g. `make -C lab calltest ARGS='--only asterisk --filter opus -v'`.
`-v` prints client events and logs.

The first `up` compiles Asterisk (about 12 minutes), and the first `calltest`/`webrtctest` build their
client images. Copy `.env.example` to `.env` to change the bind IP or versions.

## Versions

| Component | Version | Base |
|---|---|---|
| Asterisk | **24.0.0** (`ASTERISK_VERSION=24-current`, latest LTS), built from source with Digium `codec_opus` and `asterisk-g72x` G.729 (bcg729) | Debian 13 (trixie) |
| FreeSWITCH | **1.11.5** (`ghcr.io/patrickbaus/freeswitch-docker:1.11.5`) + **mod_bcg729** (G.729 encode/decode, bcg729 1.1.1) instead of the passthrough-only `mod_g729` | Alpine (upstream image) |
| baresip / libre | **4.14.0**, built from source | Debian 13 (trixie) |
| WebRTC client | Chromium from **Playwright 1.66.1**, **JsSIP 3.15.1**, run with **Bun 1.5.0** | Ubuntu 24.04 (Playwright image) |

`ASTERISK_VERSION` also accepts `22-current`, `20-current` or an exact release such as `20.22.0`.

### Bind address
`LAB_BIND_IP` is the address the PBXs listen on **and** the address they advertise in SIP Contact
headers and SDP. So it must be a real address, **not `0.0.0.0`**. Keep the default `127.0.0.1` for
local testing (the lab passwords are public). To test from other machines or desk phones, set your
LAN IP (e.g. `192.168.12.220`), run `make certs FORCE=1`, and point clients at that IP.

## Endpoints

| | Asterisk | FreeSWITCH |
|---|---|---|
| SIP UDP / TCP | `127.0.0.1:5060` | `127.0.0.1:5090` |
| SIP TLS | `127.0.0.1:5061` | `127.0.0.1:5091` |
| WS | `ws://127.0.0.1:8088/ws` | `ws://127.0.0.1:5066` |
| WSS | `wss://127.0.0.1:8089/ws` | `wss://127.0.0.1:7443` |
| Trunks (Phase 7) | endpoints `fs-udp`, `fs-tcp`, `fs-tls`, `fs-g729` | profile `trunks`: UDP/TCP `5092`, TLS `5093`; gateways `ast-*` |
| RTP | 10000–10999 | 20000–20999 |
| Provisioning (provd) | TFTP 6969, HTTP 8780, HTTPS 8781, FTP 2121, under `/ast/` | the same server, under `/fs/` |
| Control (`LAB_BIND_IP`) | AMI 5038: `lab` / `lab-ami`, read-only `lab-ro` / `lab-ro`; ARI `http://…:8088/ari`: `lab` / `lab-ari`, app `lab-ari` (ext. 9190) | ESL 8021, `ClueCon` (ACL `lab_esl`) |

Also on Asterisk: **TLS with a required client certificate on `127.0.0.1:5063`** (the client cert is
`certs/client.crt` / `client.key`, signed by the lab CA), and **IPv6** UDP/TCP on `[::1]:5060`.
FreeSWITCH has an IPv6 profile (`internal-ipv6`) on `[::1]:5090` for UDP/TCP. `LAB_BIND_IP6` (default `::1`)
sets the IPv6 address; the Asterisk entrypoint is baked into the image, so rebuild after changing it
(`docker compose up -d --build`).

Stop any other PBX or softphone that uses these ports before `make up`.

## Extensions (same on both PBXs)

Password for every extension: **`lab-<extension>`** (e.g. 1001 → `lab-1001`). Any SIP domain is accepted;
`127.0.0.1` is the simplest.

| Extensions | Type | Media |
|---|---|---|
| 1001–1008 | Plain | RTP over UDP/TCP/TLS (and WS on Asterisk; see below) |
| 2001–2008 | Secure | SDES-SRTP. Asterisk requires TLS for these extensions |
| 3001–3008 | WebRTC | DTLS-SRTP + ICE + AVPF + rtcp-mux, over WS/WSS |
| 9196 | Echo test | |
| 9197 | 1004 Hz tone | Receive-path check |
| 9198 | DTMF readback | Enter digits, end with `#`. They come back as DTMF; Asterisk also speaks them |
| 9199 | Hold music | |
| 6*n*100x | The other PBX's 100x over trunk *n* | 1 UDP, 2 TCP, 3 TLS + SDES-SRTP, 4 G.729 only |
| 6919x | The other PBX's service number 919x | over the UDP trunk |
| 7100x | Out to the other PBX and back to this PBX's 100x | two trunk hops |
| 8100x | Intercom to 100x (auto-answer headers) | |
| \*\*100x | Directed pickup of 100x's ringing call | Asterisk only |
| 9195 | Leave a voicemail in your own box (message waiting) | Asterisk only |

**Trunks between the PBXs:** FreeSWITCH's `trunks` profile registers one gateway per
trunk to Asterisk (`ast-<t>` registers as `fs-<t>`, password `lab-trunk`); Asterisk calls
back through the registered contact and authenticates as FreeSWITCH user `ast-<t>`. Calls
over a trunk land in a `trunks` context on the far PBX, never in the phones' context.
Both PBXs mark each hop with `X-Lab-Trunk: <t>` and pass it on to the callee, so a phone
can tell which trunk a call crossed. Presence and BLF don't cross the trunks.

Any extension may call any other; the PBX bridges between media types (e.g. 1001 → 3001).

Codecs offered: Opus, G.722, G.711 μ/A, G.729.
- **Asterisk** transcodes all of them.
- **FreeSWITCH** transcodes all of them too: the lab image uses `mod_bcg729` (stock `mod_g729` is
  passthrough only, so G.729 would work only if both call legs used it).

## Verified (December 2026, `make test`: 34/34 reference checks + 48/48 probe checks)

Each phone sends its own tone (caller 700 Hz, callee 1300 Hz), and each side must hear the **other** side's
tone, so one-way audio and ringback can't pass as audio.

| Check | Asterisk 24.0.0 | FreeSWITCH 1.11.5 | Client |
|---|---|---|---|
| REGISTER over UDP / TCP / TLS / WS / WSS (certificates verified against lab CA) | ✅ | ✅ | `smoke` |
| UDP call: PCMU, Opus, G.722 | ✅ | ✅ | baresip |
| Transcoding Opus→PCMU, G.722→PCMA | ✅ | ✅ | baresip |
| TCP call | ✅ | ✅ | baresip |
| TLS + SDES-SRTP call (AES_CM_128_HMAC_SHA1_80) | ✅ | ✅ | baresip |
| Plain UDP → SRTP-over-TLS call (PBX bridges RTP↔SRTP) | ✅ | ✅ | baresip |
| Echo test 9196 | ✅ | ✅ | baresip, WebRTC |
| WebRTC over WS and WSS (Opus, DTLS-SRTP, ICE) | ✅ | ✅ | WebRTC |
| G.729 calls (UDP, TCP→UDP, echo) | ✅ | ✅ | probe |
| Transcoding G.729→G.722 | ✅ | ✅ (mod_bcg729) | probe |
| Everything above again with our Go stack (sipgo + diago), incl. WebRTC↔UDP mixed calls | ✅ | ✅ | probe |

## Lab behaviors worth knowing (they also affect the app)

- **FreeSWITCH treats WS/WSS as WebRTC.** For calls *to* a phone registered over WS/WSS, it always offers
  DTLS-SRTP + ICE + AVPF media, whatever the extension. A WS/WSS phone on FreeSWITCH must do WebRTC media.
- **Asterisk serves SIP WebSockets only at `/ws`.** Clients that always connect to `/` (libre/baresip)
  cannot use Asterisk WS/WSS.
- **Reusing the registration connection (FreeSWITCH).** 1xxx/2xxx users have
  `sip-force-contact=NDLB-connectile-dysfunction`, so FreeSWITCH sends calls back over the TCP/TLS connection
  the phone registered on, like Asterisk's `rewrite_contact=yes`. Without it, FreeSWITCH opens a new connection
  to the phone, which softphones can't accept. It is *not* set on 3xxx: FreeSWITCH handles WS/WSS itself, and
  JsSIP's Contact says `transport=ws` even over WSS, which the rewrite would break.
- **FreeSWITCH IPv6 calls need two workarounds**, both in the lab config:
  - `enable-soa=false` on the `internal-ipv6` profile. With SOA on, sofia-sip builds the answer's `o=` line
    itself. It treats `::1` as "local" and looks for another IPv6 address on the host. On a host with no
    global IPv6 address it finds none, and the caller gets "500 Cannot Get IP Address for Session Description".
    A real (non-loopback) `LAB_BIND_IP6` may also avoid it, but that wasn't tested.
  - No DNS in the container (`freeswitch/resolv.conf`). mod_sofia calls `gethostbyname()` on a contact host
    without a dot, which includes every IPv6 contact (`[::1]:5060;…`). With systemd-resolved on the host,
    that single-label lookup took 5 s per call before the bridge.
- **FreeSWITCH loses audio after a second re-INVITE that changes the sample rate.** Switching one leg
  opus → PCMU → G.722 (or G.722 → PCMU) leaves the bridged leg hearing noise or its own audio, although
  FreeSWITCH reports the right read codec. A single switch, or switches between 8 kHz codecs, work. Asterisk
  handles every sequence.
- **FreeSWITCH codec offers.** By default FreeSWITCH offers the callee only the caller's codec, so it never
  transcodes. The lab dialplan bridges with `absolute_codec_string` set to the full lab codec list.

## Test clients

- **baresip** (`baresip/`, `calltest.py`): two baresip processes per case, controlled over `ctrl_tcp`.
  - Covers UDP/TCP/TLS, codecs, SRTP and echo.
  - Notes for 4.x: it ignores loopback unless `net_interface` is set to the IP. Codecs need their full rate,
    e.g. `opus/48000/2` and `G722/16000/1`; a bare name silently means "all codecs". `auresamp` must be loaded.
- **WebRTC** (`webrtc/`): two Chromium pages with JsSIP.
  - The tone comes from WebAudio, and the receiving side measures it with an `AnalyserNode`.
  - Chromium runs with `--allow-loopback-in-peer-connection` and with
    `--disable-features=WebRtcHideLocalIpsWithMdns,LocalNetworkAccessChecks`. Local Network Access checks
    otherwise block connections to `127.0.0.1`.
  - Certificate errors are ignored here; certificate verification is covered by `smoke`.

## Certificates

`make certs` creates a lab CA, a client certificate (`client.crt`/`client.key`, for the mTLS port) and a server
certificate in `lab/certs/` (gitignored), with the SANs
`localhost`, `127.0.0.1`, `LAB_HOSTNAME` and `LAB_BIND_IP`.

- The CA has critical `basicConstraints` and `keyUsage`, which strict TLS stacks (Python 3.13+, Go) require.
- FreeSWITCH's DTLS certificate is a separate self-signed 4096-bit RSA key, because FreeSWITCH rejects shorter keys.
- Trust `lab/certs/ca.crt` in Super VoIP SIP Tester to test certificate verification.
- If certificate verification is on but the CA isn't trusted, the TLS/WSS connection must fail. That's a useful negative test.
- After changing `LAB_BIND_IP`, run `make certs FORCE=1`.
