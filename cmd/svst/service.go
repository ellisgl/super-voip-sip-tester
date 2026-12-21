package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/EllisGL/super-voip-sip-tester/internal/app"
	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/pbxapi"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/siplog"
)

// PhoneService is the API the UI calls. Every method maps to app.Manager.
type PhoneService struct {
	m      *app.Manager
	emit   app.Emitter
	log    *slog.Logger
	cfgDir string
	dir    string // the config folder in use
	scen   scenarioRunner
}

// SaveResult is returned by profile/account saves: the saved item's ID and the phones
// that use it (the UI offers to re-apply them).
type SaveResult struct {
	ID       string   `json:"id"`
	Affected []string `json:"affected"`
}

func (s *PhoneService) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	dir := s.cfgDir
	if dir == "" {
		d, err := config.DefaultDir()
		if err != nil {
			return err
		}
		dir = d
	}
	s.dir = dir
	secrets, err := config.OpenSecrets(dir)
	if err != nil {
		return err
	}
	store, err := config.Open(dir, secrets)
	if err != nil {
		return err
	}
	s.m = app.NewManager(store, s.emit, s.log)
	s.m.Start()
	return nil
}

func (s *PhoneService) ServiceShutdown() error {
	s.StopScenarios()
	if s.m != nil {
		s.m.Shutdown()
	}
	return nil
}

func (s *PhoneService) ready() error {
	if s.m == nil {
		return fmt.Errorf("not started")
	}
	return nil
}

// ---- views ----

func (s *PhoneService) Config() (app.ConfigView, error) {
	if err := s.ready(); err != nil {
		return app.ConfigView{}, err
	}
	return s.m.Config(), nil
}

func (s *PhoneService) Phones() ([]phone.State, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	return append([]phone.State{}, s.m.Phones()...), nil
}

// ---- workspace ----

func (s *PhoneService) AddPhone() (config.PhoneSlot, error) { return s.m.AddPhone() }
func (s *PhoneService) RemovePhone(id string) error         { return s.m.RemovePhone(id) }
func (s *PhoneService) MovePhone(id string, to int) error   { return s.m.MovePhone(id, to) }
func (s *PhoneService) ConfigurePhone(slot config.PhoneSlot) error {
	return s.m.ConfigurePhone(slot)
}
func (s *PhoneService) Reapply(id string) error           { return s.m.Reapply(id) }
func (s *PhoneService) Connect(id string) error           { return s.m.Connect(id) }
func (s *PhoneService) Disconnect(id string) error        { return s.m.Disconnect(id) }
func (s *PhoneService) ConnectAll()                       { s.m.ConnectAll() }
func (s *PhoneService) DisconnectAll()                    { s.m.DisconnectAll() }
func (s *PhoneService) SaveWorkspaceAs(name string) error { return s.m.SaveWorkspaceAs(name) }
func (s *PhoneService) LoadWorkspace(name string) error   { return s.m.LoadWorkspace(name) }

// ---- profiles / accounts ----

func (s *PhoneService) SaveProfile(p config.Profile) (SaveResult, error) {
	p, affected, err := s.m.SaveProfile(p)
	return SaveResult{ID: p.ID, Affected: append([]string{}, affected...)}, err
}
func (s *PhoneService) DeleteProfile(id string) error { return s.m.DeleteProfile(id) }

func (s *PhoneService) SaveAccount(a config.Account, password string, setPassword bool) (SaveResult, error) {
	a, affected, err := s.m.SaveAccount(a, password, setPassword)
	return SaveResult{ID: a.ID, Affected: append([]string{}, affected...)}, err
}
func (s *PhoneService) DeleteAccount(id string) error { return s.m.DeleteAccount(id) }

// ---- calls ----

func (s *PhoneService) Dial(id string, line int, target string) (int, error) {
	return s.m.Dial(id, line, target)
}
func (s *PhoneService) Answer(id string, line int) error        { return s.m.Answer(id, line) }
func (s *PhoneService) Hangup(id string, line int) error        { return s.m.Hangup(id, line) }
func (s *PhoneService) Hold(id string, line int, on bool) error { return s.m.Hold(id, line, on) }

// SendDTMF sends digits; how is rfc4733, inband, info, or "" for the profile's mode.
func (s *PhoneService) SendDTMF(id string, line int, digits, how string) error {
	return s.m.SendDTMF(id, line, digits, how)
}

// ---- SIP log ----

// SIPLog returns a phone's messages after seq (0 = all), optionally one Call-ID only.
func (s *PhoneService) SIPLog(id string, since int64, callID string) ([]siplog.Message, error) {
	msgs, err := s.m.SIPLog(id, since, callID)
	return append([]siplog.Message{}, msgs...), err
}

func (s *PhoneService) ClearSIPLog(id string) error { return s.m.ClearSIPLog(id) }

