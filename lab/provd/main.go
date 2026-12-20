// provd serves the lab's hand-written provisioning files (templates/ + devices.yaml) over
// TFTP, HTTP, HTTPS and FTP, logs every request, and lets tests change its behaviour.
//
//	provd serve                 (the lab container; LAB_BIND_IP sets the host in the files)
//	provd render -out DIR       (write the files: the golden files of internal/provision)
//
// Control (HTTP only): GET /_log (JSON), DELETE /_log, POST /_ctl?auth=none|basic|digest&
// user=&pass=&missing=a.cfg,b.cfg&clientcert=0|1&reset=1. Every file lives under /<pbx>/.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return d
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: provd serve | render -out DIR")
		os.Exit(2)
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	dir := fs.String("templates", env("PROVD_TEMPLATES", "templates"), "templates directory")
	devices := fs.String("devices", env("PROVD_DEVICES", "devices.yaml"), "devices file")
	host := fs.String("host", env("LAB_BIND_IP", "127.0.0.1"), "lab host written into the files and listened on")
	httpPort := fs.Int("http", envInt("PROVD_HTTP", 8780), "HTTP port")
	httpsPort := fs.Int("https", envInt("PROVD_HTTPS", 8781), "HTTPS port")
	tftpPort := fs.Int("tftp", envInt("PROVD_TFTP", 6969), "TFTP port")
	ftpPort := fs.Int("ftp", envInt("PROVD_FTP", 2121), "FTP port (passive data ports follow: +1..+9)")
	cert := fs.String("cert", env("PROVD_CERT", "/lab/certs/server.crt"), "HTTPS certificate")
	key := fs.String("key", env("PROVD_KEY", "/lab/certs/server.key"), "HTTPS key")
	ca := fs.String("ca", env("PROVD_CA", "/lab/certs/ca.crt"), "CA for client certificates")
	out := fs.String("out", "", "render: output directory")
	root := fs.String("root", "", "serve this folder (ast or fs) at / as well, for TFTP option 66/150 hosts")
	dhcpIf := fs.String("dhcp", "", "also run the lab DHCP server on this interface (isolated lab network only)")
	_ = fs.Parse(os.Args[2:])

	files, devs, err := render(*dir, *devices, *host, *httpPort, *tftpPort)
	if err != nil {
		log.Fatal(err)
	}
	switch os.Args[1] {
	case "render":
		if *out == "" {
			log.Fatal("render: -out is required")
		}
		if err := writeTree(*out, files, devs); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%d files for %d devices in %s\n", len(files), len(devs), *out)
	case "serve":
		s := newServer(files, devs)
		s.root = *root
		errc := make(chan error, 5)
		if *dhcpIf != "" {
			mux := http.NewServeMux()
			s.extra = map[string]http.HandlerFunc{"/_dhcp": func(w http.ResponseWriter, r *http.Request) { mux.ServeHTTP(w, r) }}
			pbx := *root
			if pbx == "" {
				pbx = "ast"
			}
			go func() { errc <- serveDHCP(*dhcpIf, net.ParseIP(*host), pbx, mux) }()
		}
		log.Printf("provd: %d files for %d devices on %s (HTTP %d, HTTPS %d, TFTP %d, FTP %d)", len(files), len(devs), *host, *httpPort, *httpsPort, *tftpPort, *ftpPort)
		go func() { errc <- s.serveHTTP(fmt.Sprintf("%s:%d", *host, *httpPort)) }()
		go func() { errc <- s.serveHTTPS(fmt.Sprintf("%s:%d", *host, *httpsPort), *cert, *key, *ca) }()
		go func() { errc <- s.serveTFTP(fmt.Sprintf("%s:%d", *host, *tftpPort)) }()
		go func() { errc <- s.serveFTP(*host, *ftpPort) }()
		log.Fatal(<-errc)
	default:
		log.Fatalf("unknown command %q", os.Args[1])
	}
}
