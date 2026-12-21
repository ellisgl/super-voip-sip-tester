package siplog

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func msg(first, from, to, callID, body string) string {
	return first + "\r\n" +
		"Via: SIP/2.0/TCP 127.0.0.1:5060;branch=z9hG4bK1\r\n" +
		"From: <sip:" + from + "@lab>;tag=a\r\n" +
		"To: <sip:" + to + "@lab>\r\n" +
		"Call-ID: " + callID + "\r\n" +
		"CSeq: 1 INVITE\r\n" +
		"Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
}

func TestFrameTCP(t *testing.T) {
	r := NewRouter()
	a := NewLog(100)
	r.Register("a", "1001", "TLS", a)
	inv := msg("INVITE sip:1002@lab SIP/2.0", "1001", "1002", "c1", "v=0\r\n")
	ok := msg("SIP/2.0 200 OK", "1001", "1002", "c1", "")
	// Two messages in one write, plus a keep-alive, then one split in three.
	r.SIPTraceWrite("TCP", "127.0.0.1:40000", "127.0.0.1:5061", []byte("\r\n\r\n"+inv+inv))
	r.SIPTraceRead("TCP", "127.0.0.1:40000", "127.0.0.1:5061", []byte(ok[:10]))
	r.SIPTraceRead("TCP", "127.0.0.1:40000", "127.0.0.1:5061", []byte(ok[10:40]))
	if n := len(a.Since(0, "")); n != 2 {
		t.Fatalf("%d messages before the split one completes", n)
	}
	r.SIPTraceRead("TCP", "127.0.0.1:40000", "127.0.0.1:5061", []byte(ok[40:]))
	got := a.Since(0, "")
	if len(got) != 3 {
		t.Fatalf("got %d messages", len(got))
	}
	if got[0].Summary != "INVITE sip:1002@lab" || got[0].Raw != inv || got[0].Transport != "TLS" || got[0].Dir != "out" {
		t.Fatalf("bad first message: %+v", got[0])
	}
	if got[2].Status != 200 || got[2].Method != "INVITE" || got[2].Summary != "200 OK" || got[2].CallID != "c1" || got[2].Dir != "in" {
		t.Fatalf("bad response: %+v", got[2])
	}
	if s := a.Since(2, ""); len(s) != 1 || s[0].Seq != 3 {
		t.Fatalf("Since(2) = %+v", s)
	}
}

func TestAttribution(t *testing.T) {
	r := NewRouter()
	a, b := NewLog(100), NewLog(100)
	r.Register("a", "1001", "UDP", a)
	r.Register("b", "1002", "UDP", b)
	// A calls B through the PBX: A's INVITE out, B's INVITE in (from 1001 to 1002).
	r.SIPTraceWrite("UDP", "127.0.0.1:41000", "127.0.0.1:5060", []byte(msg("INVITE sip:1002@lab SIP/2.0", "1001", "1002", "a-leg", "")))
	r.SIPTraceRead("UDP", "127.0.0.1:42000", "127.0.0.1:5060", []byte(msg("INVITE sip:1002@127.0.0.1:42000 SIP/2.0", "1001", "1002", "b-leg", "")))
	// B answers: response out, To is B.
	r.SIPTraceWrite("UDP", "127.0.0.1:42000", "127.0.0.1:5060", []byte(msg("SIP/2.0 200 OK", "1001", "1002", "b-leg", "")))
	// After learning addresses, a message without a matching user still lands right.
	r.SIPTraceRead("UDP", "127.0.0.1:41000", "127.0.0.1:5060", []byte(msg("OPTIONS sip:x@lab SIP/2.0", "pbx", "x", "q", "")))
	if got := a.Since(0, ""); len(got) != 2 || got[0].CallID != "a-leg" || got[1].CallID != "q" {
		t.Fatalf("phone A log: %+v", got)
	}
	if got := b.Since(0, ""); len(got) != 2 || got[0].CallID != "b-leg" || got[1].Status != 200 {
		t.Fatalf("phone B log: %+v", got)
	}
	r.Unregister("a")
	r.SIPTraceRead("UDP", "127.0.0.1:41000", "127.0.0.1:5060", []byte(msg("OPTIONS sip:x@lab SIP/2.0", "pbx", "x", "q2", "")))
	if got := a.Since(0, ""); len(got) != 2 {
		t.Fatal("unregistered phone still logs")
	}
}

