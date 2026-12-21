package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/provision"
)

// Provisioned phones (PLAN.md §6.3): their profile, account, password and keys come from
// the files and live in memory only. A provisioned phone fetches its files when it is
// created or connected, on "Fetch now", and on check-sync.

// ProvisionTimeout bounds one provisioning run.
var ProvisionTimeout = 60 * time.Second

type provState struct {
	mu      sync.Mutex                   // guards results and busy
	results map[string]*provision.Result // by slot ID
	busy    map[string]bool
}

func (m *Manager) provs() *provState {
	m.provOnce.Do(func() {
		m.prov = &provState{results: map[string]*provision.Result{}, busy: map[string]bool{}}
	})
	return m.prov
}

func provisioned(slot config.PhoneSlot) bool {
	return slot.Emulated() && slot.Setup == config.SetupProvisioned
}

// provisionedSettings fills a provisioned phone's profile, account and keys from its last
// result.
func (m *Manager) provisionedSettings(s *phone.Settings) error {
	ps := m.provs()
	ps.mu.Lock()
	r := ps.results[s.Slot.ID]
	ps.mu.Unlock()
	if r == nil {
		return fmt.Errorf("%s: not provisioned yet", s.Slot.Name)
	}
	if !r.OK() {
		return fmt.Errorf("%s: provisioning failed: %s", s.Slot.Name, firstError(r))
	}
	base := config.Profile{Media: config.MediaRTP}
	for _, id := range []string{s.Slot.Provisioning.BaseProfileID, s.Slot.ProfileID} {
		if p, ok := m.store.Profile(id); ok && id != "" {
			base = p
			break
		}
	}
	pr, acc, pw, err := r.Profile(base, s.Slot.ID)
	if err != nil {
		return fmt.Errorf("%s: %w", s.Slot.Name, err)
	}
	pr.CAFile = resolvePath(pr.CAFile, m.store.Dir())
	s.Profile, s.Account, s.Password = pr, acc, pw
	s.Keys = r.Keys
	if s.Slot.BLFList == "" {
		s.Slot.BLFList = r.BLFList
	}
	// Show the modules the files put keys on.
	for _, k := range r.Keys {
		if k.Module > s.Slot.Modules {
			s.Slot.Modules = k.Module
		}
	}
	if s.Slot.Modules > 0 && s.Slot.ModuleType == "" && s.Model != nil && len(s.Model.Modules) > 0 {
		s.Slot.ModuleType = s.Model.Modules[0].ID
	}
	return nil
}

func firstError(r *provision.Result) string {
	for _, n := range r.Notes {
		if n.Level == "error" {
			return n.String()
		}
	}
	if r.Account() == nil {
		return "no enabled account"
	}
	return "no usable account"
}

// Provision fetches a provisioned phone's files now and applies the result: the phone
// restarts with the new accounts and keys (connect: also when it was offline).
func (m *Manager) Provision(id string) (*provision.Result, error) {
	return m.provision(id, true)
}

