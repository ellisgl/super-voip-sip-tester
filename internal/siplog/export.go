package siplog

import (
	"encoding/binary"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"time"
)

// WriteText writes messages as plain text, one block per message.
func WriteText(w io.Writer, msgs []Message) error {
	for _, m := range msgs {
		arrow := "->"
		from, to := m.Local, m.Remote
		if m.Dir == "in" {
			from, to = m.Remote, m.Local
		}
		ts := time.UnixMicro(m.Time).Format("2006-01-02 15:04:05.000000")
		if _, err := fmt.Fprintf(w, "=== %s %s %s %s %s %s ===\n%s\n\n", ts, m.Dir, m.Transport, from, arrow, to, Redact(m.Raw)); err != nil {
			return err
		}
	}
	return nil
}

// WritePCAP writes messages as a pcap file (LINKTYPE_RAW, IPv4 or IPv6) for Wireshark.
// Every message becomes one UDP datagram between its real addresses and ports, so
// TCP, TLS and WS(S) messages appear decrypted, as UDP. Wireshark's SIP heuristics
// decode them on any port.
func WritePCAP(w io.Writer, msgs []Message) error {
	hdr := make([]byte, 24)
	binary.LittleEndian.PutUint32(hdr[0:], 0xa1b2c3d4) // microsecond timestamps
	binary.LittleEndian.PutUint16(hdr[4:], 2)
	binary.LittleEndian.PutUint16(hdr[6:], 4)
	binary.LittleEndian.PutUint32(hdr[16:], 65535)
	binary.LittleEndian.PutUint32(hdr[20:], 101) // LINKTYPE_RAW
	if _, err := w.Write(hdr); err != nil {
		return err
	}
	for _, m := range msgs {
		src, dst := addrPort(m.Local), addrPort(m.Remote)
		if m.Dir == "in" {
			src, dst = dst, src
		}
		pkt := udpPacket(src, dst, []byte(Redact(m.Raw)))
		rec := make([]byte, 16)
		binary.LittleEndian.PutUint32(rec[0:], uint32(m.Time/1e6))
		binary.LittleEndian.PutUint32(rec[4:], uint32(m.Time%1e6))
		binary.LittleEndian.PutUint32(rec[8:], uint32(len(pkt)))
		binary.LittleEndian.PutUint32(rec[12:], uint32(len(pkt)))
		if _, err := w.Write(append(rec, pkt...)); err != nil {
			return err
		}
	}
	return nil
}

func addrPort(s string) netip.AddrPort {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		return netip.AddrPortFrom(netip.IPv4Unspecified(), 0)
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

func udpPacket(src, dst netip.AddrPort, payload []byte) []byte {
	v6 := src.Addr().Is6() || dst.Addr().Is6()
	if v6 {
		src = netip.AddrPortFrom(as16(src.Addr()), src.Port())
		dst = netip.AddrPortFrom(as16(dst.Addr()), dst.Port())
	}
	udp := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint16(udp[0:], src.Port())
	binary.BigEndian.PutUint16(udp[2:], dst.Port())
	binary.BigEndian.PutUint16(udp[4:], uint16(len(udp)))
	copy(udp[8:], payload)

	if !v6 {
		ip := make([]byte, 20)
		ip[0] = 0x45
		binary.BigEndian.PutUint16(ip[2:], uint16(20+len(udp)))
		ip[8], ip[9] = 64, 17 // TTL, UDP
		s, d := src.Addr().As4(), dst.Addr().As4()
		copy(ip[12:], s[:])
		copy(ip[16:], d[:])
		binary.BigEndian.PutUint16(ip[10:], checksum(ip, 0))
		// UDP checksum is optional on IPv4; 0 means none.
		return append(ip, udp...)
	}
	ip := make([]byte, 40)
	ip[0] = 0x60
	binary.BigEndian.PutUint16(ip[4:], uint16(len(udp)))
	ip[6], ip[7] = 17, 64
	s, d := src.Addr().As16(), dst.Addr().As16()
	copy(ip[8:], s[:])
	copy(ip[24:], d[:])
	// IPv6 requires the UDP checksum (over a pseudo-header).
	var sum uint32
	for i := 8; i < 40; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(ip[i:]))
	}
	sum += uint32(len(udp)) + 17
	c := checksum(udp, sum)
	if c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(udp[6:], c)
	return append(ip, udp...)
}

func as16(a netip.Addr) netip.Addr {
	if a.Is4() {
		return netip.AddrFrom16(a.As16())
	}
	return a
}

func checksum(b []byte, sum uint32) uint16 {
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// authResponse is the digest response in an Authorization or Proxy-Authorization header.
var authResponse = regexp.MustCompile(`(?im)^((?:proxy-)?authorization:[^\r\n]*?\bresponse=)("[^"\r\n]*"|[^,\s]*)`)

// Redact hides digest responses in a message for exports: with the nonce, a response
// lets anyone try passwords offline. The in-app log keeps the whole message.
func Redact(raw string) string {
	return authResponse.ReplaceAllString(raw, `${1}"(redacted)"`)
}
