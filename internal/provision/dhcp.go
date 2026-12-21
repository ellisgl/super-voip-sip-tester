package provision

import (
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/insomniacslk/dhcp/dhcpv4"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// LabDHCPSubnet is the lab's isolated DHCP network (lab/compose.yaml, internal: true).
// Lab DHCP refuses to run on an interface that isn't on it.
const LabDHCPSubnet = "172.31.69.0/24"

// InformInterval is the shortest time between two DHCPINFORMs on one interface.
const InformInterval = 30 * time.Second

var (
	informMu   sync.Mutex // guards informLast
	informLast = map[string]time.Time{}
)

// informAllowed rate-limits the INFORM probe per interface.
func informAllowed(iface string, now time.Time) error {
	informMu.Lock()
	defer informMu.Unlock()
	if last, ok := informLast[iface]; ok && now.Sub(last) < InformInterval {
		return fmt.Errorf("DHCPINFORM on %s: wait %s (one every %s)", iface, (InformInterval - now.Sub(last)).Round(time.Second), InformInterval)
	}
	informLast[iface] = now
	return nil
}

// dhcpCodes are the options a phone asks for: the model's, then the usual ones.
func dhcpCodes(m *models.Model) []int {
	codes := append([]int{}, m.Provisioning.DHCPOptions...)
	for _, c := range []int{66, 150, 160, 43} {
		if !containsInt(codes, c) {
			codes = append(codes, c)
		}
	}
	return codes
}

// dhcpModifiers adds the model's vendor class (option 60) and parameter request list.
func dhcpModifiers(m *models.Model) []dhcpv4.Modifier {
	var req []dhcpv4.OptionCode
	for _, c := range dhcpCodes(m) {
		req = append(req, dhcpv4.GenericOptionCode(c))
	}
	mods := []dhcpv4.Modifier{dhcpv4.WithRequestedOptions(req...)}
	if vc := m.Provisioning.VendorClass; vc != "" {
		mods = append(mods, dhcpv4.WithOption(dhcpv4.OptClassIdentifier(vc)))
	}
	return mods
}

// dhcpOptions reads the provisioning options from a DHCP answer.
func dhcpOptions(m *models.Model, msg *dhcpv4.DHCPv4) ([]config.DHCPOption, []Note) {
	var opts []config.DHCPOption
	var notes []Note
	for _, c := range dhcpCodes(m) {
		b := msg.Options.Get(dhcpv4.GenericOptionCode(c))
		if len(b) == 0 {
			continue
		}
		var v string
		switch {
		case c == 150 && len(b)%4 == 0:
			var ips []string
			for i := 0; i+4 <= len(b); i += 4 {
				ips = append(ips, net.IP(b[i:i+4]).String())
			}
			v = strings.Join(ips, ",")
		case printable(b):
			v = strings.TrimRight(string(b), "\x00")
		default:
			v = hex.EncodeToString(b)
			notes = append(notes, Note{Level: "info", Message: fmt.Sprintf("DHCP option %d is binary (%s): not used", c, v)})
			continue
		}
		opts = append(opts, config.DHCPOption{Code: c, Value: v})
	}
	return opts, notes
}

func printable(b []byte) bool {
	for _, r := range strings.TrimRight(string(b), "\x00") {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// onLabSubnet checks that an interface has an address on LabDHCPSubnet.
func onLabSubnet(ifc *net.Interface) (net.IP, error) {
	_, lab, _ := net.ParseCIDR(LabDHCPSubnet)
	addrs, err := ifc.Addrs()
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && lab.Contains(n.IP) {
			return n.IP, nil
		}
	}
	return nil, fmt.Errorf("lab DHCP: interface %s is not on the lab DHCP network %s: refusing to send DHCP packets (it only runs inside the lab, see docs/lab.md)", ifc.Name, LabDHCPSubnet)
}

// firstIPv4 is an interface's first IPv4 address.
func firstIPv4(ifc *net.Interface) (net.IP, error) {
	addrs, err := ifc.Addrs()
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			return n.IP.To4(), nil
		}
	}
	return nil, fmt.Errorf("interface %s has no IPv4 address", ifc.Name)
}
