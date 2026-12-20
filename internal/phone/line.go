package phone

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

type line struct {
	idx    int
	status LineStatus
	dir    string
	remote string
	since  int64
	last   string
	callID string
	dtmf   DTMF
	timing Timing // ring/answer/BYE; media timings come from audio while it runs

	cancel    context.CancelFunc // ends the call (hang up / cancel / decline)
	done      chan struct{}      // closed when the call goroutine has finished
	answerCh  chan struct{}
	client    *diago.DialogClientSession
	server    *diago.DialogServerSession
	media     *callMedia
	audio     *audioCheck
	stopAudio context.CancelFunc

	early       bool
	timer       *SessionTimer
	xfer        string // transfer progress shown on the line
	transferred string // how the call ended, when we transferred it
	recording   string // WAV of the current or last call
	audioErr    string // speaker / recorder could not start
	intercom    bool   // auto-answered as an intercom call (emulated models)
}

func (l *line) snapshot() Line {
	out := Line{Index: l.idx, Status: l.status, Direction: l.dir, Remote: l.remote, Since: l.since,
		CallID: l.callID, DTMF: l.dtmf, Timing: l.timing, Last: l.last, Early: l.early, Transfer: l.xfer,
		Recording: l.recording, AudioError: l.audioErr, Intercom: l.intercom}
	if l.timer != nil {
		t := *l.timer
		out.Timer = &t
	}
	if l.audio != nil {
		var t Timing
		out.Audio, out.Quality, t = l.audio.snapshot()
		out.Timing.FirstRTPMS, out.Timing.ToneMS = t.FirstRTPMS, t.ToneMS
	}
	return out
}

func (p *Phone) lineAt(i int) (*line, error) {
	if i < 0 || i >= len(p.lines) {
		return nil, fmt.Errorf("no line %d", i+1)
	}
	return p.lines[i], nil
}

func (p *Phone) setLine(l *line, s LineStatus) {
	p.mu.Lock()
	l.status, l.since = s, nowMS()
	p.mu.Unlock()
	p.changed()
}

// claimLineLocked reserves a free line for a new call (preferred line first).
func (p *Phone) claimLineLocked(preferred int, status LineStatus, dir, remote string) (*line, context.Context) {
	var l *line
	if preferred >= 0 && preferred < len(p.lines) && p.lines[preferred].status == LineIdle {
		l = p.lines[preferred]
	} else {
		for _, c := range p.lines {
			if c.status == LineIdle {
				l = c
				break
			}
		}
	}
	if l == nil {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(p.ctx)
	l.status, l.dir, l.remote, l.since = status, dir, remote, nowMS()
	l.callID, l.dtmf, l.timing = "", DTMF{}, Timing{}
	l.early, l.timer, l.xfer, l.transferred, l.audioErr, l.intercom = false, nil, "", "", "", false
	l.cancel, l.done, l.answerCh = cancel, make(chan struct{}), make(chan struct{})
	return l, ctx
}

// releaseLine returns a line to idle and records how the call ended.
func (p *Phone) releaseLine(l *line, last string) {
	p.mu.Lock()
	if l.cancel != nil {
		l.cancel()
	}
	l.status, l.since, l.last = LineIdle, nowMS(), last
	if l.audio != nil { // keep the media timings of the finished call
		_, _, t := l.audio.snapshot()
		l.timing.FirstRTPMS, l.timing.ToneMS = t.FirstRTPMS, t.ToneMS
	}
	l.client, l.server, l.media, l.audio, l.cancel, l.stopAudio, l.early = nil, nil, nil, nil, nil, nil, false
	done := l.done
	p.mu.Unlock()
	if done != nil {
		close(done)
	}
	p.changed()
}

// targetURI turns "1002", "1002@pbx" or "sip:1002@pbx" into a request URI.
func (p *Phone) targetURI(target string) (sip.Uri, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return sip.Uri{}, errors.New("nothing to dial")
	}
	pr := p.s.Profile
	raw := target
	if !strings.HasPrefix(raw, "sip:") && !strings.HasPrefix(raw, "sips:") {
		if !strings.Contains(raw, "@") {
			raw += "@" + uriHost(p.domain())
		}
		raw = "sip:" + raw
	}
	var u sip.Uri
	if err := sip.ParseUri(raw, &u); err != nil {
		return u, fmt.Errorf("bad target %q: %w", target, err)
	}
	if u.Port == 0 && strings.Trim(u.Host, "[]") == pr.Server && (p.route == nil || p.route.direct) {
		u.Port = pr.EffectivePort()
	}
	if u.UriParams == nil {
		u.UriParams = sip.NewParams()
	}
	if _, ok := u.UriParams.Get("transport"); !ok {
		u.UriParams.Add("transport", string(pr.Transport))
	}
	return u, nil
}

