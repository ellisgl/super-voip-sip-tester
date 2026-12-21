package provision

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pin/tftp/v3"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

func model(t *testing.T, id string) *models.Model {
	m, ok := models.Get(id)
	if !ok {
		t.Fatalf("no model %s", id)
	}
	return m
}

func hasNote(r *Result, level, sub string) bool {
	for _, n := range r.Notes {
		if n.Level == level && strings.Contains(n.String(), sub) {
			return true
		}
	}
	return false
}

// dir writes files and returns a file:// base URL.
func dir(t *testing.T, files map[string]string) string {
	d := t.TempDir()
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return fileURL(d) + "/"
}

func TestFromOptions(t *testing.T) {
	cisco, poly, yl := model(t, "cisco-7960"), model(t, "polycom-ip331"), model(t, "yealink-t28p")
	cases := []struct {
		m    *models.Model
		opts []config.DHCPOption
		url  string
		code int
	}{
		{cisco, []config.DHCPOption{{Code: 66, Value: "10.0.0.9"}, {Code: 150, Value: "10.0.0.5, 10.0.0.6"}}, "tftp://10.0.0.5/", 150},
		{cisco, []config.DHCPOption{{Code: 66, Value: "tftp.example"}}, "tftp://tftp.example/", 66},
		{poly, []config.DHCPOption{{Code: 66, Value: "10.0.0.9"}, {Code: 160, Value: "http://prov/poly"}}, "http://prov/poly", 160},
		{poly, []config.DHCPOption{{Code: 160, Value: "prov.example/poly"}}, "ftp://prov.example/poly", 160},
		{yl, []config.DHCPOption{{Code: 66, Value: "https://prov.example/yl/"}}, "https://prov.example/yl/", 66},
		{yl, []config.DHCPOption{{Code: 66, Value: "2001:db8::5"}}, "tftp://[2001:db8::5]/", 66},
	}
	for _, c := range cases {
		u, code, err := FromOptions(c.m, c.opts)
		if err != nil || u != c.url || code != c.code {
			t.Errorf("%s %v: %q %d %v, want %q %d", c.m.ID, c.opts, u, code, err, c.url, c.code)
		}
	}
	if _, _, err := FromOptions(cisco, []config.DHCPOption{{Code: 160, Value: "x"}}); err == nil {
		t.Error("cisco with only option 160: no error")
	}
	if _, _, err := FromOptions(yl, []config.DHCPOption{{Code: 43, Value: "0104c0a80001"}}); err == nil {
		t.Error("binary option 43: no error")
	}
}

func TestRunNotes(t *testing.T) {
	yl := model(t, "yealink-t28p")
	mac := "00:15:65:12:34:56"
	base := dir(t, map[string]string{
		"y000000000000.cfg": "account.1.enable = 1\n",
		"001565123456.cfg": "#!version:1.0.0.1\naccount.1.user_name = 1001\naccount.1.password = pw\n" +
			"account.1.sip_server_host = pbx\naccount.1.sip_server_port = 50x0\naccount.1.transport = 7\n" +
			"memorykey.1.type = 99\nmemorykey.2.type = 16\nmemorykey.2.value = 1002\nmemorykey.30.type = 16\nmemorykey.30.value = 1\n" +
			"garbage line\nfoo.bar = 1\n",
	})
	r := Run(context.Background(), Request{Model: yl, MAC: mac, Prov: config.Provisioning{URL: base,
		Overrides: []config.Setting{{Key: "account.1.sip_server_host", Value: "pbx2"}}}})
	for _, want := range []struct{ level, sub string }{
		{"warn", "y000000000000.cfg:1: missing the #!version"},
		{"warn", "bad port \"50x0\""},
		{"warn", "unknown transport \"7\""},
		{"warn", "key type 99 is not emulated"},
		{"warn", "key 36: the phone has 16 keys"},
		{"warn", "not a setting"},
		{"info", "foo.bar: not used"},
	} {
		if !hasNote(r, want.level, want.sub) {
			t.Errorf("no %s note %q; notes: %v", want.level, want.sub, r.Notes)
		}
	}
	a := r.Account()
	if a == nil || a.Server != "pbx2" || a.User != "1001" || !a.HasPassword || a.Port != 0 {
		t.Errorf("account %+v (override pbx2)", a)
	}
	if len(r.Keys) != 1 || r.Keys[0].Index != 8 || r.Keys[0].Kind != config.KeyBLF {
		t.Errorf("keys %+v", r.Keys)
	}
	if !r.OK() {
		t.Error("not OK")
	}
	// Missing required file → error; missing optional → nothing.
	r = Run(context.Background(), Request{Model: yl, MAC: mac, Prov: config.Provisioning{URL: dir(t, nil)}})
	if !hasNote(r, "error", "y000000000000.cfg: not found") || r.OK() {
		t.Errorf("missing files: %v", r.Notes)
	}
	// Binary file.
	r = Run(context.Background(), Request{Model: yl, MAC: mac, Prov: config.Provisioning{URL: dir(t, map[string]string{
		"y000000000000.cfg": "\x00\x01\x02secret", "001565123456.cfg": "#!version:1.0.0.1\n"})}})
	if !hasNote(r, "error", "binary or encrypted") {
		t.Errorf("binary: %v", r.Notes)
	}
}

