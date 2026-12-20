package phone

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/EllisGL/super-voip-sip-tester/internal/pbxapi"
)

// Phase 6 lab tests: emulated phone models against both PBXs (make -C lab up; SVST_LAB=1).

func newEmuPhone(t *testing.T, idx int, profileID, ext, model string, keys []config.Key, edit func(*Settings)) *watched {
	t.Helper()
	profiles, accounts, passwords, _ := config.LabPresets(envOr("LAB_BIND_IP", "127.0.0.1"))
	var s Settings
	for _, p := range profiles {
		if p.ID == profileID {
			s.Profile = p
		}
	}
	for _, a := range accounts {
		if a.User == ext {
			s.Account, s.Password = a, passwords[a.ID]
		}
	}
	mdl, ok := models.Get(model)
	if !ok {
		t.Fatalf("no model %s", model)
	}
	s.Slot = config.PhoneSlot{ID: fmt.Sprint("e", idx), Name: fmt.Sprintf("Emu %d", idx+1), Lines: 2, Model: model,
		MAC: mdl.GenerateMAC(fmt.Sprint("lab6-", idx, ext))}
	s.Model, s.Keys, s.Index = mdl, keys, idx
	if edit != nil {
		edit(&s)
	}
	w := &watched{ch: make(chan struct{}, 1)}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("SVST_DEBUG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	w.Phone = New(s, w.notify, log)
	t.Cleanup(w.Stop)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	w.waitFor(t, "registered", 15*time.Second, func(s State) bool { return s.Reg == RegRegistered })
	return w
}

// labExec runs a command in a lab container (svst-asterisk, svst-freeswitch).
func labExec(t *testing.T, container string, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", append([]string{"exec", container}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker exec %s %v: %v\n%s", container, args, err, out)
	}
	return string(out)
}

func keyLamp(s State, module, index int) KeyState {
	if s.Emulation == nil {
		return KeyState{}
	}
	for _, k := range s.Emulation.Keys {
		if k.Module == module && k.Index == index {
			return k
		}
	}
	return KeyState{}
}

func lampIs(module, index int, l Lamp) func(State) bool {
	return func(s State) bool { return keyLamp(s, module, index).Lamp == l }
}

type pbxCase struct {
	name, profile, container string
}

var pbxCases = []pbxCase{
	{"asterisk", "lab-ast-udp", "svst-asterisk"},
	{"freeswitch", "lab-fs-udp", "svst-freeswitch"},
}

