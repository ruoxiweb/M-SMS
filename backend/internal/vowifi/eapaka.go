package vowifi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/m-sms/m-sms/internal/simauth"
)

const (
	eapCodeRequest  = 1
	eapCodeResponse = 2
	eapCodeSuccess  = 3
	eapCodeFailure  = 4

	eapTypeIdentity = 1
	eapTypeAKA      = 23 // RFC 4187
	eapTypeAKAPrime = 50 // RFC 5448

	akaSubtypeChallenge    = 1
	akaSubtypeSyncFailure  = 4
	akaSubtypeIdentity     = 5
	akaSubtypeNotification = 12

	atRAND        = 1
	atAUTN        = 2
	atRES         = 3
	atAUTS        = 4
	atPadding     = 6
	atMAC         = 11
	atIdentity    = 14
	atKDFInput    = 23
	atKDF         = 24
	atCheckcode   = 134
)

// AKAEngine executes EAP-AKA (RFC 4187) and EAP-AKA' (RFC 5448) state transitions using a SIM card.
type AKAEngine struct {
	Identity string // e.g., 0310260...@nai.epc.mnc260.mcc310.3gppnetwork.org
	USIMAID  string
	AuthFunc func(ctx context.Context, aid string, randBytes, autnBytes []byte) (*simauth.AKAResult, error)

	// Derived session material populated after successful challenge
	Kencr []byte
	Kaut  []byte
	MSK   []byte
	EMSK  []byte
}

// ProcessEAP handles an incoming EAP packet from the ePDG and returns the EAP response (or nil on EAP-Success).
func (e *AKAEngine) ProcessEAP(ctx context.Context, pkt []byte) (resp []byte, done bool, err error) {
	if len(pkt) < 4 {
		return nil, false, errors.New("short EAP packet")
	}
	code := pkt[0]
	id := pkt[1]
	length := int(binary.BigEndian.Uint16(pkt[2:4]))
	if length > len(pkt) || length < 4 {
		return nil, false, fmt.Errorf("invalid EAP length %d (buf %d)", length, len(pkt))
	}
	pkt = pkt[:length]

	switch code {
	case eapCodeSuccess:
		return nil, true, nil
	case eapCodeFailure:
		return nil, false, errors.New("ePDG returned EAP-Failure (check SIM VoWiFi provisioning / E911 / IP region)")
	case eapCodeRequest:
		if len(pkt) < 5 {
			return nil, false, errors.New("EAP-Request missing type")
		}
		eapType := pkt[4]
		switch eapType {
		case eapTypeIdentity:
			return buildEAPIdentityResponse(id, e.Identity), false, nil
		case eapTypeAKA, eapTypeAKAPrime:
			return e.handleAKARequest(ctx, id, eapType, pkt)
		default:
			return nil, false, fmt.Errorf("unsupported EAP type %d", eapType)
		}
	default:
		return nil, false, fmt.Errorf("unexpected EAP code %d", code)
	}
}

func buildEAPIdentityResponse(id byte, identity string) []byte {
	out := make([]byte, 5+len(identity))
	out[0] = eapCodeResponse
	out[1] = id
	binary.BigEndian.PutUint16(out[2:4], uint16(len(out)))
	out[4] = eapTypeIdentity
	copy(out[5:], identity)
	return out
}

