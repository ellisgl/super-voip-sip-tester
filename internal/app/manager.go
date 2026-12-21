// Package app is the application core shared by the GUI and (later) the CLI: it owns
// the config store and one phone per workspace slot, and publishes changes as events.
package app

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/codec"
	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/siplog"
)

// Event names sent to the UI.
const (
	EventPhoneState = "phone:state" // phone.State
	EventConfig     = "config"      // ConfigView
)

// Emitter delivers events to the UI (Wails) or anything else.
type Emitter func(name string, data any)

// ConfigView is everything the settings UI needs, without passwords.
type ConfigView struct {
	Profiles        []config.Profile `json:"profiles"`
	Accounts        []config.Account `json:"accounts"`
	Workspace       config.Workspace `json:"workspace"`
	Workspaces      []string         `json:"workspaces"`
	Codecs          []CodecInfo      `json:"codecs"`
	InsecureSecrets bool             `json:"insecureSecrets"`
	ConfigDir       string           `json:"configDir"`
	HasPassword     map[string]bool  `json:"hasPassword"` // account ID -> password stored
	Models          []*ModelInfo     `json:"models"`      // emulated phone models
	PBX             []PBXConnView    `json:"pbx"`         // PBX console connections
	Display         config.Display   `json:"display"`     // theme, motion, text size, shortcuts
}

