package vowifi

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"net"
	"sync"
	"sync/atomic"
)

// ESPTunnel is a pure-userspace RFC 4303 ESP IPsec tunnel running over UDP 4500 NAT-T.
// It requires zero root privileges and zero OS TUN devices, allowing multiple concurrent
// overseas SIM VoWiFi tunnels on macOS / Linux / Windows.
type ESPTunnel struct {
	LocalIP  net.IP
	PeerAddr *net.UDPAddr
	UDP      UDPTransport

	SPIOut uint32
	SPIIn  uint32

	EncKeyOut []byte
	IntKeyOut []byte
	EncKeyIn  []byte
	IntKeyIn  []byte

	HashAlg string // "sha256" (ICV=16) or "sha1" (ICV=12)

	seqOut atomic.Uint32
	ipID   atomic.Uint32
	mu     sync.Mutex
	frag6  map[uint32]*ipv6FragBuf

	innerMu sync.RWMutex
	innerSA *InnerSIPSA

	tcpMu    sync.Mutex
	tcpConns map[string]*InnerTCPConn
}

// SetInnerSA installs or clears the 3GPP TS 33.203 Gm Transport Mode IPsec SA for SIP.
func (t *ESPTunnel) SetInnerSA(sa *InnerSIPSA) {
	t.innerMu.Lock()
	t.innerSA = sa
	t.innerMu.Unlock()
}

// GetInnerSA returns the active Gm Transport Mode IPsec SA, if any.
func (t *ESPTunnel) GetInnerSA() *InnerSIPSA {
	t.innerMu.RLock()
	defer t.innerMu.RUnlock()
	return t.innerSA
}

// SendInnerIP wraps a raw upper-layer payload (e.g., UDP=17, TCP=6, ESP=50) into an IPv4 or IPv6
// packet and sends it through the outer ePDG ESP tunnel.
func (t *ESPTunnel) SendInnerIP(dstIP net.IP, protocol byte, payload []byte) error {
	var (
		ipPkt     []byte
		nextProto byte
	)
	if t.LocalIP.To4() != nil && dstIP.To4() != nil {
		s4 := t.LocalIP.To4()
		d4 := dstIP.To4()
		totalLen := 20 + len(payload)
		ipPkt = make([]byte, totalLen)
		ipPkt[0] = 0x45
		binary.BigEndian.PutUint16(ipPkt[2:4], uint16(totalLen))
		binary.BigEndian.PutUint16(ipPkt[4:6], uint16(t.ipID.Add(1)))
		ipPkt[8] = 64
		ipPkt[9] = protocol
		copy(ipPkt[12:16], s4)
		copy(ipPkt[16:20], d4)
		binary.BigEndian.PutUint16(ipPkt[10:12], ipChecksum(ipPkt[:20]))
		copy(ipPkt[20:], payload)
		nextProto = 4
	} else {
		s16 := t.LocalIP.To16()
		d16 := dstIP.To16()
		if s16 == nil || d16 == nil {
			return errors.New("IPv6 addresses required")
		}
		ipPkt = make([]byte, 40+len(payload))
		ipPkt[0] = 0x60
		binary.BigEndian.PutUint16(ipPkt[4:6], uint16(len(payload)))
		ipPkt[6] = protocol
		ipPkt[7] = 64
		copy(ipPkt[8:24], s16)
		copy(ipPkt[24:40], d16)
		copy(ipPkt[40:], payload)
		nextProto = 41
	}
	espPkt, err := t.EncryptIP(ipPkt, nextProto)
	if err != nil {
		return err
	}
	return t.UDP.SendTo(t.PeerAddr, espPkt)
}

// SendTransport sends a TCP (6) or UDP (17) segment either in plaintext or wrapped in
// inner SIP IPsec Transport Mode (protocol 50) inside the outer ePDG ESP tunnel.
func (t *ESPTunnel) SendTransport(nextProto byte, dstIP net.IP, dstPort uint16, transportBytes []byte, useInnerIPsec bool) error {
	sa := t.GetInnerSA()
	if useInnerIPsec && sa != nil {
		var spi, seq uint32
		if dstPort == sa.ServerPortS {
			spi = sa.ServerSPIS
			seq = sa.outSeqPortS.Add(1)
		} else {
			spi = sa.ServerSPIC
			seq = sa.outSeqPortC.Add(1)
		}
		innerESP, err := WrapInnerESP(sa, spi, seq, transportBytes, nextProto)
		if err != nil {
			return err
		}
		return t.SendInnerIP(dstIP, 50, innerESP)
	}
	return t.SendInnerIP(dstIP, nextProto, transportBytes)
}

