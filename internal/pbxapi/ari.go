package pbxapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// ARI command syntax (Command):
//
//	GET /channels                                  a request (the method defaults to GET)
//	/asterisk/info                                 GET
//	POST /channels endpoint=Local/9196@lab app=x   Key=Value pairs become query parameters
//	DELETE /channels/<id>
type ariClient struct {
	base
	cfg  Config
	http *http.Client
	root string // http(s)://host:port/ari
	ws   net.Conn
	last atomic.Int64 // when the last event arrived (unix ns)
}

func dialARI(ctx context.Context, c Config) (*ariClient, error) {
	if c.App == "" {
		c.App = "svst"
	}
	scheme, wsScheme := "http", "ws"
	tr := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: c.timeout()}).DialContext}
	var dialer ws.Dialer
	if c.TLS {
		scheme, wsScheme = "https", "wss"
		tc, err := c.tlsConfig()
		if err != nil {
			return nil, err
		}
		tr.TLSClientConfig = tc
		dialer.TLSConfig = tc
	}
	a := &ariClient{base: newBase(), cfg: c, http: &http.Client{Transport: tr, Timeout: c.timeout()}, root: scheme + "://" + c.addr() + "/ari"}
	// Check the login first: a WebSocket handshake failure says less.
	res, err := a.request(ctx, http.MethodGet, "/asterisk/ping", nil)
	if err != nil {
		return nil, err
	}
	if !res.OK {
		return nil, fmt.Errorf("ARI: HTTP %d: %s", res.Status, res.Text)
	}
	q := url.Values{"app": {c.App}, "subscribeAll": {"true"}}
	dialer.Timeout = c.timeout()
	dialer.Header = ws.HandshakeHeaderHTTP(http.Header{"Authorization": {a.auth()}})
	conn, br, _, err := dialer.Dial(ctx, wsScheme+"://"+c.addr()+"/ari/events?"+q.Encode())
	if err != nil {
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return nil, fmt.Errorf("ARI events: no answer for Stasis app %q, though ARI answers: Asterisk may have left the app stuck after an earlier connection (restart Asterisk, or use another app name): %w", c.App, err)
		}
		return nil, fmt.Errorf("ARI events: %w", err)
	}
	if br != nil { // frames that came with the handshake: read them first
		conn = bufferedConn{Conn: conn, r: io.MultiReader(br, conn)}
	}
	a.ws = conn
	go a.read()
	return a, nil
}

// bufferedConn reads what the WebSocket handshake buffered before the connection.
type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (a *ariClient) Kind() Kind { return ARI }

func (a *ariClient) auth() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(a.cfg.User+":"+a.cfg.Password))
}

// Close waits for a quiet moment, says goodbye with a WebSocket close frame and waits
// (up to a second) for the server's, reading what is still on the way. Closing while
// Asterisk (seen on 24.0) is still writing events, or dropping the connection with
// unread events (a reset), can leave its Stasis app stuck: every later connection to
// that app hangs until Asterisk restarts.
func (a *ariClient) Close() error {
	var err error
	if a.ws != nil {
		// Asterisk races with itself when events are still being written as the socket
		// closes (two writers fail, the app is never deactivated): close in a quiet moment.
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			if time.Since(time.Unix(0, a.last.Load())) >= 300*time.Millisecond {
				break
			}
			select {
			case <-a.Done():
			case <-time.After(50 * time.Millisecond):
			}
		}
		_ = a.ws.SetWriteDeadline(time.Now().Add(time.Second))
		if werr := wsutil.WriteClientMessage(a.ws, ws.OpClose, ws.NewCloseFrameBody(ws.StatusNormalClosure, "")); werr == nil {
			select {
			case <-a.Done(): // the reader saw the server's close (or EOF)
			case <-time.After(time.Second):
			}
		}
		err = a.ws.Close()
	}
	a.finish(errClosed)
	return err
}

func (a *ariClient) read() {
	for {
		b, err := wsutil.ReadServerText(a.ws)
		if err != nil {
			var closed wsutil.ClosedError
			if errors.As(err, &closed) {
				err = errClosed
			}
			a.finish(err)
			return
		}
		a.last.Store(time.Now().UnixNano())
		a.emit(parseARIEvent(b))
	}
}

// parseARIEvent flattens an ARI event's JSON into dotted fields (channel.id, ...).
func parseARIEvent(b []byte) Event {
	ev := Event{Time: time.Now().UnixMicro(), Fields: map[string]string{}, Raw: string(b)}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		ev.Name = "invalid"
		return ev
	}
	flatten("", m, ev.Fields)
	ev.Name = ev.Fields["type"]
	return ev
}

func flatten(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, vv := range x {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			flatten(p, vv, out)
		}
	case []any:
		var parts []string
		for _, vv := range x {
			if s, ok := vv.(string); ok {
				parts = append(parts, s)
			} else {
				b, _ := json.Marshal(vv)
				parts = append(parts, string(b))
			}
		}
		out[prefix] = strings.Join(parts, ",")
	case nil:
		out[prefix] = ""
	case string:
		out[prefix] = x
	default:
		b, _ := json.Marshal(x)
		out[prefix] = string(b)
	}
}