// CodecInfo is a codec the UI can offer, and whether this build has it (Opus needs cgo).
type CodecInfo struct {
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

// Manager owns the configuration store and the running phones. The UI service and
// svst-cli call it; it reports changes through the Emitter (phone:state and config
// events). Its methods are safe to call from several goroutines.
type Manager struct {
	store *config.Store
	emit  Emitter
	log   *slog.Logger

	// mu guards phones. Lock order: mu before a phone's own lock (Phones reads states
	// under it); never held across a phone's Stop or Start, which block.
	mu     sync.Mutex
	phones map[string]*phone.Phone // by slot ID

	stMu   sync.Mutex             // guards latest (its own lock: state callbacks come from phone goroutines)
	latest map[string]phone.State // last state of every phone, for cross-phone verdicts

	provOnce sync.Once
	prov     *provState // provisioned phones' results (provision.go)

	pbxOnce sync.Once
	pbx     *pbxState // PBX console connections (pbx.go)
}

// NewManager makes a Manager for store. emit receives the events for the UI (nil: none);
// log gets the phones' logs.
func NewManager(store *config.Store, emit Emitter, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	if emit == nil {
		emit = func(string, any) {}
	}
	return &Manager{store: store, emit: emit, log: log, phones: map[string]*phone.Phone{}, latest: map[string]phone.State{}}
}

// Start creates the workspace's phones and connects them.
func (m *Manager) Start() {
	m.syncPhones(true)
}

// Shutdown stops every phone (unregister, close transports).
func (m *Manager) Shutdown() {
	m.pbxShutdown()
	m.mu.Lock()
	phones := make([]*phone.Phone, 0, len(m.phones))
	for _, p := range m.phones {
		phones = append(phones, p)
	}
	m.phones = map[string]*phone.Phone{}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range phones {
		wg.Add(1)
		go func() { defer wg.Done(); p.Close() }()
	}
	wg.Wait()
}

// ---- views ----

// Config returns everything the UI shows about the configuration: profiles, accounts,
// the workspace's phones, codecs and PBX connections.
func (m *Manager) Config() ConfigView {
	names, _ := m.store.WorkspaceNames()
	v := ConfigView{
		Profiles: m.store.Profiles(), Accounts: m.store.Accounts(), Workspace: m.store.Workspace(),
		Workspaces: names, InsecureSecrets: m.store.Secrets().Insecure(), ConfigDir: m.store.Dir(),
		HasPassword: map[string]bool{}, Models: models.All(), Display: m.store.Display(),
	}
	for _, a := range v.Accounts {
		pw, err := m.store.Password(a.ID)
		v.HasPassword[a.ID] = err == nil && pw != ""
	}
	for _, s := range v.Workspace.Phones {
		if provisioned(s) {
			id := config.ProvisioningSecretID(s.ID)
			pw, err := m.store.Secrets().Get(id)
			v.HasPassword[id] = err == nil && pw != ""
		}
	}
	v.PBX = m.PBXConnections()
	for _, n := range config.DefaultCodecs {
		c, _ := codec.Lookup(n)
		v.Codecs = append(v.Codecs, CodecInfo{Name: n, Available: c.Available()})
	}
	// The UI expects lists, never JSON null.
	v.Profiles = nonNil(v.Profiles)
	v.Accounts = nonNil(v.Accounts)
	v.Workspace.Phones = nonNil(v.Workspace.Phones)
	v.Workspaces = nonNil(v.Workspaces)
	for i := range v.Profiles {
		v.Profiles[i].Codecs = nonNil(v.Profiles[i].Codecs)
		v.Profiles[i].ICEServers = nonNil(v.Profiles[i].ICEServers)
	}
	return v
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (m *Manager) configChanged() { m.emit(EventConfig, m.Config()) }

// Phones returns the state of every phone in workspace order, with cross-phone
// verdicts (who hears whom) filled in.
func (m *Manager) Phones() []phone.State {
	ws := m.store.Workspace()
	m.mu.Lock()
	raw := make([]phone.State, 0, len(ws.Phones))
	for _, s := range ws.Phones {
		if p := m.phones[s.ID]; p != nil {
			raw = append(raw, p.State())
		}
	}
	m.mu.Unlock()
	m.stMu.Lock()
	for _, st := range raw {
		m.latest[st.ID] = st
	}
	all := maps.Clone(m.latest)
	m.stMu.Unlock()
	now := time.Now()
	out := make([]phone.State, len(raw))
	for i, st := range raw {
		out[i] = decorate(st, all, now)
	}
	return out
}

// onState is every phone's notify callback.
func (m *Manager) onState(st phone.State) {
	m.stMu.Lock()
	m.latest[st.ID] = st
	all := maps.Clone(m.latest)
	m.stMu.Unlock()
	m.emit(EventPhoneState, decorate(st, all, time.Now()))
}

func (m *Manager) forgetState(id string) {
	m.stMu.Lock()
	delete(m.latest, id)
	m.stMu.Unlock()
}

func (m *Manager) phone(id string) (*phone.Phone, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.phones[id]
	if p == nil {
		return nil, fmt.Errorf("no phone %q", id)
	}
	return p, nil
}

// settings resolves a slot into phone settings.
func (m *Manager) settings(slot config.PhoneSlot, index int) (phone.Settings, error) {
	if provisioned(slot) {
		slot.Audio.WAVFile = resolvePath(slot.Audio.WAVFile, m.store.Dir())
		if slot.Audio.RecordDir == "" {
			slot.Audio.RecordDir = filepath.Join(m.store.Dir(), "recordings")
		}
		st := phone.Settings{Slot: slot, Index: index}
		if err := m.emulationSettings(&st); err != nil {
			return st, err
		}
		return st, m.provisionedSettings(&st)
	}
	pr, ok := m.store.Profile(slot.ProfileID)
	if !ok {
		return phone.Settings{}, fmt.Errorf("%s: profile %q not found", slot.Name, slot.ProfileID)
	}
	acc, ok := m.store.Account(slot.AccountID)
	if !ok {
		return phone.Settings{}, fmt.Errorf("%s: account %q not found", slot.Name, slot.AccountID)
	}
	pw, err := m.store.Password(acc.ID)
	if err != nil {
		return phone.Settings{}, fmt.Errorf("%s: read password: %w", slot.Name, err)
	}
	pr.CAFile = resolvePath(pr.CAFile, m.store.Dir())
	pr.ClientCert = resolvePath(pr.ClientCert, m.store.Dir())
	pr.ClientKey = resolvePath(pr.ClientKey, m.store.Dir())
	slot.Audio.WAVFile = resolvePath(slot.Audio.WAVFile, m.store.Dir())
	if slot.Audio.RecordDir == "" {
		slot.Audio.RecordDir = filepath.Join(m.store.Dir(), "recordings")
	}
	st := phone.Settings{Slot: slot, Profile: pr, Account: acc, Password: pw, Index: index}
	if err := m.emulationSettings(&st); err != nil {
		return phone.Settings{}, err
	}
	return st, nil
}

// resolvePath finds a relative file (e.g. the lab preset's lab/certs/ca.crt) in the
// working directory, next to the executable or in the config directory.
func resolvePath(p, cfgDir string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	cands := []string{p}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		cands = append(cands, filepath.Join(dir, p), filepath.Join(dir, "..", p), filepath.Join(dir, "..", "..", p))
	}
	cands = append(cands, filepath.Join(cfgDir, p))
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			abs, _ := filepath.Abs(c)
			return abs
		}
	}
	return p
}

// syncPhones makes the running phones match the workspace: creates missing ones
// (connecting them when connect is set), stops removed ones, and updates indexes.
func (m *Manager) syncPhones(connect bool) { m.sync(connect, false) }