func (e *AKAEngine) handleAKARequest(ctx context.Context, id byte, eapType byte, pkt []byte) ([]byte, bool, error) {
	if len(pkt) < 8 {
		return nil, false, errors.New("short EAP-AKA packet")
	}
	subtype := pkt[5]
	attrs := parseAKAAttrs(pkt[8:])

	switch subtype {
	case akaSubtypeIdentity:
		// Respond with AT_IDENTITY
		idAttr := encodeATIdentity(e.Identity)
		return buildAKAPacket(eapCodeResponse, id, eapType, akaSubtypeIdentity, idAttr), false, nil

	case akaSubtypeNotification:
		return buildAKAPacket(eapCodeResponse, id, eapType, akaSubtypeNotification, nil), false, nil

	case akaSubtypeChallenge:
		randRaw := attrs[atRAND]
		autnRaw := attrs[atAUTN]
		if len(randRaw) < 18 || len(autnRaw) < 18 {
			return nil, false, errors.New("EAP-AKA challenge missing AT_RAND or AT_AUTN")
		}
		randBytes := randRaw[2:18]
		autnBytes := autnRaw[2:18]

		akaRes, err := e.AuthFunc(ctx, e.USIMAID, randBytes, autnBytes)
		if err != nil {
			return nil, false, fmt.Errorf("SIM AKA authenticate: %w", err)
		}

		// Handle SQN Synchronization Failure (RFC 4187 §9.6)
		if akaRes.SyncFailure {
			autsAttr := make([]byte, 2+len(akaRes.AUTS))
			autsAttr[0] = atAUTS
			autsAttr[1] = byte(len(autsAttr) / 4)
			copy(autsAttr[2:], akaRes.AUTS)
			return buildAKAPacket(eapCodeResponse, id, eapType, akaSubtypeSyncFailure, autsAttr), false, nil
		}

		// Derive session keys according to EAP-AKA vs EAP-AKA'
		if eapType == eapTypeAKAPrime {
			netName := extractKDFInput(attrs[atKDFInput])
			if netName == "" {
				netName = "WLAN"
			}
			sqnXorAK := autnBytes[:6]
			ckP, ikP := DeriveAKAPrimeKeys(akaRes.CK, akaRes.IK, netName, sqnXorAK)
			e.Kencr, e.Kaut, e.MSK, e.EMSK = DeriveAKAPrimeSessionKeys(e.Identity, ckP, ikP)
		} else {
			e.Kencr, e.Kaut, e.MSK, e.EMSK = DeriveAKASessionKeys(e.Identity, akaRes.CK, akaRes.IK)
		}

		// Verify incoming AT_MAC if present
		if macRaw, ok := attrs[atMAC]; ok && len(macRaw) >= 18 {
			peerMAC := macRaw[2:18]
			expected := computeEAPAKAMAC(eapType, e.Kaut, pkt)
			if !bytes.Equal(peerMAC, expected) {
				return nil, false, errors.New("EAP-AKA incoming AT_MAC verification failed")
			}
		}

		// Build EAP-Response/AKA-Challenge with AT_RES + AT_MAC
		resAttr := encodeATRes(akaRes.RES)
		macAttr := make([]byte, 20)
		macAttr[0] = atMAC
		macAttr[1] = 5 // 20 bytes / 4
		body := append(resAttr, macAttr...)
		resp := buildAKAPacket(eapCodeResponse, id, eapType, akaSubtypeChallenge, body)

		// Compute AT_MAC over full response packet (with AT_MAC value zeroed)
		macVal := computeEAPAKAMAC(eapType, e.Kaut, resp)
		copy(resp[len(resp)-16:], macVal)
		return resp, false, nil

	default:
		return nil, false, fmt.Errorf("unsupported EAP-AKA subtype %d", subtype)
	}
}

func buildAKAPacket(code, id, eapType, subtype byte, attrs []byte) []byte {
	out := make([]byte, 8+len(attrs))
	out[0] = code
	out[1] = id
	binary.BigEndian.PutUint16(out[2:4], uint16(len(out)))
	out[4] = eapType
	out[5] = subtype
	// out[6..7] reserved = 0
	copy(out[8:], attrs)
	return out
}

func parseAKAAttrs(b []byte) map[byte][]byte {
	out := make(map[byte][]byte)
	for pos := 0; pos+2 <= len(b); {
		t := b[pos]
		l := int(b[pos+1]) * 4
		if l < 4 || pos+l > len(b) {
			break
		}
		out[t] = b[pos+2 : pos+l]
		pos += l
	}
	return out
}

