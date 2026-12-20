package phone

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// Integration tests against the Docker lab (make -C lab up). Run with SVST_LAB=1.

type watched struct {
	*Phone
	mu   sync.Mutex
	last State
	ch   chan struct{}
}

func (w *watched) notify(s State) {
	w.mu.Lock()
	w.last = s
	w.mu.Unlock()
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

func (w *watched) waitFor(t *testing.T, what string, d time.Duration, ok func(State) bool) State {
	t.Helper()
	deadline := time.After(d)
	for {
		w.mu.Lock()
		s := w.last
		w.mu.Unlock()
		if ok(s) {
			return s
		}
		select {
		case <-w.ch:
		case <-time.After(100 * time.Millisecond):
		case <-deadline:
			t.Fatalf("%s: timed out waiting for %s; state: %+v", s.Name, what, s)
		}
	}
}

func labCA(t *testing.T) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "lab", "certs", "ca.crt")
}

func newLabPhone(t *testing.T, idx int, profileID, ext string, auto bool) *watched {
	t.Helper()
	profiles, accounts, passwords, _ := config.LabPresets(envOr("LAB_BIND_IP", "127.0.0.1"))
	var pr config.Profile
	for _, p := range profiles {
		if p.ID == profileID {
			pr = p
		}
	}
	if pr.CAFile != "" {
		pr.CAFile = labCA(t)
	}
	var acc config.Account
	for _, a := range accounts {
		if a.User == ext {
			acc = a
		}
	}
	w := &watched{ch: make(chan struct{}, 1)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("SVST_DEBUG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	w.Phone = New(Settings{
		Slot:    config.PhoneSlot{ID: fmt.Sprint("p", idx), Name: fmt.Sprintf("Phone %d", idx+1), Lines: 2, AutoAnswer: auto},
		Profile: pr, Account: acc, Password: passwords[acc.ID], Index: idx,
	}, w.notify, log)
	t.Cleanup(w.Stop)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, "registered", 15*time.Second, func(s State) bool { return s.Reg == RegRegistered })
	return w
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// hears: our line `on` hears phone idx's beacon from its line `line`.
func hears(on, idx, line int) func(State) bool {
	return func(s State) bool {
		a := s.Lines[on].Audio
		// Status "tone": the beacon is heard now (HearIndex keeps the last one decoded).
		return s.Lines[on].Status == LineConnected && a != nil && a.Status == "tone" && a.HearIndex == idx && a.HearLine == line && !a.HearOwn
	}
}

// gotDTMF reports which method delivered digits last ("" if none yet).
func gotDTMF(d DTMF, digits string) string {
	switch {
	case strings.HasSuffix(d.RFC4733, digits):
		return "rfc4733"
	case strings.HasSuffix(d.Inband, digits):
		return "inband"
	case strings.HasSuffix(d.Info, digits):
		return "info"
	}
	return ""
}