// sync is syncPhones; with wait it returns only after removed phones have stopped
// (unregistered), so the same accounts can register again right away.
func (m *Manager) sync(connect, wait bool) {
	ws := m.store.Workspace()
	want := map[string]bool{}
	var start []*phone.Phone
	var stop []*phone.Phone
	m.mu.Lock()
	for i, slot := range ws.Phones {
		want[slot.ID] = true
		if _, ok := m.phones[slot.ID]; ok {
			continue
		}
		s, err := m.settings(slot, i)
		p := phone.New(s, m.onState, m.log.With("phone", slot.Name))
		m.phones[slot.ID] = p
		if err != nil {
			if provisioned(slot) {
				// Fetch the files first; the phone starts when they are in.
				if connect {
					m.startProvisioned(slot.ID, true)
				}
				continue
			}
			m.log.Warn("phone settings", "error", err)
			continue
		}
		if connect {
			start = append(start, p)
		}
	}
	for id, p := range m.phones {
		if !want[id] {
			stop = append(stop, p)
			delete(m.phones, id)
			m.forgetState(id)
		}
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range stop {
		wg.Add(1)
		go func() { defer wg.Done(); p.Close() }()
	}
	if wait {
		wg.Wait()
	}
	for _, p := range start {
		go func() { _ = p.Start() }()
	}
	m.reindex()
}

// reindex re-applies index-dependent settings (the ID tone) after phones were removed.
func (m *Manager) reindex() {
	ws := m.store.Workspace()
	for i, slot := range ws.Phones {
		p, err := m.phone(slot.ID)
		if err != nil {
			continue
		}
		if p.State().Index != i {
			p.SetIndex(i)
		}
	}
}

// ---- workspace / phones ----

// AddPhone appends a phone that copies the last phone's profile and takes the next
// unused account, and connects it.
func (m *Manager) AddPhone() (config.PhoneSlot, error) {
	ws := m.store.Workspace()
	used := map[string]bool{}
	ids := map[string]bool{}
	for _, s := range ws.Phones {
		used[s.AccountID] = true
		ids[s.ID] = true
	}
	slot := config.PhoneSlot{Lines: 2}
	for n := len(ws.Phones) + 1; ; n++ {
		id := fmt.Sprintf("phone-%d", n)
		if !ids[id] {
			slot.ID, slot.Name = id, fmt.Sprintf("Phone %d", n)
			break
		}
	}
	profiles, accounts := m.store.Profiles(), m.store.Accounts()
	if len(profiles) == 0 || len(accounts) == 0 {
		return slot, errors.New("create a profile and an account first")
	}
	slot.ProfileID = profiles[0].ID
	if len(ws.Phones) > 0 {
		slot.ProfileID = ws.Phones[len(ws.Phones)-1].ProfileID
	}
	slot.AccountID = accounts[0].ID
	for _, a := range accounts {
		if !used[a.ID] {
			slot.AccountID = a.ID
			break
		}
	}
	if err := m.store.SetPhones(append(ws.Phones, slot)); err != nil {
		return slot, err
	}
	m.syncPhones(true)
	m.configChanged()
	return slot, nil
}

// RemovePhone deletes a phone slot from the workspace and stops its phone.
func (m *Manager) RemovePhone(id string) error {
	ws := m.store.Workspace()
	phones := slices.DeleteFunc(ws.Phones, func(s config.PhoneSlot) bool { return s.ID == id })
	if err := m.store.SetPhones(phones); err != nil {
		return err
	}
	m.syncPhones(false)
	m.configChanged()
	return nil
}

// MovePhone moves a phone to a new position in the workspace.
func (m *Manager) MovePhone(id string, to int) error {
	ws := m.store.Workspace()
	i := slices.IndexFunc(ws.Phones, func(s config.PhoneSlot) bool { return s.ID == id })
	if i < 0 {
		return fmt.Errorf("no phone %q", id)
	}
	slot := ws.Phones[i]
	phones := slices.Delete(ws.Phones, i, i+1)
	to = min(max(to, 0), len(phones))
	phones = slices.Insert(phones, to, slot)
	if err := m.store.SetPhones(phones); err != nil {
		return err
	}
	m.reindex()
	m.configChanged()
	return nil
}

// ConfigurePhone changes a phone's slot (profile, account, lines, name, auto-answer)
// and re-applies it: unregister, rebuild the transport, register.
func (m *Manager) ConfigurePhone(slot config.PhoneSlot) error {
	ws := m.store.Workspace()
	i := slices.IndexFunc(ws.Phones, func(s config.PhoneSlot) bool { return s.ID == slot.ID })
	if i < 0 {
		return fmt.Errorf("no phone %q", slot.ID)
	}
	slot.Lines = slot.EffectiveLines()
	if err := slot.Audio.Validate(); err != nil {
		return err
	}
	slot, err := normalizeEmulation(slot)
	if err != nil {
		return err
	}
	old := ws.Phones[i]
	if provisioned(slot) {
		// Save, then fetch the files and restart with them.
		ws.Phones[i] = slot
		if err := m.store.SetPhones(ws.Phones); err != nil {
			return err
		}
		m.configChanged()
		m.startProvisioned(slot.ID, true)
		return nil
	}
	s, err := m.settings(slot, i)
	if err != nil {
		return err
	}
	ws.Phones[i] = slot
	if err := m.store.SetPhones(ws.Phones); err != nil {
		return err
	}
	p, err := m.phone(slot.ID)
	if err != nil {
		return err
	}
	m.configChanged()
	// Only the audio changed: no need to re-register (and end calls).
	before, after := old, slot
	before.Audio, after.Audio = config.Audio{}, config.Audio{}
	if reflect.DeepEqual(before, after) {
		p.SetAudio(s.Slot.Audio)
		return nil
	}
	return p.Apply(s)
}

// Reapply rebuilds a phone from the current config (after a profile/account edit).
func (m *Manager) Reapply(id string) error {
	ws := m.store.Workspace()
	i := slices.IndexFunc(ws.Phones, func(s config.PhoneSlot) bool { return s.ID == id })
	if i < 0 {
		return fmt.Errorf("no phone %q", id)
	}
	s, err := m.settings(ws.Phones[i], i)
	if err != nil {
		return err
	}
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	return p.Apply(s)
}

// Connect starts (or restarts) a phone and registers it. A provisioned phone fetches its
// files first, like a desk phone that boots.
func (m *Manager) Connect(id string) error {
	if i := slices.IndexFunc(m.store.Workspace().Phones, func(s config.PhoneSlot) bool { return s.ID == id }); i >= 0 && provisioned(m.store.Workspace().Phones[i]) {
		_, err := m.provision(id, true)
		return err
	}
	return m.Reapply(id)
}

// Disconnect unregisters a phone and closes its transport; the slot stays.
func (m *Manager) Disconnect(id string) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	p.Stop()
	return nil
}

