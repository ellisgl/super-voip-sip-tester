//go:build cgo && !noopus

package codec

import "gopkg.in/hraban/opus.v2"

func opusImpl() (func() (Encoder, error), func() (Decoder, error)) {
	return func() (Encoder, error) {
			e, err := opus.NewEncoder(48000, 1, opus.AppVoIP)
			if err != nil {
				return nil, err
			}
			return opusEnc{e}, nil
		}, func() (Decoder, error) {
			d, err := opus.NewDecoder(48000, 1)
			if err != nil {
				return nil, err
			}
			return opusDec{d}, nil
		}
}

type opusEnc struct{ e *opus.Encoder }

func (e opusEnc) Encode(dst []byte, pcm []int16) (int, error) { return e.e.Encode(pcm, dst) }

type opusDec struct{ d *opus.Decoder }

func (d opusDec) Decode(pcm []int16, payload []byte) (int, error) { return d.d.Decode(payload, pcm) }
