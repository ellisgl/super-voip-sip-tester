// Package scenario parses and runs scripted phone tests (YAML), and writes JUnit and
// HTML reports. The same engine runs in the app (scenario runner) and in svst-cli.
//
//	name: basic call
//	phones:
//	  a: { profile: lab-ast-udp, account: lab-1001 }  # inline phone (made for the run)
//	  b: "Phone 2"                                    # a phone of the workspace, by name or ID
//	steps:
//	  - a.dial: ${b.ext}
//	  - b.expect_ringing: { within: 3s }
//	  - b.answer
//	  - both.expect_audio: { from: peer }
//	  - a.hangup
//
// A file may hold several scenarios as YAML documents separated by "---".
package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

// DefaultTimeout bounds a whole scenario when it sets no timeout.
const DefaultTimeout = 3 * time.Minute

// Scenario is one parsed test.
type Scenario struct {
	Name        string
	Description string
	File        string // source file ("" for text from the UI)
	Line        int    // line of the document in File
	Timeout     time.Duration
	Phones      []PhoneRef
	Steps       []Step
}

// PhoneRef is an entry of `phones:`: a workspace phone by name/ID, or an inline phone.
type PhoneRef struct {
	Alias    string
	Phone    string            // workspace phone name or ID ("" for inline)
	Slot     *config.PhoneSlot // inline phone: profile, account, lines, flags
	Register bool              // wait for registration before the steps (default true)
	// ProvPassword is an inline provisioned phone's server password (memory only).
	ProvPassword string
}

// Step is one `- target.action: args` item.
type Step struct {
	Line    int
	Text    string   // the step as written, for reports
	Targets []string // phone aliases; nil for global steps (wait)
	Action  string
	Args    map[string]string // validated against the action's spec; values may hold ${...}
}

// ---- action specs ----

type kind int

const (
	kStr kind = iota
	kDur
	kInt
	kLine // 1-based line number
	kBool
	kFloat
	kEnum
)

type argSpec struct {
	kind kind
	enum []string
}

type spec struct {
	primary  string // arg a scalar value sets (e.g. dial: 1002)
	required []string
	args     map[string]argSpec
	global   bool // no phone target (wait)
	expect   bool // waits for a condition ("within")
	within   time.Duration
}

var (
	line    = argSpec{kind: kLine}
	within  = argSpec{kind: kDur}
	str     = argSpec{kind: kStr}
	boolean = argSpec{kind: kBool}
)

func args(kv ...any) map[string]argSpec {
	m := map[string]argSpec{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1].(argSpec)
	}
	return m
}

var dtmfModes = []string{"rfc4733", "inband", "info"}

