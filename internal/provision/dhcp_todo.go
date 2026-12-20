package provision

import (
	"context"
	"errors"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// Inform sends one DHCPINFORM (step 6f).
func Inform(ctx context.Context, iface string, m *models.Model) ([]config.DHCPOption, []Note, error) {
	return nil, nil, errors.New("DHCPINFORM probe: not available yet")
}

// LabDHCP runs DISCOVER/OFFER on the lab's isolated network (step 6f).
func LabDHCP(ctx context.Context, iface string, m *models.Model, mac string) ([]config.DHCPOption, []Note, error) {
	return nil, nil, errors.New("lab DHCP: not available yet")
}