// Dial places a call on a free line (preferred line first; -1 = any) and returns the line used.
func (p *Phone) Dial(preferred int, target string) (int, error) {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return -1, errors.New("phone is not connected")
	}
	uri, err := p.targetURI(target)
	if err != nil {
		p.mu.Unlock()
		return -1, err
	}
	l, ctx := p.claimLineLocked(preferred, LineDialing, "out", target)
	if l == nil {
		p.mu.Unlock()
		return -1, errors.New("all lines are busy")
	}
	p.mu.Unlock()
	p.changed()
	go p.runOutgoing(ctx, l, uri, nil, nil)
	return l.idx, nil
}

// runOutgoing places a call. pre, when set, is a dialog diago created for a REFER we
// accepted; result (optional) gets the outcome of the INVITE before the call runs.
func (p *Phone) runOutgoing(ctx context.Context, l *line, uri sip.Uri, pre *diago.DialogClientSession, result chan<- error) {
	p.mu.Lock()
	dg, pr, acc, pw, local, rt := p.dg, p.s.Profile, p.s.Account, p.s.Password, p.local, p.route
	modelHeaders := p.modelHeadersLocked(true)
	p.mu.Unlock()
	report := func(err error) {
		if result != nil {
			result <- err
			result = nil
		}
	}

	start := time.Now()
	var earlySDP []byte // answer in a 183, if any
	onResponse := func(res *sip.Response) error {
		if res.StatusCode == 183 && len(res.Body()) > 0 {
			earlySDP = append([]byte(nil), res.Body()...)
		}
		p.mu.Lock()
		if l.callID == "" {
			l.callID = res.CallID().Value()
		}
		switch {
		case (res.StatusCode == 180 || res.StatusCode == 183) && l.timing.RingMS == 0:
			l.timing.RingMS = max(time.Since(start).Milliseconds(), 1)
		case res.StatusCode >= 200 && res.StatusCode < 300 && l.timing.AnswerMS == 0:
			l.timing.AnswerMS = max(time.Since(start).Milliseconds(), 1)
		}
		p.mu.Unlock()
		switch {
		case res.StatusCode == 180 || res.StatusCode == 183:
			p.setLineIf(l, LineDialing, LineRingback)
		case res.StatusCode >= 200 && res.StatusCode < 300:
			fixSAVPF(res)
			if pr.Transport == config.WS || pr.Transport == config.WSS {
				host, port := pr.Server, pr.EffectivePort()
				if rt != nil && !rt.direct {
					host, port = rt.target().Host, rt.target().Port
				}
				pinContact(res, host, port)
			}
		}
		return nil
	}
	onDTMF := func(r rune) { p.gotDTMF(l, r, config.DTMFRFC4733) }
	onMediaUpdate := func(*diago.DialogMedia) { p.mediaUpdated(l) }
	srtp := pr.Media == config.MediaSDES

	var (
		d   *diago.DialogClientSession
		m   *callMedia
		err error
	)
	expires := pr.SessionTimer
	for attempt := 0; ; attempt++ {
		headers := append(inviteHeaders(pr, rt, expires), modelHeaders...)
		if pre != nil {
			d = pre
		} else if dg == nil { // the phone stopped meanwhile (Stop clears dg)
			err = errors.New("phone stopped")
		} else {
			d, err = dg.NewDialog(uri, diago.NewDialogOptions{})
		}
		if err == nil && pr.Media == config.MediaWebRTC {
			var med *diago.DialogWebrtc
			med, err = d.InviteWebrtc(ctx, diago.InviteWebrtcOptions{Username: acc.EffectiveAuthUser(), Password: pw,
				WebrtcConfig: webrtcConfig(local, pr), OnResponse: onResponse, Headers: headers, OnRefer: p.onRefer})
			if err == nil {
				m, err = webrtcMedia(med, onDTMF)
			}
		} else if err == nil {
			var med *diago.DialogMedia
			med, err = d.Invite(ctx, diago.InviteClientOptions{Username: acc.EffectiveAuthUser(), Password: pw, OnResponse: onResponse,
				Headers: headers, EarlyMediaDetect: true, OnMediaUpdate: onMediaUpdate, OnRefer: p.onRefer})
			if errors.Is(err, diago.ErrClientEarlyMedia) {
				// 183 with SDP: check the early media until the call is answered.
				if m, err = rtpMedia(med, srtp, onDTMF); err == nil {
					err = p.startLineAudio(ctx, l, m, true)
				}
				// Wait for the 2xx on the sipgo dialog: diago's WaitAnswer re-applies the final SDP
				// to the media session while it is in use (a data race). Without 100rel the 2xx
				// repeats the 183's answer, so the early session simply carries on.
				if err == nil {
					err = d.DialogClientSession.WaitAnswer(ctx, sipgo.AnswerOptions{Username: acc.EffectiveAuthUser(), Password: pw, OnResponse: onResponse})
				}
				if err == nil && !sameAnswer(earlySDP, d.InviteResponse.Body()) {
					p.log.Warn("2xx SDP differs from the early media answer; keeping the early media session", "call", d.InviteRequest.CallID().Value())
				}
			} else if err == nil {
				m, err = rtpMedia(med, srtp, onDTMF)
			}
			if err == nil {
				err = d.Ack(ctx)
			}
		}
		// 422 Session Interval Too Small: retry once with the server's Min-SE (RFC 4028 §7.4).
		if minSE := sessionTooSmall(err); minSE > 0 && attempt == 0 && pre == nil && ctx.Err() == nil {
			p.stopLineAudio(l)
			d.Close()
			expires = minSE
			p.mu.Lock()
			l.callID = ""
			p.mu.Unlock()
			continue
		}
		break
	}
	if err != nil {
		p.stopLineAudio(l)
		if d != nil {
			d.Close()
		}
		report(err)
		p.releaseLine(l, callFailure(ctx, err))
		return
	}
	report(nil)
	p.mu.Lock()
	l.client = d
	l.callID = d.InviteRequest.CallID().Value()
	p.mu.Unlock()
	p.startSessionTimer(ctx, l, d.InviteResponse, expires > 0, d.Do, d.RemoteContact, d.ReInvite)
	p.inCall(ctx, l, d.Context(), d.Hangup, d.Close, m)
}

