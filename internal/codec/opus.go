package codec

// Opus is always signalled as opus/48000/2 (RFC 7587); we encode and decode mono at 48 kHz.
// The implementation needs libopus through cgo (opus_cgo.go); without it the codec
// is registered but not Available().
func init() {
	c := Codec{Name: "opus", PayloadType: 96, ClockRate: 48000, Channels: 2, PCMRate: 48000,
		FMTP: "useinbandfec=1"}
	c.newEncoder, c.newDecoder = opusImpl()
	register(c)
}
