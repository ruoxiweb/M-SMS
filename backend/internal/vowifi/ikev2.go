package vowifi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"net"
	"strings"
	"time"
)

// RFC 7296 IKEv2 constants
const (
	ikeVersion20 = 0x20

	ikeExchSAInit       = 34
	ikeExchAuth         = 35
	ikeExchInformational = 37

	ikeFlagInitiator = 0x08
	ikeFlagResponse  = 0x20

	plNone   = 0
	plSA     = 33
	plKE     = 34
	plIDi    = 35
	plIDr    = 36
	plAUTH   = 39
	plNonce  = 40
	plNotify = 41
	plDelete = 42
	plTSi    = 44
	plTSr    = 45
	plSK     = 46
	plCP     = 47
	plEAP    = 48

	notifyInvalidKEPayload = 17
	notifyCookie           = 16390
	notifyNatDetectSrc     = 16388
	notifyNatDetectDst     = 16389
	notifyAuthFailed       = 24

	cfgRequest = 1
	cfgReply   = 2

	cfgAttrInternalIP4  = 1
	cfgAttrInternalDNS4 = 3
	cfgAttrInternalIP6  = 8
	cfgAttrInternalDNS6 = 10
	cfgAttrPCSCFIP4     = 20    // 3GPP TS 24.302 / RFC 7651
	cfgAttrPCSCFIP6     = 21    // 3GPP TS 24.302 / RFC 7651
	cfgAttrPCSCFIP6Priv = 16384 // Legacy 3GPP private-use P-CSCF IPv6
	cfgAttrPCSCFIP4Priv = 16385 // Legacy 3GPP private-use P-CSCF IPv4
)

// RFC 3526 Group 14 (2048-bit MODP) prime
var modp2048P, _ = new(big.Int).SetString(
	"FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1"+
		"29024E088A67CC74020BBEA63B139B22514A08798E3404DD"+
		"EF9519B3CD3A431B302B0A6DF25F14374FE1356D6D51C245"+
		"E485B576625E7EC6F44C42E9A637ED6B0BFF5CB6F406B7ED"+
		"EE386BFB5A899FA5AE9F24117C4B1FE649286651ECE45B3D"+
		"C2007CB8A163BF0598DA48361C55D39A69163FA8FD24CF5F"+
		"83655D23DCA3AD961C62F356208552BB9ED529077096966D"+
		"670C354E4ABC9804F1746C08CA18217C32905E462E36CE3B"+
		"E39E772C180E86039B2783A2EC07A28FB5C55DF06F4C52C9"+
		"DE2BCBF6955817183995497CEA956AE515D2261898FA0510"+
		"15728E5A8AACAA68FFFFFFFFFFFFFFFF", 16)

var modpG = big.NewInt(2)

// IKEConfig holds parameters needed to establish an SWu IKEv2/IPsec tunnel to a carrier ePDG.
type IKEConfig struct {
	EPDGHost string
	ProxyURL string
	NAI      string // e.g. 0310260...@nai.epc.mnc260.mcc310.3gppnetwork.org
	APN      string // default "ims"
	AKA      *AKAEngine
	Logf     func(format string, args ...any)
}

// IKESession represents an established IKEv2 SA + userspace ESP Child SA.
type IKESession struct {
	cfg      IKEConfig
	udp      UDPTransport
	peer500  *net.UDPAddr
	peer4500 *net.UDPAddr
	use4500  bool

	spiI [8]byte
	spiR [8]byte

	encKeyLen int    // 16 or 32
	hashAlg   string // "sha256" or "sha1"

	skD, skAi, skAr, skEi, skEr, skPi, skPr []byte
	ni, nr                                  []byte
	initReqRaw                              []byte
	msgID                                   uint32

	VirtualIP net.IP
	PCSCFIPs  []net.IP
	Tunnel    *ESPTunnel
}

func (s *IKESession) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

func (s *IKESession) prf(key, data []byte) []byte {
	var h hash.Hash
	if s.hashAlg == "sha1" {
		h = hmac.New(sha1.New, key)
	} else {
		h = hmac.New(sha256.New, key)
	}
	h.Write(data)
	return h.Sum(nil)
}

// PRFPlus implements RFC 7296 §2.13 prf+(K, S).
func PRFPlus(hashAlg string, key, seed []byte, outLen int) []byte {
	out := make([]byte, 0, outLen+32)
	var prev []byte
	for ctr := byte(1); len(out) < outLen; ctr++ {
		var h hash.Hash
		if hashAlg == "sha1" {
			h = hmac.New(sha1.New, key)
		} else {
			h = hmac.New(sha256.New, key)
		}
		h.Write(prev)
		h.Write(seed)
		h.Write([]byte{ctr})
		prev = h.Sum(nil)
		out = append(out, prev...)
	}
	return out[:outLen]
}

