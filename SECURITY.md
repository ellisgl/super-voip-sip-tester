# Security

## Reporting a vulnerability

Please report it privately through GitHub: **Security → Report a vulnerability** on this
repository. Don't open a public issue. Say what is affected, how to reproduce it, and what
it lets an attacker do. You'll get an answer in the advisory thread.

Supported: the latest release (pre-releases included). Fixes go into the next release.

## What the app protects

svst is a test tool, but it connects to real PBXs with real credentials, and peers,
PBXs and provisioning servers send it data. It aims to:

- **Keep passwords out of files.** Account, PBX and provisioning-server passwords live in
  the OS keychain, or in memory for lab presets and provisioned accounts, never in the
  TOML config. Without a keychain, the app says so and uses `passwords.INSECURE.toml`.
- **Keep secrets out of what it writes.**
  - SIP log exports (text and pcap), scenario artifacts and reports replace digest
    `response=` values with `"(redacted)"`. Given the nonce, a response lets anyone
    guess passwords offline. The in-app log view keeps the whole message.
  - Provisioning logs and results drop the password from a URL's user info.
  - SIP log and PBX event exports are written readable by the user only.
- **Take any input without crashing.** Everything that reads what a peer, a PBX, a
  provisioning server or a shared file sends has a fuzz test (`make fuzz`). The readers
  have size limits.
- **Read-only PBX connections.**
  - A read-only connection sends only reading commands, one per console line: the
    fuzz tests check this on the wire bytes.
  - The lab presets are read-only by default.
  - The console warns when a connection to another host has no TLS (the event socket
    never has TLS), or skips certificate checks.
- **No local files on a server's say-so.** Files a provisioning file points to
  (`Profile_Rule_B`, `CONFIG_FILES`) may be on any server, but never `file://`, unless the
  profile itself is local, and then only inside its folder.
- **Write only where you chose.** Exports and reports go through a save dialog or a
  path you gave svst-cli. Scenario files are saved under the config folder with a checked
  name. Recordings go to the folder you set, with names built from sanitized parts.
- **Make certificate checks visible when they are off.** "Skip certificate verification"
  exists for SIP (TLS, WSS), PBX connections and provisioning. When it's on, the phone
  card says "certificate not verified", the PBX console warns, and provisioning adds a
  warning. The default is always to verify, with TLS 1.2 or later.
- **Never send DHCP on a host interface.** Lab DHCP runs only on the isolated lab network
  (`LabDHCPSubnet`). INFORM is opt-in, one packet, rate-limited. Unit tests send none.

## Known limits

- **The server build** (`make server`, `-tags server`) serves the UI over HTTP without
  authentication. It exists for the UI test, isn't packaged, binds to localhost and
  checks the Host header. Don't expose it.
- **The lab** uses fixed, published passwords and a self-signed CA. It binds to
  `LAB_BIND_IP` (default 127.0.0.1). Put it only on a network you trust.
- **TURN with credentials** doesn't work (diago/pion drop them), so only
  unauthenticated TURN can be used.
- **Emulated phones run what a PBX tells them**, as a real phone would. A provisioning
  server sets their accounts, keys and servers. A check-sync NOTIFY from the PBX makes
  them fetch their files again.

## Checks in CI

`make lint` runs govulncheck (known vulnerabilities) and staticcheck, here and in
`lab/provd`. `make test` runs the fuzz seeds, and the lab job runs with `-race`.
