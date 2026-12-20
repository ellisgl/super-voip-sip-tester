package codec

import (
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

// Each codec must carry a 700 Hz tone through encode/decode with the tone clearly
// dominant over a 1300 Hz probe (the same check the call test uses).
func TestToneRoundTrip(t *testing.T) {
	for _, c := range All() {
		t.Run(c.Name, func(t *testing.T) {
			if !c.Available() {
				t.Skip("not available in this build")
			}
			enc, err := c.NewEncoder()
			if err != nil {
				t.Fatal(err)
			}
			dec, err := c.NewDecoder()
			if err != nil {
				t.Fatal(err)
			}
			gen := &tone.Generator{Freq: 700, Rate: float64(c.PCMRate), Amplitude: 0.3}
			det := tone.NewDetector(float64(c.PCMRate), 700, 1300)
			frame := make([]int16, c.FrameSamples())
			payload := make([]byte, 1500)
			out := make([]int16, c.FrameSamples()*2)
			for i := range 100 { // 2 s
				gen.Fill(frame)
				n, err := enc.Encode(payload, frame)
				if err != nil {
					t.Fatal(err)
				}
				m, err := dec.Decode(out, payload[:n])
				if err != nil {
					t.Fatal(err)
				}
				if m != len(frame) {
					t.Fatalf("decoded %d samples, want %d", m, len(frame))
				}
				if i >= 10 { // skip codec warm-up
					det.Write(out[:m])
				}
			}
			r := det.Result()
			t.Logf("%s: want %.1f dB, other %.1f dB", c.Name, r.WantDB, r.OtherDB)
			if !r.Heard() {
				t.Fatalf("tone not recovered: %+v", r)
			}
		})
	}
}

func TestLookup(t *testing.T) {
	for _, n := range []string{"PCMU", "ulaw", "alaw", "G722", "g729", "opus"} {
		if _, ok := Lookup(n); !ok {
			t.Errorf("Lookup(%q) failed", n)
		}
	}
}
