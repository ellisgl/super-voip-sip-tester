package codec

import (
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

// Fuzz test: `go test` runs the seeds; `make fuzz` explores. RTP payloads come from the
// far end: each decoder takes any payload, with the buffers the receive loop uses (1500
// bytes in, room for four 48 kHz frames out), keeping its state across packets, and the
// tone detectors take whatever it decodes.
func FuzzDecode(f *testing.F) {
	cs := All()
	for i, c := range cs {
		if !c.Available() {
			continue
		}
		enc, err := c.NewEncoder()
		if err != nil {
			f.Fatal(err)
		}
		pcm := make([]int16, c.FrameSamples())
		for j := range pcm {
			pcm[j] = int16(j * 997)
		}
		buf := make([]byte, 1500)
		n, err := enc.Encode(buf, pcm)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(uint8(i), buf[:n], uint8(3))
	}
	f.Add(uint8(0), []byte{0xff, 0xff, 0xff}, uint8(1))
	f.Fuzz(func(t *testing.T, pick uint8, payload []byte, repeat uint8) {
		if len(payload) > 1500 {
			return
		}
		c := cs[int(pick)%len(cs)]
		if !c.Available() {
			return
		}
		dec, err := c.NewDecoder()
		if err != nil {
			t.Fatal(err)
		}
		pcm := make([]int16, 48000/50*4)
		keys := tone.NewDTMFDetector(float64(c.PCMRate), func(rune) {})
		det := tone.NewBeaconDetector(float64(c.PCMRate))
		for range int(repeat%4) + 1 {
			k, err := dec.Decode(pcm, payload)
			if err != nil || k == 0 {
				continue
			}
			if k < 0 || k > len(pcm) {
				t.Fatalf("%s: %d samples", c.Name, k)
			}
			keys.Write(pcm[:k])
			det.Write(pcm[:k])
		}
	})
}
