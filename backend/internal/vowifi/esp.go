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

// SendInnerUDP builds a raw IPv4+UDP datagram, wraps it in ESP, and transmits it to the ePDG.
func (t *ESPTunnel) SendInnerUDP(srcPort uint16, dstIP net.IP, dstPort uint16, payload []byte) error {
	ipPkt, err := BuildIPv4UDP(t.LocalIP, srcPort, dstIP, dstPort, uint16(t.ipID.Add(1)), payload)
	if err != nil {
		return err
	}
	espPkt, err := t.EncryptIP(ipPkt, 4) // Next Header = 4 (IPv4-in-IP)
	if err != nil {
		return err
	}
	return t.UDP.SendTo(t.PeerAddr, espPkt)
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
