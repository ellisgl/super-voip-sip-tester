package tone

import "math"

// goertzelBank measures several frequencies in the same blocks (the beacon detector's 14
// ID tones, the DTMF detector's 8). It gives the same numbers as calling Power for each,
// faster:
//   - coefficients are computed once, and each block is converted to float once;
//   - filters run four at a time over the block. One filter is a chain where each step
//     waits for the previous one; four independent chains keep the CPU busy meanwhile.
//
// (Measured in PLAN.md 8.4 / the developer guide: Power was 40% of the CPU with 16
// phones in calls.)
type goertzelBank struct {
	coeff []float64
	buf   []float64 // the block as floats, scaled to ±1
}

func newGoertzelBank(freqs []float64, rate float64) *goertzelBank {
	g := &goertzelBank{coeff: make([]float64, len(freqs))}
	for i, f := range freqs {
		g.coeff[i] = 2 * math.Cos(2*math.Pi*f/rate)
	}
	return g
}

// powers writes the power of each frequency in pcm to out (len(out) == number of freqs),
// normalised like Power.
func (g *goertzelBank) powers(pcm []int16, out []float64) {
	if len(pcm) == 0 {
		clear(out)
		return
	}
	if cap(g.buf) < len(pcm) {
		g.buf = make([]float64, len(pcm))
	}
	x := g.buf[:len(pcm)]
	for i, v := range pcm {
		x[i] = float64(v) / 32768
	}
	n2 := float64(len(pcm)) * float64(len(pcm))
	c := g.coeff
	i := 0
	for ; i+4 <= len(c); i += 4 {
		c0, c1, c2, c3 := c[i], c[i+1], c[i+2], c[i+3]
		var a1, a2, b1, b2, d1, d2, e1, e2 float64
		for _, v := range x {
			a1, a2 = v+c0*a1-a2, a1
			b1, b2 = v+c1*b1-b2, b1
			d1, d2 = v+c2*d1-d2, d1
			e1, e2 = v+c3*e1-e2, e1
		}
		out[i] = 4 * (a1*a1 + a2*a2 - c0*a1*a2) / n2
		out[i+1] = 4 * (b1*b1 + b2*b2 - c1*b1*b2) / n2
		out[i+2] = 4 * (d1*d1 + d2*d2 - c2*d1*d2) / n2
		out[i+3] = 4 * (e1*e1 + e2*e2 - c3*e1*e2) / n2
	}
	for ; i < len(c); i++ {
		ci := c[i]
		var s1, s2 float64
		for _, v := range x {
			s1, s2 = v+ci*s1-s2, s1
		}
		out[i] = 4 * (s1*s1 + s2*s2 - ci*s1*s2) / n2
	}
}
