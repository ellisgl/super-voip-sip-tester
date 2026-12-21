package phone

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emiago/diago"
	"github.com/emiago/diago/media"
	"github.com/pion/rtcp"

	"github.com/EllisGL/super-voip-sip-tester/internal/audio"
	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
	"github.com/EllisGL/super-voip-sip-tester/internal/quality"
	"github.com/EllisGL/super-voip-sip-tester/internal/tone"
)

// callMedia is the common view of plain RTP/SRTP (DialogMedia) and WebRTC (DialogWebrtc) media.
type callMedia struct {
	cur   atomic.Pointer[mediaCodec] // changes when a re-INVITE picks another codec
	dm    *diago.DialogMedia         // plain RTP/SRTP only (codec changes, early media)
	kind  string                     // rtp | sdes-srtp | dtls-srtp
	r     io.Reader
	w     io.Writer
	pt    func() uint8
	dtmf  dtmfWriter // nil when telephone-event was not negotiated
	rtcp  rtcpSource
	laddr string
	raddr string
	close func() error
}

// mediaCodec is the negotiated audio codec and the payload type we receive it on.
type mediaCodec struct {
	c      codec.Codec
	recvPT uint8
}

func (m *callMedia) codec() *mediaCodec { return m.cur.Load() }

func (m *callMedia) setCodec(mc media.Codec) error {
	c, ok := codec.FromMedia(mc)
	if !ok {
		return errUnsupportedCodec(mc.Name)
	}
	if old := m.cur.Load(); old != nil && old.c.Name == c.Name && old.recvPT == mc.PayloadTypeRecv() {
		return nil
	}
	m.cur.Store(&mediaCodec{c: c, recvPT: mc.PayloadTypeRecv()})
	return nil
}

// refresh follows a media update (re-INVITE): the codec may have changed.
func (m *callMedia) refresh() error {
	if m.dm == nil {
		return nil
	}
	return m.setCodec(media.CodecAudioFromSession(m.dm.MediaSession()))
}

// rtcpSource is implemented by both media.RTPSession and media.RTPSessionWebrtc. diago
// copies the hooks when it forks a session (hold/resume), so they are set once.
type rtcpSource interface {
	OnReadRTCP(func(rtcp.Packet, media.RTPReadStats))
	OnWriteRTCP(func(rtcp.Packet, media.RTPWriteStats))
	ReadStats() media.RTPReadStats
}

func rtpMedia(med *diago.DialogMedia, srtp bool, onDTMF func(rune)) (*callMedia, error) {
	ms := med.MediaSession()
	m := &callMedia{dm: med, kind: "rtp", close: med.Close,
		pt:    func() uint8 { return med.RTPPacketReader.PacketHeader.PayloadType },
		laddr: ms.Laddr.String(), raddr: ms.Raddr.String()}
	if err := m.setCodec(media.CodecAudioFromSession(ms)); err != nil {
		med.Close()
		return nil, err
	}
	if s := med.RTPSession(); s != nil {
		m.rtcp = s
	}
	if srtp {
		m.kind = "sdes-srtp"
	}
	if dr, err := med.AudioReaderDTMF(); err == nil {
		dr.OnDTMF(func(d rune) error { onDTMF(d); return nil })
		m.r = dr
	} else {
		m.r, _ = med.AudioReader()
	}
	if dw, err := med.AudioWriterDTMF(); err == nil {
		m.dtmf, m.w = dw, dw
	} else {
		m.w, _ = med.AudioWriter()
	}
	return m, nil
}

