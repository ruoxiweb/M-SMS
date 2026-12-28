package vowifi

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/m-sms/m-sms/internal/simauth"
)

// DecodedRPSMS holds an SMS-DELIVER TPDU unwrapped from a 3GPP TS 24.011 RP-DATA message.
type DecodedRPSMS struct {
	MTI     byte
	MsgRef  byte
	TPDU    []byte // raw SMS-DELIVER TPDU (without SMSC prefix)
	FullPDU string // hex string with 0x00 SMSC prefix ready for pdu.Decode()
}

// DecodeRPSMS parses a 3GPP TS 24.011 RP-DATA (Network -> MS, MTI=0x01) payload carried in SIP MESSAGE.
func DecodeRPSMS(b []byte) (*DecodedRPSMS, error) {
	if len(b) < 6 {
		return nil, errors.New("RP-DATA too short")
	}
	mti := b[0] & 0x07
	if mti != 0x01 {
		return nil, fmt.Errorf("unexpected RP MTI 0x%02X (want 0x01 RP-DATA N->MS)", mti)
	}
	msgRef := b[1]
	pos := 2

	// RP-Originator Address (LV)
	origLen := int(b[pos])
	pos += 1 + origLen
	if pos >= len(b) {
		return nil, errors.New("truncated RP-Originator Address")
	}

	// RP-Destination Address (LV, usually 0x00 for MT SMS)
	destLen := int(b[pos])
	pos += 1 + destLen
	if pos >= len(b) {
		return nil, errors.New("truncated RP-Destination Address")
	}

	// RP-User-Data (LV: 1-byte length followed by SMS-DELIVER TPDU)
	udLen := int(b[pos])
	pos++
	if pos+udLen > len(b) {
		udLen = len(b) - pos
	}
	tpdu := append([]byte(nil), b[pos:pos+udLen]...)
	// Prepend 0x00 (empty SMSC) so standard pdu.Decode() parses it directly
	full := append([]byte{0x00}, tpdu...)
	return &DecodedRPSMS{
		MTI:     mti,
		MsgRef:  msgRef,
		TPDU:    tpdu,
		FullPDU: strings.ToUpper(hex.EncodeToString(full)),
	}, nil
}

// EncodeRPAck constructs a 3GPP TS 24.011 RP-ACK (MS -> Network, MTI=0x02) with RP-User-Data
// SMS-DELIVER-REPORT (IEI=0x41, len=2, TP-MTI=0x00, TP-PI=0x00) for MT SMS acknowledgement.
func EncodeRPAck(msgRef byte) []byte {
	return []byte{0x02, msgRef, 0x41, 0x02, 0x00, 0x00}
}

// EncodeRPDataMO constructs a 3GPP TS 24.011 RP-DATA (MS -> Network, MTI=0x00) for sending SMS over IMS.
func EncodeRPDataMO(msgRef byte, tpdu []byte) []byte {
	out := make([]byte, 0, 5+len(tpdu))
	out = append(out, 0x00, msgRef) // MTI=0x00 (MS->N), RP-MR
	out = append(out, 0x00)         // RP-Originator Address (len 0)
	out = append(out, 0x00)         // RP-Destination Address (let IP-SM-GW fill SMSC)
	out = append(out, byte(len(tpdu)))
	out = append(out, tpdu...)
	return out
}

// IMSClient implements a pure-userspace 3GPP IMS SIP client running inside the ePDG ESP tunnel.
// It supports:
//   - Automatic SIP/TCP (preferred, MSS=1220) with UDP fallback
//   - RFC 3329 / 3GPP TS 33.203 sec-agree (ipsec-3gpp Transport Mode ESP using ISIM/USIM CK & IK)
//   - Automatic 420 fallback if a carrier P-CSCF does not support sec-agree
//   - IMS-AKA (AKAv1-MD5) challenge + SQN resync (auts)
//   - RFC 3680 SUBSCRIBE (Event: reg), inbound MT-SMS (SIP MESSAGE application/vnd.3gpp.sms) + RP-ACK
type IMSClient struct {
	Tunnel        *ESPTunnel
	PCSCFIP       net.IP
	Identity      *simauth.SIMIdentity
	AuthFunc      func(ctx context.Context, aid string, randBytes, autnBytes []byte) (*simauth.AKAResult, error)
	OnSMS         func(fullPDUHex string)
	OnPhoneNumber func(phone string)
	Logf          func(format string, args ...any)
	IKE           *IKESession // optional: handles ePDG-initiated IKEv2 DPD probes

	clientPortC uint16
	clientPortS uint16
	clientSPIC  uint32
	clientSPIS  uint32

	callID      string
	fromTag     string
	sipInstance string
	cseq        atomic.Uint32

	mu             sync.Mutex
	useTCP         bool
	useSecAgree    bool
	useInnerIPsec  bool
	deregAttempted bool
	targetPort     uint16
	securityVerify string
	lastAuthHeader string
	regExpires     int
	registered     bool
	associatedURI  string
	serviceRoutes  []string
	activeTCP      *InnerTCPConn

	waitMu  sync.Mutex
	waiters map[uint32]chan sipRawMsg

	framerMu sync.Mutex
	framers  map[*InnerTCPConn]*SIPStreamFramer

	rxCancel context.CancelFunc
	rxDone   chan struct{}
	closed   atomic.Bool
}

type sipRawMsg struct {
	raw           []byte
	fromTCP       *InnerTCPConn
	srcIP         net.IP
	udpSrcPort    uint16
	udpDstPort    uint16
	viaInnerIPsec bool
}

func NewIMSClient(
	tunnel *ESPTunnel,
	pcscfIP net.IP,
	id *simauth.SIMIdentity,
	authFn func(ctx context.Context, aid string, randBytes, autnBytes []byte) (*simauth.AKAResult, error),
	onSMS func(string),
	logf func(string, ...any),
) *IMSClient {
	var rb [16]byte
	_, _ = rand.Read(rb[:])

	// Pick random even clientPortC in 32000..40000 and clientPortS = clientPortC + 1
	basePort := uint16(32000 + (int(binary.BigEndian.Uint16(rb[0:2])%4000) * 2))
	baseSPI := (binary.BigEndian.Uint32(rb[2:6]) & 0x3FFFFFFF) + 0x10000
	uuid := fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x",
		binary.BigEndian.Uint32(rb[0:4]),
		binary.BigEndian.Uint16(rb[4:6]),
		binary.BigEndian.Uint16(rb[6:8])&0x0FFF,
		binary.BigEndian.Uint16(rb[8:10])&0x0FFF,
		rb[10:16],
	)

	return &IMSClient{
		Tunnel:      tunnel,
		PCSCFIP:     pcscfIP,
		Identity:    id,
		AuthFunc:    authFn,
		OnSMS:       onSMS,
		Logf:        logf,
		clientPortC: basePort,
		clientPortS: basePort + 1,
		clientSPIC:  baseSPI,
		clientSPIS:  baseSPI + 1,
		callID:      hex.EncodeToString(rb[0:6]) + "@" + tunnel.LocalIP.String(),
		fromTag:     hex.EncodeToString(rb[6:10]),
		sipInstance: uuid,
		useSecAgree: true,
		targetPort:  5060,
		regExpires:  3600,
		waiters:     make(map[uint32]chan sipRawMsg),
		framers:     make(map[*InnerTCPConn]*SIPStreamFramer),
	}
}

