// Package sipdns finds the servers for a SIP domain the way RFC 3263 describes:
// NAPTR (which transports, and where to look next), then SRV (hosts, ports, priority
// and weight), then A/AAAA. Each step is recorded so the UI can show how a server was found.
package sipdns

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// Target is one address to send SIP to.
type Target struct {
	Host string `json:"host"` // IP address
	Port int    `json:"port"`
	Name string `json:"name"` // host name it came from (SRV target or the server itself)
}

// Addr is host:port, with IPv6 hosts in brackets.
func (t Target) Addr() string { return net.JoinHostPort(t.Host, strconv.Itoa(t.Port)) }

// Result lists the targets in the order to try them, and how they were found.
type Result struct {
	Targets []Target `json:"targets"`
	Trace   []string `json:"trace"`
}

// Query describes one lookup.
type Query struct {
	Name      string           // domain (srv/naptr) or host name / IP (host)
	Port      int              // used for host lookups, and when SRV gives none
	Transport config.Transport // the transport we want
	Lookup    config.Lookup
	Family    config.IPFamily
	Server    string // DNS server "ip[:port]"; "" = system resolver
}

const queryTimeout = 3 * time.Second

// Resolve runs the lookup.
func Resolve(ctx context.Context, q Query) (Result, error) {
	r := &resolver{q: q}
	if err := r.init(); err != nil {
		return Result{}, err
	}
	var hosts []hostPort
	var err error
	switch q.Lookup {
	case config.LookupNAPTR:
		hosts, err = r.naptr(ctx)
	case config.LookupSRV:
		hosts, err = r.srv(ctx, srvName(q.Transport, q.Name))
	default:
		hosts = []hostPort{{q.Name, q.Port}}
	}
	if err != nil {
		return Result{Trace: r.trace}, err
	}
	var out []Target
	for _, h := range hosts {
		ips, err := r.addresses(ctx, h.host)
		if err != nil {
			r.logf("%s: %v", h.host, err)
			continue
		}
		for _, ip := range ips {
			out = append(out, Target{Host: ip, Port: h.port, Name: h.host})
		}
	}
	if len(out) == 0 {
		return Result{Trace: r.trace}, fmt.Errorf("no usable address for %s", q.Name)
	}
	return Result{Targets: out, Trace: r.trace}, nil
}

type hostPort struct {
	host string
	port int
}

type resolver struct {
	q       Query
	servers []string // host:port of DNS servers; empty = Go's resolver
	trace   []string
}

func (r *resolver) logf(format string, args ...any) {
	r.trace = append(r.trace, fmt.Sprintf(format, args...))
}

func (r *resolver) init() error {
	if r.q.Server != "" {
		h, p, err := config.SplitHostPort(r.q.Server, 53)
		if err != nil {
			return fmt.Errorf("DNS server: %w", err)
		}
		r.servers = []string{net.JoinHostPort(h, strconv.Itoa(p))}
		return nil
	}
	if r.q.Lookup != config.LookupNAPTR {
		return nil // SRV and A/AAAA work through Go's resolver everywhere
	}
	if runtime.GOOS != "windows" {
		if cc, err := dns.ClientConfigFromFile("/etc/resolv.conf"); err == nil && len(cc.Servers) > 0 {
			for _, s := range cc.Servers {
				r.servers = append(r.servers, net.JoinHostPort(s, cc.Port))
			}
			return nil
		}
	}
	return errors.New("NAPTR lookups need a DNS server: set one in the profile")
}

// exchange sends one query to the configured servers, trying each in turn.
func (r *resolver) exchange(ctx context.Context, name string, qtype uint16) ([]dns.RR, error) {
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), qtype)
	m.RecursionDesired = true
	c := &dns.Client{Timeout: queryTimeout}
	var last error
	for _, s := range r.servers {
		in, _, err := c.ExchangeContext(ctx, m, s)
		if err == nil && in.Truncated {
			tc := &dns.Client{Net: "tcp", Timeout: queryTimeout}
			in, _, err = tc.ExchangeContext(ctx, m, s)
		}
		if err != nil {
			last = err
			continue
		}
		switch in.Rcode {
		case dns.RcodeSuccess:
			return in.Answer, nil
		case dns.RcodeNameError:
			return nil, nil // NXDOMAIN: no records
		default:
			last = fmt.Errorf("%s from %s", dns.RcodeToString[in.Rcode], s)
		}
	}
	return nil, last
}

// naptrService is the RFC 3263 / RFC 7118 service field for a transport.
func naptrService(t config.Transport) string {
	switch t {
	case config.UDP:
		return "SIP+D2U"
	case config.TCP:
		return "SIP+D2T"
	case config.TLS:
		return "SIPS+D2T"
	case config.WS:
		return "SIP+D2W"
	case config.WSS:
		return "SIPS+D2W"
	}
	return ""
}

func srvName(t config.Transport, domain string) string {
	switch t {
	case config.UDP:
		return "_sip._udp." + domain
	case config.TCP:
		return "_sip._tcp." + domain
	default: // TLS
		return "_sips._tcp." + domain
	}
}

