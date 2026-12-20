package pbxapi

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLab talks to the lab PBXs' AMI, ARI and ESL (make -C lab up; SVST_LAB=1).
func TestLabAPIs(t *testing.T) {
	if os.Getenv("SVST_LAB") == "" {
		t.Skip("SVST_LAB not set")
	}
	host := os.Getenv("LAB_BIND_IP")
	if host == "" {
		host = "127.0.0.1"
	}
	ctx := context.Background()
	waitEvent := func(t *testing.T, c Client, match func(Event) bool) Event {
		t.Helper()
		for {
			select {
			case e, ok := <-c.Events():
				if !ok {
					t.Fatalf("closed: %v", c.Err())
				}
				if match(e) {
					return e
				}
			case <-time.After(10 * time.Second):
				t.Fatal("event not seen")
			}
		}
	}

	t.Run("AMI", func(t *testing.T) {
		c, err := Dial(ctx, Config{Kind: AMI, Host: host, User: "lab", Password: "lab-ami"})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if r, err := c.Command(ctx, "core show version"); err != nil || !r.OK || !strings.Contains(r.Text, "Asterisk") {
			t.Fatalf("CLI: %+v %v", r, err)
		}
		if r, err := c.Command(ctx, "PJSIPShowEndpoint Endpoint=fs-udp"); err != nil || !r.OK || len(r.Events) == 0 {
			t.Fatalf("PJSIPShowEndpoint: %+v %v", r, err)
		}
		if r, err := c.Command(ctx, "Originate Channel=Local/9196@lab Application=Wait Data=1 Async=true"); err != nil || !r.OK {
			t.Fatalf("Originate: %+v %v", r, err)
		}
		waitEvent(t, c, func(e Event) bool {
			return e.Name == "Newchannel" && strings.Contains(e.Field("Channel"), "Local/9196@lab")
		})

		ro, err := Dial(ctx, Config{Kind: AMI, Host: host, User: "lab-ro", Password: "lab-ro"})
		if err != nil {
			t.Fatal(err)
		}
		defer ro.Close()
		if r, err := ro.Command(ctx, "CoreShowChannels"); err != nil || !r.OK {
			t.Fatalf("read-only user: %+v %v", r, err)
		}
		if r, _ := ro.Command(ctx, "Originate Channel=Local/9196@lab Application=Wait Data=1"); r.OK {
			t.Error("read-only user may originate")
		}
	})

	t.Run("ESL", func(t *testing.T) {
		c, err := Dial(ctx, Config{Kind: ESL, Host: host, Password: "ClueCon"})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if r, err := c.Command(ctx, "sofia status"); err != nil || !r.OK || !strings.Contains(r.Text, "trunks::ast-udp") {
			t.Fatalf("sofia status: %+v %v", r, err)
		}
		if r, err := c.Command(ctx, "/sendevent CUSTOM\nEvent-Subclass: svst::test\nNote: hello lab"); err != nil || !r.OK {
			t.Fatalf("sendevent: %+v %v", r, err)
		}
		e := waitEvent(t, c, func(e Event) bool { return e.Name == "svst::test" })
		if e.Field("Note") != "hello lab" {
			t.Errorf("event %+v", e.Fields)
		}
	})

	t.Run("ARI", func(t *testing.T) {
		c, err := Dial(ctx, Config{Kind: ARI, Host: host, User: "lab", Password: "lab-ari", App: "lab-ari"})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		r, err := c.Command(ctx, "POST /channels endpoint=Local/9196@lab app=lab-ari")
		if err != nil || !r.OK {
			t.Fatalf("originate: %+v %v", r, err)
		}
		e := waitEvent(t, c, func(e Event) bool { return e.Name == "StasisStart" })
		id := e.Field("channel.id")
		v, err := c.(ARIViewer).Views(ctx)
		found := false
		for _, ch := range v.Channels {
			found = found || ch.ID == id
		}
		if err != nil || !found || len(v.Endpoints) == 0 {
			t.Fatalf("views: %v %+v", err, v)
		}
		if r, err := c.Command(ctx, "DELETE /channels/"+id); err != nil || !r.OK {
			t.Fatalf("hangup: %+v %v", r, err)
		}
		waitEvent(t, c, func(e Event) bool { return e.Name == "StasisEnd" && e.Field("channel.id") == id })
	})
}
