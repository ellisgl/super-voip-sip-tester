package provision

import (
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// interpret turns merged settings into accounts and keys. Setting names come from the
// vendors' admin guides; they are matched case-insensitively.
func interpret(m *models.Model, s *Settings, r *Result) {
	switch m.Format {
	case models.FormatYealink:
		yealink(m, s, r)
	case models.FormatCisco:
		cisco(m, s, r)
	case models.FormatSPA:
		spa(m, s, r)
	case models.FormatAastra:
		aastra(m, s, r)
	case models.FormatGrandstream:
		grandstream(m, s, r)
	case models.FormatPanasonic:
		panasonic(m, s, r)
	case models.FormatPolycom:
		polycom(m, s, r)
	case models.FormatVTech:
		vtech(m, s, r)
	default:
		r.note("error", "", 0, "", "no interpreter for format %q", m.Format)
		return
	}
	checkAccounts(m, r)
	for _, st := range s.Unused() {
		r.Notes = append(r.Notes, Note{Level: "info", File: st.File, Line: st.Line, Key: st.Key, Message: "not used by the emulation"})
	}
}

func checkAccounts(m *models.Model, r *Result) {
	sort.Slice(r.Accounts, func(i, j int) bool { return r.Accounts[i].Index < r.Accounts[j].Index })
	enabled := 0
	for _, a := range r.Accounts {
		if !a.Enabled {
			continue
		}
		enabled++
		where := fmt.Sprintf("account %d", a.Index)
		if a.Index > m.Accounts {
			r.note("warn", "", 0, "", "%s: the %s has only %d accounts", where, m.DisplayName(), m.Accounts)
		}
		if a.User == "" {
			r.note("error", "", 0, "", "%s is enabled but has no user", where)
		}
		if a.Server == "" {
			r.note("error", "", 0, "", "%s has no server address", where)
		}
		if !a.HasPassword {
			r.note("warn", "", 0, "", "%s has no password", where)
		}
	}
	switch {
	case enabled == 0:
		r.note("error", "", 0, "", "no enabled account in the files")
	case enabled > 1:
		r.note("info", "", 0, "", "%d accounts enabled: the emulated phone registers account %d only", enabled, r.Account().Index)
	}
}

// acct gets or makes account i.
func acct(r *Result, i int) *Account {
	for j := range r.Accounts {
		if r.Accounts[j].Index == i {
			return &r.Accounts[j]
		}
	}
	r.Accounts = append(r.Accounts, Account{Index: i})
	return &r.Accounts[len(r.Accounts)-1]
}

func setPass(a *Account, p string) {
	a.Password, a.HasPassword = p, p != ""
}

// hostPort splits "host", "host:port" or "[v6]:port"; a scheme or ;params are dropped.
func hostPort(v string) (string, int) {
	v = strings.TrimSpace(v)
	for _, p := range []string{"sip:", "sips:"} {
		v = strings.TrimPrefix(v, p)
	}
	if i := strings.IndexAny(v, ";/"); i >= 0 {
		v = v[:i]
	}
	if h, p, err := net.SplitHostPort(v); err == nil {
		n, _ := strconv.Atoi(p)
		return h, n
	}
	return strings.Trim(v, "[]"), 0
}

// port reads a port setting into *dst (warns on a bad value).
func port(r *Result, s *Settings, key string, dst *int) {
	v, ok := s.Get(key)
	if !ok || v == "" {
		return
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 65535 {
		r.warnAt(s, key, "bad port %q", v)
		return
	}
	if n > 0 {
		*dst = n
	}
}

func atoi(v string) int { n, _ := strconv.Atoi(strings.TrimSpace(v)); return n }

// transport maps a vendor value through table (lower-cased keys); unknown values warn.
func transport(r *Result, s *Settings, key string, table map[string]string, dst *string) {
	v, ok := s.Get(key)
	if !ok || v == "" {
		return
	}
	t, ok := table[strings.ToLower(v)]
	switch {
	case !ok:
		r.warnAt(s, key, "unknown transport %q (UDP is used)", v)
	case t == "":
		r.warnAt(s, key, "transport %q is not emulated (UDP is used)", v)
	default:
		*dst = t
	}
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "yes", "true", "on", "enable", "enabled":
		return true
	}
	return false
}

// userOf: "1001@host" → "1001"; "sip:1001@host" → "1001".
func userOf(v string) string {
	v = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(v), "sip:"), "sips:")
	u, _, _ := strings.Cut(v, "@")
	return u
}

