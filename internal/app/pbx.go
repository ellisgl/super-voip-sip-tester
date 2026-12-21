package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/pbxapi"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
)

// The PBX console (Phase 7): connections to AMI, ARI and the event socket, their events
// for the UI, and commands (read-only unless the connection allows changes).

// EventPBX carries a PBXUpdate: a connection's state and its new events.
const EventPBX = "pbx"

// pbxKeep is how many events each connection keeps for the console.
const pbxKeep = 3000

// PBXConnView is a PBX console connection as the UI lists it.
type PBXConnView struct {
	Conn        config.PBXConn `json:"conn"`
	HasPassword bool           `json:"hasPassword"`
	Connected   bool           `json:"connected"`
	Error       string         `json:"error"`
	Warning     string         `json:"warning,omitempty"` // security: no TLS, certificate not checked
}

// PBXEvent is one event from a PBX connection, with the phones it concerns (by Call-ID
// or channel name).
type PBXEvent struct {
	Seq    int64             `json:"seq"`
	Time   int64             `json:"time"` // unix microseconds
	Name   string            `json:"name"`
	Fields map[string]string `json:"fields"`
	Raw    string            `json:"raw"`
	Phones []string          `json:"phones"` // slot IDs of our phones this event is about
}

// PBXUpdate is the "pbx" event: a connection's state and its new events (batched every
// 200 ms).
type PBXUpdate struct {
	ID        string     `json:"id"`
	Connected bool       `json:"connected"`
	Error     string     `json:"error"`
	Dropped   int64      `json:"dropped"`
	Events    []PBXEvent `json:"events"`
}

type pbxSession struct {
	conn   config.PBXConn
	client pbxapi.Client
	mu     sync.Mutex // guards events, seq and queued (reader goroutine vs. UI calls)
	events []PBXEvent
	seq    int64
	queued []PBXEvent
}

type pbxState struct {
	mu       sync.Mutex // guards the maps below
	sessions map[string]*pbxSession
	errors   map[string]string // last connect error of connections that aren't connected
	allow    map[string]bool   // lab presets whose console switch allows changes
}

func (m *Manager) pbxs() *pbxState {
	m.pbxOnce.Do(func() {
		m.pbx = &pbxState{sessions: map[string]*pbxSession{}, errors: map[string]string{}, allow: map[string]bool{}}
	})
	return m.pbx
}

// labHost is where the lab presets point: the lab Asterisk UDP profile's server.
func (m *Manager) labHost() string {
	if p, ok := m.store.Profile("lab-ast-udp"); ok && p.Server != "" {
		return p.Server
	}
	return "127.0.0.1"
}

// pbxWarning says what a connection exposes: the password and commands in the clear
// (a remote host without TLS) or to anyone in between (TLS without verification).
func pbxWarning(c config.PBXConn) string {
	if ip := net.ParseIP(c.Host); c.Host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return ""
	}
	switch {
	case c.Kind == config.PBXESL:
		return "The event socket has no TLS: the password and commands cross the network in the clear. Use a trusted network or an SSH tunnel."
	case !c.TLS:
		return "No TLS: the password and commands cross the network in the clear."
	case c.Insecure:
		return "The certificate is not verified: anyone in between can read the password."
	}
	return ""
}

// pbxConn finds a connection (saved or preset) and its password.
func (m *Manager) pbxConn(id string) (config.PBXConn, string, error) {
	presets, pws := config.LabPBXConns(m.labHost())
	for _, c := range presets {
		if c.ID == id {
			st := m.pbxs()
			st.mu.Lock()
			c.AllowChanges = st.allow[id]
			st.mu.Unlock()
			return c, pws[id], nil
		}
	}
	for _, c := range m.store.PBXConns() {
		if c.ID == id {
			pw, _ := m.store.Secrets().Get(config.PBXSecretID(id))
			return c, pw, nil
		}
	}
	return config.PBXConn{}, "", fmt.Errorf("no PBX connection %q", id)
}

// PBXConnections lists the lab presets, then the saved connections, with their state.
func (m *Manager) PBXConnections() []PBXConnView {
	presets, _ := config.LabPBXConns(m.labHost())
	st := m.pbxs()
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []PBXConnView
	for _, c := range append(presets, m.store.PBXConns()...) {
		if c.Preset {
			c.AllowChanges = st.allow[c.ID]
		}
		v := PBXConnView{Conn: c, HasPassword: c.Preset, Error: st.errors[c.ID], Warning: pbxWarning(c)}
		if !c.Preset {
			pw, err := m.store.Secrets().Get(config.PBXSecretID(c.ID))
			v.HasPassword = err == nil && pw != ""
		}
		if s := st.sessions[c.ID]; s != nil {
			v.Connected = true
		}
		out = append(out, v)
	}
	return nonNil(out)
}

// SavePBX saves a connection (a preset is saved as a new copy). A nil password keeps the
// stored one; "" deletes it.
func (m *Manager) SavePBX(c config.PBXConn, password *string) (config.PBXConn, error) {
	c, err := m.store.SavePBX(c, password)
	if err == nil {
		m.configChanged()
	}
	return c, err
}

