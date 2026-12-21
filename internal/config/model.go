// Package config holds the app's settings model: connection profiles, accounts,
// phone slots and workspaces (PLAN.md §3). Everything is stored as TOML; passwords
// live in a Secrets store (the OS keychain), never in the TOML files.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Version of the on-disk format; bump it and add a migration when the format changes.
const Version = 1

// Transport is how a phone reaches its SIP server.
type Transport string

// The SIP transports.
const (
	UDP Transport = "udp"
	TCP Transport = "tcp"
	TLS Transport = "tls"
	WS  Transport = "ws"
	WSS Transport = "wss"
)

// Transports lists the transports, in UI order.
var Transports = []Transport{UDP, TCP, TLS, WS, WSS}

// MediaMode is how a phone carries audio: plain RTP, SDES-SRTP or WebRTC (DTLS-SRTP, ICE).
type MediaMode string

const (
	MediaRTP    MediaMode = "rtp"    // plain RTP/AVP
	MediaSDES   MediaMode = "sdes"   // SDES-SRTP (RTP/SAVP, a=crypto)
	MediaWebRTC MediaMode = "webrtc" // ICE + DTLS-SRTP + AVPF + rtcp-mux
)

// MediaModes lists the media modes, in UI order.
var MediaModes = []MediaMode{MediaRTP, MediaSDES, MediaWebRTC}

// DTMFMode is how a phone sends DTMF by default (it always detects all three).
type DTMFMode string

const (
	DTMFRFC4733 DTMFMode = "rfc4733" // RTP telephone-event packets
	DTMFInband  DTMFMode = "inband"  // audio tones
	DTMFInfo    DTMFMode = "info"    // SIP INFO, application/dtmf-relay
)

// DTMFModes lists the ways to send DTMF, in UI order.
var DTMFModes = []DTMFMode{DTMFRFC4733, DTMFInband, DTMFInfo}

// Valid reports whether m is a known DTMF mode ("" means the default).
func (m DTMFMode) Valid() bool { return m == "" || slices.Contains(DTMFModes, m) }

// Lookup is how the server address is found.
type Lookup string

const (
	LookupHost  Lookup = ""      // Server is a host name or IP, used with Port (A/AAAA only)
	LookupSRV   Lookup = "srv"   // Server is a SIP domain: DNS SRV (_sip._udp, _sips._tcp, ...)
	LookupNAPTR Lookup = "naptr" // Server is a SIP domain: NAPTR, then SRV (RFC 3263)
)

// Lookups lists the server lookups (host, SRV, NAPTR), in UI order.
var Lookups = []Lookup{LookupHost, LookupSRV, LookupNAPTR}

// IPFamily restricts signalling and media to one IP version.
type IPFamily string

// The IP families a phone may use; IPAuto lets the lookup decide.
const (
	IPAuto IPFamily = ""
	IPv4   IPFamily = "ipv4"
	IPv6   IPFamily = "ipv6"
)

// IPFamilies lists the IP families, in UI order.
var IPFamilies = []IPFamily{IPAuto, IPv4, IPv6}

// MinSessionTimer is the smallest Session-Expires allowed by RFC 4028 (Min-SE floor).
const MinSessionTimer = 90

// DefaultCodecs is the offer order used when a profile does not list codecs.
var DefaultCodecs = []string{"opus", "g722", "pcmu", "pcma", "g729"}

