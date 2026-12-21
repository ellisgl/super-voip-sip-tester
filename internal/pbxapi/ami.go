package pbxapi

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AMI command syntax (Command):
//
//	core show channels                    a CLI command (sent as Action: Command)
//	PJSIPShowEndpoint Endpoint=1001       an action with Key=Value fields ("quoted values" allowed)
//	Action: Originate\nChannel: ...       "Key: Value" lines
type amiClient struct {
	base
	conn    net.Conn
	wmu     sync.Mutex // one writer at a time on conn
	seq     atomic.Int64
	pmu     sync.Mutex // guards pending (the reader goroutine completes them)
	pending map[string]*amiPending
}

type amiPending struct {
	resp   *amiBlock
	events []Event
	list   bool
	done   chan struct{}
}

// amiBlock is one message: its fields in order (repeated keys kept) and its raw text.
type amiBlock struct {
	keys []string
	vals []string
	raw  string
}

func (b *amiBlock) get(k string) string {
	for i, kk := range b.keys {
		if strings.EqualFold(kk, k) {
			return b.vals[i]
		}
	}
	return ""
}

func (b *amiBlock) all(k string) []string {
	var out []string
	for i, kk := range b.keys {
		if strings.EqualFold(kk, k) {
			out = append(out, b.vals[i])
		}
	}
	return out
}

// fields joins repeated keys with newlines.
func (b *amiBlock) fields() map[string]string {
	m := make(map[string]string, len(b.keys))
	for i, k := range b.keys {
		if v, ok := m[k]; ok {
			m[k] = v + "\n" + b.vals[i]
		} else {
			m[k] = b.vals[i]
		}
	}
	return m
}

func readAMIBlock(r *bufio.Reader) (*amiBlock, error) {
	b := &amiBlock{}
	var raw strings.Builder
	for {
		line, err := readLine(r)
		if err != nil {
			return nil, err
		}
		if raw.Len()+len(line) > maxMessage {
			return nil, errTooLong
		}
		t := strings.TrimRight(line, "\r\n")
		if t == "" {
			if len(b.keys) == 0 {
				continue
			}
			b.raw = raw.String()
			return b, nil
		}
		raw.WriteString(t + "\n")
		k, v, ok := strings.Cut(t, ":")
		if !ok {
			k, v = "Output", t
		}
		b.keys = append(b.keys, strings.TrimSpace(k))
		b.vals = append(b.vals, strings.TrimSpace(v))
	}
}