func (c *IMSClient) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

func (c *IMSClient) sipUser() string {
	u := strings.TrimPrefix(strings.TrimPrefix(c.Identity.IMPU, "sip:"), "sips:")
	if at := strings.IndexByte(u, '@'); at > 0 {
		return u[:at]
	}
	return c.Identity.IMSI
}

func (c *IMSClient) startRX(parentCtx context.Context) {
	if c.rxDone != nil {
		return
	}
	rxCtx, cancel := context.WithCancel(parentCtx)
	c.rxCancel = cancel
	c.rxDone = make(chan struct{})

	go func() {
		defer close(c.rxDone)
		for {
			if rxCtx.Err() != nil {
				return
			}
			rctx, rcancel := context.WithTimeout(rxCtx, 400*time.Millisecond)
			_, raw, err := c.Tunnel.UDP.RecvFrom(rctx)
			rcancel()
			if err != nil {
				continue
			}
			if len(raw) <= 1 {
				continue // RFC 3948 1-byte NAT-T keepalive
			}
			// Handle IKEv2 control packets (4-byte zero non-ESP marker, e.g., ePDG DPD probes)
			if len(raw) >= 32 && binary.BigEndian.Uint32(raw[:4]) == 0 {
				if c.IKE != nil {
					c.IKE.HandleIKEPacket(raw)
				}
				continue
			}
			if len(raw) < 28 {
				continue
			}
			innerIP, outerProto, err := c.Tunnel.DecryptESP(raw)
			if err != nil || (outerProto != 4 && outerProto != 41) {
				if err != nil {
					c.logf("Outer ESP decrypt err (len=%d): %v", len(raw), err)
				}
				continue
			}
			if outerProto == 41 {
				var ready bool
				innerIP, ready, err = c.Tunnel.ReassembleIPv6(innerIP)
				if err != nil || !ready {
					continue
				}
			}

			srcIP, proto, payload, viaInnerIPsec, err := c.Tunnel.ExtractInnerPayload(innerIP, outerProto)
			if err != nil {
				c.logf("Inner payload extract err (proto=%d, innerIPsec=%v, len=%d): %v", proto, viaInnerIPsec, len(innerIP), err)
				continue
			}
			if proto != 6 && proto != 17 && proto != 58 && proto != 1 {
				c.logf("RX inner IP unexpected proto=%d len=%d innerIPsec=%v", proto, len(payload), viaInnerIPsec)
			}

			switch proto {
			case 17: // UDP
				if len(payload) < 8 {
					continue
				}
				srcPort := binary.BigEndian.Uint16(payload[0:2])
				dstPort := binary.BigEndian.Uint16(payload[2:4])
				udpLen := int(binary.BigEndian.Uint16(payload[4:6]))
				if udpLen < 8 || udpLen > len(payload) {
					continue
				}
				udpBody := append([]byte(nil), payload[8:udpLen]...)
				if len(udpBody) > 0 {
					c.handleSIPMessage(sipRawMsg{
						raw:           udpBody,
						srcIP:         srcIP,
						udpSrcPort:    srcPort,
						udpDstPort:    dstPort,
						viaInnerIPsec: viaInnerIPsec,
					})
				}
			case 6: // TCP
				c.Tunnel.HandleInnerTCP(srcIP, payload, viaInnerIPsec,
					func(conn *InnerTCPConn, chunk []byte) {
						c.framerMu.Lock()
						fr := c.framers[conn]
						if fr == nil {
							fr = &SIPStreamFramer{}
							c.framers[conn] = fr
						}
						c.framerMu.Unlock()
						for _, msgBytes := range fr.Push(chunk) {
							c.handleSIPMessage(sipRawMsg{
								raw:           msgBytes,
								fromTCP:       conn,
								srcIP:         srcIP,
								udpSrcPort:    conn.RemotePort,
								udpDstPort:    conn.LocalPort,
								viaInnerIPsec: conn.UseInnerIPsec,
							})
						}
					},
					func(srcPort, dstPort uint16, innerIPsec bool) {
						c.logf("Accepted inbound P-CSCF TCP SYN (%d -> %d, innerIPsec=%v)", srcPort, dstPort, innerIPsec)
					},
				)
			}
		}
	}()
}

// Close sends a graceful SIP deregister (Expires: 0) if registered, stops the RX loop,
// closes any active TCP connections, and clears the inner IPsec SA.
func (c *IMSClient) Close() {
	if !c.closed.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	wasReg := c.registered
	authHdr := c.lastAuthHeader
	c.registered = false
	c.mu.Unlock()
	if wasReg && authHdr != "" {
		seq := c.cseq.Add(1)
		_ = c.sendSIPOneWay([]byte(c.buildRegister(seq, authHdr, 0)))
		time.Sleep(150 * time.Millisecond)
	}
	c.mu.Lock()
	tcpConn := c.activeTCP
	c.activeTCP = nil
	c.mu.Unlock()
	if tcpConn != nil {
		tcpConn.Close()
	}
	if c.rxCancel != nil {
		c.rxCancel()
	}
	if c.rxDone != nil {
		<-c.rxDone
	}
	c.Tunnel.SetInnerSA(nil)
}

// Register probes SIP/TCP vs SIP/UDP, negotiates 3GPP sec-agree (Gm IPsec Transport Mode),
// solves the SIM IMS-AKA 401 challenge, and completes IMS SIP registration (200 OK).
func (c *IMSClient) Register(ctx context.Context) error {
	c.startRX(ctx)
	succeeded := false
	defer func() {
		if !succeeded {
			c.Close()
		}
	}()

	// Probe TCP 5060 first (preferred by T-Mobile / Ericsson / Mavenir and avoids IPv6 fragmentation)
	c.logf("Probing SIP/TCP to P-CSCF %s:5060 (port-c=%d, port-s=%d, spi-c=%d, spi-s=%d)...",
		formatSIPHost(c.PCSCFIP), c.clientPortC, c.clientPortS, c.clientSPIC, c.clientSPIS)
	if tcpConn, err := c.Tunnel.OpenTCP(c.clientPortC, c.PCSCFIP, 5060, false, 3*time.Second); err == nil {
		c.mu.Lock()
		c.useTCP = true
		c.activeTCP = tcpConn
		c.mu.Unlock()
		c.logf("TCP 5060 connected -> using SIP/TCP with sec-agree")
	} else {
		c.mu.Lock()
		c.useTCP = false
		c.mu.Unlock()
		c.logf("TCP 5060 unavailable (%v) -> falling back to SIP/UDP with sec-agree", err)
	}

	if err := c.runRegisterLoop(ctx); err != nil {
		return err
	}
	succeeded = true
	return nil
}

