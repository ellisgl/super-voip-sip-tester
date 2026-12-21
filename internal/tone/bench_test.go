package tone

import "testing"

// Benchmarks for the receive path (PLAN.md 8.4): every received frame of every line goes
// through the beacon and DTMF detectors. One op is one second of audio.

func benchAudio(rate float64) []int16 {
	pcm := make([]int16, int(rate))
	NewBeacon(3, 1, rate, 0.3).Fill(pcm)
	return pcm
}

func BenchmarkBeaconDetector(b *testing.B) {
	for _, rate := range []float64{8000, 48000} {
		pcm := benchAudio(rate)
		b.Run(itoaF(rate), func(b *testing.B) {
			d := NewBeaconDetector(rate)
			for b.Loop() {
				d.Write(pcm)
			}
		})
	}
}

func BenchmarkDTMFDetector(b *testing.B) {
	for _, rate := range []float64{8000, 48000} {
		pcm := benchAudio(rate)
		b.Run(itoaF(rate), func(b *testing.B) {
			d := NewDTMFDetector(rate, func(rune) {})
			for b.Loop() {
				d.Write(pcm)
			}
		})
	}
}

func itoaF(r float64) string {
	if r == 8000 {
		return "8kHz"
	}
	return "48kHz"
}
