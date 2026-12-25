package pdu

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// DecodedSMS represents a single decoded SMS PDU (may be one part of a multipart SMS).
type DecodedSMS struct {
	Sender    string
	Timestamp time.Time
	Encoding  string
	Text      string
	Multipart bool
	Ref       int
	Total     int
	Seq       int
}

// GSM 7-bit default alphabet (3GPP TS 23.038).
var gsm7Basic = [128]rune{
	'@', '£', '$', '¥', 'è', 'é', 'ù', 'ì', 'ò', 'Ç', '\n', 'Ø', 'ø', '\r', 'Å', 'å',
	'Δ', '_', 'Φ', 'Γ', 'Λ', 'Ω', 'Π', 'Ψ', 'Σ', 'Θ', 'Ξ', '\x1b', 'Æ', 'æ', 'ß', 'É',
	' ', '!', '"', '#', '¤', '%', '&', '\'', '(', ')', '*', '+', ',', '-', '.', '/',
	'0', '1', '2', '3', '4', '5', '6', '7', '8', '9', ':', ';', '<', '=', '>', '?',
	'¡', 'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J', 'K', 'L', 'M', 'N', 'O',
	'P', 'Q', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z', 'Ä', 'Ö', 'Ñ', 'Ü', '§',
	'¿', 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm', 'n', 'o',
	'p', 'q', 'r', 's', 't', 'u', 'v', 'w', 'x', 'y', 'z', 'ä', 'ö', 'ñ', 'ü', 'à',
}

var gsm7Ext = map[byte]rune{
	0x0A: '\f',
	0x14: '^',
	0x28: '{',
	0x29: '}',
	0x2F: '\\',
	0x3C: '[',
	0x3D: '~',
	0x3E: ']',
	0x40: '|',
	0x65: '€',
}

func decodeSemiOctet(b []byte) string {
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

func encodeSemiOctet(digits string) []byte {
	clean := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, digits)
	if len(clean)%2 == 1 {
		clean += "F"
	}
	out := make([]byte, len(clean)/2)
	for i := 0; i < len(clean); i += 2 {
		lo := hexNibble(clean[i])
		hi := hexNibble(clean[i+1])
		out[i/2] = (hi << 4) | lo
	}
	return out
}

func hexNibble(c byte) byte {
	if c >= '0' && c <= '9' {
		return c - '0'
	}
	return 0x0F
}

func decodeGSM7(data []byte, septetCount int, skipBits int) string {
	var sb strings.Builder
	esc := false
	for i := 0; i < septetCount; i++ {
		bitPos := skipBits + i*7
		byteIdx := bitPos / 8
		bitOff := bitPos % 8
		if byteIdx >= len(data) {
			break
		}
		val := uint16(data[byteIdx]) >> bitOff
		if bitOff > 1 && byteIdx+1 < len(data) {
			val |= uint16(data[byteIdx+1]) << (8 - bitOff)
		}
		c := byte(val & 0x7F)
		if esc {
			if r, ok := gsm7Ext[c]; ok {
				sb.WriteRune(r)
			} else {
				sb.WriteRune(gsm7Basic[c])
			}
			esc = false
			continue
		}
		if c == 0x1B {
			esc = true
			continue
		}
		sb.WriteRune(gsm7Basic[c])
	}
	return sb.String()
}

func decodeUCS2(data []byte) string {
	n := len(data) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = binary.BigEndian.Uint16(data[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16))
}

func decodeSCTS(b []byte) time.Time {
	if len(b) < 7 {
		return time.Now()
	}
	d := decodeSemiOctet(b[:6])
	if len(d) < 12 {
		return time.Now()
	}
	// Timezone byte (7th): semi-octet in quarters of an hour, bit 3 of low nibble is sign
	tzByte := b[6]
	neg := (tzByte & 0x08) != 0
	tzLo := tzByte & 0x07
	tzHi := (tzByte >> 4) & 0x0F
	quarters := int(tzLo)*10 + int(tzHi)
	offsetSec := quarters * 15 * 60
	if neg {
		offsetSec = -offsetSec
	}
	loc := time.FixedZone("SMS", offsetSec)
	var yy, mm, dd, hh, mi, ss int
	fmt.Sscanf(d, "%2d%2d%2d%2d%2d%2d", &yy, &mm, &dd, &hh, &mi, &ss)
	return time.Date(2000+yy, time.Month(mm), dd, hh, mi, ss, 0, loc)
}

