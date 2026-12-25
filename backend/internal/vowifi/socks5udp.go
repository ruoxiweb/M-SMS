package vowifi

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// UDPTransport abstracts direct UDP or RFC 1928 SOCKS5 UDP ASSOCIATE transport for ePDG traffic.
type UDPTransport interface {
	SendTo(dst *net.UDPAddr, payload []byte) error
	RecvFrom(ctx context.Context) (src *net.UDPAddr, payload []byte, err error)
	LocalAddr() *net.UDPAddr
	Close() error
}

// DirectUDPTransport sends UDP directly via an OS socket.
type DirectUDPTransport struct {
	conn *net.UDPConn
}

func NewDirectUDPTransport() (*DirectUDPTransport, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return nil, err
	}
	return &DirectUDPTransport{conn: conn}, nil
}

func (d *DirectUDPTransport) SendTo(dst *net.UDPAddr, payload []byte) error {
	_, err := d.conn.WriteToUDP(payload, dst)
	return err
}

func (d *DirectUDPTransport) RecvFrom(ctx context.Context) (*net.UDPAddr, []byte, error) {
	buf := make([]byte, 4096)
	for {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		_ = d.conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		n, addr, err := d.conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return nil, nil, err
		}
		return addr, append([]byte(nil), buf[:n]...), nil
	}
}

func (d *DirectUDPTransport) LocalAddr() *net.UDPAddr {
	return d.conn.LocalAddr().(*net.UDPAddr)
}

func (d *DirectUDPTransport) Close() error {
	return d.conn.Close()
}

// SOCKS5UDPTransport implements RFC 1928 SOCKS5 UDP ASSOCIATE with optional RFC 1929 auth.
type SOCKS5UDPTransport struct {
	tcpCtrl   net.Conn
	udpConn   *net.UDPConn
	relayAddr *net.UDPAddr
	mu        sync.Mutex
	closed    bool
}

// OpenUDPTransport opens either a direct UDP socket or a per-SIM SOCKS5 UDP ASSOCIATE relay.
func OpenUDPTransport(ctx context.Context, proxyURL string) (UDPTransport, error) {
	if proxyURL == "" {
		return NewDirectUDPTransport()
	}
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URL: %w", err)
	}
	if u.Scheme != "socks5" && u.Scheme != "socks5h" {
		return nil, fmt.Errorf("unsupported proxy scheme %q (use socks5://host:port)", u.Scheme)
	}

	dialer := net.Dialer{Timeout: 8 * time.Second}
	tcpConn, err := dialer.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("connect socks5 proxy %s: %w", u.Host, err)
	}
	_ = tcpConn.SetDeadline(time.Now().Add(8 * time.Second))

	var user, pass string
	hasAuth := false
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
		hasAuth = user != "" || pass != ""
	}

	// 1. Greeting
	var methods []byte
	if hasAuth {
		methods = []byte{0x05, 0x02, 0x00, 0x02}
	} else {
		methods = []byte{0x05, 0x01, 0x00}
	}
	if _, err := tcpConn.Write(methods); err != nil {
		_ = tcpConn.Close()
		return nil, err
	}
	var mresp [2]byte
	if _, err := io.ReadFull(tcpConn, mresp[:]); err != nil {
		_ = tcpConn.Close()
		return nil, fmt.Errorf("socks5 greeting read: %w", err)
	}
	if mresp[0] != 0x05 {
		_ = tcpConn.Close()
		return nil, fmt.Errorf("invalid socks5 version: %d", mresp[0])
	}
	if mresp[1] == 0x02 {
		if !hasAuth {
			_ = tcpConn.Close()
			return nil, errors.New("socks5 proxy requires username/password")
		}
		authReq := make([]byte, 0, 3+len(user)+len(pass))
		authReq = append(authReq, 0x01, byte(len(user)))
		authReq = append(authReq, []byte(user)...)
		authReq = append(authReq, byte(len(pass)))
		authReq = append(authReq, []byte(pass)...)
		if _, err := tcpConn.Write(authReq); err != nil {
			_ = tcpConn.Close()
			return nil, err
		}
		var aresp [2]byte
		if _, err := io.ReadFull(tcpConn, aresp[:]); err != nil || aresp[1] != 0x00 {
			_ = tcpConn.Close()
			return nil, errors.New("socks5 authentication failed")
		}
	} else if mresp[1] != 0x00 {
		_ = tcpConn.Close()
		return nil, fmt.Errorf("socks5 unsupported auth method: %d", mresp[1])
	}

	// 2. UDP ASSOCIATE request (VER=5, CMD=3, RSV=0, ATYP=1, 0.0.0.0:0)
	req := []byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0}
	if _, err := tcpConn.Write(req); err != nil {
		_ = tcpConn.Close()
		return nil, err
	}
	var hdr [4]byte
	if _, err := io.ReadFull(tcpConn, hdr[:]); err != nil {
		_ = tcpConn.Close()
		return nil, fmt.Errorf("socks5 udp associate reply: %w", err)
	}
	if hdr[1] != 0x00 {
		_ = tcpConn.Close()
		return nil, fmt.Errorf("socks5 UDP ASSOCIATE rejected (REP=0x%02X); ensure proxy supports UDP", hdr[1])
	}

	relayHost, relayPort, err := readSocksAddr(tcpConn, hdr[3])
	if err != nil {
		_ = tcpConn.Close()
		return nil, err
	}
	// If proxy returned 0.0.0.0, use the proxy's TCP host IP
	if relayHost == "0.0.0.0" || relayHost == "::" || relayHost == "" {
		h, _, _ := net.SplitHostPort(tcpConn.RemoteAddr().String())
		relayHost = h
	}
	relayAddr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(relayHost, strconv.Itoa(relayPort)))
	if err != nil {
		_ = tcpConn.Close()
		return nil, err
	}
	_ = tcpConn.SetDeadline(time.Time{}) // clear deadline; keep control TCP open for UDP lifetime

	udpConn, err := net.ListenUDP("udp", nil)
	if err != nil {
		_ = tcpConn.Close()
		return nil, err
	}

	return &SOCKS5UDPTransport{
		tcpCtrl:   tcpConn,
		udpConn:   udpConn,
		relayAddr: relayAddr,
	}, nil
}

