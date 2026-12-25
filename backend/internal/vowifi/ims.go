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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/m-sms/m-sms/internal/simauth"
)

// DecodedRPSMS holds an SMS-DELIVER TPDU unwrapped from a 3GPP TS 24.011 RP-DATA message.
type DecodedRPSMS struct {
	MTI      byte
	MsgRef   byte
	TPDU     []byte // raw SMS-DELIVER TPDU (without SMSC prefix)
	FullPDU  string // hex string with 0x00 SMSC prefix ready for pdu.Decode()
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

// EncodeRPAck constructs a 3GPP TS 24.011 RP-ACK (MS -> Network, MTI=0x02) for MT SMS acknowledgement.
func EncodeRPAck(msgRef byte) []byte {
	return []byte{0x02, msgRef}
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

// IMSClient runs lightweight 3GPP TS 24.229 SIP REGISTER + SMS-over-IP over an established ESPTunnel.
type IMSClient struct {
	Tunnel   *ESPTunnel
	PCSCFIP  net.IP
	Identity *simauth.SIMIdentity
	AuthFunc func(ctx context.Context, aid string, randBytes, autnBytes []byte) (*simauth.AKAResult, error)
	OnSMS    func(fullPDUHex string)
	Logf     func(format string, args ...any)

	localPort uint16
	callID    string
	fromTag   string
	cseq      atomic.Uint32
	rpRef     atomic.Uint32

	mu         sync.Mutex
	registered bool
}

func NewIMSClient(tunnel *ESPTunnel, pcscfIP net.IP, id *simauth.SIMIdentity, authFn func(context.Context, string, []byte, []byte) (*simauth.AKAResult, error), onSMS func(string), logf func(string, ...any)) *IMSClient {
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	return &IMSClient{
		Tunnel:    tunnel,
		PCSCFIP:   pcscfIP,
		Identity:  id,
		AuthFunc:  authFn,
		OnSMS:     onSMS,
		Logf:      logf,
		localPort: 5060,
		callID:    hex.EncodeToString(rb[:4]) + "@" + tunnel.LocalIP.String(),
		fromTag:   hex.EncodeToString(rb[4:]),
	}
}

func (c *IMSClient) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// Register performs initial SIP REGISTER + 401 AKAv1-MD5 challenge-response over the ESP tunnel.
func (c *IMSClient) Register(ctx context.Context) error {
	reg1 := c.buildRegister("")
	c.logf("Sending SIP REGISTER to P-CSCF %s:5060 (IMPU=%s)", c.PCSCFIP, c.Identity.IMPU)
	if err := c.Tunnel.SendInnerUDP(c.localPort, c.PCSCFIP, 5060, []byte(reg1)); err != nil {
		return err
	}

	resp, err := c.waitSIPResponse(ctx, 8*time.Second)
	if err != nil {
		return fmt.Errorf("SIP REGISTER reply: %w", err)
	}
	status := parseSIPStatus(resp)
	if status == 200 {
		c.mu.Lock()
		c.registered = true
		c.mu.Unlock()
		c.logf("IMS SIP REGISTER 200 OK (no challenge required)")
		return nil
	}
	if status != 401 {
		return fmt.Errorf("unexpected SIP REGISTER status %d", status)
	}

	// Parse WWW-Authenticate Digest challenge (3GPP AKAv1-MD5)
	wwwAuth := getSIPHeader(resp, "WWW-Authenticate")
	nonceB64 := extractQuotedParam(wwwAuth, "nonce")
	realm := extractQuotedParam(wwwAuth, "realm")
	qop := extractQuotedParam(wwwAuth, "qop")
	if realm == "" {
		realm = c.Identity.Domain
	}
	nonceBytes, err := base64.StdEncoding.DecodeString(nonceB64)
	if err != nil || len(nonceBytes) < 32 {
		return fmt.Errorf("invalid IMS AKA nonce in 401 WWW-Authenticate")
	}
	randBytes := nonceBytes[:16]
	autnBytes := nonceBytes[16:32]

	aid := c.Identity.ISIMAID
	if aid == "" {
		aid = c.Identity.USIMAID
	}
	akaRes, err := c.AuthFunc(ctx, aid, randBytes, autnBytes)
	if err != nil {
		return fmt.Errorf("IMS SIM AKA authenticate: %w", err)
	}
	if akaRes.SyncFailure {
		return errors.New("IMS AKA SQN sync failure (AUTS retry required)")
	}

	uri := "sip:" + c.Identity.Domain
	authHdr := buildDigestAKAAuthHeader(c.Identity.IMPI, realm, nonceB64, uri, "REGISTER", qop, akaRes.RES)
	reg2 := c.buildRegister(authHdr)
	c.logf("Solved IMS 401 AKAv1-MD5 challenge via SIM, sending authenticated REGISTER...")
	if err := c.Tunnel.SendInnerUDP(c.localPort, c.PCSCFIP, 5060, []byte(reg2)); err != nil {
		return err
	}

	resp2, err := c.waitSIPResponse(ctx, 8*time.Second)
	if err != nil {
		return fmt.Errorf("SIP REGISTER (auth) reply: %w", err)
	}
	if st2 := parseSIPStatus(resp2); st2 != 200 {
		return fmt.Errorf("IMS SIP REGISTER rejected with status %d", st2)
	}
	c.mu.Lock()
	c.registered = true
	c.mu.Unlock()
	c.logf("IMS SIP REGISTER 200 OK! Listening for SMS-over-IP (application/vnd.3gpp.sms)...")
	return nil
}

// ServeLoop continuously reads encrypted ESP packets from the ePDG, decrypts inner IP/UDP SIP messages,
// dispatches incoming SMS-over-IP (SIP MESSAGE), and refreshes SIP registration periodically.
func (c *IMSClient) ServeLoop(ctx context.Context) error {
	reReg := time.NewTicker(12 * time.Minute)
	defer reReg.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-reReg.C:
			_ = c.Register(ctx)
		default:
		}

		rctx, cancel := context.WithTimeout(ctx, 1*time.Second)
		_, raw, err := c.Tunnel.UDP.RecvFrom(rctx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		// Skip NAT-T keepalive (1 byte 0xFF) and IKE control packets (4-byte zero marker)
		if len(raw) < 28 || binary.BigEndian.Uint32(raw[:4]) == 0 {
			continue
		}
		innerIP, proto, err := c.Tunnel.DecryptESP(raw)
		if err != nil || proto != 4 {
			continue
		}
		srcIP, srcPort, _, payload, err := ParseIPv4UDP(innerIP)
		if err != nil || len(payload) == 0 {
			continue
		}
		c.handleIncomingSIP(srcIP, srcPort, payload)
	}
}

func (c *IMSClient) handleIncomingSIP(srcIP net.IP, srcPort uint16, pkt []byte) {
	head, body, _ := bytes.Cut(pkt, []byte("\r\n\r\n"))
	headStr := string(head)
	if !strings.HasPrefix(headStr, "MESSAGE ") {
		return
	}

	// Send SIP 200 OK immediately
	via := getSIPHeader(headStr, "Via")
	from := getSIPHeader(headStr, "From")
	to := getSIPHeader(headStr, "To")
	callID := getSIPHeader(headStr, "Call-ID")
	cseq := getSIPHeader(headStr, "CSeq")
	okResp := fmt.Sprintf(
		"SIP/2.0 200 OK\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=%s\r\nCall-ID: %s\r\nCSeq: %s\r\nContent-Length: 0\r\n\r\n",
		via, from, to, c.fromTag, callID, cseq,
	)
	_ = c.Tunnel.SendInnerUDP(c.localPort, srcIP, srcPort, []byte(okResp))

	ct := strings.ToLower(getSIPHeader(headStr, "Content-Type"))
	if strings.Contains(ct, "application/vnd.3gpp.sms") && len(body) > 0 {
		rp, err := DecodeRPSMS(body)
		if err != nil {
			c.logf("Failed to decode 3GPP RP-DATA from SIP MESSAGE: %v", err)
			return
		}
		c.logf("Received SMS-over-IMS (RP-MR=%d, %d bytes TPDU)", rp.MsgRef, len(rp.TPDU))
		// Acknowledge with RP-ACK via SIP MESSAGE
		ackBody := EncodeRPAck(rp.MsgRef)
		ackSIP := c.buildSIPMessage(ackBody)
		_ = c.Tunnel.SendInnerUDP(c.localPort, c.PCSCFIP, 5060, ackSIP)

		if c.OnSMS != nil {
			c.OnSMS(rp.FullPDU)
		}
	}
}

func (c *IMSClient) waitSIPResponse(ctx context.Context, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		_, raw, err := c.Tunnel.UDP.RecvFrom(rctx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue
		}
		if len(raw) < 28 || binary.BigEndian.Uint32(raw[:4]) == 0 {
			continue
		}
		innerIP, proto, err := c.Tunnel.DecryptESP(raw)
		if err != nil || proto != 4 {
			continue
		}
		_, _, _, payload, err := ParseIPv4UDP(innerIP)
		if err != nil {
			continue
		}
		text := string(payload)
		if strings.HasPrefix(text, "SIP/2.0 ") {
			return text, nil
		}
	}
	return "", errors.New("timeout waiting for SIP response over ESP tunnel")
}