// DialEPDG resolves the ePDG, opens the per-SIM UDP/SOCKS5 transport, and performs IKE_SA_INIT + IKE_AUTH (EAP-AKA/AKA').
func DialEPDG(ctx context.Context, cfg IKEConfig) (*IKESession, error) {
	if cfg.APN == "" {
		cfg.APN = "ims"
	}
	ips, err := net.DefaultResolver.LookupHost(ctx, cfg.EPDGHost)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("resolve ePDG %s: %w", cfg.EPDGHost, err)
	}
	var epdgIP net.IP
	for _, s := range ips {
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			epdgIP = ip.To4()
			break
		}
	}
	if epdgIP == nil {
		return nil, fmt.Errorf("no IPv4 address resolved for ePDG %s (got %v)", cfg.EPDGHost, ips)
	}

	udp, err := OpenUDPTransport(ctx, cfg.ProxyURL)
	if err != nil {
		return nil, err
	}

	sess := &IKESession{
		cfg:      cfg,
		udp:      udp,
		peer500:  &net.UDPAddr{IP: epdgIP, Port: 500},
		peer4500: &net.UDPAddr{IP: epdgIP, Port: 4500},
		encKeyLen: 16,
		hashAlg:  "sha256",
	}
	_, _ = rand.Read(sess.spiI[:])

	sess.logf("Resolved ePDG %s -> %s (proxy=%q)", cfg.EPDGHost, epdgIP.String(), cfg.ProxyURL)

	if err := sess.doSAInit(ctx); err != nil {
		_ = udp.Close()
		return nil, fmt.Errorf("IKE_SA_INIT: %w", err)
	}
	sess.logf("IKE_SA_INIT complete (enc=%dB hash=%s nat-t=%v)", sess.encKeyLen, sess.hashAlg, sess.use4500)

	if err := sess.doIKEAuth(ctx); err != nil {
		_ = udp.Close()
		return nil, fmt.Errorf("IKE_AUTH: %w", err)
	}
	sess.logf("IKE_AUTH + EAP-AKA complete! VirtualIP=%s P-CSCF=%v", sess.VirtualIP, sess.PCSCFIPs)
	return sess, nil
}

func (s *IKESession) Close() error {
	if s.udp != nil {
		return s.udp.Close()
	}
	return nil
}

// HandleIKEPacket processes incoming ePDG-initiated IKEv2 requests (such as DPD INFORMATIONAL probes)
// received on UDP 4500 while the ESP tunnel is active.
func (s *IKESession) HandleIKEPacket(raw []byte) {
	// Strip RFC 3948 4-byte non-ESP zero marker if present
	pkt := raw
	if len(pkt) >= 4 && binary.BigEndian.Uint32(pkt[:4]) == 0 {
		pkt = pkt[4:]
	}
	if len(pkt) < 28 {
		return
	}
	exch := pkt[18]
	flags := pkt[19]
	msgID := binary.BigEndian.Uint32(pkt[20:24])
	isResponse := (flags & ikeFlagResponse) != 0
	s.logf("Inbound IKEv2 exch=%d flags=0x%02x msgID=%d len=%d", exch, flags, msgID, len(pkt))

	// Respond to ePDG-initiated INFORMATIONAL (DPD liveness check) with an encrypted empty reply
	if exch == ikeExchInformational && !isResponse {
		reply, err := s.buildEncryptedResponse(ikeExchInformational, msgID, nil)
		if err != nil {
			s.logf("DPD reply build error: %v", err)
			return
		}
		wire := append([]byte{0, 0, 0, 0}, reply...)
		if err := s.udp.SendTo(s.peer4500, wire); err != nil {
			s.logf("DPD reply send error: %v", err)
		} else {
			s.logf("Replied to ePDG DPD INFORMATIONAL (msgID=%d)", msgID)
		}
	}
}

