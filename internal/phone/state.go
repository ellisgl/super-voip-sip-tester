// Package phone implements one softphone: a SIP user agent with registration and a
// fixed number of lines, each able to hold one call with the synthetic audio check.
// All state changes are published as State snapshots through the notify callback.
package phone

// RegStatus is where a phone's registration stands.
type RegStatus string

// The registration states.
const (
	RegOffline     RegStatus = "offline"
	RegRegistering RegStatus = "registering"
	RegRegistered  RegStatus = "registered"
	RegFailed      RegStatus = "failed"
)

// LineStatus is what a line is doing.
type LineStatus string

// The line states.
const (
	LineIdle      LineStatus = "idle"
	LineDialing   LineStatus = "dialing"   // INVITE sent, no ringing yet
	LineRingback  LineStatus = "ringback"  // 180/183 received
	LineRinging   LineStatus = "ringing"   // incoming call waiting for answer
	LineAnswering LineStatus = "answering" // answer in progress (ICE/DTLS for WebRTC)
	LineConnected LineStatus = "connected"
	LineHeld      LineStatus = "held" // we put the call on hold
	LineEnding    LineStatus = "ending"
)

// Audio is the live result of the synthetic audio check on a connected line.
type Audio struct {
	Codec     string  `json:"codec"`
	Media     string  `json:"media"` // rtp, sdes-srtp, dtls-srtp
	TxPackets int64   `json:"txPackets"`
	RxPackets int64   `json:"rxPackets"`
	HearIndex int     `json:"hearIndex"` // phone index whose beacon is heard; -1 none
	HearLine  int     `json:"hearLine"`  // line in that beacon; -1 unknown
	HearOwn   bool    `json:"hearOwn"`   // we hear our own beacon (echo)
	LevelDB   float64 `json:"levelDb"`   // level of the beacon's phone tone
	Status    string  `json:"status"`    // waiting | silent | noise | tone
	// Source is what we send: tone (the ID beacon), silence, wav or mic. With anything
	// but tone the far end cannot check what it hears, so Tx is "off".
	Source      string `json:"source"`
	SourceError string `json:"sourceError,omitempty"`

	// Tx is whether the far end hears us. Only the app can tell (it sees every phone):
	// ok (a phone of ours hears this line's beacon), echo (we hear our own), fail (the
	// phone we hear does not hear us), unknown (the far end is not one of ours).
	Tx   string `json:"tx,omitempty"`
	TxBy string `json:"txBy,omitempty"` // who hears us, e.g. "Phone 2 L1"
}

// DTMF records digits sent and received on a line, by method.
type DTMF struct {
	Sent    string `json:"sent"`
	RFC4733 string `json:"rfc4733"` // received as RTP events
	Inband  string `json:"inband"`  // received as audio tones
	Info    string `json:"info"`    // received as SIP INFO
}

// Quality is the RTCP view of a call. Rx is what we receive (our reports), Tx what the
// far end receives (its reports); RTCPRecv 0 means the far end sends no RTCP.
type Quality struct {
	Local      string  `json:"local"`  // our RTP address
	Remote     string  `json:"remote"` // far end's RTP address (ICE pair on WebRTC)
	RxLossPct  float64 `json:"rxLossPct"`
	RxLost     int64   `json:"rxLost"`
	RxJitterMS float64 `json:"rxJitterMs"`
	TxLossPct  float64 `json:"txLossPct"`
	TxLost     int64   `json:"txLost"`
	TxJitterMS float64 `json:"txJitterMs"`
	RTTMS      float64 `json:"rttMs"`
	RxMOS      float64 `json:"rxMos"` // E-model estimate; 0 until there is data
	TxMOS      float64 `json:"txMos"`
	RTCPSent   int     `json:"rtcpSent"`
	RTCPRecv   int     `json:"rtcpRecv"`
}

// Timing of the current or last call, in ms; 0 means not measured (yet).
type Timing struct {
	RingMS     int64 `json:"ringMs"`     // INVITE sent -> 180/183 (outgoing)
	AnswerMS   int64 `json:"answerMs"`   // INVITE sent -> 200 OK (outgoing)
	FirstRTPMS int64 `json:"firstRtpMs"` // connected -> first RTP received
	ToneMS     int64 `json:"toneMs"`     // connected -> far-end beacon identified
	ByeMS      int64 `json:"byeMs"`      // our BYE -> its response
}

// Peer is the line of one of our phones at the other end of a call (set by the app).
type Peer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Line int    `json:"line"`
}

// SessionTimer is the RFC 4028 state of a call.
type SessionTimer struct {
	Expires   int    `json:"expires"`          // negotiated Session-Expires, seconds
	Refresher string `json:"refresher"`        // us | them
	Method    string `json:"method,omitempty"` // how we refresh: UPDATE or INVITE
	Refreshes int    `json:"refreshes"`        // refreshes sent (us) or received (them)
	LastMS    int64  `json:"lastMs,omitempty"` // unix ms of the last refresh
	Error     string `json:"error,omitempty"`
}

