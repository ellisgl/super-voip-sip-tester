package tone_test

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

// feed runs fill for secs seconds of 20 ms frames, through c when c is not nil, into write.
func feed(t *testing.T, c *codec.Codec, rate int, secs float64, fill func([]int16), write func([]int16)) {
	t.Helper()
	frame := make([]int16, rate/50)
	var enc codec.Encoder
	var dec codec.Decoder
	if c != nil {
		var err error
		if enc, err = c.NewEncoder(); err != nil {
			t.Fatal(err)
		}
		if dec, err = c.NewDecoder(); err != nil {
			t.Fatal(err)
		}
	}
	payload := make([]byte, 1500)
	out := make([]int16, len(frame)*2)
	for range int(secs * 50) {
		fill(frame)
		if c == nil {
			write(frame)
			continue
		}
		n, err := enc.Encode(payload, frame)
		if err != nil {
			t.Fatal(err)
		}
		m, err := dec.Decode(out, payload[:n])
		if err != nil {
			t.Fatal(err)
		}
		write(out[:m])
	}
}

func TestBeaconClean(t *testing.T) {
	for _, rate := range []int{8000, 16000, 48000} {
		for phone := range tone.IDFreqs {
			for line := range tone.MaxLines {
				b := tone.NewBeacon(phone, line, float64(rate), 0.3)
				b.Fill(make([]int16, rand.IntN(rate))) // start anywhere in the cycle
				d := tone.NewBeaconDetector(float64(rate))
				feed(t, nil, rate, 1.5, b.Fill, d.Write)
				if h := d.Heard(); h.Phone != phone || h.Line != line {
					t.Fatalf("rate %d phone %d line %d: heard %+v", rate, phone, line, h)
				}
			}
		}
	}
}

// The beacon must survive every codec, including G.729 and Opus.
func TestBeaconThroughCodecs(t *testing.T) {
	for _, c := range codec.All() {
		t.Run(c.Name, func(t *testing.T) {
			if !c.Available() {
				t.Skip("not available in this build")
			}
			for phone := range tone.IDFreqs {
				for line := range tone.MaxLines {
					b := tone.NewBeacon(phone, line, float64(c.PCMRate), 0.3)
					b.Fill(make([]int16, rand.IntN(c.PCMRate)))
					d := tone.NewBeaconDetector(float64(c.PCMRate))
					feed(t, &c, c.PCMRate, 2, b.Fill, d.Write)
					if h := d.Heard(); h.Phone != phone || h.Line != line {
						t.Fatalf("phone %d line %d: heard %+v", phone, line, h)
					}
				}
			}
		})
	}
}

func TestBeaconRejects(t *testing.T) {
	d := tone.NewBeaconDetector(8000)
	d.Write(make([]int16, 16000))
	if h := d.Heard(); h.Clear() {
		t.Fatalf("silence heard as %+v", h)
	}
	noise := make([]int16, 16000)
	for i := range noise {
		noise[i] = int16(rand.IntN(16000) - 8000)
	}
	d.Write(noise)
	if h := d.Heard(); h.Clear() {
		t.Fatalf("noise heard as %+v", h)
	}
}

const allKeys = "123A456B789C*0#D"

// sendKeys renders keys with DTMFGen, then a little silence.
func sendKeys(rate int, keys string) func([]int16) {
	g := &tone.DTMFGen{Rate: float64(rate), Amplitude: 0.2}
	queue := []rune(keys)
	return func(pcm []int16) {
		for i := range pcm {
			if g.Done() {
				if len(queue) == 0 {
					pcm[i] = 0
					continue
				}
				g.Start(queue[0])
				queue = queue[1:]
			}
			g.Fill(pcm[i : i+1])
		}
	}
}

func TestDTMFClean(t *testing.T) {
	for _, rate := range []int{8000, 16000, 48000} {
		var got strings.Builder
		d := tone.NewDTMFDetector(float64(rate), func(k rune) { got.WriteRune(k) })
		feed(t, nil, rate, 3, sendKeys(rate, allKeys), d.Write)
		if got.String() != allKeys {
			t.Fatalf("rate %d: got %q, want %q", rate, got.String(), allKeys)
		}
	}
}

// In-band DTMF through codecs. G.729 is known to distort DTMF (that is why RFC 4733
// exists), so it is only reported, not required.
func TestDTMFThroughCodecs(t *testing.T) {
	for _, c := range codec.All() {
		t.Run(c.Name, func(t *testing.T) {
			if !c.Available() {
				t.Skip("not available in this build")
			}
			var got strings.Builder
			d := tone.NewDTMFDetector(float64(c.PCMRate), func(k rune) { got.WriteRune(k) })
			feed(t, &c, c.PCMRate, 3, sendKeys(c.PCMRate, allKeys), d.Write)
			t.Logf("%s: got %q", c.Name, got.String())
			if got.String() != allKeys && c.Name != "g729" {
				t.Fatalf("got %q, want %q", got.String(), allKeys)
			}
		})
	}
}

// The beacon alone must never look like DTMF.
func TestDTMFIgnoresBeacon(t *testing.T) {
	for phone := range tone.IDFreqs {
		for line := range tone.MaxLines {
			b := tone.NewBeacon(phone, line, 8000, 0.3)
			d := tone.NewDTMFDetector(8000, func(k rune) { t.Fatalf("beacon %d/%d detected as DTMF %q", phone, line, k) })
			feed(t, nil, 8000, 2, b.Fill, d.Write)
		}
	}
}
