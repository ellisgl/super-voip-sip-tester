package phone

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/sipdns"
)

// Route is how a phone reaches its server (shown in the UI).
type Route struct {
	Mode    string   `json:"mode"`    // direct | dns | proxy
	Targets []string `json:"targets"` // host:port in the order they are tried
	Using   string   `json:"using"`   // the target in use
	Trace   []string `json:"trace,omitempty"`
}

// route is the resolved next hop. In direct mode (server is an IP, no lookup or proxy)
// requests go to the URI itself, as before. Otherwise URIs carry the SIP domain and every
// request is sent to the current target: REGISTER via its destination, dialogs via a
// pre-loaded Route header (RFC 3261 §8.1.2).
type route struct {
	direct  bool
	mode    string
	targets []sipdns.Target
	trace   []string
	idx     int
}

const resolveTimeout = 10 * time.Second

func resolveRoute(ctx context.Context, pr config.Profile, domain string) (*route, error) {
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	q := sipdns.Query{Name: pr.Server, Port: pr.EffectivePort(), Transport: pr.Transport, Lookup: pr.Lookup, Family: pr.IPFamily, Server: pr.DNSServer}
	r := &route{mode: "direct"}
	switch {
	case pr.Proxy != "":
		h, port, err := config.SplitHostPort(pr.Proxy, pr.Transport.DefaultPort())
		if err != nil {
			return nil, fmt.Errorf("outbound proxy: %w", err)
		}
		q.Name, q.Port, q.Lookup, r.mode = h, port, config.LookupHost, "proxy"
	case pr.Lookup != config.LookupHost:
		r.mode = "dns"
	}
	res, err := sipdns.Resolve(ctx, q)
	if err != nil {
		if len(res.Trace) > 0 {
			return nil, fmt.Errorf("%w (%s)", err, strings.Join(res.Trace, "; "))
		}
		return nil, err
	}
	r.targets, r.trace = res.Targets, res.Trace
	r.direct = r.mode == "direct" && net.ParseIP(pr.Server) != nil && domain == pr.Server
	return r, nil
}

func (r *route) target() sipdns.Target { return r.targets[r.idx%len(r.targets)] }

// next moves to the following target (after a failure); it reports whether there is one.
func (r *route) next() bool {
	if len(r.targets) < 2 {
		return false
	}
	r.idx = (r.idx + 1) % len(r.targets)
	return true
}

func (r *route) info() *Route {
	out := &Route{Mode: r.mode, Using: r.target().Addr(), Trace: r.trace}
	for _, t := range r.targets {
		out.Targets = append(out.Targets, t.Addr())
	}
	return out
}

// routeHeader is the pre-loaded Route for dialog-creating requests in routed mode.
func (r *route) routeHeader(transport config.Transport) *sip.RouteHeader {
	t := r.target()
	u := sip.Uri{Host: t.Host, Port: t.Port, UriParams: sip.NewParams()}
	u.UriParams.Add("transport", string(transport))
	u.UriParams.Add("lr", "")
	return &sip.RouteHeader{Address: u}
}

// localIP picks the address to bind and advertise: the profile's BindIP, or the local
// address the OS would use to reach the target (no packet is sent).
func localIP(pr config.Profile, t sipdns.Target) (string, error) {
	if pr.BindIP != "" {
		return pr.BindIP, nil
	}
	network := "udp"
	switch pr.IPFamily {
	case config.IPv4:
		network = "udp4"
	case config.IPv6:
		network = "udp6"
	}
	c, err := net.Dial(network, net.JoinHostPort(t.Host, strconv.Itoa(t.Port)))
	if err != nil {
		return "", fmt.Errorf("no route to %s: %w", t.Addr(), err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP.String(), nil
}

// tlsServerName is the name a TLS certificate is checked against: the override, else the
// host name we were configured with (the proxy's, or the server's), else "" (sipgo then
// uses the address it dials).
func tlsServerName(pr config.Profile) string {
	if pr.TLSServerName != "" {
		return pr.TLSServerName
	}
	host := pr.Server
	if pr.Proxy != "" {
		host, _, _ = config.SplitHostPort(pr.Proxy, 0)
	}
	if net.ParseIP(host) != nil {
		return ""
	}
	return host
}
