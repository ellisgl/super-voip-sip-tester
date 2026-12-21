package phone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
)

const requestTimeout = 10 * time.Second

// ---- Transfer (REFER, RFC 3515) ----

// Transfer sends a blind transfer: the far end of line i is asked to call target.
// The line hangs up once the transfer succeeds (NOTIFY 2xx).
func (p *Phone) Transfer(i int, target string) error {
	p.mu.Lock()
	l, err := p.connectedLine(i)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	uri, err := p.targetURI(target)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	uri.UriParams.Remove("transport")
	p.mu.Unlock()
	return p.refer(l, uri, nil, "transferred to "+target, nil)
}

// AttendedTransfer joins the far ends of lines i and j: line i is asked to call the far
// end of line j, replacing our call there (Refer-To with Replaces, RFC 3891). Both of our
// lines hang up once the transfer succeeds.
func (p *Phone) AttendedTransfer(i, j int) error {
	if i == j {
		return errors.New("pick two different lines")
	}
	p.mu.Lock()
	l, err := p.connectedLine(i)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	c, err := p.connectedLine(j)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	target, replaces, err := c.replaces()
	if err != nil {
		p.mu.Unlock()
		return err
	}
	p.mu.Unlock()
	// Refer-To: <sip:target?Replaces=call-id%3Bto-tag%3D...%3Bfrom-tag%3D...>
	t := *target.Clone()
	t.UriParams, t.Headers = nil, nil
	referTo := sip.NewHeader("Refer-To", "<"+t.String()+"?Replaces="+url.QueryEscape(replaces)+">")
	return p.refer(l, t, referTo, fmt.Sprintf("transferred to L%d's call", j+1), c)
}

// connectedLine returns line i if it has an answered call. Call with p.mu held.
func (p *Phone) connectedLine(i int) (*line, error) {
	l, err := p.lineAt(i)
	if err != nil {
		return nil, err
	}
	if (l.status != LineConnected && l.status != LineHeld) || (l.client == nil && l.server == nil) {
		return nil, fmt.Errorf("line %d has no answered call", i+1)
	}
	return l, nil
}

// replaces describes the line's dialog for a Replaces header (tags as we see them, as
// pjsip does: to-tag is the far end's, from-tag ours) and returns the far end's URI.
func (l *line) replaces() (sip.Uri, string, error) {
	var (
		callID, local, remote string
		target                sip.Uri
	)
	switch {
	case l.client != nil:
		d := l.client
		callID = d.InviteRequest.CallID().Value()
		local, _ = d.InviteRequest.From().Params.Get("tag")
		if d.InviteResponse != nil {
			remote, _ = d.InviteResponse.To().Params.Get("tag")
		}
		target = d.InviteRequest.Recipient
	case l.server != nil:
		d := l.server
		callID = d.InviteRequest.CallID().Value()
		remote, _ = d.InviteRequest.From().Params.Get("tag")
		if d.InviteResponse != nil {
			local, _ = d.InviteResponse.To().Params.Get("tag")
		}
		target = d.InviteRequest.From().Address
	}
	if callID == "" || local == "" || remote == "" {
		return target, "", errors.New("the consultation call has no complete dialog yet")
	}
	return target, fmt.Sprintf("%s;to-tag=%s;from-tag=%s", callID, remote, local), nil
}

