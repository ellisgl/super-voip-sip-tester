package phone

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/sipdns/dnstest"
)

// Phase 3 lab tests: routing (DNS, proxy, IPv6, client certificates) and call features.

func labProfile(t *testing.T, id string) config.Profile {
	t.Helper()
	profiles, _, _, _ := config.LabPresets(envOr("LAB_BIND_IP", "127.0.0.1"))
	for _, p := range profiles {
		if p.ID == id {
			if p.CAFile != "" {
				p.CAFile = labCA(t)
			}
			return p
		}
	}
	t.Fatalf("no lab profile %s", id)
	return config.Profile{}
}

func labAccount(ext string) (config.Account, string) {
	_, accounts, passwords, _ := config.LabPresets("")
	for _, a := range accounts {
		if a.User == ext {
			return a, passwords[a.ID]
		}
	}
	return config.Account{}, ""
}

// startPhone starts a phone with an explicit profile and waits for registration
// (unless wantReg is false).
func startPhone(t *testing.T, idx int, pr config.Profile, ext string, slot config.PhoneSlot, wantReg bool) *watched {
	t.Helper()
	acc, pw := labAccount(ext)
	slot.ID, slot.Name, slot.Lines = fmt.Sprint("p", idx), fmt.Sprintf("Phone %d", idx+1), 2
	w := &watched{ch: make(chan struct{}, 1)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("SVST_DEBUG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	w.Phone = New(Settings{Slot: slot, Profile: pr, Account: acc, Password: pw, Index: idx}, w.notify, log)
	t.Cleanup(w.Stop)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	if wantReg {
		w.waitFor(t, "registered", 15*time.Second, func(s State) bool { return s.Reg == RegRegistered })
	}
	return w
}

// talk has a call b on its line 0, answered automatically, and checks two-way audio.
func talk(t *testing.T, a, b *watched, bExt string) {
	t.Helper()
	if _, err := a.Dial(0, bExt); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "A hears B", 15*time.Second, hears(0, b.State().Index, 0))
	b.waitFor(t, "B hears A", 10*time.Second, hears(0, a.State().Index, 0))
}

func hangupAll(t *testing.T, ws ...*watched) {
	t.Helper()
	for _, w := range ws {
		for i := range w.State().Lines {
			_ = w.Hangup(i)
		}
	}
	for _, w := range ws {
		w.waitFor(t, "idle", 10*time.Second, func(s State) bool {
			for _, l := range s.Lines {
				if l.Status != LineIdle {
					return false
				}
			}
			return true
		})
	}
}

func certPath(t *testing.T, name string) string {
	return filepath.Join(filepath.Dir(labCA(t)), name)
}

func TestLabRouting(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	dns := dnstest.Start(t,
		// Asterisk: NAPTR -> SRV -> A for TLS; the certificate is for pbx.lab.local.
		`pbx.lab.local. 60 IN NAPTR 10 50 "s" "SIPS+D2T" "" _sips._tcp.pbx.lab.local.`,
		`pbx.lab.local. 60 IN NAPTR 20 50 "s" "SIP+D2U" "" _sip._udp.pbx.lab.local.`,
		`_sips._tcp.pbx.lab.local. 60 IN SRV 10 0 5061 ast.lab.local.`,
		`_sip._udp.pbx.lab.local. 60 IN SRV 10 0 5060 ast.lab.local.`,
		`ast.lab.local. 60 IN A 127.0.0.1`,
		// FreeSWITCH: SRV only, with a dead first target to exercise failover.
		`_sip._udp.fs.lab.test. 60 IN SRV 10 0 5090 dead.lab.test.`,
		`_sip._udp.fs.lab.test. 60 IN SRV 20 0 5090 fs.lab.test.`,
		`dead.lab.test. 60 IN A 127.0.0.66`,
		`fs.lab.test. 60 IN A 127.0.0.1`,
	)
	mtls := labProfile(t, "lab-ast-tls")
	mtls.Port, mtls.Media = 5063, config.MediaRTP
	mtls.ClientCert, mtls.ClientKey = certPath(t, "client.crt"), certPath(t, "client.key")

	cases := []struct {
		name     string
		edit     func(p *config.Profile)
		base     string
		aExt     string
		bExt     string
		wantMode string
	}{
		{"ast naptr tls", func(p *config.Profile) {
			p.Server, p.Port, p.Lookup, p.DNSServer = "pbx.lab.local", 0, config.LookupNAPTR, dns
		}, "lab-ast-tls", "2001", "2002", "dns"},
		{"fs srv failover", func(p *config.Profile) {
			p.Server, p.Port, p.Lookup, p.DNSServer = "fs.lab.test", 0, config.LookupSRV, dns
		}, "lab-fs-udp", "1001", "1002", "dns"},
		{"ast outbound proxy", func(p *config.Profile) {
			p.Server, p.Port, p.Proxy = "pbx.lab.local", 0, "127.0.0.1:5060"
		}, "lab-ast-udp", "1003", "1004", "proxy"},
		{"ast ipv6 udp", func(p *config.Profile) { p.Server, p.IPFamily = "::1", config.IPv6 }, "lab-ast-udp", "1005", "1006", "direct"},
		// FreeSWITCH 1.11.5 registers IPv6 phones but answers an IPv6 caller with "500 Cannot Get
		// IP Address for Session Description" (lab/README.md), so only registration is checked.
		{"fs ipv6 tcp", func(p *config.Profile) { p.Server, p.IPFamily = "::1", config.IPv6 }, "lab-fs-tcp", "1007", "1008", "register"},
		{"ast client cert", func(p *config.Profile) { *p = mtls }, "lab-ast-tls", "1007", "1008", "direct"},
	}
	for _, c := range cases {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			pr := labProfile(t, c.base)
			c.edit(&pr)
			if err := pr.Validate(); err != nil {
				t.Fatal(err)
			}
			if c.name == "fs srv failover" {
				// The dead target times out first (10 s), then the phone moves on.
				a := startPhone(t, 0, pr, c.aExt, config.PhoneSlot{}, false)
				s := a.waitFor(t, "registered via the second SRV target", 45*time.Second, func(s State) bool { return s.Reg == RegRegistered })
				t.Logf("route %+v", s.Route)
				if s.Route == nil || s.Route.Using != "127.0.0.1:5090" || len(s.Route.Targets) != 2 {
					t.Fatalf("route %+v", s.Route)
				}
				b := startPhone(t, 1, pr, c.bExt, config.PhoneSlot{AutoAnswer: true}, false)
				b.waitFor(t, "B registered", 45*time.Second, func(s State) bool { return s.Reg == RegRegistered })
				talk(t, a, b, c.bExt)
				hangupAll(t, a, b)
				return
			}
			a := startPhone(t, 0, pr, c.aExt, config.PhoneSlot{}, true)
			b := startPhone(t, 1, pr, c.bExt, config.PhoneSlot{AutoAnswer: true}, true)
			s := a.State()
			t.Logf("route %+v, local %s", s.Route, s.LocalAddr)
			if c.wantMode == "register" {
				if s.Route == nil || s.Route.Using != "[::1]:5090" || s.Identity != "1007@[::1]" {
					t.Fatalf("route %+v identity %s", s.Route, s.Identity)
				}
				return
			}
			if s.Route == nil || s.Route.Mode != c.wantMode {
				t.Fatalf("route %+v, want mode %s", s.Route, c.wantMode)
			}
			talk(t, a, b, c.bExt)
			hangupAll(t, a, b)
		})
	}

	t.Run("ast_client_cert_required", func(t *testing.T) {
		pr := mtls
		pr.ClientCert, pr.ClientKey = "", ""
		w := startPhone(t, 0, pr, "1007", config.PhoneSlot{}, false)
		s := w.waitFor(t, "registration fails without a client certificate", 15*time.Second, func(s State) bool { return s.Reg == RegFailed })
		t.Logf("without client cert: %d %s", s.RegCode, s.RegReason)
	})
}