// inviteHeaders are the extra headers of a new INVITE: the pre-loaded Route in routed
// mode, and the session timer request (RFC 4028).
func inviteHeaders(pr config.Profile, rt *route, expires int) []sip.Header {
	h := []sip.Header{}
	if rt != nil && !rt.direct {
		h = append(h, rt.routeHeader(pr.Transport))
	}
	if expires > 0 {
		h = append(h,
			sip.NewHeader("Supported", "timer"),
			sip.NewHeader("Session-Expires", fmt.Sprintf("%d;refresher=uac", expires)),
			sip.NewHeader("Min-SE", fmt.Sprint(min(expires, config.MinSessionTimer))))
	}
	return h
}

// earlyAnswerDelay is how long auto-answer lets early media play before answering.
const earlyAnswerDelay = 3 * time.Second

// handleIncoming is diago's handler for a new INVITE; it runs for the whole call.
func (p *Phone) handleIncoming(d *diago.DialogServerSession) {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return
	}
	if p.dnd {
		p.mu.Unlock()
		_ = d.Respond(sip.StatusBusyHere, "Busy Here (DND)", nil)
		return
	}
	intercom := p.isIntercom(d.InviteRequest)
	l, ctx := p.claimLineLocked(-1, LineRinging, "in", remoteName(d.InviteRequest.From()))
	if l == nil {
		p.mu.Unlock()
		_ = d.Respond(sip.StatusBusyHere, "Busy Here", nil)
		return
	}
	l.server = d
	l.callID = d.InviteRequest.CallID().Value()
	l.intercom = intercom
	auto, early, pr, local, answerCh := p.s.Slot.AutoAnswer || intercom, p.s.Slot.EarlyMedia && !intercom, p.s.Profile, p.local, l.answerCh
	p.mu.Unlock()
	p.changed()

	// In-dialog requests we send (BYE, re-INVITE) go to the INVITE's Contact. On WS that
	// must be the server we are connected to (FreeSWITCH puts its UDP port there).
	if pr.Transport == config.WS || pr.Transport == config.WSS {
		if c := d.InviteRequest.Contact(); c != nil {
			if src, port, err := splitSource(d.InviteRequest.Source()); err == nil {
				c.Address.Host, c.Address.Port = src, port
			} else {
				c.Address.Host, c.Address.Port = pr.Server, pr.EffectivePort()
			}
		}
	}

	onDTMF := func(r rune) { p.gotDTMF(l, r, config.DTMFRFC4733) }
	onMediaUpdate := func(*diago.DialogMedia) { p.mediaUpdated(l) }
	webrtc := isWebRTCOffer(d.InviteRequest.Body())
	srtp := pr.Media == config.MediaSDES

	_ = d.Trying()
	var earlyMed *diago.DialogMedia
	if early && !webrtc {
		// 183 Session Progress with SDP: the caller hears our beacon before we answer.
		med, err := d.ProgressMedia(diago.ProgressMediaOptions{})
		var m *callMedia
		if err == nil {
			m, err = rtpMedia(med, srtp, onDTMF)
		}
		if err == nil {
			err = p.startLineAudio(ctx, l, m, true)
		}
		if err != nil {
			p.stopLineAudio(l)
			_ = d.Respond(sip.StatusInternalServerError, "Early media failed", nil)
			p.releaseLine(l, "early media failed: "+cleanErr(err))
			return
		}
		earlyMed = med
	} else {
		_ = d.Ringing()
	}
	if auto && earlyMed != nil {
		select {
		case <-time.After(earlyAnswerDelay):
		case <-answerCh:
		case <-ctx.Done():
		case <-d.Context().Done():
		}
	}
	if !auto || ctx.Err() != nil || d.Context().Err() != nil {
		select {
		case <-answerCh:
		case <-ctx.Done(): // rejected locally (or phone stopping)
			p.stopLineAudio(l)
			_ = d.Respond(sip.StatusBusyHere, "Busy Here", nil)
			p.releaseLine(l, "declined")
			return
		case <-d.Context().Done(): // caller gave up (CANCEL)
			p.stopLineAudio(l)
			p.releaseLine(l, "missed: caller cancelled")
			return
		}
	}
	p.setLine(l, LineAnswering)

	var (
		m   *callMedia
		err error
	)
	switch {
	case earlyMed != nil:
		err = d.AnswerEarlyMedia(earlyMed, diago.AnswerOptions{OnMediaUpdate: onMediaUpdate, OnRefer: p.onRefer})
		p.mu.Lock()
		m = l.media
		p.mu.Unlock()
	case webrtc:
		fixSAVPF(d.InviteRequest)
		var med *diago.DialogWebrtc
		med, err = d.AnswerWebrtc(diago.AnswerWebrtcOptions{WebrtcConfig: webrtcConfig(local, pr), OnRefer: p.onRefer})
		if err == nil {
			m, err = webrtcMedia(med, onDTMF)
		}
	default:
		var med *diago.DialogMedia
		med, err = d.Answer(diago.AnswerOptions{OnMediaUpdate: onMediaUpdate, OnRefer: p.onRefer})
		if err == nil {
			m, err = rtpMedia(med, srtp, onDTMF)
		}
	}
	if err != nil {
		p.stopLineAudio(l)
		p.releaseLine(l, "answer failed: "+cleanErr(err))
		return
	}
	// We cannot add Session-Expires to diago's 200 OK, so the caller refreshes (if it asked).
	p.startSessionTimer(ctx, l, d.InviteRequest, false, nil, nil, nil)
	p.inCall(ctx, l, d.Context(), d.Hangup, d.Close, m)
}

