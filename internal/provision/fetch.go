package provision

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/jlaffaye/ftp"
	"github.com/pin/tftp/v3"
)

// ErrNotFound: the server answered, but has no such file (TFTP error 1, HTTP 404, FTP 550,
// no such local file). Optional files and alternatives move on; others are errors.
var ErrNotFound = errors.New("file not found")

// MaxFileSize bounds one provisioning file.
const MaxFileSize = 4 << 20

// Fetcher gets files for one provisioning run.
type Fetcher struct {
	User, Password string
	CAFile         string
	ClientCert     string
	ClientKey      string
	Insecure       bool
	Timeout        time.Duration // per file (default 10 s)
	// Log receives one line per request.
	Log func(string)

	client *http.Client
}

func (f *Fetcher) logf(format string, args ...any) {
	if f.Log != nil {
		f.Log(fmt.Sprintf(format, args...))
	}
}

func (f *Fetcher) timeout() time.Duration {
	if f.Timeout > 0 {
		return f.Timeout
	}
	return 10 * time.Second
}

// Fetch gets one file by URL: tftp://, http://, https://, ftp:// or file://.
func (f *Fetcher) Fetch(ctx context.Context, raw string) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout())
	defer cancel()
	start := time.Now()
	var b []byte
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		b, err = f.http(ctx, u)
	case "tftp":
		b, err = f.tftp(ctx, u)
	case "ftp":
		b, err = f.ftp(ctx, u)
	case "file":
		p := u.Path
		if len(u.Host) == 2 && u.Host[1] == ':' {
			p = u.Host + p // file://C:/dir (a Windows drive written as the host)
		}
		b, err = readLocal(p)
	default:
		err = fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		f.logf("GET %s → not found (%s)", redact(u), time.Since(start).Round(time.Millisecond))
	case err != nil:
		f.logf("GET %s → error: %v", redact(u), err)
	default:
		f.logf("GET %s → %d bytes (%s)", redact(u), len(b), time.Since(start).Round(time.Millisecond))
	}
	return b, err
}

func redact(u *url.URL) string {
	c := *u
	if c.User != nil {
		c.User = url.User(c.User.Username())
	}
	return c.String()
}

// redactRaw drops a password from a URL's user info, for logs and results.
func redactRaw(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	return redact(u)
}

func readLocal(p string) ([]byte, error) {
	if len(p) > 2 && p[0] == '/' && p[2] == ':' {
		p = p[1:] // file:///C:/dir → C:/dir
	}
	fi, err := os.Stat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if fi.Size() > MaxFileSize {
		return nil, fmt.Errorf("file is larger than %d bytes", MaxFileSize)
	}
	return os.ReadFile(p)
}

func readAll(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxFileSize+1))
	if err == nil && len(b) > MaxFileSize {
		err = fmt.Errorf("file is larger than %d bytes", MaxFileSize)
	}
	return b, err
}

// ---- HTTP(S) ----

