package provision

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// Discover finds the provisioning server for the DHCP-based modes (PLAN.md §6.2). Only
// the inform and lab modes send packets, and only when the user picks them.
func Discover(ctx context.Context, req Request) (string, string, []Note, error) {
	var opts []config.DHCPOption
	var source string
	var notes []Note
	switch req.Prov.Discovery {
	case config.DiscoverSimulated:
		opts, source = req.Prov.DHCPOptions, "simulated DHCP"
	case config.DiscoverHostLease:
		var err error
		opts, notes, err = HostLease(ctx, req.Prov.Interface)
		if err != nil {
			return "", "", notes, err
		}
		source = "this computer's DHCP lease"
	case config.DiscoverInform:
		var err error
		opts, notes, err = Inform(ctx, req.Prov.Interface, req.Model)
		if err != nil {
			return "", "", notes, err
		}
		source = "DHCPINFORM"
	case config.DiscoverLab:
		var err error
		opts, notes, err = LabDHCP(ctx, req.Prov.Interface, req.Model, req.MAC)
		if err != nil {
			return "", "", notes, err
		}
		source = "lab DHCP"
	default:
		return "", "", nil, fmt.Errorf("discovery %q has no DHCP options", req.Prov.Discovery)
	}
	u, code, err := FromOptions(req.Model, opts)
	if err != nil {
		return "", "", notes, err
	}
	return u, fmt.Sprintf("%s option %d", source, code), notes, nil
}

// FromOptions picks the provisioning URL from DHCP options the way the model does: the
// first of its options (in its order of precedence) that is present wins.
func FromOptions(m *models.Model, opts []config.DHCPOption) (string, int, error) {
	if len(opts) == 0 {
		return "", 0, fmt.Errorf("no DHCP options")
	}
	order := m.Provisioning.DHCPOptions
	var have []string
	for _, o := range opts {
		have = append(have, fmt.Sprint(o.Code))
	}
	def := "tftp"
	if len(m.Provisioning.Protocols) > 0 {
		def = m.Provisioning.Protocols[0]
	}
	for _, code := range order {
		for _, o := range opts {
			v := strings.TrimSpace(o.Value)
			if o.Code != code || v == "" {
				continue
			}
			switch code {
			case 150:
				// Cisco: a list of TFTP server addresses.
				first := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == ';' })[0]
				return "tftp://" + hostOnly(first) + "/", code, nil
			case 66:
				// A host name or address means TFTP; phones also accept a full URL here.
				if strings.Contains(v, "://") {
					return v, code, nil
				}
				return "tftp://" + hostOnly(v) + "/", code, nil
			case 43:
				if strings.Contains(v, "://") {
					return v, code, nil
				}
				return "", 0, fmt.Errorf("option 43 %q: only a plain URL is understood (vendor sub-options are not)", v)
			default: // 159, 160: a URL; without a scheme, the model's default protocol
				if strings.Contains(v, "://") {
					return v, code, nil
				}
				return def + "://" + v, code, nil
			}
		}
	}
	return "", 0, fmt.Errorf("none of the options the %s reads (%s) is set (have %s)", m.DisplayName(), joinInts(order), strings.Join(have, ", "))
}

func hostOnly(v string) string {
	v = strings.TrimSpace(v)
	if net.ParseIP(v) != nil && strings.Contains(v, ":") {
		return "[" + v + "]"
	}
	return v
}

func joinInts(n []int) string {
	s := make([]string, len(n))
	for i, x := range n {
		s[i] = fmt.Sprint(x)
	}
	return strings.Join(s, ", ")
}
