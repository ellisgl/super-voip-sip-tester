package phone

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"strconv"
	"strings"
)

// Lamp is the state a key's LED shows.
type Lamp string

const (
	LampOff     Lamp = ""        // nothing to show (or not subscribed)
	LampIdle    Lamp = "idle"    // monitored party is free (green)
	LampRinging Lamp = "ringing" // monitored party has an incoming call (flashing)
	LampBusy    Lamp = "busy"    // monitored party is on a call (red)
	LampHeld    Lamp = "held"    // the call is on hold
	LampOffline Lamp = "offline" // presence closed / not registered
	LampOn      Lamp = "on"      // feature on (DND, messages waiting)
	LampError   Lamp = "error"   // subscription failed
)

// entityState is one monitored entity's state from a NOTIFY body.
type entityState struct {
	Entity string // AOR user (e.g. "1002"), from the entity attribute
	Lamp   Lamp
	Detail string // e.g. "confirmed with 1001", "on-the-phone"
}

// dialogInfo is the RFC 4235 application/dialog-info+xml document.
type dialogInfo struct {
	Entity  string `xml:"entity,attr"`
	State   string `xml:"state,attr"`
	Dialogs []struct {
		ID        string `xml:"id,attr"`
		Direction string `xml:"direction,attr"`
		State     string `xml:"state"`
		Remote    struct {
			Identity string `xml:"identity"`
		} `xml:"remote"`
		Local struct {
			Target struct {
				Params []struct {
					Name  string `xml:"pname,attr"`
					Value string `xml:"pval,attr"`
				} `xml:"param"`
			} `xml:"target"`
		} `xml:"local"`
	} `xml:"dialog"`
}

// parseDialogInfo turns a dialog-info document into a lamp. Any confirmed dialog is busy
// (held when the local target says +sip.rendering=no), an early incoming dialog rings,
// an early outgoing one is busy, and nothing (or only terminated dialogs) is idle.
func parseDialogInfo(body []byte) (entityState, error) {
	var di dialogInfo
	if err := newXMLDecoder(body).Decode(&di); err != nil {
		return entityState{}, err
	}
	st := entityState{Entity: uriUser(di.Entity), Lamp: LampIdle}
	rank := map[Lamp]int{LampIdle: 0, LampHeld: 1, LampBusy: 2, LampRinging: 3}
	for _, d := range di.Dialogs {
		var l Lamp
		s := strings.ToLower(strings.TrimSpace(d.State))
		switch s {
		case "trying", "proceeding", "early":
			if strings.EqualFold(d.Direction, "recipient") {
				l = LampRinging
			} else {
				l = LampBusy
			}
		case "confirmed":
			l = LampBusy
			for _, p := range d.Local.Target.Params {
				if strings.EqualFold(p.Name, "+sip.rendering") && strings.EqualFold(p.Value, "no") {
					l = LampHeld
				}
			}
		default:
			continue
		}
		if rank[l] >= rank[st.Lamp] {
			st.Lamp = l
			st.Detail = s
			if r := uriUser(d.Remote.Identity); r != "" {
				st.Detail += " with " + r
			}
		}
	}
	return st, nil
}

// parsePIDF reads a presence document (RFC 3863, with RPID activities as Asterisk and
// FreeSWITCH send them).
func parsePIDF(body []byte) (entityState, error) {
	var doc struct {
		Entity string `xml:"entity,attr"`
	}
	if err := newXMLDecoder(body).Decode(&doc); err != nil {
		return entityState{}, err
	}
	st := entityState{Entity: uriUser(doc.Entity), Lamp: LampOffline}
	// Walk every element: <basic>, activities (<on-the-phone/>, <busy/>, <alerting/>),
	// and notes, wherever their namespace prefix puts them.
	dec := newXMLDecoder(body)
	var open, busy, ringing, away bool
	var cur string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return st, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			cur = strings.ToLower(t.Name.Local)
			switch cur {
			case "on-the-phone", "busy", "meeting", "in-transit":
				busy = true
			case "alerting", "ringing":
				ringing = true
			case "away", "vacation", "sleeping":
				away = true
			}
		case xml.CharData:
			v := strings.ToLower(strings.TrimSpace(string(t)))
			switch cur {
			case "basic":
				if v == "open" {
					open = true
				}
			case "note":
				switch {
				case strings.Contains(v, "ring"):
					ringing = true
				case strings.Contains(v, "on the phone"), strings.Contains(v, "busy"), strings.Contains(v, "talk"):
					busy = true
				}
				if st.Detail == "" && v != "" {
					st.Detail = strings.TrimSpace(string(t))
				}
			}
		case xml.EndElement:
			cur = ""
		}
	}
	switch {
	case ringing:
		st.Lamp = LampRinging
	case busy:
		st.Lamp = LampBusy
	case open && !away:
		st.Lamp = LampIdle
	case open:
		st.Lamp = LampOffline
	}
	return st, nil
}

