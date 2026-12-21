package pbxapi

import (
	"bufio"
	"net/http"
	"strings"
	"testing"
)

// Fuzz tests: `go test` runs the seeds; `make fuzz` explores (FUZZTIME per target).

// What a read-only connection lets through must be one reading action on the wire: one
// Action header, a read action (or Command with a read-only CLI command), no smuggled
// lines.
func FuzzReadOnlyAMI(f *testing.F) {
	for _, s := range []string{
		"core show channels", "CoreShowChannels", "PJSIPShowEndpoint Endpoint=1001",
		"Action: Ping\nFoo: bar", "Action: Ping\nAction: Originate", "core show channels\nAction: Originate",
		`Status Channel="a b"`, "Ping X=\"a\r\nAction: Hangup\"", "Command Command=core\nshow",
		"pjsip list endpoints", "help", "core ping", "Originate Channel=Local/1@lab",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		if CheckReadOnly(AMI, cmd) != nil {
			return
		}
		fields, err := ParseAMI(cmd)
		if err != nil {
			t.Fatalf("allowed but does not parse: %v", err)
		}
		wire, err := amiWire(fields, "id")
		if err != nil {
			t.Fatalf("allowed but not sendable: %v", err)
		}
		// Split as liberally as a server might: on CR, LF or both.
		lines := strings.FieldsFunc(wire, func(r rune) bool { return r == '\r' || r == '\n' })
		var actions, commands []string
		for _, ln := range lines {
			k, v, ok := strings.Cut(ln, ":")
			if !ok {
				t.Fatalf("line without a colon on the wire: %q", ln)
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "action":
				actions = append(actions, strings.ToLower(strings.TrimSpace(v)))
			case "command":
				commands = append(commands, strings.TrimSpace(v))
			}
		}
		if len(actions) != 1 {
			t.Fatalf("%d actions on the wire: %q", len(actions), wire)
		}
		if actions[0] == "command" {
			if len(commands) != 1 || !cliReadOnly(commands[0]) {
				t.Fatalf("CLI command not read-only: %q", wire)
			}
		} else if !amiReadActions[actions[0]] {
			t.Fatalf("action %q is not a read action", actions[0])
		}
	})
}

// One command per allowed console line: the wire has no blank line inside it, and the
// command is a read API (or an event subscription).
func FuzzReadOnlyESL(f *testing.F) {
	for _, s := range []string{
		"status", "sofia status", "show channels", "/event plain ALL", "/event plain ALL\n\napi originate x",
		"status\n\nbgapi originate x", "/filter Unique-ID x", "show\r\nbgapi x", "sofia profile internal restart",
		"/nixevent ALL\nbgapi originate x",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		if CheckReadOnly(ESL, cmd) != nil {
			return
		}
		wire, err := eslWire(cmd)
		if err != nil {
			t.Fatalf("allowed but not sendable: %v", err)
		}
		if strings.ContainsAny(wire, "\r\n") {
			t.Fatalf("allowed command spans lines: %q", wire)
		}
		w := strings.Fields(wire)
		switch {
		case len(w) >= 2 && w[0] == "api" && (eslReadAPIs[w[1]] || (w[1] == "sofia" && len(w) > 2 && (w[2] == "status" || w[2] == "xmlstatus"))):
		case len(w) >= 1 && (w[0] == "event" || w[0] == "nixevent" || w[0] == "noevents" || w[0] == "filter"):
		default:
			t.Fatalf("allowed: %q", wire)
		}
	})
}

func FuzzReadOnlyARI(f *testing.F) {
	for _, s := range []string{"/channels", "GET /bridges", "DELETE /channels/x", "get /x a=b", "POST /channels endpoint=x", `GET "/a b"`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, cmd string) {
		if CheckReadOnly(ARI, cmd) != nil {
			return
		}
		m, _, _, err := ParseARI(cmd)
		if err != nil || m != http.MethodGet {
			t.Fatalf("allowed %q: method %q, %v", cmd, m, err)
		}
	})
}

// Whatever a PBX sends, the readers return or fail; they don't panic or hang.
func FuzzReadAMIBlock(f *testing.F) {
	f.Add("Response: Success\r\nActionID: 1\r\nMessage: ok\r\n\r\n")
	f.Add("Event: Newchannel\r\nChannel: PJSIP/1001-1\r\n\r\nEvent: Hangup\r\n\r\n")
	f.Add("Output: line\r\nno colon here\r\n\r\n")
	f.Fuzz(func(t *testing.T, in string) {
		r := bufio.NewReader(strings.NewReader(in))
		for range 100 {
			b, err := readAMIBlock(r)
			if err != nil {
				return
			}
			if len(b.keys) != len(b.vals) || len(b.keys) == 0 {
				t.Fatalf("block %+v", b)
			}
		}
	})
}

func FuzzReadESLMsg(f *testing.F) {
	f.Add("Content-Type: auth/request\n\n")
	f.Add("Content-Type: text/event-plain\nContent-Length: 30\n\nEvent-Name: CUSTOM\nA: b%20c\n\n")
	f.Add("Content-Length: 99999999999\n\n")
	f.Add("Content-Length: -5\n\nx")
	f.Fuzz(func(t *testing.T, in string) {
		r := bufio.NewReader(strings.NewReader(in))
		for range 100 {
			m, err := readESLMsg(r)
			if err != nil {
				return
			}
			_ = parseESLEvent(m.body)
		}
	})
}

func FuzzParseESLEvent(f *testing.F) {
	f.Add("Event-Name: CUSTOM\nEvent-Subclass: lab%3A%3Atest\nNote: a%20b\n\n")
	f.Add("Event-Name: API\nContent-Length: 3\n\nabc")
	f.Add("%zz: %\n")
	f.Fuzz(func(t *testing.T, body string) {
		e := parseESLEvent(body)
		if e.Fields == nil {
			t.Fatal("nil fields")
		}
	})
}

func FuzzParseARIEvent(f *testing.F) {
	f.Add([]byte(`{"type":"StasisStart","channel":{"id":"c1","caller":{"number":"1001"}},"args":["a","b"]}`))
	f.Add([]byte(`{"type":1,"x":[{"a":[[]]}],"n":null}`))
	f.Add([]byte(`[1,2]`))
	f.Fuzz(func(t *testing.T, b []byte) {
		e := parseARIEvent(b)
		if e.Fields == nil || e.Raw != string(b) {
			t.Fatalf("event %+v", e)
		}
	})
}