var specs = map[string]spec{
	"wait": {primary: "for", required: []string{"for"}, args: args("for", argSpec{kind: kDur}), global: true},

	"dial":              {primary: "to", required: []string{"to"}, args: args("to", str, "line", line)},
	"answer":            {args: args("line", line)},
	"hangup":            {args: args("line", line)},
	"hold":              {args: args("line", line)},
	"unhold":            {args: args("line", line)},
	"send_dtmf":         {primary: "digits", required: []string{"digits"}, args: args("digits", str, "mode", argSpec{kind: kEnum, enum: dtmfModes}, "line", line)},
	"transfer":          {primary: "to", required: []string{"to"}, args: args("to", str, "line", line)},
	"attended_transfer": {primary: "with", required: []string{"with"}, args: args("with", line, "line", line)},
	"reinvite":          {primary: "codec", args: args("codec", str, "line", line)},
	"auto_answer":       {primary: "on", required: []string{"on"}, args: args("on", boolean)},
	"early_media":       {primary: "on", required: []string{"on"}, args: args("on", boolean)},

	"expect_registered":   {expect: true, within: 15 * time.Second, args: args("within", within)},
	"expect_registration": {expect: true, within: 15 * time.Second, primary: "status", required: []string{"status"}, args: args("status", argSpec{kind: kEnum, enum: []string{"registered", "registering", "failed", "offline"}}, "code", argSpec{kind: kInt}, "within", within)},
	"expect_ringing":      {expect: true, within: 5 * time.Second, args: args("within", within, "line", line)},
	"expect_ringback":     {expect: true, within: 5 * time.Second, args: args("within", within, "line", line)},
	"expect_connected":    {expect: true, within: 5 * time.Second, args: args("within", within, "line", line)},
	"expect_held":         {expect: true, within: 5 * time.Second, args: args("within", within, "line", line)},
	"expect_idle":         {expect: true, within: 5 * time.Second, primary: "last", args: args("last", str, "within", within, "line", line)},
	"expect_audio":        {expect: true, within: 5 * time.Second, primary: "from", args: args("from", str, "from_peer", boolean, "tx", boolean, "within", within, "line", line)},
	"expect_early_media":  {expect: true, within: 5 * time.Second, primary: "from", args: args("from", str, "within", within, "line", line)},
	"expect_dtmf":         {expect: true, within: 5 * time.Second, primary: "digits", required: []string{"digits"}, args: args("digits", str, "method", argSpec{kind: kEnum, enum: append([]string{"any"}, dtmfModes...)}, "within", within, "line", line)},
	"expect_codec":        {expect: true, within: 5 * time.Second, primary: "codec", required: []string{"codec"}, args: args("codec", str, "within", within, "line", line)},
	"expect_mos":          {expect: true, within: 15 * time.Second, primary: "min", required: []string{"min"}, args: args("min", argSpec{kind: kFloat}, "direction", argSpec{kind: kEnum, enum: []string{"rx", "tx", "both"}}, "within", within, "line", line)},
	"expect_transfer":     {expect: true, within: 10 * time.Second, primary: "contains", required: []string{"contains"}, args: args("contains", str, "within", within, "line", line)},
	"expect_timer":        {expect: true, within: 2 * time.Minute, primary: "refreshes", args: args("refreshes", argSpec{kind: kInt}, "within", within, "line", line)},

	// Emulated phones (Phase 6).
	"press_key":           {primary: "key", required: []string{"key"}, args: args("key", argSpec{kind: kInt}, "module", argSpec{kind: kInt})},
	"dnd":                 {primary: "on", required: []string{"on"}, args: args("on", boolean)},
	"expect_key":          {expect: true, within: 5 * time.Second, primary: "lamp", required: []string{"key", "lamp"}, args: args("key", argSpec{kind: kInt}, "module", argSpec{kind: kInt}, "lamp", argSpec{kind: kEnum, enum: lamps}, "within", within)},
	"expect_mwi":          {expect: true, within: 10 * time.Second, primary: "waiting", args: args("waiting", boolean, "new", argSpec{kind: kInt}, "within", within)},
	"expect_subscription": {expect: true, within: 10 * time.Second, primary: "event", args: args("event", argSpec{kind: kEnum, enum: []string{"dialog", "presence", "message-summary"}}, "target", str, "status", argSpec{kind: kEnum, enum: []string{"active", "pending", "failed", "terminated"}}, "within", within)},
	"expect_check_sync":   {expect: true, within: 10 * time.Second, primary: "action", args: args("action", argSpec{kind: kEnum, enum: []string{"fetch", "fetch+reboot", "reboot", "re-register"}}, "count", argSpec{kind: kInt}, "within", within)},
	"expect_intercom":     {expect: true, within: 5 * time.Second, args: args("within", within, "line", line)},
	"expect_sip":          {expect: true, within: 5 * time.Second, primary: "header", args: args("method", str, "dir", argSpec{kind: kEnum, enum: []string{"in", "out"}}, "header", str, "contains", str, "status", argSpec{kind: kInt}, "within", within)},
	"provision":           {},

	// PBX console connections (Phase 7): global steps, the connection is named.
	"pbx_command":        {global: true, primary: "cmd", required: []string{"conn", "cmd"}, args: args("conn", str, "cmd", str, "expect", str, "ok", boolean, "within", within)},
	"expect_pbx_event":   {global: true, expect: true, within: 5 * time.Second, primary: "name", required: []string{"conn"}, args: args("conn", str, "name", str, "contains", str, "phone", str, "within", within)},
	"expect_provisioned": {expect: true, within: 30 * time.Second, primary: "status", args: args("status", argSpec{kind: kEnum, enum: []string{"usable", "ok", "warnings", "failed"}}, "file", str, "max_warnings", argSpec{kind: kInt}, "within", within)},
}

var lamps = []string{"off", "idle", "ringing", "busy", "held", "offline", "on", "error"}

// Actions lists the action names (for docs and the UI).
func Actions() []string {
	out := make([]string, 0, len(specs))
	for k := range specs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- parsing ----

// ParseError points at a place in a scenario file.
type ParseError struct {
	File string
	Line int
	Msg  string
}

// Error formats the error as file:line: message.
func (e *ParseError) Error() string {
	if e.File != "" {
		return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg)
	}
	return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
}

