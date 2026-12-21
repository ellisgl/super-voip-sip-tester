// Package provision fetches and reads desk phone provisioning files (PLAN.md §6.3): it
// finds the files of an emulated model (fixed URL, imported files or DHCP options),
// fetches them over TFTP, HTTP(S), FTP or from disk, parses the vendor format, and turns
// the settings into accounts and keys, with warnings for what it can't use.
package provision

import (
	"fmt"
	"strings"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// Setting is one vendor setting as read from a file.
type Setting struct {
	Key   string // as written in the file
	Value string
	File  string // file name it came from ("" for a local override)
	Line  int
}

// Settings is an ordered set of settings; a later file's value replaces an earlier one
// (every supported vendor works that way). Keys are compared case-insensitively.
type Settings struct {
	order []string
	m     map[string]Setting
	used  map[string]bool
}

// NewSettings makes an empty Settings.
func NewSettings() *Settings {
	return &Settings{m: map[string]Setting{}, used: map[string]bool{}}
}

// Set adds a setting, or replaces it (a later file or an override wins).
func (s *Settings) Set(st Setting) {
	k := strings.ToLower(st.Key)
	if _, ok := s.m[k]; !ok {
		s.order = append(s.order, k)
	}
	s.m[k] = st
}

// Get returns a setting's value and marks it as used.
func (s *Settings) Get(key string) (string, bool) {
	k := strings.ToLower(key)
	st, ok := s.m[k]
	if ok {
		s.used[k] = true
	}
	return strings.TrimSpace(st.Value), ok
}

// Str is Get without the found flag.
func (s *Settings) Str(key string) string { v, _ := s.Get(key); return v }

// Use marks settings as understood without reading them (known but not emulated).
func (s *Settings) Use(keys ...string) {
	for _, k := range keys {
		s.used[strings.ToLower(k)] = true
	}
}

// Lookup returns a setting without marking it.
func (s *Settings) Lookup(key string) (Setting, bool) {
	st, ok := s.m[strings.ToLower(key)]
	return st, ok
}

// All returns the settings in file order.
func (s *Settings) All() []Setting {
	out := make([]Setting, 0, len(s.order))
	for _, k := range s.order {
		out = append(out, s.m[k])
	}
	return out
}

// Unused returns the settings nobody read, in file order.
func (s *Settings) Unused() []Setting {
	var out []Setting
	for _, k := range s.order {
		if !s.used[k] {
			out = append(out, s.m[k])
		}
	}
	return out
}

// Keys returns the keys with a prefix (lower-cased), in file order.
func (s *Settings) Keys(prefix string) []string {
	prefix = strings.ToLower(prefix)
	var out []string
	for _, k := range s.order {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out
}

// Len is the number of settings.
func (s *Settings) Len() int { return len(s.order) }

// Note is a warning or remark about a file or setting.
type Note struct {
	Level   string `json:"level"` // error | warn | info
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Key     string `json:"key,omitempty"`
	Message string `json:"message"`
}

// String formats a note as file:line: key: message.
func (n Note) String() string {
	var b strings.Builder
	b.WriteString(n.Level)
	if n.File != "" {
		fmt.Fprintf(&b, " %s", n.File)
		if n.Line > 0 {
			fmt.Fprintf(&b, ":%d", n.Line)
		}
	}
	if n.Key != "" {
		fmt.Fprintf(&b, " %s", n.Key)
	}
	return b.String() + ": " + n.Message
}

// Account is one SIP account (line) found in the files.
type Account struct {
	Index       int    `json:"index"` // 1-based, as the vendor numbers it
	Enabled     bool   `json:"enabled"`
	User        string `json:"user"`
	AuthUser    string `json:"authUser"`
	Password    string `json:"-"` // memory only, never written out
	HasPassword bool   `json:"hasPassword"`
	DisplayName string `json:"displayName"`
	Label       string `json:"label"`
	Server      string `json:"server"`
	Port        int    `json:"port"`
	Transport   string `json:"transport"` // udp | tcp | tls ("" = udp)
	Expires     int    `json:"expires"`
}

// File is one file the phone asked for.
type File struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Status string `json:"status"` // ok | missing | error | skipped
	Size   int    `json:"size"`
	Error  string `json:"error,omitempty"`
	Data   []byte `json:"-"`
}

// Result is what provisioning produced.
type Result struct {
	Model    string       `json:"model"`
	MAC      string       `json:"mac"`
	Source   string       `json:"source"` // how the server was found: "fixed URL", "simulated DHCP option 66", …
	BaseURL  string       `json:"baseUrl"`
	Files    []File       `json:"files"`
	Accounts []Account    `json:"accounts"`
	Keys     []config.Key `json:"keys"`
	BLFList  string       `json:"blfList,omitempty"` // a resource list URI for BLF keys
	Notes    []Note       `json:"notes"`
	Settings *Settings    `json:"-"`
	Log      []string     `json:"log"`
}

func (r *Result) note(level, file string, line int, key, format string, args ...any) {
	r.Notes = append(r.Notes, Note{Level: level, File: file, Line: line, Key: key, Message: fmt.Sprintf(format, args...)})
}

// warnAt adds a warning about a setting.
func (r *Result) warnAt(s *Settings, key, format string, args ...any) {
	st, _ := s.Lookup(key)
	r.note("warn", st.File, st.Line, st.Key, format, args...)
}

func (r *Result) logf(format string, args ...any) {
	r.Log = append(r.Log, fmt.Sprintf(format, args...))
}

// Account returns the first enabled account (the one an svst phone registers), or nil.
func (r *Result) Account() *Account {
	for i := range r.Accounts {
		if r.Accounts[i].Enabled {
			return &r.Accounts[i]
		}
	}
	return nil
}

// Count returns the number of notes at a level.
func (r *Result) Count(level string) int {
	n := 0
	for _, x := range r.Notes {
		if x.Level == level {
			n++
		}
	}
	return n
}

// OK reports whether the result can be used: an enabled account with a server and no
// errors.
func (r *Result) OK() bool {
	a := r.Account()
	return a != nil && a.Server != "" && a.User != "" && r.Count("error") == 0
}