func TestPolycomPrecedence(t *testing.T) {
	m := model(t, "polycom-ip331")
	base := dir(t, map[string]string{
		"000000000000.cfg":       `<APPLICATION CONFIG_FILES="[PHONE_MAC_ADDRESS]-phone.cfg, site.cfg"/>`,
		"0004f2000001-phone.cfg": `<P><reg reg.1.address="1001@pbx" reg.1.auth.password="p" reg.1.server.1.address="first"/></P>`,
		"site.cfg":               `<P><reg reg.1.server.1.address="second" reg.1.server.1.port="5070" reg.1.server.1.transport="TCPOnly"/></P>`,
	})
	r := Run(context.Background(), Request{Model: m, MAC: "0004f2000001", Prov: config.Provisioning{URL: base}})
	a := r.Account()
	if a == nil || a.Server != "first" || a.Port != 5070 || a.Transport != "tcp" || a.User != "1001" {
		t.Fatalf("account %+v (files listed first win); notes %v", a, r.Notes)
	}
	// {mac}.cfg was tried first and is missing: not an error (000000000000.cfg is the fallback).
	if r.Count("error") > 0 || r.Files[0].Status != "missing" {
		t.Errorf("files %+v notes %v", r.Files, r.Notes)
	}
}

func TestSPAFunctions(t *testing.T) {
	for v, want := range map[string]config.Key{
		"fnc=blf+sd+cp;sub=1002@pbx;nme=Bob": {Kind: config.KeyBLF, Value: "1002", Label: "Bob"},
		"fnc=sd;ext=9196@pbx;nme=Echo":       {Kind: config.KeySpeedDial, Value: "9196", Label: "Echo"},
		"fnc=prk;sub=701@pbx":                {Kind: config.KeyPark, Value: "701"},
	} {
		k, ok := spaFunc(v)
		if !ok || k != want {
			t.Errorf("%s: %+v %v", v, k, ok)
		}
	}
	if _, ok := spaFunc("fnc=xfer"); ok {
		t.Error("fnc=xfer accepted")
	}
	m := model(t, "cisco-spa504g")
	if got := spaMacros("[--uid a] /p/$PSN/spa$MA-$MAU.xml", m, "00:0E:08:aa:bb:cc"); got != "[--uid a] /p/504G/spa000e08aabbcc-000E08AABBCC.xml" {
		t.Errorf("macros: %s", got)
	}
}

func TestResolve(t *testing.T) {
	for _, c := range [][3]string{
		{"http://h/a/", "x.cfg", "http://h/a/x.cfg"},
		{"http://h/a/", "/b/x.cfg", "http://h/b/x.cfg"},
		{"http://h/a/first.cfg", "x.cfg", "http://h/a/x.cfg"},
		{"tftp://h:69/a/", "https://o/x", "https://o/x"},
	} {
		if got := resolve(c[0], c[1]); got != c[2] {
			t.Errorf("resolve(%s, %s) = %s", c[0], c[1], got)
		}
	}
}

func TestHTTPAuth(t *testing.T) {
	const user, pass = "phone", "secret"
	var nonce = "n0nce"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/basic/x.cfg" {
			if u, p, ok := r.BasicAuth(); ok && u == user && p == pass {
				fmt.Fprint(w, "basic ok")
				return
			}
			w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/missing.cfg" {
			http.NotFound(w, r)
			return
		}
		h := r.Header.Get("Authorization")
		if strings.HasPrefix(h, "Digest ") {
			p := map[string]string{}
			for _, part := range splitParams(h[7:]) {
				k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
				p[k] = strings.Trim(v, `"`)
			}
			md := func(s string) string { x := md5.Sum([]byte(s)); return hex.EncodeToString(x[:]) }
			want := md(md(user+":r:"+pass) + ":" + nonce + ":" + p["nc"] + ":" + p["cnonce"] + ":auth:" + md("GET:"+p["uri"]))
			if p["response"] == want {
				fmt.Fprint(w, "digest ok")
				return
			}
		}
		w.Header().Set("WWW-Authenticate", `Digest realm="r", qop="auth", nonce="`+nonce+`", algorithm=MD5`)
		w.WriteHeader(401)
	}))
	defer srv.Close()
	f := &Fetcher{User: user, Password: pass}
	for p, want := range map[string]string{"/basic/x.cfg": "basic ok", "/digest/x.cfg": "digest ok"} {
		b, err := f.Fetch(context.Background(), srv.URL+p)
		if err != nil || string(b) != want {
			t.Errorf("%s: %q %v", p, b, err)
		}
	}
	if _, err := (&Fetcher{User: user, Password: "bad"}).Fetch(context.Background(), srv.URL+"/digest/x.cfg"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("bad password: %v", err)
	}
	if _, err := f.Fetch(context.Background(), srv.URL+"/missing.cfg"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v", err)
	}
}

