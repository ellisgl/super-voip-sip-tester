// svst-probe is the Phase 0 probe: it checks sipgo/diago/pion against the lab PBXs.
// It is exploratory code; the app's real packages come in Phase 1.
package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

type opts struct {
	host, ca, pbx, transport string
	secs                     float64
	verbose                  bool
	filter                   string
}

func (o opts) pbxList() []string {
	if o.pbx != "" {
		return []string{o.pbx}
	}
	return []string{"asterisk", "freeswitch"}
}

func (o opts) transportList() []string {
	if o.transport != "" {
		return strings.Split(o.transport, ",")
	}
	return transports
}

func (o opts) logger() *slog.Logger {
	if o.verbose {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func summary(total, failed int) int {
	fmt.Printf("\n%d/%d passed\n", total-failed, total)
	if failed > 0 {
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: svst-probe <register|call|webrtc> [flags]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	var o opts
	fs.StringVar(&o.host, "host", envOr("LAB_BIND_IP", "127.0.0.1"), "lab PBX address")
	fs.StringVar(&o.ca, "ca", "lab/certs/ca.crt", "CA file for TLS/WSS verification")
	fs.StringVar(&o.pbx, "pbx", "", "asterisk|freeswitch (default both)")
	fs.StringVar(&o.transport, "transport", "", "comma list of udp,tcp,tls,ws,wss (default all)")
	fs.Float64Var(&o.secs, "secs", 3, "seconds of audio per call")
	fs.StringVar(&o.filter, "filter", "", "only run cases whose name contains this")
	fs.BoolVar(&o.verbose, "v", false, "verbose SIP/media logging")
	_ = fs.Parse(os.Args[2:])

	// SIP debug logging from sipgo goes through slog default logger
	slog.SetDefault(o.logger())

	switch cmd {
	case "register":
		os.Exit(cmdRegister(o))
	case "call":
		os.Exit(cmdCall(o))
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		os.Exit(2)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
