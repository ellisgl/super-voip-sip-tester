#!/usr/bin/env python3
"""svst lab smoke test: REGISTER (with digest auth) over every transport on both PBXs.

Standard library only. TLS/WSS certificates are verified against lab/certs/ca.crt.
Usage: scripts/smoke.py [--host 127.0.0.1] [--only asterisk|freeswitch]
"""
import argparse
import base64
import hashlib
import os
import re
import socket
import ssl
import sys
import uuid

LAB = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CA = os.path.join(LAB, "certs", "ca.crt")

# (pbx, transport, port, ws_path, extension)
MATRIX = [
    ("asterisk", "udp", 5060, None, "1001"),
    ("asterisk", "tcp", 5060, None, "1002"),
    ("asterisk", "tls", 5061, None, "2001"),
    ("asterisk", "ws", 8088, "/ws", "3001"),
    ("asterisk", "wss", 8089, "/ws", "3002"),
    ("freeswitch", "udp", 5090, None, "1001"),
    ("freeswitch", "tcp", 5090, None, "1002"),
    ("freeswitch", "tls", 5091, None, "2001"),
    ("freeswitch", "ws", 5066, "/", "3001"),
    ("freeswitch", "wss", 7443, "/", "3002"),
]


def tls_ctx():
    ctx = ssl.create_default_context(cafile=CA)
    return ctx


class Conn:
    """One SIP flow over udp/tcp/tls/ws/wss."""

    def __init__(self, host, port, transport, ws_path):
        self.transport = transport
        self.host, self.port = host, port
        self.buf = b""
        if transport == "udp":
            self.s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
            self.s.connect((host, port))
        else:
            self.s = socket.create_connection((host, port), timeout=5)
            if transport in ("tls", "wss"):
                self.s = tls_ctx().wrap_socket(self.s, server_hostname=host)
        self.s.settimeout(5)
        if transport in ("ws", "wss"):
            self._ws_handshake(ws_path)
        self.local = "%s:%d" % self.s.getsockname()[:2]

    def _ws_handshake(self, path):
        key = base64.b64encode(os.urandom(16)).decode()
        req = (
            f"GET {path} HTTP/1.1\r\nHost: {self.host}:{self.port}\r\n"
            "Upgrade: websocket\r\nConnection: Upgrade\r\n"
            f"Sec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n"
            "Sec-WebSocket-Protocol: sip\r\n\r\n"
        )
        self.s.sendall(req.encode())
        resp = b""
        while b"\r\n\r\n" not in resp:
            chunk = self.s.recv(4096)
            if not chunk:
                raise ConnectionError("websocket handshake: connection closed")
            resp += chunk
        head, _, self.buf = resp.partition(b"\r\n\r\n")
        if b" 101 " not in head.split(b"\r\n")[0]:
            raise ConnectionError("websocket handshake: " + head.split(b"\r\n")[0].decode())

    def send(self, msg: str):
        data = msg.encode()
        if self.transport in ("ws", "wss"):
            mask = os.urandom(4)
            n = len(data)
            hdr = bytes([0x81])
            if n < 126:
                hdr += bytes([0x80 | n])
            elif n < 65536:
                hdr += bytes([0x80 | 126]) + n.to_bytes(2, "big")
            else:
                hdr += bytes([0x80 | 127]) + n.to_bytes(8, "big")
            data = hdr + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data))
        self.s.sendall(data) if self.transport != "udp" else self.s.send(data)

    def _recv_exact(self, n):
        while len(self.buf) < n:
            chunk = self.s.recv(65536)
            if not chunk:
                raise ConnectionError("connection closed")
            self.buf += chunk
        out, self.buf = self.buf[:n], self.buf[n:]
        return out

    def recv(self) -> str:
        if self.transport == "udp":
            return self.s.recv(65536).decode(errors="replace")
        if self.transport in ("ws", "wss"):
            while True:
                b0, b1 = self._recv_exact(2)
                n = b1 & 0x7F
                if n == 126:
                    n = int.from_bytes(self._recv_exact(2), "big")
                elif n == 127:
                    n = int.from_bytes(self._recv_exact(8), "big")
                payload = self._recv_exact(n)
                if b0 & 0x0F in (0x1, 0x2):
                    return payload.decode(errors="replace")
        # tcp/tls: headers + Content-Length body; skip CRLF keepalives
        while True:
            while b"\r\n\r\n" not in self.buf:
                chunk = self.s.recv(65536)
                if not chunk:
                    raise ConnectionError("connection closed")
                self.buf += chunk
            self.buf = self.buf.lstrip(b"\r\n")
            if b"\r\n\r\n" not in self.buf:
                continue
            head, _, rest = self.buf.partition(b"\r\n\r\n")
            m = re.search(rb"(?im)^(?:content-length|l)\s*:\s*(\d+)", head)
            clen = int(m.group(1)) if m else 0
            self.buf = rest
            self._recv_exact(clen)
            return head.decode(errors="replace")

    def close(self):
        try:
            self.s.close()
        except OSError:
            pass


