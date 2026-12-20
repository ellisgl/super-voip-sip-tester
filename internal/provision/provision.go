package provision

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// Request is one provisioning run.
type Request struct {
	Model    *models.Model
	MAC      string
	Prov     config.Provisioning
	Password string // provisioning server password (keychain), "" = the model's default
	// Discover finds the server for the DHCP modes (simulated, hostlease, inform, lab).
	// nil uses Discover from this package.
	Discover func(ctx context.Context, req Request) (base, source string, notes []Note, err error)
}

// MaxChased bounds the files one run follows (Profile_Rule_B..D, CONFIG_FILES).
const MaxChased = 16

// Run finds, fetches, parses and interprets a phone's provisioning files. It never
// returns nil; problems are notes in the result.
func Run(ctx context.Context, req Request) *Result {
	m := req.Model
	r := &Result{Model: m.ID, MAC: models.FormatMAC(req.MAC), Settings: NewSettings()}
	start := time.Now()
	defer func() { r.logf("done in %s", time.Since(start).Round(time.Millisecond)) }()
	if models.NormalizeMAC(req.MAC) == "" {
		r.note("error", "", 0, "", "bad MAC address %q", req.MAC)
		return r
	}
	f := &Fetcher{
		User: req.Prov.User, Password: req.Password,
		CAFile: req.Prov.CAFile, ClientCert: req.Prov.ClientCert, ClientKey: req.Prov.ClientKey, Insecure: req.Prov.Insecure,
		Log: func(s string) { r.logf("%s", s) },
	}
	if f.User == "" && m.Provisioning.FTPUser != "" {
		f.User = m.Provisioning.FTPUser
		if f.Password == "" {
			f.Password = m.Provisioning.FTPPassword
		}
	}

	var base string
	switch req.Prov.Discovery {
	case config.DiscoverFixed:
		base, r.Source = req.Prov.URL, "fixed URL"
		if base == "" {
			r.note("error", "", 0, "", "no provisioning URL")
			return r
		}
	case config.DiscoverFile:
		if len(req.Prov.Files) == 0 {
			r.note("error", "", 0, "", "no files to import")
			return r
		}
		r.Source = "imported files"
		files := make([]string, len(req.Prov.Files))
		for i, f := range req.Prov.Files {
			if abs, err := filepath.Abs(f); err == nil {
				f = abs
			}
			files[i] = f
		}
		req.Prov.Files = files
		base = fileURL(filepath.Dir(files[0])) + "/"
	default:
		disc := req.Discover
		if disc == nil {
			disc = Discover
		}
		var notes []Note
		var err error
		base, r.Source, notes, err = disc(ctx, req)
		r.Notes = append(r.Notes, notes...)
		if err != nil {
			r.note("error", "", 0, "", "discovery: %v", err)
			return r
		}
	}
	if !strings.HasSuffix(base, "/") && !looksLikeFile(base) {
		base += "/"
	}
	r.BaseURL = base
	r.logf("%s: %s, MAC %s, from %s (%s)", m.DisplayName(), m.Format, r.MAC, base, r.Source)

	seen := map[string]bool{}
	get := func(name, u string, optional bool) ([]byte, bool) {
		if seen[u] {
			return nil, false
		}
		seen[u] = true
		b, err := f.Fetch(ctx, u)
		file := File{Name: name, URL: u, Size: len(b), Data: b}
		switch {
		case errors.Is(err, ErrNotFound):
			file.Status = "missing"
			if !optional {
				r.note("error", name, 0, "", "not found at %s", u)
			}
		case err != nil:
			file.Status, file.Error = "error", err.Error()
			r.note("error", name, 0, "", "%v", err)
		default:
			file.Status = "ok"
		}
		r.Files = append(r.Files, file)
		return b, err == nil
	}
	apply := func(name string, data []byte) {
		st, notes, err := parseFile(m.Format, name, data)
		r.Notes = append(r.Notes, notes...)
		if err != nil {
			r.note("error", name, 0, "", "%v", err)
			return
		}
		for _, x := range st {
			r.Settings.Set(x)
		}
	}

	if req.Prov.Discovery == config.DiscoverFile {
		for _, p := range req.Prov.Files {
			u := fileURL(p)
			if b, ok := get(filepath.Base(p), u, false); ok {
				apply(filepath.Base(p), b)
			}
		}
	} else {
		for _, pat := range m.Provisioning.Files {
			optional := strings.HasPrefix(pat, "?")
			alts := strings.Split(strings.TrimPrefix(pat, "?"), "|")
			found := false
			for i, alt := range alts {
				name := m.FileName(alt, req.MAC)
				last := i == len(alts)-1
				if b, ok := get(name, resolve(base, name), optional || !last); ok {
					if m.Format == models.FormatGrandstream && !strings.HasSuffix(name, ".xml") && looksBinary(b) {
						r.note("error", name, 0, "", "legacy binary Grandstream file: not supported (use cfg<mac>.xml)")
						break
					}
					apply(name, b)
					found = true
					break
				}
			}
			if !found && !optional && len(alts) > 1 {
				r.note("error", "", 0, "", "none of %s found", strings.Join(alts, ", "))
			}
		}
	}

	// Files the first ones point to.
	chased := 0
	switch m.Format {
	case models.FormatSPA:
		for _, rule := range spaRules(r.Settings) {
			name := spaMacros(rule, m, req.MAC)
			u := resolve(base, name)
			if seen[u] || chased >= MaxChased {
				continue
			}
			chased++
			if b, ok := get(fileBase(name), u, false); ok {
				apply(fileBase(name), b)
			}
		}
	case models.FormatPolycom:
		// CONFIG_FILES: files listed first win, so apply them last.
		files := polycomFiles(r.Settings, req.MAC)
		var got [][2]string
		for _, name := range files {
			if chased >= MaxChased {
				break
			}
			chased++
			if b, ok := get(name, resolve(base, name), false); ok {
				got = append(got, [2]string{name, string(b)})
			}
		}
		slices.Reverse(got)
		for _, g := range got {
			apply(g[0], []byte(g[1]))
		}
	}

	for _, o := range req.Prov.Overrides {
		r.Settings.Set(Setting{Key: o.Key, Value: o.Value, File: "(local override)"})
	}
	if r.Settings.Len() == 0 {
		r.note("error", "", 0, "", "no settings read")
		return r
	}
	interpret(m, r.Settings, r)
	a := r.Account()
	if a != nil {
		r.logf("account %d: %s@%s:%d %s, %d keys, %d warnings", a.Index, a.User, a.Server, a.Port, orUDP(a.Transport), len(r.Keys), r.Count("warn"))
	}
	return r
}

