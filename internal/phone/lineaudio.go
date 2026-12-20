package phone

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/audio"
	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// openLineAudio prepares a call's real audio from the phone's settings: the source
// (opened per codec rate by the transmit loop), the speaker stream and the recording.
// A device that fails is reported and left out; the call goes on with the rest.
func openLineAudio(as config.Audio, phone string, idx int, dir, remote string) (lineAudio, string, error) {
	var io lineAudio
	switch as.Source {
	case audio.SourceSilence, audio.SourceWAV, audio.SourceMic:
		io.src = audio.Spec{Kind: as.Source, File: as.WAVFile, Device: as.Input}
	}
	var errs []error
	if as.Speaker {
		s, err := audio.Playback(as.Output)
		if err != nil {
			errs = append(errs, fmt.Errorf("speaker: %w", err))
		} else {
			io.speaker = s
		}
	}
	var path string
	if as.Record {
		path = recordingPath(as.RecordDir, phone, idx, dir, remote, time.Now())
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		var r *audio.Recorder
		if err == nil {
			r, err = audio.NewRecorder(path)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("recording: %w", err))
			path = ""
		} else {
			io.rec = r
		}
	}
	return io, path, errors.Join(errs...)
}

func (io lineAudio) close() {
	if io.speaker != nil {
		io.speaker.Close()
	}
	if io.rec != nil {
		_ = io.rec.Close()
	}
}

var unsafeFile = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// recordingPath is <dir>/<phone>-L<n>-<yyyymmdd-hhmmss>-<in|out>-<remote user>.wav.
func recordingPath(dir, phone string, idx int, direction, remote string, t time.Time) string {
	who := remote
	if i := strings.Index(who, "sip:"); i >= 0 {
		who = who[i+4:]
	}
	if i := strings.IndexAny(who, "@>;"); i >= 0 {
		who = who[:i]
	}
	name := fmt.Sprintf("%s-L%d-%s-%s-%s", phone, idx+1, t.Format("20060102-150405"), direction, who)
	name = strings.Trim(unsafeFile.ReplaceAllString(name, "_"), "_-.")
	return filepath.Join(dir, name+".wav")
}
