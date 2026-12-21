// Package siplog captures every SIP message each phone sends and receives.
//
// sipgo has one process-wide tracer and does not say which user agent a message
// belongs to, so the Router attributes messages itself: first by the local address
// (learned per connection), otherwise by the user part of our side of the message
// (From on requests we send and responses we receive, To otherwise).
// TCP and TLS arrive as raw stream chunks and are reassembled into messages here.
package siplog

import (
	"bytes"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
)

// Message is one captured SIP message.
type Message struct {
	Seq       int64  `json:"seq"`
	Time      int64  `json:"time"` // unix microseconds
	Dir       string `json:"dir"`  // out | in
	Transport string `json:"transport"`
	Local     string `json:"local"`
	Remote    string `json:"remote"`
	Summary   string `json:"summary"` // "INVITE sip:1002@host" or "200 OK"
	Method    string `json:"method"`  // request method, or the CSeq method of a response
	Status    int    `json:"status"`  // 0 for requests
	CallID    string `json:"callId"`
	Raw       string `json:"raw"`
}

// Log is a bounded, ordered message store for one phone.
type Log struct {
	mu   sync.Mutex // guards msgs and seq
	msgs []Message
	max  int
	seq  int64
}

// NewLog makes a log that keeps the last max messages.
func NewLog(max int) *Log { return &Log{max: max} }

func (l *Log) add(m Message) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	m.Seq = l.seq
	l.msgs = append(l.msgs, m)
	if over := len(l.msgs) - l.max; over > 0 {
		l.msgs = append(l.msgs[:0:0], l.msgs[over:]...)
	}
}

// Since returns messages with Seq > seq, optionally only one Call-ID.
func (l *Log) Since(seq int64, callID string) []Message {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Message{}
	for _, m := range l.msgs {
		if m.Seq > seq && (callID == "" || m.CallID == callID) {
			out = append(out, m)
		}
	}
	return out
}

// Clear empties the log (sequence numbers keep counting).
func (l *Log) Clear() {
	l.mu.Lock()
	l.msgs = nil
	l.mu.Unlock()
}

type sink struct {
	id        string
	user      string
	transport string
	log       *Log
}

// Router receives sipgo's trace callbacks and files messages into phone logs.
type Router struct {
	mu      sync.Mutex // guards sinks, byAddr and streams (sipgo traces from many goroutines)
	sinks   map[string]*sink
	byAddr  map[string]string // local address -> phone ID
	streams map[streamKey]*bytes.Buffer
	now     func() time.Time
}

type streamKey struct{ dir, local, remote string }

var (
	installOnce sync.Once
	global      *Router
)

// Install makes a Router sipgo's tracer (once per process) and returns it.
func Install() *Router {
	installOnce.Do(func() {
		global = NewRouter()
		sip.SIPDebug = true
		sip.SIPDebugTracer(global)
	})
	return global
}

// NewRouter makes a Router; the app uses the one Install sets as sipgo's tracer.
func NewRouter() *Router {
	return &Router{sinks: map[string]*sink{}, byAddr: map[string]string{}, streams: map[streamKey]*bytes.Buffer{}, now: time.Now}
}

// Register files messages for a phone whose SIP user is user into log. transport is
// the label shown (sipgo reports TLS as TCP and WSS as WS).
func (r *Router) Register(id, user, transport string, log *Log) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forgetLocked(id)
	r.sinks[id] = &sink{id: id, user: user, transport: transport, log: log}
}

// Unregister stops filing messages for a phone.
func (r *Router) Unregister(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.forgetLocked(id)
	delete(r.sinks, id)
}

func (r *Router) forgetLocked(id string) {
	for a, p := range r.byAddr {
		if p == id {
			delete(r.byAddr, a)
		}
	}
}

// SIPTraceRead is sipgo's tracer hook for received data.
func (r *Router) SIPTraceRead(transport, laddr, raddr string, msg []byte) {
	r.trace("in", transport, laddr, raddr, msg)
}

// SIPTraceWrite is sipgo's tracer hook for sent data.
func (r *Router) SIPTraceWrite(transport, laddr, raddr string, msg []byte) {
	r.trace("out", transport, laddr, raddr, msg)
}

