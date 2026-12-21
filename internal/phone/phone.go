package phone

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/EllisGL/super-voip-sip-tester/internal/siplog"
	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

// Settings is everything a phone needs, resolved from the config store.
type Settings struct {
	Slot     config.PhoneSlot
	Profile  config.Profile
	Account  config.Account
	Password string
	Index    int // position in the workspace; selects the ID tone

	// Emulated phone model (nil = a generic phone). Keys are the resolved key assignments
	// (manual: the slot's; provisioned: from the files).
	Model *models.Model
	Keys  []config.Key
	// OnCheckSync handles a check-sync NOTIFY (the app re-provisions); nil = the phone
	// re-registers, or restarts when the model reboots.
	OnCheckSync func(event string, reboot bool)
}

const (
	registerTimeout = 10 * time.Second
	retryDelay      = 15 * time.Second
	hangupTimeout   = 5 * time.Second
)

// Phone is one softphone: its registration, lines, calls, media and audio checks, and,
// for an emulated model, its keys and subscriptions. Its methods are safe to call
// from several goroutines; changes are reported through the notify callback.
type Phone struct {
	log    *slog.Logger
	notify func(State)
	sipLog *siplog.Log // every SIP message this phone sends and receives

	mu        sync.Mutex // guards the fields below; callbacks (notify) run without it
	s         Settings
	st        State
	lines     []*line
	running   bool
	closed    bool // removed: Close was called, Start refuses
	ua        *sipgo.UserAgent
	dg        *diago.Diago
	reg       *diago.RegisterTransaction
	local     string
	route     *route          // how requests reach the server
	ctx       context.Context // lifetime of the current UA
	cancel    context.CancelFunc
	regGen    int // bumps on every (re)register/unregister so stale results are ignored
	regCancel context.CancelFunc
	regDone   chan struct{} // closed when the registration loop has exited
	tickDone  chan struct{}

	// Emulated model state (emulation.go, subs.go)
	keys       []*keyRT
	dialogs    map[string]entityState // BLF state per monitored user
	presence   map[string]entityState
	mwi        *MWI
	dnd        bool
	subs       []*subscription
	subsCancel context.CancelFunc
	subsWG     *sync.WaitGroup
	subClient  *sipgo.Client
	subContact *sip.ContactHeader
	checkSync  *CheckSync
	provision  *Provision
}

// New creates a stopped phone. notify is called (from any goroutine) with a fresh
// snapshot after every state change, and every 500 ms while a call is up.
func New(s Settings, notify func(State), log *slog.Logger) *Phone {
	if log == nil {
		log = slog.Default()
	}
	p := &Phone{log: log, notify: notify, sipLog: siplog.NewLog(sipLogSize)}
	p.setSettingsLocked(s)
	return p
}

const sipLogSize = 5000

// SIPLog is the phone's message log (kept across restarts until cleared).
func (p *Phone) SIPLog() *siplog.Log { return p.sipLog }

func (p *Phone) setSettingsLocked(s Settings) {
	p.s = s
	n := s.Slot.EffectiveLines()
	p.lines = make([]*line, n)
	for i := range p.lines {
		p.lines[i] = &line{idx: i, status: LineIdle}
	}
	pr := s.Profile
	p.st = State{
		ID: s.Slot.ID, Name: s.Slot.Name, Index: s.Index, ToneHz: tone.IDFreq(s.Index),
		Reg:        RegOffline,
		Identity:   s.Account.User + "@" + uriHost(p.domain()),
		Connection: fmt.Sprintf("%s · %s · %s:%d", strings.ToUpper(string(pr.Transport)), mediaLabel(pr.Media), pr.Server, pr.EffectivePort()),
		AutoAnswer: s.Slot.AutoAnswer,
		EarlyMedia: s.Slot.EarlyMedia,
	}
	if pr.Insecure && (pr.Transport == config.TLS || pr.Transport == config.WSS) {
		p.st.Connection += " · ⚠ certificate not verified"
	}
	p.setupEmulationLocked()
}

func mediaLabel(m config.MediaMode) string {
	switch m {
	case config.MediaSDES:
		return "SRTP"
	case config.MediaWebRTC:
		return "WebRTC"
	}
	return "RTP"
}

// uriHost brackets IPv6 literals for use in SIP URIs (sipgo joins host and port as is).
func uriHost(h string) string {
	if strings.Contains(h, ":") && !strings.HasPrefix(h, "[") {
		return "[" + h + "]"
	}
	return h
}

