package phone

import (
	"errors"
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// A removed phone stays down: a re-provisioning that ends after the removal must not
// start it again.
func TestCloseRefusesStart(t *testing.T) {
	p := New(Settings{Slot: config.PhoneSlot{ID: "x", Name: "X", Lines: 1}}, func(State) {}, nil)
	p.Close()
	if err := p.Start(); !errors.Is(err, ErrClosed) {
		t.Errorf("Start after Close: %v", err)
	}
	if err := p.Apply(Settings{Slot: config.PhoneSlot{ID: "x", Name: "X", Lines: 2}}); !errors.Is(err, ErrClosed) {
		t.Errorf("Apply after Close: %v", err)
	}
}
