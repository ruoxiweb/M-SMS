package vowifi

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// InnerSIPSA holds the 3GPP TS 33.203 / RFC 3329 ipsec-3gpp Transport Mode security associations
// negotiated via SIP Security-Client / Security-Server / Security-Verify during IMS REGISTER.
type InnerSIPSA struct {
	Alg  string // "hmac-sha-1-96" or "hmac-md5-96"
	EAlg string // "aes-cbc", "null", "des-ede3-cbc"
	IK   []byte // 16 bytes from ISIM/USIM AUTHENTICATE
	CK   []byte // 16 bytes from ISIM/USIM AUTHENTICATE

	ClientSPIC uint32
	ClientSPIS uint32
	ServerSPIC uint32
	ServerSPIS uint32

	ClientPortC uint16
	ClientPortS uint16
	ServerPortC uint16
	ServerPortS uint16

	outSeqPortS atomic.Uint32
	outSeqPortC atomic.Uint32
}

// WrapInnerESP encapsulates a transport-layer segment (TCP=6 or UDP=17) into an RFC 4303
// Transport Mode ESP packet using the negotiated 3GPP Gm IPsec keys (IK/CK).
func WrapInnerESP(sa *InnerSIPSA, spi uint32, seq uint32, transportBytes []byte, nextProto byte) ([]byte, error) {
	if sa == nil {
		return nil, errors.New("nil InnerSIPSA")
	}
	hdr := make([]byte, 8)
	binary.BigEndian.PutUint32(hdr[0:4], spi)
	binary.BigEndian.PutUint32(hdr[4:8], seq)

	var encBody []byte
	switch strings.ToLower(sa.EAlg) {
	case "", "null":
		encBody = padESPPayload(transportBytes, nextProto, 4)
	case "aes-cbc":
		block, err := aes.NewCipher(sa.CK)
		if err != nil {
			return nil, err
		}
		plain := padESPPayload(transportBytes, nextProto, 16)
		iv := make([]byte, 16)
		if _, err := rand.Read(iv); err != nil {
			return nil, err
		}
		ct := make([]byte, len(plain))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, plain)
		encBody = append(iv, ct...)
	case "des-ede3-cbc":
		key24 := make([]byte, 24)
		copy(key24[0:16], sa.CK)
		copy(key24[16:24], sa.CK[:8])
		block, err := des.NewTripleDESCipher(key24)
		if err != nil {
			return nil, err
		}
		plain := padESPPayload(transportBytes, nextProto, 8)
		iv := make([]byte, 8)
		if _, err := rand.Read(iv); err != nil {
			return nil, err
		}
		ct := make([]byte, len(plain))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, plain)
		encBody = append(iv, ct...)
	default:
		return nil, fmt.Errorf("unsupported inner SIP ealg: %s", sa.EAlg)
	}

	body := make([]byte, 8+len(encBody))
	copy(body[0:8], hdr)
	copy(body[8:], encBody)

	icv := computeInnerSIPIcv(sa, body)
	out := make([]byte, len(body)+len(icv))
	copy(out, body)
	copy(out[len(body):], icv)
	return out, nil
}