func webrtcMedia(med *diago.DialogWebrtc, onDTMF func(rune)) (*callMedia, error) {
	ms := med.MediaSession()
	m := &callMedia{kind: "dtls-srtp", close: med.Close,
		pt:    func() uint8 { return med.RTPPacketReader.PacketHeader.PayloadType },
		laddr: ms.Laddr, raddr: ms.Raddr} // ICE selected pair (set before the answer completes)
	if err := m.setCodec(ms.Codec()); err != nil {
		med.Close()
		return nil, err
	}
	if s := med.RTPSession(); s != nil {
		m.rtcp = s
	}
	r, err := med.AudioReader()
	if err != nil {
		med.Close()
		return nil, err
	}
	w, err := med.AudioWriter()
	if err != nil {
		med.Close()
		return nil, err
	}
	m.r, m.w = r, w
	// diago's WebRTC DTMF helpers assume payload type 101; PBXs often number
	// telephone-event differently (Asterisk: 104/106), so use the negotiated codec.
	for _, te := range ms.CommonCodecs() {
		if !te.Matches(media.CodecTelephoneEvent8000) {
			continue
		}
		recv := te
		recv.PayloadType = te.PayloadTypeRecv()
		m.r = &dtmfReader{r: media.NewRTPDTMFReader(recv, med.RTPPacketReader, r), on: onDTMF}
		dw := media.NewRTPDTMFWriter(te, med.RTPPacketWriter, w)
		m.dtmf, m.w = dw, dw
		break
	}
	return m, nil
}

type dtmfWriter interface{ WriteDTMF(rune) error }

// dtmfReader passes audio through and reports RFC 4733 digits.
type dtmfReader struct {
	r  *media.RTPDtmfReader
	on func(rune)
}

func (d *dtmfReader) Read(b []byte) (int, error) {
	n, err := d.r.Read(b)
	if err == nil {
		if digit, ok := d.r.ReadDTMF(); ok {
			d.on(digit)
		}
	}
	return n, err
}

// audioCheck sends this line's ID beacon (or queued in-band DTMF), identifies the
// beacon it receives, detects in-band DTMF, and collects RTCP statistics.
type audioCheck struct {
	m       *callMedia
	start   time.Time
	tx, rx  atomic.Int64
	mu      sync.Mutex // guards det and the fields below (receive loop vs. snapshot)
	det     *tone.BeaconDetector
	rxLevel float64 // RMS dBFS of the last decoded frame
	own     int     // our phone index
	firstRx time.Duration
	toneAt  time.Duration
	inband  []rune // keys waiting to be sent in-band
	stats   rtcpStats
	done    chan struct{} // receive loop ended
	txDone  chan struct{} // transmit loop ended
	closed  chan struct{} // sinks closed (recording finished)
	io      lineAudio
	srcErr  string // the source could not be opened (we send silence instead)
}

// lineAudio is what a line sends besides the beacon, and where its audio also goes.
type lineAudio struct {
	src     audio.Spec      // Kind "" = the ID beacon
	speaker *audio.Stream   // nil: no playback
	rec     *audio.Recorder // nil: not recording
}

func (io lineAudio) sourceName() string {
	if io.src.Kind == "" {
		return audio.SourceTone
	}
	return io.src.Kind
}

type rtcpStats struct {
	sent, recv             int
	rxFraction, txFraction float64 // 0..1 over the last report interval
	rxLost, txLost         int64
	rxJitter, txJitter     float64 // ms
}