// startLineAudio starts the audio check on a line (early media or connected).
func (p *Phone) startLineAudio(ctx context.Context, l *line, m *callMedia, early bool) error {
	p.mu.Lock()
	idx, as, name := p.s.Index, p.s.Slot.Audio, p.s.Slot.Name
	dir, remote := l.dir, l.remote
	p.mu.Unlock()
	io, recPath, ioErr := openLineAudio(as, name, l.idx, dir, remote)
	if ioErr != nil {
		p.log.Warn("line audio", "line", l.idx+1, "error", ioErr)
	}
	actx, stop := context.WithCancel(ctx)
	a, err := startAudio(actx, m, idx, l.idx, io, func(r rune) { p.gotDTMF(l, r, config.DTMFInband) })
	if err != nil {
		stop()
		io.close()
		return err
	}
	p.mu.Lock()
	l.media, l.audio, l.stopAudio, l.early = m, a, stop, early
	if recPath != "" {
		l.recording = recPath
	}
	if ioErr != nil {
		l.audioErr = ioErr.Error()
	}
	p.mu.Unlock()
	p.changed()
	return nil
}

// stopLineAudio ends the audio check and closes the media (if any).
func (p *Phone) stopLineAudio(l *line) {
	p.mu.Lock()
	stop, m, a := l.stopAudio, l.media, l.audio
	l.stopAudio = nil
	p.mu.Unlock()
	if stop == nil {
		return
	}
	stop()
	_ = m.close()
	<-a.done
	<-a.closed // the recording is complete
}