func extractKDFInput(raw []byte) string {
	if len(raw) < 2 {
		return ""
	}
	n := int(binary.BigEndian.Uint16(raw[:2]))
	if 2+n > len(raw) {
		n = len(raw) - 2
	}
	return string(raw[2 : 2+n])
}

func encodeATIdentity(id string) []byte {
	total := 4 + len(id)
	pad := (4 - (total % 4)) % 4
	out := make([]byte, total+pad)
	out[0] = atIdentity
	out[1] = byte(len(out) / 4)
	binary.BigEndian.PutUint16(out[2:4], uint16(len(id)))
	copy(out[4:], id)
	return out
}

func encodeATRes(res []byte) []byte {
	total := 4 + len(res)
	pad := (4 - (total % 4)) % 4
	out := make([]byte, total+pad)
	out[0] = atRES
	out[1] = byte(len(out) / 4)
	binary.BigEndian.PutUint16(out[2:4], uint16(len(res)*8)) // bit length per RFC 4187
	copy(out[4:], res)
	return out
}

func computeEAPAKAMAC(eapType byte, kaut []byte, pkt []byte) []byte {
	// Zero out the 16-byte AT_MAC value inside a copy of pkt
	cp := append([]byte(nil), pkt...)
	for pos := 8; pos+4 <= len(cp); {
		t := cp[pos]
		l := int(cp[pos+1]) * 4
		if l < 4 || pos+l > len(cp) {
			break
		}
		if t == atMAC && l >= 20 {
			for i := pos + 4; i < pos+20; i++ {
				cp[i] = 0
			}
			break
		}
		pos += l
	}
	if eapType == eapTypeAKAPrime {
		mac := hmac.New(sha256.New, kaut)
		mac.Write(cp)
		return mac.Sum(nil)[:16]
	}
	mac := hmac.New(sha1.New, kaut)
	mac.Write(cp)
	return mac.Sum(nil)[:16]
}

// DeriveAKAPrimeKeys computes CK' and IK' per RFC 5448 §3.3 / 3GPP TS 33.402 Annex A.2.
func DeriveAKAPrimeKeys(ck, ik []byte, networkName string, sqnXorAK []byte) (ckPrime, ikPrime []byte) {
	key := make([]byte, 0, len(ck)+len(ik))
	key = append(key, ck...)
	key = append(key, ik...)

	s := make([]byte, 0, 1+len(networkName)+2+len(sqnXorAK)+2)
	s = append(s, 0x20) // FC = 0x20
	s = append(s, []byte(networkName)...)
	s = append(s, byte(len(networkName)>>8), byte(len(networkName)))
	s = append(s, sqnXorAK...)
	s = append(s, 0x00, 0x06)

	mac := hmac.New(sha256.New, key)
	mac.Write(s)
	out := mac.Sum(nil)
	return out[:16], out[16:32]
}

// DeriveAKAPrimeSessionKeys derives K_encr(16), K_aut(32), MSK(64), EMSK(64) via RFC 5448 PRF'.
func DeriveAKAPrimeSessionKeys(identity string, ckPrime, ikPrime []byte) (kEncr, kAut, msk, emsk []byte) {
	key := make([]byte, 0, len(ikPrime)+len(ckPrime))
	key = append(key, ikPrime...)
	key = append(key, ckPrime...)
	seed := append([]byte("EAP-AKA'"), []byte(identity)...)

	// Need 16 + 32 + 32 (K_re) + 64 + 64 = 208 bytes
	mk := prfPrimeSHA256(key, seed, 208)
	kEncr = append([]byte(nil), mk[0:16]...)
	kAut = append([]byte(nil), mk[16:48]...)
	// mk[48:80] = K_re
	msk = append([]byte(nil), mk[80:144]...)
	emsk = append([]byte(nil), mk[144:208]...)
	return
}