func (m *Manager) provision(id string, connect bool) (*provision.Result, error) {
	ws := m.store.Workspace()
	i := slices.IndexFunc(ws.Phones, func(s config.PhoneSlot) bool { return s.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("no phone %q", id)
	}
	slot := ws.Phones[i]
	if !provisioned(slot) {
		return nil, errors.New("this phone is not set up by provisioning (Setup: Provisioned)")
	}
	mdl, ok := models.Get(slot.Model)
	if !ok {
		return nil, fmt.Errorf("unknown model %q", slot.Model)
	}
	ps := m.provs()
	ps.mu.Lock()
	if ps.busy[id] {
		ps.mu.Unlock()
		return nil, errors.New("provisioning is already running")
	}
	ps.busy[id] = true
	ps.mu.Unlock()
	defer func() { ps.mu.Lock(); delete(ps.busy, id); ps.mu.Unlock() }()

	p, _ := m.phone(id)
	if p != nil {
		p.SetProvision(&phone.Provision{Status: "fetching", At: time.Now().UnixMilli(), Source: string(slot.Provisioning.Discovery)})
	}
	pw, _ := m.store.Secrets().Get(config.ProvisioningSecretID(id))
	prov := slot.Provisioning
	prov.CAFile = resolvePath(prov.CAFile, m.store.Dir())
	prov.ClientCert = resolvePath(prov.ClientCert, m.store.Dir())
	prov.ClientKey = resolvePath(prov.ClientKey, m.store.Dir())
	for j, f := range prov.Files {
		prov.Files[j] = resolvePath(f, m.store.Dir())
	}
	ctx, cancel := context.WithTimeout(context.Background(), ProvisionTimeout)
	defer cancel()
	r := provision.Run(ctx, provision.Request{Model: mdl, MAC: slot.MAC, Prov: prov, Password: pw})
	ps.mu.Lock()
	ps.results[id] = r
	ps.mu.Unlock()
	m.log.Info("provisioned", "phone", slot.Name, "ok", r.OK(), "files", len(r.Files), "warnings", r.Count("warn"), "errors", r.Count("error"))
	if p == nil {
		return r, nil
	}
	p.SetProvision(provisionState(r))
	if !r.OK() {
		p.Stop()
		return r, fmt.Errorf("provisioning failed: %s", firstError(r))
	}
	s, err := m.settings(slot, i)
	if err != nil {
		return r, err
	}
	if connect || p.State().Reg != phone.RegOffline {
		return r, p.Apply(s)
	}
	return r, nil
}

// provisionState is the phone's view of a result.
func provisionState(r *provision.Result) *phone.Provision {
	pv := &phone.Provision{Source: r.Source, URL: r.BaseURL, At: time.Now().UnixMilli(), Accounts: len(r.Accounts), Keys: len(r.Keys), Log: r.Log}
	for _, f := range r.Files {
		pv.Files = append(pv.Files, phone.ProvisionFile{Name: f.Name, URL: f.URL, Status: f.Status, Size: f.Size, Error: f.Error})
	}
	for _, n := range r.Notes {
		pv.Warnings = append(pv.Warnings, phone.ProvisionNote{Level: n.Level, File: n.File, Line: n.Line, Key: n.Key, Message: n.Message})
	}
	switch {
	case !r.OK():
		pv.Status, pv.Error = "failed", firstError(r)
	case r.Count("warn") > 0:
		pv.Status = "warnings"
	default:
		pv.Status = "ok"
	}
	return pv
}

// startProvisioned provisions a phone in the background, then starts it (connect).
func (m *Manager) startProvisioned(id string, connect bool) {
	go func() {
		if _, err := m.provision(id, connect); err != nil {
			m.log.Warn("provisioning", "phone", id, "error", err)
		}
	}()
}

// onCheckSync: the PBX asked a provisioned phone to check its configuration. It fetches
// again and restarts with the result (a phone that applies new files reboots, so the
// reboot flag changes nothing here).
func (m *Manager) onCheckSync(id string) func(event string, reboot bool) {
	return func(event string, reboot bool) {
		// provision() restarts the phone with the new result when it is connected.
		if _, err := m.provision(id, false); err != nil {
			m.log.Warn("check-sync", "phone", id, "event", event, "error", err)
		}
	}
}

// ProvisionFile returns a fetched file of a provisioned phone's last run (for viewing).
func (m *Manager) ProvisionFile(id, name string) (string, error) {
	ps := m.provs()
	ps.mu.Lock()
	r := ps.results[id]
	ps.mu.Unlock()
	if r == nil {
		return "", errors.New("not provisioned yet")
	}
	for _, f := range r.Files {
		if f.Name == name && f.Status == "ok" {
			return string(f.Data), nil
		}
	}
	return "", fmt.Errorf("no file %q in the last run", name)
}

// ProvisionResult returns a phone's last provisioning result (nil if none).
func (m *Manager) ProvisionResult(id string) *provision.Result {
	ps := m.provs()
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.results[id]
}

// SetProvisioningPassword stores (or with "" deletes) a phone's provisioning server
// password in the keychain.
func (m *Manager) SetProvisioningPassword(id, password string) error {
	key := config.ProvisioningSecretID(id)
	var err error
	if password == "" {
		err = m.store.Secrets().Delete(key)
	} else {
		err = m.store.Secrets().Set(key, password)
	}
	m.configChanged()
	return err
}

// CopyToManual turns a provisioned phone into a manual one: the result's server and
// account become a saved profile and account (the password goes to the keychain), and
// its keys become the phone's keys.
func (m *Manager) CopyToManual(id string) error {
	ws := m.store.Workspace()
	i := slices.IndexFunc(ws.Phones, func(s config.PhoneSlot) bool { return s.ID == id })
	if i < 0 {
		return fmt.Errorf("no phone %q", id)
	}
	slot := ws.Phones[i]
	r := m.ProvisionResult(id)
	if r == nil || !r.OK() {
		return errors.New("no usable provisioning result: fetch first")
	}
	base := config.Profile{Media: config.MediaRTP}
	if p, ok := m.store.Profile(slot.Provisioning.BaseProfileID); ok {
		base = p
	} else if p, ok := m.store.Profile(slot.ProfileID); ok {
		base = p
	}
	pr, acc, pw, err := r.Profile(base, id)
	if err != nil {
		return err
	}
	pr.ID, acc.ID = "", ""
	pr.Name = fmt.Sprintf("%s %s", slot.Name, r.Model)
	acc.Name = fmt.Sprintf("%s %s", slot.Name, acc.User)
	pr, err = m.store.SaveProfile(pr)
	if err != nil {
		return err
	}
	var pwp *string
	if pw != "" {
		pwp = &pw
	}
	acc, err = m.store.SaveAccount(acc, pwp)
	if err != nil {
		return err
	}
	slot.Setup = config.SetupManual
	slot.ProfileID, slot.AccountID = pr.ID, acc.ID
	slot.Keys = slices.Clone(r.Keys)
	if slot.BLFList == "" {
		slot.BLFList = r.BLFList
	}
	for _, k := range slot.Keys {
		if k.Module > slot.Modules {
			slot.Modules = k.Module
		}
	}
	return m.ConfigurePhone(slot)
}