// startAudio runs the audio check. phone and line select the beacon; onInband
// receives in-band DTMF keys.
func startAudio(ctx context.Context, m *callMedia, phone, line int, io lineAudio, onInband func(rune)) (*audioCheck, error) {
	first := m.codec()
	enc, err := first.c.NewEncoder()
	if err != nil {
		return nil, err
	}
	dec, err := first.c.NewDecoder()
	if err != nil {
		return nil, err
	}
	a := &audioCheck{m: m, start: time.Now(), det: tone.NewBeaconDetector(float64(first.c.PCMRate)), rxLevel: -150, own: phone,
		done: make(chan struct{}), txDone: make(chan struct{}), closed: make(chan struct{}), io: io}
	a.hookRTCP()

	// The sinks close once both directions have stopped (the recording is then complete).
	go func() {
		<-a.done
		<-a.txDone
		if io.speaker != nil {
			io.speaker.Close()
		}
		if io.rec != nil {
			_ = io.rec.Close()
		}
		close(a.closed)
	}()

	go func() { // transmit; the RTP writer paces at one frame per 20 ms
		defer close(a.txDone)
		cur := first
		rate := float64(cur.c.PCMRate)
		var src audio.Source // the configured source; nil: the beacon
		openSource := func() func([]int16) {
			if src != nil {
				src.Close()
				src = nil
			}
			if io.src.Kind == "" {
				b := tone.NewBeacon(phone, line, rate, 0.3)
				return b.Fill
			}
			s, err := audio.Open(io.src, int(rate))
			if err != nil {
				a.mu.Lock()
				a.srcErr = err.Error()
				a.mu.Unlock()
				return func(f []int16) { clear(f) }
			}
			src = s
			return s.Fill
		}
		fill := openSource()
		defer func() {
			if src != nil {
				src.Close()
			}
		}()
		keys := &tone.DTMFGen{Rate: rate, Amplitude: 0.2} // zero value: no key in progress
		frame := make([]int16, cur.c.FrameSamples())
		buf := make([]byte, 1500)
		for ctx.Err() == nil {
			if now := m.codec(); now != cur { // codec changed by a re-INVITE
				e, err := now.c.NewEncoder()
				if err != nil {
					return
				}
				cur, enc, rate = now, e, float64(now.c.PCMRate)
				fill = openSource()
				keys = &tone.DTMFGen{Rate: rate, Amplitude: 0.2}
				frame = make([]int16, cur.c.FrameSamples())
			}
			a.fillFrame(frame, fill, keys)
			if io.rec != nil {
				io.rec.Tx(frame, int(rate))
			}
			n, err := enc.Encode(buf, frame)
			if err != nil {
				return
			}
			if _, err := m.w.Write(buf[:n]); err != nil {
				return
			}
			a.tx.Add(1)
		}
	}()

	go func() { // receive until the media is closed
		defer close(a.done)
		cur := first
		buf := make([]byte, 1500)
		pcm := make([]int16, 48000/50*4) // room for 4 frames at the highest PCM rate
		keys := tone.NewDTMFDetector(float64(cur.c.PCMRate), onInband)
		for {
			n, err := m.r.Read(buf)
			if err != nil {
				return
			}
			if a.rx.Add(1) == 1 {
				a.mu.Lock()
				a.firstRx = max(time.Since(a.start), time.Millisecond) // 0 means "none yet"
				a.mu.Unlock()
			}
			if now := m.codec(); now != cur { // codec changed: restart decoding and detection
				d, err := now.c.NewDecoder()
				if err != nil {
					return
				}
				cur, dec = now, d
				rate := float64(cur.c.PCMRate)
				keys = tone.NewDTMFDetector(rate, onInband)
				a.mu.Lock()
				a.det = tone.NewBeaconDetector(rate)
				a.mu.Unlock()
			}
			if m.pt != nil && m.pt() != cur.recvPT {
				continue
			}
			k, err := dec.Decode(pcm, buf[:n])
			if err != nil || k == 0 {
				continue
			}
			keys.Write(pcm[:k])
			if io.speaker != nil {
				io.speaker.Write(pcm[:k], cur.c.PCMRate)
			}
			if io.rec != nil {
				io.rec.Rx(pcm[:k], cur.c.PCMRate)
			}
			a.mu.Lock()
			a.det.Write(pcm[:k])
			a.rxLevel = tone.RMSDB(pcm[:k])
			if a.toneAt == 0 && a.det.Heard().Clear() {
				a.toneAt = max(time.Since(a.start), time.Millisecond)
			}
			a.mu.Unlock()
		}
	}()
	return a, nil
}

// fillFrame renders the next frame: queued in-band DTMF first, else the source.
func (a *audioCheck) fillFrame(frame []int16, source func([]int16), keys *tone.DTMFGen) {
	for i := 0; i < len(frame); {
		if keys.Done() {
			a.mu.Lock()
			var next rune
			if len(a.inband) > 0 {
				next, a.inband = a.inband[0], a.inband[1:]
			}
			a.mu.Unlock()
			if next == 0 || !keys.Start(next) {
				source(frame[i:])
				return
			}
		}
		// Render the key sample by sample until it is done, then continue with the rest.
		keys.Fill(frame[i : i+1])
		i++
	}
}

