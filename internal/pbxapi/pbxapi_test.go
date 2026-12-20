package pbxapi

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

func listen(t *testing.T, serve func(net.Conn)) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	a := ln.Addr().(*net.TCPAddr)
	return a.IP.String(), a.Port
}

// fakeAMI answers Login, Command, a list action and sends one event.
func fakeAMI(c net.Conn) {
	defer c.Close()
	io.WriteString(c, "Asterisk Call Manager/9.0.0\r\n")
	r := bufio.NewReader(c)
	for {
		b, err := readAMIBlock(r)
		if err != nil {
			return
		}
		id := b.get("ActionID")
		switch b.get("Action") {
		case "Login":
			if b.get("Secret") != "pw" {
				io.WriteString(c, "Response: Error\r\nActionID: "+id+"\r\nMessage: Authentication failed\r\n\r\n")
				continue
			}
			io.WriteString(c, "Response: Success\r\nActionID: "+id+"\r\nMessage: Authentication accepted\r\n\r\n")
			io.WriteString(c, "Event: FullyBooted\r\nPrivilege: system,all\r\nStatus: Fully Booted\r\n\r\n")
		case "Command":
			io.WriteString(c, "Response: Success\r\nActionID: "+id+"\r\nOutput: line one\r\nOutput: line two\r\n\r\n")
		case "CoreShowChannels":
			io.WriteString(c, "Response: Success\r\nActionID: "+id+"\r\nEventList: start\r\nMessage: Channels will follow\r\n\r\n")
			io.WriteString(c, "Event: Newstate\r\nChannel: PJSIP/9-1\r\n\r\n") // unrelated, interleaved
			io.WriteString(c, "Event: CoreShowChannel\r\nActionID: "+id+"\r\nChannel: PJSIP/1001-1\r\n\r\n")
			io.WriteString(c, "Event: CoreShowChannelsComplete\r\nActionID: "+id+"\r\nEventList: Complete\r\nListItems: 1\r\n\r\n")
		default:
			io.WriteString(c, "Response: Error\r\nActionID: "+id+"\r\nMessage: Invalid/unknown command\r\n\r\n")
		}
	}
}

