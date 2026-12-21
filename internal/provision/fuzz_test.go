package provision

import (
	"net"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/insomniacslk/dhcp/dhcpv4"
)

// Fuzz tests: `go test` runs the seeds; `make fuzz` explores. Provisioning files, DHCP
// replies and lease files come from the network or other programs: whatever they hold,
// reading them returns notes, never a panic. No test here sends a packet.

// fuzzModels is one model per provisioning format.
func fuzzModels() []*models.Model {
	var out []*models.Model
	seen := map[models.Format]bool{}
	for _, m := range models.All() {
		if !seen[m.Format] {
			seen[m.Format] = true
			out = append(out, m)
		}
	}
	return out
}

func FuzzParseFile(f *testing.F) {
	ms := fuzzModels()
	golden, _ := filepath.Glob("testdata/*/*")
	for _, p := range golden {
		b, err := os.ReadFile(p)
		if err != nil || len(b) > 64<<10 {
			continue
		}
		for i := range ms {
			f.Add(uint8(i), filepath.Base(p), b)
		}
	}
	f.Add(uint8(0), "x.cfg", []byte("#!version:1.0.0.1\naccount.1.sip_server_host = [::1\nmemorykey.99999999999.type = 16\n"))
	f.Add(uint8(1), "x.xml", []byte(`<flat-profile><Profile_Rule_B>../../$MA.xml</Profile_Rule_B></flat-profile>`))
	f.Add(uint8(2), "x.xml", []byte(`<polycomConfig CONFIG_FILES="a.cfg, ,../b.cfg"><reg reg.1.address="x"/></polycomConfig>`))
	f.Fuzz(func(t *testing.T, pick uint8, name string, data []byte) {
		m := ms[int(pick)%len(ms)]
		r := &Result{Model: m.ID, MAC: "00:15:65:12:34:56", Settings: NewSettings()}
		st, notes, err := parseFile(m.Format, name, data)
		r.Notes = append(r.Notes, notes...)
		if err != nil {
			return
		}
		for _, s := range st {
			r.Settings.Set(s)
		}
		if r.Settings.Len() == 0 {
			return
		}
		interpret(m, r.Settings, r)
		// The files a first one points to are resolved against the server's URL.
		switch m.Format {
		case models.FormatSPA:
			for _, rule := range spaRules(r.Settings) {
				_ = resolve("http://192.0.2.1/p/", spaMacros(rule, m, r.MAC))
			}
		case models.FormatPolycom:
			for _, n := range polycomFiles(r.Settings, r.MAC) {
				_ = resolve("tftp://192.0.2.1/", n)
			}
		}
		_ = r.Account()
	})
}

// A DHCP reply (lab or simulated) as received, then the provisioning URL in it.
func FuzzDHCPOptions(f *testing.F) {
	ms := fuzzModels()
	d, _ := dhcpv4.New(dhcpv4.WithHwAddr(net.HardwareAddr{0, 0x0d, 0x28, 0, 0, 1}))
	d.UpdateOption(dhcpv4.Option{Code: dhcpv4.GenericOptionCode(150), Value: dhcpv4.IPs{net.IPv4(10, 0, 0, 5)}})
	d.UpdateOption(dhcpv4.OptTFTPServerName("tftp://192.0.2.1/"))
	d.UpdateOption(dhcpv4.Option{Code: dhcpv4.OptionVendorSpecificInformation, Value: dhcpv4.OptionGeneric{Data: []byte{1, 2, 0xff}}})
	for i := range ms {
		f.Add(uint8(i), d.ToBytes())
	}
	f.Fuzz(func(t *testing.T, pick uint8, b []byte) {
		m := ms[int(pick)%len(ms)]
		msg, err := dhcpv4.FromBytes(b)
		if err != nil {
			return
		}
		opts, _ := dhcpOptions(m, msg)
		_, _, _ = FromOptions(m, opts)
	})
}

// Option values as a lease file or nmcli gives them, straight into FromOptions.
func FuzzLeaseText(f *testing.F) {
	nm := regexp.MustCompile(`(?m)^DHCP4\.OPTION\[\d+\]:([a-z0-9_-]+) = (.*)$`)
	dh := regexp.MustCompile(`(?m)^\s*option ([a-z0-9-]+) "?([^";]*)"?;`)
	f.Add("DHCP4.OPTION[1]:tftp_server_name = tftp://192.0.2.1/\nDHCP4.OPTION[2]:bootfile_name = x\n")
	f.Add("lease {\n  option tftp-server-name \"http://[::1]:8780/ast/\";\n  option vendor-encapsulated-options 1:2:3;\n}\n")
	f.Add("option tftp-server-name \"%zz://\x00\";\n")
	ms := fuzzModels()
	f.Fuzz(func(t *testing.T, text string) {
		for _, re := range []*regexp.Regexp{nm, dh} {
			opts := parseLeaseText(text, re)
			for _, m := range ms {
				_, _, _ = FromOptions(m, opts)
			}
		}
	})
}