// SendSIPUDP sends a UDP datagram (optionally protected by inner SIP IPsec Transport Mode).
func (t *ESPTunnel) SendSIPUDP(srcPort uint16, dstIP net.IP, dstPort uint16, payload []byte, useInnerIPsec bool) error {
	udp := buildUDPSegment(t.LocalIP, dstIP, srcPort, dstPort, payload)
	return t.SendTransport(17, dstIP, dstPort, udp, useInnerIPsec)
}

// ExtractInnerPayload strips the IPv4/IPv6 header (and inner ESP header if protocol==50)
// returning (srcIP, transportProto, transportBytes, viaInnerIPsec, err).
func (t *ESPTunnel) ExtractInnerPayload(ipPkt []byte, outerNextProto byte) (net.IP, byte, []byte, bool, error) {
	var (
		srcIP   net.IP
		proto   byte
		payload []byte
	)
	if outerNextProto == 41 || (len(ipPkt) > 0 && (ipPkt[0]>>4) == 6) {
		if len(ipPkt) < 40 {
			return nil, 0, nil, false, errors.New("short IPv6 packet")
		}
		srcIP = net.IP(append([]byte(nil), ipPkt[8:24]...))
		proto = ipPkt[6]
		pLen := int(binary.BigEndian.Uint16(ipPkt[4:6]))
		if 40+pLen <= len(ipPkt) {
			payload = ipPkt[40 : 40+pLen]
		} else {
			payload = ipPkt[40:]
		}
	} else {
		if len(ipPkt) < 20 {
			return nil, 0, nil, false, errors.New("short IPv4 packet")
		}
		ihl := int(ipPkt[0]&0x0F) * 4
		if ihl < 20 || len(ipPkt) < ihl {
			return nil, 0, nil, false, errors.New("invalid IPv4 IHL")
		}
		srcIP = net.IP(append([]byte(nil), ipPkt[12:16]...))
		proto = ipPkt[9]
		totalLen := int(binary.BigEndian.Uint16(ipPkt[2:4]))
		if totalLen >= ihl && totalLen <= len(ipPkt) {
			payload = ipPkt[ihl:totalLen]
		} else {
			payload = ipPkt[ihl:]
		}
	}

	if proto == 50 {
		sa := t.GetInnerSA()
		innerPayload, innerProto, err := UnwrapInnerESP(sa, payload)
		if err != nil {
			return srcIP, 50, nil, true, err
		}
		return srcIP, innerProto, innerPayload, true, nil
	}
	return srcIP, proto, payload, false, nil
}

type ipv6FragBuf struct {
	srcIP   net.IP
	nextHdr byte
	parts   map[int][]byte
	total   int // known once M=0 last fragment arrives
}

func (t *ESPTunnel) icvLen() int {
	if t.HashAlg == "sha1" {
		return 12
	}
	return 16
}

func (t *ESPTunnel) newHMAC(key []byte) hash.Hash {
	if t.HashAlg == "sha1" {
		return hmac.New(sha1.New, key)
	}
	return hmac.New(sha256.New, key)
}

// EncryptIP wraps an inner IPv4 packet into an RFC 4303 ESP packet (AES-CBC + HMAC).
func (t *ESPTunnel) EncryptIP(innerIP []byte, nextProto byte) ([]byte, error) {
	block, err := aes.NewCipher(t.EncKeyOut)
	if err != nil {
		return nil, err
	}
	bs := block.BlockSize() // 16
	iv := make([]byte, bs)
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}

	// RFC 4303 padding: payload || pad(1..N) || padLen || nextHeader, aligned to 16 bytes
	padLen := bs - ((len(innerIP) + 2) % bs)
	if padLen == bs {
		padLen = 0
	}
	plain := make([]byte, len(innerIP)+padLen+2)
	copy(plain, innerIP)
	for i := 0; i < padLen; i++ {
		plain[len(innerIP)+i] = byte(i + 1)
	}
	plain[len(plain)-2] = byte(padLen)
	plain[len(plain)-1] = nextProto

	ct := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, plain)

	seq := t.seqOut.Add(1)
	out := make([]byte, 8+len(iv)+len(ct)+t.icvLen())
	binary.BigEndian.PutUint32(out[0:4], t.SPIOut)
	binary.BigEndian.PutUint32(out[4:8], seq)
	copy(out[8:8+len(iv)], iv)
	copy(out[8+len(iv):8+len(iv)+len(ct)], ct)

	mac := t.newHMAC(t.IntKeyOut)
	mac.Write(out[:len(out)-t.icvLen()])
	copy(out[len(out)-t.icvLen():], mac.Sum(nil)[:t.icvLen()])
	return out, nil
}

