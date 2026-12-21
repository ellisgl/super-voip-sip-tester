package scenario

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/pbxapi"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/siplog"
)

// SIPSource is an optional Host interface: the runner collects the scenario's SIP
// messages (Result.SIP) before cleanup removes its phones.
type SIPSource interface {
	SIPMessages(ids []string, since int64) []siplog.Message
}

// PBXHost is an optional Host interface for the pbx_command and expect_pbx_event steps:
// the PBX console's connections (Phase 7).
type PBXHost interface {
	// PBXOpen connects conn if it isn't; opened says the scenario connected it.
	PBXOpen(conn string) (opened bool, err error)
	PBXClose(conn string)
	// PBXRun sends a command; read-only connections refuse changes.
	PBXRun(conn, cmd string) (pbxapi.Response, error)
	// PBXEventsSince returns conn's events received at or after since (unix µs).
	PBXEventsSince(conn string, since int64) []PBXEvent
}

// PBXEvent is a PBX event and the phones (IDs) it is about.
type PBXEvent struct {
	Time   int64
	Name   string
	Fields map[string]string
	Raw    string
	Phones []string
}

// Host is what a scenario drives: the app's Manager (through an adapter) or a fake.
type Host interface {
	// Setup makes the scenario's phones available and connected, and returns their
	// IDs in the order of refs. cleanup undoes it (removes inline phones, restores flags).
	Setup(refs []PhoneRef) (ids []string, cleanup func(), err error)
	Phones() []phone.State
	Dial(id string, line int, target string) (int, error)
	Answer(id string, line int) error
	Hangup(id string, line int) error
	Hold(id string, line int, on bool) error
	SendDTMF(id string, line int, digits, how string) error
	Transfer(id string, line int, target string) error
	AttendedTransfer(id string, line, other int) error
	Reinvite(id string, line int, codec string) error
	SetAutoAnswer(id string, on bool) error
	SetEarlyMedia(id string, on bool) error
}

// EmulatedHost is a Host that also drives emulated phone models (press_key, dnd).
type EmulatedHost interface {
	PressKey(id string, module, index int) (int, error)
	SetDND(id string, on bool) error
	ProvisionNow(id string) error
}

// Status of a scenario or step.
type Status string

// The run and step statuses.
const (
	Pass    Status = "pass"
	Fail    Status = "fail"  // an expectation or action failed
	Error   Status = "error" // the scenario could not start (setup, registration)
	Skip    Status = "skip"  // not reached
	Running Status = "running"
	Pending Status = "pending"
)

// StepResult is one step's outcome.
type StepResult struct {
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Status  Status `json:"status"`
	StartMS int64  `json:"startMs"` // since the scenario started
	MS      int64  `json:"ms"`
	Detail  string `json:"detail,omitempty"` // what was seen (e.g. "hearing B L1, tx ok")
	Error   string `json:"error,omitempty"`
}

