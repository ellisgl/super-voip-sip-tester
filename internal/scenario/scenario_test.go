package scenario

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/pbxapi"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
)

const basic = `
name: basic call
phones:
  a: { profile: lab-ast-udp, account: lab-1001 }
  b: "Phone 2"
steps:
  - a.dial: ${b.ext}
  - b.expect_ringing: { within: 3s }
  - b.answer
  - both.expect_audio: { from: peer }
  - a.send_dtmf: "123#"
  - b.expect_dtmf: { digits: "123#", method: rfc4733 }
  - a.hold
  - wait: 0.1
  - a.unhold: {}
  - a.expect_audio: b
  - a.hangup
  - all.expect_idle
`

func TestParse(t *testing.T) {
	scs, err := Parse([]byte(basic+"---\nphones: { x: X }\nsteps: [ x.answer ]\n"), "calls.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(scs) != 2 {
		t.Fatalf("got %d scenarios", len(scs))
	}
	sc := scs[0]
	if sc.Name != "basic call" || len(sc.Phones) != 2 || len(sc.Steps) != 12 {
		t.Fatalf("parsed %+v", sc)
	}
	if a := sc.Phones[0]; a.Slot == nil || a.Slot.ProfileID != "lab-ast-udp" || a.Slot.Name != "A" || !a.Register {
		t.Errorf("phone a: %+v", a)
	}
	if b := sc.Phones[1]; b.Phone != "Phone 2" || b.Slot != nil {
		t.Errorf("phone b: %+v", b)
	}
	if s := sc.Steps[3]; s.Action != "expect_audio" || strings.Join(s.Targets, ",") != "a,b" || s.Args["from"] != "peer" {
		t.Errorf("both step: %+v", s)
	}
	if s := sc.Steps[9]; s.Args["from"] != "b" || s.Line != 16 {
		t.Errorf("scalar primary: %+v", s)
	}
	if scs[1].Name != "calls #2" {
		t.Errorf("default name %q", scs[1].Name)
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"phones: {a: A}\nsteps:\n  - a.fly", `line 3: unknown action "fly"`},
		{"phones: {a: A}\nsteps:\n  - c.answer", `unknown phone "c"`},
		{"phones: {a: A}\nsteps:\n  - a.dial", "dial: missing to"},
		{"phones: {a: A}\nsteps:\n  - a.answer: { line: 9 }", "line number 1 to 4"},
		{"phones: {a: A}\nsteps:\n  - a.expect_ringing: { within: soon }", "duration"},
		{"phones: {a: A}\nsteps:\n  - a.send_dtmf: { digits: 1, mode: smoke }", "one of rfc4733"},
		{"phones: {a: A}\nsteps:\n  - a.hangup: now", "takes no value"},
		{"phones: {a: A}\nsteps:\n  - wait: 1\n  - a.wait: 1", "wait takes no phone"},
		{"phones: {a: A}\nsteps:\n  - a.expect_audio: zed", `from: unknown phone "zed"`},
		{"phones: {all: A}\nsteps:\n  - wait: 1", "not both/all"},
		{"phones: {a: { profile: p }}\nsteps:\n  - wait: 1", "needs profile and account"},
		{"phones: {a: A}\nsteps: []", "steps: want a list"},
		{"phones: {a: A, b: B, c: C}\nsteps: [both.hangup]", "the scenario has 3 phones"},
		{"phones: {a: A}\nstep: []", `unknown key "step"`},
		{"name: x\nphones: {a: A}\nsteps: [wait: 1]\n---\nname: x\nphones: {a: A}\nsteps: [wait: 1]", "already used"},
		{"phones: {a: A\nsteps: [", "did not find"},
	}
	for _, c := range cases {
		_, err := Parse([]byte(c.src), "")
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: got %v, want %q", c.src, err, c.want)
		}
	}
}

// ---- a fake host: two phones that call each other instantly ----

type fake struct {
	mu     sync.Mutex
	st     map[string]*phone.State
	order  []string
	setups int
	calls  []string
	noTx   bool // the far end never hears us
}

func newFake() *fake {
	f := &fake{st: map[string]*phone.State{}}
	for i, n := range []string{"Phone 1", "Phone 2"} {
		id := fmt.Sprintf("p%d", i+1)
		f.order = append(f.order, id)
		f.st[id] = &phone.State{ID: id, Name: n, Index: i, Reg: phone.RegRegistered, Identity: fmt.Sprintf("100%d@pbx", i+1),
			Lines: []phone.Line{{Index: 0, Status: phone.LineIdle}, {Index: 1, Status: phone.LineIdle}}}
	}
	return f
}

