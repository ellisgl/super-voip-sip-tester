package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSeedAndReload(t *testing.T) {
	dir := t.TempDir()
	sec := NewMemorySecrets()
	s, err := Open(dir, sec)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Profiles()) != 13 || len(s.Accounts()) != 25 || len(s.Workspace().Phones) != 2 {
		t.Fatalf("seed: %d profiles, %d accounts, %d phones", len(s.Profiles()), len(s.Accounts()), len(s.Workspace().Phones))
	}
	if pw, _ := s.Password("lab-2003"); pw != "lab-2003" {
		t.Fatalf("password not stored: %q", pw)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "config.toml"))
	if strings.Contains(string(b), "lab-1001\"\n") && strings.Contains(string(b), "password") {
		t.Fatal("config.toml must not contain passwords")
	}

	p, err := s.SaveProfile(Profile{Name: "My PBX", Server: "pbx.example.com", Transport: TLS, Media: MediaSDES})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "p-my-pbx" {
		t.Fatalf("id %q", p.ID)
	}
	pw := "secret"
	a, err := s.SaveAccount(Account{User: "200"}, &pw)
	if err != nil {
		t.Fatal(err)
	}
	phones := append(s.Workspace().Phones, PhoneSlot{ID: "phone-3", Name: "Phone 3", ProfileID: p.ID, AccountID: a.ID, Lines: 1})
	if err := s.SetPhones(phones); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(dir, sec)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := s2.Profile("p-my-pbx"); !ok || got.EffectivePort() != 5061 {
		t.Fatalf("reloaded profile: %+v %v", got, ok)
	}
	if len(s2.Workspace().Phones) != 3 {
		t.Fatalf("reloaded phones: %d", len(s2.Workspace().Phones))
	}
	if err := s2.DeleteProfile("p-my-pbx"); err == nil {
		t.Fatal("deleting a profile in use must fail")
	}
}

