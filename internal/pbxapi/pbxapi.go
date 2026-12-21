// Package pbxapi talks to a PBX's control interface: Asterisk AMI and ARI, and the
// FreeSWITCH event socket (ESL). It is what the app's PBX console uses (PLAN.md Phase 7):
// send a command, read the answer, and watch the PBX's events.
package pbxapi

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Kind is the kind of interface.
type Kind string

const (
	AMI Kind = "ami" // Asterisk Manager Interface (TCP, default port 5038)
	ARI Kind = "ari" // Asterisk REST Interface (HTTP + WebSocket, default port 8088)
	ESL Kind = "esl" // FreeSWITCH event socket (TCP, default port 8021)
)

// Kinds lists the kinds in UI order.
var Kinds = []Kind{AMI, ARI, ESL}

// DefaultPort is the usual port of each kind.
func DefaultPort(k Kind) int {
	switch k {
	case AMI:
		return 5038
	case ARI:
		return 8088
	case ESL:
		return 8021
	}
	return 0
}

// Config says how to connect.
type Config struct {
	Kind     Kind
	Host     string
	Port     int // 0: the kind's default
	User     string
	Password string
	TLS      bool   // AMI over TLS, ARI over HTTPS/WSS (ESL has no TLS)
	CAFile   string // extra CA (PEM) for TLS
	Insecure bool   // skip certificate checks
	App      string // ARI: the Stasis application to register (default "svst")
	Timeout  time.Duration
}

func (c Config) addr() string {
	p := c.Port
	if p == 0 {
		p = DefaultPort(c.Kind)
	}
	return net.JoinHostPort(c.Host, strconv.Itoa(p))
}

func (c Config) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 10 * time.Second
}

func (c Config) tlsConfig() (*tls.Config, error) {
	tc := &tls.Config{ServerName: c.Host, InsecureSkipVerify: c.Insecure, MinVersion: tls.VersionTLS12} //nolint:gosec // user's choice
	if c.CAFile != "" {
		pem, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s: no certificates", c.CAFile)
		}
		tc.RootCAs = pool
	}
	return tc, nil
}

// Event is one PBX event.
type Event struct {
	Time   int64             `json:"time"` // unix microseconds, when received
	Name   string            `json:"name"` // AMI Event, ESL Event-Name (or the CUSTOM subclass), ARI type
	Fields map[string]string `json:"fields"`
	Raw    string            `json:"raw"` // as received (ARI: JSON)
}

// Field returns a field, case-insensitively.
func (e Event) Field(k string) string {
	if v, ok := e.Fields[k]; ok {
		return v
	}
	for fk, v := range e.Fields {
		if strings.EqualFold(fk, k) {
			return v
		}
	}
	return ""
}

// Response is the answer to a command.
type Response struct {
	OK     bool              `json:"ok"`
	Text   string            `json:"text"`   // the readable answer (CLI output, API result, JSON)
	Fields map[string]string `json:"fields"` // AMI: the response's own fields
	Events []Event           `json:"events"` // AMI list actions: the events that came with it
	Status int               `json:"status"` // ARI: the HTTP status
}

// Client is a connected interface.
type Client interface {
	Kind() Kind
	// Command sends one command (see each kind's syntax) and waits for its answer.
	Command(ctx context.Context, cmd string) (Response, error)
	// Events delivers the PBX's events until the client closes. Events that don't fit
	// in its buffer are dropped and counted.
	Events() <-chan Event
	Dropped() int64
	// Done is closed when the connection ends; Err says why.
	Done() <-chan struct{}
	Err() error
	Close() error
}

// Dial connects and logs in.
func Dial(ctx context.Context, c Config) (Client, error) {
	if c.Host == "" {
		return nil, errors.New("no host")
	}
	switch c.Kind {
	case AMI:
		return dialAMI(ctx, c)
	case ESL:
		return dialESL(ctx, c)
	case ARI:
		return dialARI(ctx, c)
	}
	return nil, fmt.Errorf("unknown kind %q", c.Kind)
}

// eventBuf is the events channel's size.
const eventBuf = 2048

// base has what every client shares: the events channel and the end of the connection.
type base struct {
	events  chan Event
	dropped atomic.Int64
	done    chan struct{}
	once    sync.Once
	mu      sync.RWMutex // emit holds it for reading, finish for writing
	closed  bool
	err     error
}

func newBase() base { return base{events: make(chan Event, eventBuf), done: make(chan struct{})} }

func (b *base) Events() <-chan Event  { return b.events }
func (b *base) Dropped() int64        { return b.dropped.Load() }
func (b *base) Done() <-chan struct{} { return b.done }

func (b *base) Err() error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.err
}

func (b *base) emit(e Event) {
	if e.Time == 0 {
		e.Time = time.Now().UnixMicro()
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	select {
	case b.events <- e:
	default:
		b.dropped.Add(1)
	}
}

// finish ends the connection once: records why and closes done and events.
func (b *base) finish(err error) {
	b.once.Do(func() {
		b.mu.Lock()
		b.err, b.closed = err, true
		close(b.done)
		close(b.events)
		b.mu.Unlock()
	})
}

var errClosed = errors.New("connection closed")

func dialTCP(ctx context.Context, c Config, useTLS bool) (net.Conn, error) {
	d := net.Dialer{Timeout: c.timeout()}
	if !useTLS {
		return d.DialContext(ctx, "tcp", c.addr())
	}
	tc, err := c.tlsConfig()
	if err != nil {
		return nil, err
	}
	td := tls.Dialer{NetDialer: &d, Config: tc}
	return td.DialContext(ctx, "tcp", c.addr())
}

// Limits on what a PBX may send us in one piece: past them the connection is dropped
// rather than the memory taken.
const (
	maxLine    = 1 << 20  // one header line
	maxMessage = 16 << 20 // one AMI block, ESL header block or ESL body
)

var errTooLong = errors.New("message too long")

// readLine reads one line (with its "\n") of at most maxLine bytes.
func readLine(r *bufio.Reader) (string, error) {
	var buf []byte
	for {
		b, err := r.ReadSlice('\n')
		if len(buf)+len(b) > maxLine {
			return "", errTooLong
		}
		buf = append(buf, b...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return string(buf), err
	}
}
