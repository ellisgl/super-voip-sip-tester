package phone

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"github.com/emiago/diago/media"
	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

func tlsConfig(p config.Profile) (*tls.Config, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: p.Insecure, ServerName: tlsServerName(p)} //nolint:gosec // user option
	if p.ClientCert != "" {
		cert, err := tls.LoadX509KeyPair(p.ClientCert, p.ClientKey)
		if err != nil {
			return nil, fmt.Errorf("TLS client certificate: %w", err)
		}
		conf.Certificates = []tls.Certificate{cert}
	}
	if p.CAFile != "" {
		pem, err := os.ReadFile(p.CAFile)
		if err != nil {
			return nil, fmt.Errorf("CA file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file %s has no PEM certificates", p.CAFile)
		}
		conf.RootCAs = pool
	}
	return conf, nil
}

// webrtcConfig: non-trickle ICE with host candidates on our local address only, plus the
// profile's STUN/TURN servers (server-reflexive and relay candidates).
func webrtcConfig(local string, pr config.Profile) media.MediaSessionWebrtcConfig {
	want, _ := netip.ParseAddr(local)
	conf := media.MediaSessionWebrtcConfig{
		IncludeLoopback: want.IsLoopback(),
		IPFilter:        func(ip netip.Addr) bool { return !want.IsValid() || ip == want },
		ICEURLs:         pr.ICEServers,
	}
	switch {
	case want.Is4():
		conf.IPFamilies = []media.ICEIPFamily{media.ICEIPFamilyIPv4}
	case want.Is6():
		conf.IPFamilies = []media.ICEIPFamily{media.ICEIPFamilyIPv6}
	}
	if pr.ICERelayOnly {
		conf.CandidateTypes = []media.ICECandidateType{media.ICECandidateRelay}
	}
	return conf
}

// fixSAVPF rewrites the legacy "RTP/SAVPF" WebRTC profile (FreeSWITCH) to the RFC 5764
// "UDP/TLS/RTP/SAVPF" form that diago requires.
func fixSAVPF(m sip.Message) {
	body := m.Body()
	if body == nil || !bytes.Contains(body, []byte(" RTP/SAVPF ")) {
		return
	}
	m.SetBody(bytes.ReplaceAll(body, []byte(" RTP/SAVPF "), []byte(" UDP/TLS/RTP/SAVPF ")))
}

// pinContact points a dialog's remote target at the WebSocket server we are connected to.
// A WS client can only use its one connection (RFC 7118), but FreeSWITCH puts its UDP
// port in the Contact (sip:..@ip:5090;transport=wss); dialing that hangs in TLS.
func pinContact(res *sip.Response, host string, port int) {
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return
	}
	if c := res.Contact(); c != nil {
		c.Address.Host, c.Address.Port = host, port
	}
}

// isWebRTCOffer reports whether an SDP offer asks for WebRTC media (ICE + DTLS).
func isWebRTCOffer(sdp []byte) bool {
	return bytes.Contains(sdp, []byte("a=fingerprint:")) && bytes.Contains(sdp, []byte("a=ice-ufrag:"))
}

// remoteName gives a short display form of a From/To header.
func remoteName(h interface{ Value() string }) string {
	if h == nil {
		return ""
	}
	v := h.Value()
	if i := strings.Index(v, ";tag="); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}
