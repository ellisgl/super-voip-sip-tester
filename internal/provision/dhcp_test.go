package provision

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4"
)

// No test here sends a packet: they build and read DHCP messages in memory, and check
// that lab DHCP refuses interfaces that aren't on the lab network.

func TestDHCPOptions(t *testing.T) {
	m := model(t, "cisco-7960")
	d, _ := dhcpv4.New(dhcpv4.WithHwAddr(net.HardwareAddr{0, 0x0d, 0x28, 0, 0, 1}))
	for _, mod := range dhcpModifiers(m) {
		mod(d)
	}
	if vc := d.ClassIdentifier(); !strings.HasPrefix(vc, "Cisco Systems, Inc. IP Phone") {
		t.Errorf("vendor class %q", vc)
	}
	if !d.IsOptionRequested(dhcpv4.GenericOptionCode(150)) || !d.IsOptionRequested(dhcpv4.OptionTFTPServerName) {
		t.Errorf("parameter request list %v", d.ParameterRequestList())
	}
	d.UpdateOption(dhcpv4.Option{Code: dhcpv4.GenericOptionCode(150), Value: dhcpv4.IPs{net.IPv4(10, 0, 0, 5), net.IPv4(10, 0, 0, 6)}})
	d.UpdateOption(dhcpv4.OptTFTPServerName("tftp://192.0.2.1/"))
	d.UpdateOption(dhcpv4.Option{Code: dhcpv4.OptionVendorSpecificInformation, Value: dhcpv4.OptionGeneric{Data: []byte{1, 2, 0xff}}})
	opts, notes := dhcpOptions(m, d)
	if len(opts) != 2 || opts[0].Code != 150 || opts[0].Value != "10.0.0.5,10.0.0.6" || opts[1].Code != 66 {
		t.Fatalf("options %+v", opts)
	}
	if len(notes) != 1 || !strings.Contains(notes[0].Message, "option 43 is binary") {
		t.Errorf("notes %v", notes)
	}
	// The model's precedence: 150 wins over 66.
	if u, code, _ := FromOptions(m, opts); u != "tftp://10.0.0.5/" || code != 150 {
		t.Errorf("FromOptions %s %d", u, code)
	}
}

func TestLabDHCPRefusesOtherNetworks(t *testing.T) {
	lo := "lo"
	if ifs, _ := net.Interfaces(); len(ifs) > 0 {
		for _, i := range ifs {
			if i.Flags&net.FlagLoopback != 0 {
				lo = i.Name
			}
		}
	}
	_, _, err := LabDHCP(context.Background(), lo, model(t, "yealink-t28p"), "001565000001")
	if err == nil || !(strings.Contains(err.Error(), "refusing") || strings.Contains(err.Error(), "only available")) {
		t.Fatalf("lab DHCP on %s: %v", lo, err)
	}
	if _, _, err := LabDHCP(context.Background(), "", model(t, "yealink-t28p"), ""); err == nil {
		t.Fatal("no interface accepted")
	}
}

func TestInformRateLimit(t *testing.T) {
	now := time.Now()
	if err := informAllowed("test0", now); err != nil {
		t.Fatal(err)
	}
	if err := informAllowed("test0", now.Add(5*time.Second)); err == nil || !strings.Contains(err.Error(), "wait 25s") {
		t.Fatalf("second inform: %v", err)
	}
	if err := informAllowed("test0", now.Add(InformInterval)); err != nil {
		t.Fatal(err)
	}
}