// ParseFile reads every scenario in a file.
func ParseFile(path string) ([]*Scenario, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b, path)
}

// Load reads scenario files, expanding directories to their *.yaml / *.yml files.
func Load(paths ...string) ([]*Scenario, error) {
	var all []*Scenario
	var errs []error
	for _, p := range paths {
		files := []string{p}
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			files = nil
			for _, pat := range []string{"*.yaml", "*.yml"} {
				m, _ := filepath.Glob(filepath.Join(p, pat))
				files = append(files, m...)
			}
			sort.Strings(files)
			if len(files) == 0 {
				errs = append(errs, fmt.Errorf("%s: no .yaml files", p))
			}
		}
		for _, f := range files {
			sc, err := ParseFile(f)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			all = append(all, sc...)
		}
	}
	return all, errors.Join(errs...)
}

// Parse reads every scenario (YAML document) in b. file is used in messages.
func Parse(b []byte, file string) ([]*Scenario, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var out []*Scenario
	var errs []error
	for n := 1; ; n++ {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return out, &ParseError{File: file, Line: yamlErrLine(err), Msg: yamlErrMsg(err)}
		}
		if len(doc.Content) == 0 || (doc.Content[0].Kind == yaml.ScalarNode && doc.Content[0].Tag == "!!null") {
			continue // empty document
		}
		p := &parser{file: file}
		sc := p.scenario(doc.Content[0], n)
		if len(p.errs) > 0 {
			errs = append(errs, p.errs...)
			continue
		}
		out = append(out, sc)
	}
	if len(out) == 0 && len(errs) == 0 {
		errs = append(errs, &ParseError{File: file, Line: 1, Msg: "no scenario in the file"})
	}
	if err := uniqueNames(out); err != nil {
		errs = append(errs, err)
	}
	return out, errors.Join(errs...)
}

var yamlLineRe = regexp.MustCompile(`line (\d+)`)

func yamlErrLine(err error) int {
	if m := yamlLineRe.FindStringSubmatch(err.Error()); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 1
}

func yamlErrMsg(err error) string {
	return strings.TrimPrefix(yamlLineRe.ReplaceAllString(err.Error(), ""), "yaml: ")
}

func uniqueNames(scs []*Scenario) error {
	seen := map[string]*Scenario{}
	for _, s := range scs {
		if o, ok := seen[s.Name]; ok {
			return &ParseError{File: s.File, Line: s.Line, Msg: fmt.Sprintf("scenario name %q is already used on line %d", s.Name, o.Line)}
		}
		seen[s.Name] = s
	}
	return nil
}

type parser struct {
	file string
	errs []error
}

func (p *parser) fail(n *yaml.Node, f string, a ...any) {
	p.errs = append(p.errs, &ParseError{File: p.file, Line: n.Line, Msg: fmt.Sprintf(f, a...)})
}

var aliasRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// reserved target words: "both"/"all" mean every phone of the scenario.
var reserved = map[string]bool{"both": true, "all": true, "peer": true, "env": true}

func (p *parser) scenario(n *yaml.Node, docNo int) *Scenario {
	sc := &Scenario{File: p.file, Line: n.Line, Timeout: DefaultTimeout}
	if n.Kind != yaml.MappingNode {
		p.fail(n, "a scenario is a mapping with name, phones and steps")
		return sc
	}
	var phones, steps *yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "name":
			sc.Name = v.Value
		case "description":
			sc.Description = v.Value
		case "timeout":
			d, err := parseDur(v.Value)
			if err != nil || d <= 0 {
				p.fail(v, "timeout: want a duration like 90s or 2m")
			}
			sc.Timeout = d
		case "phones":
			phones = v
		case "steps":
			steps = v
		default:
			p.fail(k, "unknown key %q (name, description, timeout, phones, steps)", k.Value)
		}
	}
	if sc.Name == "" {
		sc.Name = fmt.Sprintf("%s #%d", strings.TrimSuffix(filepath.Base(p.file), filepath.Ext(p.file)), docNo)
		if p.file == "" {
			sc.Name = fmt.Sprintf("scenario #%d", docNo)
		}
	}
	if phones == nil {
		p.fail(n, "phones: missing")
	} else {
		p.phones(sc, phones)
	}
	if steps == nil || steps.Kind != yaml.SequenceNode || len(steps.Content) == 0 {
		p.fail(n, "steps: want a list of steps")
	} else {
		known := map[string]bool{}
		var order []string
		for _, ph := range sc.Phones {
			known[ph.Alias] = true
			order = append(order, ph.Alias)
		}
		for _, s := range steps.Content {
			if st, ok := p.step(s, known, order); ok {
				sc.Steps = append(sc.Steps, st)
			}
		}
	}
	return sc
}