func (f *fake) Setup(refs []PhoneRef) ([]string, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setups++
	var ids []string
	for _, r := range refs {
		found := ""
		for id, s := range f.st {
			if s.Name == r.Phone || id == r.Phone || (r.Slot != nil && s.Name == r.Slot.Name) {
				found = id
			}
		}
		if found == "" {
			return nil, nil, fmt.Errorf("no phone %q", r.Phone)
		}
		ids = append(ids, found)
	}
	return ids, func() {}, nil
}

func (f *fake) Phones() []phone.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []phone.State
	for _, id := range f.order {
		s := *f.st[id]
		s.Lines = append([]phone.Line(nil), s.Lines...)
		for i := range s.Lines {
			if a := s.Lines[i].Audio; a != nil {
				c := *a
				a.RxPackets += 10 // media keeps flowing
				s.Lines[i].Audio = &c
			}
		}
		out = append(out, s)
	}
	return out
}

func (f *fake) other(id string) string {
	if id == "p1" {
		return "p2"
	}
	return "p1"
}

func (f *fake) Dial(id string, line int, target string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "dial "+id+" "+target)
	if line < 0 {
		line = 0
	}
	f.st[id].Lines[line].Status = phone.LineRingback
	f.st[f.other(id)].Lines[0].Status = phone.LineRinging
	return line, nil
}

func (f *fake) Answer(id string, line int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("answer %s L%d", id, line+1))
	o := f.other(id)
	for _, p := range []string{id, o} {
		l := &f.st[p].Lines[0]
		l.Status = phone.LineConnected
		other := f.st[f.other(p)]
		tx := "ok"
		if f.noTx && p == "p2" {
			tx = "fail"
		}
		l.Audio = &phone.Audio{Codec: "pcmu", Media: "rtp", Status: "tone", HearIndex: other.Index, HearLine: 0, RxPackets: 1, Tx: tx}
	}
	return nil
}

func (f *fake) Hangup(id string, line int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf("hangup %s L%d", id, line+1))
	for _, p := range []string{id, f.other(id)} {
		f.st[p].Lines[0] = phone.Line{Index: 0, Status: phone.LineIdle, Last: "ended by " + id}
	}
	return nil
}