// Decode parses a 3GPP SMS-DELIVER hex PDU string.
func Decode(pduHex string) (*DecodedSMS, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(pduHex))
	if err != nil || len(raw) < 12 {
		return nil, errors.New("invalid PDU hex")
	}

	pos := 0
	smscLen := int(raw[pos])
	pos += 1 + smscLen
	if pos >= len(raw) {
		return nil, errors.New("truncated SMSC")
	}

	firstOctet := raw[pos]
	pos++
	udhi := (firstOctet & 0x40) != 0

	if pos+2 > len(raw) {
		return nil, errors.New("truncated OA header")
	}
	oaLen := int(raw[pos])
	pos++
	oaType := raw[pos]
	pos++

	oaBytesLen := (oaLen + 1) / 2
	if pos+oaBytesLen+10 > len(raw) {
		return nil, errors.New("truncated OA or SCTS")
	}
	oaBytes := raw[pos : pos+oaBytesLen]
	pos += oaBytesLen

	var sender string
	if (oaType & 0x70) == 0x50 {
		// Alphanumeric sender encoded in GSM 7-bit
		septets := (oaLen * 4) / 7
		sender = decodeGSM7(oaBytes, septets, 0)
	} else {
		sender = decodeSemiOctet(oaBytes)
		if (oaType & 0x70) == 0x10 {
			sender = "+" + sender
		}
	}

	_ = raw[pos] // PID
	pos++
	dcs := raw[pos]
	pos++

	ts := decodeSCTS(raw[pos : pos+7])
	pos += 7

	udl := int(raw[pos])
	pos++
	ud := raw[pos:]

	res := &DecodedSMS{
		Sender:    sender,
		Timestamp: ts,
	}

	skipBytes := 0
	skipSeptets := 0
	if udhi && len(ud) > 0 {
		udhl := int(ud[0])
		if 1+udhl <= len(ud) {
			udh := ud[1 : 1+udhl]
			// Parse IEIs for concatenated SMS (0x00 = 8-bit ref, 0x08 = 16-bit ref)
			for i := 0; i+2 <= len(udh); {
				iei := udh[i]
				ielen := int(udh[i+1])
				if i+2+ielen > len(udh) {
					break
				}
				ied := udh[i+2 : i+2+ielen]
				if iei == 0x00 && ielen == 3 {
					res.Multipart = true
					res.Ref = int(ied[0])
					res.Total = int(ied[1])
					res.Seq = int(ied[2])
				} else if iei == 0x08 && ielen == 4 {
					res.Multipart = true
					res.Ref = int(ied[0])<<8 | int(ied[1])
					res.Total = int(ied[2])
					res.Seq = int(ied[3])
				}
				i += 2 + ielen
			}
			skipBytes = 1 + udhl
			skipSeptets = (skipBytes*8 + 6) / 7
		}
	}

	coding := dcs & 0x0C
	switch coding {
	case 0x08: // UCS2
		res.Encoding = "UCS2"
		if skipBytes <= len(ud) {
			res.Text = decodeUCS2(ud[skipBytes:])
		}
	case 0x04: // 8-bit
		res.Encoding = "8-bit"
		if skipBytes <= len(ud) {
			res.Text = string(ud[skipBytes:])
		}
	default: // GSM-7
		res.Encoding = "GSM-7"
		count := udl
		skipBits := 0
		if udhi {
			count = udl - skipSeptets
			skipBits = skipSeptets*7 - skipBytes*8
		}
		if count > 0 && skipBytes <= len(ud) {
			res.Text = decodeGSM7(ud[skipBytes:], count, skipBits)
		}
	}

	return res, nil
}