// DeletePBX removes a saved PBX connection and its password, disconnecting it first.
func (m *Manager) DeletePBX(id string) error {
	m.PBXDisconnect(id)
	err := m.store.DeletePBX(id)
	m.configChanged()
	return err
}

// PBXSetAllowChanges is the console's read-only switch: kept in memory for a lab preset,
// saved for the user's own connections. It applies to an open session at once.
func (m *Manager) PBXSetAllowChanges(id string, on bool) error {
	c, _, err := m.pbxConn(id)
	if err != nil {
		return err
	}
	st := m.pbxs()
	if c.Preset {
		st.mu.Lock()
		st.allow[id] = on
		st.mu.Unlock()
	} else {
		c.AllowChanges = on
		if _, err := m.store.SavePBX(c, nil); err != nil {
			return err
		}
	}
	st.mu.Lock()
	if s := st.sessions[id]; s != nil {
		s.mu.Lock()
		s.conn.AllowChanges = on
		s.mu.Unlock()
	}
	st.mu.Unlock()
	m.configChanged()
	return nil
}

// PBXConnect opens a connection (or returns at once if it is open).
func (m *Manager) PBXConnect(id string) error {
	c, pw, err := m.pbxConn(id)
	if err != nil {
		return err
	}
	st := m.pbxs()
	st.mu.Lock()
	if st.sessions[id] != nil {
		st.mu.Unlock()
		return nil
	}
	st.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cl, err := pbxapi.Dial(ctx, pbxapi.Config{Kind: pbxapi.Kind(c.Kind), Host: c.Host, Port: c.Port, User: c.User, Password: pw,
		TLS: c.TLS, CAFile: c.CAFile, Insecure: c.Insecure, App: c.App})
	if err != nil {
		st.mu.Lock()
		st.errors[id] = err.Error()
		st.mu.Unlock()
		m.emit(EventPBX, PBXUpdate{ID: id, Error: err.Error(), Events: []PBXEvent{}})
		return err
	}
	s := &pbxSession{conn: c, client: cl}
	st.mu.Lock()
	if st.sessions[id] != nil { // connected twice at once: keep the first
		st.mu.Unlock()
		cl.Close()
		return nil
	}
	st.sessions[id] = s
	delete(st.errors, id)
	st.mu.Unlock()
	m.log.Info("PBX console connected", "conn", id, "kind", c.Kind, "host", c.Host)
	go m.pbxRead(id, s)
	m.emit(EventPBX, PBXUpdate{ID: id, Connected: true, Events: []PBXEvent{}})
	return nil
}

func (m *Manager) pbxRead(id string, s *pbxSession) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	flush := func(connected bool, errText string) {
		s.mu.Lock()
		q := s.queued
		s.queued = nil
		s.mu.Unlock()
		if len(q) == 0 && connected {
			return
		}
		m.emit(EventPBX, PBXUpdate{ID: id, Connected: connected, Error: errText, Dropped: s.client.Dropped(), Events: nonNil(q)})
	}
	events := s.client.Events()
	for {
		select {
		case e, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			m.pbxAdd(s, e)
		case <-tick.C:
			flush(true, "")
		case <-s.client.Done():
			if events != nil {
				for e := range events { // what arrived before the end (closed with done)
					m.pbxAdd(s, e)
				}
			}
			errText := ""
			if err := s.client.Err(); err != nil && !errors.Is(err, net.ErrClosed) && err.Error() != "connection closed" {
				errText = "disconnected: " + err.Error()
			}
			st := m.pbxs()
			st.mu.Lock()
			if st.sessions[id] == s {
				delete(st.sessions, id)
				if errText != "" {
					st.errors[id] = errText
				}
			}
			st.mu.Unlock()
			flush(false, errText)
			return
		}
	}
}

func (m *Manager) pbxAdd(s *pbxSession, e pbxapi.Event) {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	pe := PBXEvent{Time: e.Time, Name: e.Name, Fields: e.Fields, Raw: e.Raw, Phones: nonNil(m.eventPhones(conn, e))}
	s.mu.Lock()
	s.seq++
	pe.Seq = s.seq
	s.events = append(s.events, pe)
	if len(s.events) > pbxKeep {
		s.events = slices.Clone(s.events[len(s.events)-pbxKeep:])
	}
	s.queued = append(s.queued, pe)
	s.mu.Unlock()
}

