package config

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Setup is how an emulated phone gets its accounts and keys (PLAN.md §6.3).
type Setup string

const (
	SetupManual      Setup = ""            // profile + account of the slot, keys from Slot.Keys
	SetupProvisioned Setup = "provisioned" // accounts and keys from provisioning files
)

// KeyKind is what a programmable key does.
type KeyKind string

const (
	KeyLine      KeyKind = "line"      // a call appearance of the phone's account
	KeyBLF       KeyKind = "blf"       // busy lamp: dialog state of Value (RFC 4235); press dials it
	KeyPresence  KeyKind = "presence"  // presence of Value (PIDF); press dials it
	KeySpeedDial KeyKind = "speeddial" // press dials Value
	KeyVoicemail KeyKind = "voicemail" // message-waiting lamp (RFC 3842); press dials Value
	KeyPark      KeyKind = "park"      // press dials Value (a park slot or the park code)
	KeyIntercom  KeyKind = "intercom"  // press dials Value (the PBX's intercom code + extension)
	KeyDND       KeyKind = "dnd"       // press toggles do-not-disturb (calls are refused with 486)
)

// KeyKinds lists the programmable key functions, in the order the UI offers them.
var KeyKinds = []KeyKind{KeyLine, KeyBLF, KeyPresence, KeySpeedDial, KeyVoicemail, KeyPark, KeyIntercom, KeyDND}

// Key is one programmable key. Module 0 is the phone itself; 1..n are expansion modules.
// Index counts from 1 across all pages of the phone or module.
type Key struct {
	Module int     `toml:"module,omitempty" json:"module"`
	Index  int     `toml:"index" json:"index"`
	Kind   KeyKind `toml:"kind" json:"kind"`
	Value  string  `toml:"value,omitempty" json:"value"`
	Label  string  `toml:"label,omitempty" json:"label"`
	// Pickup is dialed before Value when a BLF key is pressed while its lamp rings
	// (directed call pickup, e.g. "**" on FreePBX). "" = press always dials Value.
	Pickup string `toml:"pickup,omitempty" json:"pickup"`
}

// Discovery is how a provisioned phone finds its provisioning server (PLAN.md §6.2).
type Discovery string

const (
	DiscoverFixed     Discovery = ""          // Provisioning.URL (no network traffic)
	DiscoverFile      Discovery = "file"      // files imported from disk (Provisioning.Files)
	DiscoverSimulated Discovery = "simulated" // DHCP options entered by hand (no packets)
	DiscoverHostLease Discovery = "hostlease" // the options in the OS's own DHCP lease (no packets)
	DiscoverInform    Discovery = "inform"    // one DHCPINFORM from the host (opt-in; allocates nothing)
	DiscoverLab       Discovery = "lab"       // full DISCOVER/OFFER, only on the lab's isolated network
)

// Discoveries lists the ways a provisioned phone finds its server, in UI order.
var Discoveries = []Discovery{DiscoverFixed, DiscoverFile, DiscoverSimulated, DiscoverHostLease, DiscoverInform, DiscoverLab}

// DHCPOption is one DHCP option value, as entered for DiscoverSimulated.
type DHCPOption struct {
	Code  int    `toml:"code" json:"code"`
	Value string `toml:"value" json:"value"`
}

// Setting is one raw provisioning setting (vendor key and value), used for overrides.
type Setting struct {
	Key   string `toml:"key" json:"key"`
	Value string `toml:"value" json:"value"`
}