// Profile describes how to reach a PBX: where, over what, with which media.
type Profile struct {
	ID        string    `toml:"id" json:"id"`
	Name      string    `toml:"name" json:"name"`
	Server    string    `toml:"server" json:"server"`                            // PBX host name or IP
	Port      int       `toml:"port,omitempty" json:"port"`                      // 0 = transport default
	Transport Transport `toml:"transport" json:"transport"`                      // udp|tcp|tls|ws|wss
	WSPath    string    `toml:"ws_path,omitempty" json:"wsPath"`                 // WebSocket path (Asterisk: /ws, FreeSWITCH: /)
	Media     MediaMode `toml:"media" json:"media"`                              // rtp|sdes|webrtc
	Codecs    []string  `toml:"codecs,omitempty" json:"codecs"`                  // offer order; empty = DefaultCodecs
	CAFile    string    `toml:"ca_file,omitempty" json:"caFile"`                 // extra trusted CA (PEM) for TLS/WSS
	Insecure  bool      `toml:"tls_insecure,omitempty" json:"tlsInsecure"`       // skip certificate verification
	BindIP    string    `toml:"bind_ip,omitempty" json:"bindIp"`                 // local address; "" = picked from the route to Server
	Expiry    int       `toml:"register_expiry,omitempty" json:"registerExpiry"` // seconds; 0 = 300
	DTMFMode  DTMFMode  `toml:"dtmf_mode,omitempty" json:"dtmfMode"`             // rfc4733|inband|info; "" = rfc4733

	// Routing (Phase 3)
	Lookup    Lookup   `toml:"lookup,omitempty" json:"lookup"`                // ""|srv|naptr
	DNSServer string   `toml:"dns_server,omitempty" json:"dnsServer"`         // "ip[:port]" for lookups; "" = system resolver
	Proxy     string   `toml:"outbound_proxy,omitempty" json:"outboundProxy"` // "host[:port]": send every request there
	IPFamily  IPFamily `toml:"ip_family,omitempty" json:"ipFamily"`           // ""|ipv4|ipv6
	// TLS (TLS and WSS)
	ClientCert    string `toml:"tls_client_cert,omitempty" json:"tlsClientCert"` // PEM certificate (chain) file
	ClientKey     string `toml:"tls_client_key,omitempty" json:"tlsClientKey"`   // PEM private key file
	TLSServerName string `toml:"tls_server_name,omitempty" json:"tlsServerName"` // SNI and name to verify; "" = the server name
	// WebRTC ICE
	ICEServers   []string `toml:"ice_servers,omitempty" json:"iceServers"`      // stun:host[:port], turn:host[:port][?transport=udp|tcp]
	ICERelayOnly bool     `toml:"ice_relay_only,omitempty" json:"iceRelayOnly"` // gather TURN relay candidates only
	// Calls
	SessionTimer int `toml:"session_timer,omitempty" json:"sessionTimer"` // RFC 4028 Session-Expires seconds; 0 = off
}

// Account is a SIP identity on a PBX. The password is kept in Secrets under the account ID.
type Account struct {
	ID          string `toml:"id" json:"id"`
	Name        string `toml:"name" json:"name"`
	User        string `toml:"user" json:"user"`                    // From/To user (extension)
	AuthUser    string `toml:"auth_user,omitempty" json:"authUser"` // digest username; "" = User
	DisplayName string `toml:"display_name,omitempty" json:"displayName"`
	Domain      string `toml:"domain,omitempty" json:"domain"` // SIP domain; "" = profile server
}

// PhoneSlot is one phone in a workspace: which profile and account it uses.
type PhoneSlot struct {
	ID         string `toml:"id" json:"id"`
	Name       string `toml:"name" json:"name"`
	ProfileID  string `toml:"profile" json:"profileId"`
	AccountID  string `toml:"account" json:"accountId"`
	Lines      int    `toml:"lines" json:"lines"` // simultaneous calls, 1..4
	AutoAnswer bool   `toml:"auto_answer,omitempty" json:"autoAnswer"`
	EarlyMedia bool   `toml:"early_media,omitempty" json:"earlyMedia"` // send 183 + audio while ringing
	Audio      Audio  `toml:"audio,omitempty" json:"audio"`

	// Emulated phone (Phase 6). Model "" is a generic phone: the rest is ignored.
	Model        string       `toml:"model,omitempty" json:"model"`               // internal/models ID
	MAC          string       `toml:"mac,omitempty" json:"mac"`                   // aa:bb:cc:dd:ee:ff
	ModuleType   string       `toml:"module_type,omitempty" json:"moduleType"`    // expansion module ID; "" = the model's first
	Modules      int          `toml:"modules,omitempty" json:"modules"`           // expansion modules attached
	Setup        Setup        `toml:"setup,omitempty" json:"setup"`               // "" manual | provisioned
	Keys         []Key        `toml:"keys,omitempty" json:"keys"`                 // manual key assignments
	BLFList      string       `toml:"blf_list,omitempty" json:"blfList"`          // RFC 4662 list URI for BLF keys ("" = one SUBSCRIBE per key)
	Provisioning Provisioning `toml:"provisioning,omitempty" json:"provisioning"` // Setup = provisioned
}