// ConnectAll starts every phone of the workspace (in the background).
func (m *Manager) ConnectAll() {
	for _, s := range m.store.Workspace().Phones {
		go func() {
			if err := m.Connect(s.ID); err != nil {
				m.log.Warn("connect", "phone", s.Name, "error", err)
			}
		}()
	}
}

// DisconnectAll stops every phone and waits for them.
func (m *Manager) DisconnectAll() {
	var wg sync.WaitGroup
	for _, s := range m.store.Workspace().Phones {
		wg.Add(1)
		go func() { defer wg.Done(); _ = m.Disconnect(s.ID) }()
	}
	wg.Wait()
}

// SaveWorkspaceAs saves the current phones under a new name.
func (m *Manager) SaveWorkspaceAs(name string) error {
	if err := m.store.SaveWorkspaceAs(name); err != nil {
		return err
	}
	m.configChanged()
	return nil
}

// LoadWorkspace replaces all phones with a saved workspace.
func (m *Manager) LoadWorkspace(name string) error {
	m.Shutdown()
	if _, err := m.store.LoadWorkspace(name); err != nil {
		return err
	}
	m.syncPhones(true)
	m.configChanged()
	return nil
}

// ---- profiles / accounts ----

// SaveProfile stores a profile and returns the IDs of phones using it (the UI offers to re-apply them).
func (m *Manager) SaveProfile(p config.Profile) (config.Profile, []string, error) {
	p, err := m.store.SaveProfile(p)
	if err != nil {
		return p, nil, err
	}
	m.configChanged()
	return p, m.phonesUsing(func(s config.PhoneSlot) bool { return s.ProfileID == p.ID }), nil
}

// DeleteProfile removes a connection profile; refused while a phone uses it.
func (m *Manager) DeleteProfile(id string) error {
	if err := m.store.DeleteProfile(id); err != nil {
		return err
	}
	m.configChanged()
	return nil
}

// SaveAccount stores an account; the password is only changed when setPassword is true.
func (m *Manager) SaveAccount(a config.Account, password string, setPassword bool) (config.Account, []string, error) {
	var pw *string
	if setPassword {
		pw = &password
	}
	a, err := m.store.SaveAccount(a, pw)
	if err != nil {
		return a, nil, err
	}
	m.configChanged()
	return a, m.phonesUsing(func(s config.PhoneSlot) bool { return s.AccountID == a.ID }), nil
}