func (s *IKESession) buildEncryptedResponse(exch byte, msgID uint32, inner []ikePayload) ([]byte, error) {
	firstInner, innerBytes := marshalPayloads(inner)
	block, err := aes.NewCipher(s.skEi)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, 16)
	_, _ = rand.Read(iv)

	padLen := 16 - ((len(innerBytes) + 1) % 16)
	if padLen == 16 {
		padLen = 0
	}
	plain := make([]byte, len(innerBytes)+padLen+1)
	copy(plain, innerBytes)
	plain[len(plain)-1] = byte(padLen)

	ct := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, plain)

	icvLen := 16
	if s.hashAlg == "sha1" {
		icvLen = 12
	}
	skData := make([]byte, len(iv)+len(ct)+icvLen)
	copy(skData, iv)
	copy(skData[len(iv):], ct)

	pkt := make([]byte, 28+4+len(skData))
	copy(pkt[0:8], s.spiI[:])
	copy(pkt[8:16], s.spiR[:])
	pkt[16] = plSK
	pkt[17] = ikeVersion20
	pkt[18] = exch
	pkt[19] = ikeFlagInitiator | ikeFlagResponse // Responder to peer-initiated request, still original Initiator
	binary.BigEndian.PutUint32(pkt[20:24], msgID)
	binary.BigEndian.PutUint32(pkt[24:28], uint32(len(pkt)))
	pkt[28] = firstInner
	binary.BigEndian.PutUint16(pkt[30:32], uint16(4+len(skData)))
	copy(pkt[32:], skData)

	icv := s.prf(s.skAi, pkt[:len(pkt)-icvLen])[:icvLen]
	copy(pkt[len(pkt)-icvLen:], icv)
	return pkt, nil
}

