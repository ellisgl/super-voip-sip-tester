package phone

import (
	"strings"
	"testing"
)

func TestDialogInfo(t *testing.T) {
	cases := []struct {
		name, body string
		lamp       Lamp
	}{
		{"idle", `<?xml version="1.0"?><dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" version="1" state="full" entity="sip:1002@127.0.0.1"/>`, LampIdle},
		{"ringing", `<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" version="2" state="full" entity="sip:1002@pbx">
			<dialog id="a" direction="recipient"><state>early</state><remote><identity>sip:1001@pbx</identity></remote></dialog></dialog-info>`, LampRinging},
		{"busy", `<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" entity="sip:1002@pbx">
			<dialog id="a" direction="initiator"><state>confirmed</state></dialog></dialog-info>`, LampBusy},
		{"held", `<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" entity="sip:1002@pbx">
			<dialog id="a"><state>confirmed</state><local><target uri="sip:1002@x"><param pname="+sip.rendering" pval="no"/></target></local></dialog></dialog-info>`, LampHeld},
		{"terminated", `<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" entity="sip:1002@pbx">
			<dialog id="a"><state>terminated</state></dialog></dialog-info>`, LampIdle},
		{"ringing beats busy", `<dialog-info entity="sip:1002@pbx"><dialog id="a"><state>confirmed</state></dialog>
			<dialog id="b" direction="recipient"><state>early</state></dialog></dialog-info>`, LampRinging},
	}
	for _, c := range cases {
		st, err := parseDialogInfo([]byte(c.body))
		if err != nil || st.Lamp != c.lamp || st.Entity != "1002" {
			t.Errorf("%s: got %+v %v, want %s", c.name, st, err, c.lamp)
		}
	}
}

func TestPIDF(t *testing.T) {
	asteriskBusy := `<?xml version="1.0" encoding="UTF-8"?>
<presence entity="sip:1002@127.0.0.1" xmlns="urn:ietf:params:xml:ns:pidf" xmlns:dm="urn:ietf:params:xml:ns:pidf:data-model" xmlns:rpid="urn:ietf:params:xml:ns:pidf:rpid">
 <note>On the phone</note>
 <tuple id="1002"><status><basic>open</basic></status><contact priority="1">sip:1002@127.0.0.1</contact></tuple>
 <dm:person><rpid:activities><rpid:on-the-phone/></rpid:activities></dm:person>
</presence>`
	fsIdle := `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="sip:1006@127.0.0.1">
 <tuple id="t1"><status><basic>open</basic></status></tuple><note>Available</note></presence>`
	fsLatin1 := `<?xml version="1.0" encoding="ISO-8859-1"?><presence xmlns='urn:ietf:params:xml:ns:pidf' xmlns:dm='urn:ietf:params:xml:ns:pidf:data-model' xmlns:rpid='urn:ietf:params:xml:ns:pidf:rpid' entity='sip:1006@127.0.0.1'><tuple id='t'><status><basic>open</basic></status></tuple><dm:person id='p'><rpid:activities><rpid:on-the-phone/></rpid:activities><dm:note>Ring 1007</dm:note></dm:person></presence>`
	closed := `<presence xmlns="urn:ietf:params:xml:ns:pidf" entity="pres:1003@pbx"><tuple id="x"><status><basic>closed</basic></status></tuple></presence>`
	for body, want := range map[string]Lamp{asteriskBusy: LampBusy, fsIdle: LampIdle, closed: LampOffline, fsLatin1: LampRinging} {
		st, err := parsePIDF([]byte(body))
		if err != nil || st.Lamp != want {
			t.Errorf("got %+v %v, want %s for %.40s", st, err, want, body)
		}
	}
}

func TestMessageSummary(t *testing.T) {
	m := parseMessageSummary([]byte("Messages-Waiting: yes\r\nMessage-Account: sip:*97@pbx\r\nVoice-Message: 2/8 (0/1)\r\n"))
	if !m.Waiting || m.New != 2 || m.Old != 8 || m.Account != "sip:*97@pbx" {
		t.Errorf("got %+v", m)
	}
	if m := parseMessageSummary([]byte("Messages-Waiting: no\r\n")); m.Waiting {
		t.Error("no messages")
	}
}

func TestResourceList(t *testing.T) {
	body := strings.ReplaceAll(`--b1
Content-Transfer-Encoding: binary
Content-ID: <rlmi@x>
Content-Type: application/rlmi+xml

<list xmlns="urn:ietf:params:xml:ns:rlmi" uri="sip:blf@pbx" version="1" fullState="true"><resource uri="sip:1002@pbx"><instance id="a" state="active" cid="p1@x"/></resource></list>
--b1
Content-Transfer-Encoding: binary
Content-ID: <p1@x>
Content-Type: application/dialog-info+xml

<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" entity="sip:1002@pbx"><dialog id="a" direction="recipient"><state>early</state></dialog></dialog-info>
--b1
Content-Type: application/dialog-info+xml

<dialog-info xmlns="urn:ietf:params:xml:ns:dialog-info" entity="sip:1003@pbx"/>
--b1--
`, "\n", "\r\n")
	sts, err := parseEventBody(`multipart/related;type="application/rlmi+xml";boundary=b1`, []byte(body))
	if err != nil || len(sts) != 2 || sts[0].Entity != "1002" || sts[0].Lamp != LampRinging || sts[1].Lamp != LampIdle {
		t.Fatalf("got %+v %v", sts, err)
	}
}

func TestURIUser(t *testing.T) {
	for in, want := range map[string]string{"sip:1002@pbx": "1002", "<sip:1002@pbx;user=phone>": "1002", "1002": "1002", "pres:1003@x": "1003"} {
		if got := uriUser(in); got != want {
			t.Errorf("uriUser(%q) = %q", in, got)
		}
	}
}

// NOTIFYs are handled concurrently: an older one that comes late must not undo a newer.
func TestNotifyOrder(t *testing.T) {
	var s subscription
	var lamp []string
	apply := func(v string) func() { return func() { lamp = append(lamp, v) } }
	if !s.applyIfNewer("c1", 3, apply("confirmed")) || s.applyIfNewer("c1", 2, apply("early")) || s.applyIfNewer("c1", 3, apply("dup")) {
		t.Fatal("stale NOTIFY applied")
	}
	if !s.applyIfNewer("c1", 4, apply("terminated")) || !s.applyIfNewer("c2", 1, apply("new dialog")) {
		t.Fatal("newer NOTIFY ignored")
	}
	if got := strings.Join(lamp, ","); got != "confirmed,terminated,new dialog" {
		t.Errorf("applied %s", got)
	}
}