func TestAMI(t *testing.T) {
	h, p := listen(t, fakeAMI)
	ctx := context.Background()
	if _, err := Dial(ctx, Config{Kind: AMI, Host: h, Port: p, User: "u", Password: "bad"}); err == nil || !strings.Contains(err.Error(), "Authentication failed") {
		t.Fatalf("bad password: %v", err)
	}
	c, err := Dial(ctx, Config{Kind: AMI, Host: h, Port: p, User: "u", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r, err := c.Command(ctx, "core show version")
	if err != nil || !r.OK || r.Text != "line one\nline two" {
		t.Fatalf("command %+v %v", r, err)
	}
	r, err = c.Command(ctx, "CoreShowChannels")
	if err != nil || !r.OK || len(r.Events) != 2 || r.Events[0].Field("channel") != "PJSIP/1001-1" {
		t.Fatalf("list %+v %v", r, err)
	}
	r, _ = c.Command(ctx, "Nope A=1")
	if r.OK {
		t.Error("unknown action OK")
	}
	got := map[string]bool{}
	for len(got) < 2 {
		select {
		case e := <-c.Events():
			got[e.Name] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("events %v", got)
		}
	}
	if !got["FullyBooted"] || !got["Newstate"] {
		t.Errorf("events %v", got)
	}
}

func TestParseAMI(t *testing.T) {
	cases := map[string]string{
		"core show channels": "Action=Command Command=core show channels",
		`Originate Channel=Local/9196@lab Exten=9196 CallerID="Lab <1>"`: "Action=Originate Channel=Local/9196@lab Exten=9196 CallerID=Lab <1>",
		"Action: Ping\nFoo: bar": "Action=Ping Foo=bar",
	}
	for in, want := range cases {
		f, err := ParseAMI(in)
		var parts []string
		for _, kv := range f {
			parts = append(parts, kv[0]+"="+kv[1])
		}
		if err != nil || strings.Join(parts, " ") != want {
			t.Errorf("%q: %v %v", in, parts, err)
		}
	}
	if _, err := ParseAMI("Ping nokey"); err == nil {
		t.Error("bad field accepted")
	}
}

func fakeESL(c net.Conn) {
	defer c.Close()
	io.WriteString(c, "Content-Type: auth/request\n\n")
	r := bufio.NewReader(c)
	reply := func(t string) { io.WriteString(c, "Content-Type: command/reply\nReply-Text: "+t+"\n\n") }
	for {
		var lines []string
		for {
			l, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if l = strings.TrimSpace(l); l == "" {
				break
			}
			lines = append(lines, l)
		}
		if len(lines) == 0 {
			continue
		}
		cmd := lines[0]
		switch {
		case cmd == "auth pw":
			reply("+OK accepted")
		case strings.HasPrefix(cmd, "auth "):
			reply("-ERR invalid")
			io.WriteString(c, "Content-Type: text/disconnect-notice\nContent-Length: 0\n\n")
			return
		case strings.HasPrefix(cmd, "event plain"):
			reply("+OK event listener enabled plain")
			body := "Event-Name: CUSTOM\nEvent-Subclass: lab%3A%3Atest\nCaller-Caller-ID-Number: 1001\nNote: a%20b\n\n"
			io.WriteString(c, "Content-Type: text/event-plain\nContent-Length: "+strconv.Itoa(len(body))+"\n\n"+body)
		case strings.HasPrefix(cmd, "api "):
			out := "UP 0 years\n"
			if cmd == "api nope" {
				out = "-ERR nope Command not found!\n"
			}
			io.WriteString(c, "Content-Type: api/response\nContent-Length: "+strconv.Itoa(len(out))+"\n\n"+out)
		default:
			reply("-ERR command not found")
		}
	}
}

func TestESL(t *testing.T) {
	h, p := listen(t, fakeESL)
	ctx := context.Background()
	if _, err := Dial(ctx, Config{Kind: ESL, Host: h, Port: p, Password: "x"}); err == nil {
		t.Fatal("bad password accepted")
	}
	c, err := Dial(ctx, Config{Kind: ESL, Host: h, Port: p, Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if r, err := c.Command(ctx, "status"); err != nil || !r.OK || r.Text != "UP 0 years" {
		t.Fatalf("status %+v %v", r, err)
	}
	if r, _ := c.Command(ctx, "nope"); r.OK {
		t.Error("-ERR is OK")
	}
	if r, _ := c.Command(ctx, "/bogus"); r.OK {
		t.Error("raw -ERR is OK")
	}
	select {
	case e := <-c.Events():
		if e.Name != "lab::test" || e.Field("Note") != "a b" || e.Field("caller-caller-id-number") != "1001" {
			t.Errorf("event %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
}

func TestARI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "lab" || p != "pw" {
			http.Error(w, `{"message":"Authentication required"}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/ari/asterisk/ping":
			io.WriteString(w, `{"ping":"pong"}`)
		case "/ari/events":
			if r.URL.Query().Get("app") != "lab-ari" {
				http.Error(w, "app", 400)
				return
			}
			conn, _, _, err := ws.UpgradeHTTP(r, w)
			if err != nil {
				return
			}
			wsutil.WriteServerText(conn, []byte(`{"type":"StasisStart","channel":{"id":"c1","name":"PJSIP/1001-1","caller":{"number":"1001"}},"args":["a","b"]}`))
			time.Sleep(200 * time.Millisecond)
			conn.Close()
		case "/ari/channels":
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusOK)
				io.WriteString(w, `{"id":"`+r.URL.Query().Get("endpoint")+`"}`)
				return
			}
			io.WriteString(w, `[{"id":"c1","name":"PJSIP/1001-1","state":"Up","caller":{"name":"A","number":"1001"},"connected":{"number":"9196"},"dialplan":{"context":"lab","exten":"9196","priority":2},"creationtime":"t"}]`)
		case "/ari/bridges":
			io.WriteString(w, `[{"id":"b1","bridge_type":"mixing","technology":"simple_bridge","channels":["c1"]}]`)
		case "/ari/endpoints":
			io.WriteString(w, `[{"technology":"PJSIP","resource":"1002","state":"online","channel_ids":[]},{"technology":"PJSIP","resource":"1001","state":"online","channel_ids":["c1"]}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	h, ps, _ := net.SplitHostPort(u.Host)
	p, _ := strconv.Atoi(ps)
	ctx := context.Background()
	if _, err := Dial(ctx, Config{Kind: ARI, Host: h, Port: p, User: "lab", Password: "no"}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad password: %v", err)
	}
	c, err := Dial(ctx, Config{Kind: ARI, Host: h, Port: p, User: "lab", Password: "pw", App: "lab-ari"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case e := <-c.Events():
		if e.Name != "StasisStart" || e.Field("channel.caller.number") != "1001" || e.Field("args") != "a,b" {
			t.Errorf("event %+v", e.Fields)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
	if r, err := c.Command(ctx, "POST /channels endpoint=Local/9196@lab"); err != nil || !r.OK || !strings.Contains(r.Text, "Local/9196@lab") {
		t.Fatalf("post %+v %v", r, err)
	}
	if r, _ := c.Command(ctx, "/nope"); r.OK || r.Status != 404 {
		t.Errorf("404: %+v", r)
	}
	v, err := c.(ARIViewer).Views(ctx)
	if err != nil || len(v.Channels) != 1 || v.Channels[0].Caller != "A <1001>" || v.Channels[0].Dialplan != "lab,9196,2" ||
		len(v.Bridges) != 1 || v.Endpoints[0].Resource != "1001" {
		t.Fatalf("views %+v %v", v, err)
	}
	select {
	case <-c.Done():
	case <-time.After(2 * time.Second):
		t.Error("closed WebSocket not noticed")
	}
}

func TestReadOnly(t *testing.T) {
	ok := []struct {
		k   Kind
		cmd string
	}{{AMI, "core show channels"}, {AMI, "pjsip list endpoints"}, {AMI, "CoreShowChannels"}, {AMI, "PJSIPShowEndpoint Endpoint=1001"},
		{ESL, "status"}, {ESL, "sofia status"}, {ESL, "show channels"}, {ESL, "/event plain CHANNEL_ANSWER"}, {ARI, "/channels"}, {ARI, "GET /bridges"}}
	for _, c := range ok {
		if err := CheckReadOnly(c.k, c.cmd); err != nil {
			t.Errorf("%s %q refused: %v", c.k, c.cmd, err)
		}
	}
	bad := []struct {
		k   Kind
		cmd string
	}{{AMI, "core restart now"}, {AMI, "Originate Channel=Local/1@lab"}, {AMI, "Action: Hangup\nChannel: x"}, {AMI, "module unload res_ari.so"},
		{ESL, "originate user/1001 9196"}, {ESL, "sofia profile internal restart"}, {ESL, "/sendevent CUSTOM"}, {ESL, "uuid_kill x"},
		{ARI, "DELETE /channels/x"}, {ARI, "POST /channels endpoint=x"}}
	for _, c := range bad {
		var ro *ErrReadOnly
		err := CheckReadOnly(c.k, c.cmd)
		if err == nil {
			t.Errorf("%s %q allowed", c.k, c.cmd)
		} else if !asReadOnly(err, &ro) {
			t.Errorf("%s %q: %v is not ErrReadOnly", c.k, c.cmd, err)
		}
	}
}

func asReadOnly(err error, ro **ErrReadOnly) bool {
	e, ok := err.(*ErrReadOnly)
	*ro = e
	return ok
}
