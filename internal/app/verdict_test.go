package app

import (
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
)

func callState(id, name string, index int, lineIdx int, hearPhone, hearLine int, since time.Time) phone.State {
	st := phone.State{ID: id, Name: name, Index: index, Lines: make([]phone.Line, 2)}
	for i := range st.Lines {
		st.Lines[i] = phone.Line{Index: i, Status: phone.LineIdle}
	}
	a := &phone.Audio{HearIndex: hearPhone, HearLine: hearLine, Status: "tone"}
	if hearPhone < 0 {
		a.Status = "silent"
	}
	a.HearOwn = hearPhone == index
	st.Lines[lineIdx] = phone.Line{Index: lineIdx, Status: phone.LineConnected, Since: since.UnixMilli(), Audio: a}
	return st
}

func TestDecorate(t *testing.T) {
	now := time.Now()
	old := now.Add(-10 * time.Second)

	// Two-way: A L2 <-> B L1.
	a := callState("a", "Phone 1", 0, 1, 1, 0, old)
	b := callState("b", "Phone 2", 1, 0, 0, 1, old)
	all := map[string]phone.State{"a": a, "b": b}
	da := decorate(a, all, now)
	if l := da.Lines[1]; l.Audio.Tx != "ok" || l.Audio.TxBy != "Phone 2 L1" || l.Peer == nil || l.Peer.ID != "b" || l.Peer.Line != 0 {
		t.Fatalf("A: %+v peer %+v", l.Audio, l.Peer)
	}
	if a.Lines[1].Audio.Tx != "" {
		t.Fatal("decorate modified the input state")
	}

	// One-way: B hears nothing, A hears B. A's Tx fails, B's Tx is ok.
	b = callState("b", "Phone 2", 1, 0, -1, -1, old)
	all = map[string]phone.State{"a": a, "b": b}
	if l := decorate(a, all, now).Lines[1]; l.Audio.Tx != "fail" || l.Audio.TxBy != "Phone 2 L1" || l.Peer == nil {
		t.Fatalf("one-way A: %+v", l.Audio)
	}
	if l := decorate(b, all, now).Lines[0]; l.Audio.Tx != "ok" {
		t.Fatalf("one-way B: %+v", l.Audio)
	}
	// ... but not during the grace period.
	young := callState("a", "Phone 1", 0, 1, 1, 0, now.Add(-time.Second))
	if l := decorate(young, map[string]phone.State{"a": young, "b": b}, now).Lines[1]; l.Audio.Tx != "" {
		t.Fatalf("verdict during grace: %+v", l.Audio)
	}

	// Echo test: hearing ourselves.
	e := callState("a", "Phone 1", 0, 0, 0, 0, old)
	if l := decorate(e, map[string]phone.State{"a": e}, now).Lines[0]; l.Audio.Tx != "echo" {
		t.Fatalf("echo: %+v", l.Audio)
	}

	// External far end (a tone we don't know, nobody of ours involved).
	x := callState("a", "Phone 1", 0, 0, -1, -1, old)
	if l := decorate(x, map[string]phone.State{"a": x}, now).Lines[0]; l.Audio.Tx != "unknown" || l.Peer != nil {
		t.Fatalf("external: %+v", l.Audio)
	}
}
