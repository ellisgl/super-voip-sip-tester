package config

import (
	"fmt"
	"slices"
	"strings"
)

// PBXKind is a PBX control interface (internal/pbxapi).
type PBXKind string

const (
	PBXAMI PBXKind = "ami" // Asterisk Manager Interface
	PBXARI PBXKind = "ari" // Asterisk REST Interface
	PBXESL PBXKind = "esl" // FreeSWITCH event socket
)

// PBXConn is a saved connection for the PBX console (Phase 7). The password is in the
// keychain under PBXSecretID(ID).
type PBXConn struct {
	ID       string  `toml:"id" json:"id"`
	Name     string  `toml:"name" json:"name"`
	Kind     PBXKind `toml:"kind" json:"kind"`
	Host     string  `toml:"host" json:"host"`
	Port     int     `toml:"port,omitempty" json:"port"` // 0: the kind's default
	User     string  `toml:"user,omitempty" json:"user"`
	TLS      bool    `toml:"tls,omitempty" json:"tls"`
	CAFile   string  `toml:"ca_file,omitempty" json:"caFile"`
	Insecure bool    `toml:"insecure,omitempty" json:"insecure"`
	App      string  `toml:"app,omitempty" json:"app"` // ARI: Stasis app to register
	// AllowChanges lets the console send commands that can change the PBX. Off by default:
	// a connection starts read-only.
	AllowChanges bool `toml:"allow_changes,omitempty" json:"allowChanges"`
	// Preset marks the built-in lab connections (not saved, not editable).
	Preset bool `toml:"-" json:"preset"`
}

// PBXSecretID is the keychain key of a PBX connection's password.
func PBXSecretID(id string) string { return "pbx:" + id }

// Validate checks a PBX connection before it is saved.
func (c PBXConn) Validate() error {
	switch c.Kind {
	case PBXAMI, PBXARI, PBXESL:
	default:
		return fmt.Errorf("kind must be ami, ari or esl")
	}
	if strings.TrimSpace(c.Host) == "" {
		return fmt.Errorf("host is required")
	}
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("port out of range")
	}
	if c.Kind == PBXESL && c.TLS {
		return fmt.Errorf("the FreeSWITCH event socket has no TLS")
	}
	if c.Kind != PBXESL && c.User == "" {
		return fmt.Errorf("user is required")
	}
	return nil
}

// LabPBXConns are the lab's control interfaces (lab/README.md), with their passwords.
// They aren't saved: they always match the lab. Like every connection they start
// read-only; the console's switch allows changes for the session.
func LabPBXConns(host string) ([]PBXConn, map[string]string) {
	conns := []PBXConn{
		{ID: "lab-ast-ami", Name: "Lab Asterisk · AMI", Kind: PBXAMI, Host: host, User: "lab", Preset: true},
		{ID: "lab-ast-ami-ro", Name: "Lab Asterisk · AMI (read-only user)", Kind: PBXAMI, Host: host, User: "lab-ro", Preset: true},
		{ID: "lab-ast-ari", Name: "Lab Asterisk · ARI", Kind: PBXARI, Host: host, User: "lab", App: "lab-ari", Preset: true},
		{ID: "lab-fs-esl", Name: "Lab FreeSWITCH · event socket", Kind: PBXESL, Host: host, Preset: true},
	}
	return conns, map[string]string{"lab-ast-ami": "lab-ami", "lab-ast-ami-ro": "lab-ro", "lab-ast-ari": "lab-ari", "lab-fs-esl": "ClueCon"}
}

// ---- store ----

// PBXConns returns the saved connections.
func (s *Store) PBXConns() []PBXConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.f.PBX)
}

// SavePBX adds or replaces a connection. A nil password leaves the stored one unchanged.
func (s *Store) SavePBX(c PBXConn, password *string) (PBXConn, error) {
	c.Preset = false
	if strings.HasPrefix(c.ID, "lab-") {
		c.ID = "" // a copy of a preset becomes a new connection
	}
	if err := c.Validate(); err != nil {
		return c, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Name == "" {
		c.Name = fmt.Sprintf("%s %s", strings.ToUpper(string(c.Kind)), c.Host)
	}
	if c.ID == "" {
		c.ID = s.newIDLocked("pbx", c.Name, func(id string) bool {
			return slices.ContainsFunc(s.f.PBX, func(x PBXConn) bool { return x.ID == id })
		})
	}
	if password != nil {
		var err error
		if *password == "" {
			err = s.secrets.Delete(PBXSecretID(c.ID))
		} else {
			err = s.secrets.Set(PBXSecretID(c.ID), *password)
		}
		if err != nil {
			return c, fmt.Errorf("store password: %w", err)
		}
	}
	if i := slices.IndexFunc(s.f.PBX, func(x PBXConn) bool { return x.ID == c.ID }); i >= 0 {
		s.f.PBX[i] = c
	} else {
		s.f.PBX = append(s.f.PBX, c)
	}
	return c, s.saveConfigLocked()
}

// DeletePBX removes a saved PBX connection and its password.
func (s *Store) DeletePBX(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.f.PBX = slices.DeleteFunc(s.f.PBX, func(c PBXConn) bool { return c.ID == id })
	_ = s.secrets.Delete(PBXSecretID(id))
	return s.saveConfigLocked()
}
