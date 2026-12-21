package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/insomniacslk/dhcp/dhcpv4"
	"github.com/insomniacslk/dhcp/dhcpv4/server4"

	"github.com/EllisGL/super-voip-sip-tester/internal/models"
)

// dhcpd is the lab's DHCP server. It only runs on the isolated lab network
// (lab/compose.yaml, profile dhcp) and answers like a PBX's DHCP server would: the
// provisioning options per vendor class (option 60). It offers addresses but commits
// nothing: the lab clients never send REQUEST, and a REQUEST is counted as a violation.
type dhcpd struct {
	ip     net.IP     // this server, also the provisioning host
	pbx    string     // the files' folder for URL options (ast)
	mu     sync.Mutex // guards counts and log
	counts map[string]int
	log    []string
}

func (d *dhcpd) record(f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	log.Print("dhcp " + msg)
	d.mu.Lock()
	d.log = append(d.log, time.Now().Format(time.RFC3339)+" "+msg)
	if len(d.log) > 1000 {
		d.log = d.log[len(d.log)-1000:]
	}
	d.mu.Unlock()
}

func (d *dhcpd) count(t string) {
	d.mu.Lock()
	d.counts[t]++
	d.mu.Unlock()
}

// model finds the model by vendor class (exact, then prefix).
func modelByClass(vc string) *models.Model {
	if vc == "" {
		return nil
	}
	for _, m := range models.All() {
		if m.Provisioning.VendorClass == vc {
			return m
		}
	}
	for _, m := range models.All() {
		if c := m.Provisioning.VendorClass; c != "" && strings.HasPrefix(vc, c) {
			return m
		}
	}
	return nil
}

// options are the provisioning options for a vendor class. URLs point at this server's
// standard ports (TFTP 69, HTTP 80, FTP 21) and the PBX folder; option 66 with a bare
// host means TFTP, served from the folder as the root (-root).
func (d *dhcpd) options(m *models.Model) []dhcpv4.Option {
	host := d.ip.String()
	if m == nil {
		return []dhcpv4.Option{dhcpv4.OptTFTPServerName(host)}
	}
	proto := "tftp"
	if len(m.Provisioning.Protocols) > 0 {
		proto = m.Provisioning.Protocols[0]
	}
	url := fmt.Sprintf("%s://%s/%s/", proto, host, d.pbx)
	var opts []dhcpv4.Option
	for i, code := range m.Provisioning.DHCPOptions {
		switch code {
		case 150:
			opts = append(opts, dhcpv4.Option{Code: dhcpv4.GenericOptionCode(150), Value: dhcpv4.IPs{d.ip}})
		case 66:
			v := url
			if proto == "tftp" {
				v = host
			}
			if i > 0 {
				// A decoy below the model's preferred option: the phone must not use it.
				v = "tftp://192.0.2.1/"
			}
			opts = append(opts, dhcpv4.OptTFTPServerName(v))
		case 160:
			opts = append(opts, dhcpv4.Option{Code: dhcpv4.GenericOptionCode(160), Value: dhcpv4.String(url)})
		case 43:
			opts = append(opts, dhcpv4.Option{Code: dhcpv4.OptionVendorSpecificInformation, Value: dhcpv4.String(url)})
		}
	}
	return opts
}

func (d *dhcpd) handle(conn net.PacketConn, peer net.Addr, req *dhcpv4.DHCPv4) {
	t := req.MessageType()
	d.count(t.String())
	vc := req.ClassIdentifier()
	m := modelByClass(vc)
	name := "unknown"
	if m != nil {
		name = m.ID
	}
	var resp *dhcpv4.DHCPv4
	var err error
	switch t {
	case dhcpv4.MessageTypeDiscover:
		resp, err = dhcpv4.NewReplyFromRequest(req,
			dhcpv4.WithMessageType(dhcpv4.MessageTypeOffer),
			dhcpv4.WithYourIP(d.address(req.ClientHWAddr)),
			dhcpv4.WithNetmask(net.CIDRMask(24, 32)),
			dhcpv4.WithLeaseTime(300),
		)
	case dhcpv4.MessageTypeInform:
		resp, err = dhcpv4.NewReplyFromRequest(req, dhcpv4.WithMessageType(dhcpv4.MessageTypeAck))
	default:
		// REQUEST, DECLINE, RELEASE: a lab client must never send these.
		d.count("violation")
		d.record("%s from %s (%s, %q): not answered; lab clients must not send it", t, req.ClientHWAddr, peer, vc)
		return
	}
	if err != nil {
		d.record("reply: %v", err)
		return
	}
	resp.UpdateOption(dhcpv4.OptServerIdentifier(d.ip))
	for _, o := range d.options(m) {
		resp.UpdateOption(o)
	}
	dst := &net.UDPAddr{IP: net.IPv4bcast, Port: dhcpv4.ClientPort}
	if t == dhcpv4.MessageTypeInform && !req.ClientIPAddr.IsUnspecified() {
		dst.IP = req.ClientIPAddr
	}
	if _, err := conn.WriteTo(resp.ToBytes(), dst); err != nil {
		d.record("send to %s: %v", dst, err)
		return
	}
	d.record("%s from %s (%q → %s): %s", t, req.ClientHWAddr, vc, name, resp.Summary())
}

// address picks a stable offer address per MAC (.100-.199).
func (d *dhcpd) address(mac net.HardwareAddr) net.IP {
	h := fnv.New32a()
	h.Write(mac)
	ip := d.ip.To4()
	return net.IPv4(ip[0], ip[1], ip[2], byte(100+h.Sum32()%100))
}

func (d *dhcpd) status(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.Method == http.MethodDelete {
		d.counts, d.log = map[string]int{}, nil
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"counts": d.counts, "log": d.log})
}

func serveDHCP(iface string, ip net.IP, pbx string, mux *http.ServeMux) error {
	d := &dhcpd{ip: ip.To4(), pbx: pbx, counts: map[string]int{}}
	if d.ip == nil {
		return fmt.Errorf("dhcp: -host must be an IPv4 address")
	}
	mux.HandleFunc("/_dhcp", d.status)
	s, err := server4.NewServer(iface, &net.UDPAddr{Port: dhcpv4.ServerPort}, d.handle)
	if err != nil {
		return fmt.Errorf("dhcp on %s: %w", iface, err)
	}
	log.Printf("provd: DHCP on %s as %s (folder /%s/)", iface, ip, pbx)
	return s.Serve()
}
