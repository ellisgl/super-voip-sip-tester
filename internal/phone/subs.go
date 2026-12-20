package phone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/google/uuid"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// Subscriptions (RFC 6665) for BLF (dialog, RFC 4235), presence (PIDF) and MWI
// (message-summary, RFC 3842), including RFC 4662 resource lists. Neither sipgo nor
// diago has SUBSCRIBE dialogs, so they are built here on sipgo client transactions.

const (
	subExpires    = 600
	subRetryDelay = 30 * time.Second
	subTimeout    = 8 * time.Second
)

type subscription struct {
	event  string // dialog | presence | message-summary
	target sip.Uri
	list   bool // RFC 4662 resource list

	callID, fromTag, toTag string
	cseq                   uint32
	remote                 *sip.Uri // remote target from the 2xx or NOTIFY Contact

	status   string // pending | active | terminated | failed
	code     int
	reason   string
	expires  int
	notifies int

	kick chan struct{} // NOTIFY with Subscription-State: terminated

	// NOTIFYs are handled concurrently: apply a body only if its CSeq is newer than the
	// last one applied in this dialog, so a late "early" can't undo a "confirmed".
	applyMu      sync.Mutex
	notifyCallID string
	notifyCSeq   uint32
}

// applyIfNewer runs apply for a NOTIFY newer (by CSeq) than the last one applied in
// the dialog callID, and says whether it did.
func (s *subscription) applyIfNewer(callID string, cseq uint32, apply func()) bool {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	if s.notifyCallID == callID && cseq <= s.notifyCSeq {
		return false
	}
	s.notifyCallID, s.notifyCSeq = callID, cseq
	apply()
	return true
}

func (s *subscription) state() SubState {
	return SubState{Event: s.event, Target: s.target.User + "@" + s.target.Host, Status: s.status, Code: s.code,
		Reason: s.reason, Expires: s.expires, Notifies: s.notifies}
}

// wantedSubs lists the subscriptions the phone's keys need.
func (p *Phone) wantedSubsLocked() []*subscription {
	var out []*subscription
	seen := map[string]bool{}
	add := func(event, target string, list bool) {
		k := event + "|" + target
		if seen[k] || strings.TrimSpace(target) == "" {
			return
		}
		seen[k] = true
		uri, err := p.targetURI(target)
		if err != nil {
			p.log.Warn("subscription target", "target", target, "error", err)
			return
		}
		uri.UriParams = sip.NewParams() // transport goes on the connection, not in the URI
		out = append(out, &subscription{event: event, target: uri, list: list, status: "pending", kick: make(chan struct{}, 1)})
	}
	blfList := strings.TrimSpace(p.s.Slot.BLFList)
	for _, k := range p.keys {
		switch k.cfg.Kind {
		case config.KeyBLF:
			if blfList != "" {
				add("dialog", blfList, true)
			} else {
				add("dialog", k.cfg.Value, false)
			}
		case config.KeyPresence:
			add("presence", k.cfg.Value, false)
		case config.KeyVoicemail:
			add("message-summary", p.s.Account.User, false)
		}
	}
	return out
}

// startSubs starts the subscriptions once the phone has registered (the REGISTER gave us
// the Contact to use). It does nothing when they are already running.
func (p *Phone) startSubs() {
	p.mu.Lock()
	if !p.running || p.subsCancel != nil || p.s.Model == nil || p.reg == nil {
		p.mu.Unlock()
		return
	}
	subs := p.wantedSubsLocked()
	if len(subs) == 0 {
		p.mu.Unlock()
		return
	}
	contact := p.reg.Origin.Contact()
	if contact == nil {
		p.mu.Unlock()
		return
	}
	opts := []sipgo.ClientOption{sipgo.WithClientNAT(), sipgo.WithClientLogger(p.log)}
	if p.s.Profile.Transport == config.UDP && contact.Address.Port > 0 {
		// Send from the listening socket, as diago does, so NOTIFYs come back to it.
		opts = append(opts, sipgo.WithClientConnectionAddr(net.JoinHostPort(p.local, strconv.Itoa(contact.Address.Port))))
	}
	client, err := sipgo.NewClient(p.ua, opts...)
	if err != nil {
		p.mu.Unlock()
		p.log.Warn("subscription client", "error", err)
		return
	}
	ctx, cancel := context.WithCancel(p.ctx)
	p.subs, p.subsCancel, p.subClient, p.subContact = subs, cancel, client, contact.Clone()
	p.subsWG = &sync.WaitGroup{}
	for _, s := range subs {
		p.subsWG.Add(1)
		go func() { defer p.subsWG.Done(); p.runSub(ctx, s) }()
	}
	p.mu.Unlock()
	p.changed()
}