func (p *parser) phones(sc *Scenario, n *yaml.Node) {
	if n.Kind != yaml.MappingNode || len(n.Content) == 0 {
		p.fail(n, "phones: want a mapping of alias: phone")
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		alias := k.Value
		if !aliasRe.MatchString(alias) || reserved[alias] {
			p.fail(k, "phone alias %q: use lower-case letters, digits and _ (not both/all/peer/env)", alias)
			continue
		}
		ref := PhoneRef{Alias: alias, Register: true}
		switch v.Kind {
		case yaml.ScalarNode:
			ref.Phone = v.Value
			if ref.Phone == "" {
				p.fail(v, "phone %s: empty name", alias)
			}
		case yaml.MappingNode:
			slot := config.PhoneSlot{Name: strings.ToUpper(alias[:1]) + alias[1:], Lines: 2}
			for j := 0; j+1 < len(v.Content); j += 2 {
				fk, fv := v.Content[j], v.Content[j+1]
				switch fk.Value {
				case "phone":
					ref.Phone = fv.Value
				case "name":
					slot.Name = fv.Value
				case "profile":
					slot.ProfileID = fv.Value
				case "account":
					slot.AccountID = fv.Value
				case "lines":
					n, err := strconv.Atoi(fv.Value)
					if err != nil || n < 1 || n > 4 {
						p.fail(fv, "lines: 1 to 4")
					}
					slot.Lines = n
				case "auto_answer", "early_media", "register":
					b, err := strconv.ParseBool(fv.Value)
					if err != nil {
						p.fail(fv, "%s: want true or false", fk.Value)
					}
					switch fk.Value {
					case "auto_answer":
						slot.AutoAnswer = b
					case "early_media":
						slot.EarlyMedia = b
					default:
						ref.Register = b
					}
				case "model":
					slot.Model = fv.Value
				case "mac":
					slot.MAC = fv.Value
				case "module_type":
					slot.ModuleType = fv.Value
				case "modules":
					n, err := strconv.Atoi(fv.Value)
					if err != nil || n < 0 || n > 16 {
						p.fail(fv, "modules: 0 to 16")
					}
					slot.Modules = n
				case "blf_list":
					slot.BLFList = fv.Value
				case "keys":
					slot.Keys = p.keys(alias, fv)
				case "provisioning":
					slot.Setup = config.SetupProvisioned
					slot.Provisioning, ref.ProvPassword = p.provisioning(alias, fv)
				default:
					p.fail(fk, "phone %s: unknown key %q (phone, name, profile, account, lines, auto_answer, early_media, register, model, mac, module_type, modules, keys, blf_list, provisioning)", alias, fk.Value)
				}
			}
			switch {
			case ref.Phone != "" && (slot.ProfileID != "" || slot.AccountID != ""):
				p.fail(v, "phone %s: give either phone (a workspace phone) or profile + account", alias)
			case ref.Phone == "" && slot.Setup == config.SetupProvisioned && slot.Model == "":
				p.fail(v, "phone %s: provisioning needs a model", alias)
			case ref.Phone == "" && slot.Setup != config.SetupProvisioned && (slot.ProfileID == "" || slot.AccountID == ""):
				p.fail(v, "phone %s: an inline phone needs profile and account (or a model with provisioning)", alias)
			case ref.Phone == "":
				ref.Slot = &slot
			}
		default:
			p.fail(v, "phone %s: want a phone name or a mapping", alias)
		}
		sc.Phones = append(sc.Phones, ref)
	}
}

