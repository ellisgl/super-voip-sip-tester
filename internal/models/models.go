// Package models is the catalog of emulated desk phones (PLAN.md Phase 6): what each model
// fetches when it provisions, how it identifies itself in SIP, how many keys it has, which
// expansion modules attach to it, and how it reacts to check-sync and intercom calls.
//
// None of these phones were available while writing this: every value comes from the
// vendors' admin guides or is an assumption. Model.Verified lists the fields that come
// from documentation; everything else is assumed. See PLAN.md §6.1 for the sources.
package models

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Format is a provisioning file format family; each has its own parser (internal/provision).
type Format string

const (
	FormatCisco       Format = "cisco-sip"   // Cisco 79x0 SIP firmware: "key: value" (.cnf)
	FormatSPA         Format = "spa"         // Cisco/Linksys SPA: XML <flat-profile>
	FormatAastra      Format = "aastra"      // Aastra/Mitel: "key: value"
	FormatGrandstream Format = "grandstream" // Grandstream: XML P-values
	FormatPanasonic   Format = "panasonic"   // Panasonic: KEY="value" with a fixed first line
	FormatPolycom     Format = "polycom"     // Polycom UCS: XML attributes, master file + CONFIG_FILES
	FormatVTech       Format = "vtech"       // VTech: module.key = value
	FormatYealink     Format = "yealink"     // Yealink: key = value with a #!version header
)

// Module is an expansion module (sidecar) type.
type Module struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Keys  int    `json:"keys"`  // keys per page
	Pages int    `json:"pages"` // 1 if the module has no pages
}

// TotalKeys is the number of addressable keys on the module (all pages).
func (m Module) TotalKeys() int { return m.Keys * max(m.Pages, 1) }

// Provisioning describes how the model finds and fetches its configuration.
type Provisioning struct {
	Protocols []string `json:"protocols"` // tftp, http, https, ftp (first = the model's default)
	// Files are requested in order. Macros: {MAC} upper-case MAC, {mac} lower-case MAC,
	// {MODEL} the model name as the phone writes it (Model.FileModel). A leading "?" marks
	// a file that may be missing. "a|b" tries a, then b, and uses the first that exists.
	Files []string `json:"files"`
	// DHCPOptions in order of precedence (66 TFTP server name, 150 Cisco TFTP servers,
	// 159/160 provisioning URL, 43 vendor specific).
	DHCPOptions []int  `json:"dhcpOptions"`
	VendorClass string `json:"vendorClass"` // DHCP option 60
	FTPUser     string `json:"ftpUser,omitempty"`
	FTPPassword string `json:"ftpPassword,omitempty"`
}

// AutoAnswer is when the model answers by itself (intercom/paging).
type AutoAnswer struct {
	CallInfo  bool     `json:"callInfo"`  // Call-Info: <...>;answer-after=N
	AlertInfo []string `json:"alertInfo"` // case-insensitive substrings of Alert-Info
}

// CheckSync is how the model reacts to NOTIFY check-sync (or resync).
type CheckSync struct {
	Events      []string `json:"events"`      // Event header values accepted
	Reboot      bool     `json:"reboot"`      // reboots (re-registers) after fetching
	RebootParam bool     `json:"rebootParam"` // honours ";reboot=true|false" in the Event header
}

// Model is an emulated desk phone: its keys, provisioning files and formats, DHCP
// behaviour and the SIP details it imitates (User-Agent, check-sync events).
type Model struct {
	ID        string `json:"id"`
	Vendor    string `json:"vendor"`
	Name      string `json:"name"`
	FileModel string `json:"fileModel"` // how the model's name appears in file names ({MODEL})
	Format    Format `json:"format"`
	Firmware  string `json:"firmware"`
	// UserAgent is the User-Agent header; {fw} is Firmware, {mac} the lower-case MAC.
	UserAgent string `json:"userAgent"`
	OUI       string `json:"oui"` // vendor MAC prefix for generated MACs, e.g. "0015a5"

	Accounts   int      `json:"accounts"`   // SIP accounts the phone can register
	LineKeys   int      `json:"lineKeys"`   // dedicated line (call appearance) keys
	Keys       int      `json:"keys"`       // programmable keys on the phone body
	Modules    []Module `json:"modules"`    // expansion modules that fit
	MaxModules int      `json:"maxModules"` // how many can be attached

	Provisioning Provisioning `json:"provisioning"`
	RPID         bool         `json:"rpid"` // sends Remote-Party-ID on INVITE
	AutoAnswer   AutoAnswer   `json:"autoAnswer"`
	CheckSync    CheckSync    `json:"checkSync"`

	Verified []string `json:"verified"` // fields taken from vendor documentation
	Notes    string   `json:"notes,omitempty"`
}

