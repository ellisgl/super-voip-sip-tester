//go:build cgo && !noaudio

package audio

import (
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"github.com/gen2brain/malgo"
)

// Available reports whether this build can use audio devices.
func Available() bool { return true }

// The engine opens one miniaudio context on first use, and one device per (kind, name)
// while something uses it. SVST_AUDIO_BACKEND=null selects miniaudio's null backend
// (no hardware: for tests).
var eng = struct {
	sync.Mutex // guards ctx, caps and outs
	ctx        *malgo.AllocatedContext
	caps       map[string]*capDev
	outs       map[string]*outDev
}{caps: map[string]*capDev{}, outs: map[string]*outDev{}}

func audioContext() (*malgo.AllocatedContext, error) {
	if eng.ctx != nil {
		return eng.ctx, nil
	}
	var backends []malgo.Backend
	if os.Getenv("SVST_AUDIO_BACKEND") == "null" {
		backends = []malgo.Backend{malgo.BackendNull}
	}
	ctx, err := malgo.InitContext(backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, fmt.Errorf("audio: %w", err)
	}
	eng.ctx = ctx
	return ctx, nil
}

// Devices lists the inputs and outputs.
func Devices() ([]Device, error) {
	eng.Lock()
	defer eng.Unlock()
	ctx, err := audioContext()
	if err != nil {
		return nil, err
	}
	var out []Device
	for _, k := range []malgo.DeviceType{malgo.Capture, malgo.Playback} {
		infos, err := ctx.Devices(k)
		if err != nil {
			return nil, fmt.Errorf("audio: list devices: %w", err)
		}
		for _, d := range infos {
			out = append(out, Device{Name: d.Name(), Input: k == malgo.Capture, Default: d.IsDefault != 0})
		}
	}
	return out, nil
}

// findID returns the device ID for name ("" = default device: nil).
func findID(ctx *malgo.AllocatedContext, kind malgo.DeviceType, name string) (unsafe.Pointer, error) {
	if name == "" {
		return nil, nil
	}
	infos, err := ctx.Devices(kind)
	if err != nil {
		return nil, err
	}
	for i := range infos {
		if infos[i].Name() == name {
			id := infos[i].ID
			return unsafe.Pointer(&id), nil
		}
	}
	return nil, fmt.Errorf("audio device %q not found", name)
}

func s16(b []byte, n int) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return out
}

// ---- capture ----

type capDev struct {
	name string
	dev  *malgo.Device
	mu   sync.Mutex // guards subs (the device callback reads it)
	subs map[*micSource]bool
}

type micSource struct {
	d    *capDev
	rs   *Resampler
	ring *ring
	rate int
}

// Capture subscribes to an input device; the source yields its audio at rate Hz.
func Capture(name string, rate int) (Source, error) {
	eng.Lock()
	defer eng.Unlock()
	d := eng.caps[name]
	if d == nil {
		ctx, err := audioContext()
		if err != nil {
			return nil, err
		}
		id, err := findID(ctx, malgo.Capture, name)
		if err != nil {
			return nil, err
		}
		d = &capDev{name: name, subs: map[*micSource]bool{}}
		cfg := malgo.DefaultDeviceConfig(malgo.Capture)
		cfg.Capture.Format, cfg.Capture.Channels, cfg.Capture.DeviceID = malgo.FormatS16, 1, id
		cfg.SampleRate = deviceRate
		cfg.PeriodSizeInMilliseconds = 10
		dev, err := malgo.InitDevice(ctx.Context, cfg, malgo.DeviceCallbacks{
			Data: func(_, in []byte, n uint32) {
				pcm := s16(in, int(n))
				d.mu.Lock()
				for s := range d.subs {
					s.ring.push(s.rs.Process(nil, pcm))
				}
				d.mu.Unlock()
			},
		})
		if err != nil {
			return nil, fmt.Errorf("audio input %q: %w", name, err)
		}
		if err := dev.Start(); err != nil {
			dev.Uninit()
			return nil, fmt.Errorf("audio input %q: %w", name, err)
		}
		d.dev = dev
		eng.caps[name] = d
	}
	s := &micSource{d: d, rs: NewResampler(deviceRate, rate), ring: newRing(rate / 2), rate: rate}
	d.mu.Lock()
	d.subs[s] = true
	d.mu.Unlock()
	return s, nil
}

