package audio

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

// ReadWAV loads a WAV file as mono 16-bit PCM (channels are averaged). It reads PCM
// 8/16/24/32-bit and 32/64-bit float, including WAVE_FORMAT_EXTENSIBLE.
func ReadWAV(path string) (samples []int16, rate int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	samples, rate, err = DecodeWAV(bufio.NewReader(f))
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", path, err)
	}
	return samples, rate, nil
}

// DecodeWAV is ReadWAV for a stream.
func DecodeWAV(r io.Reader) ([]int16, int, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, 0, errors.New("not a WAV file")
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return nil, 0, errors.New("not a WAV file (no RIFF/WAVE header)")
	}
	var (
		format, channels, bits uint16
		rate                   uint32
		haveFmt                bool
	)
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return nil, 0, errors.New("no data chunk")
		}
		id, size := string(ch[0:4]), binary.LittleEndian.Uint32(ch[4:8])
		switch id {
		case "fmt ":
			b := make([]byte, size)
			if _, err := io.ReadFull(r, b); err != nil || size < 16 {
				return nil, 0, errors.New("bad fmt chunk")
			}
			format = binary.LittleEndian.Uint16(b[0:])
			channels = binary.LittleEndian.Uint16(b[2:])
			rate = binary.LittleEndian.Uint32(b[4:])
			bits = binary.LittleEndian.Uint16(b[14:])
			if format == 0xFFFE && size >= 26 { // extensible: the sub-format GUID starts with the tag
				format = binary.LittleEndian.Uint16(b[24:])
			}
			haveFmt = true
		case "data":
			if !haveFmt {
				return nil, 0, errors.New("data before fmt chunk")
			}
			if channels == 0 || rate == 0 {
				return nil, 0, errors.New("bad fmt chunk")
			}
			b, err := io.ReadAll(io.LimitReader(r, int64(size)))
			if err != nil {
				return nil, 0, err
			}
			s, err := decodePCM(b, format, int(channels), int(bits))
			return s, int(rate), err
		default:
			if _, err := io.CopyN(io.Discard, r, int64(size+size%2)); err != nil {
				return nil, 0, errors.New("no data chunk")
			}
		}
	}
}

func decodePCM(b []byte, format uint16, channels, bits int) ([]int16, error) {
	bps := bits / 8
	if bps == 0 {
		return nil, fmt.Errorf("unsupported %d-bit samples", bits)
	}
	var sample func(p []byte) float64 // -1..1
	switch {
	case format == 1 && bits == 8:
		sample = func(p []byte) float64 { return (float64(p[0]) - 128) / 128 }
	case format == 1 && bits == 16:
		sample = func(p []byte) float64 { return float64(int16(binary.LittleEndian.Uint16(p))) / 32768 }
	case format == 1 && bits == 24:
		sample = func(p []byte) float64 {
			v := int32(p[0]) | int32(p[1])<<8 | int32(int8(p[2]))<<16
			return float64(v) / (1 << 23)
		}
	case format == 1 && bits == 32:
		sample = func(p []byte) float64 { return float64(int32(binary.LittleEndian.Uint32(p))) / (1 << 31) }
	case format == 3 && bits == 32:
		sample = func(p []byte) float64 { return float64(math.Float32frombits(binary.LittleEndian.Uint32(p))) }
	case format == 3 && bits == 64:
		sample = func(p []byte) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(p)) }
	default:
		return nil, fmt.Errorf("unsupported WAV format %d, %d-bit (use PCM or float)", format, bits)
	}
	frame := bps * channels
	out := make([]int16, len(b)/frame)
	for i := range out {
		var sum float64
		for c := 0; c < channels; c++ {
			sum += sample(b[i*frame+c*bps:])
		}
		out[i] = clip(sum / float64(channels) * 32767)
	}
	return out, nil
}

// WAVWriter writes 16-bit PCM WAV; the sizes in the header are set on Close.
type WAVWriter struct {
	f        *os.File
	w        *bufio.Writer
	channels int
	bytes    int64
}

// CreateWAV starts a 16-bit PCM file with the given rate and channel count.
func CreateWAV(path string, rate, channels int) (*WAVWriter, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	w := &WAVWriter{f: f, w: bufio.NewWriter(f), channels: channels}
	hdr := make([]byte, 44)
	copy(hdr[0:], "RIFF")
	copy(hdr[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(hdr[16:], 16)
	binary.LittleEndian.PutUint16(hdr[20:], 1)
	binary.LittleEndian.PutUint16(hdr[22:], uint16(channels))
	binary.LittleEndian.PutUint32(hdr[24:], uint32(rate))
	binary.LittleEndian.PutUint32(hdr[28:], uint32(rate*channels*2))
	binary.LittleEndian.PutUint16(hdr[32:], uint16(channels*2))
	binary.LittleEndian.PutUint16(hdr[34:], 16)
	copy(hdr[36:], "data")
	if _, err := w.w.Write(hdr); err != nil {
		f.Close()
		return nil, err
	}
	return w, nil
}

// Write appends interleaved samples.
func (w *WAVWriter) Write(s []int16) error {
	var b [2]byte
	for _, v := range s {
		binary.LittleEndian.PutUint16(b[:], uint16(v))
		if _, err := w.w.Write(b[:]); err != nil {
			return err
		}
	}
	w.bytes += int64(len(s) * 2)
	return nil
}

// Close fixes up the header and closes the file.
func (w *WAVWriter) Close() error {
	if err := w.w.Flush(); err != nil {
		w.f.Close()
		return err
	}
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(36+w.bytes))
	if _, err := w.f.WriteAt(b[:], 4); err != nil {
		w.f.Close()
		return err
	}
	binary.LittleEndian.PutUint32(b[:], uint32(w.bytes))
	if _, err := w.f.WriteAt(b[:], 40); err != nil {
		w.f.Close()
		return err
	}
	return w.f.Close()
}

// WriteWAV writes mono 16-bit samples to a file.
func WriteWAV(path string, samples []int16, rate int) error {
	w, err := CreateWAV(path, rate, 1)
	if err != nil {
		return err
	}
	if err := w.Write(samples); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}