func (c *IMSClient) runRegisterLoop(ctx context.Context) error {
	aid := c.Identity.ISIMAID
	if aid == "" {
		aid = c.Identity.USIMAID
	}
	uri := "sip:" + c.Identity.Domain
	authHdr := fmt.Sprintf(`Digest username="%s", realm="%s", nonce="", uri="%s", response=""`,
		c.Identity.IMPI, c.Identity.Domain, uri)

	for attempt := 1; attempt <= 6; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cseq := c.cseq.Add(1)
		c.mu.Lock()
		expires := c.regExpires
		useTCP := c.useTCP
		innerSec := c.useInnerIPsec
		secAgree := c.useSecAgree
		dstPort := c.targetPort
		c.mu.Unlock()

		req := c.buildRegister(cseq, authHdr, expires)
		protoStr := "UDP"
		if useTCP {
			protoStr = "TCP"
		}
		c.logf("Sending REGISTER #%d (%s, CSeq=%d, dst=%s:%d, secAgree=%v, innerIPsec=%v, %dB)...",
			attempt, protoStr, cseq, formatSIPHost(c.PCSCFIP), dstPort, secAgree, innerSec, len(req))

		respMsg, err := c.sendSIPAndWait(ctx, cseq, []byte(req), 7*time.Second)
		if err != nil {
			// If plaintext TCP timed out, automatically fall back to UDP 5060
			if useTCP && !innerSec {
				c.logf("SIP/TCP 5060 timed out (%v), falling back to SIP/UDP 5060...", err)
				c.closeActiveTCP()
				c.mu.Lock()
				c.useTCP = false
				c.mu.Unlock()
				continue
			}
			return fmt.Errorf("SIP REGISTER #%d failed: %w", attempt, err)
		}

		resp := string(respMsg.raw)
		status := parseSIPStatus(resp)
		firstLine, _, _ := strings.Cut(resp, "\r\n")
		c.logf("SIP REGISTER reply (%d): %s", status, firstLine)

		switch status {
		case 200:
			// If stale bindings (e.g., old cellular2 VoLTE or previous dead sessions) exist alongside ours,
			// clear them once over the active protected channel via Contact: * / Expires: 0 and re-register cleanly.
			if c.hasStaleContacts(resp) {
				c.mu.Lock()
				alreadyTried := c.deregAttempted
				c.deregAttempted = true
				c.mu.Unlock()
				if !alreadyTried {
					c.logf("Detected stale IMS bindings (e.g., cellular2/old sessions); clearing via Contact: * Expires: 0...")
					if cleanResp, cleanAuth, err := c.clearStaleAndReregister(ctx, aid, uri, authHdr); err == nil && cleanResp != "" {
						resp = cleanResp
						if cleanAuth != "" {
							authHdr = cleanAuth
						}
					} else if err != nil {
						c.logf("Stale binding cleanup skipped (%v); continuing with active registration", err)
					}
				}
			}
			c.onRegisterSuccess(resp, authHdr)
			return nil

		case 420: // Bad Extension (P-CSCF does not support sec-agree)
			if secAgree {
				c.logf("P-CSCF returned 420 (Unsupported: %s); disabling sec-agree and retrying...", getSIPHeader(resp, "Unsupported"))
				c.closeActiveTCP()
				c.Tunnel.SetInnerSA(nil)
				c.mu.Lock()
				c.useSecAgree = false
				c.useInnerIPsec = false
				c.targetPort = 5060
				c.securityVerify = ""
				c.mu.Unlock()
				continue
			}
			return fmt.Errorf("SIP REGISTER rejected with 420")

		case 423: // Interval Too Brief
			if minExp, err := strconv.Atoi(strings.TrimSpace(getSIPHeader(resp, "Min-Expires"))); err == nil && minExp > 0 {
				c.mu.Lock()
				c.regExpires = minExp
				c.mu.Unlock()
				c.logf("Adjusted Expires to Min-Expires=%ds", minExp)
				continue
			}
			return fmt.Errorf("SIP REGISTER rejected with 423")

		case 401:
			wwwAuth := getSIPHeader(resp, "WWW-Authenticate")
			if wwwAuth == "" {
				return errors.New("401 missing WWW-Authenticate header")
			}
			nonceB64 := extractQuotedParam(wwwAuth, "nonce")
			realm := extractQuotedParam(wwwAuth, "realm")
			qop := extractQuotedParam(wwwAuth, "qop")
			opaque := extractQuotedParam(wwwAuth, "opaque")
			alg := extractTokenParam(wwwAuth, "algorithm")
			if alg == "" {
				alg = "AKAv1-MD5"
			}
			if realm == "" {
				realm = c.Identity.Domain
			}
			nonceBytes, err := base64.StdEncoding.DecodeString(nonceB64)
			if err != nil || len(nonceBytes) < 32 {
				return errors.New("invalid IMS AKA nonce in 401 WWW-Authenticate")
			}

			akaRes, err := c.AuthFunc(ctx, aid, nonceBytes[:16], nonceBytes[16:32])
			if err != nil {
				return fmt.Errorf("IMS SIM AKA authenticate: %w", err)
			}
			if akaRes.SyncFailure {
				autsB64 := base64.StdEncoding.EncodeToString(akaRes.AUTS)
				c.logf("IMS AKA SQN sync failure -> retrying REGISTER with auts")
				opaquePart := ""
				if opaque != "" {
					opaquePart = fmt.Sprintf(`, opaque="%s"`, opaque)
				}
				authHdr = fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", response="", algorithm=%s, auts="%s"%s`,
					c.Identity.IMPI, realm, nonceB64, uri, alg, autsB64, opaquePart)
				continue
			}

			// Parse Security-Server and install inner SIP IPsec Transport Mode SA (RFC 3329 / 3GPP TS 33.203)
			secServerHeaders := getAllSIPHeaders(resp, "Security-Server")
			if len(secServerHeaders) > 0 && secAgree {
				combinedSecServer := strings.Join(secServerHeaders, ", ")
				c.logf("Received Security-Server: %s", combinedSecServer)
				sa := c.parseSecurityServer(combinedSecServer, akaRes.IK, akaRes.CK)
				if sa == nil {
					return fmt.Errorf("no supported ipsec-3gpp algorithm in Security-Server: %s", combinedSecServer)
				}
				c.Tunnel.SetInnerSA(sa)
				c.closeActiveTCP()
				c.mu.Lock()
				c.targetPort = sa.ServerPortS
				c.useInnerIPsec = true
				c.securityVerify = combinedSecServer
				wantTCP := c.useTCP
				c.mu.Unlock()
				c.logf("Installed inner SIP IPsec SA (alg=%s, ealg=%s, server port-s=%d, spi-s=%d, server port-c=%d, spi-c=%d)",
					sa.Alg, sa.EAlg, sa.ServerPortS, sa.ServerSPIS, sa.ServerPortC, sa.ServerSPIC)

				if wantTCP {
					protTCP, err := c.Tunnel.OpenTCP(c.clientPortC, c.PCSCFIP, sa.ServerPortS, true, 4*time.Second)
					if err != nil {
						c.logf("Protected TCP (%d -> %d) failed (%v), switching to protected UDP", c.clientPortC, sa.ServerPortS, err)
						c.mu.Lock()
						c.useTCP = false
						c.mu.Unlock()
					} else {
						c.mu.Lock()
						c.activeTCP = protTCP
						c.mu.Unlock()
						c.logf("Protected TCP connected (%d -> %d) via inner SIP IPsec!", c.clientPortC, sa.ServerPortS)
					}
				}
			}

			authHdr = buildDigestAKAAuthHeader(c.Identity.IMPI, realm, nonceB64, uri, "REGISTER", qop, opaque, akaRes.RES)
			continue

		default:
			c.logf("SIP REGISTER rejected (%d): %s", status, strings.ReplaceAll(strings.TrimSpace(resp), "\r\n", " | "))
			return fmt.Errorf("unexpected SIP REGISTER status %d", status)
		}
	}
	return errors.New("IMS SIP REGISTER exceeded maximum attempts")
}