// ParseARI splits a console line into method, path and query.
func ParseARI(cmd string) (method, path string, q url.Values, err error) {
	words := splitQuoted(strings.TrimSpace(cmd))
	if len(words) == 0 {
		return "", "", nil, fmt.Errorf("empty command")
	}
	method = http.MethodGet
	if !strings.HasPrefix(words[0], "/") {
		method = strings.ToUpper(words[0])
		words = words[1:]
		switch method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete:
		default:
			return "", "", nil, fmt.Errorf("%q: want GET, POST, PUT or DELETE", method)
		}
	}
	if len(words) == 0 || !strings.HasPrefix(words[0], "/") {
		return "", "", nil, fmt.Errorf("want a path such as /channels")
	}
	path, rawq, _ := strings.Cut(words[0], "?")
	q, err = url.ParseQuery(rawq)
	if err != nil {
		return "", "", nil, err
	}
	for _, w := range words[1:] {
		k, v, ok := strings.Cut(w, "=")
		if !ok {
			return "", "", nil, fmt.Errorf("%q: want key=value", w)
		}
		q.Add(k, v)
	}
	return method, path, q, nil
}

func (a *ariClient) Command(ctx context.Context, cmd string) (Response, error) {
	m, p, q, err := ParseARI(cmd)
	if err != nil {
		return Response{}, err
	}
	return a.request(ctx, m, p, q)
}

func (a *ariClient) request(ctx context.Context, method, path string, q url.Values) (Response, error) {
	u := a.root + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("Authorization", a.auth())
	resp, err := a.http.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return Response{}, err
	}
	text := string(b)
	var pretty bytes.Buffer
	if json.Indent(&pretty, b, "", "  ") == nil {
		text = pretty.String()
	}
	if text == "" {
		text = resp.Status
	}
	return Response{OK: resp.StatusCode/100 == 2, Status: resp.StatusCode, Text: text}, nil
}

func (a *ariClient) getJSON(ctx context.Context, path string, v any) error {
	res, err := a.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("GET %s: HTTP %d", path, res.Status)
	}
	return json.Unmarshal([]byte(res.Text), v)
}

// ARI views (the console shows these instead of raw requests).

// ARIChannel is a channel as ARI's /channels lists it.
type ARIChannel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	Caller    string `json:"caller"`
	Connected string `json:"connected"`
	Dialplan  string `json:"dialplan"` // context,exten,priority
	Created   string `json:"created"`
}

// ARIBridge is a bridge as ARI's /bridges lists it.
type ARIBridge struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Technology string   `json:"technology"`
	Channels   []string `json:"channels"`
}

// ARIEndpoint is an endpoint as ARI's /endpoints lists it.
type ARIEndpoint struct {
	Technology string   `json:"technology"`
	Resource   string   `json:"resource"`
	State      string   `json:"state"`
	Channels   []string `json:"channels"`
}

// ARIViews is the ARI console's overview: channels, bridges and endpoints.
type ARIViews struct {
	Channels  []ARIChannel  `json:"channels"`
	Bridges   []ARIBridge   `json:"bridges"`
	Endpoints []ARIEndpoint `json:"endpoints"`
}

// ARIViewer is implemented by ARI clients.
type ARIViewer interface {
	Views(ctx context.Context) (ARIViews, error)
}

func (a *ariClient) Views(ctx context.Context) (ARIViews, error) {
	var v ARIViews
	var chans []struct {
		ID, Name, State, Creationtime string
		Caller, Connected             struct{ Name, Number string }
		Dialplan                      struct {
			Context, Exten string
			Priority       int
		}
	}
	if err := a.getJSON(ctx, "/channels", &chans); err != nil {
		return v, err
	}
	party := func(p struct{ Name, Number string }) string {
		switch {
		case p.Name != "" && p.Number != "":
			return fmt.Sprintf("%s <%s>", p.Name, p.Number)
		case p.Number != "":
			return p.Number
		}
		return p.Name
	}
	for _, c := range chans {
		v.Channels = append(v.Channels, ARIChannel{ID: c.ID, Name: c.Name, State: c.State, Caller: party(c.Caller), Connected: party(c.Connected),
			Dialplan: fmt.Sprintf("%s,%s,%d", c.Dialplan.Context, c.Dialplan.Exten, c.Dialplan.Priority), Created: c.Creationtime})
	}
	var br []struct {
		ID, Name, Technology string
		BridgeType           string `json:"bridge_type"`
		Channels             []string
	}
	if err := a.getJSON(ctx, "/bridges", &br); err != nil {
		return v, err
	}
	for _, b := range br {
		v.Bridges = append(v.Bridges, ARIBridge{ID: b.ID, Name: b.Name, Type: b.BridgeType, Technology: b.Technology, Channels: b.Channels})
	}
	var eps []struct {
		Technology, Resource, State string
		ChannelIDs                  []string `json:"channel_ids"`
	}
	if err := a.getJSON(ctx, "/endpoints", &eps); err != nil {
		return v, err
	}
	for _, e := range eps {
		v.Endpoints = append(v.Endpoints, ARIEndpoint{Technology: e.Technology, Resource: e.Resource, State: e.State, Channels: e.ChannelIDs})
	}
	sort.Slice(v.Channels, func(i, j int) bool { return v.Channels[i].Created < v.Channels[j].Created })
	sort.Slice(v.Endpoints, func(i, j int) bool {
		if v.Endpoints[i].Technology != v.Endpoints[j].Technology {
			return v.Endpoints[i].Technology < v.Endpoints[j].Technology
		}
		return v.Endpoints[i].Resource < v.Endpoints[j].Resource
	})
	return v, nil
}