func (f *fake) Hold(id string, line int, on bool) error { return nil }
func (f *fake) SendDTMF(id string, line int, digits, how string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.st[f.other(id)].Lines[0].DTMF.RFC4733 += digits
	return nil
}
func (f *fake) Transfer(string, int, string) error      { return nil }
func (f *fake) AttendedTransfer(string, int, int) error { return nil }
func (f *fake) Reinvite(string, int, string) error      { return nil }
func (f *fake) SetAutoAnswer(string, bool) error        { return nil }
func (f *fake) SetEarlyMedia(string, bool) error        { return nil }
func parseOne(t *testing.T, src string) *Scenario {
	t.Helper()
	scs, err := Parse([]byte(src), "t.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return scs[0]
}

func TestRunPass(t *testing.T) {
	f := newFake()
	sc := parseOne(t, strings.Replace(basic, "{ profile: lab-ast-udp, account: lab-1001 }", `"Phone 1"`, 1))
	var updates int
	res := Run(context.Background(), f, sc, Options{Poll: time.Millisecond, OnUpdate: func(*Result) { updates++ }})
	if res.Status != Pass {
		t.Fatalf("status %s: %s\n%s", res.Status, res.Error, strings.Join(res.Log, "\n"))
	}
	if f.calls[0] != "dial p1 1002" {
		t.Errorf("variables: %v", f.calls)
	}
	if updates < len(sc.Steps) {
		t.Errorf("only %d updates", updates)
	}
	if d := res.Steps[3].Detail; !strings.Contains(d, "a: L1 pcmu rtp, hearing Phone 2 L1, tx ok") {
		t.Errorf("audio detail %q", d)
	}
}

func TestRunFailAndReports(t *testing.T) {
	f := newFake()
	f.noTx = true
	sc := parseOne(t, `
name: one way
phones: { a: "Phone 1", b: "Phone 2" }
steps:
  - a.dial: ${b.ext}
  - b.answer
  - both.expect_audio: { within: 50ms }
  - a.hangup
`)
	res := Run(context.Background(), f, sc, Options{Poll: time.Millisecond})
	if res.Status != Fail || res.Steps[2].Status != Fail || res.Steps[3].Status != Skip {
		t.Fatalf("got %s %+v", res.Status, res.Steps)
	}
	if !strings.Contains(res.Error, "step 3 (line 7)") || !strings.Contains(res.Steps[2].Error, "b: L1 pcmu rtp, hearing Phone 1 L1, tx fail") {
		t.Errorf("error text: %q / %q", res.Error, res.Steps[2].Error)
	}
	// teardown hung up the call the scenario left
	if f.st["p1"].Lines[0].Status != phone.LineIdle {
		t.Errorf("not cleaned up: %+v", f.st["p1"].Lines[0])
	}

	missing := Run(context.Background(), f, parseOne(t, "name: setup\nphones: {a: Nobody}\nsteps: [wait: 0]"), Options{})
	if missing.Status != Error || !strings.Contains(missing.Error, `no phone "Nobody"`) {
		t.Errorf("setup error: %+v", missing)
	}

	var x bytes.Buffer
	if err := WriteJUnit(&x, []*Result{res, missing}); err != nil {
		t.Fatal(err)
	}
	var parsed junitSuites
	if err := xml.Unmarshal(x.Bytes(), &parsed); err != nil {
		t.Fatalf("junit xml: %v\n%s", err, x.String())
	}
	if parsed.Tests != 2 || parsed.Failures != 1 || parsed.Errors != 1 || len(parsed.Suites) != 1 || parsed.Suites[0].Cases[0].Failure == nil {
		t.Errorf("junit: %+v", parsed)
	}
	var h bytes.Buffer
	if err := WriteHTML(&h, "", []*Result{res, missing}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<title>SIP scenario report</title>", "one way", "tx fail", `class="pill fail"`} {
		if !strings.Contains(h.String(), want) {
			t.Errorf("html lacks %q", want)
		}
	}
}

func TestExpandErrors(t *testing.T) {
	f := newFake()
	sc := parseOne(t, "phones: {a: \"Phone 1\"}\nsteps:\n  - a.dial: ${a.nope}")
	res := Run(context.Background(), f, sc, Options{Poll: time.Millisecond})
	if res.Status != Fail || !strings.Contains(res.Steps[0].Error, `unknown field "nope"`) {
		t.Errorf("%+v", res.Steps[0])
	}
	t.Setenv("SVST_T", "777")
	sc = parseOne(t, "phones: {a: \"Phone 1\"}\nsteps:\n  - a.dial: ${env.SVST_T}\n  - a.expect_ringback")
	if res := Run(context.Background(), f, sc, Options{Poll: time.Millisecond}); res.Status != Pass || f.calls[len(f.calls)-2] != "dial p1 777" {
		t.Errorf("env: %s %v %v", res.Error, f.calls, res.Log)
	}
}

func TestRunStoppedAndTimeout(t *testing.T) {
	f := newFake()
	sc := parseOne(t, "phones: {a: \"Phone 1\"}\nsteps:\n  - a.expect_ringing: { within: 10s }")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	if res := Run(ctx, f, sc, Options{Poll: time.Millisecond}); !strings.HasPrefix(res.Steps[0].Error, "stopped") {
		t.Errorf("cancel: %q", res.Steps[0].Error)
	}
	sc.Timeout = 30 * time.Millisecond
	if res := Run(context.Background(), f, sc, Options{Poll: time.Millisecond}); !strings.HasPrefix(res.Steps[0].Error, "scenario timeout (30ms)") {
		t.Errorf("timeout: %q", res.Steps[0].Error)
	}
}

func TestParseEmulated(t *testing.T) {
	src := `
name: emu
phones:
  a:
    profile: p
    account: x
    model: yealink-t28p
    modules: 1
    keys:
      - { key: 7, blf: "1006", pickup: "**" }
      - { module: 1, key: 2, kind: speeddial, value: "9196", label: Echo }
steps:
  - a.press_key: 7
  - a.press_key: { key: 2, module: 1 }
  - a.dnd: true
  - a.expect_key: { key: 7, lamp: ringing }
  - a.expect_mwi
  - a.expect_subscription: dialog
  - a.expect_check_sync: reboot
  - a.expect_intercom
`
	scs, err := Parse([]byte(src), "")
	if err != nil {
		t.Fatal(err)
	}
	s := scs[0].Phones[0].Slot
	if s.Model != "yealink-t28p" || s.Modules != 1 || len(s.Keys) != 2 {
		t.Fatalf("slot %+v", s)
	}
	if k := s.Keys[0]; k.Index != 7 || k.Kind != "blf" || k.Value != "1006" || k.Pickup != "**" {
		t.Errorf("key 0 %+v", k)
	}
	if k := s.Keys[1]; k.Module != 1 || k.Index != 2 || k.Kind != "speeddial" || k.Label != "Echo" {
		t.Errorf("key 1 %+v", k)
	}
	for _, bad := range []string{
		"keys: [ { blf: '1' } ]",                             // no position
		"keys: [ { key: 1, kind: lamp } ]",                   // unknown kind
		"keys: [ { key: 1, blf: '' } ]",                      // BLF without a number
		"keys: [ { key: 1, dnd: '' }, { key: 1, dnd: '' } ]", // twice
		"keys: { key: 1 }",                                   // not a list
	} {
		_, err := Parse([]byte("phones:\n  a: { profile: p, account: x, model: m, "+bad+" }\nsteps: [ a.answer ]\n"), "")
		if err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	if _, err := Parse([]byte("phones: { a: A }\nsteps: [ { a.expect_key: { lamp: busy } } ]\n"), ""); err == nil {
		t.Error("expect_key without key: no error")
	}
}

func TestParseProvisioned(t *testing.T) {
	scs, err := Parse([]byte(`name: p
phones:
  d:
    model: yealink-t28p
    provisioning:
      dhcp: { 66: "http://${env.X:-10.0.0.1}/" }
      password: secret
steps:
  - d.expect_provisioned: { status: ok, file: a.cfg }
  - d.provision
`), "p.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r := scs[0].Phones[0]
	if r.Slot.Setup != config.SetupProvisioned || r.ProvPassword != "secret" || len(r.Slot.Provisioning.DHCPOptions) != 1 {
		t.Fatalf("%+v", r)
	}
	t.Setenv("X", "")
	if got := setupRefs(scs[0].Phones)[0].Slot.Provisioning.DHCPOptions[0].Value; got != "http://10.0.0.1/" {
		t.Errorf("expanded %q", got)
	}
	if _, err := Parse([]byte("name: q\nphones:\n  d: { provisioning: http://h/ }\nsteps: [d.provision]\n"), "q.yaml"); err == nil || !strings.Contains(err.Error(), "needs a model") {
		t.Errorf("no model: %v", err)
	}
}

func TestSIPHeader(t *testing.T) {
	raw := "INVITE sip:1002@h SIP/2.0\r\nVia: SIP/2.0/UDP x\r\nx-lab-trunk: tls\r\nAlert-Info: a\r\nAlert-Info: b\r\n\r\nX-Lab-Trunk: body\r\n"
	if v := sipHeader(raw, "X-Lab-Trunk"); len(v) != 1 || v[0] != "tls" {
		t.Errorf("X-Lab-Trunk %q", v)
	}
	if v := sipHeader(raw, "alert-info"); len(v) != 2 {
		t.Errorf("Alert-Info %q", v)
	}
	if _, err := Parse([]byte("name: s\nphones: {a: A}\nsteps:\n  - a.expect_sip: { header: X-Lab-Trunk, contains: udp, dir: in }\n"), "s.yaml"); err != nil {
		t.Fatal(err)
	}
}

// fakePBX adds the PBX console steps to the fake host.
type fakePBX struct {
	*fake
	open   map[string]bool
	closed []string
	cmds   []string
}

func (f *fakePBX) PBXOpen(c string) (bool, error) {
	if c == "nope" {
		return false, fmt.Errorf("no PBX connection %q", c)
	}
	was := f.open[c]
	f.open[c] = true
	return !was, nil
}
func (f *fakePBX) PBXClose(c string) { f.closed = append(f.closed, c); delete(f.open, c) }
func (f *fakePBX) PBXRun(c, cmd string) (pbxapi.Response, error) {
	f.cmds = append(f.cmds, c+"> "+cmd)
	if strings.HasPrefix(cmd, "Originate") {
		return pbxapi.Response{}, &pbxapi.ErrReadOnly{Why: "Originate is not a read action"}
	}
	return pbxapi.Response{OK: true, Text: "PJSIP/1001-0001 Up\nPJSIP/1002-0002 Up"}, nil
}
func (f *fakePBX) PBXEventsSince(c string, since int64) []PBXEvent {
	return []PBXEvent{
		{Time: since, Name: "Newchannel", Raw: "Event: Newchannel\nChannel: PJSIP/1001-0001", Phones: []string{"p1"}},
		{Time: since + 1, Name: "Hangup", Raw: "Event: Hangup\nChannel: PJSIP/1002-0002", Phones: []string{"p2"}},
	}
}

func TestRunPBXSteps(t *testing.T) {
	f := &fakePBX{fake: newFake(), open: map[string]bool{"lab-fs-esl": true}}
	sc := parseOne(t, `
name: pbx
phones: { a: "Phone 1", b: "Phone 2" }
steps:
  - pbx_command: { conn: lab-ast-ami, cmd: core show channels, expect: "PJSIP/${a.ext}-" }
  - pbx_command: { conn: lab-ast-ami, cmd: "Originate Channel=Local/1@lab", ok: false }
  - expect_pbx_event: { conn: lab-ast-ami, name: Newchannel, phone: a }
  - expect_pbx_event: { conn: lab-fs-esl, name: hangup, contains: "PJSIP/${b.ext}-", phone: b }
`)
	res := Run(context.Background(), f, sc, Options{Poll: time.Millisecond})
	if res.Status != Pass {
		t.Fatalf("%s: %s\n%s", res.Status, res.Error, strings.Join(res.Log, "\n"))
	}
	if res.Steps[1].Detail != "refused: Originate is not a read action" {
		t.Errorf("refusal detail %q", res.Steps[1].Detail)
	}
	// Only the connection the scenario opened is closed.
	if len(f.closed) != 1 || f.closed[0] != "lab-ast-ami" {
		t.Errorf("closed %v", f.closed)
	}

	for _, c := range []struct{ step, want string }{
		{`pbx_command: { conn: lab-ast-ami, cmd: core show channels, expect: "PJSIP/9999-" }`, `the answer has no "PJSIP/9999-"`},
		{`pbx_command: { conn: lab-ast-ami, cmd: "Originate Channel=x" }`, "read-only"},
		{`pbx_command: { conn: lab-ast-ami, cmd: show, expect: "nothing", within: 300ms }`, `not within 300ms: the answer has no "nothing"`},
		{`pbx_command: { conn: lab-ast-ami, cmd: status, ok: false }`, "the PBX accepted it"},
		{`expect_pbx_event: { conn: lab-ast-ami, name: Newchannel, phone: b, within: 50ms }`, "no Newchannel about b within 50ms (2 events"},
		{`pbx_command: { conn: nope, cmd: status }`, `connect nope`},
	} {
		sc := parseOne(t, "name: x\nphones: { a: \"Phone 1\", b: \"Phone 2\" }\nsteps:\n  - "+c.step+"\n")
		res := Run(context.Background(), &fakePBX{fake: newFake(), open: map[string]bool{}}, sc, Options{Poll: time.Millisecond})
		if res.Status != Fail || !strings.Contains(res.Steps[0].Error, c.want) {
			t.Errorf("%s: %s %q", c.step, res.Status, res.Steps[0].Error)
		}
	}
	// Without a PBX host the steps fail clearly; a phone target is refused when parsing.
	res = Run(context.Background(), newFake(), parseOne(t, "name: x\nphones: { a: \"Phone 1\" }\nsteps:\n  - pbx_command: { conn: c, cmd: status }\n"), Options{Poll: time.Millisecond})
	if !strings.Contains(res.Steps[0].Error, "no PBX connections") {
		t.Errorf("no host: %q", res.Steps[0].Error)
	}
	if _, err := Parse([]byte("name: x\nphones: { a: \"Phone 1\" }\nsteps:\n  - a.pbx_command: { conn: c, cmd: status }\n"), "x.yaml"); err == nil || !strings.Contains(err.Error(), "takes no phone") {
		t.Errorf("phone target: %v", err)
	}
	if _, err := Parse([]byte("name: x\nphones: { a: \"Phone 1\" }\nsteps:\n  - expect_pbx_event: Newchannel\n"), "x.yaml"); err == nil || !strings.Contains(err.Error(), "conn") {
		t.Errorf("missing conn: %v", err)
	}
}