// DecryptESP verifies ICV and decrypts an incoming ESP packet, returning (innerIP, nextProto).
func (t *ESPTunnel) DecryptESP(pkt []byte) ([]byte, byte, error) {
	icvLen := t.icvLen()
	if len(pkt) < 8+16+16+icvLen {
		return nil, 0, errors.New("short ESP packet")
	}
	spi := binary.BigEndian.Uint32(pkt[0:4])
	if spi != t.SPIIn {
		return nil, 0, fmt.Errorf("ESP SPI mismatch: got 0x%08x want 0x%08x", spi, t.SPIIn)
	}
	body := pkt[:len(pkt)-icvLen]
	icv := pkt[len(pkt)-icvLen:]

	mac := t.newHMAC(t.IntKeyIn)
	mac.Write(body)
	expected := mac.Sum(nil)[:icvLen]
	if !hmac.Equal(icv, expected) {
		return nil, 0, errors.New("ESP ICV authentication failed")
	}

	iv := body[8:24]
	ct := body[24:]
	if len(ct)%16 != 0 {
		return nil, 0, errors.New("ESP ciphertext not block aligned")
	}
	block, err := aes.NewCipher(t.EncKeyIn)
	if err != nil {
		return nil, 0, err
	}
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ct)

	padLen := int(plain[len(plain)-2])
	nextProto := plain[len(plain)-1]
	if padLen+2 > len(plain) {
		return nil, 0, errors.New("invalid ESP padding")
	}
	return plain[:len(plain)-2-padLen], nextProto, nil
}

// SendInnerUDP builds a raw IPv4+UDP or IPv6+UDP datagram, wraps it in ESP, and transmits it to the ePDG.
func (t *ESPTunnel) SendInnerUDP(srcPort uint16, dstIP net.IP, dstPort uint16, payload []byte) error {
	var (
		ipPkt     []byte
		nextProto byte
		err       error
	)
	if t.LocalIP.To4() != nil && dstIP.To4() != nil {
		ipPkt, err = BuildIPv4UDP(t.LocalIP, srcPort, dstIP, dstPort, uint16(t.ipID.Add(1)), payload)
		nextProto = 4 // IPv4-in-IP
	} else {
		ipPkt, err = BuildIPv6UDP(t.LocalIP, srcPort, dstIP, dstPort, payload)
		nextProto = 41 // IPv6-in-IP
	}
	if err != nil {
		return err
	}
	espPkt, err := t.EncryptIP(ipPkt, nextProto)
	if err != nil {
		return err
	}
	return t.UDP.SendTo(t.PeerAddr, espPkt)
}

// ReassembleIPv6 handles IPv6 Fragment extension headers (NextHeader == 44, RFC 8200 §4.5).
// Returns (completePacket, ready, err). Non-fragmented packets pass through immediately.
func (t *ESPTunnel) ReassembleIPv6(ipPkt []byte) ([]byte, bool, error) {
	if len(ipPkt) < 40 || (ipPkt[0]>>4) != 6 {
		return ipPkt, true, nil
	}
	if ipPkt[6] != 44 {
		return ipPkt, true, nil
	}
	if len(ipPkt) < 48 {
		return nil, false, errors.New("truncated IPv6 fragment")
	}
	fragHdr := ipPkt[40:48]
	nextHdr := fragHdr[0]
	offFlags := binary.BigEndian.Uint16(fragHdr[2:4])
	fragOff := int(offFlags & 0xFFF8)
	more := (offFlags & 0x0001) != 0
	fragID := binary.BigEndian.Uint32(fragHdr[4:8])
	payloadLen := int(binary.BigEndian.Uint16(ipPkt[4:6]))
	if payloadLen < 8 || 40+payloadLen > len(ipPkt) {
		payloadLen = len(ipPkt) - 40
	}
	fragData := append([]byte(nil), ipPkt[48:40+payloadLen]...)

	t.mu.Lock()
	defer t.mu.Unlock()
	if t.frag6 == nil {
		t.frag6 = make(map[uint32]*ipv6FragBuf)
	}
	fb, ok := t.frag6[fragID]
	if !ok {
		fb = &ipv6FragBuf{
			srcIP:   net.IP(append([]byte(nil), ipPkt[8:24]...)),
			nextHdr: nextHdr,
			parts:   make(map[int][]byte),
			total:   -1,
		}
		t.frag6[fragID] = fb
	}
	fb.parts[fragOff] = fragData
	if !more {
		fb.total = fragOff + len(fragData)
	}
	if fb.total <= 0 {
		return nil, false, nil
	}
	// Check if contiguous 0..total is complete
	assembled := make([]byte, fb.total)
	covered := 0
	for covered < fb.total {
		part, exists := fb.parts[covered]
		if !exists || len(part) == 0 {
			return nil, false, nil
		}
		if covered+len(part) > fb.total {
			delete(t.frag6, fragID)
			return nil, false, errors.New("overlapping IPv6 fragments")
		}
		copy(assembled[covered:], part)
		covered += len(part)
	}
	delete(t.frag6, fragID)

	// Reconstruct standard 40-byte IPv6 header + reassembled upper-layer payload
	full := make([]byte, 40+len(assembled))
	copy(full[:40], ipPkt[:40])
	binary.BigEndian.PutUint16(full[4:6], uint16(len(assembled)))
	full[6] = fb.nextHdr
	copy(full[40:], assembled)
	return full, true, nil
}

