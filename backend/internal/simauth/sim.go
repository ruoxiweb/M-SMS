package simauth

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// CardTransport abstracts low-level ISO 7816-4 APDU exchange over AT+CSIM/CGLA or PC/SC CCID.
type CardTransport interface {
	// Transmit sends a raw APDU on the basic channel (or active logical channel if channel > 0)
	// and returns response data plus the 2-byte SW1/SW2 status word.
	Transmit(ctx context.Context, channel byte, apdu []byte) ([]byte, error)
	OpenLogicalChannel(ctx context.Context, aid []byte) (byte, error)
	CloseLogicalChannel(ctx context.Context, channel byte) error
	Close() error
}

// SIMIdentity holds 3GPP USIM/ISIM identity fields required for VoWiFi (ePDG + IMS).
type SIMIdentity struct {
	ICCID     string `json:"iccid"`
	IMSI      string `json:"imsi"`
	MCC       string `json:"mcc"`
	MNC       string `json:"mnc"`
	MNCLength int    `json:"mnc_length"`
	USIMAID   string `json:"usim_aid"`
	ISIMAID   string `json:"isim_aid"`
	IMPI      string `json:"impi"`
	IMPU      string `json:"impu"`
	Domain    string `json:"domain"`
	EPDGHost  string `json:"epdg_host"`
}

// AKAResult represents the response of a 3GPP USIM/ISIM AUTHENTICATE command.
type AKAResult struct {
	SyncFailure bool
	RES         []byte // 4..16 bytes on success (tag 0xDB)
	CK          []byte // 16 bytes
	IK          []byte // 16 bytes
	AUTS        []byte // 14 bytes on sync failure (tag 0xDC)
}

// Client performs 3GPP TS 31.102 / TS 31.103 USIM & ISIM operations over any CardTransport.
type Client struct {
	transport CardTransport
}

func NewClient(t CardTransport) *Client {
	return &Client{transport: t}
}

// TransmitAuto handles ISO 7816-4 61 xx (GET RESPONSE) and 6C xx (wrong Le) automatically.
func (c *Client) TransmitAuto(ctx context.Context, ch byte, apdu []byte) (data []byte, sw uint16, err error) {
	if len(apdu) < 4 {
		return nil, 0, errors.New("apdu too short")
	}
	cmd := make([]byte, len(apdu))
	copy(cmd, apdu)
	if ch > 0 && ch <= 3 {
		cmd[0] = (cmd[0] & 0xFC) | ch
	} else if ch >= 4 && ch <= 19 {
		cmd[0] = 0x40 | (ch - 4) | (cmd[0] & 0x80)
	}

	raw, err := c.transport.Transmit(ctx, ch, cmd)
	if err != nil {
		return nil, 0, err
	}
	if len(raw) < 2 {
		return nil, 0, fmt.Errorf("short APDU response: %X", raw)
	}
	sw1, sw2 := raw[len(raw)-2], raw[len(raw)-1]

	// 6C xx or 67 xx (non-zero Le hint): re-issue with corrected Le
	if (sw1 == 0x6C || (sw1 == 0x67 && sw2 > 0)) && len(cmd) >= 5 {
		cmd[len(cmd)-1] = sw2
		raw, err = c.transport.Transmit(ctx, ch, cmd)
		if err != nil {
			return nil, 0, err
		}
		if len(raw) < 2 {
			return nil, 0, fmt.Errorf("short APDU retry response: %X", raw)
		}
		sw1, sw2 = raw[len(raw)-2], raw[len(raw)-1]
	}

	var acc []byte
	acc = append(acc, raw[:len(raw)-2]...)

	// 61 xx: GET RESPONSE loop
	for sw1 == 0x61 {
		cla := byte(0x00)
		if ch > 0 && ch <= 3 {
			cla = ch
		} else if ch >= 4 && ch <= 19 {
			cla = 0x40 | (ch - 4)
		}
		gr := []byte{cla, 0xC0, 0x00, 0x00, sw2}
		raw, err = c.transport.Transmit(ctx, ch, gr)
		if err != nil {
			return nil, 0, err
		}
		if len(raw) < 2 {
			return nil, 0, fmt.Errorf("short GET RESPONSE: %X", raw)
		}
		acc = append(acc, raw[:len(raw)-2]...)
		sw1, sw2 = raw[len(raw)-2], raw[len(raw)-1]
	}

	return acc, uint16(sw1)<<8 | uint16(sw2), nil
}

