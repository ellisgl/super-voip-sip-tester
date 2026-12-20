package provision

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// HostLease reads the provisioning options (66, 150, 160) of the computer's own DHCP lease.
// It sends nothing: it only reads what the OS's DHCP client already stored, so it works
// only if that client asked for the options.
func HostLease(ctx context.Context, iface string) ([]config.DHCPOption, []Note, error) {
	switch runtime.GOOS {
	case "linux":
		return linuxLease(ctx, iface)
	case "darwin":
		return macLease(ctx, iface)
	}
	return nil, nil, fmt.Errorf("reading the DHCP lease is not supported on %s: use simulated DHCP options", runtime.GOOS)
}

var leaseNames = map[string]int{
	"tftp-server-name": 66, "tftp_server_name": 66, "option-66": 66, "option_66": 66,
	"option-150": 150, "option_150": 150, "cisco-tftp-servers": 150,
	"option-160": 160, "option_160": 160, "option-159": 159, "option_159": 159,
	"vendor-encapsulated-options": 43, "vendor_encapsulated_options": 43,
}

func linuxLease(ctx context.Context, iface string) ([]config.DHCPOption, []Note, error) {
	var notes []Note
	// NetworkManager knows the options of the current lease.
	if _, err := exec.LookPath("nmcli"); err == nil {
		args := []string{"-t", "-f", "DHCP4", "device", "show"}
		if iface != "" {
			args = append(args, iface)
		}
		out, err := exec.CommandContext(ctx, "nmcli", args...).Output()
		if err == nil {
			// DHCP4.OPTION[12]:tftp_server_name = 192.0.2.10
			opts := parseLeaseText(string(out), regexp.MustCompile(`(?m)^DHCP4\.OPTION\[\d+\]:([a-z0-9_-]+) = (.*)$`))
			if len(opts) > 0 {
				return opts, append(notes, Note{Level: "info", Message: "from NetworkManager (nmcli)"}), nil
			}
			notes = append(notes, Note{Level: "info", Message: "NetworkManager's lease has no option 66/150/160"})
		}
	}
	// dhclient lease files.
	var files []string
	for _, g := range []string{"/var/lib/dhcp/dhclient*.leases", "/var/lib/dhclient/*.lease*", "/var/lib/NetworkManager/*.lease"} {
		m, _ := filepath.Glob(g)
		files = append(files, m...)
	}
	sort.Slice(files, func(i, j int) bool { return modTime(files[i]) > modTime(files[j]) })
	re := regexp.MustCompile(`(?m)^\s*option ([a-z0-9-]+) "?([^";]*)"?;`)
	for _, f := range files {
		if iface != "" && !strings.Contains(filepath.Base(f), iface) {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		// The last lease block in the file is the current one.
		text := string(b)
		if i := strings.LastIndex(text, "lease {"); i >= 0 {
			text = text[i:]
		}
		if opts := parseLeaseText(text, re); len(opts) > 0 {
			return opts, append(notes, Note{Level: "info", Message: "from " + f}), nil
		}
	}
	return nil, notes, fmt.Errorf("no provisioning options (66, 150, 160) in this computer's DHCP lease: its DHCP client may not ask for them")
}

func modTime(p string) int64 {
	if fi, err := os.Stat(p); err == nil {
		return fi.ModTime().UnixNano()
	}
	return 0
}

func parseLeaseText(text string, re *regexp.Regexp) []config.DHCPOption {
	var out []config.DHCPOption
	seen := map[int]bool{}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		code, ok := leaseNames[strings.ToLower(m[1])]
		if !ok || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, config.DHCPOption{Code: code, Value: strings.Trim(strings.TrimSpace(m[2]), `"`)})
	}
	return out
}

// macLease asks ipconfig for options 66, 150 and 160 of the interface's lease.
func macLease(ctx context.Context, iface string) ([]config.DHCPOption, []Note, error) {
	if iface == "" {
		iface = "en0"
	}
	var out []config.DHCPOption
	for _, code := range []int{66, 150, 160} {
		b, err := exec.CommandContext(ctx, "ipconfig", "getoption", iface, fmt.Sprint(code)).Output()
		if err != nil {
			continue
		}
		v := strings.TrimSpace(string(b))
		if v != "" {
			out = append(out, config.DHCPOption{Code: code, Value: v})
		}
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("no provisioning options (66, 150, 160) in the lease of %s", iface)
	}
	return out, []Note{{Level: "info", Message: "from ipconfig getoption " + iface}}, nil
}
