package app

import (
	"strings"
	"testing"

	"github.com/EllisGL/super-voip-sip-tester/internal/config"
)

func TestPBXWarning(t *testing.T) {
	for _, c := range []struct {
		conn config.PBXConn
		want string
	}{
		{config.PBXConn{Kind: config.PBXAMI, Host: "127.0.0.1"}, ""},
		{config.PBXConn{Kind: config.PBXESL, Host: "::1"}, ""},
		{config.PBXConn{Kind: config.PBXAMI, Host: "pbx.example"}, "No TLS"},
		{config.PBXConn{Kind: config.PBXESL, Host: "10.0.0.5"}, "SSH tunnel"},
		{config.PBXConn{Kind: config.PBXARI, Host: "pbx", TLS: true, Insecure: true}, "not verified"},
		{config.PBXConn{Kind: config.PBXARI, Host: "pbx", TLS: true}, ""},
	} {
		got := pbxWarning(c.conn)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.conn, got)
		}
	}
}