func (f *Fetcher) httpClient() (*http.Client, error) {
	if f.client != nil {
		return f.client, nil
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: f.Insecure} //nolint:gosec // user's choice, shown as insecure
	if f.CAFile != "" {
		pem, err := os.ReadFile(f.CAFile)
		if err != nil {
			return nil, fmt.Errorf("CA file: %w", err)
		}
		pool, _ := x509.SystemCertPool()
		if pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file %s: no certificates", f.CAFile)
		}
		tc.RootCAs = pool
	}
	if f.ClientCert != "" {
		cert, err := tls.LoadX509KeyPair(f.ClientCert, f.ClientKey)
		if err != nil {
			return nil, fmt.Errorf("client certificate: %w", err)
		}
		tc.Certificates = []tls.Certificate{cert}
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = tc
	tr.Proxy = nil // a phone doesn't use the desktop's proxy
	f.client = &http.Client{Transport: tr, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	return f.client, nil
}

func (f *Fetcher) http(ctx context.Context, u *url.URL) ([]byte, error) {
	c, err := f.httpClient()
	if err != nil {
		return nil, err
	}
	user, pass := f.User, f.Password
	if u.User != nil {
		user = u.User.Username()
		if p, ok := u.User.Password(); ok {
			pass = p
		}
		cu := *u
		cu.User = nil
		u = &cu
	}
	do := func(auth string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		return c.Do(req)
	}
	resp, err := do("")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && user != "" {
		ch := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		var auth string
		if strings.HasPrefix(strings.ToLower(ch), "digest ") {
			auth, err = digestAuth(ch, http.MethodGet, u.RequestURI(), user, pass)
			if err != nil {
				return nil, err
			}
		} else {
			req, _ := http.NewRequest(http.MethodGet, "/", nil)
			req.SetBasicAuth(user, pass)
			auth = req.Header.Get("Authorization")
		}
		if resp, err = do(auth); err != nil {
			return nil, err
		}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("HTTP 401: login refused")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	return readAll(resp.Body)
}

// digestAuth answers an RFC 7616 MD5 challenge (qop=auth or none).
func digestAuth(challenge, method, uri, user, pass string) (string, error) {
	p := map[string]string{}
	for _, part := range splitParams(challenge[len("digest "):]) {
		k, v, _ := strings.Cut(part, "=")
		p[strings.ToLower(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	if a := strings.ToUpper(p["algorithm"]); a != "" && a != "MD5" {
		return "", fmt.Errorf("digest algorithm %s is not supported", a)
	}
	h := func(s string) string { x := md5.Sum([]byte(s)); return hex.EncodeToString(x[:]) }
	ha1 := h(user + ":" + p["realm"] + ":" + pass)
	ha2 := h(method + ":" + uri)
	out := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s"`, user, p["realm"], p["nonce"], uri)
	if strings.Contains(p["qop"], "auth") {
		nb := make([]byte, 8)
		_, _ = rand.Read(nb)
		cnonce := hex.EncodeToString(nb)
		resp := h(ha1 + ":" + p["nonce"] + ":00000001:" + cnonce + ":auth:" + ha2)
		out += fmt.Sprintf(`, qop=auth, nc=00000001, cnonce="%s", response="%s"`, cnonce, resp)
	} else {
		out += fmt.Sprintf(`, response="%s"`, h(ha1+":"+p["nonce"]+":"+ha2))
	}
	if p["opaque"] != "" {
		out += fmt.Sprintf(`, opaque="%s"`, p["opaque"])
	}
	return out + ", algorithm=MD5", nil
}

// splitParams splits a, b="x, y", c on commas outside quotes.
func splitParams(s string) []string {
	var out []string
	var cur strings.Builder
	q := false
	for _, r := range s {
		switch {
		case r == '"':
			q = !q
			cur.WriteRune(r)
		case r == ',' && !q:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	return append(out, cur.String())
}

// ---- TFTP ----

func hostDefault(u *url.URL, port string) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func (f *Fetcher) tftp(ctx context.Context, u *url.URL) ([]byte, error) {
	c, err := tftp.NewClient(hostDefault(u, "69"))
	if err != nil {
		return nil, err
	}
	c.SetTimeout(2 * time.Second)
	c.SetRetries(2)
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		name := strings.TrimPrefix(u.Path, "/")
		wt, err := c.Receive(name, "octet")
		if err != nil {
			ch <- res{nil, tftpErr(err)}
			return
		}
		var buf bytes.Buffer
		_, err = wt.WriteTo(&limitWriter{w: &buf, n: MaxFileSize})
		ch <- res{buf.Bytes(), tftpErr(err)}
	}()
	select {
	case r := <-ch:
		return r.b, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("TFTP: %w", ctx.Err())
	}
}

func tftpErr(err error) error {
	if err == nil {
		return nil
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "not found") || strings.Contains(s, "code: 1") || strings.Contains(s, "no such file") {
		return ErrNotFound
	}
	return fmt.Errorf("TFTP: %v", err)
}

type limitWriter struct {
	w io.Writer
	n int
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, fmt.Errorf("file is larger than %d bytes", MaxFileSize)
	}
	l.n -= len(p)
	return l.w.Write(p)
}

// ---- FTP ----

func (f *Fetcher) ftp(ctx context.Context, u *url.URL) ([]byte, error) {
	c, err := ftp.Dial(hostDefault(u, "21"), ftp.DialWithContext(ctx), ftp.DialWithTimeout(f.timeout()))
	if err != nil {
		return nil, fmt.Errorf("FTP: %v", err)
	}
	defer c.Quit()
	user, pass := f.User, f.Password
	if u.User != nil {
		user = u.User.Username()
		if p, ok := u.User.Password(); ok {
			pass = p
		}
	}
	if user == "" {
		user, pass = "anonymous", "svst@"
	}
	if err := c.Login(user, pass); err != nil {
		return nil, fmt.Errorf("FTP login as %s: %v", user, err)
	}
	r, err := c.Retr(strings.TrimPrefix(path.Clean(u.Path), "/"))
	if err != nil {
		if strings.HasPrefix(err.Error(), "550") {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("FTP: %v", err)
	}
	defer r.Close()
	return readAll(r)
}