func (c *IMSClient) hasStaleContacts(resp string) bool {
	contacts := strings.Join(getAllSIPHeaders(resp, "Contact"), ", ")
	if contacts == "" {
		return false
	}
	return strings.Contains(strings.ToLower(contacts), "cellular2") || strings.Count(contacts, "<sip:") > 1
}

func (c *IMSClient) clearStaleAndReregister(ctx context.Context, aid, uri, authHdr string) (string, string, error) {
	solve401 := func(resp401 string) (string, error) {
		www := getSIPHeader(resp401, "WWW-Authenticate")
		nonceB64 := extractQuotedParam(www, "nonce")
		realm := extractQuotedParam(www, "realm")
		qop := extractQuotedParam(www, "qop")
		opaque := extractQuotedParam(www, "opaque")
		if realm == "" {
			realm = c.Identity.Domain
		}
		nb, err := base64.StdEncoding.DecodeString(nonceB64)
		if err != nil || len(nb) < 32 {
			return "", errors.New("invalid 401 nonce during cleanup")
		}
		aka, err := c.AuthFunc(ctx, aid, nb[:16], nb[16:32])
		if err != nil || aka.SyncFailure {
			return "", fmt.Errorf("SIM AKA failed during cleanup: %v", err)
		}
		return buildDigestAKAAuthHeader(c.Identity.IMPI, realm, nonceB64, uri, "REGISTER", qop, opaque, aka.RES), nil
	}

	// Step 1: Contact: * Expires: 0
	seqD := c.cseq.Add(1)
	deregReq := c.buildDeregisterAll(seqD, authHdr)
	if dr, err := c.sendSIPAndWait(ctx, seqD, []byte(deregReq), 5*time.Second); err == nil {
		stD := parseSIPStatus(string(dr.raw))
		if stD == 401 {
			if authD, err := solve401(string(dr.raw)); err == nil {
				seqD2 := c.cseq.Add(1)
				if dr2, err := c.sendSIPAndWait(ctx, seqD2, []byte(c.buildDeregisterAll(seqD2, authD)), 5*time.Second); err == nil {
					c.logf("Cleared stale IMS bindings (status=%d)", parseSIPStatus(string(dr2.raw)))
				}
			}
		} else {
			c.logf("Cleared stale IMS bindings (status=%d)", stD)
		}
	}

	// Step 2: Immediately re-register our single clean binding
	c.mu.Lock()
	expires := c.regExpires
	c.mu.Unlock()
	seqR := c.cseq.Add(1)
	regReq := c.buildRegister(seqR, authHdr, expires)
	rr, err := c.sendSIPAndWait(ctx, seqR, []byte(regReq), 6*time.Second)
	if err != nil {
		return "", "", err
	}
	stR := parseSIPStatus(string(rr.raw))
	if stR == 200 {
		return string(rr.raw), authHdr, nil
	}
	if stR == 401 {
		authR, err := solve401(string(rr.raw))
		if err != nil {
			return "", "", err
		}
		seqR2 := c.cseq.Add(1)
		rr2, err := c.sendSIPAndWait(ctx, seqR2, []byte(c.buildRegister(seqR2, authR, expires)), 6*time.Second)
		if err != nil {
			return "", "", err
		}
		if parseSIPStatus(string(rr2.raw)) == 200 {
			return string(rr2.raw), authR, nil
		}
		return "", "", fmt.Errorf("clean re-REGISTER returned %d", parseSIPStatus(string(rr2.raw)))
	}
	return "", "", fmt.Errorf("clean re-REGISTER returned %d", stR)
}

func (c *IMSClient) onRegisterSuccess(resp, authHdr string) {
	// Parse P-Associated-URI
	assocHeaders := getAllSIPHeaders(resp, "P-Associated-URI")
	var assocSIP string
	for _, h := range assocHeaders {
		for _, part := range strings.Split(h, ",") {
			u := extractFirstAngleURI(part)
			if strings.HasPrefix(strings.ToLower(u), "sip:") && assocSIP == "" {
				assocSIP = u
			}
		}
	}
	if assocSIP == "" {
		assocSIP = c.Identity.IMPU
	}

	// Auto-extract MSISDN from P-Associated-URI (e.g., <sip:+12137854967@msg.pc.t-mobile.com>)
	if phone := extractPhoneFromAssociatedURIs(assocHeaders); phone != "" && c.OnPhoneNumber != nil {
		c.OnPhoneNumber(phone)
	}

	// Parse Service-Route
	var routes []string
	for _, h := range getAllSIPHeaders(resp, "Service-Route") {
		for _, part := range strings.Split(h, ",") {
			if p := strings.TrimSpace(part); p != "" {
				routes = append(routes, p)
			}
		}
	}

	// Parse Expires
	exp := c.regExpires
	if contact := getSIPHeader(resp, "Contact"); contact != "" {
		re := regexp.MustCompile(`(?i)expires=(\d+)`)
		if m := re.FindStringSubmatch(contact); len(m) >= 2 {
			if v, err := strconv.Atoi(m[1]); err == nil && v >= 60 {
				exp = v
			}
		}
	}

	contactCount := strings.Count(strings.Join(getAllSIPHeaders(resp, "Contact"), ", "), "<sip:")
	c.mu.Lock()
	c.registered = true
	c.lastAuthHeader = authHdr
	c.associatedURI = assocSIP
	c.serviceRoutes = routes
	c.regExpires = exp
	useTCP := c.useTCP
	innerSec := c.useInnerIPsec
	c.mu.Unlock()

	protoStr := "SIP/UDP"
	if useTCP {
		protoStr = "SIP/TCP"
	}
	c.logf("IMS SIP REGISTER 200 OK! (%s, innerIPsec=%v, contacts=%d, URI=%s, expires=%ds) Listening for SMS-over-IP...",
		protoStr, innerSec, contactCount, assocSIP, exp)

	// Send RFC 3680 SUBSCRIBE (Event: reg) over the active protected channel
	subSeq := c.cseq.Add(1)
	subReq := c.buildSubscribeReg(subSeq, assocSIP, routes)
	c.logf("Sending SUBSCRIBE (Event: reg, CSeq=%d) for %s...", subSeq, assocSIP)
	_ = c.sendSIPOneWay([]byte(subReq))
}