// refer sends REFER on line l and follows the NOTIFYs. also (optional) is a second line
// to hang up when the transfer succeeds (attended transfer).
func (p *Phone) refer(l *line, referTo sip.Uri, header sip.Header, done string, also *line) error {
	p.mu.Lock()
	client, server := l.client, l.server
	p.mu.Unlock()
	onNotify := func(code int) {
		p.mu.Lock()
		switch {
		case code < 200:
			l.xfer = fmt.Sprintf("transfer: %d", code)
		case code < 300:
			l.xfer, l.transferred = "transfer succeeded", done
		default:
			l.xfer = fmt.Sprintf("transfer failed: %d", code)
		}
		p.mu.Unlock()
		p.changed()
		if code >= 200 && code < 300 {
			go p.endLine(l, false)
			if also != nil {
				p.mu.Lock()
				also.transferred = done
				p.mu.Unlock()
				go p.endLine(also, false)
			}
		}
	}
	var headers []sip.Header
	if header != nil {
		headers = append(headers, header)
	}
	p.mu.Lock()
	l.xfer = "REFER sent"
	p.mu.Unlock()
	p.changed()

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	var err error
	if client != nil {
		err = client.ReferOptions(ctx, referTo, diago.ReferClientOptions{Headers: headers, OnNotify: onNotify})
	} else {
		err = server.ReferOptions(ctx, referTo, diago.ReferServerOptions{Headers: headers, OnNotify: onNotify})
	}
	p.mu.Lock()
	if err != nil {
		l.xfer = "REFER failed: " + cleanErr(err)
	} else if l.xfer == "REFER sent" {
		l.xfer = "REFER accepted"
	}
	p.mu.Unlock()
	p.changed()
	if err != nil {
		return fmt.Errorf("transfer: %s", cleanErr(err))
	}
	return nil
}

// onRefer runs a call we were asked to make by a REFER (a PBX normally handles REFER
// itself, but a peer may send one). diago created the dialog; the call runs on a free line
// and this blocks until it ends, because diago closes the dialog when we return.
func (p *Phone) onRefer(rd *diago.DialogClientSession) error {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return errors.New("phone stopped")
	}
	target := rd.InviteRequest.Recipient
	l, ctx := p.claimLineLocked(-1, LineDialing, "out", target.User+" (transfer)")
	if l == nil {
		p.mu.Unlock()
		return errors.New("all lines are busy")
	}
	done := l.done
	p.mu.Unlock()
	p.changed()
	res := make(chan error, 1)
	go p.runOutgoing(ctx, l, target, rd, res)
	if err := <-res; err != nil {
		return err
	}
	<-done
	return nil
}

// ---- re-INVITE ----

// Reinvite re-negotiates the media of a connected call. With codec "" it re-offers the
// current session (a refresh); otherwise it offers only that codec, to switch to it.
func (p *Phone) Reinvite(i int, codecName string) error {
	p.mu.Lock()
	l, err := p.connectedLine(i)
	if err != nil {
		p.mu.Unlock()
		return err
	}
	if l.status != LineConnected {
		p.mu.Unlock()
		return fmt.Errorf("line %d is on hold", i+1)
	}
	client, server, m := l.client, l.server, l.media
	p.mu.Unlock()
	if m == nil || m.dm == nil {
		return errors.New("re-INVITE is not supported on WebRTC calls yet")
	}
	ms := m.dm.MediaSession()
	var restore []media.Codec
	if codecName != "" {
		c, ok := codec.Lookup(codecName)
		if !ok || !c.Available() {
			return fmt.Errorf("codec %q is not available", codecName)
		}
		restore = ms.Codecs
		ms.Codecs = []media.Codec{c.Media(), media.CodecTelephoneEvent8000}
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	if client != nil {
		err = client.ReInvite(ctx)
	} else {
		err = server.ReInvite(ctx)
	}
	if err != nil {
		if restore != nil {
			ms.Codecs = restore
		}
		return fmt.Errorf("re-INVITE: %s", cleanErr(err))
	}
	if err := m.refresh(); err != nil {
		return err
	}
	p.changed()
	return nil
}

// ---- Session timers (RFC 4028) ----

// startSessionTimer reads the negotiated Session-Expires from msg (our 2xx, or the
// INVITE we answered). When we are the refresher it refreshes every half interval: with
// UPDATE if the far end allows it, else with a re-INVITE.
func (p *Phone) startSessionTimer(ctx context.Context, l *line, msg headerReader, requested bool,
	do func(context.Context, *sip.Request) (*sip.Response, error), contact func() *sip.ContactHeader,
	reinvite func(context.Context) error) {
	expires, refresher, ok := parseSessionExpires(msg)
	if !ok {
		if requested {
			p.mu.Lock()
			l.timer = &SessionTimer{Error: "the far end did not agree to a session timer"}
			p.mu.Unlock()
			p.changed()
		}
		return
	}
	_, isResponse := msg.(*sip.Response)
	us := isResponse && refresher != "uas" // we are the UAC: refresher=uac (or unset) is us
	t := &SessionTimer{Expires: expires, Refresher: "them"}
	if us && do != nil {
		t.Refresher, t.Method = "us", "INVITE"
		if allows(msg, "UPDATE") {
			t.Method = "UPDATE"
		}
	}
	p.mu.Lock()
	l.timer = t
	p.mu.Unlock()
	p.changed()
	if t.Refresher != "us" {
		return
	}
	method := t.Method
	go func() {
		tick := time.NewTicker(time.Duration(expires) * time.Second / 2)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			rctx, cancel := context.WithTimeout(ctx, requestTimeout)
			var err error
			if method == "UPDATE" {
				req := sip.NewRequest(sip.UPDATE, *contact().Address.Clone())
				req.AppendHeader(sip.NewHeader("Supported", "timer"))
				req.AppendHeader(sip.NewHeader("Session-Expires", fmt.Sprintf("%d;refresher=uac", expires)))
				var res *sip.Response
				if res, err = do(rctx, req); err == nil && !res.IsSuccess() {
					err = fmt.Errorf("UPDATE answered %d %s", res.StatusCode, res.Reason)
				}
			} else {
				err = reinvite(rctx)
			}
			cancel()
			if ctx.Err() != nil {
				return
			}
			p.mu.Lock()
			if err != nil {
				t.Error = "refresh failed: " + cleanErr(err)
			} else {
				t.Refreshes++
				t.LastMS, t.Error = nowMS(), ""
			}
			l.timer = &SessionTimer{Expires: t.Expires, Refresher: t.Refresher, Method: t.Method, Refreshes: t.Refreshes, LastMS: t.LastMS, Error: t.Error}
			t = l.timer
			p.mu.Unlock()
			p.changed()
		}
	}()
}