func (s *micSource) Fill(f []int16) { s.ring.pull(f, s.rate/50) }

func (s *micSource) Close() {
	eng.Lock()
	defer eng.Unlock()
	d := s.d
	d.mu.Lock()
	delete(d.subs, s)
	left := len(d.subs)
	d.mu.Unlock()
	if left == 0 && eng.caps[d.name] == d {
		delete(eng.caps, d.name)
		d.dev.Uninit()
	}
}

// ---- playback ----

type outDev struct {
	name    string
	dev     *malgo.Device
	mu      sync.Mutex // guards streams (the device callback mixes them)
	streams map[*Stream]bool
}

// Stream is one line's audio into an output device (mixed with the others).
type Stream struct {
	d    *outDev
	ring *ring
	mu   sync.Mutex // guards rs and in (the line writes, Close stops)
	rs   *Resampler
	in   int
}

// Playback opens a stream on an output device ("" = default).
func Playback(name string) (*Stream, error) {
	eng.Lock()
	defer eng.Unlock()
	d := eng.outs[name]
	if d == nil {
		ctx, err := audioContext()
		if err != nil {
			return nil, err
		}
		id, err := findID(ctx, malgo.Playback, name)
		if err != nil {
			return nil, err
		}
		d = &outDev{name: name, streams: map[*Stream]bool{}}
		cfg := malgo.DefaultDeviceConfig(malgo.Playback)
		cfg.Playback.Format, cfg.Playback.Channels, cfg.Playback.DeviceID = malgo.FormatS16, 1, id
		cfg.SampleRate = deviceRate
		cfg.PeriodSizeInMilliseconds = 10
		mix := make([]int32, 0, deviceRate/10)
		part := make([]int16, 0, deviceRate/10)
		dev, err := malgo.InitDevice(ctx.Context, cfg, malgo.DeviceCallbacks{
			Data: func(out, _ []byte, n uint32) {
				mix = append(mix[:0], make([]int32, n)...)
				part = append(part[:0], make([]int16, n)...)
				d.mu.Lock()
				for s := range d.streams {
					s.ring.pull(part, deviceRate*3/50) // 60 ms of jitter room
					for i, v := range part {
						mix[i] += int32(v)
					}
				}
				d.mu.Unlock()
				for i, v := range mix {
					v = max(min(v, 32767), -32768)
					binary.LittleEndian.PutUint16(out[2*i:], uint16(int16(v)))
				}
			},
		})
		if err != nil {
			return nil, fmt.Errorf("audio output %q: %w", name, err)
		}
		if err := dev.Start(); err != nil {
			dev.Uninit()
			return nil, fmt.Errorf("audio output %q: %w", name, err)
		}
		d.dev = dev
		eng.outs[name] = d
	}
	s := &Stream{d: d, ring: newRing(deviceRate / 2)}
	d.mu.Lock()
	d.streams[s] = true
	d.mu.Unlock()
	return s, nil
}

// Write queues received audio (rate Hz) for playback.
func (s *Stream) Write(pcm []int16, rate int) {
	s.mu.Lock()
	if s.rs == nil || s.in != rate {
		s.rs, s.in = NewResampler(rate, deviceRate), rate
	}
	out := s.rs.Process(nil, pcm)
	s.mu.Unlock()
	s.ring.push(out)
}

// Close removes the stream; the device closes with its last stream.
func (s *Stream) Close() {
	eng.Lock()
	defer eng.Unlock()
	d := s.d
	d.mu.Lock()
	delete(d.streams, s)
	left := len(d.streams)
	d.mu.Unlock()
	if left == 0 && eng.outs[d.name] == d {
		delete(eng.outs, d.name)
		d.dev.Uninit()
	}
}