func (p *Phone) domain() string {
	if p.s.Account.Domain != "" {
		return p.s.Account.Domain
	}
	return p.s.Profile.Server
}

// State returns the current snapshot.
func (p *Phone) State() State {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snapshotLocked()
}

func (p *Phone) snapshotLocked() State {
	st := p.st
	st.LocalAddr = p.local
	st.Lines = make([]Line, len(p.lines))
	for i, l := range p.lines {
		st.Lines[i] = l.snapshot()
	}
	st.Emulation = p.emulationSnapshotLocked()
	return st
}

func (p *Phone) changed() {
	p.mu.Lock()
	st := p.snapshotLocked()
	p.mu.Unlock()
	if p.notify != nil {
		p.notify(st)
	}
}

// Start creates the SIP user agent and registers. Registration runs in the background;
// its result shows up in the state.
func (p *Phone) Start() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ErrClosed
	}
	if p.running {
		p.mu.Unlock()
		return nil
	}
	pr, domain := p.s.Profile, p.domain()
	p.mu.Unlock()
	// DNS may take a while: resolve without holding the lock.
	rt, err := resolveRoute(context.Background(), pr, domain)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ErrClosed
	}
	if p.running {
		p.mu.Unlock()
		return nil
	}
	if err == nil {
		err = p.startLocked(rt)
	}
	if err != nil {
		p.st.Reg, p.st.Error = RegFailed, err.Error()
		p.st.RegReason = err.Error()
	} else {
		p.st.Error = ""
	}
	p.mu.Unlock()
	p.changed()
	if err != nil {
		return err
	}
	p.Register()
	return nil
}

func (p *Phone) startLocked(rt *route) error {
	pr, acc := p.s.Profile, p.s.Account
	if err := pr.Validate(); err != nil {
		return err
	}
	local, err := localIP(pr, rt.target())
	if err != nil {
		return err
	}
	tlsConf, err := tlsConfig(pr)
	if err != nil {
		return err
	}
	path := pr.EffectiveWSPath()
	ua, err := sipgo.NewUA(
		// From user = extension: Asterisk identifies endpoints by it (FreeSWITCH by the auth user).
		sipgo.WithUserAgent(acc.User),
		sipgo.WithUserAgentHostname(p.domain()),
		sipgo.WithUserAgenTLSConfig(tlsConf),
		sipgo.WithUserAgentTransportLayerOptions(sip.WithTransportLayerTransports(sip.TransportsConfig{
			WS:  &sip.TransportWS{DialURI: func(addr string) string { return "ws://" + addr + path }},
			WSS: &sip.TransportWSS{TransportWS: &sip.TransportWS{DialURI: func(addr string) string { return "wss://" + addr + path }}},
		})),
	)
	if err != nil {
		return err
	}
	t := diago.Transport{Transport: string(pr.Transport), BindHost: local}
	if pr.Media == config.MediaSDES {
		t.MediaSRTP = 1
	}
	codecs, err := mediaCodecs(pr.EffectiveCodecs())
	if err != nil {
		ua.Close()
		return err
	}
	// Our own server, so requests diago has no handler for (UPDATE, MESSAGE, ...) also go
	// through requestMiddleware before they are refused.
	srv, err := sipgo.NewServer(ua, sipgo.WithServerLogger(p.log))
	if err != nil {
		ua.Close()
		return err
	}
	srv.OnNoRoute(p.requestMiddleware(methodNotAllowed))
	dg := diago.NewDiago(ua, diago.WithServer(srv), diago.WithTransport(t), diago.WithLogger(p.log),
		diago.WithMediaConfig(diago.MediaConfig{Codecs: codecs}), diago.WithServerRequestMiddleware(p.requestMiddleware))
	siplog.Install().Register(p.s.Slot.ID, acc.User, strings.ToUpper(string(pr.Transport)), p.sipLog)

	ctx, cancel := context.WithCancel(context.Background())
	// Only UDP needs a listener: TCP/TLS/WS/WSS phones get calls over the registration connection.
	if pr.Transport == config.UDP {
		if err := dg.ServeBackground(ctx, p.handleIncoming); err != nil {
			cancel()
			ua.Close()
			return fmt.Errorf("listen: %w", err)
		}
		waitUDPListener(ua)
	} else {
		dg.HandleFunc(p.handleIncoming)
	}
	p.ua, p.dg, p.local, p.ctx, p.cancel, p.running = ua, dg, local, ctx, cancel, true
	p.route, p.st.Route = rt, rt.info()
	p.tickDone = make(chan struct{})
	go p.ticker(ctx, p.tickDone)
	return nil
}

