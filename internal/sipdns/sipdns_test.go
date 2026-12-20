package sipdns_test

import (
	"context"
	"strings"
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/sipdns"
	"github.com/EllisGL/super-voip-sip-tester/internal/sipdns/dnstest"
)

func TestResolve(t *testing.T) {
	srv := dnstest.Start(t,
		`lab.test. 60 IN NAPTR 10 50 "s" "SIPS+D2T" "" _sips._tcp.lab.test.`,
		`lab.test. 60 IN NAPTR 20 50 "s" "SIP+D2U" "" _sip._udp.lab.test.`,
		`_sips._tcp.lab.test. 60 IN SRV 10 0 5061 pbx1.lab.test.`,
		`_sips._tcp.lab.test. 60 IN SRV 20 0 5062 pbx2.lab.test.`,
		`_sip._udp.lab.test. 60 IN SRV 10 0 5060 pbx1.lab.test.`,
		`pbx1.lab.test. 60 IN A 127.0.0.1`,
		`pbx1.lab.test. 60 IN AAAA ::1`,
		`pbx2.lab.test. 60 IN A 127.0.0.2`,
		`srvonly.test. 60 IN A 127.0.0.9`,
		`_sip._tcp.srvonly.test. 60 IN SRV 0 0 5080 pbx1.lab.test.`,
		`_sips._tcp.nossl.test. 60 IN SRV 0 0 0 .`,
	)
	ctx := context.Background()
	cases := []struct {
		name string
		q    sipdns.Query
		want []string // host:port in order
		err  string
	}{
		{"naptr tls", sipdns.Query{Name: "lab.test", Transport: config.TLS, Lookup: config.LookupNAPTR}, []string{"127.0.0.1:5061", "[::1]:5061", "127.0.0.2:5062"}, ""},
		{"naptr udp v6", sipdns.Query{Name: "lab.test", Transport: config.UDP, Lookup: config.LookupNAPTR, Family: config.IPv6}, []string{"[::1]:5060"}, ""},
		{"naptr missing transport", sipdns.Query{Name: "lab.test", Transport: config.TCP, Lookup: config.LookupNAPTR}, nil, "not SIP+D2T"},
		{"naptr falls back to srv", sipdns.Query{Name: "srvonly.test", Transport: config.TCP, Lookup: config.LookupNAPTR, Family: config.IPv4}, []string{"127.0.0.1:5080"}, ""},
		{"srv v4", sipdns.Query{Name: "lab.test", Transport: config.TLS, Lookup: config.LookupSRV, Family: config.IPv4}, []string{"127.0.0.1:5061", "127.0.0.2:5062"}, ""},
		{"srv dot", sipdns.Query{Name: "nossl.test", Transport: config.TLS, Lookup: config.LookupSRV}, nil, "not available"},
		{"srv none", sipdns.Query{Name: "lab.test", Transport: config.TCP, Lookup: config.LookupSRV}, nil, "no records"},
		{"host ip", sipdns.Query{Name: "127.0.0.5", Port: 5090, Transport: config.UDP}, []string{"127.0.0.5:5090"}, ""},
		{"host wrong family", sipdns.Query{Name: "127.0.0.5", Port: 5090, Transport: config.UDP, Family: config.IPv6}, nil, "no usable address"},
	}
	for _, c := range cases {
		c.q.Server = srv
		res, err := sipdns.Resolve(ctx, c.q)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err %v, want %q", c.name, err, c.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v (trace %v)", c.name, err, res.Trace)
			continue
		}
		var got []string
		for _, tg := range res.Targets {
			got = append(got, tg.Addr())
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: got %v, want %v (trace %v)", c.name, got, c.want, res.Trace)
		}
	}
}

func TestSRVWeights(t *testing.T) {
	srv := dnstest.Start(t,
		`_sip._udp.w.test. 60 IN SRV 10 90 5060 a.w.test.`,
		`_sip._udp.w.test. 60 IN SRV 10 10 5060 b.w.test.`,
		`a.w.test. 60 IN A 10.0.0.1`,
		`b.w.test. 60 IN A 10.0.0.2`,
	)
	first := map[string]int{}
	for range 200 {
		res, err := sipdns.Resolve(context.Background(), sipdns.Query{Name: "w.test", Transport: config.UDP, Lookup: config.LookupSRV, Server: srv})
		if err != nil || len(res.Targets) != 2 {
			t.Fatalf("%v %v", err, res)
		}
		first[res.Targets[0].Host]++
	}
	if first["10.0.0.1"] < 140 || first["10.0.0.2"] == 0 {
		t.Fatalf("weights not respected: %v", first)
	}
}