func swOK(sw uint16) bool {
	hi := byte(sw >> 8)
	return hi == 0x90 || hi == 0x91
}

// openAppChannel tries OpenLogicalChannel first; if the modem baseband has exhausted SIM logical channels
// (e.g., ML307A returning +CME ERROR: 20 while VoLTE is active), it falls back to SELECT BY DF NAME on basic channel 0.
func (c *Client) openAppChannel(ctx context.Context, aidBytes []byte) (byte, func(), error) {
	if ch, err := c.transport.OpenLogicalChannel(ctx, aidBytes); err == nil {
		return ch, func() { _ = c.transport.CloseLogicalChannel(ctx, ch) }, nil
	}
	sel := make([]byte, 0, 5+len(aidBytes))
	sel = append(sel, 0x00, 0xA4, 0x04, 0x04, byte(len(aidBytes)))
	sel = append(sel, aidBytes...)
	if _, sw, err := c.TransmitAuto(ctx, 0, sel); err == nil && swOK(sw) {
		return 0, func() {}, nil
	} else if err != nil {
		return 0, nil, err
	} else {
		return 0, nil, fmt.Errorf("SELECT AID on channel 0 failed with SW=%04X", sw)
	}
}

// ReadIdentity reads ICCID, EF_DIR (USIM/ISIM AIDs), IMSI, MNC length (EF_AD), and optional ISIM IMPI/IMPU/DOMAIN.
func (c *Client) ReadIdentity(ctx context.Context) (*SIMIdentity, error) {
	id := &SIMIdentity{MNCLength: 2}

	// 1. Select MF (3F00) and read EF_ICCID (2FE2)
	_, _, _ = c.TransmitAuto(ctx, 0, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, 0x3F, 0x00})
	if _, sw, err := c.TransmitAuto(ctx, 0, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, 0x2F, 0xE2}); err == nil && swOK(sw) {
		if b, sw2, err := c.TransmitAuto(ctx, 0, []byte{0x00, 0xB0, 0x00, 0x00, 0x0A}); err == nil && swOK(sw2) {
			id.ICCID = decodeBCD(b)
		}
	}

	// 2. Read EF_DIR (2F00) for USIM & ISIM AIDs
	if fcp, sw, err := c.TransmitAuto(ctx, 0, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, 0x2F, 0x00}); err == nil && swOK(sw) {
		recLen := parseFCPRecordLen(fcp)
		if recLen == 0 {
			recLen = 0x26
		}
		for rec := byte(1); rec <= 8; rec++ {
			b, sw2, err := c.TransmitAuto(ctx, 0, []byte{0x00, 0xB2, rec, 0x04, recLen})
			if err != nil || !swOK(sw2) {
				break
			}
			aid := parseAIDFromDirRecord(b)
			if strings.HasPrefix(aid, "A0000000871002") && id.USIMAID == "" {
				id.USIMAID = aid
			} else if strings.HasPrefix(aid, "A0000000871004") && id.ISIMAID == "" {
				id.ISIMAID = aid
			}
		}
	}

	// 3. Open USIM channel (logical or channel 0 fallback) to read EF_IMSI (6F07) and EF_AD (6FAD)
	usimAID := id.USIMAID
	if usimAID == "" {
		usimAID = "A0000000871002"
	}
	aidBytes, _ := hex.DecodeString(usimAID)
	if ch, closeCh, err := c.openAppChannel(ctx, aidBytes); err == nil {
		if _, sw, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, 0x6F, 0x07}); err == nil && swOK(sw) {
			if b, sw2, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xB0, 0x00, 0x00, 0x09}); err == nil && swOK(sw2) {
				id.IMSI = decodeIMSI(b)
			}
		}
		if _, sw, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, 0x6F, 0xAD}); err == nil && swOK(sw) {
			if b, sw2, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xB0, 0x00, 0x00, 0x04}); err == nil && swOK(sw2) && len(b) >= 4 {
				mncLen := int(b[3] & 0x0F)
				if mncLen == 2 || mncLen == 3 {
					id.MNCLength = mncLen
				}
			}
		}
		closeCh()
	}

	// 4. If ISIM exists, read EF_IMPI (6F02), EF_DOMAIN (6F03), EF_IMPU (6F04)
	if id.ISIMAID != "" {
		isimBytes, _ := hex.DecodeString(id.ISIMAID)
		if ich, closeIch, err := c.openAppChannel(ctx, isimBytes); err == nil {
			id.IMPI = c.readTLVStringBinary(ctx, ich, []byte{0x6F, 0x02})
			id.Domain = c.readTLVStringBinary(ctx, ich, []byte{0x6F, 0x03})
			id.IMPU = c.readTLVStringRecord(ctx, ich, []byte{0x6F, 0x04})
			closeIch()
		}
	}

	// Derive MCC/MNC, Domain, IMPI, IMPU, ePDG FQDN from IMSI when ISIM fields are absent
	if len(id.IMSI) >= 6 {
		id.MCC = id.IMSI[:3]
		id.MNC = id.IMSI[3 : 3+id.MNCLength]
		mnc3 := id.MNC
		if len(mnc3) == 2 {
			mnc3 = "0" + mnc3
		}
		if id.Domain == "" {
			id.Domain = fmt.Sprintf("ims.mnc%s.mcc%s.3gppnetwork.org", mnc3, id.MCC)
		}
		if id.IMPI == "" {
			id.IMPI = fmt.Sprintf("%s@%s", id.IMSI, id.Domain)
		}
		if id.IMPU == "" {
			id.IMPU = fmt.Sprintf("sip:%s@%s", id.IMSI, id.Domain)
		}
		id.EPDGHost = fmt.Sprintf("epdg.epc.mnc%s.mcc%s.pub.3gppnetwork.org", mnc3, id.MCC)
	}

	return id, nil
}

