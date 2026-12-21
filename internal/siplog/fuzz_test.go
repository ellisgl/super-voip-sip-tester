package siplog

import (
	"bytes"
	"testing"
)

// Fuzz test: `go test` runs the seeds; `make fuzz` explores. The SIP log sees every
// byte a peer sends over TCP or TLS, split anywhere: framing and parsing must not panic,
// and the text and pcap exports must take whatever was logged.
func FuzzTrace(f *testing.F) {
	inv := msg("INVITE sip:1002@lab SIP/2.0", "1001", "1002", "c1", "v=0\r\n")
	ok := msg("SIP/2.0 200 OK", "1001", "1002", "c1", "")
	f.Add([]byte("\r\n\r\n"+inv+ok), uint8(10), true)
	f.Add([]byte("SIP/2.0 200\r\nContent-Length: 99999999999999999999\r\n\r\n"), uint8(3), true)
	f.Add([]byte("INVITE x SIP/2.0\r\nl: -1\r\ni: \r\n\r\nSIP/2.0 x"), uint8(0), false)
	f.Fuzz(func(t *testing.T, data []byte, cut uint8, tcp bool) {
		r := NewRouter()
		l := NewLog(50)
		r.Register("a", "1001", "TCP", l)
		transport := "UDP"
		if tcp {
			transport = "TCP"
		}
		c := min(int(cut), len(data))
		r.SIPTraceRead(transport, "127.0.0.1:40000", "127.0.0.1:5060", data[:c])
		r.SIPTraceRead(transport, "127.0.0.1:40000", "127.0.0.1:5060", data[c:])
		r.SIPTraceWrite(transport, "127.0.0.1:40000", "127.0.0.1:5060", data)
		got := l.Since(0, "")
		var b bytes.Buffer
		if err := WriteText(&b, got); err != nil {
			t.Fatal(err)
		}
		if err := WritePCAP(&b, got); err != nil {
			t.Fatal(err)
		}
		_ = parse(data)
	})
}