func (s *IKESession) sendRecvIKE(ctx context.Context, pkt []byte) ([]byte, error) {
	dst := s.peer500
	wire := pkt
	if s.use4500 {
		dst = s.peer4500
		wire = append([]byte{0, 0, 0, 0}, pkt...) // RFC 3948 4-byte non-ESP marker
	}

	for attempt := 0; attempt < 3; attempt++ {
		if err := s.udp.SendTo(dst, wire); err != nil {
			return nil, err
		}
		rctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		_, resp, err := s.udp.RecvFrom(rctx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if s.use4500 && len(resp) >= 4 && binary.BigEndian.Uint32(resp[:4]) == 0 {
			resp = resp[4:]
		}
		if len(resp) >= 28 {
			return resp, nil
		}
	}
	return nil, errors.New("timeout waiting for IKEv2 response from ePDG (check UDP 500/4500 & IP region)")
}

func (s *IKESession) doSAInit(ctx context.Context) error {
	// Generate DH Group 14 (MODP-2048) private/public key
	privBytes := make([]byte, 32)
	_, _ = rand.Read(privBytes)
	priv := new(big.Int).SetBytes(privBytes)
	pub := new(big.Int).Exp(modpG, priv, modp2048P)
	pubBytes := make([]byte, 256)
	pub.FillBytes(pubBytes)

	s.ni = make([]byte, 32)
	_, _ = rand.Read(s.ni)

	var cookie []byte
	for retry := 0; retry < 2; retry++ {
		var payloads []ikePayload
		if len(cookie) > 0 {
			payloads = append(payloads, ikePayload{ptype: plNotify, data: buildNotifyData(0, notifyCookie, nil, cookie)})
		}
		payloads = append(payloads,
			ikePayload{ptype: plSA, data: buildIKESAProposals()},
			ikePayload{ptype: plKE, data: buildKEPayload(14, pubBytes)},
			ikePayload{ptype: plNonce, data: s.ni},
			ikePayload{ptype: plNotify, data: buildNotifyData(0, notifyNatDetectSrc, nil, natHash(s.spiI, s.spiR, s.udp.LocalAddr()))},
			ikePayload{ptype: plNotify, data: buildNotifyData(0, notifyNatDetectDst, nil, natHash(s.spiI, s.spiR, s.peer500))},
		)

		req := buildIKEMessage(s.spiI, s.spiR, ikeExchSAInit, ikeFlagInitiator, 0, payloads)
		s.initReqRaw = req

		resp, err := s.sendRecvIKE(ctx, req)
		if err != nil {
			return err
		}
		copy(s.spiR[:], resp[8:16])
		rPayloads := parseIKEPayloads(resp[16], resp[28:])

		// Handle COOKIE retry if ePDG requests one
		if c := findNotify(rPayloads, notifyCookie); c != nil {
			cookie = c
			s.logf("ePDG requested IKEv2 COOKIE, retrying...")
			continue
		}

		// Parse selected SA proposal (enc key len & hash alg)
		if sa := findPayload(rPayloads, plSA); sa != nil {
			s.parseSelectedIKESA(sa)
		}

		ke := findPayload(rPayloads, plKE)
		nr := findPayload(rPayloads, plNonce)
		if len(ke) < 4 || len(nr) == 0 {
			if n := findFirstErrorNotify(rPayloads); n != 0 {
				return fmt.Errorf("ePDG rejected IKE_SA_INIT with notify %d", n)
			}
			return errors.New("ePDG IKE_SA_INIT reply missing KE or Nonce")
		}
		s.nr = nr
		peerPub := new(big.Int).SetBytes(ke[4:])
		shared := new(big.Int).Exp(peerPub, priv, modp2048P)
		sharedBytes := make([]byte, 256)
		shared.FillBytes(sharedBytes)

		// Always switch to NAT-T UDP 4500 for IKE_AUTH + ESP (standard for VoWiFi over NAT/proxy)
		s.use4500 = true
		s.deriveIKEKeys(sharedBytes)
		return nil
	}
	return errors.New("IKE_SA_INIT failed after cookie retry")
}

func (s *IKESession) deriveIKEKeys(dhSecret []byte) {
	nonceCat := append(append([]byte(nil), s.ni...), s.nr...)
	skeyseed := s.prf(nonceCat, dhSecret)

	seed := make([]byte, 0, len(s.ni)+len(s.nr)+16)
	seed = append(seed, s.ni...)
	seed = append(seed, s.nr...)
	seed = append(seed, s.spiI[:]...)
	seed = append(seed, s.spiR[:]...)

	prfLen := 32
	intLen := 32
	if s.hashAlg == "sha1" {
		prfLen = 20
		intLen = 20
	}
	total := prfLen + 2*intLen + 2*s.encKeyLen + 2*prfLen
	km := PRFPlus(s.hashAlg, skeyseed, seed, total)
	pos := 0
	s.skD = km[pos : pos+prfLen]
	pos += prfLen
	s.skAi = km[pos : pos+intLen]
	pos += intLen
	s.skAr = km[pos : pos+intLen]
	pos += intLen
	s.skEi = km[pos : pos+s.encKeyLen]
	pos += s.encKeyLen
	s.skEr = km[pos : pos+s.encKeyLen]
	pos += s.encKeyLen
	s.skPi = km[pos : pos+prfLen]
	pos += prfLen
	s.skPr = km[pos : pos+prfLen]
}

func (s *IKESession) doIKEAuth(ctx context.Context) error {
	// Generate local inbound ESP SPI
	var spiInBuf [4]byte
	_, _ = rand.Read(spiInBuf[:])
	spiIn := binary.BigEndian.Uint32(spiInBuf[:])
	if spiIn < 0x100 {
		spiIn |= 0x1000
	}

	idiData := buildIDPayload(3, []byte(s.cfg.NAI)) // ID_RFC822_ADDR = 3
	idrData := buildIDPayload(2, []byte(s.cfg.APN)) // ID_FQDN = 2 ("ims")

	// IKE_AUTH #1: IDi, IDr, CP(CFG_REQUEST), SAi2, TSi, TSr (no AUTH -> triggers EAP!)
	p1 := []ikePayload{
		{ptype: plIDi, data: idiData},
		{ptype: plIDr, data: idrData},
		{ptype: plCP, data: buildCFGRequest()},
		{ptype: plSA, data: buildESPProposals(spiIn)},
		{ptype: plTSi, data: buildAnyTS()},
		{ptype: plTSr, data: buildAnyTS()},
	}

	rPayloads, err := s.exchangeEncrypted(ctx, ikeExchAuth, p1)
	if err != nil {
		return err
	}

	// EAP loop until EAP-Success
	for round := 0; round < 6; round++ {
		if n := findFirstErrorNotify(rPayloads); n != 0 {
			return fmt.Errorf("ePDG returned error notify %d during IKE_AUTH", n)
		}
		eapData := findPayload(rPayloads, plEAP)
		if eapData == nil {
			return errors.New("ePDG did not send EAP payload during IKE_AUTH")
		}
		eapResp, done, err := s.cfg.AKA.ProcessEAP(ctx, eapData)
		if err != nil {
			return err
		}
		if done {
			// EAP-Success received! Send final AUTH payload computed with MSK
			if len(s.cfg.AKA.MSK) < 32 {
				return errors.New("missing MSK after EAP-Success")
			}
			authPayload := s.computeMSKAuth(idiData, s.cfg.AKA.MSK)
			finalPayloads, err := s.exchangeEncrypted(ctx, ikeExchAuth, []ikePayload{
				{ptype: plAUTH, data: authPayload},
			})
			if err != nil {
				return err
			}
			if n := findFirstErrorNotify(finalPayloads); n != 0 {
				return fmt.Errorf("ePDG rejected final AUTH (notify %d)", n)
			}
			return s.setupChildTunnel(spiIn, finalPayloads)
		}

		s.logf("EAP-AKA round %d completed, sending EAP-Response...", round+1)
		rPayloads, err = s.exchangeEncrypted(ctx, ikeExchAuth, []ikePayload{
			{ptype: plEAP, data: eapResp},
		})
		if err != nil {
			return err
		}
	}
	return errors.New("too many EAP rounds")
}

func (s *IKESession) computeMSKAuth(idiData, msk []byte) []byte {
	// RFC 7296 §2.15 + §2.16:
	// SignedOctets = RealMessage1 | NonceRData | MACedIDForI
	macID := s.prf(s.skPi, idiData)
	signed := make([]byte, 0, len(s.initReqRaw)+len(s.nr)+len(macID))
	signed = append(signed, s.initReqRaw...)
	signed = append(signed, s.nr...)
	signed = append(signed, macID...)

	key := s.prf(msk, []byte("Key Pad for IKEv2"))
	authData := s.prf(key, signed)

	out := make([]byte, 4+len(authData))
	out[0] = 2 // Shared Key Message Integrity Code
	copy(out[4:], authData)
	return out
}

func (s *IKESession) setupChildTunnel(spiIn uint32, payloads []ikePayload) error {
	// Extract Virtual IP & P-CSCF IPs (IPv4 and/or IPv6) from CP(CFG_REPLY)
	var v4IP, v6IP net.IP
	var pcscf4, pcscf6 []net.IP
	if cp := findPayload(payloads, plCP); len(cp) >= 4 && cp[0] == cfgReply {
		for pos := 4; pos+4 <= len(cp); {
			atype := binary.BigEndian.Uint16(cp[pos : pos+2]) & 0x7FFF
			alen := int(binary.BigEndian.Uint16(cp[pos+2 : pos+4]))
			if pos+4+alen > len(cp) {
				break
			}
			val := cp[pos+4 : pos+4+alen]
			s.logf("CFG_REPLY attr=%d len=%d val=%x", atype, alen, val)
			switch atype {
			case cfgAttrInternalIP4:
				if len(val) == 4 {
					v4IP = net.IP(append([]byte(nil), val...))
				}
			case cfgAttrInternalIP6:
				if len(val) >= 16 {
					v6IP = net.IP(append([]byte(nil), val[:16]...))
				}
			case cfgAttrPCSCFIP4, cfgAttrPCSCFIP4Priv:
				if len(val) == 4 {
					pcscf4 = append(pcscf4, net.IP(append([]byte(nil), val...)))
				}
			case cfgAttrPCSCFIP6, cfgAttrPCSCFIP6Priv:
				if len(val) == 16 {
					pcscf6 = append(pcscf6, net.IP(append([]byte(nil), val...)))
				}
			}
			pos += 4 + alen
		}
	}
	// Match address family between assigned VirtualIP and returned P-CSCF IPs
	if v6IP != nil && (v4IP == nil || len(pcscf6) > 0) {
		s.VirtualIP = v6IP
		s.PCSCFIPs = pcscf6
	} else if v4IP != nil {
		s.VirtualIP = v4IP
		s.PCSCFIPs = pcscf4
	}
	if s.VirtualIP == nil {
		return errors.New("ePDG did not assign an IPv4 or IPv6 address in CFG_REPLY")
	}

	// Extract outbound ESP SPI from SAr2
	spiOut := uint32(0)
	if sa := findPayload(payloads, plSA); len(sa) >= 12 {
		// Proposal header: LastSub(1) Res(1) Len(2) PropNum(1) ProtoID(1) SPISize(1) NumTrans(1) SPI(4)
		if sa[6] == 4 {
			spiOut = binary.BigEndian.Uint32(sa[8:12])
		}
	}
	if spiOut == 0 {
		return errors.New("ePDG did not return ESP SPI in SAr2")
	}

	// Derive Child SA KEYMAT = prf+(SK_d, Ni | Nr)
	intLen := 32
	if s.hashAlg == "sha1" {
		intLen = 20
	}
	seed := append(append([]byte(nil), s.ni...), s.nr...)
	km := PRFPlus(s.hashAlg, s.skD, seed, 2*s.encKeyLen+2*intLen)
	pos := 0
	encI := km[pos : pos+s.encKeyLen]
	pos += s.encKeyLen
	intI := km[pos : pos+intLen]
	pos += intLen
	encR := km[pos : pos+s.encKeyLen]
	pos += s.encKeyLen
	intR := km[pos : pos+intLen]

	s.Tunnel = &ESPTunnel{
		LocalIP:   s.VirtualIP,
		PeerAddr:  s.peer4500,
		UDP:       s.udp,
		SPIOut:    spiOut,
		SPIIn:     spiIn,
		EncKeyOut: encI,
		IntKeyOut: intI,
		EncKeyIn:  encR,
		IntKeyIn:  intR,
		HashAlg:   s.hashAlg,
	}
	return nil
}

func (s *IKESession) exchangeEncrypted(ctx context.Context, exch byte, inner []ikePayload) ([]ikePayload, error) {
	s.msgID++
	firstInner, innerBytes := marshalPayloads(inner)

	block, err := aes.NewCipher(s.skEi)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, 16)
	_, _ = rand.Read(iv)

	padLen := 16 - ((len(innerBytes) + 1) % 16)
	if padLen == 16 {
		padLen = 0
	}
	plain := make([]byte, len(innerBytes)+padLen+1)
	copy(plain, innerBytes)
	plain[len(plain)-1] = byte(padLen)

	ct := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, plain)

	icvLen := 16
	if s.hashAlg == "sha1" {
		icvLen = 12
	}
	skData := make([]byte, len(iv)+len(ct)+icvLen)
	copy(skData, iv)
	copy(skData[len(iv):], ct)

	// Build full packet with SK payload header (next payload inside SK = firstInner)
	pkt := make([]byte, 28+4+len(skData))
	copy(pkt[0:8], s.spiI[:])
	copy(pkt[8:16], s.spiR[:])
	pkt[16] = plSK
	pkt[17] = ikeVersion20
	pkt[18] = exch
	pkt[19] = ikeFlagInitiator
	binary.BigEndian.PutUint32(pkt[20:24], s.msgID)
	binary.BigEndian.PutUint32(pkt[24:28], uint32(len(pkt)))
	pkt[28] = firstInner
	binary.BigEndian.PutUint16(pkt[30:32], uint16(4+len(skData)))
	copy(pkt[32:], skData)

	icv := s.prf(s.skAi, pkt[:len(pkt)-icvLen])[:icvLen]
	copy(pkt[len(pkt)-icvLen:], icv)

	resp, err := s.sendRecvIKE(ctx, pkt)
	if err != nil {
		return nil, err
	}
	return s.decryptSKMessage(resp)
}