// Audio is a phone's optional real audio (Phase 5). The zero value is the default: the
// ID beacon out, the analyzer in, no devices touched.
type Audio struct {
	Source    string `toml:"source,omitempty" json:"source"`        // "" or tone (beacon) | silence | wav | mic
	WAVFile   string `toml:"wav_file,omitempty" json:"wavFile"`     // source = wav (loops)
	Input     string `toml:"input,omitempty" json:"input"`          // source = mic: device name, "" = default
	Speaker   bool   `toml:"speaker,omitempty" json:"speaker"`      // play what the lines receive
	Output    string `toml:"output,omitempty" json:"output"`        // speaker device name, "" = default
	Record    bool   `toml:"record,omitempty" json:"record"`        // record each call (stereo WAV: left sent, right received)
	RecordDir string `toml:"record_dir,omitempty" json:"recordDir"` // "" = <config>/recordings
}

// Validate checks the audio settings of a phone.
func (a Audio) Validate() error {
	switch a.Source {
	case "", "tone", "silence", "mic":
	case "wav":
		if strings.TrimSpace(a.WAVFile) == "" {
			return errors.New("audio: choose a WAV file to send")
		}
	default:
		return fmt.Errorf("audio: unknown source %q (tone, silence, wav, mic)", a.Source)
	}
	return nil
}

// Workspace is a named, saved set of phones.
type Workspace struct {
	Version int         `toml:"version" json:"version"`
	Name    string      `toml:"name" json:"name"`
	Phones  []PhoneSlot `toml:"phones" json:"phones"`
}

// MaxLines is the most lines (simultaneous calls) one phone has.
const MaxLines = 4

// Valid reports whether t is a known transport.
func (t Transport) Valid() bool { return slices.Contains(Transports, t) }

// Valid reports whether l is a known lookup.
func (l Lookup) Valid() bool { return slices.Contains(Lookups, l) }

// Valid reports whether f is a known IP family.
func (f IPFamily) Valid() bool { return slices.Contains(IPFamilies, f) }

// Valid reports whether m is a known media mode.
func (m MediaMode) Valid() bool { return slices.Contains(MediaModes, m) }

// DefaultPort is the port used when a profile does not set one.
func (t Transport) DefaultPort() int {
	switch t {
	case TLS:
		return 5061
	case WS:
		return 80
	case WSS:
		return 443
	}
	return 5060
}

// Secure reports whether the signalling transport is encrypted.
func (t Transport) Secure() bool { return t == TLS || t == WSS }

// EffectivePort is the server port, or the transport's default when none is set.
func (p Profile) EffectivePort() int {
	if p.Port > 0 {
		return p.Port
	}
	return p.Transport.DefaultPort()
}

// EffectiveCodecs is the codec list, or the default one when none is set.
func (p Profile) EffectiveCodecs() []string {
	if len(p.Codecs) == 0 {
		return slices.Clone(DefaultCodecs)
	}
	return slices.Clone(p.Codecs)
}

// EffectiveWSPath is the WebSocket path (WS/WSS), with a leading slash; "/" by default.
func (p Profile) EffectiveWSPath() string {
	if p.WSPath == "" {
		return "/"
	}
	if !strings.HasPrefix(p.WSPath, "/") {
		return "/" + p.WSPath
	}
	return p.WSPath
}

// EffectiveExpiry is the REGISTER expiry in seconds, or the default.
func (p Profile) EffectiveExpiry() int {
	if p.Expiry <= 0 {
		return 300
	}
	return p.Expiry
}

// EffectiveDTMFMode is the DTMF mode, RFC 4733 by default.
func (p Profile) EffectiveDTMFMode() DTMFMode {
	if p.DTMFMode == "" {
		return DTMFRFC4733
	}
	return p.DTMFMode
}