// ParseInnerUDP parses a decrypted inner IPv4 (nextProto=4) or IPv6 (nextProto=41) UDP datagram.
func ParseInnerUDP(ipPkt []byte, nextProto byte) (srcIP net.IP, srcPort uint16, dstPort uint16, payload []byte, err error) {
	if nextProto == 41 || (len(ipPkt) > 0 && (ipPkt[0]>>4) == 6) {
		return ParseIPv6UDP(ipPkt)
	}
	return ParseIPv4UDP(ipPkt)
}

// BuildIPv6UDP constructs a checksummed IPv6 + UDP datagram for inner tunnel transport.
func BuildIPv6UDP(srcIP net.IP, srcPort uint16, dstIP net.IP, dstPort uint16, payload []byte) ([]byte, error) {
	s16 := srcIP.To16()
	d16 := dstIP.To16()
	if s16 == nil || d16 == nil {
		return nil, errors.New("IPv6 addresses required")
	}
	udpLen := 8 + len(payload)
	pkt := make([]byte, 40+udpLen)

	// IPv6 header (40 bytes)
	pkt[0] = 0x60 // Version 6
	binary.BigEndian.PutUint16(pkt[4:6], uint16(udpLen))
	pkt[6] = 17 // Next Header = UDP
	pkt[7] = 64 // Hop Limit
	copy(pkt[8:24], s16)
	copy(pkt[24:40], d16)

	// UDP header
	udp := pkt[40:]
	binary.BigEndian.PutUint16(udp[0:2], srcPort)
	binary.BigEndian.PutUint16(udp[2:4], dstPort)
	binary.BigEndian.PutUint16(udp[4:6], uint16(udpLen))
	copy(udp[8:], payload)
	binary.BigEndian.PutUint16(udp[6:8], udp6Checksum(s16, d16, udp))
	return pkt, nil
}

// ParseIPv6UDP extracts source/dest ports and UDP payload from a decrypted inner IPv6 packet.
func ParseIPv6UDP(ipPkt []byte) (srcIP net.IP, srcPort uint16, dstPort uint16, payload []byte, err error) {
	if len(ipPkt) < 48 || (ipPkt[0]>>4) != 6 {
		return nil, 0, 0, nil, errors.New("not an IPv6 packet")
	}
	if ipPkt[6] != 17 {
		return nil, 0, 0, nil, fmt.Errorf("non-UDP IPv6 next header %d", ipPkt[6])
	}
	srcIP = net.IP(append([]byte(nil), ipPkt[8:24]...))
	udp := ipPkt[40:]
	srcPort = binary.BigEndian.Uint16(udp[0:2])
	dstPort = binary.BigEndian.Uint16(udp[2:4])
	udpLen := int(binary.BigEndian.Uint16(udp[4:6]))
	if udpLen < 8 || udpLen > len(udp) {
		return nil, 0, 0, nil, errors.New("invalid UDP6 length")
	}
	return srcIP, srcPort, dstPort, append([]byte(nil), udp[8:udpLen]...), nil
}

