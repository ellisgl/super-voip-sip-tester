//go:build !cgo || noaudio

package audio

// Available reports whether this build can use audio devices.
func Available() bool { return false }

// Devices lists the inputs and outputs.
func Devices() ([]Device, error) { return nil, ErrUnavailable }

// Capture subscribes to an input device.
func Capture(string, int) (Source, error) { return nil, ErrUnavailable }

// Stream is one line's audio into an output device.
type Stream struct{}

// Playback opens a stream on an output device.
func Playback(string) (*Stream, error) { return nil, ErrUnavailable }

// Write does nothing: this build has no audio devices.
func (*Stream) Write([]int16, int) {}

// Close does nothing: this build has no audio devices.
func (*Stream) Close() {}
