package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
)

type phoneConfig struct {
	PBX, Transport, Ext, Host, CAFile string
	SRTP                              bool          // SDES
	Codecs                            []codec.Codec // offer/answer preference
	Log                               *slog.Logger
}

// phone is one SIP UA (sipgo) with diago on top: registration, calls and media.
type phone struct {
	cfg  phoneConfig
	ep   endpoint
	ua   *sipgo.UserAgent
	dg   *diago.Diago
	reg  *diago.RegisterTransaction
	stop context.CancelFunc
}

func tlsConfig(caFile string) (*tls.Config, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no certificates in %s", caFile)
		}
		conf.RootCAs = pool
	}
	return conf, nil
}

func newPhone(cfg phoneConfig) (*phone, error) {
	ep, err := labEndpoint(cfg.PBX, cfg.Transport)
	if err != nil {
		return nil, err
	}
	tlsConf, err := tlsConfig(cfg.CAFile)
	if err != nil {
		return nil, err
	}
	path := ep.wsPath
	ua, err := sipgo.NewUA(
		// From user = extension: Asterisk identifies endpoints by it (FreeSWITCH uses the auth user)
		sipgo.WithUserAgent(cfg.Ext),
		sipgo.WithUserAgentHostname(cfg.Host),
		sipgo.WithUserAgenTLSConfig(tlsConf),
		sipgo.WithUserAgentTransportLayerOptions(sip.WithTransportLayerTransports(sip.TransportsConfig{
			// The WebSocket path differs per PBX: Asterisk only serves /ws
			WS:  &sip.TransportWS{DialURI: func(addr string) string { return "ws://" + addr + path }},
			WSS: &sip.TransportWSS{TransportWS: &sip.TransportWS{DialURI: func(addr string) string { return "wss://" + addr + path }}},
		})),
	)
	if err != nil {
		return nil, err
	}
	t := diago.Transport{
		Transport: cfg.Transport,
		BindHost:  cfg.Host,
		BindPort:  0,
	}
	if cfg.SRTP {
		t.MediaSRTP = 1
	}
	opts := []diago.DiagoOption{diago.WithTransport(t)}
	if len(cfg.Codecs) > 0 {
		mc := make([]media.Codec, 0, len(cfg.Codecs))
		for _, c := range cfg.Codecs {
			mc = append(mc, c.Media())
		}
		opts = append(opts, diago.WithMediaConfig(diago.MediaConfig{Codecs: mc}))
	}
	if cfg.Log != nil {
		opts = append(opts, diago.WithLogger(cfg.Log))
	}
	return &phone{cfg: cfg, ep: ep, ua: ua, dg: diago.NewDiago(ua, opts...)}, nil
}

// registrar URI, e.g. sip:1001@127.0.0.1:5061;transport=tls
func (p *phone) aor() sip.Uri {
	u := sip.Uri{User: p.cfg.Ext, Host: p.cfg.Host, Port: p.ep.port, UriParams: sip.NewParams()}
	u.UriParams.Add("transport", p.cfg.Transport)
	return u
}

// target URI for calling ext through this phone's PBX
func (p *phone) target(ext string) sip.Uri {
	u := p.aor()
	u.User = ext
	return u
}

// register sends REGISTER (with digest auth) and keeps the registration refreshed until close.
func (p *phone) register(ctx context.Context) error {
	reg, err := p.dg.RegisterTransaction(ctx, p.aor(), diago.RegisterOptions{
		Username: p.cfg.Ext,
		Password: labPassword(p.cfg.Ext),
		Expiry:   120 * time.Second,
	})
	if err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := reg.Register(rctx); err != nil {
		return err
	}
	p.reg = reg
	lctx, stop := context.WithCancel(context.Background())
	p.stop = stop
	go reg.QualifyLoop(lctx) //nolint:errcheck // ends on close
	return nil
}

// serve installs the incoming-call handler. Only UDP gets a listener: TCP/TLS/WS/WSS
// phones receive calls over the connection they registered on (connection reuse).
func (p *phone) serve(ctx context.Context, handler diago.ServeDialogFunc) error {
	if handler == nil {
		handler = func(d *diago.DialogServerSession) {}
	}
	if p.cfg.Transport == "udp" {
		return p.dg.ServeBackground(ctx, handler)
	}
	p.dg.HandleFunc(handler)
	return nil
}

func (p *phone) close() {
	if p.stop != nil {
		p.stop()
	}
	if p.reg != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = p.reg.Unregister(ctx)
		cancel()
	}
	_ = p.ua.Close()
}
