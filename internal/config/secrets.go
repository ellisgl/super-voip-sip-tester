package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/pelletier/go-toml/v2"
	"github.com/zalando/go-keyring"
)

// Secrets stores account passwords, keyed by account ID.
type Secrets interface {
	Get(id string) (string, error) // "" and no error when not set
	Set(id, password string) error
	Delete(id string) error
	// Insecure reports whether passwords are stored in a plain file instead of a keychain.
	Insecure() bool
}

const keyringService = "super-voip-sip-tester"

type keyringSecrets struct{}

func (keyringSecrets) Get(id string) (string, error) {
	pw, err := keyring.Get(keyringService, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return pw, err
}
func (keyringSecrets) Set(id, pw string) error { return keyring.Set(keyringService, id, pw) }
func (keyringSecrets) Delete(id string) error {
	err := keyring.Delete(keyringService, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
func (keyringSecrets) Insecure() bool { return false }

// FileSecrets is the fallback when no keychain is available: a plain TOML file,
// readable only by the user, whose name says that it is insecure.
type FileSecrets struct {
	path string
	mu   sync.Mutex // one read-modify-write of the file at a time
}

const insecureSecretsFile = "passwords.INSECURE.toml"

// NewFileSecrets keeps passwords in dir's passwords.INSECURE.toml (no keychain).
func NewFileSecrets(dir string) *FileSecrets {
	return &FileSecrets{path: filepath.Join(dir, insecureSecretsFile)}
}

func (f *FileSecrets) load() (map[string]string, error) {
	m := map[string]string{}
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, toml.Unmarshal(b, &m)
}

func (f *FileSecrets) save(m map[string]string) error {
	b, err := toml.Marshal(m)
	if err != nil {
		return err
	}
	hdr := "# Passwords stored WITHOUT encryption because no OS keychain was available.\n# Delete this file to remove them.\n"
	return writeFileAtomic(f.path, append([]byte(hdr), b...), 0o600)
}

// Get returns a stored password, "" if there is none.
func (f *FileSecrets) Get(id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	return m[id], err
}

// Set stores a password, rewriting the file (mode 0600).
func (f *FileSecrets) Set(id, pw string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return err
	}
	m[id] = pw
	return f.save(m)
}

// Delete removes a stored password.
func (f *FileSecrets) Delete(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.load()
	if err != nil {
		return err
	}
	delete(m, id)
	return f.save(m)
}

// Insecure is true: the passwords are in a plain file.
func (f *FileSecrets) Insecure() bool { return true }

// MemorySecrets keeps passwords in memory only (tests, headless runs).
type MemorySecrets struct {
	mu sync.Mutex // guards m
	m  map[string]string
}

// NewMemorySecrets keeps passwords in memory only (tests, svst-cli's temp copies).
func NewMemorySecrets() *MemorySecrets { return &MemorySecrets{m: map[string]string{}} }

// Get returns a stored password, "" if there is none.
func (s *MemorySecrets) Get(id string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[id], nil
}

// Set stores a password in memory.
func (s *MemorySecrets) Set(id, pw string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[id] = pw
	return nil
}

// Delete forgets a password.
func (s *MemorySecrets) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
	return nil
}

// Insecure is false: nothing is written.
func (s *MemorySecrets) Insecure() bool { return false }

// OpenSecrets returns the OS keychain if it works, otherwise the insecure file in dir.
func OpenSecrets(dir string) (Secrets, error) {
	const probe = "__svst_probe__"
	if err := keyring.Set(keyringService, probe, "ok"); err == nil {
		_ = keyring.Delete(keyringService, probe)
		return keyringSecrets{}, nil
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("no keychain (%v) and cannot create %s: %w", err, dir, err)
	}
	return NewFileSecrets(dir), nil
}