// AuthenticateAKA executes 3GPP USIM/ISIM AUTHENTICATE (3G security context: P2=0x81).
func (c *Client) AuthenticateAKA(ctx context.Context, aidHex string, randBytes, autnBytes []byte) (*AKAResult, error) {
	if len(randBytes) != 16 || len(autnBytes) != 16 {
		return nil, fmt.Errorf("RAND and AUTN must be 16 bytes each (got %d, %d)", len(randBytes), len(autnBytes))
	}
	if aidHex == "" {
		aidHex = "A0000000871002"
	}
	aid, err := hex.DecodeString(aidHex)
	if err != nil {
		return nil, err
	}

	ch, closeCh, err := c.openAppChannel(ctx, aid)
	if err != nil {
		return nil, fmt.Errorf("open app channel (%s): %w", aidHex, err)
	}
	defer closeCh()

	// Build 3GPP TS 31.102 AUTHENTICATE APDU:
	// CLA=00 INS=88 P1=00 P2=81 Lc=22 [10 RAND(16) 10 AUTN(16)] Le=00
	apdu := make([]byte, 0, 5+34+1)
	apdu = append(apdu, 0x00, 0x88, 0x00, 0x81, 34)
	apdu = append(apdu, 16)
	apdu = append(apdu, randBytes...)
	apdu = append(apdu, 16)
	apdu = append(apdu, autnBytes...)
	apdu = append(apdu, 0x00)

	data, sw, err := c.TransmitAuto(ctx, ch, apdu)
	if err != nil {
		return nil, err
	}
	if !swOK(sw) {
		return nil, fmt.Errorf("USIM AUTHENTICATE failed with SW=%04X", sw)
	}
	return ParseAKAResponse(data)
}

// ParseAKAResponse parses 3GPP TS 31.102 section 7.1.2.1 3G authentication response bytes.
func ParseAKAResponse(data []byte) (*AKAResult, error) {
	if len(data) < 2 {
		return nil, errors.New("empty AKA response")
	}
	switch data[0] {
	case 0xDB: // Successful 3G authentication: DB [L_res RES] [L_ck CK] [L_ik IK] ([L_kc Kc])
		pos := 1
		if pos >= len(data) {
			return nil, errors.New("truncated RES length")
		}
		resLen := int(data[pos])
		pos++
		if pos+resLen >= len(data) {
			return nil, errors.New("truncated RES")
		}
		res := append([]byte(nil), data[pos:pos+resLen]...)
		pos += resLen

		ckLen := int(data[pos])
		pos++
		if pos+ckLen >= len(data) {
			return nil, errors.New("truncated CK")
		}
		ck := append([]byte(nil), data[pos:pos+ckLen]...)
		pos += ckLen

		ikLen := int(data[pos])
		pos++
		if pos+ikLen > len(data) {
			return nil, errors.New("truncated IK")
		}
		ik := append([]byte(nil), data[pos:pos+ikLen]...)

		return &AKAResult{RES: res, CK: ck, IK: ik}, nil

	case 0xDC: // Synchronization failure: DC [L_auts AUTS(14)]
		if len(data) < 3 {
			return nil, errors.New("truncated AUTS")
		}
		autsLen := int(data[1])
		if 2+autsLen > len(data) {
			return nil, errors.New("truncated AUTS payload")
		}
		return &AKAResult{
			SyncFailure: true,
			AUTS:        append([]byte(nil), data[2:2+autsLen]...),
		}, nil

	default:
		return nil, fmt.Errorf("unexpected AKA response tag: 0x%02X", data[0])
	}
}