func TestTFTP(t *testing.T) {
	files := map[string]string{"SIPDefault.cnf": "proxy1_address: pbx\n", "SIP000D28000001.cnf": "line1_name: 1001\nline1_password: x\n"}
	srv := tftp.NewServer(func(name string, rf io.ReaderFrom) error {
		c, ok := files[strings.TrimPrefix(name, "/")]
		if !ok {
			return errors.New("file not found")
		}
		_, err := rf.ReadFrom(strings.NewReader(c))
		return err
	}, nil)
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(conn)
	defer srv.Shutdown()
	base := fmt.Sprintf("tftp://%s/", conn.LocalAddr())
	r := Run(context.Background(), Request{Model: model(t, "cisco-7960"), MAC: "000d28000001", Prov: config.Provisioning{URL: base}})
	a := r.Account()
	if a == nil || a.User != "1001" || a.Server != "pbx" || r.Count("error") > 0 {
		t.Fatalf("account %+v notes %v log %v", a, r.Notes, r.Log)
	}
	// OS79XX.TXT, RINGLIST.DAT, dialplan.xml are optional and missing.
	missing := 0
	for _, f := range r.Files {
		if f.Status == "missing" {
			missing++
		}
	}
	if missing != 3 {
		t.Errorf("files %+v", r.Files)
	}
}

func TestProfile(t *testing.T) {
	r := &Result{Model: "yealink-t28p", Accounts: []Account{{Index: 2, Enabled: true, User: "1001", AuthUser: "1001", Password: "pw", Server: "pbx", Port: 5070, Transport: "tcp", Expires: 600}}}
	p, a, pw, err := r.Profile(config.Profile{Media: config.MediaSDES, Codecs: []string{"pcmu"}}, "s1")
	if err != nil || p.Server != "pbx" || p.Port != 5070 || p.Transport != config.TCP || p.Media != config.MediaSDES || p.Expiry != 600 ||
		a.User != "1001" || a.AuthUser != "" || pw != "pw" || p.ID == "" || a.ID == "" {
		t.Errorf("%+v %+v %q %v", p, a, pw, err)
	}
}

func TestImportFiles(t *testing.T) {
	r := Run(context.Background(), Request{Model: model(t, "cisco-7960"), MAC: "000d28a00002", Prov: config.Provisioning{
		Discovery: config.DiscoverFile, Files: []string{"testdata/ast/SIPDefault.cnf", "testdata/ast/SIP000D28A00002.cnf"}}})
	if !r.OK() || len(r.Accounts) != 2 || r.Source != "imported files" {
		t.Fatalf("accounts %+v notes %v", r.Accounts, r.Notes)
	}
}

func TestChaseAllowed(t *testing.T) {
	for _, c := range []struct {
		base, u string
		ok      bool
	}{
		{"http://pbx/p/", "http://other/x.xml", true},
		{"tftp://pbx/", "tftp://pbx/a.cfg", true},
		{"http://pbx/p/", "file:///etc/passwd", false},
		{"tftp://pbx/", "FILE:///home/u/.ssh/id_rsa", false},
		{"file:///home/u/prov/", "file:///home/u/prov/a.cfg", true},
		{"file:///home/u/prov/", "file:///home/u/prov/sub/b.cfg", true},
		{"file:///home/u/prov/", "file:///home/u/prov/../x.cfg", false},
		{"file:///home/u/prov/", "file:///home/u/provx/a.cfg", false},
		{"file:///home/u/prov/main.cfg", "file:///home/u/prov/a.cfg", true},
	} {
		if err := chaseAllowed(c.base, c.u); (err == nil) != c.ok {
			t.Errorf("%s → %s: %v", c.base, c.u, err)
		}
	}
	// End to end: a local profile naming a file outside its folder.
	ip := model(t, "polycom-ip331")
	base := dir(t, map[string]string{"0004f2a00008.cfg": `<APPLICATION CONFIG_FILES="file:///etc/hostname"/>`})
	r := Run(context.Background(), Request{Model: ip, MAC: "00:04:f2:a0:00:08", Prov: config.Provisioning{URL: base}})
	for _, f := range r.Files {
		if strings.Contains(f.URL, "/etc/") {
			t.Errorf("fetched %s", f.URL)
		}
	}
	if !hasNote(r, "warn", "outside the provisioning folder") {
		t.Errorf("notes %v", r.Notes)
	}
}

func TestRedactRaw(t *testing.T) {
	if got := redactRaw("http://u:secret@pbx/p/"); strings.Contains(got, "secret") || !strings.Contains(got, "u@pbx") {
		t.Errorf("got %s", got)
	}
	if got := redactRaw("tftp://pbx/"); got != "tftp://pbx/" {
		t.Errorf("got %s", got)
	}
}