func TestWorkspaces(t *testing.T) {
	s, err := Open(t.TempDir(), NewMemorySecrets())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveWorkspaceAs("FS / WebRTC test"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPhones(s.Workspace().Phones[:1]); err != nil {
		t.Fatal(err)
	}
	names, _ := s.WorkspaceNames()
	if len(names) != 2 {
		t.Fatalf("names %v", names)
	}
	ws, err := s.LoadWorkspace("default")
	if err != nil || len(ws.Phones) != 2 {
		t.Fatalf("load default: %v %d", err, len(ws.Phones))
	}
}

func TestFileSecrets(t *testing.T) {
	dir := t.TempDir()
	f := NewFileSecrets(dir)
	if err := f.Set("a", "x"); err != nil {
		t.Fatal(err)
	}
	if v, _ := f.Get("a"); v != "x" {
		t.Fatal(v)
	}
	st, _ := os.Stat(filepath.Join(dir, insecureSecretsFile))
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 { // Windows has no Unix modes
		t.Fatalf("perm %v", st.Mode().Perm())
	}
}

func TestValidate(t *testing.T) {
	if err := (Profile{Name: "x", Server: "h", Transport: "sctp", Media: MediaRTP}).Validate(); err == nil {
		t.Fatal("bad transport accepted")
	}
	if (Profile{Transport: WSS}).EffectivePort() != 443 || (Profile{WSPath: "ws"}).EffectiveWSPath() != "/ws" {
		t.Fatal("defaults")
	}
}

func TestProfileValidatePhase3(t *testing.T) {
	base := Profile{Name: "x", Server: "pbx.example.com", Transport: UDP, Media: MediaRTP}
	cases := []struct {
		name string
		edit func(p *Profile)
		err  string // "" = valid
	}{
		{"plain", func(p *Profile) {}, ""},
		{"naptr", func(p *Profile) { p.Lookup, p.DNSServer = LookupNAPTR, "192.0.2.53:5353" }, ""},
		{"srv on ip", func(p *Profile) { p.Lookup, p.Server = LookupSRV, "192.0.2.1" }, "domain name"},
		{"srv ws", func(p *Profile) { p.Lookup, p.Transport = LookupSRV, WSS }, "WebSocket"},
		{"naptr wss", func(p *Profile) { p.Lookup, p.Transport = LookupNAPTR, WSS }, ""},
		{"bad lookup", func(p *Profile) { p.Lookup = "mdns" }, "lookup"},
		{"dns name", func(p *Profile) { p.DNSServer = "ns.example.com" }, "DNS server"},
		{"dns v6", func(p *Profile) { p.DNSServer = "[2001:db8::53]:53" }, ""},
		{"proxy", func(p *Profile) { p.Proxy = "sbc.example.com:5070" }, ""},
		{"proxy v6", func(p *Profile) { p.Proxy = "[2001:db8::1]" }, ""},
		{"proxy bad port", func(p *Profile) { p.Proxy = "sbc:99999" }, "outbound proxy"},
		{"family", func(p *Profile) { p.IPFamily = "ipv5" }, "IP family"},
		{"half cert", func(p *Profile) { p.ClientCert = "c.pem" }, "both"},
		{"ice", func(p *Profile) {
			p.ICEServers = []string{"stun:stun.example.org", "turn:turn.example.org:3478?transport=tcp"}
		}, ""},
		{"ice creds", func(p *Profile) { p.ICEServers = []string{"turn:user:pw@turn.example.org"} }, "credentials"},
		{"ice scheme", func(p *Profile) { p.ICEServers = []string{"http://x"} }, "ICE server"},
		{"relay no turn", func(p *Profile) { p.ICEServers, p.ICERelayOnly = []string{"stun:s.example.org"}, true }, "turn"},
		{"timer low", func(p *Profile) { p.SessionTimer = 30 }, "session timer"},
		{"timer ok", func(p *Profile) { p.SessionTimer = 1800 }, ""},
	}
	for _, c := range cases {
		p := base
		c.edit(&p)
		err := p.Validate()
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: unexpected %v", c.name, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: got %v, want %q", c.name, err, c.err)
		}
	}
}

func TestPBXConns(t *testing.T) {
	dir := t.TempDir()
	sec := NewMemorySecrets()
	s, err := Open(dir, sec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SavePBX(PBXConn{Kind: PBXESL, Host: "h", TLS: true}, nil); err == nil {
		t.Error("ESL with TLS accepted")
	}
	pw := "secret"
	c, err := s.SavePBX(PBXConn{ID: "lab-ast-ami", Name: "Copy", Kind: PBXAMI, Host: "pbx", User: "u", Preset: true}, &pw)
	if err != nil || c.ID == "lab-ast-ami" || c.Preset || c.AllowChanges {
		t.Fatalf("copy of a preset: %+v %v", c, err)
	}
	if got, _ := sec.Get(PBXSecretID(c.ID)); got != "secret" {
		t.Errorf("password %q", got)
	}
	s2, err := Open(dir, sec)
	if err != nil || len(s2.PBXConns()) != 1 || s2.PBXConns()[0].Host != "pbx" {
		t.Fatalf("reload %+v %v", s2.PBXConns(), err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "config.toml")); strings.Contains(string(b), "secret") {
		t.Error("password in config.toml")
	}
	if err := s2.DeletePBX(c.ID); err != nil || len(s2.PBXConns()) != 0 {
		t.Fatal(err)
	}
	if pw, _ := sec.Get(PBXSecretID(c.ID)); pw != "" {
		t.Error("password kept after delete")
	}
	conns, pws := LabPBXConns("10.0.0.1")
	for _, c := range conns {
		if c.Host != "10.0.0.1" || pws[c.ID] == "" || !c.Preset || c.Validate() != nil {
			t.Errorf("preset %+v", c)
		}
	}
}