// UnwrapInnerESP authenticates and decrypts an incoming Transport Mode ESP packet (protocol 50)
// received inside the outer ePDG IPsec tunnel.
func UnwrapInnerESP(sa *InnerSIPSA, esp []byte) ([]byte, byte, error) {
	if sa == nil {
		return nil, 0, errors.New("no inner SIP SA installed")
	}
	const icvLen = 12
	if len(esp) < 8+4+icvLen {
		return nil, 0, errors.New("short inner ESP packet")
	}
	spi := binary.BigEndian.Uint32(esp[0:4])
	if spi != sa.ClientSPIS && spi != sa.ClientSPIC {
		return nil, 0, fmt.Errorf("inner ESP SPI mismatch: got %d (want %d or %d)", spi, sa.ClientSPIS, sa.ClientSPIC)
	}
	body := esp[:len(esp)-icvLen]
	gotICV := esp[len(esp)-icvLen:]
	wantICV := computeInnerSIPIcv(sa, body)
	if !hmac.Equal(gotICV, wantICV) {
		return nil, 0, errors.New("inner ESP ICV authentication failed")
	}

	enc := body[8:]
	var plain []byte
	switch strings.ToLower(sa.EAlg) {
	case "", "null":
		plain = enc
	case "aes-cbc":
		if len(enc) < 32 || (len(enc)-16)%16 != 0 {
			return nil, 0, errors.New("invalid inner ESP AES-CBC length")
		}
		block, err := aes.NewCipher(sa.CK)
		if err != nil {
			return nil, 0, err
		}
		plain = make([]byte, len(enc)-16)
		cipher.NewCBCDecrypter(block, enc[:16]).CryptBlocks(plain, enc[16:])
	case "des-ede3-cbc":
		if len(enc) < 16 || (len(enc)-8)%8 != 0 {
			return nil, 0, errors.New("invalid inner ESP 3DES-CBC length")
		}
		key24 := make([]byte, 24)
		copy(key24[0:16], sa.CK)
		copy(key24[16:24], sa.CK[:8])
		block, err := des.NewTripleDESCipher(key24)
		if err != nil {
			return nil, 0, err
		}
		plain = make([]byte, len(enc)-8)
		cipher.NewCBCDecrypter(block, enc[:8]).CryptBlocks(plain, enc[8:])
	default:
		return nil, 0, fmt.Errorf("unsupported inner SIP ealg: %s", sa.EAlg)
	}
	return unpadESPPayload(plain)
}

func computeInnerSIPIcv(sa *InnerSIPSA, data []byte) []byte {
	switch strings.ToLower(sa.Alg) {
	case "hmac-md5-96":
		m := hmac.New(md5.New, sa.IK)
		m.Write(data)
		return m.Sum(nil)[:12]
	default:
		// 3GPP TS 33.203 Annex H / RFC 2404: 128-bit IK zero-padded to 160-bit (20-byte) HMAC-SHA-1 key
		key20 := make([]byte, 20)
		copy(key20, sa.IK)
		m := hmac.New(sha1.New, key20)
		m.Write(data)
		return m.Sum(nil)[:12]
	}
}

func padESPPayload(data []byte, nextProto byte, align int) []byte {
	rem := (len(data) + 2) % align
	padLen := 0
	if rem != 0 {
		padLen = align - rem
	}
	out := make([]byte, len(data)+padLen+2)
	copy(out, data)
	for i := 0; i < padLen; i++ {
		out[len(data)+i] = byte(i + 1)
	}
	out[len(out)-2] = byte(padLen)
	out[len(out)-1] = nextProto
	return out
}

func unpadESPPayload(plain []byte) ([]byte, byte, error) {
	if len(plain) < 2 {
		return nil, 0, errors.New("short ESP plaintext")
	}
	padLen := int(plain[len(plain)-2])
	nextProto := plain[len(plain)-1]
	dataLen := len(plain) - 2 - padLen
	if dataLen < 0 {
		return nil, 0, fmt.Errorf("invalid ESP padLen %d", padLen)
	}
	return append([]byte(nil), plain[:dataLen]...), nextProto, nil
}

// InnerTCPConn is a lightweight userspace TCP connection running inside the ePDG ESP tunnel
// (optionally wrapped in inner SIP IPsec Transport Mode for 3GPP sec-agree).
type InnerTCPConn struct {
	tunnel        *ESPTunnel
	LocalPort     uint16
	RemoteIP      net.IP
	RemotePort    uint16
	UseInnerIPsec bool

	mu        sync.Mutex
	connected bool
	closed    bool
	localSeq  uint32
	remoteSeq uint32
	synDone   chan struct{}
	synOnce   sync.Once
}

func (c *InnerTCPConn) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected && !c.closed
}

func (c *InnerTCPConn) SendData(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.connected || c.closed {
		return errors.New("inner TCP connection not open")
	}
	const mss = 1180
	for off := 0; off < len(data); off += mss {
		end := off + mss
		if end > len(data) {
			end = len(data)
		}
		chunk := data[off:end]
		seg := buildTCPSegment(c.tunnel.LocalIP, c.RemoteIP, c.LocalPort, c.RemotePort, c.localSeq, c.remoteSeq, 0x18, chunk, false)
		if err := c.tunnel.SendTransport(6, c.RemoteIP, c.RemotePort, seg, c.UseInnerIPsec); err != nil {
			return err
		}
		c.localSeq += uint32(len(chunk))
	}
	return nil
}

