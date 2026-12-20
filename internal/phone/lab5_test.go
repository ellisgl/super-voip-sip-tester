package phone

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/audio"
	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

// TestLabRealAudio: A sends a WAV file (the beacon of a phone that does not exist,
// index 5); B identifies it, plays it to the (null) speaker and records the call. The
// recording must hold the WAV's beacon on the right (received) channel and B's own
// beacon on the left (sent).
func TestLabRealAudio(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("set SVST_LAB=1 with the lab running (make -C lab up)")
	}
	t.Setenv("SVST_AUDIO_BACKEND", "null")
	dir := t.TempDir()
	wav := filepath.Join(dir, "phone6.wav")
	pcm := make([]int16, 16000*3)
	tone.NewBeacon(5, 0, 16000, 0.3).Fill(pcm)
	if err := audio.WriteWAV(wav, pcm, 16000); err != nil {
		t.Fatal(err)
	}
	pr := labProfile(t, "lab-ast-udp")
	a := startPhone(t, 0, pr, "1001", config.PhoneSlot{Audio: config.Audio{Source: "wav", WAVFile: wav}}, true)
	b := startPhone(t, 1, pr, "1002", config.PhoneSlot{AutoAnswer: true, Audio: config.Audio{
		Record: true, RecordDir: filepath.Join(dir, "rec"), Speaker: audio.Available()}}, true)

	if _, err := a.Dial(0, "1002"); err != nil {
		t.Fatal(err)
	}
	s := b.waitFor(t, "B hears the WAV's beacon (phone 6)", 10*time.Second, func(s State) bool {
		a := s.Lines[0].Audio
		return s.Lines[0].Status == LineConnected && a != nil && a.Status == "tone" && a.HearIndex == tone.IDIndex(5)
	})
	if s.Lines[0].AudioError != "" {
		t.Fatalf("audio error: %s", s.Lines[0].AudioError)
	}
	st := a.waitFor(t, "A hears B; Tx is off (no beacon sent)", 10*time.Second, hears(0, 1, 0))
	if src := st.Lines[0].Audio.Source; src != "wav" {
		t.Errorf("A source %q", src)
	}
	time.Sleep(1500 * time.Millisecond)
	_ = a.Hangup(0)
	end := b.waitFor(t, "B idle", 10*time.Second, func(s State) bool { return s.Lines[0].Status == LineIdle })
	path := end.Lines[0].Recording
	if path == "" {
		t.Fatal("no recording")
	}
	t.Logf("recording %s", path)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(raw[22:]) != 2 {
		t.Fatal("not stereo")
	}
	n := int(binary.LittleEndian.Uint32(raw[40:])) / 4
	if n < audio.RecordRate*2 {
		t.Fatalf("recording too short: %d frames", n)
	}
	left, right := tone.NewBeaconDetector(audio.RecordRate), tone.NewBeaconDetector(audio.RecordRate)
	for i := 0; i < n; i++ {
		left.Write([]int16{int16(binary.LittleEndian.Uint16(raw[44+4*i:]))})
		right.Write([]int16{int16(binary.LittleEndian.Uint16(raw[46+4*i:]))})
	}
	if h := right.Heard(); !h.Clear() || h.Phone != tone.IDIndex(5) {
		t.Errorf("received channel: %+v", h)
	}
	if h := left.Heard(); !h.Clear() || h.Phone != tone.IDIndex(1) {
		t.Errorf("sent channel: %+v", h)
	}
}
