# Scenarios

Scripted phone tests in YAML. They run in the app (toolbar **▶ Scenarios**) or headless with
`svst-cli`, which writes JUnit XML and HTML reports for CI. The files here are examples for
the lab (`lab/`); they use inline phones built from the lab presets, so they run on a fresh
config:

```sh
make -C lab up
make scenarios                       # = bin/svst-cli run --lab ... scenarios/; reports in bin/reports/
bin/svst-cli run --lab -v -run 'DTMF' scenarios/
```

## File format

A file holds one or more scenarios, separated by `---`.

```yaml
name: Blind transfer                  # unique in the file (default: file name #n)
description: A calls B, then transfers B to C.
timeout: 2m                           # whole scenario (default 3m)
phones:
  a: { profile: lab-ast-udp, account: lab-1001 }                   # inline: added for the run
  b: { profile: lab-ast-udp, account: lab-1002, auto_answer: true }
  c: "Phone 3"                                                     # a workspace phone, by name or ID
steps:
  - a.dial: ${b.ext}
  - a,b.expect_audio                  # several phones: a,b — or both (2 phones) / all
  - a.transfer: ${c.ext}
  - a.expect_idle: { within: 10s }
  - c.expect_audio: { from: b, within: 10s }
  - c.hangup
```

**Phones.** Aliases are lower-case (`a`, `caller`, `pbx_b`). A string names a phone of the
current workspace (in svst-cli: `--workspace`, default the active one). A mapping with
`profile` and `account` (IDs from the config) makes an inline phone for the run. It also accepts
`name`, `lines` (1–4, default 2), `auto_answer`, `early_media` and `register: false` (don't wait
for registration, e.g. to test a failure). `{ phone: "Phone 1", register: false }` does the
same for a workspace phone.

**Emulated phones.** `model` (an ID such as `yealink-t28p`, `cisco-7960`, `polycom-ip331`;
the list is in the app's Model menu and `docs/user-guide.md`) makes an inline phone act like
that desk phone: its User-Agent, check-sync, intercom auto-answer and keys. It also takes `mac`
(default: generated from the vendor prefix), `module_type`, `modules` (expansion modules),
`blf_list` (one RFC 4662 list subscription for all BLF keys) and `keys`:

```yaml
  boss:
    profile: lab-ast-udp
    account: lab-1005
    model: yealink-t28p
    keys:
      - { key: 7, blf: "1006", label: Sales, pickup: "**" }   # short form: <kind>: <value>
      - { key: 8, kind: presence, value: "1006" }
      - { module: 1, key: 1, speeddial: "9196" }              # module 1 needs modules: 1
      - { key: 9, kind: dnd }
```

Kinds: `line`, `blf`, `presence`, `speeddial`, `voicemail`, `park`, `intercom`, `dnd`. `key` is
1-based across the phone's line and programmable keys (on a module: across its pages).
Line keys nobody assigns follow the phone's lines.

**Provisioned phones.** With `provisioning`, a phone with a `model` gets its server, account
and keys from the model's config files instead, like the real phone (no `profile` or `account`
needed; a `profile` still supplies media and codecs):

```yaml
  desk:
    model: grandstream-gxp2120
    mac: "00:0b:82:f0:00:06"
    provisioning: http://${env.LAB_BIND_IP:-127.0.0.1}:8780/fs/      # or tftp://, ftp://, file:///dir/
  desk2:
    model: yealink-t28p
    provisioning:
      dhcp: { 66: "tftp://10.0.0.5/" }     # simulated DHCP options (no packets are sent)
      user: prov                           # server login; password: is kept in memory only
      overrides: { account.1.transport: 2 }
  desk3:
    model: cisco-7960
    provisioning: { files: [SIPDefault.cnf, SIP000D28A00002.cnf] }    # imported files
```

Other keys: `discovery`, `interface`, `password`, `ca_file`, `client_cert`, `client_key`,
`insecure`. Only `${env.NAME}` (with an optional `:-default`) works in provisioning values.
`scenarios/lab-provisioning.yaml` has lab examples.

Before the first step, each phone must be registered (unless `register: false`) with every line idle.
When the scenario ends, passed or failed, its calls are hung up.

**Steps** are `target.action: value` or `target.action: { arg: value, ... }`. A plain value sets
the action's main argument (shown first below). `line` is 1-based. Without it, a step uses the phone's
*current line*: the line of its last `dial`, `answer` or `expect_ringing`, or of the last step that gave `line`.

**Variables** in values: `${b.ext}` (user part), `${b.domain}`, `${b.identity}`, `${b.uri}`,
`${b.name}`, `${b.id}`, and `${env.NAME}` for environment variables.

**Durations**: `500ms`, `3s`, `2m`, or a plain number of seconds.

### Actions

`pbx_command` and `expect_pbx_event` use the app's PBX console connections; a
step connects when needed and a scenario closes the connections it opened. See
`lab-pbx.yaml`.

