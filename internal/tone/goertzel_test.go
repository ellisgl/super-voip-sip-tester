package tone

import (
	"math"
	"testing"
)

// The bank must give Power's numbers, for any count of frequencies (the 4-at-a-time
// part and the rest), on real and odd-length blocks.
func TestGoertzelBankMatchesPower(t *testing.T) {
	pcm := benchAudio(8000)[:797]
	for n := 0; n <= len(IDFreqs); n++ {
		freqs := IDFreqs[:n]
		out := make([]float64, n)
		newGoertzelBank(freqs, 8000).powers(pcm, out)
		for i, f := range freqs {
			want := Power(pcm, f, 8000)
			if math.Abs(out[i]-want) > 1e-12*math.Max(1, want) {
				t.Fatalf("%d freqs, %g Hz: %g, Power %g", n, f, out[i], want)
			}
		}
	}
}
