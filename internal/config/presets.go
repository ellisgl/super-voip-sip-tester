package config

import "fmt"

// LabPresets returns profiles, accounts (with passwords) and a starter workspace for the
// lab in lab/ (see lab/README.md). host is the lab's LAB_BIND_IP.
func LabPresets(host string) ([]Profile, []Account, map[string]string, Workspace) {
	type pbx struct {
		id, name          string
		udp, tls, ws, wss int
		wsPath            string
	}
	pbxs := []pbx{
		{"ast", "Asterisk", 5060, 5061, 8088, 8089, "/ws"},
		{"fs", "FreeSWITCH", 5090, 5091, 5066, 7443, "/"},
	}
	var profiles []Profile
	for _, x := range pbxs {
		profiles = append(profiles,
			Profile{ID: "lab-" + x.id + "-udp", Name: "Lab " + x.name + " · UDP", Server: host, Port: x.udp, Transport: UDP, Media: MediaRTP},
			Profile{ID: "lab-" + x.id + "-tcp", Name: "Lab " + x.name + " · TCP", Server: host, Port: x.udp, Transport: TCP, Media: MediaRTP},
			Profile{ID: "lab-" + x.id + "-tls", Name: "Lab " + x.name + " · TLS + SRTP", Server: host, Port: x.tls, Transport: TLS, Media: MediaSDES, CAFile: "lab/certs/ca.crt"},
			Profile{ID: "lab-" + x.id + "-ws", Name: "Lab " + x.name + " · WS WebRTC", Server: host, Port: x.ws, Transport: WS, WSPath: x.wsPath, Media: MediaWebRTC},
			Profile{ID: "lab-" + x.id + "-wss", Name: "Lab " + x.name + " · WSS WebRTC", Server: host, Port: x.wss, Transport: WSS, WSPath: x.wsPath, Media: MediaWebRTC, CAFile: "lab/certs/ca.crt"},
		)
	}
	profiles = append(profiles,
		Profile{ID: "lab-ast-udp6", Name: "Lab Asterisk · UDP IPv6", Server: "::1", Port: 5060, Transport: UDP, Media: MediaRTP, IPFamily: IPv6},
		Profile{ID: "lab-fs-udp6", Name: "Lab FreeSWITCH · UDP IPv6", Server: "::1", Port: 5090, Transport: UDP, Media: MediaRTP, IPFamily: IPv6},
		Profile{ID: "lab-ast-mtls", Name: "Lab Asterisk · TLS client certificate", Server: host, Port: 5063, Transport: TLS, Media: MediaRTP,
			CAFile: "lab/certs/ca.crt", ClientCert: "lab/certs/client.crt", ClientKey: "lab/certs/client.key"},
	)
	var accounts []Account
	passwords := map[string]string{}
	for _, series := range []struct {
		first int
		kind  string
	}{{1001, "plain"}, {2001, "SRTP"}, {3001, "WebRTC"}} {
		for i := range 8 {
			ext := fmt.Sprint(series.first + i)
			id := "lab-" + ext
			accounts = append(accounts, Account{ID: id, Name: "Lab " + ext + " (" + series.kind + ")", User: ext, DisplayName: "Phone " + ext})
			passwords[id] = "lab-" + ext
		}
	}
	// For negative tests: a real extension with the wrong password.
	accounts = append(accounts, Account{ID: "lab-1008-badpw", Name: "Lab 1008 (wrong password)", User: "1008", DisplayName: "Wrong password"})
	passwords["lab-1008-badpw"] = "not-the-password"
	ws := Workspace{Version: Version, Name: "default", Phones: []PhoneSlot{
		{ID: "phone-1", Name: "Phone 1", ProfileID: "lab-ast-udp", AccountID: "lab-1001", Lines: 2},
		{ID: "phone-2", Name: "Phone 2", ProfileID: "lab-ast-udp", AccountID: "lab-1002", Lines: 2, AutoAnswer: true},
	}}
	return profiles, accounts, passwords, ws
}