func (s *IKESession) decryptSKMessage(resp []byte) ([]ikePayload, error) {
	if len(resp) < 32 {
		return nil, errors.New("short encrypted IKE reply")
	}
	if resp[16] != plSK {
		return parseIKEPayloads(resp[16], resp[28:]), nil
	}
	icvLen := 16
	if s.hashAlg == "sha1" {
		icvLen = 12
	}
	if len(resp) < 32+16+icvLen {
		return nil, errors.New("truncated SK payload")
	}
	expected := s.prf(s.skAr, resp[:len(resp)-icvLen])[:icvLen]
	if !hmac.Equal(resp[len(resp)-icvLen:], expected) {
		return nil, errors.New("IKEv2 SK integrity check failed")
	}
	firstInner := resp[28]
	iv := resp[32:48]
	ct := resp[48 : len(resp)-icvLen]
	if len(ct)%16 != 0 {
		return nil, errors.New("unaligned SK ciphertext")
	}
	block, err := aes.NewCipher(s.skEr)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ct)
	padLen := int(plain[len(plain)-1])
	if padLen+1 > len(plain) {
		return nil, errors.New("invalid SK padding")
	}
	return parseIKEPayloads(firstInner, plain[:len(plain)-1-padLen]), nil
}

// ---- Wire encoding / decoding helpers ----