// mediaUpdated follows a re-INVITE: the codec may have changed.
func (p *Phone) mediaUpdated(l *line) {
	p.mu.Lock()
	m := l.media
	p.mu.Unlock()
	if m == nil {
		return
	}
	if err := m.refresh(); err != nil {
		p.log.Warn("media update", "error", err)
	}
	p.changed()
}

// inCall runs a connected call until either side hangs up.
func (p *Phone) inCall(ctx context.Context, l *line, dialog context.Context, hangup func(context.Context) error, closeDialog func() error, m *callMedia) {
	p.mu.Lock()
	running := l.audio != nil
	p.mu.Unlock()
	if !running {
		if err := p.startLineAudio(ctx, l, m, false); err != nil {
			m.close()
			_ = boundedHangup(hangup)
			_ = closeDialog()
			p.releaseLine(l, "media failed: "+err.Error())
			return
		}
	}
	p.mu.Lock()
	l.status, l.since, l.early = LineConnected, nowMS(), false
	p.mu.Unlock()
	p.changed()

	last := "remote hung up"
	select {
	case <-dialog.Done():
	case <-ctx.Done():
		last = "hung up"
		p.setLine(l, LineEnding)
		t0 := time.Now()
		if err := boundedHangup(hangup); err != nil {
			last = "hung up (BYE failed: " + cleanErr(err) + ")"
		} else {
			p.mu.Lock()
			l.timing.ByeMS = max(time.Since(t0).Milliseconds(), 1)
			p.mu.Unlock()
		}
	}
	p.mu.Lock()
	if l.transferred != "" {
		last = l.transferred
	}
	p.mu.Unlock()
	p.stopLineAudio(l)
	_ = closeDialog()
	p.releaseLine(l, last)
}

