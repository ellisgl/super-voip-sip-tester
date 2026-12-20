package phone

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/emiago/sipgo/sip"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// Emulated phone models (PLAN.md Phase 6): the model's SIP identity, its keys and lamps,
// do-not-disturb, check-sync and intercom auto-answer. Subscriptions are in subs.go.

// keyRT is an assigned key at run time.
type keyRT struct {
	cfg config.Key
}

// setupEmulationLocked builds the emulation state from the settings.
func (p *Phone) setupEmulationLocked() {
	p.keys, p.dialogs, p.presence, p.mwi, p.dnd = nil, map[string]entityState{}, map[string]entityState{}, nil, false
	m := p.s.Model
	if m == nil {
		p.st.Emulation = nil
		return
	}
	setup := "manual"
	if p.s.Slot.Setup == config.SetupProvisioned {
		setup = "provisioned"
	} else {
		p.provision = nil // a manual phone has no provisioning result
	}
	e := &Emulation{Model: m.ID, Name: m.DisplayName(), MAC: models.FormatMAC(p.s.Slot.MAC), UserAgent: m.UA(p.s.Slot.MAC),
		Setup: setup, BodyKeys: m.LineKeys + m.Keys, LineKeys: m.LineKeys, Subs: []SubState{}, Keys: []KeyState{}}
	if mod, ok := m.Module(p.s.Slot.ModuleType); ok {
		for i := range min(p.s.Slot.Modules, m.MaxModules) {
			e.Modules = append(e.Modules, ModuleState{Index: i + 1, Name: mod.Name, Keys: mod.Keys, Pages: max(mod.Pages, 1)})
		}
	}
	if e.Modules == nil {
		e.Modules = []ModuleState{}
	}
	p.st.Emulation = e

	// Keys: the assigned ones, plus line keys on the line positions nobody assigned.
	keys := slices.Clone(p.s.Keys)
	for i := 1; i <= m.LineKeys; i++ {
		if !slices.ContainsFunc(keys, func(k config.Key) bool { return k.Module == 0 && k.Index == i }) {
			keys = append(keys, config.Key{Index: i, Kind: config.KeyLine, Value: strconv.Itoa(i)})
		}
	}
	slices.SortFunc(keys, func(a, b config.Key) int {
		if a.Module != b.Module {
			return a.Module - b.Module
		}
		return a.Index - b.Index
	})
	for _, k := range keys {
		if k.Module > len(e.Modules) || (k.Module == 0 && k.Index > e.BodyKeys) ||
			(k.Module > 0 && k.Index > e.Modules[k.Module-1].Keys*e.Modules[k.Module-1].Pages) {
			p.log.Warn("key does not exist on this model", "module", k.Module, "index", k.Index)
			continue
		}
		p.keys = append(p.keys, &keyRT{cfg: k})
	}
}

// emulationSnapshotLocked copies the emulation state with the current lamps.
func (p *Phone) emulationSnapshotLocked() *Emulation {
	if p.st.Emulation == nil {
		return nil
	}
	e := *p.st.Emulation
	e.Modules = slices.Clone(e.Modules)
	e.Keys = make([]KeyState, 0, len(p.keys))
	for _, k := range p.keys {
		e.Keys = append(e.Keys, p.keyStateLocked(k))
	}
	if p.mwi != nil {
		m := *p.mwi
		e.MWI = &m
	}
	e.DND = p.dnd
	e.Subs = make([]SubState, 0, len(p.subs))
	for _, s := range p.subs {
		e.Subs = append(e.Subs, s.state())
	}
	if p.checkSync != nil {
		c := *p.checkSync
		e.CheckSync = &c
	}
	if p.provision != nil {
		pv := *p.provision
		e.Provision = &pv
	}
	return &e
}