type ikePayload struct {
	ptype byte
	data  []byte
}

func marshalPayloads(pls []ikePayload) (byte, []byte) {
	if len(pls) == 0 {
		return plNone, nil
	}
	var out []byte
	for i, p := range pls {
		next := byte(plNone)
		if i+1 < len(pls) {
			next = pls[i+1].ptype
		}
		var hdr [4]byte
		hdr[0] = next
		binary.BigEndian.PutUint16(hdr[2:4], uint16(4+len(p.data)))
		out = append(out, hdr[:]...)
		out = append(out, p.data...)
	}
	return pls[0].ptype, out
}

func buildIKEMessage(spiI, spiR [8]byte, exch, flags byte, msgID uint32, pls []ikePayload) []byte {
	first, body := marshalPayloads(pls)
	out := make([]byte, 28+len(body))
	copy(out[0:8], spiI[:])
	copy(out[8:16], spiR[:])
	out[16] = first
	out[17] = ikeVersion20
	out[18] = exch
	out[19] = flags
	binary.BigEndian.PutUint32(out[20:24], msgID)
	binary.BigEndian.PutUint32(out[24:28], uint32(len(out)))
	copy(out[28:], body)
	return out
}

func parseIKEPayloads(firstType byte, b []byte) []ikePayload {
	var out []ikePayload
	cur := firstType
	for pos := 0; cur != plNone && pos+4 <= len(b); {
		next := b[pos]
		plen := int(binary.BigEndian.Uint16(b[pos+2 : pos+4]))
		if plen < 4 || pos+plen > len(b) {
			break
		}
		out = append(out, ikePayload{ptype: cur, data: append([]byte(nil), b[pos+4:pos+plen]...)})
		cur = next
		pos += plen
	}
	return out
}

