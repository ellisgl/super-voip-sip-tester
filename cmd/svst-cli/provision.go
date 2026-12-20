package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/EllisGL/super-voip-sip-tester/internal/provision"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// cmdProvision fetches and checks a model's provisioning files, like the emulated phone
// would, and prints what it found. It never registers or calls.
func cmdProvision(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("provision", flag.ContinueOnError)
	fl.SetOutput(stderr)
	var files, dhcp, overrides multi
	model := fl.String("model", "", "phone model ID (svst-cli provision -models lists them)")
	list := fl.Bool("models", false, "list the models and their files")
	mac := fl.String("mac", "", "the phone's MAC address (default: generated for the model)")
	url := fl.String("url", "", "provisioning server: tftp://, http(s)://, ftp:// or file:// (a folder)")
	fl.Var(&files, "file", "import a file instead of fetching (repeat, in the model's order)")
	fl.Var(&dhcp, "dhcp", "simulated DHCP option CODE=VALUE, e.g. 66=http://host/ (repeat)")
	discovery := fl.String("discovery", "", "find the server: hostlease (this computer's lease), inform (send ONE DHCPINFORM; opt-in), lab (DHCP DISCOVER, lab network only)")
	iface := fl.String("interface", "", "network interface for -discovery")
	user := fl.String("user", "", "server login user")
	password := fl.String("password", os.Getenv("SVST_PROVISION_PASSWORD"), "server login password (or $SVST_PROVISION_PASSWORD)")
	ca := fl.String("ca", "", "extra CA file (PEM) for HTTPS")
	cert := fl.String("cert", "", "HTTPS client certificate (PEM)")
	key := fl.String("key", "", "HTTPS client key (PEM)")
	insecure := fl.Bool("insecure", false, "skip HTTPS certificate checks")
	fl.Var(&overrides, "set", "local override SETTING=VALUE (repeat)")
	asJSON := fl.Bool("json", false, "print the result as JSON")
	show := fl.Bool("show", false, "print the fetched files too")
	info := fl.Bool("v", false, "also list settings the emulation doesn't use")
	timeout := fl.Duration("timeout", 60*time.Second, "overall time limit")
	if err := fl.Parse(args); err != nil {
		return exitUsage
	}
	if *list {
		for _, m := range models.All() {
			fmt.Fprintf(stdout, "%-22s %-32s %-11s %s\n", m.ID, m.DisplayName(), m.Format, strings.Join(m.Provisioning.Files, " "))
		}
		return exitOK
	}
	m, ok := models.Get(*model)
	if !ok {
		fmt.Fprintf(stderr, "svst-cli provision: -model: unknown model %q (see -models)\n", *model)
		return exitUsage
	}
	if *mac == "" {
		*mac = m.GenerateMAC("svst-cli")
	}
	pv := config.Provisioning{URL: *url, Interface: *iface, User: *user, CAFile: *ca, ClientCert: *cert, ClientKey: *key, Insecure: *insecure, Files: files}
	switch {
	case *discovery != "":
		switch d := config.Discovery(*discovery); d {
		case config.DiscoverHostLease, config.DiscoverInform, config.DiscoverLab:
			pv.Discovery = d
		default:
			fmt.Fprintf(stderr, "svst-cli provision: -discovery %q: want hostlease, inform or lab\n", *discovery)
			return exitUsage
		}
	case len(files) > 0:
		pv.Discovery = config.DiscoverFile
	case len(dhcp) > 0:
		pv.Discovery = config.DiscoverSimulated
		for _, d := range dhcp {
			c, v, _ := strings.Cut(d, "=")
			var code int
			if _, err := fmt.Sscan(c, &code); err != nil {
				fmt.Fprintf(stderr, "svst-cli provision: -dhcp %q: want CODE=VALUE\n", d)
				return exitUsage
			}
			pv.DHCPOptions = append(pv.DHCPOptions, config.DHCPOption{Code: code, Value: v})
		}
	case *url == "":
		fmt.Fprintln(stderr, "svst-cli provision: give -url, -file, -dhcp or -discovery")
		return exitUsage
	}
	for _, o := range overrides {
		k, v, _ := strings.Cut(o, "=")
		pv.Overrides = append(pv.Overrides, config.Setting{Key: strings.TrimSpace(k), Value: strings.TrimSpace(v)})
	}
	if err := pv.Validate(); err != nil {
		fmt.Fprintln(stderr, "svst-cli provision:", err)
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	r := provision.Run(ctx, provision.Request{Model: m, MAC: *mac, Prov: pv, Password: *password})
	if *asJSON {
		e := json.NewEncoder(stdout)
		e.SetIndent("", "  ")
		_ = e.Encode(r)
	} else {
		printProvision(stdout, m, r, *show, *info)
	}
	if !r.OK() {
		return exitFailed
	}
	return exitOK
}

func printProvision(w io.Writer, m *models.Model, r *provision.Result, show, info bool) {
	fmt.Fprintf(w, "%s, MAC %s\nserver: %s (%s)\n\nfiles:\n", m.DisplayName(), r.MAC, r.BaseURL, r.Source)
	for _, f := range r.Files {
		extra := ""
		if f.Status == "ok" {
			extra = fmt.Sprintf(" (%d bytes)", f.Size)
		}
		if f.Error != "" {
			extra = ": " + f.Error
		}
		fmt.Fprintf(w, "  %-8s %s%s\n", f.Status, f.Name, extra)
		if show && f.Status == "ok" {
			for _, ln := range strings.Split(strings.TrimRight(string(f.Data), "\n"), "\n") {
				fmt.Fprintf(w, "           | %s\n", ln)
			}
		}
	}
	fmt.Fprintln(w, "\naccounts:")
	if len(r.Accounts) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, a := range r.Accounts {
		state := "enabled"
		if !a.Enabled {
			state = "disabled"
		}
		pw := "no password"
		if a.HasPassword {
			pw = "password set"
		}
		tr := a.Transport
		if tr == "" {
			tr = "udp"
		}
		port := ""
		if a.Port > 0 {
			port = fmt.Sprintf(":%d", a.Port)
		}
		fmt.Fprintf(w, "  %d %-8s %s@%s%s %s, auth %q, %s, %q\n", a.Index, state, a.User, a.Server, port, tr, a.AuthUser, pw, a.DisplayName)
	}
	fmt.Fprintln(w, "\nkeys:")
	if len(r.Keys) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, k := range r.Keys {
		where := fmt.Sprintf("key %d", k.Index)
		if k.Module > 0 {
			where = fmt.Sprintf("module %d key %d", k.Module, k.Index)
		}
		fmt.Fprintf(w, "  %-16s %-9s %-8s %s\n", where, k.Kind, k.Value, k.Label)
	}
	if r.BLFList != "" {
		fmt.Fprintf(w, "  BLF list: %s\n", r.BLFList)
	}
	fmt.Fprintln(w)
	hidden := 0
	for _, n := range r.Notes {
		if n.Level == "info" && !info {
			hidden++
			continue
		}
		fmt.Fprintf(w, "%s\n", n)
	}
	if hidden > 0 {
		fmt.Fprintf(w, "(%d settings not used by the emulation: -v lists them)\n", hidden)
	}
	if r.OK() {
		fmt.Fprintf(w, "result: usable, %d warning(s)\n", r.Count("warn"))
	} else {
		fmt.Fprintf(w, "result: NOT usable, %d error(s), %d warning(s)\n", r.Count("error"), r.Count("warn"))
	}
}