// Line is one line's state: its call, media, audio check and timing.
type Line struct {
	Index      int           `json:"index"`
	Status     LineStatus    `json:"status"`
	Direction  string        `json:"direction,omitempty"` // in | out
	Remote     string        `json:"remote,omitempty"`
	Since      int64         `json:"since,omitempty"` // unix ms of the last status change
	CallID     string        `json:"callId,omitempty"`
	Audio      *Audio        `json:"audio,omitempty"`
	Quality    *Quality      `json:"quality,omitempty"`
	DTMF       DTMF          `json:"dtmf"`
	Timing     Timing        `json:"timing"`
	Peer       *Peer         `json:"peer,omitempty"`
	Early      bool          `json:"early,omitempty"`      // audio is early media (183) before the answer
	Timer      *SessionTimer `json:"timer,omitempty"`      // session timer, when negotiated
	Transfer   string        `json:"transfer,omitempty"`   // progress of a transfer we started on this line
	Recording  string        `json:"recording,omitempty"`  // WAV file of the current or last call
	AudioError string        `json:"audioError,omitempty"` // speaker or recording could not start
	Last       string        `json:"last,omitempty"`       // how the previous call ended
	Intercom   bool          `json:"intercom,omitempty"`   // answered automatically as an intercom/paging call
}

// State is everything the UI and scenarios see of a phone (the phone:state event).
type State struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Index      int        `json:"index"`
	ToneHz     float64    `json:"toneHz"`
	Reg        RegStatus  `json:"reg"`
	RegCode    int        `json:"regCode,omitempty"`
	RegReason  string     `json:"regReason,omitempty"`
	RegSince   int64      `json:"regSince,omitempty"`
	RegTimeMS  int64      `json:"regTimeMs,omitempty"` // REGISTER sent -> 200 OK (auth included)
	Identity   string     `json:"identity"`            // user@server
	Connection string     `json:"connection"`          // e.g. "WSS · WebRTC · 127.0.0.1:8089"
	LocalAddr  string     `json:"localAddr,omitempty"`
	Route      *Route     `json:"route,omitempty"` // how the server is reached (set while connected)
	AutoAnswer bool       `json:"autoAnswer"`
	EarlyMedia bool       `json:"earlyMedia"`
	Lines      []Line     `json:"lines"`
	Error      string     `json:"error,omitempty"`
	Emulation  *Emulation `json:"emulation,omitempty"` // set for emulated phone models
}

// Emulation is the state of an emulated phone model (PLAN.md Phase 6).
type Emulation struct {
	Model     string        `json:"model"` // catalog ID
	Name      string        `json:"name"`  // "Yealink SIP-T28P"
	MAC       string        `json:"mac"`
	UserAgent string        `json:"userAgent"`
	Setup     string        `json:"setup"`    // manual | provisioned
	BodyKeys  int           `json:"bodyKeys"` // keys on the phone itself (line + programmable)
	LineKeys  int           `json:"lineKeys"`
	Modules   []ModuleState `json:"modules"`
	Keys      []KeyState    `json:"keys"` // assigned keys only
	MWI       *MWI          `json:"mwi,omitempty"`
	DND       bool          `json:"dnd"`
	Subs      []SubState    `json:"subs"`
	CheckSync *CheckSync    `json:"checkSync,omitempty"`
	Provision *Provision    `json:"provision,omitempty"`
}

// ModuleState is an attached expansion module.
type ModuleState struct {
	Index int    `json:"index"` // 1-based
	Name  string `json:"name"`
	Keys  int    `json:"keys"` // per page
	Pages int    `json:"pages"`
}

// KeyState is one assigned key and its lamp.
type KeyState struct {
	Module int    `json:"module"` // 0 = phone, 1.. = expansion module
	Index  int    `json:"index"`  // 1-based, across pages
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Value  string `json:"value,omitempty"`
	Lamp   Lamp   `json:"lamp"`
	Detail string `json:"detail,omitempty"`
}

// SubState is one SUBSCRIBE dialog (BLF, presence, MWI).
type SubState struct {
	Event    string `json:"event"`
	Target   string `json:"target"`
	Status   string `json:"status"` // pending | active | terminated | failed
	Code     int    `json:"code,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Expires  int    `json:"expires,omitempty"`
	Notifies int    `json:"notifies"`
}

// CheckSync records the last check-sync NOTIFY the phone got.
type CheckSync struct {
	Count  int    `json:"count"`
	At     int64  `json:"at"`
	Event  string `json:"event"`
	Action string `json:"action"` // what the phone did: "fetch + reboot", "re-register", ...
}

// Provision is the result of the last provisioning run (set by the app).
type Provision struct {
	Status   string          `json:"status"`          // fetching | ok | warnings | failed
	Source   string          `json:"source"`          // how the server was found, e.g. "fixed URL", "simulated DHCP option 66"
	URL      string          `json:"url,omitempty"`   // provisioning server
	At       int64           `json:"at"`              // unix ms
	Files    []ProvisionFile `json:"files"`           // in request order
	Warnings []ProvisionNote `json:"warnings"`        // problems found in the files
	Accounts int             `json:"accounts"`        // accounts found
	Keys     int             `json:"keys"`            // keys found
	Error    string          `json:"error,omitempty"` // why it failed
	Log      []string        `json:"log,omitempty"`   // discovery and fetch steps
}

// ProvisionFile is one file of the last provisioning run.
type ProvisionFile struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Status string `json:"status"` // ok | missing | skipped | error
	Size   int    `json:"size"`
	Error  string `json:"error,omitempty"`
}

// ProvisionNote is a warning or error from the last provisioning run.
type ProvisionNote struct {
	Level   string `json:"level"` // info | warning | error
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Key     string `json:"key,omitempty"`
	Message string `json:"message"`
}
