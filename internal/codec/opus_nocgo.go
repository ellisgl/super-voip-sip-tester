//go:build !cgo || noopus

package codec

func opusImpl() (func() (Encoder, error), func() (Decoder, error)) { return nil, nil }
