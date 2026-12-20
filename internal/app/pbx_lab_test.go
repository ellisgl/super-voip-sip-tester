package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/pbxapi"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
)

// TestLabPBXConsole drives the PBX console through the Manager against the lab.
func TestLabPBXConsole(t *testing.T) {
	m := labManager(t)
	m.Start()
	waitPhones := func(ok func(map[string]phone.State) bool) {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			st := map[string]phone.State{}
			for _, s := range m.Phones() {
				st[s.ID] = s
			}
			if ok(st) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("phones: %+v", st)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitPhones(func(st map[string]phone.State) bool {
		return st["phone-1"].Reg == phone.RegRegistered && st["phone-2"].Reg == phone.RegRegistered
	})

	t.Run("AMI events link to the phone", func(t *testing.T) {
		if err := m.PBXConnect("lab-ast-ami"); err != nil {
			t.Fatal(err)
		}
		defer m.PBXDisconnect("lab-ast-ami")
		if _, err := m.Dial("phone-1", 0, "1002"); err != nil {
			t.Fatal(err)
		}
		defer m.Hangup("phone-1", 0)
		deadline := time.Now().Add(10 * time.Second)
		for {
			evs := m.PBXEvents("lab-ast-ami", 0)
			if slices.ContainsFunc(evs, func(e PBXEvent) bool {
				return e.Name == "Newchannel" && slices.Contains(e.Phones, "phone-1") && strings.HasPrefix(e.Fields["Channel"], "PJSIP/1001-")
			}) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no Newchannel linked to phone-1 in %d events", len(evs))
			}
			time.Sleep(100 * time.Millisecond)
		}
		r, err := m.PBXCommand("lab-ast-ami", "core show channels")
		if err != nil || !r.OK || !strings.Contains(r.Text, "PJSIP/1001-") {
			t.Fatalf("core show channels: %+v %v", r, err)
		}
	})

	t.Run("read-only connections refuse changes", func(t *testing.T) {
		if err := m.PBXConnect("lab-ast-ami-ro"); err != nil {
			t.Fatal(err)
		}
		defer m.PBXDisconnect("lab-ast-ami-ro")
		var ro *pbxapi.ErrReadOnly
		if _, err := m.PBXCommand("lab-ast-ami-ro", "Originate Channel=Local/9196@lab Application=Wait Data=1"); !errors.As(err, &ro) {
			t.Fatalf("originate on a read-only connection: %v", err)
		}
		if r, err := m.PBXCommand("lab-ast-ami-ro", "CoreShowChannels"); err != nil || !r.OK {
			t.Fatalf("CoreShowChannels: %+v %v", r, err)
		}

		pw := "ClueCon"
		c, err := m.SavePBX(config.PBXConn{Name: "My ESL", Kind: config.PBXESL, Host: m.labHost()}, &pw)
		if err != nil {
			t.Fatal(err)
		}
		views := m.PBXConnections()
		i := slices.IndexFunc(views, func(v PBXConnView) bool { return v.Conn.ID == c.ID })
		if i < 0 || !views[i].HasPassword || views[i].Conn.AllowChanges {
			t.Fatalf("saved connection %+v", views)
		}
		if err := m.PBXConnect(c.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := m.PBXCommand(c.ID, "originate loopback/9196 &park"); !errors.As(err, &ro) {
			t.Fatalf("originate: %v", err)
		}
		if r, err := m.PBXCommand(c.ID, "sofia status"); err != nil || !r.OK {
			t.Fatalf("sofia status: %+v %v", r, err)
		}
		if err := m.DeletePBX(c.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := m.PBXCommand(c.ID, "status"); err == nil {
			t.Error("deleted connection still open")
		}
	})

	t.Run("ARI views", func(t *testing.T) {
		if err := m.PBXConnect("lab-ast-ari"); err != nil {
			t.Fatal(err)
		}
		defer m.PBXDisconnect("lab-ast-ari")
		v, err := m.PBXViews("lab-ast-ari")
		if err != nil || !slices.ContainsFunc(v.Endpoints, func(e pbxapi.ARIEndpoint) bool { return e.Resource == "1001" && e.State == "online" }) {
			t.Fatalf("views %+v %v", v, err)
		}
		var ro *pbxapi.ErrReadOnly
		if _, err := m.PBXCommand("lab-ast-ari", "POST /channels endpoint=Local/9196@lab app=lab-ari"); !errors.As(err, &ro) {
			t.Fatalf("preset not read-only: %v", err)
		}
		if err := m.PBXSetAllowChanges("lab-ast-ari", true); err != nil {
			t.Fatal(err)
		}
		defer m.PBXSetAllowChanges("lab-ast-ari", false)
		r, err := m.PBXCommand("lab-ast-ari", "POST /channels endpoint=Local/9196@lab app=lab-ari")
		if err != nil || !r.OK {
			t.Fatalf("originate with changes allowed: %+v %v", r, err)
		}
		var id string
		deadline := time.Now().Add(10 * time.Second)
		for id == "" {
			for _, e := range m.PBXEvents("lab-ast-ari", 0) {
				if e.Name == "StasisStart" {
					id = e.Fields["channel.id"]
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("no StasisStart")
			}
			time.Sleep(50 * time.Millisecond)
		}
		if r, err := m.PBXCommand("lab-ast-ari", "DELETE /channels/"+id); err != nil || !r.OK {
			t.Fatalf("hang up: %+v %v", r, err)
		}
		// Let the channel leave the app before disconnecting (pbxapi ARI Close).
		for deadline := time.Now().Add(5 * time.Second); ; {
			if slices.ContainsFunc(m.PBXEvents("lab-ast-ari", 0), func(e PBXEvent) bool {
				return e.Name == "StasisEnd" && e.Fields["channel.id"] == id
			}) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no StasisEnd")
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}
