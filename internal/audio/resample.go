// Package audio is the optional real-audio layer: WAV files, microphone and speaker
// (miniaudio through malgo), call recording, and the resampling between them and the
// codecs' PCM rates. Nothing here is needed for the automated checks: without cgo (or
// with the noaudio tag) the device functions report ErrUnavailable.
package audio

import "math"

// Resampler converts a mono 16-bit stream between sample rates. Downsampling runs a
// windowed-sinc low-pass first, so a 48 kHz microphone does not alias into 8 kHz G.711.
// It keeps state between calls, so audio can be fed in pieces.
type Resampler struct {
	in, out int
	step    float64 // input samples per output sample
	pos     float64 // next output position, relative to hist[0]
	hist    []float64
	fir     []float64 // low-pass taps (nil when not downsampling)
	firHist []float64
}

// NewResampler converts from rate in to rate out (Hz).
func NewResampler(in, out int) *Resampler {
	r := &Resampler{in: in, out: out, step: float64(in) / float64(out)}
	if out < in {
		r.fir = lowpass(33, 0.45*float64(out)/float64(in))
		r.firHist = make([]float64, len(r.fir)-1)
	}
	return r
}

// lowpass returns a Blackman-windowed sinc filter; cutoff is a fraction of the input rate.
func lowpass(taps int, cutoff float64) []float64 {
	h := make([]float64, taps)
	m := float64(taps - 1)
	var sum float64
	for i := range h {
		x := float64(i) - m/2
		s := 2 * cutoff
		if x != 0 {
			s = math.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
		}
		w := 0.42 - 0.5*math.Cos(2*math.Pi*float64(i)/m) + 0.08*math.Cos(4*math.Pi*float64(i)/m)
		h[i] = s * w
		sum += h[i]
	}
	for i := range h {
		h[i] /= sum
	}
	return h
}

// Process converts src and appends the result to dst.
func (r *Resampler) Process(dst, src []int16) []int16 {
	if r.in == r.out {
		return append(dst, src...)
	}
	buf := r.hist
	for _, s := range src {
		v := float64(s)
		if r.fir != nil {
			r.firHist = append(r.firHist, v)
			var acc float64
			for i, c := range r.fir {
				acc += c * r.firHist[i]
			}
			r.firHist = r.firHist[1:]
			v = acc
		}
		buf = append(buf, v)
	}
	for r.pos+1 < float64(len(buf)) {
		i := int(r.pos)
		f := r.pos - float64(i)
		dst = append(dst, clip(buf[i]*(1-f)+buf[i+1]*f))
		r.pos += r.step
	}
	// Keep the samples the next call still interpolates from.
	keep := int(r.pos)
	if keep > len(buf) {
		keep = len(buf)
	}
	r.pos -= float64(keep)
	r.hist = append(r.hist[:0:0], buf[keep:]...)
	return dst
}

// Resample converts a whole buffer.
func Resample(src []int16, in, out int) []int16 {
	if in == out {
		return append([]int16(nil), src...)
	}
	r := NewResampler(in, out)
	dst := r.Process(make([]int16, 0, len(src)*out/in+2), src)
	// Flush the filter delay with silence so the end is not cut short.
	if r.fir != nil {
		dst = r.Process(dst, make([]int16, len(r.fir)/2))
	}
	return dst
}

func clip(v float64) int16 {
	switch {
	case v > math.MaxInt16:
		return math.MaxInt16
	case v < math.MinInt16:
		return math.MinInt16
	}
	return int16(math.Round(v))
}
