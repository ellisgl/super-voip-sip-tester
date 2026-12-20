package app

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
)

// TestLabManager drives the Manager the way the UI does: the seeded workspace,
// a call with auto-answer, then the gear panel switching a phone to TLS + SRTP.
// Needs the lab (make -C lab up) and SVST_LAB=1.
func TestLabManager(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running")
	}
	// The lab preset's CA path is relative to the repo root.
	_, file, _, _ := runtime.Caller(0)
	if err := os.Chdir(filepath.Join(filepath.Dir(file), "..", "..")); err != nil {
		t.Fatal(err)
	}
	store, err := config.Open(t.TempDir(), config.NewMemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	var events atomic.Int64
	m := NewManager(store, func(string, any) { events.Add(1) }, nil)
	m.Start()
	defer m.Shutdown()

	wait := func(what string, ok func(map[string]phone.State) bool) map[string]phone.State {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			st := map[string]phone.State{}
			for _, s := range m.Phones() {
				st[s.ID] = s
			}
			if ok(st) {
				return st
			}
			if time.Now().After(deadline) {
				t.Fatalf("timeout waiting for %s: %+v", what, st)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	registered := func(st map[string]phone.State) bool {
		return len(st) == 2 && st["phone-1"].Reg == phone.RegRegistered && st["phone-2"].Reg == phone.RegRegistered
	}
	// The manager's verdict: both directions confirmed by the other phone.
	hearsEachOther := func(st map[string]phone.State) bool {
		a, b := st["phone-1"].Lines[0], st["phone-2"].Lines[0]
		return a.Audio != nil && b.Audio != nil && a.Audio.HearIndex == 1 && b.Audio.HearIndex == 0 &&
			a.Audio.Tx == "ok" && b.Audio.Tx == "ok" && a.Peer != nil && a.Peer.ID == "phone-2" && b.Peer != nil && b.Peer.ID == "phone-1"
	}
	idle := func(st map[string]phone.State) bool {
		return st["phone-1"].Lines[0].Status == phone.LineIdle && st["phone-2"].Lines[0].Status == phone.LineIdle
	}
	call := func(name, calleeMedia string) {
		t.Helper()
		if _, err := m.Dial("phone-1", 0, "1002"); err != nil {
			t.Fatalf("%s: dial: %v", name, err)
		}
		st := wait(name+": two-way audio", hearsEachOther)
		a, b := st["phone-1"].Lines[0].Audio, st["phone-2"].Lines[0].Audio
		t.Logf("%s: caller %s/%s, callee %s/%s", name, a.Codec, a.Media, b.Codec, b.Media)
		if b.Media != calleeMedia {
			t.Fatalf("%s: callee media %s, want %s", name, b.Media, calleeMedia)
		}
		if err := m.Hangup("phone-1", 0); err != nil {
			t.Fatalf("%s: hangup: %v", name, err)
		}
		wait(name+": idle", idle)

		// Export both legs of the call as pcap and text.
		sel := []LogSel{{PhoneID: "phone-1", CallID: st["phone-1"].Lines[0].CallID}, {PhoneID: "phone-2", CallID: st["phone-2"].Lines[0].CallID}}
		var txt, pc bytes.Buffer
		if err := m.WriteSIPLog(&txt, sel, "txt"); err != nil {
			t.Fatal(err)
		}
		if err := m.WriteSIPLog(&pc, sel, "pcap"); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(txt.String(), "\n=== "); n < 8 || pc.Len() < 1000 || !strings.Contains(txt.String(), "BYE") {
			t.Fatalf("%s: export has %d messages, pcap %d bytes", name, n+1, pc.Len())
		}
	}

	wait("registration", registered)
	call("udp", "rtp")

	// Gear panel: switch Phone 2 to TLS + SDES-SRTP and re-apply.
	slot := store.Workspace().Phones[1]
	slot.ProfileID = "lab-ast-tls"
	if err := m.ConfigurePhone(slot); err != nil {
		t.Fatal(err)
	}
	st := wait("re-registration over TLS", registered)
	if c := st["phone-2"].Connection; c == "" {
		t.Fatal("no connection text")
	}
	t.Logf("phone 2 now: %s", st["phone-2"].Connection)
	call("udp->tls", "sdes-srtp")

	// Add a third phone, then remove it: the others keep their tones.
	added, err := m.AddPhone()
	if err != nil {
		t.Fatal(err)
	}
	if added.AccountID == "lab-1001" || added.AccountID == "lab-1002" {
		t.Fatalf("new phone reuses account %s", added.AccountID)
	}
	if err := m.RemovePhone(added.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(m.Phones()); n != 2 {
		t.Fatalf("%d phones after remove", n)
	}
	if events.Load() == 0 {
		t.Fatal("no events emitted")
	}
}
