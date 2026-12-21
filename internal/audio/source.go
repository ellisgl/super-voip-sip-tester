package audio

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

// Source kinds (config.AudioSettings.Source). "" and "tone" are the ID beacon, which
// the phone package generates itself.
const (
	SourceTone    = "tone"
	SourceSilence = "silence"
	SourceWAV     = "wav"
	SourceMic     = "mic"
)

// ErrUnavailable: this build has no audio device support (no cgo, or the noaudio tag).
var ErrUnavailable = errors.New("audio devices are not available in this build")

// Source produces the audio a line sends, one frame at a time, at a fixed rate.
type Source interface {
	Fill(frame []int16)
	Close()
}

// Spec selects a source.
type Spec struct {
	Kind   string // silence | wav | mic
	File   string // wav
	Device string // mic: capture device name ("" = default)
}

// Open makes a source at rate Hz.
func Open(s Spec, rate int) (Source, error) {
	switch s.Kind {
	case SourceSilence:
		return silence{}, nil
	case SourceWAV:
		pcm, err := wavAt(s.File, rate)
		if err != nil {
			return nil, err
		}
		if len(pcm) == 0 {
			return nil, fmt.Errorf("%s: no audio", s.File)
		}
		return &wavSource{pcm: pcm}, nil
	case SourceMic:
		return Capture(s.Device, rate)
	}
	return nil, fmt.Errorf("unknown audio source %q", s.Kind)
}

type silence struct{}

func (silence) Fill(f []int16) { clear(f) }
func (silence) Close()         {}

// wavSource loops a file.
type wavSource struct {
	pcm []int16
	pos int
}

func (w *wavSource) Fill(f []int16) {
	for i := range f {
		f[i] = w.pcm[w.pos]
		w.pos = (w.pos + 1) % len(w.pcm)
	}
}

func (w *wavSource) Close() {}

// Files are decoded once and kept per (path, modification time, rate): many lines may
// play the same file.
var wavCache = struct {
	sync.Mutex // guards m
	m          map[string][]int16
}{m: map[string][]int16{}}

func wavAt(path string, rate int) ([]int16, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%s|%d|%d", path, fi.ModTime().UnixNano(), rate)
	wavCache.Lock()
	defer wavCache.Unlock()
	if pcm, ok := wavCache.m[key]; ok {
		return pcm, nil
	}
	pcm, in, err := ReadWAV(path)
	if err != nil {
		return nil, err
	}
	if len(wavCache.m) > 32 {
		wavCache.m = map[string][]int16{}
	}
	pcm = Resample(pcm, in, rate)
	wavCache.m[key] = pcm
	return pcm, nil
}

// ---- sinks ----

// Recorder writes a call to a stereo WAV file: left what we send, right what we receive,
// at 16 kHz. The two directions arrive separately; when one runs more than half a
// second ahead (e.g. no packets come in), the other is padded with silence.
type Recorder struct {
	mu     sync.Mutex // guards everything below: both directions write from their own goroutines
	w      *WAVWriter
	path   string
	rate   int
	tx, rx []int16
	txRS   *Resampler
	rxRS   *Resampler
	txIn   int
	rxIn   int
	err    error
	closed bool
}

// RecordRate is the sample rate of recordings.
const RecordRate = 16000

// NewRecorder creates the file (and its folder).
func NewRecorder(path string) (*Recorder, error) {
	w, err := CreateWAV(path, RecordRate, 2)
	if err != nil {
		return nil, err
	}
	return &Recorder{w: w, path: path, rate: RecordRate}, nil
}

// Path is the WAV file being written.
func (r *Recorder) Path() string { return r.path }

// Tx records a frame we sent (at rate Hz).
func (r *Recorder) Tx(pcm []int16, rate int) { r.add(pcm, rate, true) }

// Rx records a frame we received (at rate Hz).
func (r *Recorder) Rx(pcm []int16, rate int) { r.add(pcm, rate, false) }

func (r *Recorder) add(pcm []int16, rate int, tx bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.err != nil {
		return
	}
	rs, in, buf := &r.rxRS, &r.rxIn, &r.rx
	if tx {
		rs, in, buf = &r.txRS, &r.txIn, &r.tx
	}
	if *rs == nil || *in != rate { // first frame, or the codec rate changed
		*rs, *in = NewResampler(rate, r.rate), rate
	}
	*buf = (*rs).Process(*buf, pcm)
	r.flush(false)
}

func (r *Recorder) flush(all bool) {
	lead := r.rate / 2
	if all {
		lead = 0
	}
	for len(r.tx) > len(r.rx)+lead {
		r.rx = append(r.rx, make([]int16, len(r.tx)-len(r.rx)-lead)...)
	}
	for len(r.rx) > len(r.tx)+lead {
		r.tx = append(r.tx, make([]int16, len(r.rx)-len(r.tx)-lead)...)
	}
	n := min(len(r.tx), len(r.rx))
	if n == 0 {
		return
	}
	frame := make([]int16, 2*n)
	for i := 0; i < n; i++ {
		frame[2*i], frame[2*i+1] = r.tx[i], r.rx[i]
	}
	r.tx, r.rx = r.tx[n:], r.rx[n:]
	r.err = r.w.Write(frame)
}

// Close writes what is left and finishes the file.
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return r.err
	}
	r.closed = true
	if r.err == nil {
		r.flush(true)
	}
	if err := r.w.Close(); r.err == nil {
		r.err = err
	}
	return r.err
}

// ring is a bounded sample FIFO shared by a device callback and a line.
type ring struct {
	mu   sync.Mutex // guards buf and wait
	buf  []int16
	max  int
	wait bool // a reader underran: refill some before playing again (avoids crackle)
}

func newRing(max int) *ring { return &ring{max: max} }

func (r *ring) push(s []int16) {
	r.mu.Lock()
	r.buf = append(r.buf, s...)
	if over := len(r.buf) - r.max; over > 0 { // reader too slow: drop the oldest
		r.buf = r.buf[over:]
	}
	r.mu.Unlock()
}

// pull fills f; missing samples are silence. prime is how much to collect after an
// underrun before playing again.
func (r *ring) pull(f []int16, prime int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.wait && len(r.buf) < prime {
		clear(f)
		return
	}
	r.wait = false
	n := copy(f, r.buf)
	r.buf = r.buf[n:]
	if n < len(f) {
		clear(f[n:])
		r.wait = true
	}
}

// Device is an audio input or output.
type Device struct {
	Name    string `json:"name"`
	Input   bool   `json:"input"`
	Default bool   `json:"default"`
}

// deviceRate is what capture and playback devices run at; miniaudio converts.
const deviceRate = 48000
