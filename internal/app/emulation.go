package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
)

// Emulated phone models (PLAN.md Phase 6) on the Manager.

// ModelInfo is a catalog entry as the UI needs it.
type ModelInfo = models.Model

// Models lists the emulated phone models.
func (m *Manager) Models() []*ModelInfo { return models.All() }

// normalizeEmulation checks and completes a slot's model settings: a generated MAC when
// none is set, the module count within the model's limit, valid keys.
func normalizeEmulation(slot config.PhoneSlot) (config.PhoneSlot, error) {
	if slot.Model == "" {
		return slot, nil
	}
	mdl, ok := models.Get(slot.Model)
	if !ok {
		return slot, fmt.Errorf("unknown phone model %q", slot.Model)
	}
	if strings.TrimSpace(slot.MAC) == "" {
		slot.MAC = mdl.GenerateMAC(slot.ID)
	}
	if models.NormalizeMAC(slot.MAC) == "" {
		return slot, fmt.Errorf("MAC address %q: expected 12 hex digits (aa:bb:cc:dd:ee:ff)", slot.MAC)
	}
	slot.MAC = models.FormatMAC(slot.MAC)
	if slot.Modules < 0 || slot.Modules > mdl.MaxModules {
		if mdl.MaxModules == 0 {
			return slot, fmt.Errorf("the %s takes no expansion modules", mdl.DisplayName())
		}
		return slot, fmt.Errorf("the %s takes 0 to %d expansion modules", mdl.DisplayName(), mdl.MaxModules)
	}
	if slot.ModuleType != "" {
		if _, ok := mdl.Module(slot.ModuleType); !ok {
			return slot, fmt.Errorf("module %q does not fit the %s", slot.ModuleType, mdl.DisplayName())
		}
	}
	if err := config.ValidateKeys(slot.Keys); err != nil {
		return slot, err
	}
	if err := keysFit(mdl, slot); err != nil {
		return slot, err
	}
	switch slot.Setup {
	case config.SetupManual:
	case config.SetupProvisioned:
		if err := slot.Provisioning.Validate(); err != nil {
			return slot, err
		}
	default:
		return slot, fmt.Errorf("unknown setup %q (manual or provisioned)", slot.Setup)
	}
	return slot, nil
}

// keysFit checks that every key exists on the model and its attached modules.
func keysFit(mdl *models.Model, slot config.PhoneSlot) error {
	mod, _ := mdl.Module(slot.ModuleType)
	var errs []string
	for _, k := range slot.Keys {
		switch {
		case k.Module == 0 && k.Index > mdl.LineKeys+mdl.Keys:
			errs = append(errs, fmt.Sprintf("key %d: the %s has %d keys", k.Index, mdl.DisplayName(), mdl.LineKeys+mdl.Keys))
		case k.Module > slot.Modules:
			errs = append(errs, fmt.Sprintf("module %d key %d: only %d module(s) attached", k.Module, k.Index, slot.Modules))
		case k.Module > 0 && k.Index > mod.TotalKeys():
			errs = append(errs, fmt.Sprintf("module %d key %d: the %s has %d keys", k.Module, k.Index, mod.Name, mod.TotalKeys()))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// emulationSettings adds the model to a phone's settings.
func (m *Manager) emulationSettings(s *phone.Settings) error {
	if s.Slot.Model == "" {
		return nil
	}
	mdl, ok := models.Get(s.Slot.Model)
	if !ok {
		return fmt.Errorf("%s: unknown phone model %q", s.Slot.Name, s.Slot.Model)
	}
	s.Model = mdl
	s.Keys = s.Slot.Keys
	if provisioned(s.Slot) {
		s.OnCheckSync = m.onCheckSync(s.Slot.ID)
	}
	return nil
}

// PressKey presses a key of an emulated phone; it returns the line a call went out on, or -1.
func (m *Manager) PressKey(id string, module, index int) (int, error) {
	p, err := m.phone(id)
	if err != nil {
		return -1, err
	}
	return p.PressKey(module, index)
}

// SetDND turns do-not-disturb on or off on a phone (not saved: a phone's DND resets
// when it restarts, as on most desk phones).
func (m *Manager) SetDND(id string, on bool) error {
	p, err := m.phone(id)
	if err != nil {
		return err
	}
	p.SetDND(on)
	return nil
}