// eventPhones finds our phones in an event: by SIP Call-ID when the PBX gives it
// (FreeSWITCH), else by channel name (PJSIP/<user>-…, sofia/<profile>/<user>@…) for
// phones registered to the connection's host.
func (m *Manager) eventPhones(c config.PBXConn, e pbxapi.Event) []string {
	m.mu.Lock()
	live := make(map[string]bool, len(m.phones))
	for id := range m.phones {
		live[id] = true
	}
	m.mu.Unlock()
	m.stMu.Lock()
	latest := make(map[string]phone.State, len(live))
	for id, st := range m.latest {
		if live[id] { // removed phones' last states stay in m.latest
			latest[id] = st
		}
	}
	m.stMu.Unlock()
	var out []string
	for id, st := range latest {
		for _, l := range st.Lines {
			if l.CallID == "" {
				continue
			}
			for _, v := range e.Fields {
				if v == l.CallID {
					out = append(out, id)
				}
			}
		}
	}
	if len(out) > 0 {
		return dedupe(out)
	}
	for id, st := range latest {
		user, host, ok := strings.Cut(st.Identity, "@")
		if !ok || user == "" || hostOnly(host) != hostOnly(c.Host) {
			continue
		}
		for k, v := range e.Fields {
			lk := strings.ToLower(k)
			if !strings.Contains(lk, "channel") && !strings.HasSuffix(lk, ".name") && lk != "peer" {
				continue
			}
			if strings.Contains(v, "PJSIP/"+user+"-") || (strings.HasPrefix(v, "sofia/") && strings.Contains(v, "/"+user+"@")) {
				out = append(out, id)
				break
			}
		}
	}
	return dedupe(out)
}

func hostOnly(h string) string {
	if x, _, err := net.SplitHostPort(h); err == nil {
		return x
	}
	return strings.Trim(h, "[]")
}

func dedupe(s []string) []string {
	slices.Sort(s)
	return slices.Compact(s)
}

// PBXDisconnect closes a connection.
func (m *Manager) PBXDisconnect(id string) {
	st := m.pbxs()
	st.mu.Lock()
	s := st.sessions[id]
	delete(st.sessions, id)
	delete(st.errors, id)
	st.mu.Unlock()
	if s != nil {
		s.client.Close()
	}
}

func (m *Manager) pbxSession(id string) (*pbxSession, error) {
	st := m.pbxs()
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.sessions[id]
	if s == nil {
		return nil, fmt.Errorf("%s is not connected", id)
	}
	return s, nil
}

// PBXCommand sends a command. Without AllowChanges only read-only commands go out.
func (m *Manager) PBXCommand(id, cmd string) (pbxapi.Response, error) {
	s, err := m.pbxSession(id)
	if err != nil {
		return pbxapi.Response{}, err
	}
	s.mu.Lock()
	allow, kind := s.conn.AllowChanges, s.conn.Kind
	s.mu.Unlock()
	if !allow {
		if err := pbxapi.CheckReadOnly(pbxapi.Kind(kind), cmd); err != nil {
			return pbxapi.Response{}, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := s.client.Command(ctx, cmd)
	r.Events = nonNil(r.Events)
	if r.Fields == nil {
		r.Fields = map[string]string{}
	}
	return r, err
}

// PBXEvents returns the events a connection kept, after seq (0: all).
func (m *Manager) PBXEvents(id string, after int64) []PBXEvent {
	s, err := m.pbxSession(id)
	if err != nil {
		return []PBXEvent{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i, _ := slices.BinarySearchFunc(s.events, after+1, func(e PBXEvent, seq int64) int { return int(e.Seq - seq) })
	return slices.Clone(s.events[i:])
}

// PBXEventsText writes a connection's kept events whose name or text contains filter
// (case ignored), as their raw text, oldest first.
func (m *Manager) PBXEventsText(id, filter string) (string, int) {
	f := strings.ToLower(filter)
	var b strings.Builder
	n := 0
	for _, e := range m.PBXEvents(id, 0) {
		if f != "" && !strings.Contains(strings.ToLower(e.Name+"\n"+e.Raw), f) {
			continue
		}
		n++
		fmt.Fprintf(&b, "# %s  %s\n%s\n\n", time.UnixMicro(e.Time).Format("2006-01-02 15:04:05.000"), e.Name, strings.TrimRight(e.Raw, "\n"))
	}
	return b.String(), n
}

// PBXViews returns an ARI connection's channels, bridges and endpoints.
func (m *Manager) PBXViews(id string) (pbxapi.ARIViews, error) {
	s, err := m.pbxSession(id)
	if err != nil {
		return pbxapi.ARIViews{}, err
	}
	v, ok := s.client.(pbxapi.ARIViewer)
	if !ok {
		return pbxapi.ARIViews{}, fmt.Errorf("%s is not an ARI connection", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	views, err := v.Views(ctx)
	views.Channels, views.Bridges, views.Endpoints = nonNil(views.Channels), nonNil(views.Bridges), nonNil(views.Endpoints)
	for i := range views.Bridges {
		views.Bridges[i].Channels = nonNil(views.Bridges[i].Channels)
	}
	for i := range views.Endpoints {
		views.Endpoints[i].Channels = nonNil(views.Endpoints[i].Channels)
	}
	return views, err
}

// pbxShutdown closes every connection.
func (m *Manager) pbxShutdown() {
	st := m.pbxs()
	st.mu.Lock()
	ss := st.sessions
	st.sessions = map[string]*pbxSession{}
	st.mu.Unlock()
	for _, s := range ss {
		s.client.Close()
	}
}