| Action | Arguments | |
|---|---|---|
| `wait` | **for** | Pause (no phone: `- wait: 2s`) |
| `dial` | **to**, line | Number or `sip:` URI; uses a free line |
| `answer` | line | Answers the ringing line |
| `hangup` | line | Hangs up, declines or cancels |
| `hold` / `unhold` | line | re-INVITE sendonly / sendrecv (not on WebRTC) |
| `send_dtmf` | **digits**, mode, line | mode `rfc4733`, `inband`, `info` (default: the profile's) |
| `transfer` | **to**, line | Blind transfer (REFER) |
| `attended_transfer` | **with**, line | Joins the far ends of `line` and line `with` (REFER + Replaces) |
| `reinvite` | **codec**, line | Switch codec (`pcmu`, `g722`, …) or refresh (no codec) |
| `auto_answer` / `early_media` | **on** | Switch the phone's setting (put back after the run) |
| `press_key` | **key**, module | Emulated phone: press a key (BLF/presence/speed dial dial out; a ringing BLF key with `pickup` picks up; a line key answers or resumes; DND toggles) |
| `dnd` | **on** | Emulated phone: do-not-disturb (calls get 486); turned off after the run |
| `provision` | | Provisioned phone: fetch the files again and restart with them (check with `expect_provisioned`) |
| `pbx_command` | **cmd**, **conn**, expect, ok, within | No phone. Sends a command on a PBX console connection (`lab-ast-ami`, `lab-ast-ari`, `lab-fs-esl`, or your own): the console's syntax, read-only unless the connection allows changes. Fails unless the PBX says OK (`ok: false`: unless it refuses, a read-only refusal included) and the answer contains `expect`. With `within`, sends it again (every 250 ms) until the answer is right |

### Expectations

Each waits up to `within` (default in brackets) for the condition, then fails with what it last saw.

| Expectation | Arguments | Passes when |
|---|---|---|
| `expect_registered` (15s) | within | registered |
| `expect_registration` (15s) | **status**, code, within | `registered`, `registering`, `failed` or `offline` (and the SIP code) |
| `expect_ringing` (5s) | within, line | a line rings (it becomes the current line) |
| `expect_ringback` (5s) | within, line | our call is ringing at the far end |
| `expect_connected` / `expect_held` (5s) | within, line | the line is connected / on hold (by us) |
| `expect_idle` (5s) | **last**, within, line | the line is idle; `last` must appear in how the call ended |
| `expect_audio` (5s) | **from**, tx, within, line | the beacon is heard now: `from: peer` (default: any of our phones) or an alias, or `from: echo` (our own beacon coming back, e.g. from the echo test `9196`). With `tx: true` (default), the far end must hear us too (or echo it) |
| `expect_early_media` (5s) | **from**, within, line | beacon heard as early media (before the answer) |
| `expect_dtmf` (5s) | **digits**, method, within, line | digits received (`method`: `any`, `rfc4733`, `inband`, `info`) |
| `expect_codec` (5s) | **codec**, within, line | the call uses this codec |
| `expect_mos` (15s) | **min**, direction, within, line | estimated MOS ≥ min (`rx`, `tx` or `both`; needs RTCP) |
| `expect_transfer` (10s) | **contains**, within, line | a transfer we started reports this text |
| `expect_timer` (2m) | **refreshes**, within, line | the session timer was refreshed at least this many times |
| `expect_key` (5s) | **lamp**, key, module, within | an emulated phone's key lamp: `off`, `idle`, `ringing`, `busy`, `held`, `offline`, `on`, `error` |
| `expect_mwi` (10s) | **waiting**, new, within | message-summary says waiting (default `true`), with at least `new` new messages |
| `expect_subscription` (10s) | **event**, target, status, within | a SUBSCRIBE (`dialog`, `presence`, `message-summary`) is `active` (or the given status) |
| `expect_check_sync` (10s) | **action**, count, within | the PBX sent check-sync (`count` times, default 1); action `fetch`, `fetch+reboot`, `reboot`, `re-register` |
| `expect_intercom` (5s) | within, line | a line was answered automatically as an intercom call |
| `expect_sip` (5s) | **header**, contains, method, dir, status, within | the phone sent (`dir: out`) or got (`in`, default) a `method` request (default `INVITE`; with `status`, a response) during the run whose `header` contains the text; without `header`, the whole message must contain it |
| `expect_pbx_event` (5s) | **name**, **conn**, contains, phone, within | No phone. Since the scenario started, `conn` got an event called `name` (case ignored) whose text contains `contains` and that is about phone `phone` (by Call-ID or channel name). Connect early (e.g. with a `pbx_command`): events from before the connection are not seen |
| `expect_provisioned` (30s) | **status**, file, max_warnings, within | the last provisioning run: `usable` (default: `ok` or `warnings`), `ok`, `warnings` or `failed`; `file` was fetched; at most `max_warnings` warnings |

## svst-cli

```
svst-cli run [flags] FILE|DIR...    exit 0 all passed, 1 a scenario failed, 2 usage / invalid files
svst-cli provision -model ID (-url URL | -file F... | -dhcp 66=URL) [-mac M] [-show] [-v] [-json]
                                    fetch and check a model's provisioning files; exit 1 if not usable
svst-cli check FILE|DIR...          validate only
svst-cli actions
```

| Flag | |
|---|---|
| `--lab` | use the lab presets (passwords in memory), ignoring any config |
| `--config DIR` | copy this config folder (default: the app's); runs never change it |
| `--workspace NAME` | the workspace whose phones scenarios name |
| `--junit FILE`, `--html FILE` | reports; failed scenarios include their SIP messages |
| `--artifacts DIR` | each scenario's SIP messages as `.pcap` and `.txt` |
| `-run REGEX` | only scenarios whose name matches |
| `-v`, `--debug` | print steps as they run / SIP and media logs |
| `--timeout D` | override every scenario's timeout |
| `--title TEXT` | report title |

When svst-cli uses your config, passwords come from the OS keychain or `passwords.INSECURE.toml`
as in the app. In CI, use `--lab` or a config with an insecure password file.