// parseSessionExpires reads "Session-Expires: 1800;refresher=uac" (or the compact "x").
// headerReader is what requests and responses share for reading headers.
type headerReader interface {
	GetHeader(name string) sip.Header
	GetHeaders(name string) []sip.Header
}

func parseSessionExpires(msg headerReader) (int, string, bool) {
	h := msg.GetHeader("Session-Expires")
	if h == nil {
		h = msg.GetHeader("x")
	}
	if h == nil {
		return 0, "", false
	}
	parts := strings.Split(h.Value(), ";")
	n, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || n <= 0 {
		return 0, "", false
	}
	refresher := ""
	for _, p := range parts[1:] {
		if k, v, ok := strings.Cut(strings.TrimSpace(p), "="); ok && strings.EqualFold(k, "refresher") {
			refresher = strings.ToLower(strings.TrimSpace(v))
		}
	}
	if refresher != "uac" && refresher != "uas" {
		refresher = "" // RFC 4028 knows only these two; anything else is unset (we echo it)
	}
	return n, refresher, true
}

func allows(msg headerReader, method string) bool {
	for _, h := range msg.GetHeaders("Allow") {
		for _, m := range strings.Split(h.Value(), ",") {
			if strings.EqualFold(strings.TrimSpace(m), method) {
				return true
			}
		}
	}
	return false
}

// sessionTooSmall returns the Min-SE of a 422 Session Interval Too Small response, or 0.
func sessionTooSmall(err error) int {
	res := responseOf(err)
	if res == nil || res.StatusCode != 422 {
		return 0
	}
	h := res.GetHeader("Min-SE")
	if h == nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(strings.Split(h.Value(), ";")[0]))
	return n
}

func responseOf(err error) *sip.Response {
	if err == nil {
		return nil
	}
	var de sipgo.ErrDialogResponse
	if errors.As(err, &de) {
		return de.Res
	}
	var dp *sipgo.ErrDialogResponse
	if errors.As(err, &dp) && dp != nil {
		return dp.Res
	}
	return nil
}

// lineByCallID finds the line with an active call on this Call-ID. Call with p.mu held.
func (p *Phone) lineByCallID(callID string) *line {
	for _, l := range p.lines {
		if l.callID == callID && l.status != LineIdle {
			return l
		}
	}
	return nil
}