// provisioning reads an inline phone's provisioning: { url: ... } or
// { dhcp: { 66: "http://host/" } } (simulated DHCP options), or { files: [...] }, with
// user, password (memory only), ca_file, client_cert, client_key, insecure, overrides.
func (p *parser) provisioning(alias string, n *yaml.Node) (config.Provisioning, string) {
	var pv config.Provisioning
	var password string
	if n.Kind == yaml.ScalarNode {
		pv.URL = n.Value
		return pv, ""
	}
	if n.Kind != yaml.MappingNode {
		p.fail(n, "phone %s: provisioning: want a URL or a mapping", alias)
		return pv, ""
	}
	for j := 0; j+1 < len(n.Content); j += 2 {
		k, v := n.Content[j], n.Content[j+1]
		switch k.Value {
		case "url":
			pv.URL = v.Value
		case "discovery":
			pv.Discovery = config.Discovery(v.Value)
		case "dhcp":
			pv.Discovery = config.DiscoverSimulated
			if v.Kind != yaml.MappingNode {
				p.fail(v, "dhcp: want { 66: value, ... }")
				continue
			}
			for i := 0; i+1 < len(v.Content); i += 2 {
				code, err := strconv.Atoi(v.Content[i].Value)
				if err != nil || code < 1 || code > 254 {
					p.fail(v.Content[i], "dhcp: option code 1 to 254")
				}
				pv.DHCPOptions = append(pv.DHCPOptions, config.DHCPOption{Code: code, Value: v.Content[i+1].Value})
			}
		case "files":
			pv.Discovery = config.DiscoverFile
			if v.Kind == yaml.ScalarNode {
				pv.Files = []string{v.Value}
			}
			for _, f := range v.Content {
				pv.Files = append(pv.Files, f.Value)
			}
		case "interface":
			pv.Interface = v.Value
		case "user":
			pv.User = v.Value
		case "password":
			password = v.Value
		case "ca_file":
			pv.CAFile = v.Value
		case "client_cert":
			pv.ClientCert = v.Value
		case "client_key":
			pv.ClientKey = v.Value
		case "insecure":
			b, err := strconv.ParseBool(v.Value)
			if err != nil {
				p.fail(v, "insecure: want true or false")
			}
			pv.Insecure = b
		case "overrides":
			if v.Kind != yaml.MappingNode {
				p.fail(v, "overrides: want { setting: value, ... }")
				continue
			}
			for i := 0; i+1 < len(v.Content); i += 2 {
				pv.Overrides = append(pv.Overrides, config.Setting{Key: v.Content[i].Value, Value: v.Content[i+1].Value})
			}
		default:
			p.fail(k, "phone %s: provisioning: unknown key %q (url, dhcp, files, discovery, interface, user, password, ca_file, client_cert, client_key, insecure, overrides)", alias, k.Value)
		}
	}
	if err := pv.Validate(); err != nil {
		p.fail(n, "phone %s: %v", alias, err)
	}
	return pv, password
}

// keys reads an inline phone's keys: a list of { key: 7, kind: blf, value: "1002",
// label, module, pickup }. "kind: value" is a short form: { key: 7, blf: "1002" }.
func (p *parser) keys(alias string, n *yaml.Node) []config.Key {
	if n.Kind != yaml.SequenceNode {
		p.fail(n, "phone %s: keys: want a list", alias)
		return nil
	}
	var out []config.Key
	for _, it := range n.Content {
		if it.Kind != yaml.MappingNode {
			p.fail(it, "phone %s: a key is a mapping like { key: 7, blf: \"1002\" }", alias)
			continue
		}
		var k config.Key
		for j := 0; j+1 < len(it.Content); j += 2 {
			fk, fv := it.Content[j], it.Content[j+1]
			switch fk.Value {
			case "key", "module":
				v, err := strconv.Atoi(fv.Value)
				if err != nil || v < 0 {
					p.fail(fv, "%s: want a number", fk.Value)
				}
				if fk.Value == "key" {
					k.Index = v
				} else {
					k.Module = v
				}
			case "kind":
				k.Kind = config.KeyKind(fv.Value)
			case "value":
				k.Value = fv.Value
			case "label":
				k.Label = fv.Value
			case "pickup":
				k.Pickup = fv.Value
			default:
				if slices.Contains(config.KeyKinds, config.KeyKind(fk.Value)) {
					k.Kind, k.Value = config.KeyKind(fk.Value), fv.Value
					continue
				}
				p.fail(fk, "phone %s: unknown key field %q (key, module, kind, value, label, pickup, or a kind such as blf)", alias, fk.Value)
			}
		}
		if k.Index < 1 {
			p.fail(it, "phone %s: a key needs key: <position> (1-based)", alias)
		}
		out = append(out, k)
	}
	if err := config.ValidateKeys(out); err != nil {
		p.fail(n, "phone %s: %v", alias, err)
	}
	return out
}

