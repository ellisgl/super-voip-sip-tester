package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

// file is config.toml: profiles, accounts and which workspace is open.
type file struct {
	Version         int       `toml:"version"`
	ActiveWorkspace string    `toml:"active_workspace"`
	Profiles        []Profile `toml:"profiles"`
	Accounts        []Account `toml:"accounts"`
	PBX             []PBXConn `toml:"pbx,omitempty"`     // PBX console connections (Phase 7)
	Display         Display   `toml:"display,omitempty"` // theme, motion, text size, shortcuts (Phase 9)
}

// Store is the on-disk configuration. It is safe for concurrent use.
type Store struct {
	dir     string
	secrets Secrets

	mu        sync.Mutex // guards f and workspace; methods copy before returning
	f         file
	workspace Workspace
}

// DefaultDir is os.UserConfigDir()/super-voip-sip-tester.
func DefaultDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "super-voip-sip-tester"), nil
}

// Open loads the store from dir, creating it with the lab presets on first run.
func Open(dir string, secrets Secrets) (*Store, error) {
	s := &Store{dir: dir, secrets: secrets}
	b, err := os.ReadFile(s.configPath())
	if errors.Is(err, os.ErrNotExist) {
		if err := s.seed(); err != nil {
			return nil, fmt.Errorf("create default config: %w", err)
		}
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := toml.Unmarshal(b, &s.f); err != nil {
		return nil, fmt.Errorf("%s: %w", s.configPath(), err)
	}
	if s.f.Version > Version {
		return nil, fmt.Errorf("%s was written by a newer version (format %d, this build reads %d)", s.configPath(), s.f.Version, Version)
	}
	s.f.Version = Version
	name := s.f.ActiveWorkspace
	if name == "" {
		name = "default"
	}
	ws, err := s.readWorkspace(name)
	if errors.Is(err, os.ErrNotExist) {
		ws = Workspace{Version: Version, Name: name}
	} else if err != nil {
		return nil, err
	}
	s.workspace = ws
	return s, nil
}

// Dir is the config folder.
func (s *Store) Dir() string { return s.dir }

// Secrets is where passwords are kept (keychain, file or memory).
func (s *Store) Secrets() Secrets     { return s.secrets }
func (s *Store) configPath() string   { return filepath.Join(s.dir, "config.toml") }
func (s *Store) workspaceDir() string { return filepath.Join(s.dir, "workspaces") }
func (s *Store) workspacePath(n string) string {
	return filepath.Join(s.workspaceDir(), fileName(n)+".toml")
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func fileName(name string) string {
	n := strings.Trim(unsafeChars.ReplaceAllString(name, "-"), "-.")
	if n == "" {
		return "workspace"
	}
	return n
}

func (s *Store) seed() error {
	profiles, accounts, passwords, ws := LabPresets("127.0.0.1")
	s.f = file{Version: Version, ActiveWorkspace: ws.Name, Profiles: profiles, Accounts: accounts}
	s.workspace = ws
	for id, pw := range passwords {
		if err := s.secrets.Set(id, pw); err != nil {
			return fmt.Errorf("store password: %w", err)
		}
	}
	if err := s.saveConfigLocked(); err != nil {
		return err
	}
	return s.saveWorkspaceLocked()
}

func (s *Store) saveConfigLocked() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	b, err := toml.Marshal(s.f)
	if err != nil {
		return err
	}
	hdr := "# Super VoIP SIP Tester settings. Passwords are not stored here (see the OS keychain).\n"
	return writeFileAtomic(s.configPath(), append([]byte(hdr), b...), 0o600)
}

func (s *Store) saveWorkspaceLocked() error {
	if err := os.MkdirAll(s.workspaceDir(), 0o700); err != nil {
		return err
	}
	s.workspace.Version = Version
	b, err := toml.Marshal(s.workspace)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.workspacePath(s.workspace.Name), b, 0o600)
}

func (s *Store) readWorkspace(name string) (Workspace, error) {
	var ws Workspace
	b, err := os.ReadFile(s.workspacePath(name))
	if err != nil {
		return ws, err
	}
	if err := toml.Unmarshal(b, &ws); err != nil {
		return ws, fmt.Errorf("workspace %q: %w", name, err)
	}
	if ws.Name == "" {
		ws.Name = name
	}
	return ws, nil
}

// ---- profiles ----

// Profiles returns a copy of the connection profiles.
func (s *Store) Profiles() []Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.f.Profiles)
}

// Profile finds a connection profile by ID.
func (s *Store) Profile(id string) (Profile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.f.Profiles, func(p Profile) bool { return p.ID == id })
	if i < 0 {
		return Profile{}, false
	}
	return s.f.Profiles[i], true
}