// ServeLoop maintains NAT-T keepalives, TCP CRLF keepalives, and periodic IMS re-registration
// while the background RX goroutine dispatches incoming SIP MESSAGE / NOTIFY / OPTIONS.
func (c *IMSClient) ServeLoop(ctx context.Context) error {
	defer c.Close()

	c.mu.Lock()
	exp := c.regExpires
	c.mu.Unlock()
	reRegInterval := time.Duration(exp/2) * time.Second
	if reRegInterval < 60*time.Second {
		reRegInterval = 60 * time.Second
	}
	if reRegInterval > 25*time.Minute {
		reRegInterval = 25 * time.Minute
	}

	reReg := time.NewTicker(reRegInterval)
	defer reReg.Stop()
	natKA := time.NewTicker(20 * time.Second)
	defer natKA.Stop()
	tcpKA := time.NewTicker(45 * time.Second)
	defer tcpKA.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.rxDone:
			return errors.New("IMS RX loop stopped")
		case <-natKA.C:
			// RFC 3948 1-byte NAT-T keepalive to keep UDP 4500 NAT/proxy mapping alive
			_ = c.Tunnel.UDP.SendTo(c.Tunnel.PeerAddr, []byte{0xFF})
		case <-tcpKA.C:
			c.mu.Lock()
			useTCP := c.useTCP
			conn := c.activeTCP
			dstPort := c.targetPort
			innerSec := c.useInnerIPsec
			c.mu.Unlock()
			if useTCP {
				if conn != nil && conn.IsConnected() {
					// RFC 5626 TCP SIP CRLF keepalive
					_ = conn.SendData([]byte("\r\n\r\n"))
				} else {
					c.logf("Idle SIP/TCP connection closed, reconnecting (%d -> %d, innerIPsec=%v)...", c.clientPortC, dstPort, innerSec)
					if newConn, err := c.Tunnel.OpenTCP(c.clientPortC, c.PCSCFIP, dstPort, innerSec, 4*time.Second); err == nil {
						c.mu.Lock()
						c.activeTCP = newConn
						c.mu.Unlock()
					}
				}
			}
		case <-reReg.C:
			c.mu.Lock()
			authHdr := c.lastAuthHeader
			expires := c.regExpires
			c.mu.Unlock()
			if authHdr == "" {
				continue
			}
			seq := c.cseq.Add(1)
			req := c.buildRegister(seq, authHdr, expires)
			c.logf("Refreshing IMS registration (CSeq=%d)...", seq)
			if respMsg, err := c.sendSIPAndWait(ctx, seq, []byte(req), 7*time.Second); err == nil {
				st := parseSIPStatus(string(respMsg.raw))
				if st == 200 {
					c.logf("IMS re-REGISTER 200 OK")
				} else if st == 401 {
					c.logf("IMS re-REGISTER challenged with 401, re-authenticating...")
					if err := c.runRegisterLoop(ctx); err != nil {
						return err
					}
				} else {
					c.logf("IMS re-REGISTER returned %d", st)
				}
			}
		}
	}
}

func (c *IMSClient) handleSIPMessage(m sipRawMsg) {
	head, body, _ := bytes.Cut(m.raw, []byte("\r\n\r\n"))
	headStr := string(head)
	firstLine, _, _ := strings.Cut(headStr, "\r\n")

	// SIP Response
	if strings.HasPrefix(headStr, "SIP/2.0 ") {
		status := parseSIPStatus(headStr)
		cseqNum := parseCSeqNum(getSIPHeader(headStr, "CSeq"))
		if status >= 100 && status < 200 {
			c.logf("Inbound provisional SIP: %s (CSeq=%d)", firstLine, cseqNum)
			return
		}
		c.waitMu.Lock()
		ch := c.waiters[cseqNum]
		c.waitMu.Unlock()
		if ch != nil {
			select {
			case ch <- m:
			default:
			}
			return
		}
		c.logf("Inbound SIP response: %s (CSeq=%d, innerIPsec=%v)", firstLine, cseqNum, m.viaInnerIPsec)
		return
	}

	// Inbound SIP Request (MESSAGE / NOTIFY / OPTIONS / etc.)
	c.logf("Inbound SIP from [%s]:%d (tcp=%v, innerIPsec=%v): %s (body=%dB)",
		m.srcIP, m.udpSrcPort, m.fromTCP != nil, m.viaInnerIPsec, firstLine, len(body))

	if strings.HasPrefix(headStr, "OPTIONS ") || strings.HasPrefix(headStr, "NOTIFY ") {
		if strings.HasPrefix(headStr, "NOTIFY ") && len(body) > 0 {
			activeContacts := strings.Count(string(body), `state="active"`)
			c.logf("NOTIFY reginfo acknowledged (%d bytes, active entries=%d)", len(body), activeContacts)
		}
		c.sendSimpleOK(m, headStr)
		return
	}
	if !strings.HasPrefix(headStr, "MESSAGE ") {
		return
	}

	// Send SIP 200 OK immediately on the exact transport the MESSAGE arrived on
	c.sendSimpleOK(m, headStr)

	ct := strings.ToLower(getSIPHeader(headStr, "Content-Type"))
	if strings.Contains(ct, "application/vnd.3gpp.sms") && len(body) > 0 {
		rp, err := DecodeRPSMS(body)
		if err != nil {
			c.logf("Failed to decode 3GPP RP-DATA from SIP MESSAGE: %v (raw=%X)", err, body)
			return
		}
		c.logf("Received SMS-over-IMS (RP-MR=%d, %d bytes TPDU)", rp.MsgRef, len(rp.TPDU))

		// Acknowledge with 6-byte RP-ACK routed to incoming P-Asserted-Identity (or From) via P-CSCF + Service-Route
		ackTarget := extractFirstAngleURI(getSIPHeader(headStr, "P-Asserted-Identity"))
		if ackTarget == "" {
			ackTarget = extractFirstAngleURI(getSIPHeader(headStr, "From"))
		}
		if ackTarget == "" {
			ackTarget = "sip:" + c.Identity.Domain
		}
		ackBody := EncodeRPAck(rp.MsgRef)
		ackSIP := c.buildSIPMessage(ackTarget, ackBody)
		if err := c.sendSIPOneWay(ackSIP); err != nil {
			c.logf("Failed to send RP-ACK: %v", err)
		}

		if c.OnSMS != nil {
			c.OnSMS(rp.FullPDU)
		}
	}
}

func (c *IMSClient) sendSimpleOK(m sipRawMsg, headStr string) {
	var sb strings.Builder
	sb.WriteString("SIP/2.0 200 OK\r\n")
	for _, v := range getAllSIPHeaders(headStr, "Via") {
		sb.WriteString("Via: " + v + "\r\n")
	}
	from := getSIPHeader(headStr, "From")
	to := getSIPHeader(headStr, "To")
	if !strings.Contains(strings.ToLower(to), ";tag=") {
		to += ";tag=" + c.fromTag
	}
	sb.WriteString("From: " + from + "\r\n")
	sb.WriteString("To: " + to + "\r\n")
	sb.WriteString("Call-ID: " + getSIPHeader(headStr, "Call-ID") + "\r\n")
	sb.WriteString("CSeq: " + getSIPHeader(headStr, "CSeq") + "\r\n")
	sb.WriteString("Content-Length: 0\r\n\r\n")
	okBytes := []byte(sb.String())

	if m.fromTCP != nil && m.fromTCP.IsConnected() {
		_ = m.fromTCP.SendData(okBytes)
		return
	}
	srcPort := m.udpDstPort
	if m.viaInnerIPsec {
		srcPort = c.clientPortS
	}
	_ = c.Tunnel.SendSIPUDP(srcPort, m.srcIP, m.udpSrcPort, okBytes, m.viaInnerIPsec)
}