// ExportSIPLog asks where to save, then writes the selected messages as "pcap" or
// "txt". It returns the path, or "" when the user cancelled.
func (s *PhoneService) ExportSIPLog(sel []app.LogSel, format string) (string, error) {
	var buf bytes.Buffer
	if err := s.m.WriteSIPLog(&buf, sel, format); err != nil {
		return "", err
	}
	name := "svst-sip-" + time.Now().Format("20060102-150405") + "." + format
	d := application.Get().Dialog.SaveFile().SetFilename(name).CanCreateDirectories(true)
	if format == "pcap" {
		d.AddFilter("Packet capture (*.pcap)", "*.pcap")
	} else {
		d.AddFilter("Text (*.txt)", "*.txt")
	}
	path, err := d.PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	if !strings.HasSuffix(strings.ToLower(path), "."+format) {
		path += "." + format
	}
	return path, os.WriteFile(path, buf.Bytes(), 0o600) // SIP messages: only the user's
}
func (s *PhoneService) SetAutoAnswer(id string, on bool) error { return s.m.SetAutoAnswer(id, on) }
func (s *PhoneService) SetEarlyMedia(id string, on bool) error { return s.m.SetEarlyMedia(id, on) }

// SetDisplay saves the display settings: theme, motion, text size, shortcuts (Phase 9).
func (s *PhoneService) SetDisplay(d config.Display) error { return s.m.SetDisplay(d) }

// Emulated phones (Phase 6).

// PressKey presses a key of an emulated phone (module 0 = the phone body). It returns
// the line used when the key placed or answered a call, or -1.
func (s *PhoneService) PressKey(id string, module, index int) (int, error) {
	return s.m.PressKey(id, module, index)
}

// SetDND turns do-not-disturb on or off (not saved).
func (s *PhoneService) SetDND(id string, on bool) error { return s.m.SetDND(id, on) }

// Provision fetches a provisioned phone's files now and restarts it with them.
func (s *PhoneService) Provision(id string) error {
	_, err := s.m.Provision(id)
	return err
}

// ProvisionFile returns a file from the phone's last provisioning run.
func (s *PhoneService) ProvisionFile(id, name string) (string, error) {
	return s.m.ProvisionFile(id, name)
}

// CopyToManual turns a provisioned phone into a manual one (saved profile, account, keys).
func (s *PhoneService) CopyToManual(id string) error { return s.m.CopyToManual(id) }

// SetProvisioningPassword stores a phone's provisioning server password ("" deletes it).
func (s *PhoneService) SetProvisioningPassword(id, password string) error {
	return s.m.SetProvisioningPassword(id, password)
}

// Transfer sends a blind transfer (REFER) on a connected line.
func (s *PhoneService) Transfer(id string, line int, target string) error {
	return s.m.Transfer(id, line, target)
}

// AttendedTransfer joins the far ends of two lines (REFER with Replaces).
func (s *PhoneService) AttendedTransfer(id string, line, other int) error {
	return s.m.AttendedTransfer(id, line, other)
}

// Reinvite re-negotiates media: codec "" refreshes the session, otherwise switches codec.
func (s *PhoneService) Reinvite(id string, line int, codec string) error {
	return s.m.Reinvite(id, line, codec)
}

// ---- PBX console (Phase 7) ----

// PBXConnections lists the console's connections (lab presets first) and their state.
func (s *PhoneService) PBXConnections() []app.PBXConnView { return s.m.PBXConnections() }

// SavePBX saves a connection; setPassword false keeps the stored password.
func (s *PhoneService) SavePBX(c config.PBXConn, password string, setPassword bool) (config.PBXConn, error) {
	var pw *string
	if setPassword {
		pw = &password
	}
	return s.m.SavePBX(c, pw)
}

func (s *PhoneService) DeletePBX(id string) error     { return s.m.DeletePBX(id) }
func (s *PhoneService) PBXConnect(id string) error    { return s.m.PBXConnect(id) }
func (s *PhoneService) PBXDisconnect(id string) error { s.m.PBXDisconnect(id); return nil }

// PBXAnswer is a console command's answer. Refused is set (and Response empty) when a
// read-only connection didn't send the command: an answer, not an error.
type PBXAnswer struct {
	pbxapi.Response
	Refused string `json:"refused"`
}

// PBXCommand sends a console command (read-only connections refuse changes).
func (s *PhoneService) PBXCommand(id, cmd string) (PBXAnswer, error) {
	r, err := s.m.PBXCommand(id, cmd)
	var ro *pbxapi.ErrReadOnly
	if errors.As(err, &ro) {
		return PBXAnswer{Response: r, Refused: err.Error()}, nil
	}
	return PBXAnswer{Response: r}, err
}

// PBXEvents returns a connection's kept events after seq (0: all).
func (s *PhoneService) PBXEvents(id string, after int64) []app.PBXEvent {
	return s.m.PBXEvents(id, after)
}

// PBXSetAllowChanges is the console's read-only switch.
func (s *PhoneService) PBXSetAllowChanges(id string, on bool) error {
	return s.m.PBXSetAllowChanges(id, on)
}

// ExportPBXEvents asks where to save, then writes the connection's events that match
// filter as text. It returns the path, or "" when the user cancelled.
func (s *PhoneService) ExportPBXEvents(id, filter string) (string, error) {
	text, n := s.m.PBXEventsText(id, filter)
	if n == 0 {
		return "", fmt.Errorf("no events to export")
	}
	name := "svst-" + id + "-events-" + time.Now().Format("20060102-150405") + ".txt"
	path, err := application.Get().Dialog.SaveFile().SetFilename(name).CanCreateDirectories(true).
		AddFilter("Text (*.txt)", "*.txt").PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	return path, os.WriteFile(path, []byte(text), 0o600) // PBX output: only the user's
}

// PBXViews returns an ARI connection's channels, bridges and endpoints.
func (s *PhoneService) PBXViews(id string) (pbxapi.ARIViews, error) { return s.m.PBXViews(id) }