func (c *IMSClient) buildRegister(authHeader string) string {
	seq := c.cseq.Add(1)
	branch := fmt.Sprintf("z9hG4bKmsms%d", time.Now().UnixNano())
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("REGISTER sip:%s SIP/2.0\r\n", c.Identity.Domain))
	sb.WriteString(fmt.Sprintf("Via: SIP/2.0/UDP %s:%d;branch=%s;rport\r\n", c.Tunnel.LocalIP, c.localPort, branch))
	sb.WriteString("Max-Forwards: 70\r\n")
	sb.WriteString(fmt.Sprintf("From: <%s>;tag=%s\r\n", c.Identity.IMPU, c.fromTag))
	sb.WriteString(fmt.Sprintf("To: <%s>\r\n", c.Identity.IMPU))
	sb.WriteString(fmt.Sprintf("Call-ID: %s\r\n", c.callID))
	sb.WriteString(fmt.Sprintf("CSeq: %d REGISTER\r\n", seq))
	sb.WriteString(fmt.Sprintf("Contact: <sip:%s@%s:%d>;+g.3gpp.smsip\r\n", c.Identity.IMSI, c.Tunnel.LocalIP, c.localPort))
	sb.WriteString("Expires: 3600\r\n")
	if authHeader != "" {
		sb.WriteString("Authorization: " + authHeader + "\r\n")
	} else {
		sb.WriteString(fmt.Sprintf("Authorization: Digest username=\"%s\", realm=\"%s\", nonce=\"\", uri=\"sip:%s\", response=\"\"\r\n",
			c.Identity.IMPI, c.Identity.Domain, c.Identity.Domain))
	}
	sb.WriteString("User-Agent: M-SMS/0.2.0\r\n")
	sb.WriteString("Content-Length: 0\r\n\r\n")
	return sb.String()
}