// waitUDPListener waits for the UDP listener to be in sipgo's connection pool. sipgo reports
// the listener ready before it adds the socket to the pool. A REGISTER sent in that window
// misses the pool and tries to bind the same port again ("address already in use").
func waitUDPListener(ua *sipgo.UserAgent) {
	pool := ua.TransportLayer().Pool("udp")
	for deadline := time.Now().Add(time.Second); pool != nil && pool.Size() == 0 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
}

func mediaCodecs(names []string) ([]media.Codec, error) {
	var out []media.Codec
	for _, n := range names {
		c, ok := codec.Lookup(n)
		if !ok {
			return nil, fmt.Errorf("unknown codec %q", n)
		}
		if c.Available() {
			out = append(out, c.Media())
		}
	}
	if len(out) == 0 {
		return nil, errors.New("none of the profile's codecs is available in this build")
	}
	return append(out, media.CodecTelephoneEvent8000), nil
}

// ticker publishes audio levels while a call is up.
func (p *Phone) ticker(ctx context.Context, done chan struct{}) {
	defer close(done)
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		p.mu.Lock()
		busy := false
		for _, l := range p.lines {
			if l.audio != nil {
				busy = true
			}
		}
		p.mu.Unlock()
		if busy {
			p.changed()
		}
	}
}

// Register (re)sends REGISTER in the background and keeps refreshing it.
func (p *Phone) Register() {
	p.stopRegLoop()
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return
	}
	p.regGen++
	gen := p.regGen
	ctx, cancel := context.WithCancel(p.ctx)
	done := make(chan struct{})
	p.regCancel, p.regDone = cancel, done
	p.st.Reg, p.st.RegCode, p.st.RegReason, p.st.RegSince = RegRegistering, 0, "", nowMS()
	p.mu.Unlock()
	p.changed()
	go func() {
		defer close(done)
		p.registerLoop(ctx, gen)
	}()
}

// stopRegLoop stops the registration/refresh loop and waits for it, so the
// RegisterTransaction is not used concurrently.
func (p *Phone) stopRegLoop() {
	p.mu.Lock()
	cancel, done := p.regCancel, p.regDone
	p.regCancel, p.regDone = nil, nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (p *Phone) registerLoop(ctx context.Context, gen int) {
	for ctx.Err() == nil {
		err := p.registerOnce(ctx, gen)
		if p.stale(gen) {
			return
		}
		if err == nil {
			return
		}
		// No answer at all: fail over to the next server at once (RFC 3263 §4.3).
		p.mu.Lock()
		failover := false
		if code, _ := sipError(err); code == 0 && p.route != nil && p.route.idx+1 < len(p.route.targets) {
			failover = p.route.next()
			p.st.Route = p.route.info()
		}
		p.mu.Unlock()
		if !failover {
			select { // retry later; the badge shows the failure meanwhile
			case <-ctx.Done():
				return
			case <-time.After(retryDelay):
			}
			p.mu.Lock()
			if p.route != nil && p.route.idx != 0 { // after trying every target, start over
				p.route.idx = 0
				p.st.Route = p.route.info()
			}
			p.mu.Unlock()
		}
		if p.stale(gen) {
			return
		}
		p.setReg(gen, RegRegistering, 0, "retrying")
	}
}

func (p *Phone) stale(gen int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return gen != p.regGen || !p.running
}

func (p *Phone) setReg(gen int, s RegStatus, code int, reason string) {
	p.mu.Lock()
	if gen != p.regGen {
		p.mu.Unlock()
		return
	}
	p.st.Reg, p.st.RegCode, p.st.RegReason, p.st.RegSince = s, code, reason, nowMS()
	p.mu.Unlock()
	p.changed()
}

// registerOnce registers, then keeps refreshing until a refresh fails (returns the error).
func (p *Phone) registerOnce(ctx context.Context, gen int) error {
	p.mu.Lock()
	dg, pr, acc, pw, rt := p.dg, p.s.Profile, p.s.Account, p.s.Password, p.route
	if dg == nil || !p.running { // stopped meanwhile (Stop clears dg)
		p.mu.Unlock()
		return context.Canceled
	}
	var dest string
	if rt != nil && !rt.direct {
		dest = rt.target().Addr()
	}
	p.mu.Unlock()

	aor := sip.Uri{User: acc.User, Host: uriHost(p.domain()), UriParams: sip.NewParams()}
	opts := diago.RegisterOptions{Username: acc.EffectiveAuthUser(), Password: pw, Expiry: time.Duration(pr.EffectiveExpiry()) * time.Second}
	if dest != "" {
		opts.ProxyHost = dest
	} else {
		aor.Port = pr.EffectivePort()
	}
	aor.UriParams.Add("transport", string(pr.Transport))

	reg, err := dg.RegisterTransaction(ctx, aor, opts)
	if err != nil {
		p.setReg(gen, RegFailed, 0, err.Error())
		return err
	}
	p.mu.Lock()
	for _, h := range p.modelHeadersLocked(false) {
		reg.Origin.AppendHeader(h)
	}
	p.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, registerTimeout)
	t0 := time.Now()
	err = noPanic("register", func() error { return reg.Register(rctx) })
	took := max(time.Since(t0).Milliseconds(), 1)
	cancel()
	if err != nil {
		code, reason := sipError(err)
		p.setReg(gen, RegFailed, code, reason)
		return err
	}
	p.mu.Lock()
	if gen == p.regGen {
		p.reg, p.st.RegTimeMS = reg, took
	}
	p.mu.Unlock()
	p.setReg(gen, RegRegistered, 200, "OK")
	go p.startSubs()
	if err := noPanic("refresh", func() error { return reg.QualifyLoop(ctx) }); err != nil && ctx.Err() == nil && !p.stale(gen) {
		code, reason := sipError(err)
		p.setReg(gen, RegFailed, code, "refresh failed: "+reason)
		return err
	}
	return nil
}