// sendInband queues keys to be sent as audio tones.
func (a *audioCheck) sendInband(keys []rune) {
	a.mu.Lock()
	a.inband = append(a.inband, keys...)
	a.mu.Unlock()
}

func (a *audioCheck) hookRTCP() {
	src := a.m.rtcp
	if src == nil {
		return
	}
	clock := func() float64 { return float64(a.m.codec().c.ClockRate) }
	// Reports we send describe what we receive; reports we get describe what the far end receives.
	src.OnWriteRTCP(func(p rtcp.Packet, _ media.RTPWriteStats) {
		rr := firstReport(p)
		a.mu.Lock()
		a.stats.sent++
		if rr != nil {
			a.stats.rxFraction = float64(rr.FractionLost) / 256
			a.stats.rxLost = int64(rr.TotalLost)
			a.stats.rxJitter = float64(rr.Jitter) / clock() * 1000
		}
		a.mu.Unlock()
	})
	src.OnReadRTCP(func(p rtcp.Packet, _ media.RTPReadStats) {
		rr := firstReport(p)
		a.mu.Lock()
		a.stats.recv++
		if rr != nil {
			a.stats.txFraction = float64(rr.FractionLost) / 256
			a.stats.txLost = int64(rr.TotalLost)
			a.stats.txJitter = float64(rr.Jitter) / clock() * 1000
		}
		a.mu.Unlock()
	})
}

func firstReport(p rtcp.Packet) *rtcp.ReceptionReport {
	switch r := p.(type) {
	case *rtcp.SenderReport:
		if len(r.Reports) > 0 {
			return &r.Reports[0]
		}
	case *rtcp.ReceiverReport:
		if len(r.Reports) > 0 {
			return &r.Reports[0]
		}
	}
	return nil
}

func (a *audioCheck) snapshot() (*Audio, *Quality, Timing) {
	a.mu.Lock()
	h := a.det.Heard()
	lvl, st := a.rxLevel, a.stats
	firstRx, toneAt := a.firstRx, a.toneAt
	srcErr := a.srcErr
	a.mu.Unlock()

	name := a.m.codec().c.Name
	out := &Audio{Codec: name, Media: a.m.kind, TxPackets: a.tx.Load(), RxPackets: a.rx.Load(),
		HearIndex: -1, HearLine: -1, LevelDB: h.LevelDB, Source: a.io.sourceName(), SourceError: srcErr}
	switch {
	case out.RxPackets == 0:
		out.Status = "waiting"
	case h.Clear():
		out.Status = "tone"
		out.HearIndex, out.HearLine = h.Phone, h.Line
		out.HearOwn = h.Phone == tone.IDIndex(a.own)
	case lvl < -60:
		out.Status = "silent"
	default:
		out.Status = "noise"
	}

	q := &Quality{Local: a.m.laddr, Remote: a.m.raddr, RTCPSent: st.sent, RTCPRecv: st.recv}
	if st.sent > 0 {
		q.RxLossPct, q.RxLost, q.RxJitterMS = st.rxFraction*100, st.rxLost, st.rxJitter
	}
	if st.recv > 0 {
		q.TxLossPct, q.TxLost, q.TxJitterMS = st.txFraction*100, st.txLost, st.txJitter
	}
	if a.m.rtcp != nil {
		q.RTTMS = float64(a.m.rtcp.ReadStats().RTT.Microseconds()) / 1000
	}
	if st.sent > 0 {
		_, q.RxMOS = quality.Estimate(quality.Input{Codec: name, LossPct: q.RxLossPct, JitterMS: q.RxJitterMS, RTTMS: q.RTTMS})
	}
	if st.recv > 0 {
		_, q.TxMOS = quality.Estimate(quality.Input{Codec: name, LossPct: q.TxLossPct, JitterMS: q.TxJitterMS, RTTMS: q.RTTMS})
	}
	return out, q, Timing{FirstRTPMS: firstRx.Milliseconds(), ToneMS: toneAt.Milliseconds()}
}
