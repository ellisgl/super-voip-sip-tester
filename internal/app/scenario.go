package app

import (
	"fmt"
	"io"
	"slices"
	"sync/atomic"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/pbxapi"
	"github.com/EllisGL/super-voip-sip-tester/internal/phone"
	"github.com/EllisGL/super-voip-sip-tester/internal/scenario"
	"github.com/EllisGL/super-voip-sip-tester/internal/siplog"
)

// ScenarioHost runs scenarios on a Manager's phones.
//
// Named phones are the workspace's own. Inline phones are added for the run and
// removed afterwards. Exclusive (svst-cli) also takes every other phone out of the
// workspace for the run, so only the scenario's phones are registered.
type ScenarioHost struct {
	*Manager
	Exclusive bool
}

var scenarioSeq atomic.Int64

var (
	_ scenario.Host         = ScenarioHost{}
	_ scenario.EmulatedHost = ScenarioHost{}
	_ scenario.PBXHost      = ScenarioHost{}
)

// PBXOpen connects a PBX console connection for a scenario (opened: it wasn't open).
func (h ScenarioHost) PBXOpen(conn string) (bool, error) {
	if _, err := h.pbxSession(conn); err == nil {
		return false, nil
	}
	if err := h.PBXConnect(conn); err != nil {
		return false, err
	}
	return true, nil
}

// PBXClose closes a connection the scenario opened.
func (h ScenarioHost) PBXClose(conn string) { h.PBXDisconnect(conn) }

// PBXRun sends one console command on a connection.
func (h ScenarioHost) PBXRun(conn, cmd string) (pbxapi.Response, error) {
	return h.PBXCommand(conn, cmd)
}

// PBXEventsSince returns a connection's events after sequence number since.
func (h ScenarioHost) PBXEventsSince(conn string, since int64) []scenario.PBXEvent {
	var out []scenario.PBXEvent
	for _, e := range h.PBXEvents(conn, 0) {
		if e.Time >= since {
			out = append(out, scenario.PBXEvent{Time: e.Time, Name: e.Name, Fields: e.Fields, Raw: e.Raw, Phones: e.Phones})
		}
	}
	return out
}

// Setup gives the scenario its phones: existing slots by name or ID, or inline phones
// added for the run. It returns their slot IDs and a cleanup that removes the inline
// phones and restores the workspace (Exclusive: only the scenario's phones run).
func (h ScenarioHost) Setup(refs []scenario.PhoneRef) ([]string, func(), error) {
	m := h.Manager
	orig := m.store.Workspace().Phones
	run := scenarioSeq.Add(1)
	var slots []config.PhoneSlot
	if !h.Exclusive {
		slots = slices.Clone(orig)
	}
	ids := make([]string, len(refs))
	used := map[string]string{}    // slot ID -> alias
	inlineAcc := map[string]bool{} // accounts the inline phones register
	var secrets []string           // provisioning passwords of inline phones
	for i, r := range refs {
		if r.Slot == nil {
			idx := slices.IndexFunc(orig, func(s config.PhoneSlot) bool { return s.ID == r.Phone || s.Name == r.Phone })
			if idx < 0 {
				return nil, nil, fmt.Errorf("phone %s: no phone %q in workspace %q", r.Alias, r.Phone, m.store.Workspace().Name)
			}
			s := orig[idx]
			if a, dup := used[s.ID]; dup {
				return nil, nil, fmt.Errorf("phones %s and %s are the same phone (%s)", a, r.Alias, s.Name)
			}
			used[s.ID] = r.Alias
			ids[i] = s.ID
			if h.Exclusive {
				slots = append(slots, s)
			}
			continue
		}
		prov := r.Slot.Setup == config.SetupProvisioned
		if _, ok := m.store.Profile(r.Slot.ProfileID); !ok && !(prov && r.Slot.ProfileID == "") {
			return nil, nil, fmt.Errorf("phone %s: no profile %q", r.Alias, r.Slot.ProfileID)
		}
		if _, ok := m.store.Account(r.Slot.AccountID); !ok && !prov {
			return nil, nil, fmt.Errorf("phone %s: no account %q", r.Alias, r.Slot.AccountID)
		}
		s := *r.Slot
		inlineAcc[s.AccountID] = true
		s.ID = fmt.Sprintf("scenario-%d-%s", run, r.Alias)
		if s.Emulated() {
			var err error
			if s, err = normalizeEmulation(s); err != nil {
				return nil, nil, fmt.Errorf("phone %s: %w", r.Alias, err)
			}
		}
		if prov && r.ProvPassword != "" {
			if err := m.SetProvisioningPassword(s.ID, r.ProvPassword); err != nil {
				return nil, nil, fmt.Errorf("phone %s: %w", r.Alias, err)
			}
			secrets = append(secrets, config.ProvisioningSecretID(s.ID))
		}
		ids[i] = s.ID
		slots = append(slots, s)
	}
	if err := m.store.SetPhones(slots); err != nil {
		return nil, nil, err
	}
	m.sync(true, true)
	m.configChanged()
	cleanup := func() {
		for _, k := range secrets {
			_ = m.store.Secrets().Delete(k)
		}
		// Put back the workspace and the named phones' switches (a step may change them).
		for _, s := range orig {
			if p, err := m.phone(s.ID); err == nil {
				st := p.State()
				if st.AutoAnswer != s.AutoAnswer {
					p.SetAutoAnswer(s.AutoAnswer)
				}
				if st.EarlyMedia != s.EarlyMedia {
					p.SetEarlyMedia(s.EarlyMedia)
				}
				if st.Emulation != nil && st.Emulation.DND {
					p.SetDND(false)
				}
			}
		}
		if err := m.store.SetPhones(orig); err != nil {
			m.log.Warn("scenario cleanup", "error", err)
		}
		m.sync(!h.Exclusive, true)
		// A PBX may keep one contact per account (Asterisk replaces it), and the inline
		// phone's unregister just removed it: register the workspace phones that share
		// an account again, or they stay unreachable until their next refresh.
		for _, s := range orig {
			if inlineAcc[s.AccountID] {
				if p, err := m.phone(s.ID); err == nil && p.State().Reg != phone.RegOffline {
					p.Register()
				}
			}
		}
		m.configChanged()
	}
	return ids, cleanup, nil
}

// ProvisionNow fetches a provisioned phone's files again (scenario step provision).
func (h ScenarioHost) ProvisionNow(id string) error {
	_, err := h.Manager.Provision(id)
	return err
}

// SIPMessages returns the messages of the given phones logged at or after since
// (unix microseconds), in time order.
func (m *Manager) SIPMessages(ids []string, since int64) []siplog.Message {
	var out []siplog.Message
	for _, id := range ids {
		msgs, err := m.SIPLog(id, 0, "")
		if err != nil {
			continue
		}
		for _, msg := range msgs {
			if msg.Time >= since {
				out = append(out, msg)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b siplog.Message) int { return int(a.Time - b.Time) })
	return out
}

// WriteScenarioSIP writes the SIP messages of a scenario run as "txt" or "pcap".
func WriteScenarioSIP(w io.Writer, r *scenario.Result, format string) error {
	if format == "pcap" {
		return siplog.WritePCAP(w, r.SIP)
	}
	return siplog.WriteText(w, r.SIP)
}