// EncodeSubmit encodes an outgoing SMS-SUBMIT PDU (using UCS2 for full Unicode/Chinese support).
// Returns (pduHex, tpduLenBytes).
func EncodeSubmit(recipient, text string) (string, int, error) {
	recipient = strings.TrimSpace(recipient)
	if recipient == "" {
		return "", 0, errors.New("recipient is empty")
	}

	toa := byte(0x81) // national / unknown
	digits := recipient
	if strings.HasPrefix(recipient, "+") {
		toa = 0x91 // international
		digits = strings.TrimPrefix(recipient, "+")
	}
	cleanDigits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, digits)
	if cleanDigits == "" {
		return "", 0, errors.New("invalid recipient phone number")
	}

	// Encode text as UTF-16BE (UCS2, max 70 UTF-16 code units per single SMS)
	u16 := utf16.Encode([]rune(text))
	if len(u16) > 70 {
		u16 = u16[:70]
	}
	ud := make([]byte, len(u16)*2)
	for i, c := range u16 {
		binary.BigEndian.PutUint16(ud[i*2:i*2+2], c)
	}

	var tpdu []byte
	tpdu = append(tpdu, 0x11)                  // SMS-SUBMIT + relative VP
	tpdu = append(tpdu, 0x00)                  // MR
	tpdu = append(tpdu, byte(len(cleanDigits))) // DA digit count
	tpdu = append(tpdu, toa)
	tpdu = append(tpdu, encodeSemiOctet(cleanDigits)...)
	tpdu = append(tpdu, 0x00)          // PID
	tpdu = append(tpdu, 0x08)          // DCS = UCS2
	tpdu = append(tpdu, 0xAA)          // Validity Period (~4 days)
	tpdu = append(tpdu, byte(len(ud))) // UDL (bytes for UCS2)
	tpdu = append(tpdu, ud...)

	// Prepend 0x00 SMSC length (use SIM default SMSC)
	full := append([]byte{0x00}, tpdu...)
	return strings.ToUpper(hex.EncodeToString(full)), len(tpdu), nil
}

// Reassembler buffers multipart SMS fragments and emits complete messages.
type Reassembler struct {
	mu      sync.Mutex
	buckets map[string]*multipartBucket
}

type multipartBucket struct {
	slotID    string
	sender    string
	encoding  string
	timestamp time.Time
	total     int
	parts     map[int]string
	createdAt time.Time
}

func NewReassembler() *Reassembler {
	return &Reassembler{buckets: make(map[string]*multipartBucket)}
}

// Add inserts a decoded SMS. If complete (single or all multipart parts arrived), returns (assembled, true).
func (r *Reassembler) Add(slotID string, sms *DecodedSMS) (*DecodedSMS, bool) {
	if !sms.Multipart || sms.Total <= 1 {
		return sms, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	key := fmt.Sprintf("%s|%s|%d|%d", slotID, sms.Sender, sms.Ref, sms.Total)
	b, ok := r.buckets[key]
	if !ok {
		b = &multipartBucket{
			slotID:    slotID,
			sender:    sms.Sender,
			encoding:  sms.Encoding,
			timestamp: sms.Timestamp,
			total:     sms.Total,
			parts:     make(map[int]string),
			createdAt: time.Now(),
		}
		r.buckets[key] = b
	}
	b.parts[sms.Seq] = sms.Text

	if len(b.parts) >= b.total {
		delete(r.buckets, key)
		return b.assemble(), true
	}
	return nil, false
}

// FlushExpired returns any incomplete multipart messages older than maxAge so nothing is ever lost.
func (r *Reassembler) FlushExpired(maxAge time.Duration) []struct {
	SlotID string
	SMS    *DecodedSMS
} {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	var out []struct {
		SlotID string
		SMS    *DecodedSMS
	}
	for k, b := range r.buckets {
		if now.Sub(b.createdAt) >= maxAge {
			out = append(out, struct {
				SlotID string
				SMS    *DecodedSMS
			}{SlotID: b.slotID, SMS: b.assemble()})
			delete(r.buckets, k)
		}
	}
	return out
}

func (b *multipartBucket) assemble() *DecodedSMS {
	var sb strings.Builder
	for i := 1; i <= b.total; i++ {
		if part, ok := b.parts[i]; ok {
			sb.WriteString(part)
		}
	}
	return &DecodedSMS{
		Sender:    b.sender,
		Timestamp: b.timestamp,
		Encoding:  b.encoding,
		Text:      sb.String(),
		Multipart: true,
		Total:     b.total,
	}
}

var (
	otpKeywordRe = regexp.MustCompile(`(?i)(验证码|校验码|动态码|确认码|安全码|口令|code|otp|passcode|pin|verification)[^0-9]{0,16}(\d{4,8})`)
	otpBeforeRe  = regexp.MustCompile(`(?i)\b(\d{4,8})\b[^0-9]{0,16}(验证码|校验码|is your|verification|code|otp)`)
)

// ExtractOTP detects common 4-8 digit verification codes in SMS text.
func ExtractOTP(text string) string {
	if m := otpKeywordRe.FindStringSubmatch(text); len(m) >= 3 {
		return m[2]
	}
	if m := otpBeforeRe.FindStringSubmatch(text); len(m) >= 2 {
		return m[1]
	}
	return ""
}
