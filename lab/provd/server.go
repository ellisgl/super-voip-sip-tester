package main

import (
	"bufio"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pin/tftp/v3"
)

// entry is one request in the log.
type entry struct {
	Seq    int    `json:"seq"`
	Time   string `json:"time"`
	Proto  string `json:"proto"` // tftp | http | https | ftp
	Remote string `json:"remote"`
	Path   string `json:"path"`
	Status string `json:"status"` // ok | missing | denied
	User   string `json:"user,omitempty"`
}

type ctl struct {
	Auth       string `json:"auth"` // none | basic | digest (HTTP); FTP checks user/pass when not none
	User, Pass string
	Missing    map[string]bool `json:"missing"`    // file names answered as not found
	ClientCert bool            `json:"clientCert"` // HTTPS: require a client certificate
}

type server struct {
	files map[string][]byte
	devs  []Rendered
	mu    sync.Mutex // guards log, seq and ctl (handlers run concurrently)
	log   []entry
	seq   int
	ctl   ctl
	root  string                      // a folder also served at / (ast: /x.cfg is /ast/x.cfg)
	extra map[string]http.HandlerFunc // more control endpoints (/_dhcp)
}

func newServer(files map[string][]byte, devs []Rendered) *server {
	return &server{files: files, devs: devs, ctl: ctl{Auth: "none", Missing: map[string]bool{}}}
}

func (s *server) record(proto, remote, p, status, user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	s.log = append(s.log, entry{Seq: s.seq, Time: time.Now().Format(time.RFC3339Nano), Proto: proto, Remote: remote, Path: p, Status: status, User: user})
	if len(s.log) > 5000 {
		s.log = s.log[len(s.log)-5000:]
	}
	log.Printf("%s %s %s %s", proto, remote, p, status)
}

// file looks a path up ("/ast/x.cfg", "ast/x.cfg").
func (s *server) file(p string) ([]byte, bool) {
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	s.mu.Lock()
	missing := s.ctl.Missing[path.Base(p)]
	s.mu.Unlock()
	if missing {
		return nil, false
	}
	b, ok := s.files[p]
	if !ok && s.root != "" {
		b, ok = s.files[s.root+"/"+p]
	}
	return b, ok
}

// ---- HTTP ----

func (s *server) handler(proto string) http.Handler {
	mux := http.NewServeMux()
	for p, h := range s.extra {
		mux.HandleFunc(p, h)
	}
	mux.HandleFunc("/_log", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Method == http.MethodDelete {
			s.log = nil
			return
		}
		since, _ := strconv.Atoi(r.URL.Query().Get("since"))
		out := []entry{}
		for _, e := range s.log {
			if e.Seq > since {
				out = append(out, e)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/_ctl", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		s.mu.Lock()
		defer s.mu.Unlock()
		if q.Get("reset") != "" {
			s.ctl = ctl{Auth: "none", Missing: map[string]bool{}}
		}
		if v := q.Get("auth"); v != "" {
			s.ctl.Auth = v
		}
		if q.Has("user") {
			s.ctl.User, s.ctl.Pass = q.Get("user"), q.Get("pass")
		}
		if q.Has("missing") {
			s.ctl.Missing = map[string]bool{}
			for _, f := range strings.Split(q.Get("missing"), ",") {
				if f = strings.TrimSpace(f); f != "" {
					s.ctl.Missing[f] = true
				}
			}
		}
		if v := q.Get("clientcert"); v != "" {
			s.ctl.ClientCert = v == "1" || v == "true"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.ctl)
	})
	mux.HandleFunc("/_devices", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.devs)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		c := s.ctl
		s.mu.Unlock()
		if proto == "https" && c.ClientCert && (r.TLS == nil || len(r.TLS.VerifiedChains) == 0) {
			s.record(proto, r.RemoteAddr, r.URL.Path, "denied", "")
			http.Error(w, "client certificate required", http.StatusForbidden)
			return
		}
		user, ok := s.httpAuth(w, r, c)
		if !ok {
			s.record(proto, r.RemoteAddr, r.URL.Path, "denied", user)
			return
		}
		b, found := s.file(r.URL.Path)
		if !found {
			s.record(proto, r.RemoteAddr, r.URL.Path, "missing", user)
			http.NotFound(w, r)
			return
		}
		s.record(proto, r.RemoteAddr, r.URL.Path, "ok", user)
		_, _ = w.Write(b)
	})
	return mux
}

var nonces sync.Map