// boundedHangup sends BYE but never blocks longer than hangupTimeout, even if the
// transport ignores the context (sipgo dials new connections without a timeout).
func boundedHangup(hangup func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), hangupTimeout)
	defer cancel()
	res := make(chan error, 1)
	go func() { res <- hangup(ctx) }()
	select {
	case err := <-res:
		return err
	case <-time.After(hangupTimeout + time.Second):
		return errors.New("timeout: no response to BYE")
	}
}

// ErrHoldWebRTC: diago restarts ICE/DTLS on every WebRTC re-INVITE, and PBXs answer a
// hold without restarting, so the new handshake never completes. Until that is fixed
// upstream, hold is only offered for RTP and SDES-SRTP calls.
var ErrHoldWebRTC = errors.New("hold is not supported on WebRTC calls yet")

func callFailure(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return "cancelled"
	}
	code, reason := sipError(err)
	if code > 0 {
		return fmt.Sprintf("failed: %d %s", code, reason)
	}
	return "failed: " + reason
}

func (p *Phone) setLineIf(l *line, from, to LineStatus) {
	p.mu.Lock()
	ok := l.status == from
	if ok {
		l.status, l.since = to, nowMS()
	}
	p.mu.Unlock()
	if ok {
		p.changed()
	}
}

func (p *Phone) gotDTMF(l *line, r rune, how config.DTMFMode) {
	p.mu.Lock()
	switch how {
	case config.DTMFInband:
		l.dtmf.Inband = appendDigits(l.dtmf.Inband, string(r))
	case config.DTMFInfo:
		l.dtmf.Info = appendDigits(l.dtmf.Info, string(r))
	default:
		l.dtmf.RFC4733 = appendDigits(l.dtmf.RFC4733, string(r))
	}
	p.mu.Unlock()
	p.changed()
}

// appendDigits keeps the last 32 digits.
func appendDigits(s, add string) string {
	s += add
	if n := len(s); n > 32 {
		s = s[n-32:]
	}
	return s
}

// Answer picks up a ringing line.
func (p *Phone) Answer(i int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	l, err := p.lineAt(i)
	if err != nil {
		return err
	}
	if l.status != LineRinging {
		return fmt.Errorf("line %d is not ringing", i+1)
	}
	select {
	case <-l.answerCh:
	default:
		close(l.answerCh)
	}
	return nil
}

// Hangup ends whatever is on the line: cancels a call being dialed, declines a
// ringing call, or sends BYE.
func (p *Phone) Hangup(i int) error {
	p.mu.Lock()
	l, err := p.lineAt(i)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	p.endLine(l, false)
	return nil
}

func (p *Phone) endLine(l *line, wait bool) {
	p.mu.Lock()
	cancel, done := l.cancel, l.done
	p.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if wait && done != nil {
		select {
		case <-done:
		case <-time.After(hangupTimeout + 2*time.Second):
		}
	}
}

