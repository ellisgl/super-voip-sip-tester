//go:build !linux

package provision

import (
	"context"
	"errors"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// Inform is Linux-only (raw packet sockets).
func Inform(ctx context.Context, iface string, m *models.Model) ([]config.DHCPOption, []Note, error) {
	return nil, nil, errors.New("DHCPINFORM probe: only available on Linux; use simulated DHCP or this computer's lease")
}

// LabDHCP only runs in the lab's Linux container.
func LabDHCP(ctx context.Context, iface string, m *models.Model, mac string) ([]config.DHCPOption, []Note, error) {
	return nil, nil, errors.New("lab DHCP: only available on Linux, inside the lab (docs/lab.md)")
}