// Unregister removes the registration (Expires: 0) but keeps the UA running.
func (p *Phone) Unregister() {
	p.stopRegLoop()
	p.mu.Lock()
	p.regGen++
	reg := p.reg
	p.reg = nil
	gen := p.regGen
	p.mu.Unlock()
	if reg != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = noPanic("unregister", func() error { return reg.Unregister(ctx) })
		cancel()
	}
	p.mu.Lock()
	if gen == p.regGen {
		p.st.Reg, p.st.RegCode, p.st.RegReason, p.st.RegSince = RegOffline, 0, "", nowMS()
	}
	p.mu.Unlock()
	p.changed()
}

// Stop hangs up every call, unregisters and closes the user agent.
func (p *Phone) Stop() {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return
	}
	lines := append([]*line(nil), p.lines...)
	id := p.s.Slot.ID
	p.mu.Unlock()

	var wg sync.WaitGroup
	for _, l := range lines {
		wg.Add(1)
		go func() { defer wg.Done(); p.endLine(l, true) }()
	}
	wg.Wait()
	p.stopSubs()
	p.Unregister()

	siplog.Install().Unregister(id)
	p.mu.Lock()
	p.running = false
	p.cancel()
	ua, done := p.ua, p.tickDone
	p.ua, p.dg, p.local, p.route, p.st.Route = nil, nil, "", nil, nil
	p.mu.Unlock()
	// A Register() between Unregister and running = false started a loop: wait for it.
	p.stopRegLoop()
	<-done
	if ua != nil {
		_ = ua.Close()
	}
	p.changed()
}

// ErrClosed: the phone was removed (Close); it doesn't start again.
var ErrClosed = errors.New("phone removed")

// Close stops the phone for good. A Start or Apply already on its way (a check-sync
// re-provisioning, which fetches files first) then fails instead of bringing a removed
// phone back to life.
func (p *Phone) Close() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.Stop()
}

// Apply replaces the settings: stop (unregister, close the transport), rebuild, register.
// SetAudio changes the phone's real-audio settings; calls started from now on use them.
func (p *Phone) SetAudio(a config.Audio) {
	p.mu.Lock()
	p.s.Slot.Audio = a
	p.mu.Unlock()
}

// Apply replaces the settings: stop (unregister, close the transport), rebuild, start.
func (p *Phone) Apply(s Settings) error {
	p.Stop()
	p.mu.Lock()
	p.setSettingsLocked(s)
	p.mu.Unlock()
	return p.Start()
}