func TestLabCallFeatures(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	for _, pbx := range []string{"ast", "fs"} {
		t.Run(pbx, func(t *testing.T) {
			pr := labProfile(t, "lab-"+pbx+"-udp")
			a := startPhone(t, 0, pr, "1001", config.PhoneSlot{}, true)
			b := startPhone(t, 1, pr, "1002", config.PhoneSlot{AutoAnswer: true, EarlyMedia: true}, true)
			c := startPhone(t, 2, pr, "1003", config.PhoneSlot{AutoAnswer: true}, true)

			// Early media: B answers with 183 + audio and only answers 3 s later.
			if _, err := a.Dial(0, "1002"); err != nil {
				t.Fatal(err)
			}
			s := a.waitFor(t, "A hears B's early media", 10*time.Second, func(s State) bool {
				l := s.Lines[0]
				return l.Status == LineRingback && l.Early && l.Audio != nil && l.Audio.HearIndex == 1
			})
			t.Logf("early media: %s, beacon after %d ms", s.Lines[0].Audio.Codec, s.Lines[0].Timing.ToneMS)
			b.waitFor(t, "B ringing with early media", 5*time.Second, func(s State) bool { return s.Lines[0].Status == LineRinging && s.Lines[0].Early })
			a.waitFor(t, "A connected after early media", 10*time.Second, hears(0, 1, 0))
			b.waitFor(t, "B hears A", 10*time.Second, hears(0, 0, 0))
			if st := a.State(); st.Lines[0].Early {
				t.Fatal("still marked early after the answer")
			}

			// Codec changes by re-INVITE, from A. FreeSWITCH breaks the bridged leg's audio
			// when a second re-INVITE changes the sample rate (lab/README.md), so it only
			// switches between 8 kHz codecs here.
			codecs := []string{"pcmu", "g722"}
			if pbx == "fs" {
				codecs = []string{"pcmu", "pcma"}
			}
			for _, codec := range codecs {
				if err := a.Reinvite(0, codec); err != nil {
					t.Fatalf("re-INVITE %s: %v", codec, err)
				}
				s = a.waitFor(t, "A on "+codec, 5*time.Second, func(s State) bool { return s.Lines[0].Audio != nil && s.Lines[0].Audio.Codec == codec })
				a.waitFor(t, "A hears B after re-INVITE", 10*time.Second, hears(0, 1, 0))
				b.waitFor(t, "B hears A after re-INVITE", 10*time.Second, hears(0, 0, 0))
				t.Logf("re-INVITE to %s: A %s, B %s", codec, s.Lines[0].Audio.Codec, b.State().Lines[0].Audio.Codec)
			}
			// A refresh re-INVITE keeps everything as it is.
			if err := a.Reinvite(0, ""); err != nil {
				t.Fatal(err)
			}
			a.waitFor(t, "A hears B after refresh", 10*time.Second, hears(0, 1, 0))

			// Blind transfer: A sends B to C.
			if err := a.Transfer(0, "1003"); err != nil {
				t.Fatal(err)
			}
			b.waitFor(t, "B hears C", 20*time.Second, hears(0, 2, 0))
			c.waitFor(t, "C hears B", 10*time.Second, hears(0, 1, 0))
			sa := a.waitFor(t, "A done", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineIdle })
			t.Logf("blind transfer: A %q / %q", sa.Lines[0].Last, sa.Lines[0].Transfer)
			hangupAll(t, a, b, c)

			// Attended transfer: A talks to B (L1, held) and C (L2), then joins them.
			b.SetEarlyMedia(false)
			talk(t, a, b, "1002")
			if err := a.Hold(0, true); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Dial(1, "1003"); err != nil {
				t.Fatal(err)
			}
			a.waitFor(t, "A L2 hears C", 15*time.Second, hears(1, 2, 0))
			if err := a.AttendedTransfer(0, 1); err != nil {
				t.Fatal(err)
			}
			b.waitFor(t, "B hears C after attended transfer", 20*time.Second, hears(0, 2, 0))
			c.waitFor(t, "C hears B after attended transfer", 10*time.Second, hears(0, 1, 0))
			sa = a.waitFor(t, "A lines done", 10*time.Second, func(s State) bool {
				return s.Lines[0].Status == LineIdle && s.Lines[1].Status == LineIdle
			})
			t.Logf("attended transfer: A L1 %q, L2 %q", sa.Lines[0].Last, sa.Lines[1].Last)
			hangupAll(t, a, b, c)
		})
	}
}