func (c *InnerTCPConn) sendAckLocked() {
	seg := buildTCPSegment(c.tunnel.LocalIP, c.RemoteIP, c.LocalPort, c.RemotePort, c.localSeq, c.remoteSeq, 0x10, nil, false)
	_ = c.tunnel.SendTransport(6, c.RemoteIP, c.RemotePort, seg, c.UseInnerIPsec)
}

func (c *InnerTCPConn) Close() {
	c.mu.Lock()
	wasOpen := c.connected && !c.closed
	c.connected = false
	c.closed = true
	if wasOpen {
		seg := buildTCPSegment(c.tunnel.LocalIP, c.RemoteIP, c.LocalPort, c.RemotePort, c.localSeq, c.remoteSeq, 0x11, nil, false)
		_ = c.tunnel.SendTransport(6, c.RemoteIP, c.RemotePort, seg, c.UseInnerIPsec)
		c.localSeq++
	}
	c.mu.Unlock()
	c.synOnce.Do(func() { close(c.synDone) })
	c.tunnel.removeTCPConn(c.LocalPort, c.RemotePort)
}

// OpenTCP performs a userspace TCP 3-way handshake inside the ESP tunnel (plain or inner IPsec).
func (t *ESPTunnel) OpenTCP(localPort uint16, dstIP net.IP, remotePort uint16, useInnerIPsec bool, timeout time.Duration) (*InnerTCPConn, error) {
	key := fmt.Sprintf("%d:%d", localPort, remotePort)
	t.tcpMu.Lock()
	if t.tcpConns == nil {
		t.tcpConns = make(map[string]*InnerTCPConn)
	}
	old := t.tcpConns[key]
	delete(t.tcpConns, key)
	t.tcpMu.Unlock()
	if old != nil {
		old.Close()
	}

	var seqBytes [4]byte
	_, _ = rand.Read(seqBytes[:])
	initSeq := (binary.BigEndian.Uint32(seqBytes[:]) & 0x3FFFFFFF) + 0x10000

	conn := &InnerTCPConn{
		tunnel:        t,
		LocalPort:     localPort,
		RemoteIP:      append(net.IP(nil), dstIP...),
		RemotePort:    remotePort,
		UseInnerIPsec: useInnerIPsec,
		localSeq:      initSeq,
		synDone:       make(chan struct{}),
	}

	t.tcpMu.Lock()
	t.tcpConns[key] = conn
	t.tcpMu.Unlock()

	half := timeout / 2
	if half < 500*time.Millisecond {
		half = 500 * time.Millisecond
	}
	for attempt := 0; attempt < 2; attempt++ {
		syn := buildTCPSegment(t.LocalIP, dstIP, localPort, remotePort, conn.localSeq, 0, 0x02, nil, true)
		if err := t.SendTransport(6, dstIP, remotePort, syn, useInnerIPsec); err != nil {
			t.removeTCPConn(localPort, remotePort)
			return nil, err
		}
		select {
		case <-conn.synDone:
			if conn.IsConnected() {
				return conn, nil
			}
			t.removeTCPConn(localPort, remotePort)
			return nil, errors.New("TCP connection refused (RST)")
		case <-time.After(half):
		}
	}
	t.removeTCPConn(localPort, remotePort)
	return nil, errors.New("TCP SYN handshake timeout")
}

func (t *ESPTunnel) removeTCPConn(localPort, remotePort uint16) {
	key := fmt.Sprintf("%d:%d", localPort, remotePort)
	t.tcpMu.Lock()
	delete(t.tcpConns, key)
	t.tcpMu.Unlock()
}