func TestLabCalls(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	cases := []struct {
		name           string
		aProfile, aExt string
		bProfile, bExt string
	}{
		{"ast udp", "lab-ast-udp", "1001", "lab-ast-udp", "1002"},
		{"ast tls srtp", "lab-ast-tls", "2001", "lab-ast-tls", "2002"},
		{"ast wss webrtc", "lab-ast-wss", "3001", "lab-ast-wss", "3005"},
		{"ast webrtc>udp", "lab-ast-wss", "3002", "lab-ast-udp", "1003"},
		{"fs udp", "lab-fs-udp", "1001", "lab-fs-udp", "1002"},
		{"fs tls srtp", "lab-fs-tls", "2001", "lab-fs-tls", "2002"},
		{"fs wss webrtc", "lab-fs-wss", "3001", "lab-fs-wss", "3005"},
		{"fs webrtc>udp", "lab-fs-wss", "3002", "lab-fs-udp", "1003"},
	}
	for _, c := range cases {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			a := newLabPhone(t, 0, c.aProfile, c.aExt, false)
			b := newLabPhone(t, 1, c.bProfile, c.bExt, false)

			// A calls from line 2, so the beacon's line ID is exercised too.
			const al = 1
			if _, err := a.Dial(al, c.bExt); err != nil {
				t.Fatal(err)
			}
			b.waitFor(t, "ringing", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineRinging })
			if err := b.Answer(0); err != nil {
				t.Fatal(err)
			}
			sa := a.waitFor(t, "A hears B L1", 10*time.Second, hears(al, 1, 0))
			sb := b.waitFor(t, "B hears A L2", 10*time.Second, hears(0, 0, al))
			t.Logf("A: %s %s %.0f dB | B: %s %s %.0f dB", sa.Lines[al].Audio.Codec, sa.Lines[al].Audio.Media, sa.Lines[al].Audio.LevelDB,
				sb.Lines[0].Audio.Codec, sb.Lines[0].Audio.Media, sb.Lines[0].Audio.LevelDB)
			webrtc := sa.Lines[al].Audio.Media == "dtls-srtp"

			// DTMF by each method; the PBX may convert between them, so log how it arrived.
			// Stock FreeSWITCH answers DTMF INFO with 200 and drops it ("channel was not
			// configured to use INFO DTMF"); Asterisk relays it as RFC 4733.
			infoRelayed := strings.HasPrefix(c.name, "ast")
			for _, d := range []struct {
				how    config.DTMFMode
				digits string
			}{{config.DTMFRFC4733, "159#"}, {config.DTMFInfo, "26*"}, {config.DTMFInband, "3704"}} {
				if err := a.SendDTMF(al, d.digits, d.how); err != nil {
					t.Fatalf("%s: %v", d.how, err)
				}
				if d.how == config.DTMFInfo && !infoRelayed {
					time.Sleep(2 * time.Second)
					if got := gotDTMF(b.State().Lines[0].DTMF, d.digits); got != "" {
						t.Fatalf("FreeSWITCH relayed INFO DTMF as %s: the lab config changed?", got)
					}
					t.Logf("DTMF sent as info: not relayed (expected on stock FreeSWITCH)")
					continue
				}
				s := b.waitFor(t, fmt.Sprintf("DTMF %s via %s", d.digits, d.how), 10*time.Second, func(s State) bool { return gotDTMF(s.Lines[0].DTMF, d.digits) != "" })
				t.Logf("DTMF sent as %s, received as %s", d.how, gotDTMF(s.Lines[0].DTMF, d.digits))
				// Let the last digit's trailing RFC 4733 end packets pass: Asterisk replays an
				// end packet that arrives just after it switches from direct RTP bridging to
				// injecting INFO digits, which shows up as a duplicated digit.
				time.Sleep(500 * time.Millisecond)
			}
			if s := a.State(); s.Lines[al].DTMF.Sent != "159#26*3704" {
				t.Fatalf("sent DTMF %q", s.Lines[al].DTMF.Sent)
			}

			// RTCP: we must send reports (every 5 s); the far end's are logged.
			sa = a.waitFor(t, "RTCP sent", 12*time.Second, func(s State) bool { q := s.Lines[al].Quality; return q != nil && q.RTCPSent > 0 })
			q := sa.Lines[al].Quality
			t.Logf("quality: local %s remote %s rx loss %.1f%% jitter %.1f ms MOS %.2f | rtcp from far end %d, tx loss %.1f%% MOS %.2f, rtt %.1f ms",
				q.Local, q.Remote, q.RxLossPct, q.RxJitterMS, q.RxMOS, q.RTCPRecv, q.TxLossPct, q.TxMOS, q.RTTMS)
			if q.RxMOS < 4 || q.Local == "" || q.Remote == "" {
				t.Fatalf("bad quality %+v", q)
			}
			tm := sa.Lines[al].Timing
			t.Logf("timing: reg %d ms, ring %d ms, answer %d ms, first RTP %d ms, tone %d ms", sa.RegTimeMS, tm.RingMS, tm.AnswerMS, tm.FirstRTPMS, tm.ToneMS)
			// RingMS may stay 0: FreeSWITCH sends no 180 when the callee answers at once.
			if sa.RegTimeMS <= 0 || tm.AnswerMS <= 0 || tm.AnswerMS < tm.RingMS || tm.FirstRTPMS <= 0 || tm.ToneMS <= 0 {
				for _, m := range a.SIPLog().Since(0, sa.Lines[al].CallID) {
					t.Logf("  %d %s %s", m.Time%10_000_000, m.Dir, m.Summary)
				}
				t.Fatalf("missing timing %+v", tm)
			}

			if webrtc {
				if err := a.Hold(al, true); err != ErrHoldWebRTC {
					t.Fatalf("WebRTC hold: want ErrHoldWebRTC, got %v", err)
				}
			} else {
				if err := a.Hold(al, true); err != nil {
					t.Fatal(err)
				}
				a.waitFor(t, "held", 5*time.Second, func(s State) bool { return s.Lines[al].Status == LineHeld })
				if err := a.Hold(al, false); err != nil {
					t.Fatal(err)
				}
			}
			a.waitFor(t, "A hears B after resume", 10*time.Second, hears(al, 1, 0))
			b.waitFor(t, "B hears A after resume", 10*time.Second, hears(0, 0, al))

			if err := b.Hangup(0); err != nil {
				t.Fatal(err)
			}
			a.waitFor(t, "A idle", 10*time.Second, func(s State) bool { return s.Lines[al].Status == LineIdle && s.Lines[al].Last == "remote hung up" })
			sb = b.waitFor(t, "B idle", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineIdle })
			if sb.Lines[0].Timing.ByeMS <= 0 || sb.Lines[0].Timing.ToneMS <= 0 {
				t.Fatalf("B timing after hang-up: %+v", sb.Lines[0].Timing)
			}

			// SIP log: both legs, attributed to the right phone.
			checkLog(t, a.Phone, sa.Lines[al].CallID, "out", "INVITE")
			checkLog(t, b.Phone, sb.Lines[0].CallID, "in", "INVITE")
			checkLog(t, b.Phone, sb.Lines[0].CallID, "out", "BYE")
		})
	}
}

func checkLog(t *testing.T, p *Phone, callID, dir, method string) {
	t.Helper()
	if callID == "" {
		t.Fatal("no Call-ID on the line")
	}
	for _, m := range p.SIPLog().Since(0, callID) {
		if m.Dir == dir && m.Method == method && m.Status == 0 {
			return
		}
	}
	t.Fatalf("%s: no %s %s in the SIP log for %s (%d messages total)", p.State().Name, dir, method, callID, len(p.SIPLog().Since(0, "")))
}

func TestLabRegisterFailure(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	profiles, accounts, _, _ := config.LabPresets(envOr("LAB_BIND_IP", "127.0.0.1"))
	w := &watched{ch: make(chan struct{}, 1)}
	w.Phone = New(Settings{Slot: config.PhoneSlot{ID: "x", Name: "Bad", Lines: 1}, Profile: profiles[0], Account: accounts[0], Password: "wrong"}, w.notify, nil)
	t.Cleanup(w.Stop)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	s := w.waitFor(t, "failed", 15*time.Second, func(s State) bool { return s.Reg == RegFailed })
	t.Logf("reg failed: %d %s", s.RegCode, s.RegReason)
	if s.RegCode != 401 && s.RegCode != 403 {
		t.Fatalf("want 401/403, got %d %q", s.RegCode, s.RegReason)
	}
}