def digest(user, password, method, uri, chal):
    params = dict(re.findall(r'(\w+)="?([^",]+)"?', chal))
    realm, nonce = params["realm"], params["nonce"]
    alg = params.get("algorithm", "MD5").upper()
    h = (lambda s: hashlib.sha256(s.encode()).hexdigest()) if alg == "SHA-256" else (
        lambda s: hashlib.md5(s.encode()).hexdigest())
    ha1 = h(f"{user}:{realm}:{password}")
    ha2 = h(f"{method}:{uri}")
    out = f'Digest username="{user}", realm="{realm}", nonce="{nonce}", uri="{uri}", algorithm={alg}'
    if "auth" in params.get("qop", "").split(","):
        nc, cnonce = "00000001", uuid.uuid4().hex[:16]
        resp = h(f"{ha1}:{nonce}:{nc}:{cnonce}:auth:{ha2}")
        out += f', qop=auth, nc={nc}, cnonce="{cnonce}", response="{resp}"'
    else:
        out += f', response="{h(f"{ha1}:{nonce}:{ha2}")}"'
    if "opaque" in params:
        out += f', opaque="{params["opaque"]}"'
    return out


def status(resp):
    first = resp.split("\r\n", 1)[0]
    m = re.match(r"SIP/2.0 (\d{3})", first)
    return (int(m.group(1)) if m else 0), first


def register(host, transport, port, ws_path, ext, expires=60):
    c = Conn(host, port, transport, ws_path)
    try:
        call_id, tag = uuid.uuid4().hex, uuid.uuid4().hex[:8]
        uri = f"sip:{host}"
        via_t = transport.upper()
        via_host = "smoke.invalid" if transport in ("ws", "wss") else c.local
        contact_host = "smoke.invalid" if transport in ("ws", "wss") else c.local

        def msg(cseq, exp, auth=None):
            lines = [
                f"REGISTER {uri} SIP/2.0",
                f"Via: SIP/2.0/{via_t} {via_host};branch=z9hG4bK{uuid.uuid4().hex[:12]};rport",
                "Max-Forwards: 70",
                f"From: <sip:{ext}@{host}>;tag={tag}",
                f"To: <sip:{ext}@{host}>",
                f"Call-ID: {call_id}",
                f"CSeq: {cseq} REGISTER",
                f"Contact: <sip:{ext}@{contact_host};transport={transport}>",
                f"Expires: {exp}",
                "User-Agent: svst-lab-smoke",
            ]
            if auth:
                lines.append(f"Authorization: {auth}")
            return "\r\n".join(lines + ["Content-Length: 0", "", ""])

        def transact(cseq, exp, auth=None):
            c.send(msg(cseq, exp, auth))
            while True:
                r = c.recv()
                code, first = status(r)
                if code >= 200 or code == 0:
                    return code, first, r

        code, first, r = transact(1, expires)
        if code in (401, 407):
            hdr = "WWW-Authenticate" if code == 401 else "Proxy-Authenticate"
            m = re.search(rf"(?im)^{hdr}\s*:\s*(.+)$", r)
            auth = digest(ext, f"lab-{ext}", "REGISTER", uri, m.group(1))
            code, first, r = transact(2, expires, auth)
            if code == 200:  # unregister, answering a fresh challenge if needed
                ucode, _, ur = transact(3, 0, auth)
                if ucode in (401, 407):
                    m = re.search(rf"(?im)^{hdr}\s*:\s*(.+)$", ur)
                    transact(4, 0, digest(ext, f"lab-{ext}", "REGISTER", uri, m.group(1)))
        return code, first
    finally:
        c.close()


TRUNKS = ["udp", "tcp", "tls", "g729"]


def trunks(wait=30):
    """The PBX-to-PBX trunks (Phase 7): every FreeSWITCH gateway is registered to Asterisk."""
    import subprocess
    import time

    def out(*cmd):
        try:
            return subprocess.run(cmd, capture_output=True, text=True, timeout=10).stdout
        except Exception as e:  # noqa: BLE001
            return f"{type(e).__name__}: {e}"

    deadline = time.time() + wait  # gateways register a few seconds after a restart
    while True:
        gws = out("docker", "exec", "svst-freeswitch", "fs_cli", "-x", "sofia status")
        contacts = out("docker", "exec", "svst-asterisk", "asterisk", "-rx", "pjsip show contacts")
        bad = [t for t in TRUNKS
               if not any(f"trunks::ast-{t}" in ln and "REGED" in ln for ln in gws.splitlines())
               or not any(f"fs-{t}/" in ln and "Avail" in ln for ln in contacts.splitlines())]
        if not bad or time.time() > deadline:
            break
        time.sleep(2)
    for t in TRUNKS:
        print(f"{'FAIL' if t in bad else 'PASS'}  trunk      {t:<4} FreeSWITCH gateway ast-{t} registered to Asterisk fs-{t}")
    return len(bad)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default=os.environ.get("LAB_BIND_IP", "127.0.0.1"))
    ap.add_argument("--only", choices=["asterisk", "freeswitch"])
    a = ap.parse_args()

    failed = 0
    for pbx, t, port, path, ext in MATRIX:
        if a.only and pbx != a.only:
            continue
        label = f"{pbx:<10} {t:<3} :{port:<5} ext {ext}"
        try:
            code, first = register(a.host, t, port, path, ext)
            ok = code == 200
        except Exception as e:  # noqa: BLE001 - report any transport failure
            ok, first = False, f"{type(e).__name__}: {e}"
        failed += not ok
        print(f"{'PASS' if ok else 'FAIL'}  {label}  {first}")
    if not a.only:
        failed += trunks()
    print(f"\n{'all passed' if not failed else f'{failed} failed'}")
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
