package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/scenario"
)

// saveSIP writes a failed scenario's SIP messages to bin/reports/lab-test/ (labManager
// works from the repository root), which CI uploads: lab failures are often timing that
// only shows on the runners, and the trace is the evidence.
func saveSIP(t *testing.T, res *scenario.Result) {
	t.Helper()
	if len(res.SIP) == 0 {
		return
	}
	dir := filepath.Join("bin", "reports", "lab-test")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Log(err)
		return
	}
	name := strings.Trim(regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(t.Name(), "-"), "-")
	for _, format := range []string{"txt", "pcap"} {
		var b bytes.Buffer
		if err := WriteScenarioSIP(&b, res, format); err != nil {
			t.Log(err)
			continue
		}
		p := filepath.Join(dir, name+"."+format)
		if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
			t.Log(err)
			continue
		}
		t.Logf("SIP messages: %s", p)
	}
}

func labManager(t *testing.T) *Manager {
	t.Helper()
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running")
	}
	_, file, _, _ := runtime.Caller(0)
	if err := os.Chdir(filepath.Join(filepath.Dir(file), "..", "..")); err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(t.TempDir(), config.NewMemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(store, nil, nil)
	t.Cleanup(m.Shutdown)
	return m
}

// TestLabScenarioHostShared runs a scenario the way the app's runner does: on the
// workspace's own phones plus an inline phone, which must be gone afterwards.
func TestLabScenarioHostShared(t *testing.T) {
	m := labManager(t)
	m.Start()
	scs, err := scenario.Parse([]byte(`
name: shared
phones:
  a: "Phone 1"
  b: phone-2
  c: { profile: lab-ast-udp, account: lab-1003 }
steps:
  - b.auto_answer: false
  - a.dial: ${c.ext}
  - c.expect_ringing
  - c.answer
  - a,c.expect_audio
  - c.hangup
  - a.dial: ${b.ext}
  - b.expect_ringing
  - b.answer
  - a,b.expect_audio
  - a.hangup
`), "")
	if err != nil {
		t.Fatal(err)
	}
	res := scenario.Run(context.Background(), ScenarioHost{Manager: m}, scs[0], scenario.Options{})
	if res.Status != scenario.Pass {
		t.Fatalf("%s: %s\n%v", res.Status, res.Error, res.Log)
	}
	if len(res.SIP) == 0 {
		t.Error("no SIP messages collected")
	}
	ws := m.store.Workspace()
	if len(ws.Phones) != 2 || !ws.Phones[1].AutoAnswer {
		t.Fatalf("workspace not restored: %+v", ws.Phones)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		ps := m.Phones()
		if len(ps) == 2 && ps[0].Reg == phone.RegRegistered && ps[1].Reg == phone.RegRegistered && ps[1].AutoAnswer {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("phones after the run: %+v", ps)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestLabScenarioSharedAccount: an inline phone on the same account as a workspace
// phone takes over its registration (Asterisk keeps one contact); after the run the
// workspace phone must be reachable again at once.
func TestLabScenarioSharedAccount(t *testing.T) {
	m := labManager(t)
	m.Start()
	scs, err := scenario.Parse([]byte(`
name: borrow 1002
phones:
  x: { profile: lab-ast-udp, account: lab-1002 }
steps:
  - x.expect_registered
---
name: call Phone 2 afterwards
phones:
  a: "Phone 1"
  b: "Phone 2"
steps:
  - a.dial: ${b.ext}
  - a,b.expect_audio
  - a.hangup
`), "")
	if err != nil {
		t.Fatal(err)
	}
	host := ScenarioHost{Manager: m}
	for _, sc := range scs {
		if res := scenario.Run(context.Background(), host, sc, scenario.Options{}); res.Status != scenario.Pass {
			saveSIP(t, res)
			t.Fatalf("%s: %s: %s\n%v", sc.Name, res.Status, res.Error, res.Log)
		}
	}
}

// TestLabScenarioExamples runs scenarios/ like svst-cli does (exclusive phones).
func TestLabScenarioExamples(t *testing.T) {
	m := labManager(t)
	scs, err := scenario.Load("scenarios")
	if err != nil {
		t.Fatal(err)
	}
	host := ScenarioHost{Manager: m, Exclusive: true}
	for _, sc := range scs {
		t.Run(sc.Name, func(t *testing.T) {
			res := scenario.Run(context.Background(), host, sc, scenario.Options{})
			if res.Status != scenario.Pass {
				t.Errorf("%s: %s", res.Status, res.Error)
				for _, l := range res.Log {
					t.Log(l)
				}
				saveSIP(t, res)
			}
		})
	}
	if n := len(m.store.Workspace().Phones); n != 2 {
		t.Errorf("workspace has %d phones after the runs", n)
	}
}
