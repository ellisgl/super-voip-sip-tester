package pbxapi

import (
	"fmt"
	"net/http"
	"strings"
)

// ErrReadOnly is returned for a command a read-only connection may not send.
type ErrReadOnly struct{ Why string }

// Error says what was refused and how to allow it.
func (e *ErrReadOnly) Error() string {
	return "read-only connection: " + e.Why + " (turn on \"Allow changes\" for this connection)"
}

// amiReadActions only read state.
var amiReadActions = map[string]bool{
	"ping": true, "corestatus": true, "coresettings": true, "coreshowchannels": true, "coreshowchannelmap": true,
	"status": true, "listcommands": true, "getvar": true, "showdialplan": true, "extensionstate": true,
	"extensionstatelist": true, "devicestatelist": true, "presencestatelist": true, "mailboxstatus": true,
	"mailboxcount": true, "bridgelist": true, "bridgeinfo": true, "bridgetechnologylist": true,
	"queuestatus": true, "queuesummary": true, "pjsipshowendpoints": true, "pjsipshowendpoint": true,
	"pjsipshowcontacts": true, "pjsipshowaors": true, "pjsipshowauths": true,
	"pjsipshowregistrationsinbound": true, "pjsipshowregistrationsoutbound": true,
	"pjsipshowsubscriptionsinbound": true, "pjsipshowsubscriptionsoutbound": true,
	"pjsipshowresourcelists": true, "voicemailuserslist": true, "voicemailuserstatus": true,
	"modulecheck": true, "loggerlist": true, "events": true, "waitevent": true, "logoff": true,
}

// eslReadAPIs only read state.
var eslReadAPIs = map[string]bool{
	"status": true, "show": true, "version": true, "uptime": true, "hostname": true, "global_getvar": true,
	"list_users": true, "sofia_contact": true, "sofia_presence_data": true, "module_exists": true,
	"help": true, "uuid_exists": true, "uuid_getvar": true, "uuid_dump": true, "strftime": true,
	"getcputime": true, "md5": true,
}

// CheckReadOnly returns an *ErrReadOnly when cmd could change the PBX.
func CheckReadOnly(k Kind, cmd string) error {
	switch k {
	case AMI:
		f, err := ParseAMI(cmd)
		if err != nil {
			return err
		}
		if _, err := amiWire(f, ""); err != nil {
			return err
		}
		action := strings.ToLower(amiAction(f))
		if action == "command" {
			for _, kv := range f {
				if strings.EqualFold(kv[0], "Command") && cliReadOnly(kv[1]) {
					return nil
				}
			}
			return &ErrReadOnly{Why: "only CLI commands like \"core show …\", \"pjsip show …\" or \"… list …\""}
		}
		if !amiReadActions[action] {
			return &ErrReadOnly{Why: fmt.Sprintf("AMI action %s can change the PBX", amiAction(f))}
		}
	case ESL:
		cmd = strings.TrimSpace(cmd)
		if _, err := eslWire(cmd); err != nil {
			return err
		}
		if strings.HasPrefix(cmd, "/") {
			if strings.Contains(cmd, "\n") {
				return &ErrReadOnly{Why: "raw commands other than one-line event subscriptions"}
			}
			w := strings.Fields(cmd[1:])
			if len(w) > 0 && (w[0] == "event" || w[0] == "nixevent" || w[0] == "noevents" || w[0] == "filter") {
				return nil
			}
			return &ErrReadOnly{Why: "raw commands other than event subscriptions"}
		}
		w := strings.Fields(cmd)
		if len(w) == 0 {
			return fmt.Errorf("empty command")
		}
		if w[0] == "sofia" && len(w) > 1 && (w[1] == "status" || w[1] == "xmlstatus") {
			return nil
		}
		if !eslReadAPIs[w[0]] {
			return &ErrReadOnly{Why: fmt.Sprintf("API %s can change the PBX", w[0])}
		}
	case ARI:
		m, _, _, err := ParseARI(cmd)
		if err != nil {
			return err
		}
		if m != http.MethodGet {
			return &ErrReadOnly{Why: "only GET requests"}
		}
	}
	return nil
}

// cliReadOnly: Asterisk CLI commands whose second word is show or list ("core show
// channels", "pjsip list endpoints"), or a few that only read.
func cliReadOnly(c string) bool {
	w := strings.Fields(strings.ToLower(c))
	if len(w) >= 2 && (w[1] == "show" || w[1] == "list") {
		return true
	}
	return len(w) >= 1 && (w[0] == "help" || (len(w) >= 2 && w[0] == "core" && w[1] == "ping"))
}