func (r *resolver) naptr(ctx context.Context) ([]hostPort, error) {
	rrs, err := r.exchange(ctx, r.q.Name, dns.TypeNAPTR)
	if err != nil {
		return nil, fmt.Errorf("NAPTR %s: %w", r.q.Name, err)
	}
	var recs []*dns.NAPTR
	for _, rr := range rrs {
		if n, ok := rr.(*dns.NAPTR); ok {
			recs = append(recs, n)
		}
	}
	if len(recs) == 0 {
		// RFC 3263 §4.1: without NAPTR records, fall back to SRV for the transport.
		r.logf("NAPTR %s: none, trying SRV", r.q.Name)
		return r.srv(ctx, srvName(r.q.Transport, r.q.Name))
	}
	slices.SortStableFunc(recs, func(a, b *dns.NAPTR) int {
		if a.Order != b.Order {
			return int(a.Order) - int(b.Order)
		}
		return int(a.Preference) - int(b.Preference)
	})
	want := naptrService(r.q.Transport)
	var offered []string
	for _, n := range recs {
		offered = append(offered, n.Service)
		if !strings.EqualFold(n.Service, want) || !strings.EqualFold(n.Flags, "s") {
			continue
		}
		r.logf("NAPTR %s: %s → %s", r.q.Name, n.Service, strings.TrimSuffix(n.Replacement, "."))
		return r.srv(ctx, strings.TrimSuffix(n.Replacement, "."))
	}
	return nil, fmt.Errorf("NAPTR %s offers %s, not %s (%s)", r.q.Name, strings.Join(offered, ", "), want, r.q.Transport)
}

func (r *resolver) srv(ctx context.Context, name string) ([]hostPort, error) {
	var recs []*dns.SRV
	if len(r.servers) > 0 {
		rrs, err := r.exchange(ctx, name, dns.TypeSRV)
		if err != nil {
			return nil, fmt.Errorf("SRV %s: %w", name, err)
		}
		for _, rr := range rrs {
			if s, ok := rr.(*dns.SRV); ok {
				recs = append(recs, s)
			}
		}
	} else {
		ctx, cancel := context.WithTimeout(ctx, queryTimeout)
		defer cancel()
		_, addrs, err := net.DefaultResolver.LookupSRV(ctx, "", "", name)
		if err != nil && !isNotFound(err) {
			return nil, fmt.Errorf("SRV %s: %w", name, err)
		}
		for _, a := range addrs {
			recs = append(recs, &dns.SRV{Target: a.Target, Port: a.Port, Priority: a.Priority, Weight: a.Weight})
		}
	}
	if len(recs) == 1 && recs[0].Target == "." {
		return nil, fmt.Errorf("SRV %s: service explicitly not available", name)
	}
	if len(recs) == 0 {
		return nil, fmt.Errorf("SRV %s: no records", name)
	}
	var out []hostPort
	for _, s := range orderSRV(recs) {
		host := strings.TrimSuffix(s.Target, ".")
		r.logf("SRV %s: %s:%d (priority %d, weight %d)", name, host, s.Port, s.Priority, s.Weight)
		out = append(out, hostPort{host, int(s.Port)})
	}
	return out, nil
}

// orderSRV sorts by priority and, within one priority, picks by weight (RFC 2782).
func orderSRV(recs []*dns.SRV) []*dns.SRV {
	slices.SortStableFunc(recs, func(a, b *dns.SRV) int { return int(a.Priority) - int(b.Priority) })
	var out []*dns.SRV
	for i := 0; i < len(recs); {
		j := i
		for j < len(recs) && recs[j].Priority == recs[i].Priority {
			j++
		}
		group := slices.Clone(recs[i:j])
		for len(group) > 0 {
			total := 0
			for _, s := range group {
				total += int(s.Weight)
			}
			k := 0
			if total > 0 {
				n := rand.IntN(total + 1)
				for sum := 0; k < len(group); k++ {
					sum += int(group[k].Weight)
					if sum >= n {
						break
					}
				}
				k = min(k, len(group)-1)
			}
			out = append(out, group[k])
			group = slices.Delete(group, k, k+1)
		}
		i = j
	}
	return out
}

func (r *resolver) addresses(ctx context.Context, host string) ([]string, error) {
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if !r.familyOK(ip) {
			return nil, fmt.Errorf("%s is not %s", ip, r.q.Family)
		}
		return []string{ip.String()}, nil
	}
	var types []uint16
	switch r.q.Family {
	case config.IPv4:
		types = []uint16{dns.TypeA}
	case config.IPv6:
		types = []uint16{dns.TypeAAAA}
	default:
		types = []uint16{dns.TypeA, dns.TypeAAAA}
	}
	var out []string
	if len(r.servers) > 0 {
		for _, t := range types {
			rrs, err := r.exchange(ctx, host, t)
			if err != nil {
				return nil, err
			}
			for _, rr := range rrs {
				switch a := rr.(type) {
				case *dns.A:
					out = append(out, a.A.String())
				case *dns.AAAA:
					out = append(out, a.AAAA.String())
				}
			}
		}
	} else {
		ctx, cancel := context.WithTimeout(ctx, queryTimeout)
		defer cancel()
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if r.familyOK(ip.IP) {
				out = append(out, ip.IP.String())
			}
		}
		// Go returns both families in system order; prefer IPv4 in auto mode, as above.
		slices.SortStableFunc(out, func(a, b string) int { return boolInt(strings.Contains(a, ":")) - boolInt(strings.Contains(b, ":")) })
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no %s address", familyName(r.q.Family))
	}
	if r.q.Lookup != config.LookupHost || net.ParseIP(host) == nil {
		r.logf("%s → %s", host, strings.Join(out, ", "))
	}
	return out, nil
}

func (r *resolver) familyOK(ip net.IP) bool {
	switch r.q.Family {
	case config.IPv4:
		return ip.To4() != nil
	case config.IPv6:
		return ip.To4() == nil
	}
	return true
}

func familyName(f config.IPFamily) string {
	switch f {
	case config.IPv4:
		return "IPv4"
	case config.IPv6:
		return "IPv6"
	}
	return "IP"
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isNotFound(err error) bool {
	var de *net.DNSError
	return errors.As(err, &de) && de.IsNotFound
}