func dialAMI(ctx context.Context, c Config) (*amiClient, error) {
	conn, err := dialTCP(ctx, c, c.TLS)
	if err != nil {
		return nil, err
	}
	a := &amiClient{base: newBase(), conn: conn, pending: map[string]*amiPending{}}
	r := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(c.timeout()))
	banner, err := r.ReadString('\n')
	if err != nil || !strings.Contains(banner, "Call Manager") {
		conn.Close()
		return nil, fmt.Errorf("not an AMI server (%q, %v)", strings.TrimSpace(banner), err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	go a.read(r)
	lctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	res, err := a.send(lctx, [][2]string{{"Action", "Login"}, {"Username", c.User}, {"Secret", c.Password}, {"Events", "on"}})
	if err != nil {
		a.Close()
		return nil, fmt.Errorf("AMI login: %w", err)
	}
	if !res.OK {
		a.Close()
		return nil, fmt.Errorf("AMI login: %s", res.Fields["Message"])
	}
	return a, nil
}

func (a *amiClient) Kind() Kind { return AMI }

func (a *amiClient) Close() error {
	err := a.conn.Close()
	a.finish(errClosed)
	return err
}

func (a *amiClient) read(r *bufio.Reader) {
	for {
		b, err := readAMIBlock(r)
		if err != nil {
			a.finish(err)
			a.pmu.Lock()
			for id, p := range a.pending {
				close(p.done)
				delete(a.pending, id)
			}
			a.pmu.Unlock()
			return
		}
		id := b.get("ActionID")
		a.pmu.Lock()
		p := a.pending[id]
		switch {
		case b.get("Response") != "" && p != nil:
			p.resp = b
			if strings.EqualFold(b.get("EventList"), "start") {
				p.list = true
			} else {
				close(p.done)
				delete(a.pending, id)
			}
			a.pmu.Unlock()
		case b.get("Event") != "" && p != nil && p.list:
			p.events = append(p.events, amiEvent(b))
			if strings.EqualFold(b.get("EventList"), "Complete") || strings.HasSuffix(b.get("Event"), "Complete") {
				close(p.done)
				delete(a.pending, id)
			}
			a.pmu.Unlock()
		default:
			a.pmu.Unlock()
			if b.get("Event") != "" {
				a.emit(amiEvent(b))
			}
		}
	}
}

func amiEvent(b *amiBlock) Event {
	return Event{Time: time.Now().UnixMicro(), Name: b.get("Event"), Fields: b.fields(), Raw: b.raw}
}

func (a *amiClient) send(ctx context.Context, fields [][2]string) (Response, error) {
	id := "svst-" + strconv.FormatInt(a.seq.Add(1), 10)
	p := &amiPending{done: make(chan struct{})}
	a.pmu.Lock()
	a.pending[id] = p
	a.pmu.Unlock()
	msg, err := amiWire(fields, id)
	if err != nil {
		a.pmu.Lock()
		delete(a.pending, id)
		a.pmu.Unlock()
		return Response{}, err
	}
	a.wmu.Lock()
	_ = a.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err = a.conn.Write([]byte(msg))
	a.wmu.Unlock()
	if err != nil {
		return Response{}, err
	}
	select {
	case <-p.done:
	case <-ctx.Done():
		a.pmu.Lock()
		delete(a.pending, id)
		a.pmu.Unlock()
		return Response{}, ctx.Err()
	}
	if p.resp == nil {
		return Response{}, errClosed
	}
	res := Response{OK: !strings.EqualFold(p.resp.get("Response"), "Error"), Fields: p.resp.fields(), Events: p.events}
	if out := p.resp.all("Output"); len(out) > 0 {
		res.Text = strings.Join(out, "\n")
	} else {
		var t strings.Builder
		t.WriteString(p.resp.raw)
		for _, e := range p.events {
			t.WriteString("\n" + e.Raw)
		}
		res.Text = strings.TrimRight(t.String(), "\n")
	}
	return res, nil
}

func (a *amiClient) Command(ctx context.Context, cmd string) (Response, error) {
	f, err := ParseAMI(cmd)
	if err != nil {
		return Response{}, err
	}
	return a.send(ctx, f)
}

// ParseAMI turns a console line into AMI fields (see amiClient for the syntax).
func ParseAMI(cmd string) ([][2]string, error) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return nil, fmt.Errorf("empty command")
	}
	first, _, _ := strings.Cut(cmd, "\n")
	if k, _, ok := strings.Cut(first, ":"); ok && !strings.ContainsAny(strings.TrimSpace(k), " \t=") {
		var out [][2]string
		for _, ln := range strings.Split(cmd, "\n") {
			ln = strings.TrimSpace(ln)
			if ln == "" {
				continue
			}
			k, v, ok := strings.Cut(ln, ":")
			if !ok {
				return nil, fmt.Errorf("%q: want Key: Value", ln)
			}
			out = append(out, [2]string{strings.TrimSpace(k), strings.TrimSpace(v)})
		}
		if amiAction(out) == "" {
			return nil, fmt.Errorf("no Action: line")
		}
		if n := countKey(out, "Action"); n > 1 {
			return nil, fmt.Errorf("%d Action: lines: one action at a time", n)
		}
		return out, nil
	}
	words := splitQuoted(cmd)
	if len(words) == 0 || words[0] == "" {
		return nil, fmt.Errorf("want an action name, Key: Value lines or a CLI command")
	}
	if r := words[0][0]; r >= 'A' && r <= 'Z' && !strings.Contains(words[0], "=") {
		out := [][2]string{{"Action", words[0]}}
		for _, w := range words[1:] {
			k, v, ok := strings.Cut(w, "=")
			if !ok {
				return nil, fmt.Errorf("%q: want Key=Value after the action name", w)
			}
			out = append(out, [2]string{k, v})
		}
		if n := countKey(out, "Action"); n > 1 {
			return nil, fmt.Errorf("%d Action fields: one action at a time", n)
		}
		return out, nil
	}
	return [][2]string{{"Action", "Command"}, {"Command", cmd}}, nil
}

// amiWire is the action as sent: "Key: Value" lines and our ActionID. A line break in a
// key or value would start another header (or another action), so it is refused.
func amiWire(fields [][2]string, id string) (string, error) {
	var msg strings.Builder
	for _, f := range fields {
		if strings.EqualFold(f[0], "ActionID") {
			continue
		}
		if f[0] == "" || strings.ContainsAny(f[0], ":\r\n") || strings.ContainsAny(f[1], "\r\n") {
			return "", fmt.Errorf("AMI field %q: no line breaks (and no colon in the name)", f[0])
		}
		fmt.Fprintf(&msg, "%s: %s\r\n", f[0], f[1])
	}
	fmt.Fprintf(&msg, "ActionID: %s\r\n\r\n", id)
	return msg.String(), nil
}

func countKey(f [][2]string, key string) int {
	n := 0
	for _, kv := range f {
		if strings.EqualFold(kv[0], key) {
			n++
		}
	}
	return n
}

func amiAction(f [][2]string) string {
	for _, kv := range f {
		if strings.EqualFold(kv[0], "Action") {
			return kv[1]
		}
	}
	return ""
}

// splitQuoted splits on spaces, keeping "quoted strings" (quotes removed) together.
func splitQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	quoted, have := false, false
	for _, r := range s {
		switch {
		case r == '"':
			quoted, have = !quoted, true
		case (r == ' ' || r == '\t') && !quoted:
			if have {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteRune(r)
			have = true
		}
	}
	if have {
		out = append(out, cur.String())
	}
	return out
}