func (c *IMSClient) sendSIPOneWay(sipBytes []byte) error {
	c.mu.Lock()
	useTCP := c.useTCP
	conn := c.activeTCP
	dstPort := c.targetPort
	innerSec := c.useInnerIPsec
	c.mu.Unlock()

	if useTCP {
		if conn == nil || !conn.IsConnected() {
			var err error
			conn, err = c.Tunnel.OpenTCP(c.clientPortC, c.PCSCFIP, dstPort, innerSec, 4*time.Second)
			if err != nil {
				return err
			}
			c.mu.Lock()
			c.activeTCP = conn
			c.mu.Unlock()
		}
		return conn.SendData(sipBytes)
	}
	return c.Tunnel.SendSIPUDP(c.clientPortC, c.PCSCFIP, dstPort, sipBytes, innerSec)
}

func (c *IMSClient) sendSIPAndWait(ctx context.Context, cseq uint32, sipBytes []byte, timeout time.Duration) (sipRawMsg, error) {
	ch := make(chan sipRawMsg, 1)
	c.waitMu.Lock()
	c.waiters[cseq] = ch
	c.waitMu.Unlock()
	defer func() {
		c.waitMu.Lock()
		delete(c.waiters, cseq)
		c.waitMu.Unlock()
	}()

	c.mu.Lock()
	useTCP := c.useTCP
	dstPort := c.targetPort
	innerSec := c.useInnerIPsec
	c.mu.Unlock()

	if useTCP {
		if err := c.sendSIPOneWay(sipBytes); err != nil {
			return sipRawMsg{}, err
		}
		select {
		case resp := <-ch:
			return resp, nil
		case <-time.After(timeout):
			return sipRawMsg{}, errors.New("timeout waiting for SIP/TCP response")
		case <-ctx.Done():
			return sipRawMsg{}, ctx.Err()
		}
	}

	// UDP with up to 3 retransmissions
	perTry := timeout / 2
	if perTry < 2*time.Second {
		perTry = 2 * time.Second
	}
	for retry := 0; retry < 3; retry++ {
		if err := c.Tunnel.SendSIPUDP(c.clientPortC, c.PCSCFIP, dstPort, sipBytes, innerSec); err != nil {
			return sipRawMsg{}, err
		}
		select {
		case resp := <-ch:
			return resp, nil
		case <-time.After(perTry):
		case <-ctx.Done():
			return sipRawMsg{}, ctx.Err()
		}
	}
	return sipRawMsg{}, errors.New("timeout waiting for SIP/UDP response")
}

func (c *IMSClient) closeActiveTCP() {
	c.mu.Lock()
	conn := c.activeTCP
	c.activeTCP = nil
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
		c.framerMu.Lock()
		delete(c.framers, conn)
		c.framerMu.Unlock()
	}
}

func (c *IMSClient) parseSecurityServer(secServer string, ik, ck []byte) *InnerSIPSA {
	type cand struct {
		q     float64
		alg   string
		ealg  string
		spiC  uint32
		spiS  uint32
		portC uint16
		portS uint16
	}
	var cands []cand
	for _, rawEntry := range strings.Split(secServer, ",") {
		entry := strings.TrimSpace(rawEntry)
		if !strings.HasPrefix(strings.ToLower(entry), "ipsec-3gpp") {
			continue
		}
		params := make(map[string]string)
		for _, part := range strings.Split(entry, ";")[1:] {
			k, v, ok := strings.Cut(part, "=")
			if ok {
				params[strings.ToLower(strings.TrimSpace(k))] = strings.ToLower(strings.TrimSpace(v))
			}
		}
		alg := params["alg"]
		ealg := params["ealg"]
		if ealg == "" {
			ealg = "null"
		}
		if alg != "hmac-sha-1-96" && alg != "hmac-md5-96" {
			continue
		}
		if ealg != "aes-cbc" && ealg != "null" && ealg != "des-ede3-cbc" {
			continue
		}
		spiC, err1 := strconv.ParseUint(params["spi-c"], 10, 32)
		spiS, err2 := strconv.ParseUint(params["spi-s"], 10, 32)
		portC, err3 := strconv.ParseUint(params["port-c"], 10, 16)
		portS, err4 := strconv.ParseUint(params["port-s"], 10, 16)
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			continue
		}
		q := 0.5
		if qv, err := strconv.ParseFloat(params["q"], 64); err == nil {
			q = qv
		}
		cands = append(cands, cand{
			q:     q,
			alg:   alg,
			ealg:  ealg,
			spiC:  uint32(spiC),
			spiS:  uint32(spiS),
			portC: uint16(portC),
			portS: uint16(portS),
		})
	}
	if len(cands) == 0 {
		return nil
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].q > cands[j].q })
	best := cands[0]
	return &InnerSIPSA{
		Alg:         best.alg,
		EAlg:        best.ealg,
		IK:          append([]byte(nil), ik...),
		CK:          append([]byte(nil), ck...),
		ClientSPIC:  c.clientSPIC,
		ClientSPIS:  c.clientSPIS,
		ServerSPIC:  best.spiC,
		ServerSPIS:  best.spiS,
		ClientPortC: c.clientPortC,
		ClientPortS: c.clientPortS,
		ServerPortC: best.portC,
		ServerPortS: best.portS,
	}
}

func formatSIPHost(ip net.IP) string {
	if ip.To4() == nil {
		return "[" + ip.String() + "]"
	}
	return ip.String()
}