// stopSubs ends every subscription (Expires: 0) and waits for them, at most a few seconds.
func (p *Phone) stopSubs() {
	p.mu.Lock()
	cancel, wg := p.subsCancel, p.subsWG
	p.subsCancel, p.subsWG = nil, nil
	p.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	p.mu.Lock()
	p.subs, p.subClient = nil, nil
	p.mu.Unlock()
}

// runSub keeps one subscription alive until ctx ends, then unsubscribes.
func (p *Phone) runSub(ctx context.Context, s *subscription) {
	for ctx.Err() == nil {
		p.mu.Lock()
		s.callID, s.fromTag, s.toTag, s.remote, s.cseq = uuid.NewString(), sip.GenerateTagN(16), "", nil, 1
		p.mu.Unlock()
		err := p.subscribe(ctx, s, subExpires)
		for err == nil && ctx.Err() == nil {
			p.mu.Lock()
			wait := time.Duration(max(s.expires, 60)) * time.Second * 8 / 10
			p.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-s.kick:
				err = errors.New("terminated by the server")
			case <-time.After(wait):
				err = p.subscribe(ctx, s, subExpires)
			}
		}
		if ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(subRetryDelay):
		}
	}
	// Unsubscribe with a fresh context: the phone's is cancelled.
	p.mu.Lock()
	active := s.toTag != "" && s.status == "active"
	p.mu.Unlock()
	if active {
		uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = p.subscribe(uctx, s, 0)
		cancel()
	}
}

// subscribe sends one SUBSCRIBE (initial, refresh or Expires: 0) and records the answer.
func (p *Phone) subscribe(ctx context.Context, s *subscription, expires int) error {
	p.mu.Lock()
	client := p.subClient
	if client == nil {
		p.mu.Unlock()
		return errors.New("not running")
	}
	req := p.subscribeRequestLocked(s, expires)
	acc, pw := p.s.Account, p.s.Password
	p.mu.Unlock()

	tctx, cancel := context.WithTimeout(ctx, subTimeout)
	defer cancel()
	res, err := client.Do(tctx, req)
	if err == nil && (res.StatusCode == sip.StatusUnauthorized || res.StatusCode == sip.StatusProxyAuthRequired) {
		res, err = client.DoDigestAuth(tctx, req, res, sipgo.DigestAuth{Username: acc.EffectiveAuthUser(), Password: pw})
	}
	p.mu.Lock()
	if cs := req.CSeq(); cs != nil {
		s.cseq = cs.SeqNo
	}
	switch {
	case err != nil:
		s.status, s.code, s.reason = "failed", 0, cleanErr(err)
	case res.StatusCode >= 300:
		s.status, s.code, s.reason = "failed", int(res.StatusCode), res.Reason
		err = fmt.Errorf("%d %s", res.StatusCode, res.Reason)
	default:
		s.code, s.reason = int(res.StatusCode), res.Reason
		if t, ok := res.To().Params.Get("tag"); ok && s.toTag == "" {
			s.toTag = t
		}
		if c := res.Contact(); c != nil {
			u := c.Address
			s.remote = &u
		}
		s.expires = expires
		if e := res.GetHeader("Expires"); e != nil {
			if n, err := strconv.Atoi(strings.TrimSpace(e.Value())); err == nil {
				s.expires = n
			}
		}
		if expires == 0 {
			s.status = "terminated"
		} else if s.status != "active" {
			s.status = "active" // until a NOTIFY says pending
		}
	}
	p.mu.Unlock()
	p.changed()
	return err
}

