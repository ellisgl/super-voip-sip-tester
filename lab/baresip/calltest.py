#!/usr/bin/env python3
"""svst lab call test: two baresip phones call each other through a lab PBX.

Each phone sends its own sine tone (caller 700 Hz, callee 1300 Hz) and records what it hears.
WS/WSS are not covered here: libre always connects to path "/" (Asterisk serves "/ws"), and
FreeSWITCH uses WebRTC media (DTLS-SRTP + ICE) towards every WS/WSS phone. WS/WSS calls are
tested by the WebRTC reference client instead (make webrtctest).

A case passes when the call is established on both sides, the negotiated codec/encryption
match, and each side hears the *other* side's tone (echo cases: the caller hears its own).

Runs inside the lab baresip container (host network). Usage:
  calltest [--host 127.0.0.1] [--only asterisk|freeswitch] [--filter TEXT] [--secs 4] [--list] [-v]
"""
import argparse
import json
import math
import os
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
import wave

CA = "/lab/certs/ca.crt"
PBX = {
    "asterisk": {"udp": 5060, "tcp": 5060, "tls": 5061, "ws": 8088, "wss": 8089},
    "freeswitch": {"udp": 5090, "tcp": 5090, "tls": 5091, "ws": 5066, "wss": 7443},
}
WS_PATH = {"asterisk": "/ws", "freeswitch": "/"}
TONE = {"caller": 700, "callee": 1300}


# name, pbx, caller(ext, transport, extra), callee(ext, transport, extra) or None, dial, expect
# expect: codec = encoder each side should use (caller, callee); srtp = True/False
def cases():
    out = []
    for pbx in ("asterisk", "freeswitch"):
        out += [
            (f"{pbx} udp pcmu", pbx, ("1001", "udp", "audio_codecs=PCMU"), ("1005", "udp", "audio_codecs=PCMU"), "1005", ("PCMU", "PCMU"), False),
            (f"{pbx} udp opus", pbx, ("1001", "udp", "audio_codecs=opus/48000/2"), ("1005", "udp", "audio_codecs=opus/48000/2"), "1005", ("opus", "opus"), False),
            (f"{pbx} udp g722", pbx, ("1001", "udp", "audio_codecs=G722/16000/1"), ("1005", "udp", "audio_codecs=G722/16000/1"), "1005", ("G722", "G722"), False),
            (f"{pbx} transcode opus->pcmu", pbx, ("1001", "udp", "audio_codecs=opus/48000/2"), ("1005", "udp", "audio_codecs=PCMU"), "1005", ("opus", "PCMU"), False),
            (f"{pbx} transcode g722->pcma", pbx, ("1001", "udp", "audio_codecs=G722/16000/1"), ("1005", "udp", "audio_codecs=PCMA"), "1005", ("G722", "PCMA"), False),
            (f"{pbx} tcp pcmu", pbx, ("1002", "tcp", "audio_codecs=PCMU"), ("1006", "tcp", "audio_codecs=PCMU"), "1006", ("PCMU", "PCMU"), False),
            (f"{pbx} tls sdes-srtp", pbx, ("2001", "tls", "audio_codecs=PCMU;mediaenc=srtp-mand"), ("2005", "tls", "audio_codecs=PCMU;mediaenc=srtp-mand"), "2005", ("PCMU", "PCMU"), True),
            (f"{pbx} cross udp->tls-srtp", pbx, ("1001", "udp", "audio_codecs=PCMU"), ("2005", "tls", "audio_codecs=PCMU;mediaenc=srtp-mand"), "2005", ("PCMU", "PCMU"), None),
            (f"{pbx} echo 9196", pbx, ("1001", "udp", "audio_codecs=PCMU"), None, "9196", ("PCMU", None), False),
        ]
    return out


