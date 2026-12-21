// Package codec provides the audio codecs Super VoIP SIP Tester can negotiate: PCMU, PCMA,
// G.722, G.729 (Annex A, annexb=no) and Opus. All encoders take 20 ms of mono
// 16-bit PCM at the codec's PCM rate and produce one RTP payload; decoders do the reverse.
package codec

import (
	"fmt"
	"strings"
	"time"

	"github.com/emiago/diago/media"
)

// FrameDur is the packetization time used for every codec.
const FrameDur = 20 * time.Millisecond

// Encoder turns PCM frames into RTP payloads.
type Encoder interface {
	// Encode encodes one frame (FrameSamples() samples) into dst and returns the payload size.
	Encode(dst []byte, pcm []int16) (int, error)
}

// Decoder turns RTP payloads back into PCM.
type Decoder interface {
	// Decode decodes one RTP payload into pcm and returns the number of samples.
	Decode(pcm []int16, payload []byte) (int, error)
}

// Codec describes one codec: its SDP and RTP parameters, and how to make encoders and
// decoders for it. Get one with Lookup or All.
type Codec struct {
	Name        string // SDP encoding name, lower case
	PayloadType uint8
	ClockRate   uint32 // RTP clock (a=rtpmap), which is not always the PCM rate (G.722)
	Channels    int    // a=rtpmap channels (Opus is always signalled as /2)
	FMTP        string
	PCMRate     int // sample rate of the PCM we encode from / decode to

	newEncoder func() (Encoder, error)
	newDecoder func() (Decoder, error)
}

// FrameSamples is how many PCM samples one 20 ms frame holds.
func (c Codec) FrameSamples() int { return c.PCMRate * int(FrameDur/time.Millisecond) / 1000 }

// NewEncoder makes an encoder, or says the codec isn't in this build.
func (c Codec) NewEncoder() (Encoder, error) {
	if c.newEncoder == nil {
		return nil, fmt.Errorf("%s: encoder not available in this build", c.Name)
	}
	return c.newEncoder()
}

// NewDecoder makes a decoder, or says the codec isn't in this build.
func (c Codec) NewDecoder() (Decoder, error) {
	if c.newDecoder == nil {
		return nil, fmt.Errorf("%s: decoder not available in this build", c.Name)
	}
	return c.newDecoder()
}

// Available reports whether the codec can encode and decode in this build (Opus needs cgo).
func (c Codec) Available() bool { return c.newEncoder != nil && c.newDecoder != nil }

// Media returns the diago SDP codec description.
func (c Codec) Media() media.Codec {
	return media.Codec{
		Name:        c.Name,
		PayloadType: c.PayloadType,
		SampleRate:  c.ClockRate,
		SampleDur:   FrameDur,
		NumChannels: c.Channels,
		FMTP:        c.FMTP,
	}
}

var registry = map[string]Codec{}

func register(c Codec) { registry[c.Name] = c }

// Lookup finds a codec by SDP name (case-insensitive; "ulaw"/"alaw" accepted).
func Lookup(name string) (Codec, bool) {
	n := strings.ToLower(name)
	switch n {
	case "ulaw":
		n = "pcmu"
	case "alaw":
		n = "pcma"
	}
	c, ok := registry[n]
	return c, ok
}

// FromMedia maps a negotiated diago codec back to ours.
func FromMedia(m media.Codec) (Codec, bool) { return Lookup(m.Name) }

// All returns every codec in preference order.
func All() []Codec {
	var out []Codec
	for _, n := range []string{"opus", "g722", "pcmu", "pcma", "g729"} {
		if c, ok := registry[n]; ok {
			out = append(out, c)
		}
	}
	return out
}