// fileURL makes a file:// URL of an absolute path (C:\x → file:///C:/x).
func fileURL(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

func orUDP(t string) string {
	if t == "" {
		return "udp"
	}
	return t
}

func fileBase(name string) string {
	if u, err := url.Parse(name); err == nil && u.Path != "" {
		return filepath.Base(u.Path)
	}
	return filepath.Base(name)
}

func looksLikeFile(u string) bool {
	p, err := url.Parse(u)
	return err == nil && strings.Contains(filepath.Base(p.Path), ".")
}

// resolve joins a file name or URL to the base URL: absolute URLs stay, "/x" is from the
// server root, "x" is relative to the base directory.
func resolve(base, name string) string {
	if strings.Contains(name, "://") {
		return name
	}
	b, err := url.Parse(base)
	if err != nil {
		return base + name
	}
	if !strings.HasSuffix(b.Path, "/") {
		b.Path = b.Path[:strings.LastIndex(b.Path, "/")+1]
	}
	ref, err := url.Parse(name)
	if err != nil {
		return base + name
	}
	return b.ResolveReference(ref).String()
}

// spaMacros expands SPA profile rule macros: $MA (MAC, lower case), $MAU (upper),
// $PSN (product series, e.g. 504G), $SN (serial: the MAC here).
func spaMacros(rule string, m *models.Model, mac string) string {
	n := models.NormalizeMAC(mac)
	r := strings.NewReplacer("$MAU", strings.ToUpper(n), "$MA", n, "$PSN", m.FileModel, "$SN", strings.ToUpper(n),
		"$(MAU)", strings.ToUpper(n), "$(MA)", n, "$(PSN)", m.FileModel)
	return r.Replace(rule)
}

// Profile builds the connection profile and account of the first enabled account.
// base is the profile used for what the files can't say (media, codecs); its server,
// port and transport are replaced. The password is returned separately (memory only).
func (r *Result) Profile(base config.Profile, slotID string) (config.Profile, config.Account, string, error) {
	a := r.Account()
	if a == nil {
		return config.Profile{}, config.Account{}, "", errors.New("no enabled account")
	}
	p := base
	p.ID = "provisioned:" + slotID
	p.Name = fmt.Sprintf("Provisioned (%s)", r.Model)
	p.Server, p.Port, p.Lookup = a.Server, a.Port, ""
	switch a.Transport {
	case "tcp":
		p.Transport = config.TCP
	case "tls":
		p.Transport = config.TLS
	default:
		p.Transport = config.UDP
	}
	if p.Media == "" || p.Media == config.MediaWebRTC {
		p.Media = config.MediaRTP
	}
	if a.Expires > 0 {
		p.Expiry = a.Expires
	}
	acc := config.Account{
		ID: "provisioned:" + slotID, Name: fmt.Sprintf("%s (provisioned)", a.User),
		User: a.User, AuthUser: a.AuthUser, DisplayName: a.DisplayName,
	}
	if acc.AuthUser == acc.User {
		acc.AuthUser = ""
	}
	return p, acc, a.Password, nil
}
