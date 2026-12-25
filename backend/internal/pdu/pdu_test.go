package pdu

import "testing"

func TestDecodeRealUnicomUCS2(t *testing.T) {
	// Real PDU captured from ML307A-DSLN on China Unicom 4G VoLTE
	raw := "0891683110300605F0200BA13137853517F70008622152613094230C6D4B8BD577ED4FE1653653D1"
	got, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	if got.Sender != "13735853717" {
		t.Errorf("unexpected sender: got %q, want 13735853717", got.Sender)
	}
	if got.Encoding != "UCS2" {
		t.Errorf("unexpected encoding: got %q, want UCS2", got.Encoding)
	}
	if got.Text != "测试短信收发" {
		t.Errorf("unexpected text: got %q, want 测试短信收发", got.Text)
	}
}

func TestExtractOTP(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"【中国联通】您的验证码为 659284，5分钟内有效", "659284"},
		{"Your GitHub verification code is 482910.", "482910"},
		{"882190 is your Apple ID code.", "882190"},
		{"测试普通通知短信，没有数字", ""},
	}
	for _, tc := range cases {
		if got := ExtractOTP(tc.text); got != tc.want {
			t.Errorf("ExtractOTP(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestEncodeSubmit(t *testing.T) {
	hexPDU, tpduLen, err := EncodeSubmit("+8613800138000", "Hello 测试")
	if err != nil {
		t.Fatalf("EncodeSubmit failed: %v", err)
	}
	if tpduLen <= 10 || len(hexPDU) != (tpduLen+1)*2 {
		t.Fatalf("unexpected encoded PDU length: hex=%d tpduLen=%d", len(hexPDU), tpduLen)
	}
}