func TestLogBounded(t *testing.T) {
	l := NewLog(3)
	for range 5 {
		l.add(Message{})
	}
	got := l.Since(0, "")
	if len(got) != 3 || got[0].Seq != 3 || got[2].Seq != 5 {
		t.Fatalf("%+v", got)
	}
}

func TestExports(t *testing.T) {
	msgs := []Message{
		{Time: 1_700_000_000_123456, Dir: "out", Transport: "UDP", Local: "127.0.0.1:41000", Remote: "127.0.0.1:5060", Raw: msg("INVITE sip:1002@lab SIP/2.0", "1001", "1002", "c", "")},
		{Time: 1_700_000_000_223456, Dir: "in", Transport: "WSS", Local: "[::1]:41001", Remote: "[::1]:8089", Raw: msg("SIP/2.0 200 OK", "1001", "1002", "c", "")},
	}
	var txt bytes.Buffer
	if err := WriteText(&txt, msgs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(txt.String(), "in WSS [::1]:8089 -> [::1]:41001") {
		t.Fatalf("text export:\n%s", txt.String())
	}
	var pc bytes.Buffer
	if err := WritePCAP(&pc, msgs); err != nil {
		t.Fatal(err)
	}
	tcpdump, err := exec.LookPath("tcpdump")
	if err != nil {
		t.Skip("tcpdump not installed: pcap not validated")
	}
	f := filepath.Join(t.TempDir(), "x.pcap")
	if err := os.WriteFile(f, pc.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(tcpdump, "-nn", "-v", "-r", f).CombinedOutput()
	if err != nil {
		t.Fatalf("tcpdump: %v\n%s", err, out)
	}
	s := string(out)
	for _, want := range []string{"127.0.0.1.41000 > 127.0.0.1.5060", "::1.8089 > ::1.41001", "SIP"} {
		if !strings.Contains(s, want) {
			t.Fatalf("tcpdump output lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "bad cksum") || strings.Contains(s, "bad udp cksum") {
		t.Fatalf("checksum errors:\n%s", s)
	}
}

// A declared body past the limit (or out of int range) is logged cut short, not waited for.
func TestFrameHugeLength(t *testing.T) {
	r := NewRouter()
	a := NewLog(10)
	r.Register("a", "1001", "TCP", a)
	for _, cl := range []string{"99999999999999999999", "2000000"} {
		m := "SIP/2.0 200 OK\r\nFrom: <sip:1001@lab>;tag=a\r\nTo: <sip:1002@lab>\r\nCall-ID: c\r\nCSeq: 1 INVITE\r\nContent-Length: " + cl + "\r\n\r\nabc"
		r.SIPTraceRead("TCP", "127.0.0.1:40000", "127.0.0.1:5061", []byte(m))
	}
	if got := a.Since(0, ""); len(got) != 2 || got[0].Status != 200 {
		t.Fatalf("got %+v", got)
	}
	if len(r.streams) != 0 {
		t.Errorf("%d stream buffers kept", len(r.streams))
	}
}

func TestRedact(t *testing.T) {
	in := "REGISTER sip:lab SIP/2.0\r\nAuthorization: Digest username=\"1001\", realm=\"lab\", nonce=\"n1\", uri=\"sip:lab\", response=\"0123abcd\", algorithm=MD5\r\n" +
		"proxy-authorization: Digest username=\"1001\",response=feed99,nonce=\"n2\"\r\nX-Note: response=\"keep\"\r\n\r\n"
	out := Redact(in)
	for _, gone := range []string{"0123abcd", "feed99"} {
		if strings.Contains(out, gone) {
			t.Errorf("%s still in %q", gone, out)
		}
	}
	for _, kept := range []string{`username="1001"`, `nonce="n1"`, "algorithm=MD5", `X-Note: response="keep"`} {
		if !strings.Contains(out, kept) {
			t.Errorf("%s missing from %q", kept, out)
		}
	}
}
