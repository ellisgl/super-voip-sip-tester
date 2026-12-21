// Package tone generates test tones and detects them in received audio.
// It is the "modem handshake" check: each side sends its own frequency and must hear the other's.
package tone

import "math"

// Generator produces a continuous sine tone in successive frames.
type Generator struct {
	Freq, Rate float64
	Amplitude  float64 // 0..1 of full scale
	phase      float64
}

// Fill writes the next samples of the tone into pcm.
func (g *Generator) Fill(pcm []int16) {
	step := 2 * math.Pi * g.Freq / g.Rate
	amp := g.Amplitude * 32767
	for i := range pcm {
		pcm[i] = int16(amp * math.Sin(g.phase))
		g.phase += step
		if g.phase > 2*math.Pi {
			g.phase -= 2 * math.Pi
		}
	}
}

// Power returns the Goertzel power of freq in pcm, normalised so a full-scale sine is ~0 dBFS.
func Power(pcm []int16, freq, rate float64) float64 {
	if len(pcm) == 0 {
		return 0
	}
	coeff := 2 * math.Cos(2*math.Pi*freq/rate)
	var s1, s2 float64
	for _, v := range pcm {
		s := float64(v)/32768 + coeff*s1 - s2
		s2, s1 = s1, s
	}
	p := s1*s1 + s2*s2 - coeff*s1*s2
	n := float64(len(pcm))
	return 4 * p / (n * n)
}

// DB converts a power ratio to decibels (floored at -150).
func DB(p float64) float64 {
	if p <= 0 {
		return -150
	}
	return 10 * math.Log10(p)
}

// Detector accumulates received audio and measures two tones over the whole call.
type Detector struct {
	Rate        float64
	Want, Other float64 // the far end's tone and our own (echo/loopback check)
	block       []int16
	n           int
	wantP       float64
	otherP      float64
	blocks      int
}

// Result of a detection run, in dBFS.
type Result struct {
	WantDB, OtherDB float64
	Blocks          int
}

// Heard means the far-end tone is clearly present: above -40 dBFS and 20 dB over our own tone.
func (r Result) Heard() bool { return r.Blocks > 0 && r.WantDB > -40 && r.WantDB-r.OtherDB > 20 }

// NewDetector measures the want and other tones in audio at rate Hz, in 100 ms blocks.
func NewDetector(rate, want, other float64) *Detector {
	return &Detector{Rate: rate, Want: want, Other: other, block: make([]int16, int(rate)/10)} // 100 ms blocks
}

// Write feeds audio to the detector.
func (d *Detector) Write(pcm []int16) {
	for len(pcm) > 0 {
		c := copy(d.block[d.n:], pcm)
		d.n += c
		pcm = pcm[c:]
		if d.n == len(d.block) {
			d.wantP += Power(d.block, d.Want, d.Rate)
			d.otherP += Power(d.block, d.Other, d.Rate)
			d.blocks++
			d.n = 0
		}
	}
}

// Result is the average level of both tones so far.
func (d *Detector) Result() Result {
	if d.blocks == 0 {
		return Result{WantDB: -150, OtherDB: -150}
	}
	b := float64(d.blocks)
	return Result{WantDB: DB(d.wantP / b), OtherDB: DB(d.otherP / b), Blocks: d.blocks}
}