// MWI is the message-waiting state of the phone's mailbox (RFC 3842).
type MWI struct {
	Waiting bool   `json:"waiting"`
	New     int    `json:"new"`
	Old     int    `json:"old"`
	Account string `json:"account,omitempty"` // Message-Account
	At      int64  `json:"at"`                // unix ms of the last NOTIFY
}

// parseMessageSummary reads an application/simple-message-summary body.
func parseMessageSummary(body []byte) MWI {
	var m MWI
	for ln := range strings.SplitSeq(string(body), "\n") {
		k, v, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch k {
		case "messages-waiting":
			m.Waiting = strings.EqualFold(v, "yes")
		case "message-account":
			m.Account = v
		case "voice-message":
			// "2/8 (0/2)": new/old (urgent new/urgent old)
			counts, _, _ := strings.Cut(v, " ")
			n, o, _ := strings.Cut(counts, "/")
			m.New, _ = strconv.Atoi(strings.TrimSpace(n))
			m.Old, _ = strconv.Atoi(strings.TrimSpace(o))
		}
	}
	return m
}

// parseEventBody parses a NOTIFY body by content type; multipart/related (RFC 4662
// resource lists) gives one state per part.
func parseEventBody(contentType string, body []byte) ([]entityState, error) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		mt = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	}
	switch mt {
	case "application/dialog-info+xml":
		st, err := parseDialogInfo(body)
		if err != nil {
			return nil, err
		}
		return []entityState{st}, nil
	case "application/pidf+xml", "application/xpidf+xml":
		st, err := parsePIDF(body)
		if err != nil {
			return nil, err
		}
		return []entityState{st}, nil
	case "multipart/related":
		r := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		var out []entityState
		for {
			part, err := r.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return out, err
			}
			data, _ := io.ReadAll(part)
			ct := part.Header.Get("Content-Type")
			if strings.HasPrefix(strings.ToLower(ct), "application/rlmi+xml") {
				continue
			}
			sts, err := parseEventBody(ct, data)
			if err == nil {
				out = append(out, sts...)
			}
		}
		return out, nil
	}
	return nil, nil
}

// newXMLDecoder reads UTF-8 and ISO-8859-1 documents (FreeSWITCH declares the latter).
func newXMLDecoder(body []byte) *xml.Decoder {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "iso-8859-1", "latin1", "latin-1", "us-ascii", "ascii":
			b, err := io.ReadAll(in)
			if err != nil {
				return nil, err
			}
			out := make([]rune, len(b))
			for i, c := range b {
				out[i] = rune(c)
			}
			return strings.NewReader(string(out)), nil
		}
		return nil, fmt.Errorf("unsupported charset %q", charset)
	}
	return dec
}

// uriUser is the user part of "sip:1002@host", "<sip:1002@host;x>" or "1002".
func uriUser(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, '<'); i >= 0 {
		v = v[i+1:]
		if j := strings.IndexByte(v, '>'); j >= 0 {
			v = v[:j]
		}
	}
	for _, scheme := range []string{"sips:", "sip:", "pres:", "im:", "tel:"} {
		v = strings.TrimPrefix(v, scheme)
	}
	if i := strings.IndexAny(v, "@;"); i >= 0 {
		v = v[:i]
	}
	return v
}