// HandleInnerTCP processes an incoming TCP segment decrypted from the ESP tunnel.
// It supports both client-initiated connections and P-CSCF-initiated inbound TCP connections (for MT-SMS).
func (t *ESPTunnel) HandleInnerTCP(srcIP net.IP, tcpPkt []byte, viaInnerIPsec bool, onData func(conn *InnerTCPConn, chunk []byte), onInboundSYN func(srcPort, dstPort uint16, innerIPsec bool)) {
	if len(tcpPkt) < 20 {
		return
	}
	srcPort := binary.BigEndian.Uint16(tcpPkt[0:2])
	dstPort := binary.BigEndian.Uint16(tcpPkt[2:4])
	peerSeq := binary.BigEndian.Uint32(tcpPkt[4:8])
	peerAck := binary.BigEndian.Uint32(tcpPkt[8:12])
	dataOff := int((tcpPkt[12]>>4)&0x0F) * 4
	flags := tcpPkt[13]
	if dataOff < 20 || dataOff > len(tcpPkt) {
		return
	}
	payload := tcpPkt[dataOff:]

	key := fmt.Sprintf("%d:%d", dstPort, srcPort)
	t.tcpMu.Lock()
	if t.tcpConns == nil {
		t.tcpConns = make(map[string]*InnerTCPConn)
	}
	conn := t.tcpConns[key]
	t.tcpMu.Unlock()

	if conn == nil {
		// Accept server-initiated TCP SYN (e.g., P-CSCF opening TCP connection to clientPortS to deliver MT-SMS)
		if (flags&0x02) != 0 && (flags&0x10) == 0 {
			if onInboundSYN != nil {
				onInboundSYN(srcPort, dstPort, viaInnerIPsec)
			}
			var seqBytes [4]byte
			_, _ = rand.Read(seqBytes[:])
			initSeq := (binary.BigEndian.Uint32(seqBytes[:]) & 0x3FFFFFFF) + 0x10000
			inConn := &InnerTCPConn{
				tunnel:        t,
				LocalPort:     dstPort,
				RemoteIP:      append(net.IP(nil), srcIP...),
				RemotePort:    srcPort,
				UseInnerIPsec: viaInnerIPsec,
				connected:     true,
				localSeq:      initSeq + 1,
				remoteSeq:     peerSeq + 1,
				synDone:       make(chan struct{}),
			}
			inConn.synOnce.Do(func() { close(inConn.synDone) })
			t.tcpMu.Lock()
			t.tcpConns[key] = inConn
			t.tcpMu.Unlock()

			synAck := buildTCPSegment(t.LocalIP, srcIP, dstPort, srcPort, initSeq, inConn.remoteSeq, 0x12, nil, true)
			_ = t.SendTransport(6, srcIP, srcPort, synAck, viaInnerIPsec)
		}
		return
	}

	// RST
	if (flags & 0x04) != 0 {
		conn.mu.Lock()
		conn.connected = false
		conn.closed = true
		conn.mu.Unlock()
		conn.synOnce.Do(func() { close(conn.synDone) })
		t.removeTCPConn(dstPort, srcPort)
		return
	}

	// SYN + ACK
	if (flags & 0x12) == 0x12 {
		conn.mu.Lock()
		if !conn.connected && peerAck == conn.localSeq+1 {
			conn.localSeq = peerAck
			conn.remoteSeq = peerSeq + 1
			conn.connected = true
			conn.sendAckLocked()
			conn.mu.Unlock()
			conn.synOnce.Do(func() { close(conn.synDone) })
			return
		}
		conn.mu.Unlock()
		return
	}

	// Payload data
	if len(payload) > 0 {
		var deliver []byte
		conn.mu.Lock()
		if peerSeq == conn.remoteSeq {
			conn.remoteSeq += uint32(len(payload))
			conn.sendAckLocked()
			deliver = append([]byte(nil), payload...)
		} else {
			// Retransmit or out-of-order: re-ACK current expected sequence
			conn.sendAckLocked()
		}
		conn.mu.Unlock()
		if len(deliver) > 0 && onData != nil {
			onData(conn, deliver)
		}
	}

	// FIN
	if (flags & 0x01) != 0 {
		conn.mu.Lock()
		conn.remoteSeq++
		conn.sendAckLocked()
		conn.connected = false
		conn.closed = true
		conn.mu.Unlock()
		t.removeTCPConn(dstPort, srcPort)
	}
}

