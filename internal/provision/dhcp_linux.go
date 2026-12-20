//go:build linux

package provision

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4/nclient4"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// Inform sends exactly one DHCPINFORM from this computer's own MAC and IP on iface, with
// the model's vendor class, and reads the options of the server's ACK. INFORM allocates
// no address and creates no lease (RFC 2131 §3.4). The user opts in per interface; it
// needs CAP_NET_RAW (raw packet sockets, so the OS's DHCP client keeps port 68).
func Inform(ctx context.Context, iface string, m *models.Model) ([]config.DHCPOption, []Note, error) {
	if iface == "" {
		return nil, nil, errors.New("DHCPINFORM: choose the network interface")
	}
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, nil, fmt.Errorf("DHCPINFORM: %w", err)
	}
	if ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagUp == 0 {
		return nil, nil, fmt.Errorf("DHCPINFORM: interface %s is loopback or down", iface)
	}
	ip, err := firstIPv4(ifc)
	if err != nil {
		return nil, nil, fmt.Errorf("DHCPINFORM: %w", err)
	}
	if err := informAllowed(iface, time.Now()); err != nil {
		return nil, nil, err
	}
	// One try: one packet per press.
	c, err := nclient4.New(iface, nclient4.WithRetry(1), nclient4.WithTimeout(4*time.Second))
	if err != nil {
		return nil, nil, rawErr("DHCPINFORM", err)
	}
	defer c.Close()
	notes := []Note{{Level: "info", Message: fmt.Sprintf("sent one DHCPINFORM on %s from %s (%s), vendor class %q", iface, ip, ifc.HardwareAddr, m.Provisioning.VendorClass)}}
	ack, err := c.Inform(ctx, ip, dhcpModifiers(m)...)
	if err != nil {
		return nil, notes, fmt.Errorf("DHCPINFORM on %s: no answer (%v); many home routers ignore INFORM", iface, err)
	}
	opts, more := dhcpOptions(m, ack)
	notes = append(notes, more...)
	notes = append(notes, Note{Level: "info", Message: fmt.Sprintf("DHCP ACK from %s", ack.ServerIdentifier())})
	return opts, notes, nil
}

// LabDHCP sends DISCOVER from the phone's MAC, exactly like the phone, and reads the
// OFFER. It never sends REQUEST, DECLINE or RELEASE, and it only runs on an interface of
// the lab's isolated DHCP network with no default route (in the lab's svst-cli container).
func LabDHCP(ctx context.Context, iface string, m *models.Model, mac string) ([]config.DHCPOption, []Note, error) {
	if iface == "" {
		return nil, nil, errors.New("lab DHCP: choose the lab network interface")
	}
	ifc, err := net.InterfaceByName(iface)
	if err != nil {
		return nil, nil, fmt.Errorf("lab DHCP: %w", err)
	}
	ip, err := onLabSubnet(ifc)
	if err != nil {
		return nil, nil, err
	}
	if hasDefaultRoute(iface) {
		return nil, nil, fmt.Errorf("lab DHCP: interface %s has a default route, so it isn't the isolated lab network: refusing", iface)
	}
	hw, err := net.ParseMAC(models.FormatMAC(mac))
	if err != nil {
		return nil, nil, fmt.Errorf("lab DHCP: MAC %q: %w", mac, err)
	}
	c, err := nclient4.New(iface, nclient4.WithHWAddr(hw), nclient4.WithRetry(2), nclient4.WithTimeout(3*time.Second))
	if err != nil {
		return nil, nil, rawErr("lab DHCP", err)
	}
	defer c.Close()
	offer, err := c.DiscoverOffer(ctx, dhcpModifiers(m)...)
	if err != nil {
		return nil, nil, fmt.Errorf("lab DHCP on %s: %w", iface, err)
	}
	opts, notes := dhcpOptions(m, offer)
	notes = append([]Note{{Level: "info", Message: fmt.Sprintf("DHCP OFFER of %s from %s on %s (%s, %s); no REQUEST sent", offer.YourIPAddr, offer.ServerIdentifier(), iface, ip, hw)}}, notes...)
	return opts, notes, nil
}

func rawErr(what string, err error) error {
	if errors.Is(err, syscall.EPERM) || errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%s needs raw sockets: run as root or give the program CAP_NET_RAW (sudo setcap cap_net_raw+ep <program>): %w", what, err)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// hasDefaultRoute reports whether iface carries an IPv4 default route (/proc/net/route).
func hasDefaultRoute(iface string) bool {
	b, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return true // can't tell: assume the worst
	}
	for _, ln := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(ln)
		if len(f) > 2 && f[0] == iface && f[1] == "00000000" {
			return true
		}
	}
	return false
}