func udp6Checksum(src16, dst16, udp []byte) uint16 {
	var sum uint32
	for i := 0; i < 16; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(src16[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(dst16[i : i+2]))
	}
	sum += uint32(len(udp))
	sum += 17 // Next Header = UDP
	for i := 0; i+1 < len(udp); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(udp[i : i+2]))
	}
	if len(udp)%2 == 1 {
		sum += uint32(udp[len(udp)-1]) << 8
	}
	for sum > 0xFFFF {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	cs := ^uint16(sum)
	if cs == 0 {
		return 0xFFFF
	}
	return cs
}

// BuildIPv4UDP constructs a checksummed IPv4 + UDP datagram for inner tunnel transport.
func BuildIPv4UDP(srcIP net.IP, srcPort uint16, dstIP net.IP, dstPort uint16, ipID uint16, payload []byte) ([]byte, error) {
	s4 := srcIP.To4()
	d4 := dstIP.To4()
	if s4 == nil || d4 == nil {
		return nil, errors.New("IPv4 addresses required")
	}
	udpLen := 8 + len(payload)
	totalLen := 20 + udpLen
	pkt := make([]byte, totalLen)

	// IPv4 header
	pkt[0] = 0x45
	binary.BigEndian.PutUint16(pkt[2:4], uint16(totalLen))
	binary.BigEndian.PutUint16(pkt[4:6], ipID)
	pkt[8] = 64 // TTL
	pkt[9] = 17 // UDP
	copy(pkt[12:16], s4)
	copy(pkt[16:20], d4)
	binary.BigEndian.PutUint16(pkt[10:12], ipChecksum(pkt[:20]))

	// UDP header
	udp := pkt[20:]
	binary.BigEndian.PutUint16(udp[0:2], srcPort)
	binary.BigEndian.PutUint16(udp[2:4], dstPort)
	binary.BigEndian.PutUint16(udp[4:6], uint16(udpLen))
	copy(udp[8:], payload)
	binary.BigEndian.PutUint16(udp[6:8], udpChecksum(s4, d4, udp))
	return pkt, nil
}

// ParseIPv4UDP extracts source/dest ports and UDP payload from a decrypted inner IPv4 packet.
func ParseIPv4UDP(ipPkt []byte) (srcIP net.IP, srcPort uint16, dstPort uint16, payload []byte, err error) {
	if len(ipPkt) < 28 || (ipPkt[0]>>4) != 4 {
		return nil, 0, 0, nil, errors.New("not an IPv4 packet")
	}
	ihl := int(ipPkt[0]&0x0F) * 4
	if ihl < 20 || len(ipPkt) < ihl+8 {
		return nil, 0, 0, nil, errors.New("truncated IPv4/UDP header")
	}
	if ipPkt[9] != 17 {
		return nil, 0, 0, nil, fmt.Errorf("non-UDP protocol %d", ipPkt[9])
	}
	srcIP = net.IP(append([]byte(nil), ipPkt[12:16]...))
	udp := ipPkt[ihl:]
	srcPort = binary.BigEndian.Uint16(udp[0:2])
	dstPort = binary.BigEndian.Uint16(udp[2:4])
	udpLen := int(binary.BigEndian.Uint16(udp[4:6]))
	if udpLen < 8 || udpLen > len(udp) {
		return nil, 0, 0, nil, errors.New("invalid UDP length")
	}
	return srcIP, srcPort, dstPort, append([]byte(nil), udp[8:udpLen]...), nil
}

func ipChecksum(hdr []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(hdr); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(hdr[i : i+2]))
	}
	for sum > 0xFFFF {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	return ^uint16(sum)
}

func udpChecksum(src4, dst4, udp []byte) uint16 {
	var sum uint32
	sum += uint32(binary.BigEndian.Uint16(src4[0:2]))
	sum += uint32(binary.BigEndian.Uint16(src4[2:4]))
	sum += uint32(binary.BigEndian.Uint16(dst4[0:2]))
	sum += uint32(binary.BigEndian.Uint16(dst4[2:4]))
	sum += 17 // UDP protocol
	sum += uint32(len(udp))
	for i := 0; i+1 < len(udp); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(udp[i : i+2]))
	}
	if len(udp)%2 == 1 {
		sum += uint32(udp[len(udp)-1]) << 8
	}
	for sum > 0xFFFF {
		sum = (sum & 0xFFFF) + (sum >> 16)
	}
	cs := ^uint16(sum)
	if cs == 0 {
		return 0xFFFF
	}
	return cs
}
