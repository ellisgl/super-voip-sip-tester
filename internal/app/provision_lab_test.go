package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
)

// Provisioned emulated phones against lab/provd and both PBXs (make -C lab up; SVST_LAB=1).

type provdDevice struct {
	PBX   string `json:"pbx"`
	Model string `json:"model"`
	MAC   string `json:"mac"`
	Lines []struct {
		User string `json:"user"`
	} `json:"lines"`
}

type provdEntry struct {
	Proto  string `json:"proto"`
	Path   string `json:"path"`
	Status string `json:"status"`
}

func provdURL(path string) string {
	return fmt.Sprintf("http://%s:8780%s", labHost(), path)
}

func labHost() string {
	if h := os.Getenv("LAB_BIND_IP"); h != "" {
		return h
	}
	return "127.0.0.1"
}

func provd(t *testing.T, method, path string, out any) {
	t.Helper()
	req, _ := http.NewRequest(method, provdURL(path), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("provd %s: %v (is the lab up with provd?)", path, err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
}

func provdLog(t *testing.T) []provdEntry {
	var l []provdEntry
	provd(t, http.MethodGet, "/_log", &l)
	return l
}

// runProvisioned makes slot the workspace's only phone and waits for it to register.
func runProvisioned(t *testing.T, m *Manager, slot config.PhoneSlot) phone.State {
	t.Helper()
	slot.Setup = config.SetupProvisioned
	if slot.Lines == 0 {
		slot.Lines = 2
	}
	slot, err := normalizeEmulation(slot)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.store.SetPhones([]config.PhoneSlot{slot}); err != nil {
		t.Fatal(err)
	}
	m.sync(true, true)
	t.Cleanup(func() { _ = m.store.SetPhones(nil); m.sync(false, true) })
	return waitPhone(t, m, slot.ID, "provisioned and registered", 25*time.Second, func(s phone.State) bool {
		return s.Reg == phone.RegRegistered && s.Emulation != nil && s.Emulation.Provision != nil && s.Emulation.Provision.Status != "fetching"
	})
}

func waitPhone(t *testing.T, m *Manager, id, what string, d time.Duration, ok func(phone.State) bool) phone.State {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		var st phone.State
		for _, s := range m.Phones() {
			if s.ID == id {
				st = s
			}
		}
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			pv := ""
			if st.Emulation != nil && st.Emulation.Provision != nil {
				b, _ := json.MarshalIndent(st.Emulation.Provision, "", " ")
				pv = string(b)
			}
			t.Fatalf("timeout waiting for %s: reg %s %s; provision %s", what, st.Reg, st.Error, pv)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func baseURL(proto, pbx string) string {
	ports := map[string]int{"tftp": 6969, "http": 8780, "https": 8781, "ftp": 2121}
	return fmt.Sprintf("%s://%s:%d/%s/", proto, labHost(), ports[proto], pbx)
}

func TestLabProvisioning(t *testing.T) {
	m := labManager(t)
	var devs []provdDevice
	provd(t, http.MethodGet, "/_devices", &devs)
	if len(devs) == 0 {
		t.Fatal("provd has no devices")
	}
	provd(t, http.MethodPost, "/_ctl?reset=1", nil)
	for i, d := range devs {
		mdl, _ := models.Get(d.Model)
		// Each device uses one of its model's protocols, in turn.
		proto := mdl.Provisioning.Protocols[i%len(mdl.Provisioning.Protocols)]
		t.Run(fmt.Sprintf("%s/%s/%s", d.PBX, d.Model, proto), func(t *testing.T) {
			provd(t, http.MethodDelete, "/_log", nil)
			slot := config.PhoneSlot{ID: "prov-" + d.PBX + "-" + d.Model, Name: "Prov " + d.Model, Model: d.Model, MAC: d.MAC,
				Provisioning: config.Provisioning{URL: baseURL(proto, d.PBX), CAFile: "lab/certs/ca.crt"}}
			st := runProvisioned(t, m, slot)
			pv := st.Emulation.Provision
			if pv.Status != "ok" {
				t.Errorf("provision %s: %s %+v", pv.Status, pv.Error, pv.Warnings)
			}
			if user := strings.Split(st.Identity, "@")[0]; user != d.Lines[0].User {
				t.Errorf("registered as %s, want %s", st.Identity, d.Lines[0].User)
			}
			// The phone asked for its files in the model's order, over this protocol.
			var got []string
			for _, e := range provdLog(t) {
				if e.Proto != proto {
					t.Errorf("request over %s, want %s: %+v", e.Proto, proto, e)
				}
				got = append(got, strings.TrimPrefix(e.Path, "/"+d.PBX+"/"))
			}
			pos := -1
			for _, pat := range mdl.Provisioning.Files {
				name := mdl.FileName(strings.Split(strings.TrimPrefix(pat, "?"), "|")[0], d.MAC)
				j := slices.Index(got, name)
				if j < 0 {
					t.Errorf("%s never requested; requests %v", name, got)
					continue
				}
				if j < pos {
					t.Errorf("%s requested out of order: %v", name, got)
				}
				pos = j
			}
		})
	}

	t.Run("simulated DHCP option 66, HTTP digest login", func(t *testing.T) {
		provd(t, http.MethodPost, "/_ctl?auth=digest&user=phone&pass=s3cret", nil)
		defer provd(t, http.MethodPost, "/_ctl?reset=1", nil)
		slot := config.PhoneSlot{ID: "prov-dhcp", Name: "DHCP", Model: "yealink-t28p", MAC: "00:15:65:a0:00:0d",
			Provisioning: config.Provisioning{Discovery: config.DiscoverSimulated, User: "phone",
				DHCPOptions: []config.DHCPOption{{Code: 66, Value: baseURL("http", "ast")}}}}
		if err := m.SetProvisioningPassword(slot.ID, "s3cret"); err != nil {
			t.Fatal(err)
		}
		st := runProvisioned(t, m, slot)
		if pv := st.Emulation.Provision; pv.Status != "ok" || !strings.Contains(pv.Source, "option 66") {
			t.Errorf("provision %+v", pv)
		}
	})

	t.Run("HTTPS client certificate", func(t *testing.T) {
		provd(t, http.MethodPost, "/_ctl?clientcert=1", nil)
		provd(t, http.MethodDelete, "/_log", nil)
		defer provd(t, http.MethodPost, "/_ctl?reset=1", nil)
		slot := config.PhoneSlot{ID: "prov-cert", Name: "Cert", Model: "yealink-t28p", MAC: "00:15:65:f0:00:0d",
			Provisioning: config.Provisioning{URL: baseURL("https", "fs"), CAFile: "lab/certs/ca.crt",
				ClientCert: "lab/certs/client.crt", ClientKey: "lab/certs/client.key"}}
		runProvisioned(t, m, slot)
		for _, e := range provdLog(t) {
			if e.Status == "denied" {
				t.Errorf("denied: %+v", e)
			}
		}
	})

	t.Run("missing file fails, then check-sync fetches again", func(t *testing.T) {
		provd(t, http.MethodPost, "/_ctl?missing=001565a0000d.cfg", nil)
		slot := config.PhoneSlot{ID: "prov-cs", Name: "CS", Model: "yealink-t28p", MAC: "00:15:65:a0:00:0d",
			Provisioning: config.Provisioning{URL: baseURL("http", "ast")}}
		slot, _ = normalizeEmulation(slot)
		slot.Setup = config.SetupProvisioned
		slot.Lines = 2
		if err := m.store.SetPhones([]config.PhoneSlot{slot}); err != nil {
			t.Fatal(err)
		}
		m.sync(true, true)
		t.Cleanup(func() { _ = m.store.SetPhones(nil); m.sync(false, true) })
		st := waitPhone(t, m, slot.ID, "failed provisioning", 15*time.Second, func(s phone.State) bool {
			return s.Emulation != nil && s.Emulation.Provision != nil && s.Emulation.Provision.Status == "failed"
		})
		if st.Reg == phone.RegRegistered {
			t.Error("registered without its files")
		}
		provd(t, http.MethodPost, "/_ctl?reset=1", nil)
		if _, err := m.Provision(slot.ID); err != nil {
			t.Fatal(err)
		}
		waitPhone(t, m, slot.ID, "registered", 15*time.Second, func(s phone.State) bool { return s.Reg == phone.RegRegistered })
		provd(t, http.MethodDelete, "/_log", nil)
		out, err := exec.Command("docker", "exec", "svst-asterisk", "asterisk", "-rx", "pjsip send notify yealink-check-cfg endpoint 1005").CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		waitPhone(t, m, slot.ID, "fetched again", 15*time.Second, func(s phone.State) bool {
			return s.Emulation.CheckSync != nil && s.Emulation.CheckSync.Action == "fetch" && s.Reg == phone.RegRegistered && len(provdLog(t)) >= 2
		})
	})

	t.Run("Asterisk res_phoneprov (stock Polycom profile)", func(t *testing.T) {
		slot := config.PhoneSlot{ID: "prov-astpp", Name: "AstPP", Model: "polycom-ip331", MAC: "00:04:f2:ab:00:09",
			Provisioning: config.Provisioning{URL: fmt.Sprintf("http://%s:8088/phoneprov/", labHost())}}
		st := runProvisioned(t, m, slot)
		pv := st.Emulation.Provision
		if !strings.HasPrefix(st.Identity, "1009@") {
			t.Errorf("identity %s", st.Identity)
		}
		// The stock template asks for DNS NAPTR, which the emulation doesn't do: a warning.
		found := false
		for _, w := range pv.Warnings {
			found = found || strings.Contains(w.Message, `transport "DNSnaptr" is not emulated`)
		}
		if pv.Status != "warnings" || !found {
			t.Errorf("provision %s, warnings %+v", pv.Status, pv.Warnings)
		}
		var names []string
		for _, f := range pv.Files {
			names = append(names, f.Name+":"+f.Status)
		}
		if strings.Join(names, " ") != "0004f2ab0009.cfg:ok config/0004f2ab0009:ok sip.cfg:ok" {
			t.Errorf("files %v", names)
		}
	})

	t.Run("copy to manual", func(t *testing.T) {
		slot := config.PhoneSlot{ID: "prov-copy", Name: "Copy", Model: "cisco-spa504g", MAC: "00:0e:08:a0:00:03",
			Provisioning: config.Provisioning{URL: baseURL("tftp", "ast")}}
		runProvisioned(t, m, slot)
		if err := m.CopyToManual(slot.ID); err != nil {
			t.Fatal(err)
		}
		ws := m.store.Workspace()
		s := ws.Phones[0]
		if s.Setup != config.SetupManual || len(s.Keys) < 3 || s.Modules != 1 {
			t.Fatalf("slot after copy: %+v", s)
		}
		if pw, _ := m.store.Password(s.AccountID); pw != "lab-1005" {
			t.Errorf("password %q", pw)
		}
		waitPhone(t, m, slot.ID, "registered (manual)", 15*time.Second, func(s phone.State) bool {
			return s.Reg == phone.RegRegistered && s.Emulation != nil && s.Emulation.Setup == "manual" && s.Emulation.Provision == nil
		})
	})
}
