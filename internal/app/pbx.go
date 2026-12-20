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
)

// The PBX console (Phase 7): connections to AMI, ARI and the event socket, their events
// for the UI, and commands (read-only unless the connection allows changes).

// EventPBX carries a PBXUpdate: a connection's state and its new events.
const EventPBX = "pbx"

// pbxKeep is how many events each connection keeps for the console.
const pbxKeep = 3000

type PBXConnView struct {
	Conn        config.PBXConn `json:"conn"`
	HasPassword bool           `json:"hasPassword"`
	Connected   bool           `json:"connected"`
	Error       string         `json:"error"`
}

type PBXEvent struct {
	Seq    int64             `json:"seq"`
	Time   int64             `json:"time"` // unix microseconds
	Name   string            `json:"name"`
	Fields map[string]string `json:"fields"`
	Raw    string            `json:"raw"`
	Phones []string          `json:"phones"` // slot IDs of our phones this event is about
}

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
	mu     sync.Mutex
	events []PBXEvent
	seq    int64
	queued []PBXEvent
	err    string
	stop   chan struct{}
}

type pbxState struct {
	mu       sync.Mutex
	sessions map[string]*pbxSession
	errors   map[string]string // last connect error of connections that aren't connected
}

func (m *Manager) pbxs() *pbxState {
	m.pbxOnce.Do(func() { m.pbx = &pbxState{sessions: map[string]*pbxSession{}, errors: map[string]string{}} })
	return m.pbx
}

// labHost is where the lab presets point: the lab Asterisk UDP profile's server.
func (m *Manager) labHost() string {
	if p, ok := m.store.Profile("lab-ast-udp"); ok && p.Server != "" {
		return p.Server
	}
	return "127.0.0.1"
}

// pbxConn finds a connection (saved or preset) and its password.
func (m *Manager) pbxConn(id string) (config.PBXConn, string, error) {
	presets, pws := config.LabPBXConns(m.labHost())
	for _, c := range presets {
		if c.ID == id {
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
		v := PBXConnView{Conn: c, HasPassword: c.Preset, Error: st.errors[c.ID]}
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

func (m *Manager) DeletePBX(id string) error {
	m.PBXDisconnect(id)
	err := m.store.DeletePBX(id)
	m.configChanged()
	return err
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
	s := &pbxSession{conn: c, client: cl, stop: make(chan struct{})}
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
	pe := PBXEvent{Time: e.Time, Name: e.Name, Fields: e.Fields, Raw: e.Raw, Phones: nonNil(m.eventPhones(s.conn, e))}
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
	m.stMu.Lock()
	defer m.stMu.Unlock()
	var out []string
	for id, st := range m.latest {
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
	for id, st := range m.latest {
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
	if !s.conn.AllowChanges {
		if err := pbxapi.CheckReadOnly(pbxapi.Kind(s.conn.Kind), cmd); err != nil {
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
