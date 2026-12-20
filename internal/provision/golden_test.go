package provision

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// The golden files are the lab's provisioning files (lab/provd templates + devices.yaml),
// rendered for 127.0.0.1: make -C lab provd-golden.

type goldenDevice struct {
	PBX   string `json:"pbx"`
	Model string `json:"model"`
	MAC   string `json:"mac"`
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Lines []struct {
		Index       int    `json:"index"`
		User        string `json:"user"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
	} `json:"lines"`
	Keys []config.Key `json:"keys"`
}

func loadGolden(t *testing.T) []goldenDevice {
	t.Helper()
	b, err := os.ReadFile("testdata/devices.json")
	if err != nil {
		t.Fatal(err)
	}
	var devs []goldenDevice
	if err := json.Unmarshal(b, &devs); err != nil {
		t.Fatal(err)
	}
	return devs
}

func TestGolden(t *testing.T) {
	abs, _ := filepath.Abs("testdata")
	devs := loadGolden(t)
	if len(devs) != 2*len(models.All()) {
		t.Errorf("%d golden devices, want every model × 2 PBXs (%d)", len(devs), 2*len(models.All()))
	}
	for _, d := range devs {
		t.Run(d.PBX+"/"+d.Model, func(t *testing.T) {
			m, _ := models.Get(d.Model)
			r := Run(context.Background(), Request{Model: m, MAC: d.MAC, Prov: config.Provisioning{
				URL: "file://" + filepath.ToSlash(filepath.Join(abs, d.PBX)) + "/",
			}})
			for _, n := range r.Notes {
				if n.Level != "info" {
					t.Errorf("%s", n)
				} else if testing.Verbose() {
					t.Logf("%s", n)
				}
			}
			if !r.OK() {
				t.Fatalf("not usable; log:\n%v", r.Log)
			}
			for i, l := range d.Lines {
				if i >= len(r.Accounts) {
					t.Fatalf("%d accounts, want %d", len(r.Accounts), len(d.Lines))
				}
				a := r.Accounts[i]
				if a.Index != l.Index || a.User != l.User || a.Password != l.Password || a.DisplayName != l.DisplayName ||
					a.Server != d.Host || a.Port != d.Port || !a.Enabled || orUDP(a.Transport) != "udp" {
					t.Errorf("account %d: %+v, want %+v on %s:%d", i+1, a, l, d.Host, d.Port)
				}
				if a.AuthUser != "" && a.AuthUser != l.User {
					t.Errorf("account %d auth user %q", i+1, a.AuthUser)
				}
			}
			// Every key of devices.yaml comes back (the interpreters may add line keys).
			for _, want := range d.Keys {
				found := false
				for _, k := range r.Keys {
					if k.Module == want.Module && k.Index == want.Index {
						found = true
						if k.Kind != want.Kind || k.Value != want.Value || k.Label != want.Label || k.Pickup != want.Pickup {
							t.Errorf("key %d/%d: got %+v, want %+v", want.Module, want.Index, k, want)
						}
					}
				}
				if !found {
					t.Errorf("key %d/%d (%s %s) missing; got %+v", want.Module, want.Index, want.Kind, want.Value, r.Keys)
				}
			}
		})
	}
}
