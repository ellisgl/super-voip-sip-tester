package codec

import "github.com/zaf/g711"

func init() {
	register(Codec{Name: "pcmu", PayloadType: 0, ClockRate: 8000, Channels: 1, PCMRate: 8000,
		newEncoder: func() (Encoder, error) { return g711Codec{law: 'u'}, nil },
		newDecoder: func() (Decoder, error) { return g711Codec{law: 'u'}, nil }})
	register(Codec{Name: "pcma", PayloadType: 8, ClockRate: 8000, Channels: 1, PCMRate: 8000,
		newEncoder: func() (Encoder, error) { return g711Codec{law: 'a'}, nil },
		newDecoder: func() (Decoder, error) { return g711Codec{law: 'a'}, nil }})
}

type g711Codec struct{ law byte }

func (c g711Codec) Encode(dst []byte, pcm []int16) (int, error) {
	n := min(len(dst), len(pcm))
	for i := range n {
		if c.law == 'u' {
			dst[i] = g711.EncodeUlawFrame(pcm[i])
		} else {
			dst[i] = g711.EncodeAlawFrame(pcm[i])
		}
	}
	return n, nil
}

func (c g711Codec) Decode(pcm []int16, payload []byte) (int, error) {
	n := min(len(pcm), len(payload))
	for i := range n {
		if c.law == 'u' {
			pcm[i] = g711.DecodeUlawFrame(payload[i])
		} else {
			pcm[i] = g711.DecodeAlawFrame(payload[i])
		}
	}
	return n, nil
}