// Provisioning holds a provisioned phone's settings. The provisioning server password is
// kept in Secrets under ProvisioningSecretID(slot); passwords found in provisioning files
// stay in memory.
type Provisioning struct {
	Discovery Discovery `toml:"discovery,omitempty" json:"discovery"`
	// URL is the provisioning server: tftp://host[:port]/dir, http(s)://host[:port]/dir or
	// ftp://host[:port]/dir. The model's file names are added to it.
	URL         string       `toml:"url,omitempty" json:"url"`
	Files       []string     `toml:"files,omitempty" json:"files"`              // DiscoverFile: local files, in model order
	DHCPOptions []DHCPOption `toml:"dhcp_options,omitempty" json:"dhcpOptions"` // DiscoverSimulated
	Interface   string       `toml:"interface,omitempty" json:"interface"`      // hostlease, inform, lab
	User        string       `toml:"user,omitempty" json:"user"`                // HTTP/FTP user ("" = the model's FTP default)
	CAFile      string       `toml:"ca_file,omitempty" json:"caFile"`           // HTTPS: extra trusted CA
	ClientCert  string       `toml:"client_cert,omitempty" json:"clientCert"`   // HTTPS client certificate (PEM)
	ClientKey   string       `toml:"client_key,omitempty" json:"clientKey"`
	Insecure    bool         `toml:"insecure,omitempty" json:"insecure"`   // HTTPS: skip certificate checks
	Overrides   []Setting    `toml:"overrides,omitempty" json:"overrides"` // local changes, applied over the files
	// Profile settings the files can't express: media mode, codecs etc. come from this
	// profile when set; server, port and transport always come from the files.
	BaseProfileID string `toml:"base_profile,omitempty" json:"baseProfileId"`
}

// ProvisioningSecretID is the Secrets key of a slot's provisioning server password.
func ProvisioningSecretID(slotID string) string { return "provisioning:" + slotID }

// Emulated reports whether the slot is an emulated phone model.
func (s PhoneSlot) Emulated() bool { return s.Model != "" }

// ValidateKeys checks a list of keys: kinds, values and duplicates.
func ValidateKeys(keys []Key) error {
	seen := map[[2]int]bool{}
	var errs []string
	for _, k := range keys {
		where := fmt.Sprintf("key %d", k.Index)
		if k.Module > 0 {
			where = fmt.Sprintf("module %d key %d", k.Module, k.Index)
		}
		if k.Index < 1 || k.Module < 0 {
			errs = append(errs, where+": index must be 1 or more")
			continue
		}
		if seen[[2]int{k.Module, k.Index}] {
			errs = append(errs, where+": assigned twice")
		}
		seen[[2]int{k.Module, k.Index}] = true
		if !slices.Contains(KeyKinds, k.Kind) {
			errs = append(errs, fmt.Sprintf("%s: unknown kind %q", where, k.Kind))
			continue
		}
		switch k.Kind {
		case KeyBLF, KeyPresence, KeySpeedDial, KeyPark, KeyIntercom:
			if strings.TrimSpace(k.Value) == "" {
				errs = append(errs, fmt.Sprintf("%s: %s needs a number or extension", where, k.Kind))
			}
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Validate checks the provisioning settings.
func (p Provisioning) Validate() error {
	if !slices.Contains(Discoveries, p.Discovery) {
		return fmt.Errorf("provisioning: unknown discovery %q", p.Discovery)
	}
	switch p.Discovery {
	case DiscoverFixed:
		if strings.TrimSpace(p.URL) == "" {
			return errors.New("provisioning: enter the provisioning server URL")
		}
		if err := ValidateProvisioningURL(p.URL); err != nil {
			return err
		}
	case DiscoverFile:
		if len(p.Files) == 0 {
			return errors.New("provisioning: import at least one file")
		}
	case DiscoverSimulated:
		if len(p.DHCPOptions) == 0 {
			return errors.New("provisioning: enter the DHCP options (66, 150, 160 or 43)")
		}
		for _, o := range p.DHCPOptions {
			if o.Code < 1 || o.Code > 254 {
				return fmt.Errorf("provisioning: DHCP option code %d out of range", o.Code)
			}
		}
	case DiscoverInform, DiscoverLab:
		if strings.TrimSpace(p.Interface) == "" {
			return fmt.Errorf("provisioning: %s discovery needs a network interface", p.Discovery)
		}
	}
	if (p.ClientCert == "") != (p.ClientKey == "") {
		return errors.New("provisioning: a client certificate needs both the certificate and the key")
	}
	return nil
}

// ValidateProvisioningURL checks a provisioning server URL.
func ValidateProvisioningURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && u.Scheme == "file" && u.Path != "" {
		return nil // a local folder (file:///path/to/dir/)
	}
	if err != nil || u.Host == "" {
		return fmt.Errorf("provisioning URL %q: expected scheme://host[:port]/path", raw)
	}
	switch u.Scheme {
	case "tftp", "http", "https", "ftp":
	default:
		return fmt.Errorf("provisioning URL %q: scheme must be tftp, http, https, ftp or file", raw)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("provisioning URL %q: bad port", raw)
		}
	}
	return nil
}
