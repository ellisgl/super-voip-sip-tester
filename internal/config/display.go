package config

import "fmt"

// Display is how the UI looks and reacts (Phase 9, accessibility): [display] in
// config.toml. The zero value follows the system for theme and motion, at 100%.
type Display struct {
	// Theme is "light" or "dark"; empty follows the system (prefers-color-scheme).
	Theme string `toml:"theme,omitempty" json:"theme"`
	// Motion is "reduce" (no pulsing lamps or flashes) or "full"; empty follows the
	// system (prefers-reduced-motion).
	Motion string `toml:"motion,omitempty" json:"motion"`
	// Scale is the UI text size in percent, 100–200; 0 means 100.
	Scale int `toml:"scale,omitempty" json:"scale"`
	// NoShortcuts turns the keyboard shortcuts off.
	NoShortcuts bool `toml:"no_shortcuts,omitempty" json:"noShortcuts"`
}

// Validate checks the display settings before they are saved.
func (d Display) Validate() error {
	switch d.Theme {
	case "", "light", "dark":
	default:
		return fmt.Errorf("theme %q: use light, dark or empty (system)", d.Theme)
	}
	switch d.Motion {
	case "", "reduce", "full":
	default:
		return fmt.Errorf("motion %q: use reduce, full or empty (system)", d.Motion)
	}
	if d.Scale != 0 && (d.Scale < 100 || d.Scale > 200) {
		return fmt.Errorf("text size %d%%: use 100 to 200", d.Scale)
	}
	return nil
}

// Display returns the display settings.
func (s *Store) Display() Display {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f.Display
}

// SetDisplay validates and saves the display settings.
func (s *Store) SetDisplay(d Display) error {
	if err := d.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.f.Display = d
	return s.saveConfigLocked()
}
