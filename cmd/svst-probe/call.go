package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
)

type leg struct {
	ext, transport string
	codecs         string // comma list, preference order
	srtp           bool   // SDES-SRTP
	webrtc         bool   // ICE + DTLS-SRTP (+ AVPF, rtcp-mux)
}

type callCase struct {
	name           string
	caller, callee leg
	dial           string // extension to dial; empty = callee.ext
	only           string // run on this PBX only
}

// Same matrix as the baresip calltest, plus G.729 (which baresip cannot do).
var callCases = []callCase{
	{name: "udp pcmu", caller: leg{"1001", "udp", "pcmu", false, false}, callee: leg{"1002", "udp", "pcmu", false, false}},
	{name: "udp pcma", caller: leg{"1001", "udp", "pcma", false, false}, callee: leg{"1002", "udp", "pcma", false, false}},
	{name: "udp g722", caller: leg{"1001", "udp", "g722", false, false}, callee: leg{"1002", "udp", "g722", false, false}},
	{name: "udp g729", caller: leg{"1001", "udp", "g729", false, false}, callee: leg{"1002", "udp", "g729", false, false}},
	{name: "udp opus", caller: leg{"1001", "udp", "opus", false, false}, callee: leg{"1002", "udp", "opus", false, false}},
	{name: "transcode opus>pcmu", caller: leg{"1003", "udp", "opus", false, false}, callee: leg{"1004", "udp", "pcmu", false, false}},
	{name: "transcode g729>g722", caller: leg{"1003", "udp", "g729", false, false}, callee: leg{"1004", "udp", "g722", false, false}},
	{name: "tcp pcmu", caller: leg{"1005", "tcp", "pcmu", false, false}, callee: leg{"1006", "tcp", "pcmu", false, false}},
	{name: "tcp>udp g729", caller: leg{"1005", "tcp", "g729", false, false}, callee: leg{"1007", "udp", "g729", false, false}},
	{name: "tls sdes-srtp", caller: leg{"2001", "tls", "pcmu", true, false}, callee: leg{"2002", "tls", "pcmu", true, false}},
	{name: "tls sdes-srtp opus", caller: leg{"2003", "tls", "opus", true, false}, callee: leg{"2004", "tls", "opus", true, false}},
	{name: "udp>tls-srtp", caller: leg{"1008", "udp", "pcmu", false, false}, callee: leg{"2005", "tls", "pcmu", true, false}},
	{name: "echo 9196 g729", caller: leg{"1001", "udp", "g729", false, false}, dial: "9196"},

	// WebRTC media (3xxx endpoints), same as the browser test plus mixed calls.
	{name: "wss webrtc opus", caller: leg{"3001", "wss", "opus", false, true}, callee: leg{"3005", "wss", "opus", false, true}},
	{name: "ws webrtc opus", caller: leg{"3002", "ws", "opus", false, true}, callee: leg{"3006", "ws", "opus", false, true}},
	{name: "wss webrtc pcmu", caller: leg{"3001", "wss", "pcmu", false, true}, callee: leg{"3005", "wss", "pcmu", false, true}},
	{name: "udp>wss webrtc", caller: leg{"1001", "udp", "pcmu", false, false}, callee: leg{"3007", "wss", "opus,pcmu", false, true}},
	{name: "wss webrtc>udp", caller: leg{"3008", "wss", "opus", false, true}, callee: leg{"1002", "udp", "pcmu", false, false}},
	{name: "echo 9196 wss webrtc", caller: leg{"3003", "wss", "opus", false, true}, dial: "9196"},
}

func codecList(s string) ([]codec.Codec, error) {
	var out []codec.Codec
	for _, n := range strings.Split(s, ",") {
		c, ok := codec.Lookup(n)
		if !ok {
			return nil, fmt.Errorf("unknown codec %q", n)
		}
		if !c.Available() {
			return nil, fmt.Errorf("codec %s not available in this build", n)
		}
		out = append(out, c)
	}
	return out, nil
}

// mediaHandle is the common view of plain RTP/SRTP media (DialogMedia) and WebRTC media (DialogWebrtc).
type mediaHandle struct {
	c      codec.Codec
	recvPT uint8 // payload type the peer sends (a dynamic codec like Opus may use the offerer's number)
	r      io.Reader
	w      io.Writer
	pt     func() uint8 // payload type of the packet just read
	close  func() error
	kind   string
}

func fromMedia(mc media.Codec, r io.Reader, w io.Writer, pt func() uint8, closeFn func() error, kind string) (*mediaHandle, error) {
	c, ok := codec.FromMedia(mc)
	if !ok {
		closeFn()
		return nil, fmt.Errorf("negotiated unsupported codec %q", mc.Name)
	}
	return &mediaHandle{c: c, recvPT: mc.PayloadTypeRecv(), r: r, w: w, pt: pt, close: closeFn, kind: kind}, nil
}