func (c *IMSClient) buildRegister(seq uint32, authHeader string, expires int) string {
	c.mu.Lock()
	useTCP := c.useTCP
	useSecAgree := c.useSecAgree
	secVerify := c.securityVerify
	c.mu.Unlock()

	branch := fmt.Sprintf("z9hG4bKmsms%d", time.Now().UnixNano())
	host := formatSIPHost(c.Tunnel.LocalIP)
	protoUpper := "UDP"
	transportParam := ";transport=udp"
	if useTCP {
		protoUpper = "TCP"
		transportParam = ";transport=tcp"
	}
	contactPort := c.clientPortC
	if useSecAgree {
		contactPort = c.clientPortS
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("REGISTER sip:%s SIP/2.0\r\n", c.Identity.Domain))
	sb.WriteString(fmt.Sprintf("Via: SIP/2.0/%s %s:%d;branch=%s;rport\r\n", protoUpper, host, c.clientPortC, branch))
	sb.WriteString("Max-Forwards: 70\r\n")
	sb.WriteString(fmt.Sprintf("From: <%s>;tag=%s\r\n", c.Identity.IMPU, c.fromTag))
	sb.WriteString(fmt.Sprintf("To: <%s>\r\n", c.Identity.IMPU))
	sb.WriteString(fmt.Sprintf("Call-ID: %s\r\n", c.callID))
	sb.WriteString(fmt.Sprintf("CSeq: %d REGISTER\r\n", seq))
	sb.WriteString(fmt.Sprintf("Contact: <sip:%s@%s:%d%s>;+g.3gpp.icsi-ref=\"urn%%3Aurn-7%%3A3gpp-service.ims.icsi.mmtel\";+g.3gpp.smsip;+g.3gpp.accesstype=\"wlan\";+sip.instance=\"<urn:uuid:%s>\";expires=%d\r\n",
		c.sipUser(), host, contactPort, transportParam, c.sipInstance, expires))
	sb.WriteString(fmt.Sprintf("Expires: %d\r\n", expires))
	sb.WriteString("Allow: INVITE, ACK, CANCEL, BYE, UPDATE, PRACK, MESSAGE, NOTIFY, OPTIONS\r\n")
	if useSecAgree {
		sb.WriteString("Supported: path, sec-agree\r\n")
		sb.WriteString("Require: sec-agree\r\n")
		sb.WriteString("Proxy-Require: sec-agree\r\n")
		sb.WriteString(fmt.Sprintf("Security-Client: ipsec-3gpp; alg=hmac-sha-1-96; ealg=aes-cbc; prot=esp; mod=trans; spi-c=%d; spi-s=%d; port-c=%d; port-s=%d, ipsec-3gpp; alg=hmac-sha-1-96; ealg=null; prot=esp; mod=trans; spi-c=%d; spi-s=%d; port-c=%d; port-s=%d\r\n",
			c.clientSPIC, c.clientSPIS, c.clientPortC, c.clientPortS,
			c.clientSPIC, c.clientSPIS, c.clientPortC, c.clientPortS))
		if secVerify != "" {
			sb.WriteString("Security-Verify: " + secVerify + "\r\n")
		}
	} else {
		sb.WriteString("Supported: path\r\n")
	}
	sb.WriteString("Authorization: " + authHeader + "\r\n")
	sb.WriteString("P-Access-Network-Info: IEEE-802.11;i-wlan-node-id=000000000000;country=US\r\n")
	sb.WriteString("User-Agent: IM-client/OMA1.0 M-SMS/0.3.0\r\n")
	sb.WriteString("Content-Length: 0\r\n\r\n")
	return sb.String()
}

func (c *IMSClient) buildDeregisterAll(seq uint32, authHeader string) string {
	c.mu.Lock()
	useTCP := c.useTCP
	useSecAgree := c.useSecAgree
	secVerify := c.securityVerify
	c.mu.Unlock()

	branch := fmt.Sprintf("z9hG4bKmsdereg%d", time.Now().UnixNano())
	host := formatSIPHost(c.Tunnel.LocalIP)
	protoUpper := "UDP"
	if useTCP {
		protoUpper = "TCP"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("REGISTER sip:%s SIP/2.0\r\n", c.Identity.Domain))
	sb.WriteString(fmt.Sprintf("Via: SIP/2.0/%s %s:%d;branch=%s;rport\r\n", protoUpper, host, c.clientPortC, branch))
	sb.WriteString("Max-Forwards: 70\r\n")
	sb.WriteString(fmt.Sprintf("From: <%s>;tag=%s\r\n", c.Identity.IMPU, c.fromTag))
	sb.WriteString(fmt.Sprintf("To: <%s>\r\n", c.Identity.IMPU))
	sb.WriteString(fmt.Sprintf("Call-ID: %s\r\n", c.callID))
	sb.WriteString(fmt.Sprintf("CSeq: %d REGISTER\r\n", seq))
	sb.WriteString("Contact: *\r\n")
	sb.WriteString("Expires: 0\r\n")
	if useSecAgree {
		sb.WriteString("Supported: path, sec-agree\r\n")
		sb.WriteString("Require: sec-agree\r\n")
		sb.WriteString("Proxy-Require: sec-agree\r\n")
		if secVerify != "" {
			sb.WriteString("Security-Verify: " + secVerify + "\r\n")
		}
	}
	if authHeader != "" {
		sb.WriteString("Authorization: " + authHeader + "\r\n")
	}
	sb.WriteString("P-Access-Network-Info: IEEE-802.11;i-wlan-node-id=000000000000;country=US\r\n")
	sb.WriteString("User-Agent: IM-client/OMA1.0 M-SMS/0.3.0\r\n")
	sb.WriteString("Content-Length: 0\r\n\r\n")
	return sb.String()
}

// extractPhoneFromAssociatedURIs extracts an E.164 MSISDN (e.g. "+12137854967") from IMS P-Associated-URI headers.
func extractPhoneFromAssociatedURIs(headers []string) string {
	var fallback string
	reDigits := regexp.MustCompile(`^\+?\d{7,15}$`)
	for _, h := range headers {
		for _, part := range strings.Split(h, ",") {
			u := extractFirstAngleURI(part)
			if u == "" {
				continue
			}
			low := strings.ToLower(u)
			var candidate string
			if strings.HasPrefix(low, "tel:") {
				candidate = strings.SplitN(u[4:], ";", 2)[0]
			} else if strings.HasPrefix(low, "sip:") || strings.HasPrefix(low, "sips:") {
				rest := u[strings.IndexByte(u, ':')+1:]
				if at := strings.IndexByte(rest, '@'); at > 0 {
					candidate = rest[:at]
				}
			}
			candidate = strings.TrimSpace(candidate)
			if !reDigits.MatchString(candidate) {
				continue
			}
			// Skip raw 15-digit IMSI entries
			if !strings.HasPrefix(candidate, "+") && len(candidate) == 15 {
				continue
			}
			if strings.HasPrefix(candidate, "+") {
				return candidate
			}
			if fallback == "" {
				fallback = "+" + candidate
			}
		}
	}
	return fallback
}

