package pbxapi

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ESL command syntax (Command):
//
//	sofia status              an API command (sent as "api sofia status")
//	/event plain CHANNEL_ANSWER   a raw event-socket command (after the "/")
type eslClient struct {
	base
	conn    net.Conn
	cmdMu   sync.Mutex // one command at a time: replies come back in order
	wmu     sync.Mutex // one writer at a time on conn
	replies chan eslMsg
}

type eslMsg struct {
	headers map[string]string
	body    string
}

func readESLMsg(r *bufio.Reader) (eslMsg, error) {
	m := eslMsg{headers: map[string]string{}}
	size := 0
	for {
		line, err := readLine(r)
		if err != nil {
			return m, err
		}
		if size += len(line); size > maxMessage {
			return m, errTooLong
		}
		t := strings.TrimRight(line, "\r\n")
		if t == "" {
			if len(m.headers) == 0 {
				continue
			}
			break
		}
		k, v, _ := strings.Cut(t, ":")
		m.headers[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if n, err := strconv.Atoi(m.headers["Content-Length"]); err == nil && n > 0 {
		if n > maxMessage {
			return m, errTooLong
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return m, err
		}
		m.body = string(b)
	}
	return m, nil
}

func dialESL(ctx context.Context, c Config) (*eslClient, error) {
	if c.TLS {
		return nil, fmt.Errorf("the event socket has no TLS")
	}
	conn, err := dialTCP(ctx, c, false)
	if err != nil {
		return nil, err
	}
	e := &eslClient{base: newBase(), conn: conn, replies: make(chan eslMsg, 4)}
	r := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(c.timeout()))
	m, err := readESLMsg(r)
	if err != nil || m.headers["Content-Type"] != "auth/request" {
		conn.Close()
		if err == nil {
			err = fmt.Errorf("unexpected %q: %s", m.headers["Content-Type"], strings.TrimSpace(m.body))
		}
		return nil, fmt.Errorf("not an event socket: %w", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	go e.read(r)
	lctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	res, err := e.raw(lctx, "auth "+c.Password)
	if err != nil {
		e.Close()
		return nil, fmt.Errorf("ESL auth: %w", err)
	}
	if !res.OK {
		e.Close()
		return nil, fmt.Errorf("ESL auth: %s", res.Text)
	}
	if res, err := e.raw(lctx, "event plain ALL"); err != nil || !res.OK {
		e.Close()
		return nil, fmt.Errorf("ESL events: %v %s", err, res.Text)
	}
	return e, nil
}

func (e *eslClient) Kind() Kind { return ESL }

func (e *eslClient) Close() error {
	err := e.conn.Close()
	e.finish(errClosed)
	return err
}

func (e *eslClient) read(r *bufio.Reader) {
	for {
		m, err := readESLMsg(r)
		if err != nil {
			e.finish(err)
			close(e.replies)
			return
		}
		switch m.headers["Content-Type"] {
		case "command/reply", "api/response":
			e.replies <- m
		case "text/event-plain":
			e.emit(parseESLEvent(m.body))
		case "text/disconnect-notice", "text/rude-rejection":
			e.finish(fmt.Errorf("disconnected: %s", strings.TrimSpace(m.body)))
			e.conn.Close()
		}
	}
}

// parseESLEvent reads a text/event-plain body: url-encoded headers, then maybe a body.
func parseESLEvent(body string) Event {
	ev := Event{Time: time.Now().UnixMicro(), Fields: map[string]string{}, Raw: body}
	head, rest, _ := strings.Cut(body, "\n\n")
	for _, ln := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(strings.TrimRight(ln, "\r"), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if d, err := url.PathUnescape(v); err == nil {
			v = d
		}
		ev.Fields[strings.TrimSpace(k)] = v
	}
	if rest != "" {
		ev.Fields["_body"] = rest
	}
	ev.Name = ev.Fields["Event-Name"]
	if ev.Name == "CUSTOM" && ev.Fields["Event-Subclass"] != "" {
		ev.Name = ev.Fields["Event-Subclass"]
	}
	return ev
}

// raw sends one event-socket command and waits for its reply.
func (e *eslClient) raw(ctx context.Context, cmd string) (Response, error) {
	e.cmdMu.Lock()
	defer e.cmdMu.Unlock()
	e.wmu.Lock()
	_ = e.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := e.conn.Write([]byte(strings.TrimRight(cmd, "\n") + "\n\n"))
	e.wmu.Unlock()
	if err != nil {
		return Response{}, err
	}
	select {
	case m, ok := <-e.replies:
		if !ok {
			return Response{}, errClosed
		}
		if m.headers["Content-Type"] == "api/response" {
			t := strings.TrimRight(m.body, "\n")
			return Response{OK: !strings.HasPrefix(t, "-ERR") && !strings.HasPrefix(t, "-USAGE"), Text: t, Fields: m.headers}, nil
		}
		t := m.headers["Reply-Text"]
		return Response{OK: strings.HasPrefix(t, "+OK"), Text: t, Fields: m.headers}, nil
	case <-ctx.Done():
		// The reply may still come and would answer the next command: drop the connection.
		e.Close()
		return Response{}, ctx.Err()
	}
}

func (e *eslClient) Command(ctx context.Context, cmd string) (Response, error) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return Response{}, fmt.Errorf("empty command")
	}
	w, err := eslWire(cmd)
	if err != nil {
		return Response{}, err
	}
	return e.raw(ctx, w)
}

// eslWire is a console command as sent, without the final blank line: "api <cmd>", or
// a raw command (given with a leading /). A blank line ends a command, so one inside
// would send a second: refused, like a line break in an API command.
func eslWire(cmd string) (string, error) {
	cmd = strings.TrimSpace(cmd)
	if strings.ContainsRune(cmd, '\r') {
		return "", fmt.Errorf("no carriage returns in event-socket commands")
	}
	if raw, ok := strings.CutPrefix(cmd, "/"); ok {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.Contains(raw, "\n\n") {
			return "", fmt.Errorf("a raw command is one block of lines, without blank lines")
		}
		for ln := range strings.SplitSeq(raw, "\n") {
			if strings.TrimSpace(ln) == "" {
				return "", fmt.Errorf("a raw command is one block of lines, without blank lines")
			}
		}
		return raw, nil
	}
	if cmd == "" {
		return "", fmt.Errorf("empty command")
	}
	if strings.Contains(cmd, "\n") {
		return "", fmt.Errorf("an API command is one line (raw commands start with /)")
	}
	return "api " + cmd, nil
}