func readSocksAddr(r io.Reader, atyp byte) (string, int, error) {
	switch atyp {
	case 0x01: // IPv4
		var b [6]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", 0, err
		}
		return net.IP(b[:4]).String(), int(binary.BigEndian.Uint16(b[4:6])), nil
	case 0x04: // IPv6
		var b [18]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", 0, err
		}
		return net.IP(b[:16]).String(), int(binary.BigEndian.Uint16(b[16:18])), nil
	case 0x03: // Domain
		var l [1]byte
		if _, err := io.ReadFull(r, l[:]); err != nil {
			return "", 0, err
		}
		b := make([]byte, int(l[0])+2)
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		return string(b[:l[0]]), int(binary.BigEndian.Uint16(b[l[0]:])), nil
	default:
		return "", 0, fmt.Errorf("unknown socks5 atyp %d", atyp)
	}
}

// WrapSocks5UDP encodes an RFC 1928 UDP relay datagram header + payload.
func WrapSocks5UDP(dst *net.UDPAddr, payload []byte) []byte {
	ip4 := dst.IP.To4()
	if ip4 != nil {
		out := make([]byte, 10+len(payload))
		out[3] = 0x01 // IPv4
		copy(out[4:8], ip4)
		binary.BigEndian.PutUint16(out[8:10], uint16(dst.Port))
		copy(out[10:], payload)
		return out
	}
	ip6 := dst.IP.To16()
	out := make([]byte, 22+len(payload))
	out[3] = 0x04 // IPv6
	copy(out[4:20], ip6)
	binary.BigEndian.PutUint16(out[20:22], uint16(dst.Port))
	copy(out[22:], payload)
	return out
}

// UnwrapSocks5UDP parses an RFC 1928 UDP relay datagram.
func UnwrapSocks5UDP(pkt []byte) (*net.UDPAddr, []byte, error) {
	if len(pkt) < 10 {
		return nil, nil, errors.New("short socks5 udp packet")
	}
	if pkt[2] != 0x00 {
		return nil, nil, errors.New("fragmented socks5 udp not supported")
	}
	switch pkt[3] {
	case 0x01: // IPv4
		if len(pkt) < 10 {
			return nil, nil, errors.New("short socks5 ipv4 udp")
		}
		ip := net.IP(append([]byte(nil), pkt[4:8]...))
		port := int(binary.BigEndian.Uint16(pkt[8:10]))
		return &net.UDPAddr{IP: ip, Port: port}, pkt[10:], nil
	case 0x04: // IPv6
		if len(pkt) < 22 {
			return nil, nil, errors.New("short socks5 ipv6 udp")
		}
		ip := net.IP(append([]byte(nil), pkt[4:20]...))
		port := int(binary.BigEndian.Uint16(pkt[20:22]))
		return &net.UDPAddr{IP: ip, Port: port}, pkt[22:], nil
	case 0x03: // Domain
		dlen := int(pkt[4])
		if len(pkt) < 7+dlen {
			return nil, nil, errors.New("short socks5 domain udp")
		}
		port := int(binary.BigEndian.Uint16(pkt[5+dlen : 7+dlen]))
		return &net.UDPAddr{Port: port}, pkt[7+dlen:], nil
	default:
		return nil, nil, fmt.Errorf("unsupported socks5 udp atyp 0x%02X", pkt[3])
	}
}

func (s *SOCKS5UDPTransport) SendTo(dst *net.UDPAddr, payload []byte) error {
	pkt := WrapSocks5UDP(dst, payload)
	_, err := s.udpConn.WriteToUDP(pkt, s.relayAddr)
	return err
}

func (s *SOCKS5UDPTransport) RecvFrom(ctx context.Context) (*net.UDPAddr, []byte, error) {
	buf := make([]byte, 4096)
	for {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		_ = s.udpConn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		n, _, err := s.udpConn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return nil, nil, err
		}
		src, payload, err := UnwrapSocks5UDP(buf[:n])
		if err != nil {
			continue
		}
		return src, append([]byte(nil), payload...), nil
	}
}

func (s *SOCKS5UDPTransport) LocalAddr() *net.UDPAddr {
	return s.udpConn.LocalAddr().(*net.UDPAddr)
}

func (s *SOCKS5UDPTransport) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	_ = s.udpConn.Close()
	return s.tcpCtrl.Close()
}
