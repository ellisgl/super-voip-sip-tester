package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"

	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

const (
	callerHz = 700.0
	calleeHz = 1300.0
)

type audioResult struct {
	codec     string
	kind      string // rtp, sdes-srtp, dtls-srtp
	tone      tone.Result
	sent, rcv int64 // RTP packets
	skipped   int64 // non-audio payload types (DTMF/CN) or decode errors
}

func (r audioResult) String() string {
	return fmt.Sprintf("%s/%s tx=%d rx=%d hear=%.0fdB self=%.0fdB", r.codec, r.kind, r.sent, r.rcv, r.tone.WantDB, r.tone.OtherDB)
}

// audioLoop sends sendHz and listens for wantHz on an established call until ctx ends.
// payloadType returns the payload type of the packet just read (nil = do not filter);
// packets not matching wantPT (DTMF, CN) are counted but not decoded.
// The receive side keeps running until the reader fails (media closed); call done() after closing media.
type audioLoop struct {
	c       codec.Codec
	det     *tone.Detector
	sent    atomic.Int64
	rcv     atomic.Int64
	skipped atomic.Int64
	rxDone  chan struct{}
	txDone  chan struct{}
	err     error
}

func startAudio(ctx context.Context, c codec.Codec, r io.Reader, w io.Writer, wantPT uint8, payloadType func() uint8, sendHz, wantHz float64) (*audioLoop, error) {
	enc, err := c.NewEncoder()
	if err != nil {
		return nil, err
	}
	dec, err := c.NewDecoder()
	if err != nil {
		return nil, err
	}
	a := &audioLoop{c: c, det: tone.NewDetector(float64(c.PCMRate), wantHz, sendHz), rxDone: make(chan struct{}), txDone: make(chan struct{})}

	go func() { // transmit: the diago RTP writer paces at one frame per 20 ms
		defer close(a.txDone)
		gen := &tone.Generator{Freq: sendHz, Rate: float64(c.PCMRate), Amplitude: 0.3}
		frame := make([]int16, c.FrameSamples())
		buf := make([]byte, 1500)
		for ctx.Err() == nil {
			gen.Fill(frame)
			n, err := enc.Encode(buf, frame)
			if err != nil {
				a.err = err
				return
			}
			if _, err := w.Write(buf[:n]); err != nil {
				if ctx.Err() == nil {
					a.err = fmt.Errorf("rtp write: %w", err)
				}
				return
			}
			a.sent.Add(1)
		}
	}()

	go func() { // receive
		defer close(a.rxDone)
		buf := make([]byte, 1500)
		pcm := make([]int16, c.FrameSamples()*4)
		for {
			n, err := r.Read(buf)
			if err != nil {
				if !errors.Is(err, io.EOF) && ctx.Err() == nil {
					a.err = fmt.Errorf("rtp read: %w", err)
				}
				return
			}
			a.rcv.Add(1)
			if payloadType != nil && payloadType() != wantPT {
				a.skipped.Add(1)
				continue
			}
			m, err := dec.Decode(pcm, buf[:n])
			if err != nil {
				a.skipped.Add(1)
				continue
			}
			a.det.Write(pcm[:m])
		}
	}()
	return a, nil
}

// result waits for both directions to stop (media must be closed first).
func (a *audioLoop) result() (audioResult, error) {
	<-a.txDone
	<-a.rxDone
	return audioResult{codec: a.c.Name, tone: a.det.Result(), sent: a.sent.Load(), rcv: a.rcv.Load(), skipped: a.skipped.Load()}, a.err
}