func (c *Client) readTLVStringBinary(ctx context.Context, ch byte, fid []byte) string {
	fcp, sw, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, fid[0], fid[1]})
	if err != nil || !swOK(sw) {
		return ""
	}
	readLen := parseFCPFileSize(fcp)
	if readLen == 0 || readLen > 0x7F {
		readLen = 0x40
	}
	b, sw, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xB0, 0x00, 0x00, readLen})
	if err != nil || !swOK(sw) {
		return ""
	}
	return extractTag80String(b)
}

func (c *Client) readTLVStringRecord(ctx context.Context, ch byte, fid []byte) string {
	fcp, sw, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xA4, 0x00, 0x04, 0x02, fid[0], fid[1]})
	if err != nil || !swOK(sw) {
		return ""
	}
	recLen := parseFCPRecordLen(fcp)
	if recLen == 0 {
		recLen = 0x40
	}
	b, sw, err := c.TransmitAuto(ctx, ch, []byte{0x00, 0xB2, 0x01, 0x04, recLen})
	if err != nil || !swOK(sw) {
		return ""
	}
	return extractTag80String(b)
}

func parseFCPFileSize(fcp []byte) byte {
	// Look for Tag 0x80 len=2 (File Size: 80 02 hi lo)
	for i := 0; i+4 <= len(fcp); i++ {
		if fcp[i] == 0x80 && fcp[i+1] == 0x02 {
			size := int(fcp[i+2])<<8 | int(fcp[i+3])
			if size > 0 && size <= 0xFF {
				return byte(size)
			}
		}
	}
	return 0
}

func extractTag80String(b []byte) string {
	for i := 0; i+2 <= len(b); i++ {
		if b[i] == 0x80 {
			l := int(b[i+1])
			if i+2+l <= len(b) {
				return strings.TrimRight(string(b[i+2:i+2+l]), "\x00\xff ")
			}
		}
	}
	return ""
}

func decodeBCD(b []byte) string {
	var sb strings.Builder
	for _, v := range b {
		lo := v & 0x0F
		hi := (v >> 4) & 0x0F
		if lo <= 9 {
			sb.WriteByte('0' + lo)
		}
		if hi <= 9 {
			sb.WriteByte('0' + hi)
		}
	}
	return sb.String()
}

func decodeIMSI(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	n := int(b[0])
	if n == 0 || 1+n > len(b) {
		n = len(b) - 1
	}
	raw := b[1 : 1+n]
	var sb strings.Builder
	// First byte high nibble is first digit of IMSI (low nibble is parity/type)
	if len(raw) > 0 {
		first := (raw[0] >> 4) & 0x0F
		if first <= 9 {
			sb.WriteByte('0' + first)
		}
	}
	for _, v := range raw[1:] {
		lo := v & 0x0F
		hi := (v >> 4) & 0x0F
		if lo <= 9 {
			sb.WriteByte('0' + lo)
		}
		if hi <= 9 {
			sb.WriteByte('0' + hi)
		}
	}
	return sb.String()
}

func parseFCPRecordLen(fcp []byte) byte {
	// Look for Tag 0x82 len>=5 (File Descriptor: 82 05 42 21 xx yy)
	for i := 0; i+6 < len(fcp); i++ {
		if fcp[i] == 0x82 && fcp[i+1] >= 5 && fcp[i+2] == 0x42 && fcp[i+3] == 0x21 {
			return fcp[i+5]
		}
	}
	return 0
}

func parseAIDFromDirRecord(rec []byte) string {
	for i := 0; i+4 < len(rec); i++ {
		if rec[i] == 0x61 {
			tlen := int(rec[i+1])
			if i+2+tlen > len(rec) {
				break
			}
			tpl := rec[i+2 : i+2+tlen]
			if len(tpl) >= 2 && tpl[0] == 0x4F {
				alen := int(tpl[1])
				if 2+alen <= len(tpl) {
					return strings.ToUpper(hex.EncodeToString(tpl[2 : 2+alen]))
				}
			}
			break
		}
	}
	return ""
}