func (p *Phone) keyStateLocked(k *keyRT) KeyState {
	c := k.cfg
	ks := KeyState{Module: c.Module, Index: c.Index, Kind: string(c.Kind), Label: c.Label, Value: c.Value}
	if ks.Label == "" {
		ks.Label = defaultKeyLabel(c)
	}
	switch c.Kind {
	case config.KeyLine:
		n, err := strconv.Atoi(c.Value)
		if err != nil || n < 1 {
			n = c.Index
		}
		if n > len(p.lines) {
			ks.Detail = "not a line of this phone"
			break
		}
		switch l := p.lines[n-1]; l.status {
		case LineRinging:
			ks.Lamp, ks.Detail = LampRinging, l.remote
		case LineHeld:
			ks.Lamp, ks.Detail = LampHeld, l.remote
		case LineIdle:
		default:
			ks.Lamp, ks.Detail = LampBusy, l.remote
		}
	case config.KeyBLF:
		ks.Lamp, ks.Detail = p.monitoredLocked("dialog", p.dialogs, c.Value)
	case config.KeyPresence:
		ks.Lamp, ks.Detail = p.monitoredLocked("presence", p.presence, c.Value)
	case config.KeyVoicemail:
		if p.mwi != nil && p.mwi.Waiting {
			ks.Lamp, ks.Detail = LampOn, fmt.Sprintf("%d new, %d old", p.mwi.New, p.mwi.Old)
		}
	case config.KeyDND:
		if p.dnd {
			ks.Lamp = LampOn
		}
	}
	return ks
}

// monitoredLocked is a BLF/presence key's lamp: the entity's state, or the error of its
// subscription when there is no state yet.
func (p *Phone) monitoredLocked(event string, states map[string]entityState, value string) (Lamp, string) {
	if st, ok := states[uriUser(value)]; ok {
		return st.Lamp, st.Detail
	}
	for _, s := range p.subs {
		if s.event == event && (s.list || s.target.User == uriUser(value)) && s.status == "failed" {
			return LampError, fmt.Sprintf("subscription failed: %d %s", s.code, s.reason)
		}
	}
	return LampOff, ""
}

func defaultKeyLabel(k config.Key) string {
	switch k.Kind {
	case config.KeyLine:
		return "Line " + cmpOr(k.Value, strconv.Itoa(k.Index))
	case config.KeyDND:
		return "DND"
	case config.KeyVoicemail:
		return "Voicemail"
	}
	return k.Value
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// PressKey presses a key: line keys answer or resume, BLF/speed dial/park/intercom/presence
// keys dial, DND toggles. It returns the line a call was placed on, or -1.
func (p *Phone) PressKey(module, index int) (int, error) {
	p.mu.Lock()
	var k *keyRT
	for _, c := range p.keys {
		if c.cfg.Module == module && c.cfg.Index == index {
			k = c
		}
	}
	if k == nil {
		p.mu.Unlock()
		return -1, fmt.Errorf("key %d is not assigned", index)
	}
	c, ks := k.cfg, p.keyStateLocked(k)
	p.mu.Unlock()

	switch c.Kind {
	case config.KeyLine:
		n, err := strconv.Atoi(c.Value)
		if err != nil || n < 1 {
			n = c.Index
		}
		switch ks.Lamp {
		case LampRinging:
			return n - 1, p.Answer(n - 1)
		case LampHeld:
			return n - 1, p.Hold(n-1, false)
		}
		return -1, errors.New("line key: nothing to answer or resume (dial from the card)")
	case config.KeyDND:
		p.SetDND(!p.DND())
		return -1, nil
	case config.KeyBLF:
		if ks.Lamp == LampRinging && c.Pickup != "" {
			return p.Dial(-1, c.Pickup+uriUser(c.Value))
		}
		return p.Dial(-1, c.Value)
	case config.KeyVoicemail:
		if c.Value == "" {
			return -1, errors.New("voicemail key has no number to dial")
		}
	}
	return p.Dial(-1, c.Value)
}

// SetDND turns do-not-disturb on or off: incoming calls are refused with 486.
func (p *Phone) SetDND(on bool) {
	p.mu.Lock()
	p.dnd = on
	p.mu.Unlock()
	p.changed()
}

// DND reports whether do-not-disturb is on.
func (p *Phone) DND() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dnd
}