func (s *server) httpAuth(w http.ResponseWriter, r *http.Request, c ctl) (string, bool) {
	switch c.Auth {
	case "basic":
		u, p, ok := r.BasicAuth()
		if ok && u == c.User && p == c.Pass {
			return u, true
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="provd"`)
		http.Error(w, "login required", http.StatusUnauthorized)
		return u, false
	case "digest":
		h := r.Header.Get("Authorization")
		if strings.HasPrefix(h, "Digest ") {
			p := map[string]string{}
			for _, part := range strings.Split(h[len("Digest "):], ",") {
				k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
				p[k] = strings.Trim(v, `"`)
			}
			md := func(x string) string { y := md5.Sum([]byte(x)); return hex.EncodeToString(y[:]) }
			ha1 := md(c.User + ":provd:" + c.Pass)
			ha2 := md(r.Method + ":" + p["uri"])
			want := md(ha1 + ":" + p["nonce"] + ":" + ha2)
			if p["qop"] != "" {
				want = md(ha1 + ":" + p["nonce"] + ":" + p["nc"] + ":" + p["cnonce"] + ":" + p["qop"] + ":" + ha2)
			}
			if _, ok := nonces.Load(p["nonce"]); ok && p["username"] == c.User && p["response"] == want {
				return c.User, true
			}
		}
		nb := make([]byte, 12)
		_, _ = rand.Read(nb)
		n := hex.EncodeToString(nb)
		nonces.Store(n, true)
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="provd", qop="auth", nonce="%s", algorithm=MD5`, n))
		http.Error(w, "login required", http.StatusUnauthorized)
		return "", false
	}
	return "", true
}

func (s *server) serveHTTP(addr string) error {
	return http.ListenAndServe(addr, s.handler("http"))
}

func (s *server) serveHTTPS(addr, cert, key, ca string) error {
	tc := &tls.Config{ClientAuth: tls.VerifyClientCertIfGiven}
	if b, err := os.ReadFile(ca); err == nil {
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(b)
		tc.ClientCAs = pool
	}
	srv := &http.Server{Addr: addr, Handler: s.handler("https"), TLSConfig: tc}
	if _, err := os.Stat(cert); err != nil {
		log.Printf("HTTPS off: %v", err)
		select {}
	}
	return srv.ListenAndServeTLS(cert, key)
}

// ---- TFTP ----

func (s *server) serveTFTP(addr string) error {
	srv := tftp.NewServer(func(name string, rf io.ReaderFrom) error {
		remote := ""
		if t, ok := rf.(tftp.OutgoingTransfer); ok {
			ra := t.RemoteAddr()
			remote = ra.String()
		}
		b, ok := s.file(name)
		if !ok {
			s.record("tftp", remote, "/"+strings.TrimPrefix(name, "/"), "missing", "")
			return fmt.Errorf("file not found")
		}
		s.record("tftp", remote, "/"+strings.TrimPrefix(name, "/"), "ok", "")
		_, err := rf.ReadFrom(strings.NewReader(string(b)))
		return err
	}, nil)
	srv.SetTimeout(3 * time.Second)
	return srv.ListenAndServe(addr)
}

// ---- FTP (just enough for phones: login, passive RETR) ----

func (s *server) serveFTP(host string, port int) error {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	var next int
	var pmu sync.Mutex // guards next: FTP sessions pick passive ports concurrently
	pasv := func() (net.Listener, error) {
		pmu.Lock()
		defer pmu.Unlock()
		for i := 0; i < 9; i++ {
			next = next%9 + 1
			if l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port+next))); err == nil {
				return l, nil
			}
		}
		return nil, fmt.Errorf("no free passive port")
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.ftpSession(c, host, pasv)
	}
}

func (s *server) ftpSession(c net.Conn, host string, pasv func() (net.Listener, error)) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(f string, a ...any) { fmt.Fprintf(c, f+"\r\n", a...) }
	say("220 provd FTP")
	var user string
	authed := false
	var data net.Listener
	defer func() {
		if data != nil {
			data.Close()
		}
	}()
	_ = c.SetDeadline(time.Now().Add(2 * time.Minute))
	for {
		ln, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(strings.TrimRight(ln, "\r\n"), " ")
		switch strings.ToUpper(cmd) {
		case "USER":
			user = arg
			say("331 password please")
		case "PASS":
			s.mu.Lock()
			cc := s.ctl
			s.mu.Unlock()
			if cc.Auth != "none" && cc.Auth != "" && (user != cc.User || arg != cc.Pass) {
				s.record("ftp", c.RemoteAddr().String(), "(login)", "denied", user)
				say("530 login incorrect")
				continue
			}
			authed = true
			say("230 logged in")
		case "SYST":
			say("215 UNIX Type: L8")
		case "FEAT":
			say("211 no features")
		case "OPTS", "TYPE", "MODE", "STRU", "NOOP":
			say("200 ok")
		case "PWD":
			say(`257 "/"`)
		case "CWD":
			say("250 ok")
		case "EPSV", "PASV":
			if data != nil {
				data.Close()
			}
			if data, err = pasv(); err != nil {
				say("425 %v", err)
				continue
			}
			p := data.Addr().(*net.TCPAddr).Port
			if strings.ToUpper(cmd) == "EPSV" {
				say("229 Entering Extended Passive Mode (|||%d|)", p)
			} else {
				ip := net.ParseIP(host).To4()
				if ip == nil {
					ip = net.IPv4(127, 0, 0, 1).To4()
				}
				say("227 Entering Passive Mode (%d,%d,%d,%d,%d,%d)", ip[0], ip[1], ip[2], ip[3], p>>8, p&255)
			}
		case "SIZE":
			if b, ok := s.file(arg); ok {
				say("213 %d", len(b))
			} else {
				say("550 not found")
			}
		case "RETR":
			if !authed {
				say("530 not logged in")
				continue
			}
			b, ok := s.file(arg)
			if !ok {
				s.record("ftp", c.RemoteAddr().String(), "/"+strings.TrimPrefix(arg, "/"), "missing", user)
				say("550 %s: not found", arg)
				continue
			}
			if data == nil {
				say("425 use PASV first")
				continue
			}
			say("150 sending %d bytes", len(b))
			_ = data.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
			dc, err := data.Accept()
			if err != nil {
				say("425 %v", err)
				continue
			}
			_, _ = dc.Write(b)
			dc.Close()
			data.Close()
			data = nil
			s.record("ftp", c.RemoteAddr().String(), "/"+strings.TrimPrefix(arg, "/"), "ok", user)
			say("226 done")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}