func (p *parser) step(n *yaml.Node, known map[string]bool, order []string) (Step, bool) {
	var key, val *yaml.Node
	switch {
	case n.Kind == yaml.ScalarNode: // "- b.answer"
		key = n
	case n.Kind == yaml.MappingNode && len(n.Content) == 2:
		key, val = n.Content[0], n.Content[1]
	default:
		p.fail(n, "a step is one `target.action: args` entry")
		return Step{}, false
	}
	st := Step{Line: n.Line, Args: map[string]string{}}
	head := key.Value
	if dot := strings.LastIndexByte(head, '.'); dot >= 0 {
		for _, t := range strings.Split(head[:dot], ",") {
			t = strings.TrimSpace(t)
			switch {
			case t == "both" && len(order) != 2:
				p.fail(key, "both: the scenario has %d phones; use all or name them (a,b.%s)", len(order), head[dot+1:])
				return st, false
			case t == "both" || t == "all":
				st.Targets = append(st.Targets, order...)
			case known[t]:
				st.Targets = append(st.Targets, t)
			default:
				p.fail(key, "unknown phone %q (phones: %s)", t, strings.Join(sortedKeys(known), ", "))
				return st, false
			}
		}
		st.Action = head[dot+1:]
	} else {
		st.Action = head
	}
	sp, ok := specs[st.Action]
	if !ok {
		p.fail(key, "unknown action %q", st.Action)
		return st, false
	}
	if sp.global && st.Targets != nil {
		p.fail(key, "%s takes no phone", st.Action)
		return st, false
	}
	if !sp.global && st.Targets == nil {
		p.fail(key, "%s needs a phone, e.g. a.%s", st.Action, st.Action)
		return st, false
	}
	st.Text = head
	if val != nil {
		switch val.Kind {
		case yaml.ScalarNode:
			if val.Tag != "!!null" {
				if sp.primary == "" {
					p.fail(val, "%s takes no value (only %s)", st.Action, strings.Join(sortedKeys(sp.args), ", "))
					return st, false
				}
				st.Args[sp.primary] = val.Value
				st.Text += ": " + val.Value
			}
		case yaml.MappingNode:
			var parts []string
			for i := 0; i+1 < len(val.Content); i += 2 {
				k, v := val.Content[i], val.Content[i+1]
				if v.Kind != yaml.ScalarNode {
					p.fail(v, "%s: want a single value", k.Value)
					return st, false
				}
				st.Args[k.Value] = v.Value
				parts = append(parts, k.Value+": "+v.Value)
			}
			if len(parts) > 0 {
				st.Text += ": { " + strings.Join(parts, ", ") + " }"
			}
		default:
			p.fail(val, "%s: want a value or a mapping", st.Action)
			return st, false
		}
	}
	for k, v := range st.Args {
		as, ok := sp.args[k]
		if !ok {
			p.fail(key, "%s: unknown argument %q (%s)", st.Action, k, strings.Join(sortedKeys(sp.args), ", "))
			return st, false
		}
		if strings.Contains(v, "${") {
			continue // checked when it runs
		}
		if err := checkArg(as, v); err != nil {
			p.fail(key, "%s: %s: %v", st.Action, k, err)
			return st, false
		}
	}
	for _, r := range sp.required {
		if _, ok := st.Args[r]; !ok {
			p.fail(key, "%s: missing %s", st.Action, r)
			return st, false
		}
	}
	if f := st.Args["from"]; f != "" && f != "peer" && !(f == "echo" && st.Action == "expect_audio") && !known[f] && !strings.Contains(f, "${") {
		p.fail(key, "%s: from: unknown phone %q (or peer, echo)", st.Action, f)
		return st, false
	}
	return st, true
}

func checkArg(as argSpec, v string) error {
	switch as.kind {
	case kDur:
		if d, err := parseDur(v); err != nil || d < 0 {
			return errors.New("want a duration like 3s or 500ms")
		}
	case kInt:
		if _, err := strconv.Atoi(v); err != nil {
			return errors.New("want a whole number")
		}
	case kLine:
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 4 {
			return errors.New("want a line number 1 to 4")
		}
	case kBool:
		if _, err := strconv.ParseBool(v); err != nil {
			return errors.New("want true or false")
		}
	case kFloat:
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return errors.New("want a number")
		}
	case kEnum:
		for _, e := range as.enum {
			if v == e {
				return nil
			}
		}
		return fmt.Errorf("want one of %s", strings.Join(as.enum, ", "))
	}
	return nil
}

// parseDur accepts Go durations and bare numbers (seconds).
func parseDur(s string) (time.Duration, error) {
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return time.Duration(f * float64(time.Second)), nil
	}
	return time.ParseDuration(s)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