// TestLabSessionTimer takes ~50 s: the shortest allowed interval is 90 s, refreshed at 45 s.
func TestLabSessionTimer(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	for i, pbx := range []string{"ast", "fs"} {
		t.Run(pbx, func(t *testing.T) {
			t.Parallel()
			pr := labProfile(t, "lab-"+pbx+"-udp")
			pr.SessionTimer = config.MinSessionTimer
			a := startPhone(t, 0, pr, fmt.Sprint(1004+2*i), config.PhoneSlot{}, true)
			b := startPhone(t, 1, pr, fmt.Sprint(1005+2*i), config.PhoneSlot{AutoAnswer: true}, true)
			talk(t, a, b, fmt.Sprint(1005+2*i))
			s := a.State()
			t.Logf("timer: %+v", s.Lines[0].Timer)
			if tm := s.Lines[0].Timer; tm == nil || tm.Expires < config.MinSessionTimer || tm.Error != "" {
				t.Fatalf("no session timer: %+v", tm)
			}
			s = a.waitFor(t, "a refresh", 60*time.Second, func(s State) bool { tm := s.Lines[0].Timer; return tm != nil && tm.Refreshes > 0 })
			t.Logf("after refresh: %+v; B: %+v", s.Lines[0].Timer, b.State().Lines[0].Timer)
			if tm := s.Lines[0].Timer; tm.Error != "" {
				t.Fatalf("refresh: %+v", tm)
			}
			a.waitFor(t, "A hears B after refresh", 10*time.Second, hears(0, 1, 0))
			hangupAll(t, a, b)
		})
	}
}