func rtpHandle(med *diago.DialogMedia, srtp bool) (*mediaHandle, error) {
	r, _ := med.AudioReader()
	w, _ := med.AudioWriter()
	kind := "rtp"
	if srtp {
		kind = "sdes-srtp"
	}
	return fromMedia(media.CodecAudioFromSession(med.MediaSession()), r, w,
		func() uint8 { return med.RTPPacketReader.PacketHeader.PayloadType }, med.Close, kind)
}

func webrtcHandle(med *diago.DialogWebrtc) (*mediaHandle, error) {
	r, err := med.AudioReader()
	if err != nil {
		med.Close()
		return nil, err
	}
	w, err := med.AudioWriter()
	if err != nil {
		med.Close()
		return nil, err
	}
	return fromMedia(med.MediaSession().Codec(), r, w,
		func() uint8 { return med.RTPPacketReader.PacketHeader.PayloadType }, med.Close, "dtls-srtp")
}

// webrtcConfig: non-trickle ICE with host candidates on the lab address only.
func webrtcConfig(host string) media.MediaSessionWebrtcConfig {
	want, _ := netip.ParseAddr(host)
	return media.MediaSessionWebrtcConfig{
		IncludeLoopback: want.IsLoopback(),
		IPFilter:        func(ip netip.Addr) bool { return !want.IsValid() || ip == want },
	}
}

func invite(ctx context.Context, p *phone, l leg, dial, host string) (*diago.DialogClientSession, *mediaHandle, error) {
	if !l.webrtc {
		d, med, err := p.dg.Invite(ctx, p.target(dial), diago.InviteOptions{Username: l.ext, Password: labPassword(l.ext)})
		if err != nil {
			return nil, nil, err
		}
		h, err := rtpHandle(med, l.srtp)
		if err != nil {
			d.Close()
			return nil, nil, err
		}
		return d, h, nil
	}
	d, err := p.dg.NewDialog(p.target(dial), diago.NewDialogOptions{})
	if err != nil {
		return nil, nil, err
	}
	med, err := d.InviteWebrtc(ctx, diago.InviteWebrtcOptions{
		Username: l.ext, Password: labPassword(l.ext), WebrtcConfig: webrtcConfig(host),
		OnResponse: func(res *sip.Response) error {
			fixSAVPF(res)
			if l.transport == "ws" || l.transport == "wss" {
				pinContact(res, host, p.ep.port)
			}
			return nil
		},
	})
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	h, err := webrtcHandle(med)
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	return d, h, nil
}

// fixSAVPF rewrites the legacy "RTP/SAVPF" media profile (FreeSWITCH) to the
// RFC 5764 "UDP/TLS/RTP/SAVPF" form that diago's WebRTC stack requires.
func fixSAVPF(m sip.Message) {
	body := m.Body()
	if body == nil || !bytes.Contains(body, []byte(" RTP/SAVPF ")) {
		return
	}
	m.SetBody(bytes.ReplaceAll(body, []byte(" RTP/SAVPF "), []byte(" UDP/TLS/RTP/SAVPF ")))
}

// pinContact points the dialog's remote target at the WebSocket server we are connected to.
// A WS client can only talk over its one connection (RFC 7118), but FreeSWITCH puts its
// UDP port in the Contact (sip:...@ip:5090;transport=wss); dialing that hangs in TLS.
func pinContact(res *sip.Response, host string, port int) {
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return
	}
	if c := res.Contact(); c != nil {
		c.Address.Host, c.Address.Port = host, port
	}
}

func offered(list, name string) bool {
	for _, n := range strings.Split(list, ",") {
		if c, ok := codec.Lookup(n); ok && c.Name == name {
			return true
		}
	}
	return false
}

// withWatchdog fails a case that hangs (e.g. sipgo dialing a connection with no timeout).
// The stuck goroutine is leaked; acceptable for a probe, the app needs real timeouts.
func withWatchdog(d time.Duration, f func() (string, error)) (string, error) {
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() { s, err := f(); ch <- res{s, err} }()
	select {
	case r := <-ch:
		return r.s, r.err
	case <-time.After(d):
		return "", fmt.Errorf("hung for %s", d)
	}
}

func cmdCall(o opts) int {
	failed, total := 0, 0
	for _, pbx := range o.pbxList() {
		for _, cc := range callCases {
			if (o.filter != "" && !strings.Contains(cc.name, o.filter)) || (cc.only != "" && cc.only != pbx) {
				continue
			}
			total++
			start := time.Now()
			detail, err := withWatchdog(time.Duration(o.secs*float64(time.Second))+40*time.Second, func() (string, error) { return runCall(o, pbx, cc) })
			status := "PASS"
			if err != nil {
				failed++
				status, detail = "FAIL", err.Error()
			}
			fmt.Printf("%s  %-10s %-20s %5.1fs  %s\n", status, pbx, cc.name, time.Since(start).Seconds(), detail)
		}
	}
	return summary(total, failed)
}