func prfPrimeSHA256(key, seed []byte, outLen int) []byte {
	out := make([]byte, 0, outLen+32)
	var prev []byte
	for ctr := byte(1); len(out) < outLen; ctr++ {
		mac := hmac.New(sha256.New, key)
		mac.Write(prev)
		mac.Write(seed)
		mac.Write([]byte{ctr})
		prev = mac.Sum(nil)
		out = append(out, prev...)
	}
	return out[:outLen]
}

// DeriveAKASessionKeys derives K_encr(16), K_aut(16), MSK(64), EMSK(64) per RFC 4187 §7 + FIPS 186-2.
func DeriveAKASessionKeys(identity string, ck, ik []byte) (kEncr, kAut, msk, emsk []byte) {
	h := sha1.New()
	h.Write([]byte(identity))
	h.Write(ik)
	h.Write(ck)
	mk := h.Sum(nil) // 20 bytes

	// RFC 4187 Appendix A FIPS 186-2 PRF (160 bytes needed)
	buf := fips1862PRF(mk, 160)
	kEncr = append([]byte(nil), buf[0:16]...)
	kAut = append([]byte(nil), buf[16:32]...)
	msk = append([]byte(nil), buf[32:96]...)
	emsk = append([]byte(nil), buf[96:160]...)
	return
}

// fips1862PRF implements the SHA-1 G(t, c) function specified in RFC 4187 / RFC 4186 Appendix A.
func fips1862PRF(xkey []byte, outLen int) []byte {
	var state [20]byte
	copy(state[:], xkey)

	out := make([]byte, 0, outLen+40)
	for len(out) < outLen {
		for i := 0; i < 2; i++ {
			w := sha1G(state[:])
			out = append(out, w...)
			// XKEY = (1 + XKEY + w) mod 2^160
			addMod160(&state, w)
		}
	}
	return out[:outLen]
}

func sha1G(c []byte) []byte {
	// Single 512-bit SHA-1 compression block (no padding) with standard IV
	var block [64]byte
	copy(block[:], c)
	var w [80]uint32
	for i := 0; i < 16; i++ {
		w[i] = binary.BigEndian.Uint32(block[i*4 : i*4+4])
	}
	for i := 16; i < 80; i++ {
		v := w[i-3] ^ w[i-8] ^ w[i-14] ^ w[i-16]
		w[i] = (v << 1) | (v >> 31)
	}
	h0 := uint32(0x67452301)
	h1 := uint32(0xEFCDAB89)
	h2 := uint32(0x98BADCFE)
	h3 := uint32(0x10325476)
	h4 := uint32(0xC3D2E1F0)
	a, b, cc, d, e := h0, h1, h2, h3, h4
	for i := 0; i < 80; i++ {
		var f, k uint32
		switch {
		case i < 20:
			f = (b & cc) | ((^b) & d)
			k = 0x5A827999
		case i < 40:
			f = b ^ cc ^ d
			k = 0x6ED9EBA1
		case i < 60:
			f = (b & cc) | (b & d) | (cc & d)
			k = 0x8F1BBCDC
		default:
			f = b ^ cc ^ d
			k = 0xCA62C1D6
		}
		temp := ((a << 5) | (a >> 27)) + f + e + k + w[i]
		e = d
		d = cc
		cc = (b << 30) | (b >> 2)
		b = a
		a = temp
	}
	h0 += a
	h1 += b
	h2 += cc
	h3 += d
	h4 += e
	res := make([]byte, 20)
	binary.BigEndian.PutUint32(res[0:4], h0)
	binary.BigEndian.PutUint32(res[4:8], h1)
	binary.BigEndian.PutUint32(res[8:12], h2)
	binary.BigEndian.PutUint32(res[12:16], h3)
	binary.BigEndian.PutUint32(res[16:20], h4)
	return res
}

func addMod160(dst *[20]byte, w []byte) {
	carry := uint32(1)
	for i := 19; i >= 0; i-- {
		sum := uint32(dst[i]) + uint32(w[i]) + carry
		dst[i] = byte(sum & 0xFF)
		carry = sum >> 8
	}
}