func (c *IMSClient) buildSIPMessage(targetURI string, rpPayload []byte) []byte {
	c.mu.Lock()
	useTCP := c.useTCP
	useSecAgree := c.useSecAgree
	secVerify := c.securityVerify
	dstPort := c.targetPort
	fromURI := c.associatedURI
	routes := append([]string(nil), c.serviceRoutes...)
	c.mu.Unlock()
	if fromURI == "" {
		fromURI = c.Identity.IMPU
	}

	seq := c.cseq.Add(1)
	branch := fmt.Sprintf("z9hG4bKmsmsg%d", time.Now().UnixNano())
	msgCallID := fmt.Sprintf("msg-%d@%s", time.Now().UnixNano(), c.Tunnel.LocalIP.String())
	host := formatSIPHost(c.Tunnel.LocalIP)
	pcscfHost := formatSIPHost(c.PCSCFIP)
	protoUpper := "UDP"
	transportParam := ""
	if useTCP {
		protoUpper = "TCP"
		transportParam = ";transport=tcp"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("MESSAGE %s SIP/2.0\r\n", targetURI))
	sb.WriteString(fmt.Sprintf("Via: SIP/2.0/%s %s:%d;branch=%s;rport\r\n", protoUpper, host, c.clientPortC, branch))
	sb.WriteString("Max-Forwards: 70\r\n")
	sb.WriteString(fmt.Sprintf("Route: <sip:%s:%d%s;lr>\r\n", pcscfHost, dstPort, transportParam))
	for _, r := range routes {
		sb.WriteString("Route: " + r + "\r\n")
	}
	sb.WriteString(fmt.Sprintf("From: <%s>;tag=%s\r\n", fromURI, c.fromTag))
	sb.WriteString(fmt.Sprintf("To: <%s>\r\n", targetURI))
	sb.WriteString(fmt.Sprintf("P-Preferred-Identity: <%s>\r\n", fromURI))
	sb.WriteString(fmt.Sprintf("Call-ID: %s\r\n", msgCallID))
	sb.WriteString(fmt.Sprintf("CSeq: %d MESSAGE\r\n", seq))
	sb.WriteString("Accept-Contact: *;+g.3gpp.smsip\r\n")
	sb.WriteString("P-Access-Network-Info: IEEE-802.11;i-wlan-node-id=000000000000;country=US\r\n")
	if useSecAgree && secVerify != "" {
		sb.WriteString("Require: sec-agree\r\n")
		sb.WriteString("Proxy-Require: sec-agree\r\n")
		sb.WriteString("Security-Verify: " + secVerify + "\r\n")
	}
	sb.WriteString("Content-Type: application/vnd.3gpp.sms\r\n")
	sb.WriteString(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(rpPayload)))
	return append([]byte(sb.String()), rpPayload...)
}

func (c *IMSClient) buildSubscribeReg(seq uint32, impu string, serviceRoutes []string) string {
	c.mu.Lock()
	useTCP := c.useTCP
	useSecAgree := c.useSecAgree
	secVerify := c.securityVerify
	dstPort := c.targetPort
	c.mu.Unlock()

	branch := fmt.Sprintf("z9hG4bKmssub%d", time.Now().UnixNano())
	host := formatSIPHost(c.Tunnel.LocalIP)
	pcscfHost := formatSIPHost(c.PCSCFIP)
	protoUpper := "UDP"
	transportParam := ";transport=udp"
	if useTCP {
		protoUpper = "TCP"
		transportParam = ";transport=tcp"
	}
	contactPort := c.clientPortC
	if useSecAgree {
		contactPort = c.clientPortS
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("SUBSCRIBE %s SIP/2.0\r\n", impu))
	sb.WriteString(fmt.Sprintf("Via: SIP/2.0/%s %s:%d;branch=%s;rport\r\n", protoUpper, host, c.clientPortC, branch))
	sb.WriteString(fmt.Sprintf("Route: <sip:%s:%d%s;lr>\r\n", pcscfHost, dstPort, transportParam))
	for _, r := range serviceRoutes {
		sb.WriteString("Route: " + r + "\r\n")
	}
	sb.WriteString("Max-Forwards: 70\r\n")
	sb.WriteString(fmt.Sprintf("From: <%s>;tag=sub%s\r\n", impu, c.fromTag))
	sb.WriteString(fmt.Sprintf("To: <%s>\r\n", impu))
	sb.WriteString(fmt.Sprintf("P-Preferred-Identity: <%s>\r\n", impu))
	sb.WriteString(fmt.Sprintf("Call-ID: sub-%s\r\n", c.callID))
	sb.WriteString(fmt.Sprintf("CSeq: %d SUBSCRIBE\r\n", seq))
	sb.WriteString("Event: reg\r\n")
	sb.WriteString("Expires: 3600\r\n")
	sb.WriteString("Accept: application/reginfo+xml\r\n")
	sb.WriteString(fmt.Sprintf("Contact: <sip:%s@%s:%d%s>;+g.3gpp.smsip\r\n", c.sipUser(), host, contactPort, transportParam))
	sb.WriteString("P-Access-Network-Info: IEEE-802.11;i-wlan-node-id=000000000000;country=US\r\n")
	if useSecAgree && secVerify != "" {
		sb.WriteString("Require: sec-agree\r\n")
		sb.WriteString("Proxy-Require: sec-agree\r\n")
		sb.WriteString("Security-Verify: " + secVerify + "\r\n")
	}
	sb.WriteString("Content-Length: 0\r\n\r\n")
	return sb.String()
}

func extractFirstAngleURI(hdr string) string {
	start := strings.IndexByte(hdr, '<')
	end := strings.IndexByte(hdr, '>')
	if start >= 0 && end > start+1 {
		return strings.TrimSpace(hdr[start+1 : end])
	}
	return ""
}

func buildDigestAKAAuthHeader(username, realm, nonce, uri, method, qop, opaque string, resBytes []byte) string {
	ha1 := md5Hex(append(append([]byte(username+":"+realm+":"), resBytes...), []byte{}...))
	ha2 := md5Hex([]byte(method + ":" + uri))
	opaquePart := ""
	if opaque != "" {
		opaquePart = fmt.Sprintf(`, opaque="%s"`, opaque)
	}
	if strings.Contains(qop, "auth") {
		cnonce := "msms01234567"
		nc := "00000001"
		resp := md5Hex([]byte(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, nonce, nc, cnonce, ha2)))
		return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=AKAv1-MD5, qop=auth, nc=%s, cnonce="%s"%s, response="%s"`,
			username, realm, nonce, uri, nc, cnonce, opaquePart, resp)
	}
	resp := md5Hex([]byte(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2)))
	return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=AKAv1-MD5%s, response="%s"`,
		username, realm, nonce, uri, opaquePart, resp)
}

func md5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func parseSIPStatus(resp string) int {
	var code int
	fmt.Sscanf(resp, "SIP/2.0 %d", &code)
	return code
}

func parseCSeqNum(cseqHdr string) uint32 {
	var n uint32
	fmt.Sscanf(strings.TrimSpace(cseqHdr), "%d", &n)
	return n
}

func getSIPHeader(msg, name string) string {
	all := getAllSIPHeaders(msg, name)
	if len(all) > 0 {
		return all[0]
	}
	return ""
}

func getAllSIPHeaders(msg, name string) []string {
	head, _, _ := strings.Cut(msg, "\r\n\r\n")
	target := strings.ToLower(name) + ":"
	lines := strings.Split(head, "\r\n")
	var out []string
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		// RFC 3261 header folding
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(out) > 0 {
			if t := strings.TrimSpace(line); t != "" {
				out[len(out)-1] += " " + t
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), target) {
			out = append(out, strings.TrimSpace(line[len(target):]))
		}
	}
	return out
}

func extractQuotedParam(hdr, key string) string {
	re := regexp.MustCompile(`(?i)` + key + `\s*=\s*"([^"]*)"`)
	m := re.FindStringSubmatch(hdr)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func extractTokenParam(hdr, key string) string {
	re := regexp.MustCompile(`(?i)` + key + `\s*=\s*(?:"([^"]*)"|([^,\s]+))`)
	m := re.FindStringSubmatch(hdr)
	if len(m) >= 3 {
		if m[1] != "" {
			return m[1]
		}
		return m[2]
	}
	return ""
}