// TestLabReferReceived: a PBX handles REFER itself, so a bare SIP peer (diago) calls B
// directly and asks it to call C through Asterisk. B must place that call on a free line.
func TestLabReferReceived(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	pr := labProfile(t, "lab-ast-udp")
	b := startPhone(t, 1, pr, "1002", config.PhoneSlot{AutoAnswer: true}, true)
	c := startPhone(t, 2, pr, "1003", config.PhoneSlot{AutoAnswer: true}, true)

	// B's own UDP address, from the Contact of its REGISTER.
	var contact sip.Uri
	for _, m := range b.SIPLog().Since(0, "") {
		if m.Dir == "out" && m.Method == "REGISTER" {
			req, err := sip.ParseMessage([]byte(m.Raw))
			if err != nil {
				t.Fatal(err)
			}
			contact = req.(*sip.Request).Contact().Address
			break
		}
	}
	if contact.Port == 0 {
		t.Fatal("no Contact in B's REGISTER")
	}

	ua, err := sipgo.NewUA(sipgo.WithUserAgent("peer"))
	if err != nil {
		t.Fatal(err)
	}
	defer ua.Close()
	dg := diago.NewDiago(ua, diago.WithTransport(diago.Transport{Transport: "udp", BindHost: "127.0.0.1"}))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := dg.ServeBackground(ctx, func(*diago.DialogServerSession) {}); err != nil {
		t.Fatal(err)
	}
	contact.UriParams = sip.NewParams()
	d, _, err := dg.Invite(ctx, contact, diago.InviteOptions{})
	if err != nil {
		t.Fatalf("peer call to B: %v", err)
	}
	defer d.Close()
	b.waitFor(t, "B in the peer's call", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineConnected })

	notified := make(chan int, 8)
	referTo := sip.Uri{Scheme: "sip", User: "1003", Host: "127.0.0.1", Port: 5060}
	if err := d.ReferOptions(ctx, referTo, diago.ReferClientOptions{OnNotify: func(code int) { notified <- code }}); err != nil {
		t.Fatalf("REFER: %v", err)
	}
	b.waitFor(t, "B L2 hears C", 15*time.Second, hears(1, 2, 0))
	c.waitFor(t, "C hears B L2", 10*time.Second, hears(0, 1, 1))
	for code := range notified {
		if code >= 200 {
			t.Logf("NOTIFY %d", code)
			if code >= 300 {
				t.Fatalf("NOTIFY %d", code)
			}
			break
		}
	}
	_ = d.Hangup(ctx)
	hangupAll(t, b, c)
}