func findPayload(pls []ikePayload, ptype byte) []byte {
	for _, p := range pls {
		if p.ptype == ptype {
			return p.data
		}
	}
	return nil
}

func findNotify(pls []ikePayload, ntype uint16) []byte {
	for _, p := range pls {
		if p.ptype == plNotify && len(p.data) >= 4 {
			if binary.BigEndian.Uint16(p.data[2:4]) == ntype {
				spiSz := int(p.data[1])
				if 4+spiSz <= len(p.data) {
					return p.data[4+spiSz:]
				}
			}
		}
	}
	return nil
}

func findFirstErrorNotify(pls []ikePayload) uint16 {
	for _, p := range pls {
		if p.ptype == plNotify && len(p.data) >= 4 {
			nt := binary.BigEndian.Uint16(p.data[2:4])
			if nt > 0 && nt < 16384 {
				return nt
			}
		}
	}
	return 0
}

func buildNotifyData(proto byte, ntype uint16, spi, data []byte) []byte {
	out := make([]byte, 4+len(spi)+len(data))
	out[0] = proto
	out[1] = byte(len(spi))
	binary.BigEndian.PutUint16(out[2:4], ntype)
	copy(out[4:], spi)
	copy(out[4+len(spi):], data)
	return out
}

func natHash(spiI, spiR [8]byte, addr *net.UDPAddr) []byte {
	h := sha1.New()
	h.Write(spiI[:])
	h.Write(spiR[:])
	ip4 := addr.IP.To4()
	if ip4 == nil {
		ip4 = net.IPv4zero.To4()
	}
	h.Write(ip4)
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], uint16(addr.Port))
	h.Write(p[:])
	return h.Sum(nil)
}

func buildKEPayload(dhGroup uint16, pub []byte) []byte {
	out := make([]byte, 4+len(pub))
	binary.BigEndian.PutUint16(out[0:2], dhGroup)
	copy(out[4:], pub)
	return out
}

func buildIDPayload(idType byte, data []byte) []byte {
	out := make([]byte, 4+len(data))
	out[0] = idType
	copy(out[4:], data)
	return out
}

func buildTransform(more bool, tType byte, tID uint16, keyBits uint16) []byte {
	tlen := 8
	if keyBits > 0 {
		tlen = 12
	}
	out := make([]byte, tlen)
	if more {
		out[0] = 3
	}
	binary.BigEndian.PutUint16(out[2:4], uint16(tlen))
	out[4] = tType
	binary.BigEndian.PutUint16(out[6:8], tID)
	if keyBits > 0 {
		binary.BigEndian.PutUint16(out[8:10], 0x800E) // TV Key Length
		binary.BigEndian.PutUint16(out[10:12], keyBits)
	}
	return out
}

func buildIKESAProposals() []byte {
	// Proposal 1: AES-CBC-128/256 + PRF-HMAC-SHA256/SHA1 + INTEG-HMAC-SHA256-128/SHA1-96 + DH14
	transforms := [][]byte{
		buildTransform(true, 1, 12, 128),  // ENCR_AES_CBC 128
		buildTransform(true, 1, 12, 256),  // ENCR_AES_CBC 256
		buildTransform(true, 2, 5, 0),     // PRF_HMAC_SHA2_256
		buildTransform(true, 2, 2, 0),     // PRF_HMAC_SHA1
		buildTransform(true, 3, 12, 0),    // AUTH_HMAC_SHA2_256_128
		buildTransform(true, 3, 2, 0),     // AUTH_HMAC_SHA1_96
		buildTransform(false, 4, 14, 0),   // DH Group 14 (2048-bit MODP)
	}
	var tbody []byte
	for _, t := range transforms {
		tbody = append(tbody, t...)
	}
	prop := make([]byte, 8+len(tbody))
	prop[0] = 0 // last proposal
	binary.BigEndian.PutUint16(prop[2:4], uint16(len(prop)))
	prop[4] = 1 // Proposal #1
	prop[5] = 1 // Protocol IKE
	prop[6] = 0 // SPI size = 0
	prop[7] = byte(len(transforms))
	copy(prop[8:], tbody)
	return prop
}