// sendCheckSync makes the PBX send a check-sync NOTIFY to ext, registered with User-Agent ua.
func sendCheckSync(t *testing.T, c pbxCase, ext, notify, ua string) {
	t.Helper()
	switch c.name {
	case "asterisk":
		labExec(t, c.container, "asterisk", "-rx", fmt.Sprintf("pjsip send notify %s endpoint %s", notify, ext))
	default:
		// FreeSWITCH writes registrations asynchronously, and check_sync needs this phone's:
		// wait for it (by User-Agent: an earlier phone's registration of ext may still be listed).
		host := envOr("LAB_BIND_IP", "127.0.0.1")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		esl, err := pbxapi.Dial(ctx, pbxapi.Config{Kind: pbxapi.ESL, Host: host, Password: "ClueCon"})
		if err != nil {
			t.Fatalf("event socket: %v", err)
		}
		defer esl.Close()
		last := ""
		for {
			r, err := esl.Command(ctx, "sofia status profile internal reg "+ext)
			if err != nil {
				t.Fatalf("%s (%s) is not registered on FreeSWITCH: %v\n%s", ext, ua, err, last)
			}
			last = r.Text
			if strings.Contains(r.Text, ext+"@") && strings.Contains(r.Text, ua) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if r, err := esl.Command(ctx, fmt.Sprintf("sofia profile internal check_sync %s@%s", ext, host)); err != nil || !r.OK {
			t.Fatalf("check_sync: %v %s", err, r.Text)
		}
	}
}

// fsEvent sends an event through FreeSWITCH's event socket (lab password ClueCon).
func fsEvent(t *testing.T, name string, headers ...string) {
	t.Helper()
	host := os.Getenv("LAB_BIND_IP")
	if host == "" {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := pbxapi.Dial(ctx, pbxapi.Config{Kind: pbxapi.ESL, Host: host, Password: "ClueCon"})
	if err != nil {
		t.Fatalf("event socket: %v", err)
	}
	defer c.Close()
	r, err := c.Command(ctx, "/sendevent "+name+"\n"+strings.Join(headers, "\n"))
	if err != nil || !r.OK {
		t.Fatalf("sendevent: %v %s", err, r.Text)
	}
}

func TestLabEmulated(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	for _, c := range pbxCases {
		t.Run(c.name, func(t *testing.T) {
			t.Run("identity and check-sync", func(t *testing.T) {
				y := newEmuPhone(t, 0, c.profile, "1005", "yealink-t28p", nil, nil)
				ua := y.State().Emulation.UserAgent
				var shown string
				if c.name == "asterisk" {
					// The contact's details carry the User-Agent: "pjsip show contact 1005/sip:...".
					for _, ln := range strings.Split(labExec(t, c.container, "asterisk", "-rx", "pjsip show contacts"), "\n") {
						f := strings.Fields(ln)
						if len(f) > 1 && f[0] == "Contact:" && strings.HasPrefix(f[1], "1005/") {
							shown += labExec(t, c.container, "asterisk", "-rx", "pjsip show contact "+f[1])
						}
					}
				} else {
					shown = labExec(t, c.container, "fs_cli", "-x", "sofia status profile internal reg 1005")
				}
				if !strings.Contains(shown, "Yealink SIP-T28P") {
					t.Errorf("PBX does not show the User-Agent %q:\n%s", ua, shown)
				}
				sendCheckSync(t, c, "1005", "yealink-check-cfg", ua)
				s := y.waitFor(t, "check-sync", 10*time.Second, func(s State) bool {
					return s.Emulation.CheckSync != nil && s.Emulation.CheckSync.Count == 1
				})
				// Asterisk's yealink-check-cfg says reboot=false; FreeSWITCH's check_sync
				// always asks for a reboot (Event: check-sync;reboot=true).
				want := map[string]string{"asterisk": "re-register", "freeswitch": "reboot"}[c.name]
				if s.Emulation.CheckSync.Action != want {
					t.Errorf("action %q, want %s (event %q)", s.Emulation.CheckSync.Action, want, s.Emulation.CheckSync.Event)
				}
				y.waitFor(t, "registered again", 15*time.Second, func(s State) bool { return s.Reg == RegRegistered })
			})

			t.Run("check-sync reboot", func(t *testing.T) {
				// On FreeSWITCH, its own extension: an earlier phone's registration of 1005 can
				// outlive it there, and check_sync would go to that contact.
				ext := map[string]string{"asterisk": "1005", "freeswitch": "2005"}[c.name]
				p := newEmuPhone(t, 0, c.profile, ext, "cisco-7960", nil, nil)
				sendCheckSync(t, c, ext, "cisco-check-cfg", p.State().Emulation.UserAgent)
				s := p.waitFor(t, "check-sync", 10*time.Second, func(s State) bool {
					return s.Emulation.CheckSync != nil && s.Emulation.CheckSync.Count == 1
				})
				if s.Emulation.CheckSync.Action != "reboot" {
					t.Errorf("action %q, want reboot", s.Emulation.CheckSync.Action)
				}
				time.Sleep(300 * time.Millisecond)
				p.waitFor(t, "registered after the reboot", 15*time.Second, func(s State) bool { return s.Reg == RegRegistered })
			})

			t.Run("BLF and presence", func(t *testing.T) {
				keys := []config.Key{
					{Index: 7, Kind: config.KeyBLF, Value: "1006"},
					{Index: 8, Kind: config.KeyPresence, Value: "1006"},
				}
				mon := newEmuPhone(t, 0, c.profile, "1005", "yealink-t28p", keys, nil)
				callee := newLabPhone(t, 1, c.profile, "1006", false)
				caller := newLabPhone(t, 2, c.profile, "1007", false)
				mon.waitFor(t, "BLF idle", 10*time.Second, lampIs(0, 7, LampIdle))
				if _, err := caller.Dial(0, "1006"); err != nil {
					t.Fatal(err)
				}
				callee.waitFor(t, "ringing", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineRinging })
				mon.waitFor(t, "BLF ringing", 10*time.Second, lampIs(0, 7, LampRinging))
				if err := callee.Answer(0); err != nil {
					t.Fatal(err)
				}
				mon.waitFor(t, "BLF busy", 10*time.Second, lampIs(0, 7, LampBusy))
				mon.waitFor(t, "presence busy", 10*time.Second, lampIs(0, 8, LampBusy))
				caller.waitFor(t, "caller connected", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineConnected })
				_ = caller.Hangup(0)
				mon.waitFor(t, "BLF idle again", 10*time.Second, lampIs(0, 7, LampIdle))
				s := mon.State()
				for _, sub := range s.Emulation.Subs {
					if sub.Status != "active" || sub.Notifies == 0 {
						t.Errorf("subscription %+v", sub)
					}
				}
			})

			t.Run("intercom auto-answer", func(t *testing.T) {
				callee := newEmuPhone(t, 0, c.profile, "1005", "yealink-t28p", nil, nil)
				caller := newLabPhone(t, 1, c.profile, "1006", false)
				if _, err := caller.Dial(0, "81005"); err != nil {
					t.Fatal(err)
				}
				s := callee.waitFor(t, "intercom answered", 15*time.Second, func(s State) bool {
					return s.Lines[0].Status == LineConnected
				})
				if !s.Lines[0].Intercom {
					t.Error("line not marked as intercom")
				}
				caller.waitFor(t, "caller hears the emulated phone", 10*time.Second, hears(0, 0, 0))
				_ = caller.Hangup(0)
				// A model without auto-answer (Polycom without "Ring Answer"... has it; the
				// Cisco 7960 has none) just rings.
				callee.Stop()
				cisco := newEmuPhone(t, 2, c.profile, "1005", "cisco-7960", nil, nil)
				caller.waitFor(t, "caller idle", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineIdle })
				if _, err := caller.Dial(0, "81005"); err != nil {
					t.Fatal(err)
				}
				cisco.waitFor(t, "cisco rings", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineRinging })
				time.Sleep(time.Second)
				if st := cisco.State().Lines[0].Status; st != LineRinging {
					t.Errorf("cisco line %s, want ringing (no auto-answer)", st)
				}
				_ = caller.Hangup(0)
			})

			t.Run("MWI", func(t *testing.T) {
				p := newEmuPhone(t, 0, c.profile, "1005", "yealink-t28p", []config.Key{{Index: 7, Kind: config.KeyVoicemail, Value: "9195"}}, nil)
				p.waitFor(t, "MWI subscription", 10*time.Second, func(s State) bool {
					return len(s.Emulation.Subs) == 1 && s.Emulation.Subs[0].Status == "active"
				})
				if c.name == "asterisk" {
					// Leave a message in our own box.
					if _, err := p.Dial(1, "9195"); err != nil {
						t.Fatal(err)
					}
					p.waitFor(t, "voicemail answered", 10*time.Second, func(s State) bool { return s.Lines[1].Status == LineConnected })
					time.Sleep(2 * time.Second)
					_ = p.Hangup(1)
				} else {
					fsEvent(t, "MESSAGE_WAITING", "MWI-Messages-Waiting: yes",
						"MWI-Message-Account: sip:1005@"+envOr("LAB_BIND_IP", "127.0.0.1"), "MWI-Voice-Message: 2/1 (0/0)")
				}
				s := p.waitFor(t, "message waiting", 15*time.Second, lampIs(0, 7, LampOn))
				if s.Emulation.MWI == nil || s.Emulation.MWI.New < 1 {
					t.Errorf("MWI %+v", s.Emulation.MWI)
				}
			})

			t.Run("DND", func(t *testing.T) {
				p := newEmuPhone(t, 0, c.profile, "1005", "yealink-t28p", []config.Key{{Index: 7, Kind: config.KeyDND}}, nil)
				caller := newLabPhone(t, 1, c.profile, "1006", false)
				if _, err := p.PressKey(0, 7); err != nil {
					t.Fatal(err)
				}
				p.waitFor(t, "DND lamp", 5*time.Second, lampIs(0, 7, LampOn))
				if _, err := caller.Dial(0, "1005"); err != nil {
					t.Fatal(err)
				}
				s := caller.waitFor(t, "call refused", 15*time.Second, func(s State) bool {
					return s.Lines[0].Status == LineIdle && s.Lines[0].Last != ""
				})
				if p.State().Lines[0].Status != LineIdle {
					t.Error("DND phone rang")
				}
				t.Logf("caller: %s", s.Lines[0].Last)
			})
		})
	}

	t.Run("asterisk BLF list and pickup", func(t *testing.T) {
		keys := []config.Key{
			{Index: 7, Kind: config.KeyBLF, Value: "1006", Pickup: "**"},
			{Index: 8, Kind: config.KeyBLF, Value: "1007"},
		}
		mon := newEmuPhone(t, 0, "lab-ast-udp", "1005", "yealink-t28p", keys, func(s *Settings) { s.Slot.BLFList = "blf-list" })
		callee := newLabPhone(t, 1, "lab-ast-udp", "1006", false)
		caller := newLabPhone(t, 2, "lab-ast-udp", "1007", false)
		mon.waitFor(t, "list lamps idle", 10*time.Second, func(s State) bool {
			return keyLamp(s, 0, 7).Lamp == LampIdle && keyLamp(s, 0, 8).Lamp == LampIdle
		})
		if n := len(mon.State().Emulation.Subs); n != 1 {
			t.Errorf("%d subscriptions, want 1 (the list)", n)
		}
		if _, err := caller.Dial(0, "1006"); err != nil {
			t.Fatal(err)
		}
		callee.waitFor(t, "ringing", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineRinging })
		mon.waitFor(t, "1006 ringing, 1007 busy", 10*time.Second, func(s State) bool {
			return keyLamp(s, 0, 7).Lamp == LampRinging && keyLamp(s, 0, 8).Lamp == LampBusy
		})
		// Pressing the flashing BLF key picks the call up (**1006).
		if _, err := mon.PressKey(0, 7); err != nil {
			t.Fatal(err)
		}
		mon.waitFor(t, "picked up", 15*time.Second, func(s State) bool {
			for _, l := range s.Lines {
				if l.Status == LineConnected {
					return true
				}
			}
			return false
		})
		caller.waitFor(t, "caller hears the picker", 10*time.Second, hears(0, 0, 0))
		callee.waitFor(t, "callee stops ringing", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineIdle })
		_ = caller.Hangup(0)
	})
}
