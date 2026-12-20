package audio

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func sine(freq float64, rate, n int, amp float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * 32767 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return out
}

// power of freq in pcm (Goertzel), relative to the signal's total power.
func share(pcm []int16, rate int, freq float64) float64 {
	k := 2 * math.Cos(2*math.Pi*freq/float64(rate))
	var s1, s2, total float64
	for _, v := range pcm {
		x := float64(v)
		s1, s2 = x+k*s1-s2, s1
		total += x * x
	}
	p := s1*s1 + s2*s2 - k*s1*s2
	return p / (total * float64(len(pcm)) / 2)
}

func TestResample(t *testing.T) {
	// 1 kHz survives 48k -> 8k; 6 kHz (above the new Nyquist) must not alias to 2 kHz.
	in := append(sine(1000, 48000, 48000, 0.4), make([]int16, 0)...)
	out := Resample(in, 48000, 8000)
	if n := len(out); n < 7990 || n > 8010 {
		t.Fatalf("length %d", n)
	}
	if s := share(out[400:], 8000, 1000); s < 0.9 {
		t.Errorf("1 kHz kept only %.2f", s)
	}
	alias := Resample(sine(6000, 48000, 48000, 0.4), 48000, 8000)
	var rms float64
	for _, v := range alias[400:] {
		rms += float64(v) * float64(v)
	}
	rms = math.Sqrt(rms / float64(len(alias)-400))
	if rms > 32767*0.4*0.05 { // > -26 dB of the input left: aliasing
		t.Errorf("6 kHz leaked through: rms %.0f", rms)
	}
	// Up and in pieces equals one go (state is kept between calls).
	up := NewResampler(8000, 16000)
	var pieces []int16
	src := sine(440, 8000, 800, 0.5)
	for i := 0; i < len(src); i += 160 {
		pieces = up.Process(pieces, src[i:i+160])
	}
	if whole := Resample(src, 8000, 16000); len(pieces) < len(whole)-2 || !bytes.Equal(i16b(pieces[:1500]), i16b(whole[:1500])) {
		t.Errorf("piecewise differs: %d vs %d", len(pieces), len(whole))
	}
}

func i16b(s []int16) []byte {
	b := make([]byte, 2*len(s))
	for i, v := range s {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}

func TestWAVRoundTripAndFormats(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.wav")
	src := sine(500, 16000, 1600, 0.5)
	if err := WriteWAV(p, src, 16000); err != nil {
		t.Fatal(err)
	}
	got, rate, err := ReadWAV(p)
	if err != nil || rate != 16000 || !bytes.Equal(i16b(got), i16b(src)) {
		t.Fatalf("round trip: %v rate %d len %d", err, rate, len(got))
	}
	// Stereo float32 with an extra chunk before data.
	var b bytes.Buffer
	data := new(bytes.Buffer)
	for i := 0; i < 100; i++ {
		binary.Write(data, binary.LittleEndian, float32(0.5))
		binary.Write(data, binary.LittleEndian, float32(-0.5+float64(i)/100))
	}
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(4+8+16+8+4+8+data.Len()))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(3), uint16(2), uint32(44100), uint32(44100 * 8), uint16(8), uint16(32)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("LIST")
	binary.Write(&b, binary.LittleEndian, uint32(4))
	b.WriteString("INFO")
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(data.Len()))
	b.Write(data.Bytes())
	got, rate, err = DecodeWAV(&b)
	if err != nil || rate != 44100 || len(got) != 100 || got[0] != 0 || got[99] < 16000 {
		t.Fatalf("float stereo: %v %d %d %v", err, rate, len(got), got[:min(3, len(got))])
	}
	if _, _, err := DecodeWAV(bytes.NewReader([]byte("RIFF....WAVEdata"))); err == nil {
		t.Error("garbage accepted")
	}
}

func TestSources(t *testing.T) {
	p := filepath.Join(t.TempDir(), "loop.wav")
	WriteWAV(p, []int16{1, 2, 3}, 8000)
	s, err := Open(Spec{Kind: SourceWAV, File: p}, 8000)
	if err != nil {
		t.Fatal(err)
	}
	f := make([]int16, 7)
	s.Fill(f)
	if want := []int16{1, 2, 3, 1, 2, 3, 1}; !bytes.Equal(i16b(f), i16b(want)) {
		t.Errorf("loop %v", f)
	}
	z, _ := Open(Spec{Kind: SourceSilence}, 8000)
	z.Fill(f)
	if f[0] != 0 || f[6] != 0 {
		t.Error("silence")
	}
	if _, err := Open(Spec{Kind: SourceWAV, File: p + ".missing"}, 8000); !os.IsNotExist(err) {
		t.Errorf("missing file: %v", err)
	}
}

func TestRecorder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "call.wav")
	r, err := NewRecorder(p)
	if err != nil {
		t.Fatal(err)
	}
	// One second sent at 8 kHz, only 0.2 s received at 48 kHz.
	for i := 0; i < 50; i++ {
		r.Tx(sine(400, 8000, 160, 0.5), 8000)
		if i < 10 {
			r.Rx(sine(1000, 48000, 960, 0.5), 48000)
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b[0:4]) != "RIFF" || binary.LittleEndian.Uint16(b[22:]) != 2 || binary.LittleEndian.Uint32(b[24:]) != RecordRate {
		t.Fatalf("header % x", b[:44])
	}
	frames := int(binary.LittleEndian.Uint32(b[40:])) / 4
	if frames < RecordRate*95/100 || frames > RecordRate*105/100 {
		t.Errorf("%d frames, want about 1 s", frames)
	}
	left, right := make([]int16, frames), make([]int16, frames)
	for i := 0; i < frames; i++ {
		left[i] = int16(binary.LittleEndian.Uint16(b[44+4*i:]))
		right[i] = int16(binary.LittleEndian.Uint16(b[46+4*i:]))
	}
	if s := share(left[800:8000], RecordRate, 400); s < 0.9 {
		t.Errorf("left (tx) 400 Hz share %.2f", s)
	}
	if s := share(right[800:3000], RecordRate, 1000); s < 0.9 {
		t.Errorf("right (rx) 1 kHz share %.2f", s)
	}
}
