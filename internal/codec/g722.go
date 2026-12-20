package codec

import (
	"fmt"

	"github.com/gotranspile/g722"
)

// G.722 encodes 16 kHz audio, but its RTP clock is 8000 (RFC 3551 §4.5.2).
func init() {
	register(Codec{Name: "g722", PayloadType: 9, ClockRate: 8000, Channels: 1, PCMRate: 16000,
		newEncoder: func() (Encoder, error) { return g722Enc{g722.NewEncoder(g722.Rate64000, 0)}, nil },
		newDecoder: func() (Decoder, error) { return g722Dec{g722.NewDecoder(g722.Rate64000, 0)}, nil }})
}

type g722Enc struct{ e *g722.Encoder }

func (e g722Enc) Encode(dst []byte, pcm []int16) (int, error) {
	if len(dst) < len(pcm)/2 {
		return 0, fmt.Errorf("g722: dst too small")
	}
	return e.e.Encode(dst, pcm), nil
}

type g722Dec struct{ d *g722.Decoder }

func (d g722Dec) Decode(pcm []int16, payload []byte) (int, error) {
	if len(pcm) < len(payload)*2 {
		return 0, fmt.Errorf("g722: pcm buffer too small")
	}
	return d.d.Decode(pcm, payload), nil
}
