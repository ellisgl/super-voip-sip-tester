// Package profiling serves Go's pprof endpoints when SVST_PPROF is set, for measuring
// the app and svst-cli (PLAN.md 8.4):
//
//	SVST_PPROF=localhost:6060 svst-cli run scenarios/
//	go tool pprof http://localhost:6060/debug/pprof/profile?seconds=30
//
// Only a loopback address is accepted: the endpoints show the process's internals.
package profiling

import (
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
)

// Start serves pprof on SVST_PPROF's address in the background, if it is set. It
// returns the address it listens on ("" when off).
func Start() (string, error) {
	addr := os.Getenv("SVST_PPROF")
	if addr == "" {
		return "", nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("SVST_PPROF=%q: want host:port: %w", addr, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("SVST_PPROF=%q: only a loopback address (localhost, 127.0.0.1, [::1])", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("SVST_PPROF: %w", err)
	}
	// Our own mux: importing net/http/pprof also registers on http.DefaultServeMux,
	// which nothing else here serves.
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	go func() { _ = http.Serve(ln, mux) }() // lives as long as the process
	return ln.Addr().String(), nil
}
