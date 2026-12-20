package tone

// IDFreqs are the per-phone test tones: phone i sends IDFreqs[i % len(IDFreqs)].
// 200 Hz apart from 500 to 3100 Hz, so they survive narrowband codecs (G.711/G.729,
// 300-3400 Hz) and are easy to tell apart with 100 ms Goertzel blocks.
var IDFreqs = []float64{500, 700, 900, 1100, 1300, 1500, 1700, 1900, 2100, 2300, 2500, 2700, 2900, 3100}

// IDFreq returns the tone for phone index i (0-based).
func IDFreq(i int) float64 { return IDFreqs[IDIndex(i)] }

// IDIndex maps a phone index onto IDFreqs (phones past the 14th reuse tones).
func IDIndex(i int) int { return mod(i, len(IDFreqs)) }

// RMSDB is the RMS level in dBFS (a full-scale sine is 0 dB); it tells silence from noise.
func RMSDB(pcm []int16) float64 {
	if len(pcm) == 0 {
		return -150
	}
	var s float64
	for _, v := range pcm {
		f := float64(v) / 32768
		s += f * f
	}
	return DB(s / float64(len(pcm)) * 2)
}