// PhoneInfo is a phone as the run used it (for the report).
type PhoneInfo struct {
	Alias    string `json:"alias"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Identity string `json:"identity"`
	Conn     string `json:"connection"`
}

// Result is one scenario's run: its status, steps, log, phones and SIP messages.
type Result struct {
	Name     string           `json:"name"`
	File     string           `json:"file,omitempty"`
	Line     int              `json:"line"`
	Status   Status           `json:"status"`
	Error    string           `json:"error,omitempty"`
	Started  time.Time        `json:"started"`
	MS       int64            `json:"ms"`
	Phones   []PhoneInfo      `json:"phones"`
	Steps    []StepResult     `json:"steps"`
	Log      []string         `json:"log"`
	SIP      []siplog.Message `json:"-"` // the phones' SIP messages during the run
	SIPLog   string           `json:"-"` // text SIP log, attached by the caller for reports
	Artifact string           `json:"-"` // pcap path, for reports
}

// Clone returns a copy that can be handed to another goroutine.
func (r *Result) Clone() *Result {
	c := *r
	c.Phones = append([]PhoneInfo(nil), r.Phones...)
	c.Steps = append([]StepResult(nil), r.Steps...)
	c.Log = append([]string(nil), r.Log...)
	c.SIP = nil // large; the final result has it
	return &c
}

// Options tune a run.
type Options struct {
	OnUpdate func(*Result) // after setup and every step (gets a copy)
	Poll     time.Duration // expectation polling interval (default 50 ms)
}

// Run executes one scenario. It never panics on a failing step: the result says what failed.
func Run(ctx context.Context, h Host, sc *Scenario, opt Options) *Result {
	if opt.Poll <= 0 {
		opt.Poll = 50 * time.Millisecond
	}
	r := &runner{h: h, sc: sc, opt: opt, ids: map[string]string{}, cur: map[string]int{}, start: time.Now()}
	r.res = &Result{Name: sc.Name, File: sc.File, Line: sc.Line, Status: Running, Started: r.start}
	for _, st := range sc.Steps {
		r.res.Steps = append(r.res.Steps, StepResult{Line: st.Line, Text: st.Text, Status: Pending})
	}
	timeout := sc.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r.run(ctx)
	r.res.MS = time.Since(r.start).Milliseconds()
	r.update()
	return r.res
}

type runner struct {
	h     Host
	sc    *Scenario
	opt   Options
	ids   map[string]string // alias -> phone ID
	cur   map[string]int    // alias -> current line (0-based)
	start time.Time
	mu    sync.Mutex // guards res (OnUpdate copies it while steps run)
	res   *Result
	pbx   map[string]bool // PBX connections this scenario opened (closed at the end)
}

func (r *runner) update() {
	if r.opt.OnUpdate == nil {
		return
	}
	r.mu.Lock()
	c := r.res.Clone()
	r.mu.Unlock()
	r.opt.OnUpdate(c)
}

func (r *runner) logf(f string, a ...any) {
	r.mu.Lock()
	r.res.Log = append(r.res.Log, fmt.Sprintf("[%7.3fs] ", time.Since(r.start).Seconds())+fmt.Sprintf(f, a...))
	r.mu.Unlock()
}

// envRe matches ${env.NAME} and ${env.NAME:-default} (the only variables known before
// the phones exist).
var envRe = regexp.MustCompile(`\$\{env\.([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}`)

func expandEnv(v string) string {
	return envRe.ReplaceAllStringFunc(v, func(m string) string {
		x := envRe.FindStringSubmatch(m)
		if val := os.Getenv(x[1]); val != "" {
			return val
		}
		return x[2]
	})
}

// setupRefs fills ${env.NAME} into inline phones' provisioning settings.
func setupRefs(refs []PhoneRef) []PhoneRef {
	out := make([]PhoneRef, len(refs))
	for i, r := range refs {
		out[i] = r
		if r.Slot == nil || r.Slot.Setup == "" {
			continue
		}
		s := *r.Slot
		pv := s.Provisioning
		pv.URL = expandEnv(pv.URL)
		pv.DHCPOptions = slices.Clone(pv.DHCPOptions)
		for j := range pv.DHCPOptions {
			pv.DHCPOptions[j].Value = expandEnv(pv.DHCPOptions[j].Value)
		}
		pv.Files = slices.Clone(pv.Files)
		for j := range pv.Files {
			pv.Files[j] = expandEnv(pv.Files[j])
		}
		s.Provisioning = pv
		out[i].Slot = &s
	}
	return out
}

func (r *runner) run(ctx context.Context) {
	ids, cleanup, err := r.h.Setup(setupRefs(r.sc.Phones))
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		r.abort(Error, "setup: "+err.Error())
		return
	}
	for i, ref := range r.sc.Phones {
		r.ids[ref.Alias] = ids[i]
	}
	if src, ok := r.h.(SIPSource); ok {
		defer func() { // runs before cleanup (deferred earlier)
			msgs := src.SIPMessages(ids, r.start.UnixMicro())
			r.mu.Lock()
			r.res.SIP = msgs
			r.mu.Unlock()
		}()
	}
	if ph, ok := r.h.(PBXHost); ok {
		defer func() {
			for c := range r.pbx {
				ph.PBXClose(c)
			}
		}()
	}
	if err := r.ready(ctx); err != nil {
		r.teardown()
		r.abort(Error, err.Error())
		return
	}
	r.update()
	failed := false
	for i, st := range r.sc.Steps {
		if failed {
			r.res.Steps[i].Status = Skip
			continue
		}
		t0 := time.Now()
		r.mu.Lock()
		r.res.Steps[i].Status = Running
		r.res.Steps[i].StartMS = t0.Sub(r.start).Milliseconds()
		r.mu.Unlock()
		r.update()
		detail, err := r.step(ctx, st)
		if ctx.Err() != nil {
			err = r.ctxErr(ctx, detail)
		}
		r.mu.Lock()
		sr := &r.res.Steps[i]
		sr.MS = time.Since(t0).Milliseconds()
		sr.Detail = detail
		if err != nil {
			sr.Status, sr.Error = Fail, err.Error()
			r.res.Status = Fail
			r.res.Error = fmt.Sprintf("step %d (line %d) %s: %v", i+1, st.Line, st.Text, err)
			failed = true
		} else {
			sr.Status = Pass
		}
		r.mu.Unlock()
		if err != nil {
			r.logf("FAIL %s: %v", st.Text, err)
		} else {
			r.logf("ok   %s%s", st.Text, suffix(detail))
		}
	}
	r.teardown()
	if !failed {
		r.res.Status = Pass
	}
}

// ctxErr says why the scenario's context ended: its timeout, or a stop.
func (r *runner) ctxErr(ctx context.Context, detail string) error {
	why := "stopped"
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		why = fmt.Sprintf("scenario timeout (%s)", r.sc.Timeout)
	}
	if detail != "" {
		return fmt.Errorf("%s: %s", why, detail)
	}
	return errors.New(why)
}

func suffix(d string) string {
	if d == "" {
		return ""
	}
	return " (" + d + ")"
}

func (r *runner) abort(s Status, msg string) {
	r.mu.Lock()
	r.res.Status, r.res.Error = s, msg
	for i := range r.res.Steps {
		r.res.Steps[i].Status = Skip
	}
	r.mu.Unlock()
	r.logf("%s", msg)
}

// ready waits for registration (where asked) and idle lines.
func (r *runner) ready(ctx context.Context) error {
	deadline := time.Now().Add(20 * time.Second)
	for {
		states := r.states()
		var waiting []string
		var info []PhoneInfo
		for _, ref := range r.sc.Phones {
			st, ok := states[ref.Alias]
			if !ok {
				waiting = append(waiting, ref.Alias+" (not running)")
				continue
			}
			info = append(info, PhoneInfo{Alias: ref.Alias, ID: st.ID, Name: st.Name, Identity: st.Identity, Conn: st.Connection})
			if ref.Register {
				switch st.Reg {
				case phone.RegFailed:
					return fmt.Errorf("phone %s (%s): registration failed: %d %s", ref.Alias, st.Name, st.RegCode, st.RegReason)
				case phone.RegRegistered:
				default:
					w := fmt.Sprintf("%s registering", ref.Alias)
					if st.Error != "" {
						w += ": " + st.Error
					}
					waiting = append(waiting, w)
					continue
				}
			}
			for _, l := range st.Lines {
				if l.Status != phone.LineIdle {
					waiting = append(waiting, fmt.Sprintf("%s L%d busy (%s)", ref.Alias, l.Index+1, l.Status))
				}
			}
		}
		if len(waiting) == 0 {
			r.mu.Lock()
			r.res.Phones = info
			r.mu.Unlock()
			for _, p := range info {
				r.logf("phone %s = %s <%s> %s", p.Alias, p.Name, p.Identity, p.Conn)
			}
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("phones not ready: %s", strings.Join(waiting, "; "))
		}
		sleep(ctx, 100*time.Millisecond)
	}
}

// teardown hangs up whatever the scenario left and waits briefly for idle lines.
func (r *runner) teardown() {
	busy := func() []string {
		var out []string
		for alias, st := range r.states() {
			for _, l := range st.Lines {
				if l.Status != phone.LineIdle {
					out = append(out, fmt.Sprintf("%s L%d", alias, l.Index+1))
				}
			}
		}
		return out
	}
	if len(busy()) == 0 {
		return
	}
	for alias, st := range r.states() {
		for _, l := range st.Lines {
			if l.Status != phone.LineIdle && l.Status != phone.LineEnding {
				_ = r.h.Hangup(r.ids[alias], l.Index)
			}
		}
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if len(busy()) == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	r.logf("cleanup: lines still busy: %s", strings.Join(busy(), ", "))
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// states maps aliases to the current phone states.
func (r *runner) states() map[string]phone.State {
	byID := map[string]phone.State{}
	for _, s := range r.h.Phones() {
		byID[s.ID] = s
	}
	out := map[string]phone.State{}
	for alias, id := range r.ids {
		if s, ok := byID[id]; ok {
			out[alias] = s
		}
	}
	return out
}

// ---- variables ----

var varRe = regexp.MustCompile(`\$\{([a-z][a-z0-9_]*)\.([A-Za-z0-9_]+)\}`)

func (r *runner) expand(s string) (string, error) {
	var bad error
	states := r.states()
	out := varRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := varRe.FindStringSubmatch(m)
		who, field := sub[1], sub[2]
		if who == "env" {
			v, ok := os.LookupEnv(field)
			if !ok {
				bad = fmt.Errorf("environment variable %s is not set", field)
			}
			return v
		}
		st, ok := states[who]
		if !ok {
			bad = fmt.Errorf("unknown phone %q in %s", who, m)
			return m
		}
		user, domain, _ := strings.Cut(st.Identity, "@")
		switch field {
		case "ext", "user":
			return user
		case "domain":
			return domain
		case "identity":
			return st.Identity
		case "uri":
			return "sip:" + st.Identity
		case "name":
			return st.Name
		case "id":
			return st.ID
		}
		bad = fmt.Errorf("%s: unknown field %q (ext, domain, identity, uri, name, id)", m, field)
		return m
	})
	if bad == nil && strings.Contains(out, "${") {
		bad = fmt.Errorf("cannot expand %q", s)
	}
	return out, bad
}

// arg returns an argument with variables expanded, or def.
func (r *runner) arg(st Step, name, def string) (string, error) {
	v, ok := st.Args[name]
	if !ok {
		return def, nil
	}
	v, err := r.expand(v)
	if err != nil {
		return "", err
	}
	if as, ok := specs[st.Action].args[name]; ok {
		if err := checkArg(as, v); err != nil {
			return "", fmt.Errorf("%s: %v", name, err)
		}
	}
	return v, nil
}

// ---- steps ----

func (r *runner) step(ctx context.Context, st Step) (string, error) {
	sp := specs[st.Action]
	if st.Action == "wait" {
		v, err := r.arg(st, "for", "")
		if err != nil {
			return "", err
		}
		d, _ := parseDur(v)
		sleep(ctx, d)
		return "", nil
	}
	switch st.Action {
	case "pbx_command":
		return r.pbxCommand(ctx, st)
	case "expect_pbx_event":
		return r.expectPBXEvent(ctx, st, sp)
	}
	if sp.expect {
		return r.expect(ctx, st, sp)
	}
	var details []string
	for _, alias := range st.Targets {
		d, err := r.act(st, alias)
		if err != nil {
			if len(st.Targets) > 1 {
				err = fmt.Errorf("%s: %w", alias, err)
			}
			return strings.Join(details, "; "), err
		}
		if d != "" {
			if len(st.Targets) > 1 {
				d = alias + ": " + d
			}
			details = append(details, d)
		}
	}
	return strings.Join(details, "; "), nil
}

// lineFor returns the line an action or check uses: the `line` argument (which becomes
// the phone's current line) or the current one.
func (r *runner) lineFor(st Step, alias string) (int, bool, error) {
	v, err := r.arg(st, "line", "")
	if err != nil {
		return 0, false, err
	}
	if v == "" {
		return r.cur[alias], false, nil
	}
	n, _ := strconv.Atoi(v)
	r.cur[alias] = n - 1
	return n - 1, true, nil
}

func (r *runner) act(st Step, alias string) (string, error) {
	id := r.ids[alias]
	ln, explicit, err := r.lineFor(st, alias)
	if err != nil {
		return "", err
	}
	switch st.Action {
	case "dial":
		to, err := r.arg(st, "to", "")
		if err != nil {
			return "", err
		}
		pref := -1
		if explicit {
			pref = ln
		}
		used, err := r.h.Dial(id, pref, to)
		if err != nil {
			return "", err
		}
		r.cur[alias] = used
		return fmt.Sprintf("calling %s on L%d", to, used+1), nil
	case "answer":
		if !explicit {
			st := r.states()[alias]
			if ln >= len(st.Lines) || st.Lines[ln].Status != phone.LineRinging {
				for _, l := range st.Lines {
					if l.Status == phone.LineRinging {
						ln = l.Index
						break
					}
				}
			}
			r.cur[alias] = ln
		}
		return fmt.Sprintf("L%d", ln+1), r.h.Answer(id, ln)
	case "hangup":
		return fmt.Sprintf("L%d", ln+1), r.h.Hangup(id, ln)
	case "hold", "unhold":
		return fmt.Sprintf("L%d", ln+1), r.h.Hold(id, ln, st.Action == "hold")
	case "send_dtmf":
		digits, err := r.arg(st, "digits", "")
		if err != nil {
			return "", err
		}
		mode, _ := r.arg(st, "mode", "")
		return "", r.h.SendDTMF(id, ln, digits, mode)
	case "transfer":
		to, err := r.arg(st, "to", "")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("L%d to %s", ln+1, to), r.h.Transfer(id, ln, to)
	case "attended_transfer":
		w, err := r.arg(st, "with", "")
		if err != nil {
			return "", err
		}
		other, _ := strconv.Atoi(w)
		return fmt.Sprintf("L%d with L%d", ln+1, other), r.h.AttendedTransfer(id, ln, other-1)
	case "reinvite":
		c, err := r.arg(st, "codec", "")
		if err != nil {
			return "", err
		}
		return "", r.h.Reinvite(id, ln, c)
	case "auto_answer", "early_media":
		v, err := r.arg(st, "on", "")
		if err != nil {
			return "", err
		}
		on, _ := strconv.ParseBool(v)
		if st.Action == "auto_answer" {
			return "", r.h.SetAutoAnswer(id, on)
		}
		return "", r.h.SetEarlyMedia(id, on)
	case "provision":
		eh, ok := r.h.(EmulatedHost)
		if !ok {
			return "", fmt.Errorf("provision: this runner has no emulated phones")
		}
		// Errors show in expect_provisioned (a failed fetch may be what the test wants).
		if err := eh.ProvisionNow(id); err != nil {
			return err.Error(), nil
		}
		return "", nil
	case "press_key", "dnd":
		eh, ok := r.h.(EmulatedHost)
		if !ok {
			return "", fmt.Errorf("%s: this runner has no emulated phones", st.Action)
		}
		if s := r.states()[alias]; s.Emulation == nil {
			return "", fmt.Errorf("%s: phone %s is not an emulated model (set model:)", st.Action, alias)
		}
		if st.Action == "dnd" {
			v, err := r.arg(st, "on", "")
			if err != nil {
				return "", err
			}
			on, _ := strconv.ParseBool(v)
			return "", eh.SetDND(id, on)
		}
		key, module, err := r.keyArgs(st)
		if err != nil {
			return "", err
		}
		used, err := eh.PressKey(id, module, key)
		if err != nil {
			return "", err
		}
		if used >= 0 {
			r.cur[alias] = used
			return fmt.Sprintf("%s → L%d", keyName(module, key), used+1), nil
		}
		return keyName(module, key), nil
	}
	return "", fmt.Errorf("action %s is not implemented", st.Action)
}

func (r *runner) keyArgs(st Step) (key, module int, err error) {
	k, err := r.arg(st, "key", "")
	if err != nil {
		return 0, 0, err
	}
	m, err := r.arg(st, "module", "0")
	if err != nil {
		return 0, 0, err
	}
	key, _ = strconv.Atoi(k)
	module, _ = strconv.Atoi(m)
	return key, module, nil
}

func keyName(module, key int) string {
	if module > 0 {
		return fmt.Sprintf("module %d key %d", module, key)
	}
	return fmt.Sprintf("key %d", key)
}

// check looks at one phone's state: ok, and a description of what it saw.
type check func(st phone.State) (bool, string)

func (r *runner) expect(ctx context.Context, st Step, sp spec) (string, error) {
	wait := sp.within
	if v, err := r.arg(st, "within", ""); err != nil {
		return "", err
	} else if v != "" {
		wait, _ = parseDur(v)
	}
	checks := map[string]check{}
	for _, alias := range st.Targets {
		c, err := r.checkFor(st, alias)
		if err != nil {
			return "", err
		}
		checks[alias] = c
	}
	deadline := time.Now().Add(wait)
	for {
		states := r.states()
		var seen []string
		all := true
		for _, alias := range st.Targets {
			s, ok := states[alias]
			if !ok {
				return "", fmt.Errorf("phone %s is gone", alias)
			}
			good, what := checks[alias](s)
			if !good {
				all = false
			}
			if len(st.Targets) > 1 {
				what = alias + ": " + what
			}
			seen = append(seen, what)
		}
		detail := strings.Join(seen, "; ")
		if all {
			return detail, nil
		}
		if time.Now().After(deadline) {
			return detail, fmt.Errorf("not within %s: %s", wait, detail)
		}
		if ctx.Err() != nil {
			return detail, r.ctxErr(ctx, detail)
		}
		sleep(ctx, r.opt.Poll)
	}
}

func lineAt(s phone.State, i int) (phone.Line, bool) {
	if i < 0 || i >= len(s.Lines) {
		return phone.Line{}, false
	}
	return s.Lines[i], true
}

func (r *runner) checkFor(st Step, alias string) (check, error) {
	_, explicit, err := r.lineFor(st, alias)
	if err != nil {
		return nil, err
	}
	statusIs := func(want phone.LineStatus, anyLine bool) check {
		return func(s phone.State) (bool, string) {
			if anyLine && !explicit {
				for _, l := range s.Lines {
					if l.Status == want {
						r.cur[alias] = l.Index
						return true, fmt.Sprintf("L%d %s", l.Index+1, want)
					}
				}
			}
			l, ok := lineAt(s, r.cur[alias])
			if !ok {
				return false, fmt.Sprintf("no L%d", r.cur[alias]+1)
			}
			return l.Status == want, fmt.Sprintf("L%d %s", l.Index+1, describe(l))
		}
	}
	str := func(name, def string) string { v, _ := r.arg(st, name, def); return v }
	switch st.Action {
	case "expect_registered":
		return func(s phone.State) (bool, string) { return s.Reg == phone.RegRegistered, regText(s) }, nil
	case "expect_registration":
		want := phone.RegStatus(str("status", ""))
		code, _ := strconv.Atoi(str("code", "0"))
		return func(s phone.State) (bool, string) {
			return s.Reg == want && (code == 0 || s.RegCode == code), regText(s)
		}, nil
	case "expect_ringing":
		return statusIs(phone.LineRinging, true), nil
	case "expect_ringback":
		return statusIs(phone.LineRingback, true), nil
	case "expect_connected":
		return statusIs(phone.LineConnected, false), nil
	case "expect_held":
		return statusIs(phone.LineHeld, false), nil
	case "expect_idle":
		last := str("last", "")
		base := statusIs(phone.LineIdle, false)
		return func(s phone.State) (bool, string) {
			ok, what := base(s)
			l, _ := lineAt(s, r.cur[alias])
			if l.Last != "" {
				what += ", last: " + l.Last
			}
			return ok && (last == "" || containsFold(l.Last, last)), what
		}, nil
	case "expect_audio", "expect_early_media":
		from := str("from", "peer")
		if fp, _ := strconv.ParseBool(str("from_peer", "false")); fp {
			from = "peer"
		}
		early := st.Action == "expect_early_media"
		tx, _ := strconv.ParseBool(str("tx", strconv.FormatBool(!early)))
		want := -1
		echo := from == "echo"
		if from != "peer" && !echo {
			fs, ok := r.states()[from]
			if !ok {
				return nil, fmt.Errorf("from: unknown phone %q", from)
			}
			want = fs.Index % 14
		}
		var base int64 = -1 // rx packets when the check started: audio must still flow
		return func(s phone.State) (bool, string) {
			l, ok := lineAt(s, r.cur[alias])
			if !ok || l.Audio == nil {
				return false, fmt.Sprintf("L%d %s, no audio", r.cur[alias]+1, describe(l))
			}
			a := l.Audio
			if base < 0 {
				base = a.RxPackets
			}
			what := fmt.Sprintf("L%d %s", l.Index+1, audioText(a, r.nameOf))
			good := a.Status == "tone" && !a.HearOwn && a.HearIndex >= 0 && a.RxPackets > base
			if echo {
				good = a.Status == "tone" && a.HearOwn && a.RxPackets > base
			}
			if want >= 0 {
				good = good && a.HearIndex%14 == want
			}
			if early {
				good = good && l.Early
				if !l.Early {
					what += ", not early media"
				}
			}
			if tx {
				good = good && (a.Tx == "ok" || a.Tx == "echo")
			}
			return good, what
		}, nil
	case "expect_dtmf":
		digits, method := str("digits", ""), str("method", "any")
		return func(s phone.State) (bool, string) {
			l, _ := lineAt(s, r.cur[alias])
			d := l.DTMF
			got := map[string]string{"rfc4733": d.RFC4733, "inband": d.Inband, "info": d.Info}
			what := fmt.Sprintf("L%d received rtp %q, tones %q, info %q", l.Index+1, d.RFC4733, d.Inband, d.Info)
			if method != "any" {
				return strings.Contains(got[method], digits), what
			}
			return strings.Contains(d.RFC4733, digits) || strings.Contains(d.Inband, digits) || strings.Contains(d.Info, digits), what
		}, nil
	case "expect_sip":
		src, ok := r.h.(SIPSource)
		if !ok {
			return nil, fmt.Errorf("expect_sip: this runner keeps no SIP log")
		}
		method, dir := strings.ToUpper(str("method", "INVITE")), str("dir", "in")
		hdr, contains := str("header", ""), str("contains", "")
		status, _ := strconv.Atoi(str("status", "0"))
		id, since := r.ids[alias], r.start.UnixMicro()
		what := method + " " + dir
		if status > 0 {
			what = fmt.Sprintf("%d (%s) %s", status, method, dir)
		}
		return func(phone.State) (bool, string) {
			msgs := src.SIPMessages([]string{id}, since)
			seen := ""
			for i := len(msgs) - 1; i >= 0; i-- {
				m := msgs[i]
				if m.Dir != dir || !strings.EqualFold(m.Method, method) || (status > 0) != (m.Status > 0) || (status > 0 && m.Status != status) {
					continue
				}
				if hdr == "" {
					if strings.Contains(m.Raw, contains) {
						return true, what + ": " + m.Summary
					}
					seen = what + ": no " + strconv.Quote(contains)
					continue
				}
				vals := sipHeader(m.Raw, hdr)
				for _, v := range vals {
					if strings.Contains(v, contains) {
						return true, fmt.Sprintf("%s: %s: %s", what, hdr, v)
					}
				}
				if seen == "" {
					seen = fmt.Sprintf("%s: %s: %s", what, hdr, strings.Join(vals, ", "))
					if len(vals) == 0 {
						seen = fmt.Sprintf("%s without %s", what, hdr)
					}
				}
			}
			if seen == "" {
				seen = "no " + what
			}
			return false, seen
		}, nil
	case "expect_codec":
		c := str("codec", "")
		return func(s phone.State) (bool, string) {
			l, _ := lineAt(s, r.cur[alias])
			if l.Audio == nil {
				return false, fmt.Sprintf("L%d %s, no audio", l.Index+1, describe(l))
			}
			return strings.EqualFold(l.Audio.Codec, c), fmt.Sprintf("L%d codec %s", l.Index+1, l.Audio.Codec)
		}, nil
	case "expect_mos":
		min, _ := strconv.ParseFloat(str("min", "0"), 64)
		dir := str("direction", "rx")
		return func(s phone.State) (bool, string) {
			l, _ := lineAt(s, r.cur[alias])
			q := l.Quality
			if q == nil {
				return false, fmt.Sprintf("L%d no RTCP stats yet", l.Index+1)
			}
			what := fmt.Sprintf("L%d MOS rx %.2f tx %.2f", l.Index+1, q.RxMOS, q.TxMOS)
			switch dir {
			case "tx":
				return q.TxMOS >= min, what
			case "both":
				return q.RxMOS >= min && q.TxMOS >= min, what
			}
			return q.RxMOS >= min, what
		}, nil
	case "expect_transfer":
		c := str("contains", "")
		return func(s phone.State) (bool, string) {
			l, _ := lineAt(s, r.cur[alias])
			t := l.Transfer
			if t == "" {
				t = l.Last
			}
			return containsFold(t, c), fmt.Sprintf("L%d transfer %q", l.Index+1, t)
		}, nil
	case "expect_timer":
		n, _ := strconv.Atoi(str("refreshes", "1"))
		return func(s phone.State) (bool, string) {
			l, _ := lineAt(s, r.cur[alias])
			if l.Timer == nil {
				return false, fmt.Sprintf("L%d no session timer", l.Index+1)
			}
			t := l.Timer
			return t.Refreshes >= n, fmt.Sprintf("L%d %ds by %s, %d refreshes%s", l.Index+1, t.Expires, t.Refresher, t.Refreshes, suffix(t.Error))
		}, nil
	case "expect_key":
		key, module, err := r.keyArgs(st)
		if err != nil {
			return nil, err
		}
		want := str("lamp", "")
		if want == "off" {
			want = ""
		}
		return emulated(func(e *phone.Emulation) (bool, string) {
			for _, k := range e.Keys {
				if k.Module == module && k.Index == key {
					lamp := string(k.Lamp)
					if lamp == "" {
						lamp = "off"
					}
					return string(k.Lamp) == want, fmt.Sprintf("%s (%s %s) lamp %s%s", keyName(module, key), k.Kind, k.Value, lamp, suffix(k.Detail))
				}
			}
			return false, keyName(module, key) + " is not assigned"
		}), nil
	case "expect_mwi":
		waiting, _ := strconv.ParseBool(str("waiting", "true"))
		n, _ := strconv.Atoi(str("new", "0"))
		return emulated(func(e *phone.Emulation) (bool, string) {
			if e.MWI == nil {
				return false, "no message-summary yet"
			}
			m := e.MWI
			return m.Waiting == waiting && m.New >= n, fmt.Sprintf("waiting %v, %d new / %d old", m.Waiting, m.New, m.Old)
		}), nil
	case "expect_subscription":
		ev, target, status := str("event", ""), str("target", ""), str("status", "active")
		return emulated(func(e *phone.Emulation) (bool, string) {
			var seen []string
			ok := false
			for _, sub := range e.Subs {
				if (ev == "" || sub.Event == ev) && (target == "" || strings.Contains(sub.Target, target)) {
					seen = append(seen, fmt.Sprintf("%s %s %s%s", sub.Event, sub.Target, sub.Status, suffix(sub.Reason)))
					ok = ok || sub.Status == status
				}
			}
			if len(seen) == 0 {
				return false, "no matching subscription"
			}
			return ok, strings.Join(seen, ", ")
		}), nil
	case "expect_check_sync":
		action := str("action", "")
		n, _ := strconv.Atoi(str("count", "1"))
		return emulated(func(e *phone.Emulation) (bool, string) {
			c := e.CheckSync
			if c == nil {
				return false, "no check-sync NOTIFY"
			}
			return c.Count >= n && (action == "" || c.Action == action), fmt.Sprintf("%d check-sync, last %q → %s", c.Count, c.Event, c.Action)
		}), nil
	case "expect_provisioned":
		status, file := str("status", "usable"), str("file", "")
		maxWarn, _ := strconv.Atoi(str("max_warnings", "-1"))
		return emulated(func(e *phone.Emulation) (bool, string) {
			pv := e.Provision
			if pv == nil {
				return false, "not provisioned"
			}
			warns := 0
			for _, n := range pv.Warnings {
				if n.Level == "warn" {
					warns++
				}
			}
			what := fmt.Sprintf("%s from %s, %d file(s), %d account(s), %d key(s), %d warning(s)%s", pv.Status, pv.Source, len(pv.Files), pv.Accounts, pv.Keys, warns, suffix(pv.Error))
			ok := pv.Status == status || status == "usable" && (pv.Status == "ok" || pv.Status == "warnings")
			if maxWarn >= 0 && warns > maxWarn {
				ok = false
			}
			if file != "" {
				got := false
				for _, f := range pv.Files {
					got = got || f.Status == "ok" && f.Name == file
				}
				if !got {
					ok, what = false, what+", "+file+" not fetched"
				}
			}
			return ok, what
		}), nil
	case "expect_intercom":
		base := statusIs(phone.LineConnected, true)
		return func(s phone.State) (bool, string) {
			ok, what := base(s)
			l, _ := lineAt(s, r.cur[alias])
			if !l.Intercom {
				what += ", not an intercom call"
			}
			return ok && l.Intercom, what
		}, nil
	}
	return nil, fmt.Errorf("expectation %s is not implemented", st.Action)
}

// emulated wraps a check of an emulated phone's state.
func emulated(f func(e *phone.Emulation) (bool, string)) check {
	return func(s phone.State) (bool, string) {
		if s.Emulation == nil {
			return false, "not an emulated phone model (set model:)"
		}
		return f(s.Emulation)
	}
}

func (r *runner) nameOf(index, line int) string {
	for _, s := range r.h.Phones() {
		if s.Index%14 == index%14 {
			if line >= 0 {
				return fmt.Sprintf("%s L%d", s.Name, line+1)
			}
			return s.Name
		}
	}
	return fmt.Sprintf("tone #%d", index+1)
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func regText(s phone.State) string {
	t := string(s.Reg)
	if s.RegCode != 0 {
		t += fmt.Sprintf(" %d", s.RegCode)
	}
	if s.RegReason != "" {
		t += " " + s.RegReason
	}
	if s.Error != "" {
		t += " (" + s.Error + ")"
	}
	return t
}

func describe(l phone.Line) string {
	if l.Status == "" {
		return "missing"
	}
	t := string(l.Status)
	if l.Early {
		t += " (early media)"
	}
	return t
}

func audioText(a *phone.Audio, name func(int, int) string) string {
	var rx string
	switch {
	case a.Status != "tone":
		rx = "rx " + a.Status
	case a.HearOwn:
		rx = "rx own beacon"
	case a.HearIndex >= 0:
		rx = "hearing " + name(a.HearIndex, a.HearLine)
	default:
		rx = "rx tone"
	}
	tx := a.Tx
	if tx == "" {
		tx = "checking"
	}
	if a.TxBy != "" {
		tx += " (" + a.TxBy + ")"
	}
	return fmt.Sprintf("%s %s, %s, tx %s", a.Codec, a.Media, rx, tx)
}

// sipHeader returns the values of a header (case-insensitive) in a raw SIP message.
func sipHeader(raw, name string) []string {
	var out []string
	for _, ln := range strings.Split(raw, "\n") {
		ln = strings.TrimRight(ln, "\r")
		if ln == "" {
			break // end of headers
		}
		k, v, ok := strings.Cut(ln, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), name) {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

// ---- PBX console steps (Phase 7) ----

func (r *runner) pbxConn(st Step) (PBXHost, string, error) {
	ph, ok := r.h.(PBXHost)
	if !ok {
		return nil, "", fmt.Errorf("%s: this runner has no PBX connections", st.Action)
	}
	conn, err := r.arg(st, "conn", "")
	if err != nil {
		return nil, "", err
	}
	opened, err := ph.PBXOpen(conn)
	if err != nil {
		return nil, "", fmt.Errorf("connect %s: %w", conn, err)
	}
	if opened {
		if r.pbx == nil {
			r.pbx = map[string]bool{}
		}
		r.pbx[conn] = true
		r.logf("connected to %s", conn)
	}
	return ph, conn, nil
}

// pbxCommand sends a command; with within, it sends it again until the answer is
// right (e.g. for PBX state that is written asynchronously).
func (r *runner) pbxCommand(ctx context.Context, st Step) (string, error) {
	w, err := r.arg(st, "within", "")
	if err != nil {
		return "", err
	}
	if w == "" {
		return r.pbxCommandOnce(st)
	}
	wait, _ := parseDur(w)
	deadline := time.Now().Add(wait)
	for {
		d, err := r.pbxCommandOnce(st)
		var ro *pbxapi.ErrReadOnly
		if err == nil || errors.As(err, &ro) || time.Now().After(deadline) {
			if err != nil && !errors.As(err, &ro) {
				err = fmt.Errorf("not within %s: %w", wait, err)
			}
			return d, err
		}
		if sleep(ctx, 250*time.Millisecond); ctx.Err() != nil {
			return d, ctx.Err()
		}
	}
}

func (r *runner) pbxCommandOnce(st Step) (string, error) {
	ph, conn, err := r.pbxConn(st)
	if err != nil {
		return "", err
	}
	cmd, err := r.arg(st, "cmd", "")
	if err != nil {
		return "", err
	}
	want, err := r.arg(st, "expect", "")
	if err != nil {
		return "", err
	}
	okArg, _ := r.arg(st, "ok", "true")
	wantOK := okArg != "false"
	resp, err := ph.PBXRun(conn, cmd)
	var ro *pbxapi.ErrReadOnly
	if errors.As(err, &ro) && !wantOK {
		return "refused: " + ro.Why, nil
	}
	if err != nil {
		return "", err
	}
	all := resp.Text
	for k, v := range resp.Fields {
		all += "\n" + k + ": " + v
	}
	for _, e := range resp.Events {
		all += "\n" + e.Raw
	}
	first := strings.TrimSpace(resp.Text)
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i] + " …"
	}
	if first == "" {
		first = fmt.Sprintf("%d fields, %d items", len(resp.Fields), len(resp.Events))
	}
	r.logf("%s> %s\n%s", conn, cmd, strings.TrimRight(all, "\n"))
	if resp.OK != wantOK {
		if wantOK {
			return first, fmt.Errorf("the PBX refused it: %s", first)
		}
		return first, fmt.Errorf("the PBX accepted it")
	}
	if want != "" && !strings.Contains(all, want) {
		return first, fmt.Errorf("the answer has no %q", want)
	}
	return first, nil
}

func (r *runner) expectPBXEvent(ctx context.Context, st Step, sp spec) (string, error) {
	ph, conn, err := r.pbxConn(st)
	if err != nil {
		return "", err
	}
	wait := sp.within
	if v, err := r.arg(st, "within", ""); err != nil {
		return "", err
	} else if v != "" {
		wait, _ = parseDur(v)
	}
	name, err := r.arg(st, "name", "")
	if err != nil {
		return "", err
	}
	contains, err := r.arg(st, "contains", "")
	if err != nil {
		return "", err
	}
	alias, err := r.arg(st, "phone", "")
	if err != nil {
		return "", err
	}
	phoneID := ""
	if alias != "" {
		if phoneID = r.ids[alias]; phoneID == "" {
			return "", fmt.Errorf("phone: unknown phone %q", alias)
		}
	}
	what := "an event"
	if name != "" {
		what = name
	}
	if contains != "" {
		what += " with " + strconv.Quote(contains)
	}
	if alias != "" {
		what += " about " + alias
	}
	deadline := time.Now().Add(wait)
	for {
		n := 0
		for _, e := range ph.PBXEventsSince(conn, r.start.UnixMicro()) {
			n++
			if name != "" && !strings.EqualFold(e.Name, name) {
				continue
			}
			if contains != "" && !strings.Contains(e.Raw, contains) {
				continue
			}
			if phoneID != "" && !slices.Contains(e.Phones, phoneID) {
				continue
			}
			return fmt.Sprintf("%s at %.3fs", e.Name, float64(e.Time-r.start.UnixMicro())/1e6), nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("no %s within %s (%d events from %s)", what, wait, n, conn)
		}
		if sleep(ctx, 100*time.Millisecond); ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
}
