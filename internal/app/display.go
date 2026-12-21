package app

import "github.com/EllisGL/super-voip-sip-tester/internal/config"

// SetDisplay saves the display settings (theme, motion, text size, shortcuts) and
// sends the new configuration to the UI.
func (m *Manager) SetDisplay(d config.Display) error {
	if err := m.store.SetDisplay(d); err != nil {
		return err
	}
	m.configChanged()
	return nil
}
