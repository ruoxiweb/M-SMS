package vowifi

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"testing"

	"github.com/m-sms/m-sms/internal/pdu"
	"github.com/m-sms/m-sms/internal/simauth"
)

func TestSocks5UDPWrapUnwrap(t *testing.T) {
	dst := &net.UDPAddr{IP: net.ParseIP("198.51.100.42"), Port: 4500}
	payload := []byte("hello-epdg-ikev2")
	wrapped := WrapSocks5UDP(dst, payload)
	gotAddr, gotPayload, err := UnwrapSocks5UDP(wrapped)
	if err != nil {
		t.Fatalf("UnwrapSocks5UDP failed: %v", err)
	}
	if !gotAddr.IP.Equal(dst.IP) || gotAddr.Port != dst.Port {
		t.Fatalf("addr mismatch: got %v want %v", gotAddr, dst)
	}
	if !bytes.Equal(gotPayload, payload) {
		t.Fatalf("payload mismatch")
	}
}

func TestEAPAKAAndAKAPrimeKeyDerivation(t *testing.T) {
	ck := bytes.Repeat([]byte{0x11}, 16)
	ik := bytes.Repeat([]byte{0x22}, 16)
	id := "0310260123456789@nai.epc.mnc260.mcc310.3gppnetwork.org"

	// EAP-AKA (RFC 4187)
	kEncr, kAut, msk, emsk := DeriveAKASessionKeys(id, ck, ik)
	if len(kEncr) != 16 || len(kAut) != 16 || len(msk) != 64 || len(emsk) != 64 {
		t.Fatalf("unexpected EAP-AKA key lengths")
	}

	// EAP-AKA' (RFC 5448)
	ckP, ikP := DeriveAKAPrimeKeys(ck, ik, "WLAN", []byte{1, 2, 3, 4, 5, 6})
	kEncrP, kAutP, mskP, emskP := DeriveAKAPrimeSessionKeys("6"+id[1:], ckP, ikP)
	if len(kEncrP) != 16 || len(kAutP) != 32 || len(mskP) != 64 || len(emskP) != 64 {
		t.Fatalf("unexpected EAP-AKA' key lengths")
	}

	// Simulate EAP-AKA Challenge -> Response with valid AT_MAC
	engine := &AKAEngine{
		Identity: id,
		AuthFunc: func(_ context.Context, _ string, randB, autnB []byte) (*simauth.AKAResult, error) {
			return &simauth.AKAResult{
				RES: []byte{0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02, 0x03, 0x04},
				CK:  ck,
				IK:  ik,
			}, nil
		},
	}

	randAttr := append([]byte{atRAND, 5, 0, 0}, bytes.Repeat([]byte{0x33}, 16)...)
	autnAttr := append([]byte{atAUTN, 5, 0, 0}, bytes.Repeat([]byte{0x44}, 16)...)
	macAttr := make([]byte, 20)
	macAttr[0], macAttr[1] = atMAC, 5
	req := buildAKAPacket(eapCodeRequest, 7, eapTypeAKA, akaSubtypeChallenge, append(append(randAttr, autnAttr...), macAttr...))
	reqMAC := computeEAPAKAMAC(eapTypeAKA, kAut, req)
	copy(req[len(req)-16:], reqMAC)

	resp, done, err := engine.ProcessEAP(context.Background(), req)
	if err != nil || done {
		t.Fatalf("ProcessEAP challenge failed: err=%v done=%v", err, done)
	}
	if resp[0] != eapCodeResponse || resp[1] != 7 || resp[4] != eapTypeAKA || resp[5] != akaSubtypeChallenge {
		t.Fatalf("unexpected EAP-AKA response header: %X", resp[:8])
	}
}

func TestESPEncryptDecryptLoopback(t *testing.T) {
	encKey := bytes.Repeat([]byte{0xA5}, 16)
	intKey := bytes.Repeat([]byte{0x5A}, 32)
	tun := &ESPTunnel{
		LocalIP:   net.ParseIP("10.10.0.2"),
		SPIOut:    0x11223344,
		SPIIn:     0x11223344,
		EncKeyOut: encKey,
		IntKeyOut: intKey,
		EncKeyIn:  encKey,
		IntKeyIn:  intKey,
		HashAlg:   "sha256",
	}

	sip := []byte("REGISTER sip:ims.mnc260.mcc310.3gppnetwork.org SIP/2.0\r\nContent-Length: 0\r\n\r\n")
	ipPkt, err := BuildIPv4UDP(net.ParseIP("10.10.0.2"), 5060, net.ParseIP("10.20.0.1"), 5060, 1, sip)
	if err != nil {
		t.Fatalf("BuildIPv4UDP: %v", err)
	}
	espPkt, err := tun.EncryptIP(ipPkt, 4)
	if err != nil {
		t.Fatalf("EncryptIP: %v", err)
	}
	decIP, proto, err := tun.DecryptESP(espPkt)
	if err != nil || proto != 4 {
		t.Fatalf("DecryptESP: err=%v proto=%d", err, proto)
	}
	srcIP, srcPort, dstPort, gotPayload, err := ParseIPv4UDP(decIP)
	if err != nil {
		t.Fatalf("ParseIPv4UDP: %v", err)
	}
	if !srcIP.Equal(net.ParseIP("10.10.0.2")) || srcPort != 5060 || dstPort != 5060 || !bytes.Equal(gotPayload, sip) {
		t.Fatalf("SIP inner payload roundtrip mismatch")
	}
}