// DeleteAccount removes an account and its stored password; refused while a phone uses it.
func (m *Manager) DeleteAccount(id string) error {
	if err := m.store.DeleteAccount(id); err != nil {
		return err
	}
	m.configChanged()
	return nil
}

func (m *Manager) phonesUsing(match func(config.PhoneSlot) bool) []string {
	var ids []string
	for _, s := range m.store.Workspace().Phones {
		if match(s) {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// ---- calls ----

// Dial calls target on a free line (the preferred one first, -1: any) and returns the line used.
func (m *Manager) Dial(id string, line int, target string) (int, error) {
	p, err := m.phone(id)
	if err != nil {
		return -1, err
	}
	return p.Dial(line, target)
}

// Answer answers the incoming call on a phone's line.
func (m *Manager) Answer(id string, line int) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	return p.Answer(line)
}

// Hangup ends the call on a phone's line (or rejects it while ringing).
func (m *Manager) Hangup(id string, line int) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	return p.Hangup(line)
}

// Hold puts the call on a phone's line on hold (on) or resumes it.
func (m *Manager) Hold(id string, line int, on bool) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	return p.Hold(line, on)
}

// Transfer asks the far end of a line to call target (blind transfer, REFER).
func (m *Manager) Transfer(id string, line int, target string) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	return p.Transfer(line, target)
}

// AttendedTransfer connects the far ends of two of the phone's lines (REFER with Replaces).
func (m *Manager) AttendedTransfer(id string, line, other int) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	return p.AttendedTransfer(line, other)
}

// Reinvite re-negotiates a call's media; codec "" refreshes, otherwise switches to it.
func (m *Manager) Reinvite(id string, line int, codec string) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	return p.Reinvite(line, codec)
}

// SendDTMF sends digits; how is rfc4733, inband, info or "" for the profile's mode.
func (m *Manager) SendDTMF(id string, line int, digits, how string) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	mode := config.DTMFMode(how)
	if !mode.Valid() {
		return fmt.Errorf("unknown DTMF mode %q", how)
	}
	return p.SendDTMF(line, digits, mode)
}

// ---- SIP log ----

// LogSel picks messages from one phone's log: all of them, or one Call-ID.
type LogSel struct {
	PhoneID string `json:"phoneId"`
	CallID  string `json:"callId"`
}

// SIPLog returns a phone's messages newer than since (a Seq), optionally one Call-ID.
func (m *Manager) SIPLog(id string, since int64, callID string) ([]siplog.Message, error) {
	p, err := m.phone(id)
	if err != nil {
		return nil, err
	}
	return p.SIPLog().Since(since, callID), nil
}

// ClearSIPLog empties a phone's SIP message log.
func (m *Manager) ClearSIPLog(id string) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	p.SIPLog().Clear()
	return nil
}

// WriteSIPLog writes the selected messages (merged in time order) as "pcap" or "txt".
func (m *Manager) WriteSIPLog(w io.Writer, sel []LogSel, format string) error {
	var msgs []siplog.Message
	for _, s := range sel {
		part, err := m.SIPLog(s.PhoneID, 0, s.CallID)
		if err != nil {
			return err
		}
		msgs = append(msgs, part...)
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Time < msgs[j].Time })
	switch format {
	case "pcap":
		return siplog.WritePCAP(w, msgs)
	case "txt":
		return siplog.WriteText(w, msgs)
	}
	return fmt.Errorf("unknown export format %q", format)
}

// SetEarlyMedia changes whether a phone answers incoming calls with early media first.
func (m *Manager) SetEarlyMedia(id string, on bool) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	ws := m.store.Workspace()
	for i := range ws.Phones {
		if ws.Phones[i].ID == id {
			ws.Phones[i].EarlyMedia = on
		}
	}
	if err := m.store.SetPhones(ws.Phones); err != nil {
		return err
	}
	p.SetEarlyMedia(on)
	return nil
}

// SetAutoAnswer turns a phone's auto-answer on or off, saved and applied without a restart.
func (m *Manager) SetAutoAnswer(id string, on bool) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	ws := m.store.Workspace()
	for i := range ws.Phones {
		if ws.Phones[i].ID == id {
			ws.Phones[i].AutoAnswer = on
		}
	}
	if err := m.store.SetPhones(ws.Phones); err != nil {
		return err
	}
	p.SetAutoAnswer(on)
	return nil
}
