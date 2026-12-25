package simauth

import (
	"context"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ATExecutor sends a single AT command to a serial modem and returns its response.
type ATExecutor func(cmd string) (string, error)

// ATTransport implements CardTransport over standard 3GPP AT+CSIM / AT+CCHO / AT+CGLA / AT+CCHC.
type ATTransport struct {
	exec ATExecutor
}

func NewATTransport(exec ATExecutor) *ATTransport {
	return &ATTransport{exec: exec}
}

var (
	csimRespRe = regexp.MustCompile(`\+CSIM:\s*\d+,"([0-9A-Fa-f]+)"`)
	cglaRespRe = regexp.MustCompile(`\+CGLA:\s*\d+,"([0-9A-Fa-f]+)"`)
	cchoRespRe = regexp.MustCompile(`\+CCHO:\s*(\d+)`)
)

func (t *ATTransport) Transmit(_ context.Context, channel byte, apdu []byte) ([]byte, error) {
	hexStr := strings.ToUpper(hex.EncodeToString(apdu))
	var cmd string
	var re *regexp.Regexp
	if channel == 0 {
		cmd = fmt.Sprintf(`AT+CSIM=%d,"%s"`, len(hexStr), hexStr)
		re = csimRespRe
	} else {
		cmd = fmt.Sprintf(`AT+CGLA=%d,%d,"%s"`, channel, len(hexStr), hexStr)
		re = cglaRespRe
	}
	resp, err := t.exec(cmd)
	if err != nil {
		return nil, err
	}
	m := re.FindStringSubmatch(resp)
	if len(m) < 2 {
		return nil, fmt.Errorf("unexpected AT APDU response for %s: %q", cmd, strings.TrimSpace(resp))
	}
	return hex.DecodeString(m[1])
}

func (t *ATTransport) OpenLogicalChannel(_ context.Context, aid []byte) (byte, error) {
	hexAID := strings.ToUpper(hex.EncodeToString(aid))
	resp, err := t.exec(fmt.Sprintf(`AT+CCHO="%s"`, hexAID))
	if err != nil {
		return 0, err
	}
	m := cchoRespRe.FindStringSubmatch(resp)
	if len(m) < 2 {
		return 0, fmt.Errorf("AT+CCHO failed for %s: %q", hexAID, strings.TrimSpace(resp))
	}
	ch, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, err
	}
	return byte(ch), nil
}

func (t *ATTransport) CloseLogicalChannel(_ context.Context, channel byte) error {
	if channel == 0 {
		return nil
	}
	_, err := t.exec(fmt.Sprintf("AT+CCHC=%d", channel))
	return err
}

func (t *ATTransport) Close() error {
	return nil
}