func (p *Phone) subscribeRequestLocked(s *subscription, expires int) *sip.Request {
	ruri := s.target
	if s.remote != nil {
		ruri = *s.remote
	}
	req := sip.NewRequest(sip.SUBSCRIBE, ruri)
	acc := p.s.Account
	from := &sip.FromHeader{DisplayName: acc.DisplayName,
		Address: sip.Uri{Scheme: "sip", User: acc.User, Host: uriHost(p.domain())}, Params: sip.NewParams()}
	from.Params.Add("tag", s.fromTag)
	to := &sip.ToHeader{Address: sip.Uri{Scheme: "sip", User: s.target.User, Host: s.target.Host}, Params: sip.NewParams()}
	if s.toTag != "" {
		to.Params.Add("tag", s.toTag)
	}
	callID := sip.CallIDHeader(s.callID)
	s.cseq++
	maxFwd := sip.MaxForwardsHeader(70)
	req.AppendHeader(from)
	req.AppendHeader(to)
	req.AppendHeader(&callID)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: s.cseq, MethodName: sip.SUBSCRIBE})
	req.AppendHeader(&maxFwd)
	req.AppendHeader(p.subContact.Clone())
	req.AppendHeader(sip.NewHeader("Event", s.event))
	switch s.event {
	case "dialog":
		accept := "application/dialog-info+xml"
		if s.list {
			accept = "application/dialog-info+xml, application/rlmi+xml, multipart/related"
			req.AppendHeader(sip.NewHeader("Supported", "eventlist"))
		}
		req.AppendHeader(sip.NewHeader("Accept", accept))
	case "presence":
		req.AppendHeader(sip.NewHeader("Accept", "application/pidf+xml"))
	case "message-summary":
		req.AppendHeader(sip.NewHeader("Accept", "application/simple-message-summary"))
	}
	req.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	if p.route != nil && !p.route.direct {
		req.AppendHeader(p.route.routeHeader(p.s.Profile.Transport))
	}
	for _, h := range p.modelHeadersLocked(false) {
		req.AppendHeader(h)
	}
	req.SetTransport(strings.ToUpper(string(p.s.Profile.Transport)))
	return req
}

// handleSubNotify answers a NOTIFY for one of our subscriptions; false if it isn't one.
func (p *Phone) handleSubNotify(req *sip.Request, tx sip.ServerTransaction) bool {
	callID := req.CallID().Value()
	p.mu.Lock()
	var s *subscription
	for _, c := range p.subs {
		if c.callID == callID {
			s = c
		}
	}
	if s == nil {
		p.mu.Unlock()
		return false
	}
	s.notifies++
	if s.toTag == "" {
		if t, ok := req.From().Params.Get("tag"); ok {
			s.toTag = t
		}
	}
	if c := req.Contact(); c != nil {
		u := c.Address
		s.remote = &u
	}
	terminated := false
	if h := req.GetHeader("Subscription-State"); h != nil {
		st, params, _ := strings.Cut(strings.ToLower(h.Value()), ";")
		s.status = strings.TrimSpace(st)
		for kv := range strings.SplitSeq(params, ";") {
			if k, v, ok := strings.Cut(strings.TrimSpace(kv), "="); ok && k == "expires" {
				if n, err := strconv.Atoi(v); err == nil {
					s.expires = n
				}
			}
		}
		terminated = s.status == "terminated"
	}
	event := s.event
	p.mu.Unlock()

	_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	var seq uint32
	if h := req.CSeq(); h != nil {
		seq = h.SeqNo
	}
	if !s.applyIfNewer(callID, seq, func() { p.applyEventBody(event, req) }) {
		p.log.Debug("stale NOTIFY ignored", "event", event, "cseq", seq)
	}
	if terminated {
		select {
		case s.kick <- struct{}{}:
		default:
		}
	}
	p.changed()
	return true
}

// applyEventBody updates lamps or the MWI state from a NOTIFY body.
func (p *Phone) applyEventBody(event string, req *sip.Request) {
	body := req.Body()
	if len(body) == 0 {
		return
	}
	ct := ""
	if h := req.ContentType(); h != nil {
		ct = h.Value()
	}
	if event == "message-summary" || strings.Contains(strings.ToLower(ct), "simple-message-summary") {
		m := parseMessageSummary(body)
		m.At = nowMS()
		p.mu.Lock()
		p.mwi = &m
		p.mu.Unlock()
		return
	}
	states, err := parseEventBody(ct, body)
	if err != nil {
		p.log.Debug("event body", "event", event, "error", err)
	}
	p.mu.Lock()
	for _, st := range states {
		if st.Entity == "" {
			continue
		}
		if event == "presence" {
			p.presence[st.Entity] = st
		} else {
			p.dialogs[st.Entity] = st
		}
	}
	p.mu.Unlock()
}
