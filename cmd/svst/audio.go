package main

import (
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/EllisGL/super-voip-sip-tester/internal/audio"
)

// AudioInfo is what the gear panel needs for the audio settings.
type AudioInfo struct {
	Available bool           `json:"available"` // this build can use devices
	Devices   []audio.Device `json:"devices"`
	Error     string         `json:"error,omitempty"` // devices could not be listed
	RecordDir string         `json:"recordDir"`       // default recordings folder
}

// AudioDevices lists the inputs and outputs. It does not fail: without devices (or
// without audio support) the tone, silence and WAV sources still work.
func (s *PhoneService) AudioDevices() AudioInfo {
	out := AudioInfo{Available: audio.Available(), Devices: []audio.Device{}, RecordDir: filepath.Join(s.dir, "recordings")}
	if !out.Available {
		return out
	}
	d, err := audio.Devices()
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Devices = append(out.Devices, d...)
	return out
}

// PickWAV asks for a WAV file to send; "" when cancelled.
func (s *PhoneService) PickWAV() (string, error) {
	return application.Get().Dialog.OpenFile().SetTitle("Audio to send").
		CanChooseFiles(true).AddFilter("WAV audio (*.wav)", "*.wav").PromptForSingleSelection()
}

// PickFolder asks for a folder (for recordings); "" when cancelled.
func (s *PhoneService) PickFolder() (string, error) {
	return application.Get().Dialog.OpenFile().SetTitle("Recordings folder").
		CanChooseDirectories(true).CanChooseFiles(false).CanCreateDirectories(true).PromptForSingleSelection()
}

// ShowFile opens the file manager at a recording (or a folder).
func (s *PhoneService) ShowFile(path string) error {
	if path == "" {
		path = filepath.Join(s.dir, "recordings")
	}
	fi, err := os.Stat(path)
	if os.IsNotExist(err) && filepath.Ext(path) == "" {
		if err := os.MkdirAll(path, 0o755); err != nil {
			return err
		}
		fi, err = os.Stat(path)
	}
	if err != nil {
		return err
	}
	return application.Get().Env.OpenFileManager(path, !fi.IsDir())
}