func runCall(o opts, pbx string, cc callCase) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(o.secs*float64(time.Second))+20*time.Second)
	defer cancel()

	newLeg := func(l leg) (*phone, error) {
		cs, err := codecList(l.codecs)
		if err != nil {
			return nil, err
		}
		return newPhone(phoneConfig{PBX: pbx, Transport: l.transport, Ext: l.ext, Host: o.host, CAFile: o.ca,
			SRTP: l.srtp, Codecs: cs, Log: o.logger()})
	}

	// Callee: auto-answer, send 1300 Hz, listen for 700 Hz until BYE.
	type calleeOut struct {
		res audioResult
		err error
	}
	calleeCh := make(chan calleeOut, 1)
	if cc.dial == "" {
		callee, err := newLeg(cc.callee)
		if err != nil {
			return "", err
		}
		defer callee.close()
		err = callee.serve(ctx, func(d *diago.DialogServerSession) {
			out := calleeOut{}
			defer func() { calleeCh <- out }()
			_ = d.Trying()
			_ = d.Ringing()
			var h *mediaHandle
			var err error
			if cc.callee.webrtc {
				var med *diago.DialogWebrtc
				fixSAVPF(d.InviteRequest)
				med, err = d.AnswerWebrtc(diago.AnswerWebrtcOptions{WebrtcConfig: webrtcConfig(o.host)})
				if err == nil {
					h, err = webrtcHandle(med)
				}
			} else {
				var med *diago.DialogMedia
				med, err = d.Answer(diago.AnswerOptions{})
				if err == nil {
					h, err = rtpHandle(med, cc.callee.srtp)
				}
			}
			if err != nil {
				out.err = fmt.Errorf("answer: %w", err)
				return
			}
			a, err := startAudio(d.Context(), h.c, h.r, h.w, h.recvPT, h.pt, calleeHz, callerHz)
			if err != nil {
				out.err = err
				h.close()
				return
			}
			<-d.Context().Done() // BYE from the PBX
			h.close()
			out.res, out.err = a.result()
			out.res.kind = h.kind
		})
		if err != nil {
			return "", fmt.Errorf("callee serve: %w", err)
		}
		if err := callee.register(ctx); err != nil {
			return "", fmt.Errorf("callee register: %w", err)
		}
	}

	caller, err := newLeg(cc.caller)
	if err != nil {
		return "", err
	}
	defer caller.close()
	if err := caller.serve(ctx, nil); err != nil {
		return "", fmt.Errorf("caller serve: %w", err)
	}
	if err := caller.register(ctx); err != nil {
		return "", fmt.Errorf("caller register: %w", err)
	}

	dial := cc.dial
	if dial == "" {
		dial = cc.callee.ext
	}
	ictx, icancel := context.WithTimeout(ctx, 15*time.Second)
	d, h, err := invite(ictx, caller, cc.caller, dial, o.host)
	icancel()
	if err != nil {
		select { // the callee's own error usually explains a failed INVITE
		case out := <-calleeCh:
			if out.err != nil {
				err = fmt.Errorf("%w; callee: %w", err, out.err)
			}
		case <-time.After(500 * time.Millisecond):
		}
		return "", fmt.Errorf("invite: %w", err)
	}
	defer d.Close()
	actx, acancel := context.WithTimeout(ctx, time.Duration(o.secs*float64(time.Second)))
	defer acancel()
	want := calleeHz
	if cc.dial == "9196" {
		want = callerHz // echo: we must hear ourselves
	}
	other := callerHz + calleeHz - want
	if cc.dial == "9196" {
		other = calleeHz
	}
	a, err := startAudio(actx, h.c, h.r, h.w, h.recvPT, h.pt, callerHz, want)
	if err != nil {
		return "", err
	}
	a.det.Other = other
	<-actx.Done()
	herr := d.Hangup(context.Background())
	h.close()
	callerRes, aerr := a.result()
	callerRes.kind = h.kind

	var errs []error
	if herr != nil {
		errs = append(errs, fmt.Errorf("hangup: %w", herr))
	}
	if aerr != nil {
		errs = append(errs, fmt.Errorf("caller audio: %w", aerr))
	}
	if !offered(cc.caller.codecs, callerRes.codec) {
		errs = append(errs, fmt.Errorf("caller codec %s, offered %s", callerRes.codec, cc.caller.codecs))
	}
	if !callerRes.tone.Heard() {
		errs = append(errs, fmt.Errorf("caller did not hear far end (%s)", callerRes))
	}
	detail := "caller " + callerRes.String()

	if cc.dial == "" {
		select {
		case out := <-calleeCh:
			if out.err != nil {
				errs = append(errs, fmt.Errorf("callee: %w", out.err))
			}
			if !offered(cc.callee.codecs, out.res.codec) {
				errs = append(errs, fmt.Errorf("callee codec %s, offered %s", out.res.codec, cc.callee.codecs))
			}
			if !out.res.tone.Heard() {
				errs = append(errs, fmt.Errorf("callee did not hear caller (%s)", out.res))
			}
			detail += " | callee " + out.res.String()
		case <-time.After(5 * time.Second):
			errs = append(errs, errors.New("callee never finished (no INVITE or no BYE)"))
		}
	}
	if len(errs) > 0 {
		return "", fmt.Errorf("%w [%s]", errors.Join(errs...), detail)
	}
	return detail, nil
}