func buildTCPSegment(srcIP, dstIP net.IP, srcPort, dstPort uint16, seq, ack uint32, flags byte, payload []byte, withMSS bool) []byte {
	hdrLen := 20
	if withMSS {
		hdrLen = 24
	}
	seg := make([]byte, hdrLen+len(payload))
	binary.BigEndian.PutUint16(seg[0:2], srcPort)
	binary.BigEndian.PutUint16(seg[2:4], dstPort)
	binary.BigEndian.PutUint32(seg[4:8], seq)
	binary.BigEndian.PutUint32(seg[8:12], ack)
	seg[12] = byte((hdrLen / 4) << 4)
	seg[13] = flags
	binary.BigEndian.PutUint16(seg[14:16], 32768) // Window
	if withMSS {
		// MSS = 1220 bytes so large IMS 200 OK responses never require IPv6 fragmentation
		seg[20] = 2
		seg[21] = 4
		binary.BigEndian.PutUint16(seg[22:24], 1220)
	}
	copy(seg[hdrLen:], payload)
	cs := transportChecksum(srcIP, dstIP, 6, seg)
	binary.BigEndian.PutUint16(seg[16:18], cs)
	return seg
}

func buildUDPSegment(srcIP, dstIP net.IP, srcPort, dstPort uint16, payload []byte) []byte {
	udpLen := 8 + len(payload)
	udp := make([]byte, udpLen)
	binary.BigEndian.PutUint16(udp[0:2], srcPort)
	binary.BigEndian.PutUint16(udp[2:4], dstPort)
	binary.BigEndian.PutUint16(udp[4:6], uint16(udpLen))
	copy(udp[8:], payload)
	cs := transportChecksum(srcIP, dstIP, 17, udp)
	if cs == 0 {
		cs = 0xFFFF
	}
	binary.BigEndian.PutUint16(udp[6:8], cs)
	return udp
}

func transportChecksum(srcIP, dstIP net.IP, proto byte, seg []byte) uint16 {
	var sum uint32
	if s4, d4 := srcIP.To4(), dstIP.To4(); s4 != nil && d4 != nil {
		sum += uint32(binary.BigEndian.Uint16(s4[0:2]))
		sum += uint32(binary.BigEndian.Uint16(s4[2:4]))
		sum += uint32(binary.BigEndian.Uint16(d4[0:2]))
		sum += uint32(binary.BigEndian.Uint16(d4[2:4]))
		sum += uint32(proto)
		sum += uint32(len(seg))
	} else {
		s16, d16 := srcIP.To16(), dstIP.To16()
		for i := 0; i < 16; i += 2 {
			sum += uint32(binary.BigEndian.Uint16(s16[i : i+2]))
			sum += uint32(binary.BigEndian.Uint16(d16[i : i+2]))
		}
		sum += uint32(len(seg))
		sum += uint32(proto)
	}
	for i := 0; i+1 < len(seg); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(seg[i : i+2]))
	}
	if len(seg)%2 == 1 {
		sum += uint32(seg[len(seg)-1]) << 8
	}
	for sum > 0xFFFF {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	return ^uint16(sum)
}

// SIPStreamFramer reassembles complete SIP messages from a TCP byte stream using \r\n\r\n + Content-Length.
type SIPStreamFramer struct {
	mu  sync.Mutex
	buf []byte
}

func (f *SIPStreamFramer) Push(chunk []byte) [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf = append(f.buf, chunk...)

	var msgs [][]byte
	for {
		// Strip leading CRLF keepalive lines (RFC 5626)
		for len(f.buf) >= 2 && f.buf[0] == '\r' && f.buf[1] == '\n' {
			f.buf = f.buf[2:]
		}
		if len(f.buf) == 0 {
			break
		}
		sep := bytes.Index(f.buf, []byte("\r\n\r\n"))
		if sep < 0 {
			break
		}
		hdrText := string(f.buf[:sep])
		cl := parseContentLength(hdrText)
		total := sep + 4 + cl
		if len(f.buf) < total {
			break
		}
		msg := make([]byte, total)
		copy(msg, f.buf[:total])
		msgs = append(msgs, msg)
		f.buf = f.buf[total:]
	}
	return msgs
}

func parseContentLength(hdrText string) int {
	for _, line := range strings.Split(hdrText, "\r\n") {
		low := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(low, "content-length:") {
			v := strings.TrimSpace(line[strings.IndexByte(line, ':')+1:])
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				return n
			}
		} else if strings.HasPrefix(low, "l:") {
			v := strings.TrimSpace(line[strings.IndexByte(line, ':')+1:])
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				return n
			}
		}
	}
	return 0
}