// Hold puts a connected call on hold (re-INVITE sendonly) or resumes it.
func (p *Phone) Hold(i int, on bool) error {
	p.mu.Lock()
	l, err := p.lineAt(i)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	want, from := LineHeld, LineConnected
	if !on {
		want, from = LineConnected, LineHeld
	}
	if l.status != from {
		p.mu.Unlock()
		return fmt.Errorf("line %d is %s", i+1, l.status)
	}
	client, server := l.client, l.server
	webrtc := l.media != nil && l.media.kind == "dtls-srtp"
	p.mu.Unlock()
	if webrtc {
		return ErrHoldWebRTC
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch {
	case client != nil && on:
		err = client.Hold(ctx)
	case client != nil:
		err = client.Unhold(ctx)
	case server != nil && on:
		err = server.Hold(ctx)
	case server != nil:
		err = server.Unhold(ctx)
	default:
		err = errors.New("no dialog")
	}
	if err != nil {
		return fmt.Errorf("hold: %s", cleanErr(err))
	}
	p.setLineIf(l, from, want)
	return nil
}

// SendDTMF sends digits on a connected line. how is rfc4733, inband or info; "" uses the
// profile's DTMF mode. It returns once sending has started.
func (p *Phone) SendDTMF(i int, digits string, how config.DTMFMode) error {
	var clean []rune
	for _, r := range strings.ToUpper(digits) {
		if unicode.IsDigit(r) || strings.ContainsRune("*#ABCD", r) {
			clean = append(clean, r)
		}
	}
	if len(clean) == 0 {
		return errors.New("DTMF: no valid digits")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	l, err := p.lineAt(i)
	if err != nil {
		return err
	}
	if l.status != LineConnected || l.media == nil || l.audio == nil {
		return fmt.Errorf("line %d has no connected call", i+1)
	}
	if how == "" {
		how = p.s.Profile.EffectiveDTMFMode()
	}
	switch how {
	case config.DTMFRFC4733:
		w := l.media.dtmf
		if w == nil {
			return errors.New("DTMF: telephone-event was not negotiated")
		}
		go func() {
			for _, r := range clean {
				if err := w.WriteDTMF(r); err != nil {
					return
				}
				time.Sleep(60 * time.Millisecond)
			}
		}()
	case config.DTMFInband:
		l.audio.sendInband(clean)
	case config.DTMFInfo:
		send := l.infoSender()
		if send == nil {
			return errors.New("DTMF: no dialog")
		}
		ctx := p.ctx
		go func() {
			for _, r := range clean {
				if err := send(ctx, r); err != nil {
					p.log.Warn("SIP INFO DTMF failed", "error", err)
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		}()
	default:
		return fmt.Errorf("unknown DTMF mode %q", how)
	}
	l.dtmf.Sent = appendDigits(l.dtmf.Sent, string(clean))
	return nil
}

// infoSender returns a function that sends one digit as SIP INFO (application/dtmf-relay)
// in the line's dialog, to the same target sipgo uses for BYE. Call with p.mu held.
func (l *line) infoSender() func(context.Context, rune) error {
	var (
		target sip.Uri
		do     func(context.Context, *sip.Request) (*sip.Response, error)
	)
	switch {
	case l.client != nil:
		target = l.client.InviteRequest.Recipient
		if res := l.client.InviteResponse; res != nil {
			if c := res.Contact(); c != nil {
				target = c.Address
			}
		}
		do = l.client.Do
	case l.server != nil:
		c := l.server.InviteRequest.Contact()
		if c == nil {
			return nil
		}
		target, do = c.Address, l.server.Do
	default:
		return nil
	}
	return func(ctx context.Context, r rune) error {
		req := sip.NewRequest(sip.INFO, *target.Clone())
		req.AppendHeader(sip.NewHeader("Content-Type", "application/dtmf-relay"))
		req.SetBody([]byte(fmt.Sprintf("Signal=%c\r\nDuration=160\r\n", r)))
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res, err := do(ctx, req)
		if err != nil {
			return err
		}
		if !res.IsSuccess() {
			return fmt.Errorf("INFO answered %d %s", res.StatusCode, res.Reason)
		}
		return nil
	}
}

// sameAnswer compares the parts of two SDP answers that matter for media (addresses,
// ports, payload types, codecs, keys), ignoring the o= version.
func sameAnswer(a, b []byte) bool {
	key := func(sdp []byte) string {
		var out []string
		for _, ln := range strings.Split(strings.ReplaceAll(string(sdp), "\r\n", "\n"), "\n") {
			if strings.HasPrefix(ln, "c=") || strings.HasPrefix(ln, "m=") || strings.HasPrefix(ln, "a=rtpmap") || strings.HasPrefix(ln, "a=crypto") {
				out = append(out, ln)
			}
		}
		return strings.Join(out, "\n")
	}
	return len(b) == 0 || key(a) == key(b)
}