func buildESPProposals(spiIn uint32) []byte {
	transforms := [][]byte{
		buildTransform(true, 1, 12, 128), // ENCR_AES_CBC 128
		buildTransform(true, 1, 12, 256), // ENCR_AES_CBC 256
		buildTransform(true, 3, 12, 0),   // AUTH_HMAC_SHA2_256_128
		buildTransform(true, 3, 2, 0),    // AUTH_HMAC_SHA1_96
		buildTransform(false, 5, 0, 0),   // No ESN
	}
	var tbody []byte
	for _, t := range transforms {
		tbody = append(tbody, t...)
	}
	prop := make([]byte, 12+len(tbody))
	prop[0] = 0
	binary.BigEndian.PutUint16(prop[2:4], uint16(len(prop)))
	prop[4] = 1 // Proposal #1
	prop[5] = 3 // Protocol ESP
	prop[6] = 4 // SPI size = 4
	prop[7] = byte(len(transforms))
	binary.BigEndian.PutUint32(prop[8:12], spiIn)
	copy(prop[12:], tbody)
	return prop
}

func (s *IKESession) parseSelectedIKESA(sa []byte) {
	if len(sa) < 8 {
		return
	}
	spiSz := int(sa[6])
	pos := 8 + spiSz
	for pos+8 <= len(sa) {
		tlen := int(binary.BigEndian.Uint16(sa[pos+2 : pos+4]))
		if tlen < 8 || pos+tlen > len(sa) {
			break
		}
		tType := sa[pos+4]
		tID := binary.BigEndian.Uint16(sa[pos+6 : pos+8])
		if tType == 1 && tID == 12 && tlen >= 12 {
			bits := binary.BigEndian.Uint16(sa[pos+10 : pos+12])
			if bits == 256 {
				s.encKeyLen = 32
			} else {
				s.encKeyLen = 16
			}
		} else if tType == 2 {
			if tID == 2 {
				s.hashAlg = "sha1"
			} else {
				s.hashAlg = "sha256"
			}
		}
		pos += tlen
	}
}

func buildCFGRequest() []byte {
	// Request dual-stack IPv4 + IPv6 internal addresses, DNS, and P-CSCF (3GPP TS 24.302)
	attrs := []uint16{
		cfgAttrInternalIP4,
		cfgAttrInternalIP6,
		cfgAttrInternalDNS4,
		cfgAttrInternalDNS6,
		cfgAttrPCSCFIP4,
		cfgAttrPCSCFIP6,
	}
	out := make([]byte, 4+len(attrs)*4)
	out[0] = cfgRequest
	for i, a := range attrs {
		binary.BigEndian.PutUint16(out[4+i*4:6+i*4], a)
		binary.BigEndian.PutUint16(out[6+i*4:8+i*4], 0)
	}
	return out
}

func buildAnyTS() []byte {
	// Dual-stack traffic selectors: TS #1 = IPv4 0.0.0.0-255.255.255.255, TS #2 = IPv6 :: - ffff:...
	out := make([]byte, 4+16+40)
	out[0] = 2 // Num TS = 2

	// TS #1: TS_IPV4_ADDR_RANGE (type 7, len 16)
	ts4 := out[4:20]
	ts4[0] = 7
	ts4[1] = 0 // Any protocol
	binary.BigEndian.PutUint16(ts4[2:4], 16)
	binary.BigEndian.PutUint16(ts4[4:6], 0)
	binary.BigEndian.PutUint16(ts4[6:8], 65535)
	copy(ts4[8:12], []byte{0, 0, 0, 0})
	copy(ts4[12:16], []byte{255, 255, 255, 255})

	// TS #2: TS_IPV6_ADDR_RANGE (type 8, len 40)
	ts6 := out[20:60]
	ts6[0] = 8
	ts6[1] = 0 // Any protocol
	binary.BigEndian.PutUint16(ts6[2:4], 40)
	binary.BigEndian.PutUint16(ts6[4:6], 0)
	binary.BigEndian.PutUint16(ts6[6:8], 65535)
	// start = :: (already zeros)
	for i := 24; i < 40; i++ {
		ts6[i] = 0xFF
	}
	return out
}

// FormatNAI constructs the 3GPP TS 23.003 EAP-AKA / EAP-AKA' root NAI from IMSI, MCC, MNC.
func FormatNAI(imsi, mcc, mnc string, akaPrime bool) string {
	prefix := "0"
	if akaPrime {
		prefix = "6"
	}
	mnc3 := strings.TrimSpace(mnc)
	if len(mnc3) == 2 {
		mnc3 = "0" + mnc3
	}
	return fmt.Sprintf("%s%s@nai.epc.mnc%s.mcc%s.3gppnetwork.org", prefix, imsi, mnc3, mcc)
}

func hexShort(b []byte) string {
	h := hex.EncodeToString(b)
	if len(h) > 16 {
		return h[:16] + "..."
	}
	return h
}
