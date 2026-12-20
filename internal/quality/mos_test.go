package quality

import (
	"math"
	"testing"
)

func TestMOS(t *testing.T) {
	// Reference points from G.107: R 93.2 -> 4.41, R 50 -> 2.58, R 0 -> 1.
	for _, c := range []struct{ r, want float64 }{{93.2, 4.41}, {50, 2.58}, {0, 1}, {100, 4.5}} {
		if got := MOS(c.r); math.Abs(got-c.want) > 0.01 {
			t.Errorf("MOS(%v) = %.3f, want %.2f", c.r, got, c.want)
		}
	}
}

func TestEstimate(t *testing.T) {
	_, clean := Estimate(Input{Codec: "pcmu"})
	if clean < 4.3 {
		t.Fatalf("clean G.711 MOS %.2f, want > 4.3", clean)
	}
	_, g729 := Estimate(Input{Codec: "g729"})
	if g729 >= clean || g729 < 3.8 {
		t.Fatalf("clean G.729 MOS %.2f (G.711 %.2f)", g729, clean)
	}
	_, lossy := Estimate(Input{Codec: "pcmu", LossPct: 5, JitterMS: 30, RTTMS: 200})
	if lossy >= clean-0.5 {
		t.Fatalf("5%% loss MOS %.2f too close to clean %.2f", lossy, clean)
	}
	_, awful := Estimate(Input{Codec: "pcmu", LossPct: 50})
	if awful > 2 {
		t.Fatalf("50%% loss MOS %.2f", awful)
	}
}