func TestDecodeRPSMSToPDUDecode(t *testing.T) {
	// Real China Unicom SMS-DELIVER TPDU (without leading 0891... SMSC prefix): "测试短信收发"
	tpduHex := "200BA13137853517F70008622152613094230C6D4B8BD577ED4FE1653653D1"
	tpduBytes, _ := hex.DecodeString(tpduHex)

	// Wrap as 3GPP TS 24.011 RP-DATA (Network -> MS, MTI=0x01, MR=0x07)
	rp := []byte{0x01, 0x07, 0x07, 0x91, 0x68, 0x31, 0x10, 0x30, 0x06, 0x05, 0x00, byte(len(tpduBytes))}
	rp = append(rp, tpduBytes...)

	decodedRP, err := DecodeRPSMS(rp)
	if err != nil {
		t.Fatalf("DecodeRPSMS: %v", err)
	}
	if decodedRP.MsgRef != 0x07 {
		t.Fatalf("MsgRef = %d want 7", decodedRP.MsgRef)
	}
	sms, err := pdu.Decode(decodedRP.FullPDU)
	if err != nil {
		t.Fatalf("pdu.Decode(RP-DATA): %v", err)
	}
	if sms.Text != "测试短信收发" || sms.Sender != "13735853717" {
		t.Fatalf("unexpected decoded IMS SMS: %+v", sms)
	}
	ack := EncodeRPAck(decodedRP.MsgRef)
	if !bytes.Equal(ack, []byte{0x02, 0x07, 0x41, 0x02, 0x00, 0x00}) {
		t.Fatalf("unexpected RP-ACK: %X", ack)
	}
}

func TestInnerSIPESPRoundtrip(t *testing.T) {
	sa := &InnerSIPSA{
		Alg:         "hmac-sha-1-96",
		EAlg:        "aes-cbc",
		IK:          bytes.Repeat([]byte{0x12}, 16),
		CK:          bytes.Repeat([]byte{0x34}, 16),
		ClientSPIC:  1001,
		ClientSPIS:  1002,
		ServerSPIC:  2001,
		ServerSPIS:  2002,
		ClientPortC: 32000,
		ClientPortS: 32001,
		ServerPortC: 5061,
		ServerPortS: 5062,
	}
	payload := []byte("MESSAGE sip:test SIP/2.0\r\nContent-Length: 0\r\n\r\n")
	esp, err := WrapInnerESP(sa, sa.ClientSPIS, 1, payload, 6)
	if err != nil {
		t.Fatalf("WrapInnerESP: %v", err)
	}
	got, proto, err := UnwrapInnerESP(sa, esp)
	if err != nil || proto != 6 || !bytes.Equal(got, payload) {
		t.Fatalf("UnwrapInnerESP mismatch: err=%v proto=%d len=%d", err, proto, len(got))
	}
}

func TestSIPStreamFramer(t *testing.T) {
	f := &SIPStreamFramer{}
	m1 := "SIP/2.0 200 OK\r\nContent-Length: 5\r\n\r\nhello"
	m2 := "MESSAGE sip:x SIP/2.0\r\nContent-Length: 0\r\n\r\n"
	stream := "\r\n\r\n" + m1 + m2
	var out [][]byte
	for i := 0; i < len(stream); i += 7 {
		end := i + 7
		if end > len(stream) {
			end = len(stream)
		}
		out = append(out, f.Push([]byte(stream[i:end]))...)
	}
	if len(out) != 2 || string(out[0]) != m1 || string(out[1]) != m2 {
		t.Fatalf("unexpected framed SIP messages: %d", len(out))
	}
}

func TestExtractPhoneFromAssociatedURIs(t *testing.T) {
	hdrs := []string{
		"<sip:12137854967@msg.pc.t-mobile.com>",
		"<sip:+12137854967@msg.pc.t-mobile.com>",
		"<sip:310240494427246@ims.mnc240.mcc310.3gppnetwork.org>",
	}
	got := extractPhoneFromAssociatedURIs(hdrs)
	if got != "+12137854967" {
		t.Fatalf("extractPhoneFromAssociatedURIs = %q want +12137854967", got)
	}
	got2 := extractPhoneFromAssociatedURIs([]string{"<sip:310240494427246@ims.mnc240.mcc310.3gppnetwork.org>"})
	if got2 != "" {
		t.Fatalf("expected empty for IMSI-only URI, got %q", got2)
	}
}