// addKey adds a key after checking it fits the model.
func addKey(m *models.Model, r *Result, s *Settings, src string, k config.Key) {
	max := m.LineKeys + m.Keys
	where := "the phone"
	if k.Module > 0 {
		if len(m.Modules) == 0 || k.Module > m.MaxModules {
			r.warnAt(s, src, "expansion module %d: the %s takes %d", k.Module, m.DisplayName(), m.MaxModules)
			return
		}
		// The largest module type that fits (the files don't say which one is attached).
		max = 0
		for _, md := range m.Modules {
			max = maxInt(max, md.TotalKeys())
		}
		where = fmt.Sprintf("module %d", k.Module)
	}
	if k.Index < 1 || k.Index > max {
		r.warnAt(s, src, "key %d: %s has %d keys", k.Index, where, max)
		return
	}
	for _, x := range r.Keys {
		if x.Module == k.Module && x.Index == k.Index {
			r.warnAt(s, src, "key %d of %s is set twice (the first is kept)", k.Index, where)
			return
		}
	}
	if err := config.ValidateKeys([]config.Key{k}); err != nil {
		r.warnAt(s, src, "%v", err)
		return
	}
	r.Keys = append(r.Keys, k)
}

// numbered finds the indexes of settings like prefix<N>suffix (e.g. "account.", ".enable").
func numbered(s *Settings, re *regexp.Regexp) []int {
	seen := map[int]bool{}
	var out []int
	for _, k := range s.Keys("") {
		if m := re.FindStringSubmatch(k); m != nil {
			n := atoi(m[1])
			if n > 0 && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	sort.Ints(out)
	return out
}

// ---- Yealink (y000000000000.cfg, <mac>.cfg) ----

var yealinkTransport = map[string]string{"0": "udp", "1": "tcp", "2": "tls", "3": ""}

// Yealink DSS key types (T2x admin guide).
var yealinkKinds = map[string]config.KeyKind{
	"5": config.KeyDND, "10": config.KeyPark, "12": config.KeyVoicemail, "13": config.KeySpeedDial,
	"14": config.KeyIntercom, "15": config.KeyLine, "16": config.KeyBLF,
}

func yealink(m *models.Model, s *Settings, r *Result) {
	for _, i := range numbered(s, regexp.MustCompile(`^account\.(\d+)\.`)) {
		p := fmt.Sprintf("account.%d.", i)
		a := acct(r, i)
		a.Enabled = truthy(s.Str(p + "enable"))
		a.User = s.Str(p + "user_name")
		a.AuthUser = s.Str(p + "auth_name")
		setPass(a, s.Str(p+"password"))
		a.DisplayName = s.Str(p + "display_name")
		a.Label = s.Str(p + "label")
		// Older firmware: sip_server_host/port; newer: sip_server.1.address/port.
		if v := s.Str(p + "sip_server.1.address"); v != "" {
			a.Server = v
			port(r, s, p+"sip_server.1.port", &a.Port)
		}
		if v := s.Str(p + "sip_server_host"); v != "" && a.Server == "" {
			a.Server = v
		}
		port(r, s, p+"sip_server_port", &a.Port)
		if a.Port == 0 {
			port(r, s, p+"sip_server.1.port", &a.Port)
		}
		transport(r, s, p+"transport", yealinkTransport, &a.Transport)
		if v := s.Str(p + "sip_server.1.expires"); v != "" {
			a.Expires = atoi(v)
		} else if v := s.Str(p + "expires"); v != "" {
			a.Expires = atoi(v)
		}
		s.Use(p+"register_mac", p+"register_line", p+"outbound_proxy_enable", p+"subscribe_mwi", p+"blf.blf_list_uri")
		if v := s.Str(p + "blf.blf_list_uri"); v != "" && i == 1 {
			r.BLFList = v
		}
	}
	yk := func(prefix string, module, index int) {
		t, ok := s.Get(prefix + "type")
		if !ok || t == "0" || t == "" {
			s.Use(prefix+"value", prefix+"line", prefix+"label", prefix+"pickup_value", prefix+"extension", prefix+"xml_phonebook")
			return
		}
		kind, known := yealinkKinds[t]
		if !known {
			r.warnAt(s, prefix+"type", "key type %s is not emulated", t)
			s.Use(prefix+"value", prefix+"line", prefix+"label", prefix+"pickup_value", prefix+"extension", prefix+"xml_phonebook")
			return
		}
		k := config.Key{Module: module, Index: index, Kind: kind, Value: s.Str(prefix + "value"), Label: s.Str(prefix + "label"), Pickup: s.Str(prefix + "pickup_value")}
		line := s.Str(prefix + "line")
		s.Use(prefix+"extension", prefix+"xml_phonebook")
		if kind == config.KeyLine {
			k.Value = line
			if k.Value == "" || k.Value == "0" {
				k.Value = strconv.Itoa(index)
			}
		}
		addKey(m, r, s, prefix+"type", k)
	}
	for _, i := range numbered(s, regexp.MustCompile(`^linekey\.(\d+)\.`)) {
		yk(fmt.Sprintf("linekey.%d.", i), 0, i)
	}
	for _, i := range numbered(s, regexp.MustCompile(`^memorykey\.(\d+)\.`)) {
		yk(fmt.Sprintf("memorykey.%d.", i), 0, m.LineKeys+i)
	}
	mods := map[[2]int]bool{}
	re := regexp.MustCompile(`^expansion_module\.(\d+)\.key\.(\d+)\.`)
	for _, k := range s.Keys("expansion_module.") {
		if x := re.FindStringSubmatch(k); x != nil {
			mods[[2]int{atoi(x[1]), atoi(x[2])}] = true
		}
	}
	for _, mk := range sortedPairs(mods) {
		yk(fmt.Sprintf("expansion_module.%d.key.%d.", mk[0], mk[1]), mk[0], mk[1])
	}
}

func sortedPairs(m map[[2]int]bool) [][2]int {
	out := make([][2]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}

// ---- Cisco 7940/7960 SIP firmware (SIPDefault.cnf, SIP<MAC>.cnf) ----

func cisco(m *models.Model, s *Settings, r *Result) {
	for i := 1; i <= 6; i++ {
		p := fmt.Sprintf("line%d_", i)
		name, ok := s.Get(p + "name")
		if !ok {
			continue
		}
		a := acct(r, i)
		a.User = name
		a.Enabled = name != "" && !strings.EqualFold(name, "UNPROVISIONED")
		a.AuthUser = s.Str(p + "authname")
		setPass(a, s.Str(p+"password"))
		a.DisplayName = s.Str(p + "displayname")
		a.Label = s.Str(p + "shortname")
		// proxyN_ goes with lineN; lines without their own proxy use proxy1.
		srv := s.Str(fmt.Sprintf("proxy%d_address", i))
		portKey := fmt.Sprintf("proxy%d_port", i)
		if srv == "" || strings.EqualFold(srv, "UNPROVISIONED") {
			srv, portKey = s.Str("proxy1_address"), "proxy1_port"
		}
		a.Server, a.Port = hostPort(srv)
		port(r, s, portKey, &a.Port)
		if v := s.Str("timer_register_expires"); v != "" {
			a.Expires = atoi(v)
		}
	}
	if v, ok := s.Get("transport"); ok && v != "" {
		var t string
		transport(r, s, "transport", map[string]string{"udp": "udp", "tcp": "tcp"}, &t)
		for i := range r.Accounts {
			r.Accounts[i].Transport = t
		}
	}
	s.Use("image", "image_version", "proxy_register", "phone_label", "messages_uri", "user_info", "nat_enable", "sip_retx", "sip_invite_retx")
	// Line keys follow the accounts: the SIP firmware has no BLF keys.
	for _, a := range r.Accounts {
		if a.Enabled && a.Index <= m.LineKeys {
			r.Keys = append(r.Keys, config.Key{Index: a.Index, Kind: config.KeyLine, Value: strconv.Itoa(a.Index), Label: a.Label})
		}
	}
}

// ---- Cisco SPA (spa504G.cfg + the files its Profile_Rule_B..D name) ----

var spaTransport = map[string]string{"udp": "udp", "tcp": "tcp", "tls": "tls", "auto": ""}

// spaFunc reads an Extended_Function / Unit_N_Key_N_ value: "fnc=blf+sd+cp;sub=1002@host;nme=Sales".
func spaFunc(v string) (config.Key, bool) {
	var fnc, sub, ext, nme string
	for _, part := range strings.Split(v, ";") {
		k, val, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch strings.ToLower(k) {
		case "fnc":
			fnc = strings.ToLower(val)
		case "sub":
			sub = val
		case "ext":
			ext = val
		case "nme":
			nme = val
		}
	}
	fns := map[string]bool{}
	for _, f := range strings.Split(fnc, "+") {
		fns[f] = true
	}
	k := config.Key{Label: nme}
	switch {
	case fns["blf"]:
		k.Kind, k.Value = config.KeyBLF, userOf(sub)
		if k.Value == "" {
			k.Value = userOf(ext)
		}
	case fns["prk"]:
		k.Kind, k.Value = config.KeyPark, userOf(sub)
	case fns["sd"]:
		k.Kind, k.Value = config.KeySpeedDial, userOf(ext)
		if k.Value == "" {
			k.Value = userOf(sub)
		}
	case fns["dnd"]:
		k.Kind = config.KeyDND
	default:
		return k, false
	}
	return k, true
}

func spa(m *models.Model, s *Settings, r *Result) {
	for i := 1; i <= 4; i++ {
		p := fmt.Sprintf("_%d_", i)
		if _, ok := s.Lookup("User_ID" + p); !ok {
			if _, ok := s.Lookup("Proxy" + p); !ok {
				continue
			}
		}
		a := acct(r, i)
		en, has := s.Get("Line_Enable" + p)
		a.Enabled = !has || truthy(en)
		a.User = s.Str("User_ID" + p)
		a.AuthUser = s.Str("Auth_ID" + p)
		setPass(a, s.Str("Password"+p))
		a.DisplayName = s.Str("Display_Name" + p)
		a.Label = s.Str("Short_Name" + p)
		a.Server, a.Port = hostPort(s.Str("Proxy" + p))
		if a.Port == 0 {
			port(r, s, "SIP_Proxy_Port"+p, &a.Port) // not a real SPA setting; some templates use it
		}
		transport(r, s, "SIP_Transport"+p, spaTransport, &a.Transport)
		a.Expires = atoi(s.Str("Register_Expires" + p))
		if a.User == "" {
			a.Enabled = false
		}
		s.Use("SIP_Port"+p, "Use_Auth_ID"+p, "Register"+p, "Make_Call_Without_Reg"+p, "Ans_Call_Without_Reg"+p, "Outbound_Proxy"+p, "Use_Outbound_Proxy"+p)
	}
	// Line keys: Extension_N_ is the account ("1".."4") or "Disabled"; a disabled line
	// key with an Extended_Function is a BLF/speed-dial key.
	for i := 1; i <= m.LineKeys; i++ {
		p := fmt.Sprintf("_%d_", i)
		ext, hasExt := s.Get("Extension" + p)
		fn := s.Str("Extended_Function" + p)
		s.Use("Short_Name" + p)
		switch {
		case fn != "" && (strings.EqualFold(ext, "disabled") || !hasExt):
			k, ok := spaFunc(fn)
			if !ok {
				r.warnAt(s, "Extended_Function"+p, "function %q is not emulated", fn)
				continue
			}
			k.Index = i
			if k.Label == "" {
				k.Label = s.Str("Short_Name" + p)
			}
			addKey(m, r, s, "Extended_Function"+p, k)
		case hasExt && !strings.EqualFold(ext, "disabled"):
			addKey(m, r, s, "Extension"+p, config.Key{Index: i, Kind: config.KeyLine, Value: ext, Label: s.Str("Short_Name" + p)})
		}
	}
	re := regexp.MustCompile(`^unit_(\d+)_key_(\d+)_$`)
	for _, k := range s.Keys("unit_") {
		x := re.FindStringSubmatch(k)
		if x == nil {
			continue
		}
		v := s.Str(k)
		if v == "" {
			continue
		}
		key, ok := spaFunc(v)
		if !ok {
			r.warnAt(s, k, "function %q is not emulated", v)
			continue
		}
		key.Module, key.Index = atoi(x[1]), atoi(x[2])
		addKey(m, r, s, k, key)
	}
	s.Use("Profile_Rule", "Profile_Rule_B", "Profile_Rule_C", "Profile_Rule_D", "Provision_Enable", "Resync_On_Reset", "Resync_Periodic", "Station_Name")
}

// spaRules returns the next files a SPA profile names (Profile_Rule_B..D).
func spaRules(s *Settings) []string {
	var out []string
	for _, k := range []string{"Profile_Rule", "Profile_Rule_B", "Profile_Rule_C", "Profile_Rule_D"} {
		if st, ok := s.Lookup(k); ok && strings.TrimSpace(st.Value) != "" {
			v := strings.TrimSpace(st.Value)
			// "[--key $B --uid user --pwd pass ] url": drop the options.
			if strings.HasPrefix(v, "[") {
				if i := strings.Index(v, "]"); i >= 0 {
					v = strings.TrimSpace(v[i+1:])
				}
			}
			out = append(out, v)
		}
	}
	return out
}

// ---- Aastra (aastra.cfg, <model>.cfg, <MAC>.cfg) ----

var aastraTransport = map[string]string{"0": "udp", "1": "udp", "2": "tcp", "4": "tls"}

var aastraKinds = map[string]config.KeyKind{
	"line": config.KeyLine, "blf": config.KeyBLF, "speeddial": config.KeySpeedDial, "park": config.KeyPark,
	"dnd": config.KeyDND, "intercom": config.KeyIntercom, "voicemail": config.KeyVoicemail, "presence": config.KeyPresence,
	"blf/xfer": config.KeyBLF, "speeddial/xfer": config.KeySpeedDial,
}

func aastra(m *models.Model, s *Settings, r *Result) {
	gHost, gPort := hostPort(s.Str("sip proxy ip"))
	port(r, s, "sip proxy port", &gPort)
	var tr string
	transport(r, s, "sip transport protocol", aastraTransport, &tr)
	gReg := s.Str("sip registrar ip")
	s.Use("sip registrar port")
	for _, i := range numbered(s, regexp.MustCompile(`^sip line(\d+) `)) {
		p := fmt.Sprintf("sip line%d ", i)
		a := acct(r, i)
		a.User = s.Str(p + "user name")
		a.Enabled = a.User != ""
		a.AuthUser = s.Str(p + "auth name")
		setPass(a, s.Str(p+"password"))
		a.DisplayName = s.Str(p + "display name")
		a.Label = s.Str(p + "screen name")
		a.Server, a.Port = gHost, gPort
		if v := s.Str(p + "proxy ip"); v != "" {
			a.Server, a.Port = hostPort(v)
			port(r, s, p+"proxy port", &a.Port)
		}
		if a.Server == "" {
			a.Server, _ = hostPort(gReg)
		}
		if v := s.Str(p + "registrar ip"); v != "" && a.Server == "" {
			a.Server, _ = hostPort(v)
		}
		s.Use(p+"registrar port", p+"screen name 2", p+"vmail", p+"mode")
		a.Transport = tr
	}
	ak := func(prefix string, module, index int) {
		t, ok := s.Get(prefix + " type")
		if !ok || t == "" || strings.EqualFold(t, "none") || strings.EqualFold(t, "empty") {
			s.Use(prefix+" value", prefix+" label", prefix+" line", prefix+" states")
			return
		}
		kind, known := aastraKinds[strings.ToLower(t)]
		if !known {
			r.warnAt(s, prefix+" type", "key type %q is not emulated", t)
			s.Use(prefix+" value", prefix+" label", prefix+" line", prefix+" states")
			return
		}
		k := config.Key{Module: module, Index: index, Kind: kind, Value: s.Str(prefix + " value"), Label: s.Str(prefix + " label")}
		line := s.Str(prefix + " line")
		s.Use(prefix + " states")
		if kind == config.KeyLine {
			k.Value = line
			if k.Value == "" {
				k.Value = "1"
			}
		}
		addKey(m, r, s, prefix+" type", k)
	}
	for _, i := range numbered(s, regexp.MustCompile(`^prgkey(\d+) `)) {
		ak(fmt.Sprintf("prgkey%d", i), 0, m.LineKeys+i)
	}
	for _, i := range numbered(s, regexp.MustCompile(`^softkey(\d+) `)) {
		ak(fmt.Sprintf("softkey%d", i), 0, m.LineKeys+i)
	}
	re := regexp.MustCompile(`^expmod(\d+) key(\d+) `)
	mods := map[[2]int]bool{}
	for _, k := range s.Keys("expmod") {
		if x := re.FindStringSubmatch(k); x != nil {
			mods[[2]int{atoi(x[1]), atoi(x[2])}] = true
		}
	}
	for _, mk := range sortedPairs(mods) {
		ak(fmt.Sprintf("expmod%d key%d", mk[0], mk[1]), mk[0], mk[1])
	}
}

// ---- Grandstream (cfg<mac>.xml with P-values) ----

// Grandstream account P-values: account 1 has its own numbers; account 2 starts at 401.
var gsAccounts = []struct{ active, server, user, auth, pass, display, name, transport, expire string }{
	{"P271", "P47", "P35", "P36", "P34", "P3", "P270", "P130", "P32"},
	{"P401", "P402", "P404", "P405", "P406", "P407", "P417", "P448", "P412"},
}

var gsTransport = map[string]string{"0": "udp", "1": "tcp", "2": "tls"}

// Multi-purpose key modes (GXP21xx 1.0.8.x).
var gsKinds = map[string]config.KeyKind{
	"0": config.KeySpeedDial, "1": config.KeyBLF, "2": config.KeyPresence, "3": config.KeyBLF,
	"4": config.KeySpeedDial, "6": config.KeyVoicemail, "9": config.KeyPark, "10": config.KeyIntercom,
}

func grandstream(m *models.Model, s *Settings, r *Result) {
	for i, p := range gsAccounts {
		if _, ok := s.Lookup(p.user); !ok {
			if _, ok := s.Lookup(p.server); !ok {
				continue
			}
		}
		a := acct(r, i+1)
		act, has := s.Get(p.active)
		a.User = s.Str(p.user)
		a.Enabled = (!has || truthy(act)) && a.User != ""
		a.AuthUser = s.Str(p.auth)
		setPass(a, s.Str(p.pass))
		a.DisplayName = s.Str(p.display)
		a.Label = s.Str(p.name)
		a.Server, a.Port = hostPort(s.Str(p.server))
		transport(r, s, p.transport, gsTransport, &a.Transport)
		if v := atoi(s.Str(p.expire)); v > 0 {
			a.Expires = v * 60 // minutes
		}
	}
	for n := 1; n <= m.Keys; n++ {
		mode, acc := fmt.Sprintf("P%d", 322+n), fmt.Sprintf("P%d", 301+3*(n-1))
		name, val := fmt.Sprintf("P%d", 302+3*(n-1)), fmt.Sprintf("P%d", 303+3*(n-1))
		v, ok := s.Get(mode)
		s.Use(acc, name, val)
		if !ok || s.Str(val) == "" {
			continue
		}
		kind, known := gsKinds[v]
		if !known {
			r.warnAt(s, mode, "multi-purpose key mode %s is not emulated", v)
			continue
		}
		addKey(m, r, s, mode, config.Key{Index: m.LineKeys + n, Kind: kind, Value: s.Str(val), Label: s.Str(name)})
	}
	for _, k := range s.Keys("p6") {
		if len(k) == 5 {
			r.warnAt(s, k, "extension module keys in Grandstream files are not read yet")
			break
		}
	}
	s.Use("P237", "P212", "P192", "P194", "P145", "P1")
}

// ---- Panasonic (Config<MODEL>.cfg, <mac>.cfg) ----

var panaTransport = map[string]string{"0": "udp", "1": "tcp", "2": "tls", "udp": "udp", "tcp": "tcp", "tls": "tls"}

var panaKinds = map[string]config.KeyKind{
	"x_panasonic_iptel_line": config.KeyLine, "x_panasonic_iptel_blf": config.KeyBLF,
	"x_panasonic_iptel_onetouch": config.KeySpeedDial, "x_panasonic_iptel_dnd": config.KeyDND,
	"x_panasonic_iptel_park": config.KeyPark, "x_panasonic_iptel_voicemail": config.KeyVoicemail,
	"x_panasonic_iptel_intercom": config.KeyIntercom,
}

func panasonic(m *models.Model, s *Settings, r *Result) {
	for _, i := range numbered(s, regexp.MustCompile(`^(?:phone_number|sip_uri|sip_authid)_(\d+)$`)) {
		p := fmt.Sprintf("_%d", i)
		a := acct(r, i)
		a.User = s.Str("PHONE_NUMBER" + p)
		if u := userOf(s.Str("SIP_URI" + p)); u != "" {
			a.User = u
		}
		a.Enabled = a.User != ""
		a.AuthUser = s.Str("SIP_AUTHID" + p)
		setPass(a, s.Str("SIP_PASS"+p))
		a.DisplayName = s.Str("DISPLAY_NAME" + p)
		a.Label = s.Str("LINE_LABEL" + p)
		if v := s.Str("SIP_RGSTR_ADDR" + p); v != "" {
			a.Server, a.Port = hostPort(v)
			port(r, s, "SIP_RGSTR_PORT"+p, &a.Port)
		}
		if v := s.Str("SIP_PRXY_ADDR" + p); v != "" && a.Server == "" {
			a.Server, a.Port = hostPort(v)
			port(r, s, "SIP_PRXY_PORT"+p, &a.Port)
		}
		s.Use("SIP_PRXY_ADDR"+p, "SIP_PRXY_PORT"+p, "SIP_SVCDOMAIN"+p, "SIP_PRSNC_ADDR"+p, "SIP_PRSNC_PORT"+p)
		transport(r, s, "SIP_TRANSPORT"+p, panaTransport, &a.Transport)
		a.Expires = atoi(s.Str("REG_EXPIRE_TIME" + p))
	}
	for _, i := range numbered(s, regexp.MustCompile(`^flex_button_facility_act(\d+)$`)) {
		act := s.Str(fmt.Sprintf("FLEX_BUTTON_FACILITY_ACT%d", i))
		arg := s.Str(fmt.Sprintf("FLEX_BUTTON_FACILITY_ARG%d", i))
		label := s.Str(fmt.Sprintf("FLEX_BUTTON_LABEL%d", i))
		if act == "" || strings.EqualFold(act, "X_PANASONIC_IPTEL_NONE") {
			continue
		}
		kind, known := panaKinds[strings.ToLower(act)]
		if !known {
			r.warnAt(s, fmt.Sprintf("FLEX_BUTTON_FACILITY_ACT%d", i), "key function %s is not emulated", act)
			continue
		}
		addKey(m, r, s, fmt.Sprintf("FLEX_BUTTON_FACILITY_ACT%d", i), config.Key{Index: i, Kind: kind, Value: arg, Label: label})
	}
	s.Use("CFG_STANDARD_FILE_PATH", "CFG_PRODUCT_FILE_PATH", "CFG_MASTER_FILE_PATH", "CFG_CYCLIC", "CFG_RESYNC_FROM_SIP", "OPTION66_ENABLE", "OPTION159_PRIORITY", "OPTION160_PRIORITY")
}

// ---- Polycom (<mac>.cfg / 000000000000.cfg master + CONFIG_FILES) ----

var polyTransport = map[string]string{"udponly": "udp", "tcponly": "tcp", "tls": "tls", "tcppreferred": "tcp", "dnsnaptr": ""}

func polycom(m *models.Model, s *Settings, r *Result) {
	gHost, gPort := hostPort(s.Str("voIpProt.server.1.address"))
	port(r, s, "voIpProt.server.1.port", &gPort)
	var gTr string
	transport(r, s, "voIpProt.server.1.transport", polyTransport, &gTr)
	for _, i := range numbered(s, regexp.MustCompile(`^reg\.(\d+)\.`)) {
		p := fmt.Sprintf("reg.%d.", i)
		a := acct(r, i)
		a.User = userOf(s.Str(p + "address"))
		a.Enabled = a.User != ""
		a.AuthUser = s.Str(p + "auth.userId")
		setPass(a, s.Str(p+"auth.password"))
		a.DisplayName = s.Str(p + "displayName")
		a.Label = s.Str(p + "label")
		a.Server, a.Port, a.Transport = gHost, gPort, gTr
		if v := s.Str(p + "server.1.address"); v != "" {
			a.Server, a.Port = hostPort(v)
			port(r, s, p+"server.1.port", &a.Port)
			transport(r, s, p+"server.1.transport", polyTransport, &a.Transport)
		}
		a.Expires = atoi(s.Str(p + "server.1.expires"))
		s.Use(p+"type", p+"lineKeys", p+"outboundProxy.address")
	}
	lines := 0
	for _, a := range r.Accounts {
		if a.Enabled {
			lines++
			r.Keys = append(r.Keys, config.Key{Index: lines, Kind: config.KeyLine, Value: strconv.Itoa(a.Index), Label: a.Label})
		}
	}
	// attendant.resourceList.N: BLF keys after the line keys.
	for _, i := range numbered(s, regexp.MustCompile(`^attendant\.resourcelist\.(\d+)\.`)) {
		p := fmt.Sprintf("attendant.resourceList.%d.", i)
		addr := userOf(s.Str(p + "address"))
		label := s.Str(p + "label")
		s.Use(p + "type")
		if addr == "" {
			continue
		}
		addKey(m, r, s, p+"address", config.Key{Index: lines + i, Kind: config.KeyBLF, Value: addr, Label: label})
	}
	if v := s.Str("attendant.uri"); v != "" {
		r.BLFList = v
	}
	s.Use("APP_FILE_PATH", "CONFIG_FILES", "MISC_FILES", "LOG_FILE_DIRECTORY", "OVERRIDES_DIRECTORY", "CONTACTS_DIRECTORY",
		"LICENSE_DIRECTORY", "USER_PROFILES_DIRECTORY", "CALL_LISTS_DIRECTORY", "COREFILE_DIRECTORY", "msg.mwi.1.subscribe", "msg.mwi.1.callBackMode", "msg.mwi.1.callBack")
}

// polycomFiles returns the CONFIG_FILES of a master file, with the MAC filled in.
func polycomFiles(s *Settings, mac string) []string {
	st, ok := s.Lookup("CONFIG_FILES")
	if !ok {
		return nil
	}
	var out []string
	for _, f := range strings.Split(st.Value, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		out = append(out, strings.ReplaceAll(f, "[PHONE_MAC_ADDRESS]", strings.ToLower(models.NormalizeMAC(mac))))
	}
	return out
}

// ---- VTech (<MODEL>.cfg, <MODEL>_<MAC>.cfg) ----

var vtechTransport = map[string]string{"udp": "udp", "tcp": "tcp", "tls": "tls"}

var vtechKinds = map[string]config.KeyKind{
	"line": config.KeyLine, "blf": config.KeyBLF, "speed_dial": config.KeySpeedDial, "quick_dial": config.KeySpeedDial,
	"dnd": config.KeyDND, "voicemail": config.KeyVoicemail, "park": config.KeyPark, "call_park": config.KeyPark,
	"intercom": config.KeyIntercom, "presence": config.KeyPresence,
}

func vtech(m *models.Model, s *Settings, r *Result) {
	for _, i := range numbered(s, regexp.MustCompile(`^sip_account\.(\d+)\.`)) {
		p := fmt.Sprintf("sip_account.%d.", i)
		a := acct(r, i)
		en, has := s.Get(p + "sip_account_enable")
		a.User = s.Str(p + "user_id")
		a.Enabled = (!has || truthy(en)) && a.User != ""
		a.AuthUser = s.Str(p + "authentication_name")
		setPass(a, s.Str(p+"authentication_access_password"))
		a.DisplayName = s.Str(p + "display_name")
		a.Label = s.Str(p + "label")
		a.Server, a.Port = hostPort(s.Str(p + "primary_sip_server_address"))
		port(r, s, p+"primary_sip_server_port", &a.Port)
		if a.Server == "" {
			a.Server, a.Port = hostPort(s.Str(p + "primary_registration_server_address"))
			port(r, s, p+"primary_registration_server_port", &a.Port)
		}
		s.Use(p+"primary_registration_server_address", p+"primary_registration_server_port")
		transport(r, s, p+"transport_mode", vtechTransport, &a.Transport)
		a.Expires = atoi(s.Str(p + "primary_registration_expires"))
	}
	for _, i := range numbered(s, regexp.MustCompile(`^pfk\.(\d+)\.`)) {
		p := fmt.Sprintf("pfk.%d.", i)
		f := s.Str(p + "feature")
		val, label, accn := s.Str(p+"value"), s.Str(p+"label"), s.Str(p+"account")
		if f == "" || strings.EqualFold(f, "none") {
			continue
		}
		kind, known := vtechKinds[strings.ToLower(f)]
		if !known {
			r.warnAt(s, p+"feature", "key feature %q is not emulated", f)
			continue
		}
		if kind == config.KeyLine {
			val = accn
			if val == "" {
				val = "1"
			}
		}
		addKey(m, r, s, p+"feature", config.Key{Index: m.LineKeys + i, Kind: kind, Value: val, Label: label})
	}
	// Line keys follow the accounts.
	for _, a := range r.Accounts {
		if a.Enabled && a.Index <= m.LineKeys {
			r.Keys = append(r.Keys, config.Key{Index: a.Index, Kind: config.KeyLine, Value: strconv.Itoa(a.Index), Label: a.Label})
		}
	}
	s.Use("provisioning.server_address", "provisioning.dhcp_option_enable", "provisioning.resync_mode")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