func (r *Router) trace(dir, transport, laddr, raddr string, data []byte) {
	t := r.now()
	r.mu.Lock()
	var msgs [][]byte
	if transport == "TCP" { // TCP and TLS: a byte stream, reassemble
		k := streamKey{dir, laddr, raddr}
		buf := r.streams[k]
		if buf == nil {
			buf = &bytes.Buffer{}
			r.streams[k] = buf
		}
		buf.Write(data)
		msgs = frame(buf)
		if buf.Len() == 0 {
			delete(r.streams, k)
		}
	} else if m := bytes.TrimLeft(data, "\r\n"); len(m) > 0 {
		msgs = [][]byte{append([]byte(nil), m...)}
	}
	type delivery struct {
		log *Log
		m   Message
	}
	var out []delivery
	for _, raw := range msgs {
		m := parse(raw)
		m.Time, m.Dir, m.Local, m.Remote, m.Transport = t.UnixMicro(), dir, laddr, raddr, transport
		for _, s := range r.attributeLocked(laddr, m, raw) {
			mm := m
			if s.transport != "" {
				mm.Transport = s.transport
			}
			out = append(out, delivery{s.log, mm})
		}
	}
	r.mu.Unlock()
	for _, d := range out {
		d.log.add(d.m)
	}
}

func (r *Router) attributeLocked(laddr string, m Message, raw []byte) []*sink {
	if id, ok := r.byAddr[laddr]; ok {
		if s := r.sinks[id]; s != nil {
			return []*sink{s}
		}
	}
	// Our side of the message: From on requests we send and responses we receive.
	hdr := "to"
	if (m.Status == 0) == (m.Dir == "out") {
		hdr = "from"
	}
	user := uriUser(header(raw, hdr))
	if user == "" {
		return nil
	}
	var match []*sink
	for _, s := range r.sinks {
		if s.user == user {
			match = append(match, s)
		}
	}
	if len(match) == 1 {
		r.byAddr[laddr] = match[0].id
	}
	return match
}

// maxStreamMessage bounds one message reassembled from a TCP/TLS stream. A peer that
// declares a longer body, or never ends its headers, would otherwise grow the buffer
// without limit: the log keeps what it has (cut short) and starts over.
const maxStreamMessage = 1 << 20

// frame removes complete messages from a stream buffer (keep-alive CRLFs are dropped).
func frame(buf *bytes.Buffer) [][]byte {
	var out [][]byte
	for {
		b := buf.Bytes()
		trimmed := bytes.TrimLeft(b, "\r\n")
		buf.Next(len(b) - len(trimmed))
		end := bytes.Index(trimmed, []byte("\r\n\r\n"))
		if end < 0 {
			if len(trimmed) > maxStreamMessage {
				out = append(out, append([]byte(nil), trimmed[:maxStreamMessage]...))
				buf.Reset()
			}
			return out
		}
		cl := contentLength(trimmed[:end+2])
		if cl > maxStreamMessage {
			out = append(out, append([]byte(nil), trimmed[:min(len(trimmed), maxStreamMessage)]...))
			buf.Reset()
			return out
		}
		n := end + 4 + cl
		if len(trimmed) < n {
			return out
		}
		out = append(out, append([]byte(nil), trimmed[:n]...))
		buf.Next(n)
	}
}

func contentLength(head []byte) int {
	v := header(head, "content-length")
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil && n == 0 {
		return 0
	}
	return max(n, 0) // out of range: Atoi gives the largest int, which frame refuses
}

var compact = map[string]string{"i": "call-id", "f": "from", "t": "to", "l": "content-length", "m": "contact"}

// header returns the first value of a header (long or compact name), "" if absent.
func header(raw []byte, name string) string {
	head, _, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
	lines := strings.Split(string(head), "\r\n")
	for _, l := range lines[1:] {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		if long, ok := compact[k]; ok {
			k = long
		}
		if k == name {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// uriUser extracts the user part from a From/To value such as `"A" <sip:1001@host>;tag=x`.
func uriUser(v string) string {
	i := strings.Index(v, "sip:")
	if j := strings.Index(v, "sips:"); j >= 0 && (i < 0 || j < i) {
		i = j + 1
	}
	if i < 0 {
		return ""
	}
	rest := v[i+4:]
	at := strings.IndexByte(rest, '@')
	if at < 0 {
		return ""
	}
	return rest[:at]
}

func parse(raw []byte) Message {
	m := Message{Raw: string(raw), CallID: header(raw, "call-id")}
	first, _, _ := strings.Cut(m.Raw, "\r\n")
	if rest, ok := strings.CutPrefix(first, "SIP/2.0 "); ok {
		code, reason, _ := strings.Cut(rest, " ")
		m.Status, _ = strconv.Atoi(code)
		m.Summary = strings.TrimSpace(code + " " + reason)
		if f := strings.Fields(header(raw, "cseq")); len(f) == 2 {
			m.Method = f[1]
		}
	} else {
		f := strings.Fields(first)
		if len(f) >= 2 {
			m.Method, m.Summary = f[0], f[0]+" "+f[1]
		} else {
			m.Summary = first
		}
	}
	return m
}
