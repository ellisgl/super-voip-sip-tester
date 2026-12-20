// Package quality estimates call quality with the ITU-T G.107 E-model (simplified,
// narrowband scale: R tops out at 93.2, so MOS at about 4.4).
package quality

import "math"

// Impairment values per codec (ITU-T G.113 Appendix I where listed; Opus and G.722 have no
// narrowband values, so they are treated like G.711 with packet loss concealment).
type codecImpairment struct {
	Ie      float64 // equipment impairment
	Bpl     float64 // packet-loss robustness
	DelayMS float64 // packetization + algorithmic delay
}

var impairments = map[string]codecImpairment{
	"pcmu": {0, 25.1, 20},
	"pcma": {0, 25.1, 20},
	"g722": {0, 25.1, 21.5},
	"g729": {11, 19.0, 35},
	"opus": {0, 25.1, 26.5},
}

// Input is what the estimate is based on.
type Input struct {
	Codec    string
	LossPct  float64 // packet loss, 0..100
	JitterMS float64 // interarrival jitter
	RTTMS    float64 // round-trip time, 0 if unknown
}

// Estimate returns the R factor and MOS.
func Estimate(in Input) (r, mos float64) {
	ci, ok := impairments[in.Codec]
	if !ok {
		ci = impairments["pcmu"]
	}
	// One-way delay: half the RTT, a jitter buffer of twice the jitter, and the codec.
	d := in.RTTMS/2 + 2*in.JitterMS + ci.DelayMS
	id := 0.024 * d
	if d > 177.3 {
		id += 0.11 * (d - 177.3)
	}
	ppl := math.Max(0, math.Min(100, in.LossPct))
	ie := ci.Ie + (95-ci.Ie)*ppl/(ppl+ci.Bpl) // random loss (BurstR = 1)
	r = 93.2 - id - ie
	return r, MOS(r)
}

// MOS converts an R factor to a mean opinion score (1.0 .. 4.5).
func MOS(r float64) float64 {
	switch {
	case r <= 0:
		return 1
	case r >= 100:
		return 4.5
	}
	return 1 + 0.035*r + 7e-6*r*(r-60)*(100-r)
}
