package main

import "fmt"

// Lab endpoints (see lab/README.md). Phase 0 only: the real app gets these from connection profiles.
type endpoint struct {
	port   int
	wsPath string
}

var labPBX = map[string]map[string]endpoint{
	"asterisk": {
		"udp": {port: 5060}, "tcp": {port: 5060}, "tls": {port: 5061},
		"ws": {port: 8088, wsPath: "/ws"}, "wss": {port: 8089, wsPath: "/ws"},
	},
	"freeswitch": {
		"udp": {port: 5090}, "tcp": {port: 5090}, "tls": {port: 5091},
		"ws": {port: 5066, wsPath: "/"}, "wss": {port: 7443, wsPath: "/"},
	},
}

var transports = []string{"udp", "tcp", "tls", "ws", "wss"}

func labEndpoint(pbx, transport string) (endpoint, error) {
	p, ok := labPBX[pbx]
	if !ok {
		return endpoint{}, fmt.Errorf("unknown pbx %q (asterisk|freeswitch)", pbx)
	}
	e, ok := p[transport]
	if !ok {
		return endpoint{}, fmt.Errorf("unknown transport %q (udp|tcp|tls|ws|wss)", transport)
	}
	return e, nil
}

func labPassword(ext string) string { return "lab-" + ext }