// SaveProfile adds the profile (when ID is empty or unknown) or replaces it, and returns it.
func (s *Store) SaveProfile(p Profile) (Profile, error) {
	if err := p.Validate(); err != nil {
		return p, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.ID == "" {
		p.ID = s.newIDLocked("p", p.Name, func(id string) bool {
			return slices.ContainsFunc(s.f.Profiles, func(x Profile) bool { return x.ID == id })
		})
	}
	if i := slices.IndexFunc(s.f.Profiles, func(x Profile) bool { return x.ID == p.ID }); i >= 0 {
		s.f.Profiles[i] = p
	} else {
		s.f.Profiles = append(s.f.Profiles, p)
	}
	return p, s.saveConfigLocked()
}

// DeleteProfile removes a connection profile; refused while a phone uses it.
func (s *Store) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ph := range s.workspace.Phones {
		if ph.ProfileID == id {
			return fmt.Errorf("profile is used by %s", ph.Name)
		}
	}
	s.f.Profiles = slices.DeleteFunc(s.f.Profiles, func(p Profile) bool { return p.ID == id })
	return s.saveConfigLocked()
}

// ---- accounts ----

// Accounts returns a copy of the accounts.
func (s *Store) Accounts() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.f.Accounts)
}

// Account finds an account by ID.
func (s *Store) Account(id string) (Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.f.Accounts, func(a Account) bool { return a.ID == id })
	if i < 0 {
		return Account{}, false
	}
	return s.f.Accounts[i], true
}

// SaveAccount adds or replaces an account. A nil password leaves the stored one unchanged.
func (s *Store) SaveAccount(a Account, password *string) (Account, error) {
	if err := a.Validate(); err != nil {
		return a, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.ID == "" {
		a.ID = s.newIDLocked("a", a.Name+"-"+a.User, func(id string) bool {
			return slices.ContainsFunc(s.f.Accounts, func(x Account) bool { return x.ID == id })
		})
	}
	if a.Name == "" {
		a.Name = a.User
	}
	if password != nil {
		if err := s.secrets.Set(a.ID, *password); err != nil {
			return a, fmt.Errorf("store password: %w", err)
		}
	}
	if i := slices.IndexFunc(s.f.Accounts, func(x Account) bool { return x.ID == a.ID }); i >= 0 {
		s.f.Accounts[i] = a
	} else {
		s.f.Accounts = append(s.f.Accounts, a)
	}
	return a, s.saveConfigLocked()
}

// DeleteAccount removes an account and its stored password; refused while a phone uses it.
func (s *Store) DeleteAccount(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ph := range s.workspace.Phones {
		if ph.AccountID == id {
			return fmt.Errorf("account is used by %s", ph.Name)
		}
	}
	s.f.Accounts = slices.DeleteFunc(s.f.Accounts, func(a Account) bool { return a.ID == id })
	_ = s.secrets.Delete(id)
	return s.saveConfigLocked()
}

// Password returns an account's password from Secrets.
func (s *Store) Password(accountID string) (string, error) { return s.secrets.Get(accountID) }

// ---- workspace ----

// Workspace returns a copy of the current workspace (its phone slots).
func (s *Store) Workspace() Workspace {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws := s.workspace
	ws.Phones = slices.Clone(ws.Phones)
	return ws
}

// SetPhones replaces the current workspace's phones and saves it.
func (s *Store) SetPhones(phones []PhoneSlot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspace.Phones = slices.Clone(phones)
	return s.saveWorkspaceLocked()
}

// SaveWorkspaceAs saves the current phones under a new name and makes it the active workspace.
func (s *Store) SaveWorkspaceAs(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("workspace name is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.workspace.Name = name
	s.f.ActiveWorkspace = name
	if err := s.saveWorkspaceLocked(); err != nil {
		return err
	}
	return s.saveConfigLocked()
}

// LoadWorkspace makes a saved workspace the active one and returns it.
func (s *Store) LoadWorkspace(name string) (Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, err := s.readWorkspace(name)
	if err != nil {
		return ws, err
	}
	s.workspace = ws
	s.f.ActiveWorkspace = ws.Name
	return ws, s.saveConfigLocked()
}

// WorkspaceNames lists the saved workspaces in the config folder.
func (s *Store) WorkspaceNames() ([]string, error) {
	entries, err := os.ReadDir(s.workspaceDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".toml"); ok && !e.IsDir() {
			if ws, err := s.readWorkspace(n); err == nil {
				names = append(names, ws.Name)
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

// newIDLocked makes a short, readable, unique ID from a name.
func (s *Store) newIDLocked(prefix, name string, exists func(string) bool) string {
	base := prefix + "-" + strings.ToLower(fileName(name))
	id := base
	for i := 2; exists(id); i++ {
		id = fmt.Sprintf("%s-%d", base, i)
	}
	return id
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
