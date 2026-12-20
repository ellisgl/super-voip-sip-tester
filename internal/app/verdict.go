package app

import (
	"fmt"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

// verdictGrace is how long a new call may take before "not heard" counts as a failure
// (the beacon detector needs about a second).
const verdictGrace = 2500 * time.Millisecond

// decorate fills in what one phone cannot know alone, using every phone's state:
// for each connected line, whether the far end hears it (Audio.Tx) and, when the far
// end is one of our phones, which line that is (Line.Peer).
func decorate(st phone.State, all map[string]phone.State, now time.Time) phone.State {
	lines := make([]phone.Line, len(st.Lines))
	copy(lines, st.Lines)
	st.Lines = lines
	for i := range st.Lines {
		l := &st.Lines[i]
		if l.Audio == nil || (l.Status != phone.LineConnected && l.Status != phone.LineHeld) {
			continue
		}
		a := *l.Audio
		l.Audio = &a
		decorateLine(st, l, all, now)
	}
	return st
}

func decorateLine(st phone.State, l *phone.Line, all map[string]phone.State, now time.Time) {
	a := l.Audio
	if a.Source != "" && a.Source != "tone" {
		// We send a WAV, the microphone or silence: there is no beacon to look for.
		a.Tx, a.TxBy = "off", ""
		if a.Status == "tone" {
			for _, o := range all {
				if o.ID != st.ID && tone.IDIndex(o.Index) == tone.IDIndex(a.HearIndex) && a.HearLine >= 0 && a.HearLine < len(o.Lines) {
					l.Peer = &phone.Peer{ID: o.ID, Name: o.Name, Line: a.HearLine}
				}
			}
		}
		return
	}
	// Who hears this line's beacon?
	for _, o := range all {
		if o.ID == st.ID {
			continue
		}
		for _, ol := range o.Lines {
			oa := ol.Audio
			if oa == nil || oa.Status != "tone" || tone.IDIndex(oa.HearIndex) != tone.IDIndex(st.Index) || oa.HearLine != l.Index {
				continue
			}
			a.Tx, a.TxBy = "ok", lineName(o.Name, ol.Index)
			l.Peer = &phone.Peer{ID: o.ID, Name: o.Name, Line: ol.Index}
			return
		}
	}
	if a.HearOwn {
		a.Tx, a.TxBy = "echo", "own echo"
		return
	}
	// Nobody hears us. If we hear one of our phones, it should hear us too.
	if a.Status == "tone" {
		for _, o := range all {
			if o.ID == st.ID || tone.IDIndex(o.Index) != tone.IDIndex(a.HearIndex) {
				continue
			}
			if a.HearLine >= 0 && a.HearLine < len(o.Lines) {
				l.Peer = &phone.Peer{ID: o.ID, Name: o.Name, Line: a.HearLine}
			}
			if now.Sub(time.UnixMilli(l.Since)) < verdictGrace {
				return // still settling
			}
			a.Tx, a.TxBy = "fail", lineName(o.Name, a.HearLine)
			return
		}
	}
	if now.Sub(time.UnixMilli(l.Since)) >= verdictGrace {
		a.Tx = "unknown" // the far end is not one of our phones (or nothing is heard)
	}
}

func lineName(name string, line int) string {
	if line < 0 {
		return name
	}
	return fmt.Sprintf("%s L%d", name, line+1)
}
