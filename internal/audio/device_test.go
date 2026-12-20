//go:build cgo && !noaudio

package audio

import (
	"testing"
	"time"
)

// The device engine with miniaudio's null backend: no hardware needed.
func TestDevicesNullBackend(t *testing.T) {
	if !Available() {
		t.Skip("no audio in this build")
	}
	t.Setenv("SVST_AUDIO_BACKEND", "null")
	devs, err := Devices()
	if err != nil {
		t.Fatal(err)
	}
	var in, out bool
	for _, d := range devs {
		in, out = in || d.Input, out || !d.Input
	}
	if !in || !out {
		t.Fatalf("devices %+v", devs)
	}
	mic, err := Open(Spec{Kind: SourceMic}, 8000)
	if err != nil {
		t.Fatal(err)
	}
	spk, err := Playback("")
	if err != nil {
		t.Fatal(err)
	}
	f := make([]int16, 160)
	for i := 0; i < 5; i++ {
		spk.Write(sine(440, 8000, 160, 0.3), 8000)
		mic.Fill(f)
		time.Sleep(20 * time.Millisecond)
	}
	mic.Close()
	spk.Close()
	eng.Lock()
	open := len(eng.caps) + len(eng.outs)
	eng.Unlock()
	if open != 0 {
		t.Errorf("%d devices still open", open)
	}
	if _, err := Capture("no such device", 8000); err == nil {
		t.Error("unknown device accepted")
	}
}