# ---------------------------------------------------------------- baresip control
class Phone:
    def __init__(self, role, pbx, host, ext, transport, extra, sip_port, ctrl_port, rtp_ports, verbose):
        self.role, self.ext, self.verbose = role, ext, verbose
        self.dir = tempfile.mkdtemp(prefix=f"bs-{role}-")
        self.rx = os.path.join(self.dir, "rx.wav")
        self.events, self.lock = [], threading.Lock()
        port = PBX[pbx][transport]
        proxy = f"sip:{host}:{port};transport={transport}"
        aor = f"<sip:{ext}@{host};transport={transport}>"
        params = [f"auth_pass=lab-{ext}", "regint=120"]
        if role == "callee":
            params.append("answermode=auto")
        params += [p for p in extra.split(";") if p]
        params.append(f'outbound="{proxy}"')
        with open(os.path.join(self.dir, "accounts"), "w") as f:
            f.write(aor + ";" + ";".join(params) + "\n")
        with open(os.path.join(self.dir, "config"), "w") as f:
            f.write(f"""poll_method epoll
net_interface {host}
sip_listen {host}:{sip_port}
sip_cafile {CA}
sip_verify_server yes
audio_player aufile,{self.rx}
audio_source ausine,{TONE[role]}
audio_alert aufile,/dev/null
ausrc_srate 48000
auplay_srate 48000
ausrc_channels 1
auplay_channels 1
rtp_ports {rtp_ports}
ctrl_tcp_listen 127.0.0.1:{ctrl_port}
module_path /usr/local/lib/baresip/modules
module auresamp.so
module g711.so
module g722.so
module opus.so
module ausine.so
module aufile.so
module srtp.so
module dtls_srtp.so
module ice.so
module stun.so
module_app account.so
module_app menu.so
module_app ctrl_tcp.so
""")
        self.log = open(os.path.join(self.dir, "baresip.log"), "w")
        self.proc = subprocess.Popen(["baresip", "-f", self.dir], cwd=self.dir,
                                     stdin=subprocess.DEVNULL, stdout=self.log, stderr=subprocess.STDOUT)
        self.sock = None
        for _ in range(50):
            try:
                self.sock = socket.create_connection(("127.0.0.1", ctrl_port), timeout=1)
                break
            except OSError:
                time.sleep(0.1)
        if not self.sock:
            raise RuntimeError(f"{role}: baresip control port did not open")
        self.sock.settimeout(None)
        threading.Thread(target=self._reader, daemon=True).start()

    def _reader(self):
        buf = b""
        while True:
            try:
                chunk = self.sock.recv(65536)
            except OSError:
                return
            if not chunk:
                return
            buf += chunk
            while b":" in buf:  # netstrings: <len>:<json>,
                n, _, rest = buf.partition(b":")
                if not n.isdigit() or len(rest) < int(n) + 1:
                    break
                msg, buf = rest[: int(n)], rest[int(n) + 1:]
                try:
                    ev = json.loads(msg)
                except ValueError:
                    continue
                if self.verbose:
                    print(f"    [{self.role}] {ev.get('type') or ev.get('response')} {ev.get('param', '')}")
                with self.lock:
                    self.events.append(ev)

    def cmd(self, command, params=""):
        m = json.dumps({"command": command, "params": params, "token": command}).encode()
        self.sock.sendall(b"%d:%s," % (len(m), m))

    def wait(self, *types, timeout=10.0):
        end = time.time() + timeout
        while time.time() < end:
            with self.lock:
                for ev in self.events:
                    if ev.get("type") in types:
                        return ev
            time.sleep(0.05)
        return None

    def registered(self, timeout=10.0):
        # REGISTER_OK can fire before we attach to ctrl_tcp, so also check the log
        end = time.time() + timeout
        while time.time() < end:
            if self.wait("REGISTER_OK", timeout=0.1) or "} 200 OK" in self.logtext():
                return True
            if "failed to register" in self.logtext():
                return False
        return False

    def logtext(self):
        if not self.log.closed:
            self.log.flush()
        with open(os.path.join(self.dir, "baresip.log"), errors="replace") as f:
            return f.read()

    def stop(self):
        try:
            self.cmd("quit")
        except OSError:
            pass
        try:
            self.proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            self.proc.send_signal(signal.SIGKILL)
        if self.sock:
            self.sock.close()
        self.log.close()


# ---------------------------------------------------------------- audio analysis
def goertzel(samples, sr, freq):
    k = 2 * math.cos(2 * math.pi * freq / sr)
    s1 = s2 = 0.0
    for x in samples:
        s0 = x + k * s1 - s2
        s2, s1 = s1, s0
    return s1 * s1 + s2 * s2 - k * s1 * s2