// SetAutoAnswer changes auto-answer without restarting the phone.
func (p *Phone) SetAutoAnswer(on bool) {
	p.mu.Lock()
	p.s.Slot.AutoAnswer, p.st.AutoAnswer = on, on
	p.mu.Unlock()
	p.changed()
}

// SetEarlyMedia changes whether incoming calls get early media (183) before the answer.
func (p *Phone) SetEarlyMedia(on bool) {
	p.mu.Lock()
	p.s.Slot.EarlyMedia, p.st.EarlyMedia = on, on
	p.mu.Unlock()
	p.changed()
}

// SetIndex changes the phone's position (and so its ID tone) for future calls.
func (p *Phone) SetIndex(i int) {
	p.mu.Lock()
	p.s.Index, p.st.Index, p.st.ToneHz = i, i, tone.IDFreq(i)
	p.mu.Unlock()
	p.changed()
}

// HasActiveCalls reports whether any line is not idle.
func (p *Phone) HasActiveCalls() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.lines {
		if l.status != LineIdle {
			return true
		}
	}
	return false
}

func nowMS() int64 { return time.Now().UnixMilli() }

// sipError extracts a SIP status code and reason from diago/sipgo errors.
func sipError(err error) (int, string) {
	var re interface{ StatusCode() int }
	if errors.As(err, &re) {
		code := re.StatusCode()
		return code, strings.TrimPrefix(cleanErr(err), fmt.Sprintf("%d ", code))
	}
	// sipgo returns ErrDialogResponse both by value and by pointer.
	var de sipgo.ErrDialogResponse
	if errors.As(err, &de) && de.Res != nil {
		return int(de.Res.StatusCode), de.Res.Reason
	}
	var dp *sipgo.ErrDialogResponse
	if errors.As(err, &dp) && dp != nil && dp.Res != nil {
		return int(dp.Res.StatusCode), dp.Res.Reason
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return 0, "timeout: no response"
	}
	return 0, cleanErr(err)
}

func cleanErr(err error) string {
	s := err.Error()
	if i := strings.Index(s, "SIP/2.0 "); i >= 0 {
		return strings.TrimSpace(s[i+len("SIP/2.0 "):])
	}
	return s
}

func errUnsupportedCodec(name string) error {
	return fmt.Errorf("negotiated codec %q is not supported", name)
}

func (p *Phone) handleInfo(req *sip.Request, tx sip.ServerTransaction) bool {
	ct := req.ContentType()
	if ct == nil {
		return false
	}
	digit, ok := parseInfoDTMF(ct.Value(), req.Body())
	if !ok {
		return false
	}
	callID := req.CallID().Value()
	p.mu.Lock()
	var l *line
	for _, c := range p.lines {
		if c.callID == callID && (c.status == LineConnected || c.status == LineHeld) {
			l = c
		}
	}
	p.mu.Unlock()
	if l == nil {
		return false
	}
	_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	p.gotDTMF(l, digit, config.DTMFInfo)
	return true
}

// parseInfoDTMF reads the digit from an INFO body: "Signal=5" (application/dtmf-relay,
// 10 and 11 meaning * and #) or the bare digit (application/dtmf).
func parseInfoDTMF(contentType string, body []byte) (rune, bool) {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	var v string
	switch ct {
	case "application/dtmf-relay":
		for _, ln := range strings.Split(string(body), "\n") {
			k, val, ok := strings.Cut(ln, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "signal") {
				v = strings.TrimSpace(val)
			}
		}
	case "application/dtmf":
		v = strings.TrimSpace(string(body))
	default:
		return 0, false
	}
	switch strings.ToUpper(v) {
	case "10":
		return '*', true
	case "11":
		return '#', true
	}
	if len(v) == 1 && strings.ContainsRune("0123456789*#ABCD", rune(strings.ToUpper(v)[0])) {
		return rune(strings.ToUpper(v)[0]), true
	}
	return 0, false
}

// noPanic runs a call into diago's RegisterTransaction and turns a panic into an error.
// sipgo's Client.Do returns (nil, nil) when a transaction ends without a response, e.g.
// when the phone stops at the same moment, and diago then reads the nil response's
// status. A panic there would take the whole app down.
func noPanic(what string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%s: no response (transaction ended): %v", what, r)
		}
	}()
	return fn()
}