// Validate checks a profile before it is saved.
func (p Profile) Validate() error {
	var errs []string
	if strings.TrimSpace(p.Name) == "" {
		errs = append(errs, "name is required")
	}
	if strings.TrimSpace(p.Server) == "" {
		errs = append(errs, "server is required")
	}
	if !p.Transport.Valid() {
		errs = append(errs, fmt.Sprintf("transport %q is not one of udp, tcp, tls, ws, wss", p.Transport))
	}
	if !p.Media.Valid() {
		errs = append(errs, fmt.Sprintf("media %q is not one of rtp, sdes, webrtc", p.Media))
	}
	if !p.DTMFMode.Valid() {
		errs = append(errs, fmt.Sprintf("dtmf mode %q is not one of rfc4733, inband, info", p.DTMFMode))
	}
	if p.Port < 0 || p.Port > 65535 {
		errs = append(errs, "port must be 0..65535")
	}
	if !p.Lookup.Valid() {
		errs = append(errs, fmt.Sprintf("lookup %q is not one of srv, naptr (or empty)", p.Lookup))
	} else if p.Lookup != LookupHost {
		if net.ParseIP(p.Server) != nil {
			errs = append(errs, "DNS lookup needs a domain name as server, not an IP address")
		}
		if p.Lookup == LookupSRV && (p.Transport == WS || p.Transport == WSS) {
			errs = append(errs, "there are no SRV records for SIP over WebSocket: use a fixed server")
		}
	}
	if !p.IPFamily.Valid() {
		errs = append(errs, fmt.Sprintf("IP family %q is not one of ipv4, ipv6 (or empty)", p.IPFamily))
	}
	if p.DNSServer != "" {
		if _, _, err := SplitHostPort(p.DNSServer, 53); err != nil || net.ParseIP(hostOnly(p.DNSServer)) == nil {
			errs = append(errs, "DNS server must be an IP address with an optional port")
		}
	}
	if p.Proxy != "" {
		if _, _, err := SplitHostPort(p.Proxy, 0); err != nil {
			errs = append(errs, "outbound proxy: "+err.Error())
		}
	}
	if (p.ClientCert == "") != (p.ClientKey == "") {
		errs = append(errs, "a TLS client certificate needs both the certificate and the key file")
	}
	for _, u := range p.ICEServers {
		if err := validICEURL(u); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if p.ICERelayOnly && !slices.ContainsFunc(p.ICEServers, func(u string) bool { return strings.HasPrefix(u, "turn") }) {
		errs = append(errs, "relay-only ICE needs a turn: server")
	}
	if p.SessionTimer != 0 && p.SessionTimer < MinSessionTimer {
		errs = append(errs, fmt.Sprintf("session timer must be 0 (off) or at least %d seconds", MinSessionTimer))
	}
	// SDES over a non-TLS transport is allowed (some PBXs accept it); the UI warns
	// that the keys then travel in clear text.
	if len(errs) > 0 {
		return fmt.Errorf("profile %q: %s", p.Name, strings.Join(errs, "; "))
	}
	return nil
}

// EffectiveAuthUser is the digest user name: AuthUser, or User when it is empty.
func (a Account) EffectiveAuthUser() string {
	if a.AuthUser == "" {
		return a.User
	}
	return a.AuthUser
}

// Validate checks an account before it is saved.
func (a Account) Validate() error {
	if strings.TrimSpace(a.User) == "" {
		return fmt.Errorf("account %q: user is required", a.Name)
	}
	return nil
}

// EffectiveLines is the slot's line count, between 1 and MaxLines.
func (s PhoneSlot) EffectiveLines() int {
	return min(max(s.Lines, 1), MaxLines)
}

// SplitHostPort splits "host", "host:port", "[v6]" or "[v6]:port"; a missing port gives def.
func SplitHostPort(hp string, def int) (string, int, error) {
	hp = strings.TrimSpace(hp)
	if hp == "" {
		return "", 0, fmt.Errorf("empty address")
	}
	if h, p, err := net.SplitHostPort(hp); err == nil {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 || n > 65535 {
			return "", 0, fmt.Errorf("bad port in %q", hp)
		}
		return strings.Trim(h, "[]"), n, nil
	}
	h := strings.Trim(hp, "[]")
	if strings.ContainsAny(h, "[]/ ") || (strings.Count(h, ":") > 0 && net.ParseIP(h) == nil) {
		return "", 0, fmt.Errorf("bad address %q", hp)
	}
	return h, def, nil
}

func hostOnly(hp string) string { h, _, _ := SplitHostPort(hp, 0); return h }

// validICEURL checks a STUN/TURN URL the way pion parses it. Credentials in the URL are
// rejected: diago cannot pass TURN credentials yet.
func validICEURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Opaque == "" {
		return fmt.Errorf("ICE server %q: expected stun:host[:port] or turn:host[:port][?transport=udp|tcp]", raw)
	}
	switch u.Scheme {
	case "stun", "stuns", "turn", "turns":
	default:
		return fmt.Errorf("ICE server %q: scheme must be stun, stuns, turn or turns", raw)
	}
	if strings.Contains(u.Opaque, "@") {
		return fmt.Errorf("ICE server %q: TURN credentials are not supported yet (diago limitation)", raw)
	}
	if _, _, err := SplitHostPort(u.Opaque, 3478); err != nil {
		return fmt.Errorf("ICE server %q: %v", raw, err)
	}
	return nil
}