func (c *IMSClient) buildSIPMessage(rpPayload []byte) []byte {
	seq := c.cseq.Add(1)
	branch := fmt.Sprintf("z9hG4bKmsms%d", time.Now().UnixNano())
	hdr := fmt.Sprintf(
		"MESSAGE sip:%s SIP/2.0\r\n"+
			"Via: SIP/2.0/UDP %s:%d;branch=%s;rport\r\n"+
			"Max-Forwards: 70\r\n"+
			"From: <%s>;tag=%s\r\n"+
			"To: <sip:%s>\r\n"+
			"Call-ID: %s\r\n"+
			"CSeq: %d MESSAGE\r\n"+
			"Content-Type: application/vnd.3gpp.sms\r\n"+
			"Content-Length: %d\r\n\r\n",
		c.Identity.Domain, c.Tunnel.LocalIP, c.localPort, branch,
		c.Identity.IMPU, c.fromTag, c.Identity.Domain, c.callID, seq, len(rpPayload),
	)
	return append([]byte(hdr), rpPayload...)
}

func buildDigestAKAAuthHeader(username, realm, nonce, uri, method, qop string, resBytes []byte) string {
	ha1 := md5Hex(append(append([]byte(username+":"+realm+":"), resBytes...), []byte{}...))
	ha2 := md5Hex([]byte(method + ":" + uri))
	if strings.Contains(qop, "auth") {
		cnonce := "msms01234567"
		nc := "00000001"
		resp := md5Hex([]byte(fmt.Sprintf("%s:%s:%s:%s:auth:%s", ha1, nonce, nc, cnonce, ha2)))
		return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=AKAv1-MD5, qop=auth, nc=%s, cnonce="%s", response="%s"`,
			username, realm, nonce, uri, nc, cnonce, resp)
	}
	resp := md5Hex([]byte(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2)))
	return fmt.Sprintf(`Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=AKAv1-MD5, response="%s"`,
		username, realm, nonce, uri, resp)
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

func getSIPHeader(msg, name string) string {
	target := strings.ToLower(name) + ":"
	for _, line := range strings.Split(msg, "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), target) {
			return strings.TrimSpace(line[len(target):])
		}
	}
	return ""
}

func extractQuotedParam(hdr, key string) string {
	re := regexp.MustCompile(key + `="([^"]*)"`)
	m := re.FindStringSubmatch(hdr)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}
