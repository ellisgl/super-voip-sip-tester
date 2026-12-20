package models

import (
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, m := range All() {
		if seen[m.ID] {
			t.Errorf("duplicate model %s", m.ID)
		}
		seen[m.ID] = true
		if m.Vendor == "" || m.Name == "" || m.FileModel == "" || m.Format == "" || m.UserAgent == "" {
			t.Errorf("%s: missing basic fields", m.ID)
		}
		if len(m.OUI) != 6 || NormalizeMAC(m.OUI+"000000") == "" {
			t.Errorf("%s: bad OUI %q", m.ID, m.OUI)
		}
		if m.Accounts < 1 || m.LineKeys+m.Keys < 1 {
			t.Errorf("%s: no accounts or keys", m.ID)
		}
		if (len(m.Modules) == 0) != (m.MaxModules == 0) {
			t.Errorf("%s: modules %d but max %d", m.ID, len(m.Modules), m.MaxModules)
		}
		if len(m.Provisioning.Protocols) == 0 || len(m.Provisioning.Files) == 0 || len(m.Provisioning.DHCPOptions) == 0 {
			t.Errorf("%s: incomplete provisioning", m.ID)
		}
		if len(m.CheckSync.Events) == 0 {
			t.Errorf("%s: no check-sync events", m.ID)
		}
		if strings.Contains(m.UA("00:11:22:33:44:55"), "{") {
			t.Errorf("%s: unexpanded User-Agent %q", m.ID, m.UA(""))
		}
		if got, ok := Get(m.ID); !ok || got != m {
			t.Errorf("Get(%s) failed", m.ID)
		}
	}
	if len(seen) != 13 {
		t.Errorf("catalog has %d models, want 13", len(seen))
	}
}

func TestMAC(t *testing.T) {
	for in, want := range map[string]string{
		"00:15:65:AB:CD:EF": "001565abcdef", "00-15-65-ab-cd-ef": "001565abcdef", "0015.65ab.cdef": "001565abcdef",
		"001565abcdef": "001565abcdef", "00:15:65": "", "zz1565abcdef": "",
	} {
		if got := NormalizeMAC(in); got != want {
			t.Errorf("NormalizeMAC(%q) = %q, want %q", in, got, want)
		}
	}
	m, _ := Get("yealink-t28p")
	a, b := m.GenerateMAC("phone-1"), m.GenerateMAC("phone-2")
	if !strings.HasPrefix(a, "00:15:65:") || a == b || a != m.GenerateMAC("phone-1") {
		t.Errorf("GenerateMAC: %s %s", a, b)
	}
	if got := m.FileName("{mac}.cfg", a); got != NormalizeMAC(a)+".cfg" {
		t.Errorf("FileName = %s", got)
	}
	c, _ := Get("cisco-7960")
	if got := c.FileName("SIP{MAC}.cnf", "00:0d:28:aa:bb:cc"); got != "SIP000D28AABBCC.cnf" {
		t.Errorf("FileName = %s", got)
	}
}

func TestBehaviour(t *testing.T) {
	y, _ := Get("yealink-t28p")
	if ok, reboot := y.CheckSyncEvent("check-sync;reboot=true"); !ok || !reboot {
		t.Error("yealink reboot=true")
	}
	if ok, reboot := y.CheckSyncEvent("check-sync"); !ok || reboot {
		t.Error("yealink plain check-sync must not reboot")
	}
	if ok, _ := y.CheckSyncEvent("resync"); ok {
		t.Error("yealink does not take resync")
	}
	c, _ := Get("cisco-7940")
	if ok, reboot := c.CheckSyncEvent("Check-Sync;reboot=false"); !ok || !reboot {
		t.Error("cisco always reboots")
	}
	if !y.AutoAnswers([]string{"<sip:pbx>;answer-after=0"}, nil) || y.AutoAnswers(nil, []string{"<http://x/ring.wav>"}) {
		t.Error("yealink auto answer")
	}
	p, _ := Get("polycom-ip331")
	if p.AutoAnswers([]string{"<sip:x>;answer-after=0"}, nil) || !p.AutoAnswers(nil, []string{"Ring Answer"}) {
		t.Error("polycom auto answer")
	}
	if e, ok := y.Module("exp39"); !ok || e.TotalKeys() != 40 {
		t.Error("exp39")
	}
	if _, ok := p.Module(""); ok {
		t.Error("polycom has no modules")
	}
}
