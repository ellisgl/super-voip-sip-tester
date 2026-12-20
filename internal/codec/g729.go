package codec

import (
	"fmt"

	"github.com/hunydev/g729"
)

// G.729 Annex A: 10 ms / 80 samples -> 10 bytes. A 20 ms RTP payload holds two frames.
// Annex B (VAD/CNG) is not supported, so we always signal annexb=no.
const (
	g729FrameSamples = 80
	g729FrameBytes   = 10
)

func init() {
	register(Codec{Name: "g729", PayloadType: 18, ClockRate: 8000, Channels: 1, PCMRate: 8000, FMTP: "annexb=no",
		newEncoder: func() (Encoder, error) { return g729Enc{g729.NewEncoder()}, nil },
		newDecoder: func() (Decoder, error) { return g729Dec{g729.NewDecoder()}, nil }})
}

type g729Enc struct{ e *g729.Encoder }

func (e g729Enc) Encode(dst []byte, pcm []int16) (int, error) {
	frames := len(pcm) / g729FrameSamples
	if len(dst) < frames*g729FrameBytes {
		return 0, fmt.Errorf("g729: dst too small")
	}
	for i := range frames {
		if err := e.e.EncodeFrame(pcm[i*g729FrameSamples:(i+1)*g729FrameSamples], dst[i*g729FrameBytes:(i+1)*g729FrameBytes]); err != nil {
			return 0, err
		}
	}
	return frames * g729FrameBytes, nil
}

type g729Dec struct{ d *g729.Decoder }

func (d g729Dec) Decode(pcm []int16, payload []byte) (int, error) {
	// A 2-byte trailer would be an Annex B SID frame; we negotiate annexb=no, so skip it.
	frames := len(payload) / g729FrameBytes
	if len(pcm) < frames*g729FrameSamples {
		return 0, fmt.Errorf("g729: pcm buffer too small")
	}
	for i := range frames {
		if err := d.d.DecodeFrame(payload[i*g729FrameBytes:(i+1)*g729FrameBytes], pcm[i*g729FrameSamples:(i+1)*g729FrameSamples]); err != nil {
			return 0, err
		}
	}
	return frames * g729FrameSamples, nil
}