// handleUpdate answers an in-dialog UPDATE without SDP (a session refresh). diago has no
// UPDATE support; offers in UPDATE are refused.
func (p *Phone) handleUpdate(req *sip.Request, tx sip.ServerTransaction) bool {
	p.mu.Lock()
	l := p.lineByCallID(req.CallID().Value())
	p.mu.Unlock()
	if l == nil {
		return false
	}
	if len(req.Body()) > 0 {
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusNotAcceptableHere, "Not Acceptable Here", nil))
		return true
	}
	res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
	if expires, refresher, ok := parseSessionExpires(req); ok {
		if refresher == "" {
			refresher = "uac"
		}
		res.AppendHeader(sip.NewHeader("Session-Expires", fmt.Sprintf("%d;refresher=%s", expires, refresher)))
		res.AppendHeader(sip.NewHeader("Require", "timer"))
	}
	_ = tx.Respond(res)
	p.sawRefresh(l, req)
	return true
}

// sawRefresh counts a session refresh (UPDATE or re-INVITE) the far end sent.
func (p *Phone) sawRefresh(l *line, req *sip.Request) {
	expires, _, ok := parseSessionExpires(req)
	p.mu.Lock()
	t := l.timer
	if t == nil && ok {
		t = &SessionTimer{Expires: expires, Refresher: "them"}
	}
	if t == nil || t.Refresher != "them" {
		p.mu.Unlock()
		return
	}
	n := *t
	n.Refreshes++
	n.LastMS = nowMS()
	if ok {
		n.Expires = expires
	}
	n.Method = string(req.Method)
	l.timer = &n
	p.mu.Unlock()
	p.changed()
}

// requestMiddleware sees every request before diago: SIP INFO DTMF and UPDATE refreshes
// are handled here; re-INVITEs are counted as refreshes and passed on.
func (p *Phone) requestMiddleware(next sipgo.RequestHandler) sipgo.RequestHandler {
	return func(req *sip.Request, tx sip.ServerTransaction) {
		switch req.Method {
		case sip.INFO:
			if p.handleInfo(req, tx) {
				return
			}
		case sip.UPDATE:
			if p.handleUpdate(req, tx) {
				return
			}
		case sip.NOTIFY:
			if p.handleNotify(req, tx) {
				return
			}
		case sip.INVITE:
			if to := req.To(); to != nil {
				if _, inDialog := to.Params.Get("tag"); inDialog {
					l := p.awaitConfirmed(req.CallID().Value())
					if l != nil {
						p.sawRefresh(l, req)
					}
				}
			}
		}
		next(req, tx)
	}
}

// confirmWait bounds how long an in-dialog INVITE waits for our own ACK (awaitConfirmed).
const confirmWait = 2 * time.Second

// awaitConfirmed returns the line with this Call-ID. For an outgoing call that was just
// answered, it first waits until our ACK is sent: sipgo marks the dialog confirmed only after
// writing the ACK, and diago only then stores it, so a re-INVITE the PBX sends right behind
// the 200 (Asterisk does after a pickup) would otherwise get 481 and end the call.
func (p *Phone) awaitConfirmed(callID string) *line {
	deadline := time.Now().Add(confirmWait)
	for {
		p.mu.Lock()
		l := p.lineByCallID(callID)
		pending := l != nil && l.dir == "out" && l.client == nil && l.status != LineIdle
		p.mu.Unlock()
		if !pending || time.Now().After(deadline) {
			return l
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// methodNotAllowed answers requests nothing else handled.
func methodNotAllowed(req *sip.Request, tx sip.ServerTransaction) {
	if req.IsAck() {
		return
	}
	res := sip.NewResponseFromRequest(req, sip.StatusMethodNotAllowed, "Method Not Allowed", nil)
	res.AppendHeader(sip.NewHeader("Allow", "INVITE, ACK, CANCEL, BYE, OPTIONS, INFO, REFER, NOTIFY, UPDATE"))
	_ = tx.Respond(res)
}

func splitSource(src string) (string, int, error) {
	h, ps, err := net.SplitHostPort(src)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(ps)
	return h, port, err
}