// SetProvision records the last provisioning result shown with the phone.
func (p *Phone) SetProvision(pv *Provision) {
	p.mu.Lock()
	p.provision = pv
	p.mu.Unlock()
	p.changed()
}

// modelHeadersLocked are the model's extra headers: User-Agent everywhere, and
// Remote-Party-ID on INVITEs for models that send it.
func (p *Phone) modelHeadersLocked(invite bool) []sip.Header {
	m := p.s.Model
	if m == nil {
		return nil
	}
	h := []sip.Header{sip.NewHeader("User-Agent", m.UA(p.s.Slot.MAC))}
	if invite && m.RPID {
		acc := p.s.Account
		name := acc.DisplayName
		if name == "" {
			name = acc.User
		}
		h = append(h, sip.NewHeader("Remote-Party-ID",
			fmt.Sprintf(`"%s" <sip:%s@%s>;party=calling;screen=no;privacy=off`, name, acc.User, uriHost(p.domain()))))
	}
	return h
}

// handleCheckSync answers an out-of-dialog NOTIFY check-sync/resync for the model.
func (p *Phone) handleCheckSync(req *sip.Request, tx sip.ServerTransaction) bool {
	p.mu.Lock()
	m, onCheck := p.s.Model, p.s.OnCheckSync
	p.mu.Unlock()
	if m == nil {
		return false
	}
	ev := req.GetHeader("Event")
	if ev == nil {
		return false
	}
	ok, reboot := m.CheckSyncEvent(ev.Value())
	if !ok {
		return false
	}
	_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	action := "re-register"
	switch {
	case onCheck != nil && reboot:
		action = "fetch + reboot"
	case onCheck != nil:
		action = "fetch"
	case reboot:
		action = "reboot"
	}
	p.mu.Lock()
	cs := CheckSync{At: nowMS(), Event: ev.Value(), Action: action}
	if p.checkSync != nil {
		cs.Count = p.checkSync.Count
	}
	cs.Count++
	p.checkSync = &cs
	p.mu.Unlock()
	p.changed()
	go func() {
		switch {
		case onCheck != nil:
			onCheck(ev.Value(), reboot)
		case reboot:
			p.Restart()
		default:
			p.Register()
		}
	}()
	return true
}

// Restart stops and starts the phone with its current settings (a reboot). The check-sync
// count survives it.
func (p *Phone) Restart() error {
	p.mu.Lock()
	s, cs, pv := p.s, p.checkSync, p.provision
	p.mu.Unlock()
	p.Stop()
	p.mu.Lock()
	p.setSettingsLocked(s)
	p.checkSync, p.provision = cs, pv
	p.mu.Unlock()
	return p.Start()
}

// handleNotify takes NOTIFYs for our subscriptions, unsolicited MWI and check-sync.
func (p *Phone) handleNotify(req *sip.Request, tx sip.ServerTransaction) bool {
	if p.handleSubNotify(req, tx) {
		return true
	}
	ev := req.GetHeader("Event")
	if ev == nil {
		return false
	}
	if to := req.To(); to != nil {
		if _, inDialog := to.Params.Get("tag"); inDialog {
			return false // a REFER's NOTIFY: diago's
		}
	}
	name, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(ev.Value())), ";")
	if name == "message-summary" { // unsolicited MWI (Asterisk does this with mailboxes=)
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
		p.applyEventBody(name, req)
		p.changed()
		return true
	}
	return p.handleCheckSync(req, tx)
}

// isIntercom reports whether an incoming INVITE asks the model to answer by itself.
func (p *Phone) isIntercom(req *sip.Request) bool {
	m := p.s.Model
	if m == nil {
		return false
	}
	values := func(name string) []string {
		var out []string
		for _, h := range req.GetHeaders(name) {
			out = append(out, h.Value())
		}
		return out
	}
	return m.AutoAnswers(values("Call-Info"), values("Alert-Info"))
}