// DisplayName is "Vendor Name".
func (m *Model) DisplayName() string { return m.Vendor + " " + m.Name }

// UA returns the model's User-Agent for a MAC (any format).
func (m *Model) UA(mac string) string {
	r := strings.NewReplacer("{fw}", m.Firmware, "{mac}", strings.ToLower(NormalizeMAC(mac)))
	return r.Replace(m.UserAgent)
}

// Module returns the expansion module type by ID; "" picks the model's first one.
func (m *Model) Module(id string) (Module, bool) {
	if len(m.Modules) == 0 {
		return Module{}, false
	}
	if id == "" {
		return m.Modules[0], true
	}
	i := slices.IndexFunc(m.Modules, func(x Module) bool { return x.ID == id })
	if i < 0 {
		return Module{}, false
	}
	return m.Modules[i], true
}

// DefaultLines is how many simultaneous calls the emulated phone handles (1..4).
func (m *Model) DefaultLines() int { return min(max(m.LineKeys, 1), 4) }

// AutoAnswers reports whether an incoming INVITE with these headers is answered
// automatically (an intercom or paging call).
func (m *Model) AutoAnswers(callInfo, alertInfo []string) bool {
	if m.AutoAnswer.CallInfo {
		for _, v := range callInfo {
			if strings.Contains(strings.ToLower(v), "answer-after") {
				return true
			}
		}
	}
	for _, v := range alertInfo {
		lv := strings.ToLower(v)
		for _, s := range m.AutoAnswer.AlertInfo {
			if strings.Contains(lv, strings.ToLower(s)) {
				return true
			}
		}
	}
	return false
}

// CheckSyncEvent reports whether an Event header value is a check-sync for this model and
// whether the phone reboots (re-registers) afterwards.
func (m *Model) CheckSyncEvent(event string) (ok, reboot bool) {
	name, params, _ := strings.Cut(strings.TrimSpace(event), ";")
	name = strings.ToLower(strings.TrimSpace(name))
	if !slices.Contains(m.CheckSync.Events, name) {
		return false, false
	}
	reboot = m.CheckSync.Reboot
	if m.CheckSync.RebootParam {
		for p := range strings.SplitSeq(params, ";") {
			k, v, _ := strings.Cut(strings.TrimSpace(p), "=")
			if strings.EqualFold(k, "reboot") {
				reboot = strings.EqualFold(strings.Trim(v, `"`), "true")
			}
		}
	}
	return true, reboot
}

// NormalizeMAC strips separators and returns 12 lower-case hex digits, or "" if mac is
// not a MAC address.
func NormalizeMAC(mac string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(mac) {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
			b.WriteRune(r)
		case r == ':' || r == '-' || r == '.' || r == ' ':
		default:
			return ""
		}
	}
	if b.Len() != 12 {
		return ""
	}
	return b.String()
}

// FormatMAC writes a normalized MAC as aa:bb:cc:dd:ee:ff.
func FormatMAC(mac string) string {
	n := NormalizeMAC(mac)
	if n == "" {
		return mac
	}
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = n[2*i : 2*i+2]
	}
	return strings.Join(parts, ":")
}

// GenerateMAC makes a MAC with the model's vendor prefix; seed picks the last three bytes
// (stable for a phone slot).
func (m *Model) GenerateMAC(seed string) string {
	var h uint32 = 2166136261
	for i := 0; i < len(seed); i++ {
		h = (h ^ uint32(seed[i])) * 16777619
	}
	return FormatMAC(fmt.Sprintf("%s%06x", m.OUI, h&0xffffff))
}

// FileName expands one file-name macro set for a MAC.
func (m *Model) FileName(name, mac string) string {
	n := NormalizeMAC(mac)
	return strings.NewReplacer("{MAC}", strings.ToUpper(n), "{mac}", n, "{MODEL}", m.FileModel).Replace(name)
}

// All returns the catalog, sorted by vendor and name.
func All() []*Model {
	out := slices.Clone(catalog)
	slices.SortFunc(out, func(a, b *Model) int {
		return cmp.Or(cmp.Compare(a.Vendor, b.Vendor), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// Get finds a model by ID.
func Get(id string) (*Model, bool) {
	i := slices.IndexFunc(catalog, func(m *Model) bool { return m.ID == id })
	if i < 0 {
		return nil, false
	}
	return catalog[i], true
}
