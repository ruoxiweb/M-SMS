package simauth

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestDecodeICCIDAndIMSI(t *testing.T) {
	// Real EF_ICCID bytes captured from China Unicom SIM on ML307Y
	raw, _ := hex.DecodeString("98681062080198344547")
	if got := decodeBCD(raw); got != "89860126801089435474" {
		t.Fatalf("decodeBCD = %q, want 89860126801089435474", got)
	}

	// Standard 3GPP TS 31.102 EF_IMSI encoding for 310260123456789
	imsiRaw, _ := hex.DecodeString("083901621032547698")
	if got := decodeIMSI(imsiRaw); got != "310260123456789" {
		t.Fatalf("decodeIMSI = %q, want 310260123456789", got)
	}
}

func TestParseAKAResponse(t *testing.T) {
	// 0xDB success: RES(8) + CK(16) + IK(16)
	resWant := bytes.Repeat([]byte{0xAA}, 8)
	ckWant := bytes.Repeat([]byte{0xBB}, 16)
	ikWant := bytes.Repeat([]byte{0xCC}, 16)
	var buf []byte
	buf = append(buf, 0xDB, 8)
	buf = append(buf, resWant...)
	buf = append(buf, 16)
	buf = append(buf, ckWant...)
	buf = append(buf, 16)
	buf = append(buf, ikWant...)

	got, err := ParseAKAResponse(buf)
	if err != nil {
		t.Fatalf("ParseAKAResponse(0xDB): %v", err)
	}
	if got.SyncFailure || !bytes.Equal(got.RES, resWant) || !bytes.Equal(got.CK, ckWant) || !bytes.Equal(got.IK, ikWant) {
		t.Fatalf("unexpected AKA success result: %+v", got)
	}

	// 0xDC sync failure: AUTS(14)
	autsWant := bytes.Repeat([]byte{0x55}, 14)
	syncBuf := append([]byte{0xDC, 14}, autsWant...)
	gotSync, err := ParseAKAResponse(syncBuf)
	if err != nil {
		t.Fatalf("ParseAKAResponse(0xDC): %v", err)
	}
	if !gotSync.SyncFailure || !bytes.Equal(gotSync.AUTS, autsWant) {
		t.Fatalf("unexpected AKA sync failure result: %+v", gotSync)
	}
}
