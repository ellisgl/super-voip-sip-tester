package phone

import (
	"strings"
	"testing"

	"github.com/emiago/sipgo/sip"
)

// Fuzz tests: `go test` runs the seeds; `make fuzz` explores. NOTIFY and INFO bodies and
// SIP headers come from the PBX or any peer: they give a state or nothing, never a panic.

var lamps = map[Lamp]bool{LampOff: true, LampIdle: true, LampRinging: true, LampBusy: true,
	LampHeld: true, LampOffline: true, LampOn: true, LampError: true}

func FuzzParseEventBody(f *testing.F) {
	f.Add("application/dialog-info+xml", []byte(`<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" entity="sip:1002@pbx"><dialog id="a" direction="recipient"><state>early</state></dialog></dialog-info>`))
	f.Add("application/pidf+xml", []byte(`<?xml version="1.0" encoding="ISO-8859-1"?><presence entity="sip:1002@pbx"><tuple id="t"><status><basic>open</basic></status></tuple></presence>`))
	f.Add(`multipart/related;type="application/rlmi+xml";boundary=b1`, []byte("--b1\r\nContent-Type: application/dialog-info+xml\r\n\r\n<dialog-info entity=\"sip:1003@pbx\"/>\r\n--b1--\r\n"))
	f.Add("application/simple-message-summary", []byte("Messages-Waiting: yes\r\nVoice-Message: 2/8 (0/2)\r\n"))
	f.Add("multipart/related;boundary=", []byte("--\r\n\r\n--"))
	f.Fuzz(func(t *testing.T, ct string, body []byte) {
		sts, _ := parseEventBody(ct, body)
		for _, st := range sts {
			if !lamps[st.Lamp] {
				t.Fatalf("lamp %q", st.Lamp)
			}
		}
		_ = parseMessageSummary(body)
	})
}

// A digit from INFO is one of the sixteen DTMF keys, or nothing.
func FuzzParseInfoDTMF(f *testing.F) {
	f.Add("application/dtmf-relay", []byte("Signal=5\r\nDuration=160\r\n"))
	f.Add("application/dtmf-relay", []byte("Signal=11"))
	f.Add("application/dtmf", []byte("#"))
	f.Add("application/dtmf;x=1", []byte("ä"))
	f.Fuzz(func(t *testing.T, ct string, body []byte) {
		if d, ok := parseInfoDTMF(ct, body); ok && !strings.ContainsRune("0123456789*#ABCD", d) {
			t.Fatalf("digit %q", d)
		}
	})
}

func FuzzParseSessionExpires(f *testing.F) {
	for _, s := range []string{"1800;refresher=uac", "90", ";refresher=uas", "-5;refresher", "99999999999999999999", "1800;;=;refresher=x"} {
		f.Add(s, false)
	}
	f.Add("1800", true)
	f.Fuzz(func(t *testing.T, v string, compact bool) {
		if strings.ContainsAny(v, "\r\n") {
			return // not a header value
		}
		req := sip.NewRequest(sip.INVITE, sip.Uri{Scheme: "sip", User: "1002", Host: "127.0.0.1"})
		name := "Session-Expires"
		if compact {
			name = "x"
		}
		req.AppendHeader(sip.NewHeader(name, v))
		if n, refresher, ok := parseSessionExpires(req); ok && (n < 0 || (refresher != "" && refresher != "uac" && refresher != "uas")) {
			t.Fatalf("%d %q", n, refresher)
		}
	})
}