def hears(path, want, others):
    """True if `want` Hz clearly dominates `others` (and ringback 440/480) in the recording."""
    if not os.path.exists(path):
        return False, "no recording"
    w = wave.open(path)
    sr, ch, n = w.getframerate(), w.getnchannels(), w.getnframes()
    data = struct.unpack("<%dh" % (n * ch), w.readframes(n))[::ch]
    seg = data[len(data) // 2: len(data) // 2 + sr]  # 1 s from the middle of the call
    if len(seg) < sr // 2:
        return False, "recording too short"
    rms = math.sqrt(sum(x * x for x in seg) / len(seg))
    p_want = goertzel(seg, sr, want)
    p_other = max(goertzel(seg, sr, f) for f in list(others) + [440, 480])
    ratio = p_want / max(p_other, 1.0)
    ok = rms > 200 and ratio > 50
    return ok, f"{want}Hz rms={rms:.0f} ratio={ratio:.0f}"


# ---------------------------------------------------------------- runner
def run_case(case, host, secs, verbose):
    name, pbx, caller_spec, callee_spec, dial, codecs, srtp = case
    phones = []
    try:
        caller = Phone("caller", pbx, host, *caller_spec, 15060, 4444, "30000-30049", verbose)
        phones.append(caller)
        callee = None
        if callee_spec:
            callee = Phone("callee", pbx, host, *callee_spec, 15070, 4445, "30050-30099", verbose)
            phones.append(callee)
        for p in phones:
            if not p.registered(timeout=10):
                return False, f"{p.role} {p.ext}: registration failed"
        caller.cmd("dial", f"sip:{dial}@{host}")
        for p in phones:
            if not p.wait("CALL_ESTABLISHED", timeout=10):
                return False, f"{p.role}: call not established"
        time.sleep(secs)
        caller.cmd("hangup")
        for p in phones:
            p.wait("CALL_CLOSED", timeout=5)

        notes = []
        # codecs / encryption, from the baresip logs
        for p, codec in zip(phones, codecs):
            log = p.logtext()
            if codec and f"Set audio encoder: {codec}" not in log:
                enc = [l.split(":", 2)[-1].strip() for l in log.splitlines() if "Set audio encoder" in l]
                return False, f"{p.role}: expected {codec}, got {enc or 'none'}"
            want_srtp = srtp if srtp is not None else ("srtp-mand" in (caller_spec if p is caller else callee_spec)[2])
            has_srtp = any(k in log for k in ("SRTP is Enabled", "dtls_srtp: ", "srtp: audio"))
            if want_srtp and not has_srtp:
                return False, f"{p.role}: SRTP not enabled"
        # audio
        if callee:
            ok1, d1 = hears(caller.rx, TONE["callee"], [TONE["caller"]])
            ok2, d2 = hears(callee.rx, TONE["caller"], [TONE["callee"]])
            notes += [f"caller hears {d1}", f"callee hears {d2}"]
            if not (ok1 and ok2):
                return False, "no/one-way audio: " + "; ".join(notes)
        else:
            ok1, d1 = hears(caller.rx, TONE["caller"], [TONE["callee"]])
            notes.append(f"caller hears own {d1}")
            if not ok1:
                return False, "no echo audio: " + d1
        return True, "; ".join(notes)
    except Exception as e:  # noqa: BLE001
        return False, f"{type(e).__name__}: {e}"
    finally:
        for p in phones:
            p.stop()
            if verbose:
                print(f"    ---- [{p.role}] baresip log (last 40 lines)")
                for line in p.logtext().splitlines()[-40:]:
                    print(f"    | {line}")
            shutil.rmtree(p.dir, ignore_errors=True)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default=os.environ.get("LAB_BIND_IP", "127.0.0.1"))
    ap.add_argument("--only", choices=list(PBX))
    ap.add_argument("--filter", default="")
    ap.add_argument("--secs", type=float, default=4)
    ap.add_argument("--list", action="store_true")
    ap.add_argument("-v", "--verbose", action="store_true")
    a = ap.parse_args()

    selected = [c for c in cases() if (not a.only or c[1] == a.only) and a.filter in c[0]]
    if a.list:
        print("\n".join(c[0] for c in selected))
        return
    failed = 0
    for c in selected:
        t0 = time.time()
        ok, detail = run_case(c, a.host, a.secs, a.verbose)
        failed += not ok
        print(f"{'PASS' if ok else 'FAIL'}  {c[0]:<34} {time.time() - t0:4.1f}s  {detail}", flush=True)
    print(f"\n{len(selected) - failed}/{len(selected)} passed")
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
