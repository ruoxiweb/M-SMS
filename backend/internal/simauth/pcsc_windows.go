//go:build windows

package simauth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	scardScopeUser            = 0
	scardScopeSystem          = 2
	scardShareShared          = 2
	scardProtocolT0           = 0x00000001
	scardProtocolT1           = 0x00000002
	scardLeaveCard            = 0
	scardStateUnaware         = 0x00000000
	scardStatePresent         = 0x00000020
	scardSuccess              = 0x00000000
	scardENoReadersAvailable  = 0x8010002E
	scardENoService           = 0x8010001D
	scardEServiceStopped      = 0x8010001E
)

var (
	winscardDLL            = syscall.NewLazyDLL("winscard.dll")
	procEstablishContext   = winscardDLL.NewProc("SCardEstablishContext")
	procReleaseContext     = winscardDLL.NewProc("SCardReleaseContext")
	procListReadersW       = winscardDLL.NewProc("SCardListReadersW")
	procGetStatusChangeW   = winscardDLL.NewProc("SCardGetStatusChangeW")
	procConnectW           = winscardDLL.NewProc("SCardConnectW")
	procDisconnect         = winscardDLL.NewProc("SCardDisconnect")
	procTransmit           = winscardDLL.NewProc("SCardTransmit")
)

type scardReaderStateW struct {
	szReader       *uint16
	pvUserData     uintptr
	dwCurrentState uint32
	dwEventState   uint32
	cbAtr          uint32
	rgbAtr         [36]byte
}

type scardIORequest struct {
	dwProtocol  uint32
	cbPciLength uint32
}

// PCSCReaderInfo describes a discovered USB PC/SC CCID smart card reader.
type PCSCReaderInfo struct {
	Name        string `json:"name"`
	CardPresent bool   `json:"card_present"`
}

// PCSCAvailable reports whether Windows WinSCard (winscard.dll) smart card support is available.
func PCSCAvailable() bool {
	return winscardDLL.Load() == nil
}

func establishWinSCardContext() (uintptr, error) {
	var hCtx uintptr
	r, _, _ := procEstablishContext.Call(
		uintptr(scardScopeUser),
		0,
		0,
		uintptr(unsafe.Pointer(&hCtx)),
	)
	if uint32(r) != scardSuccess {
		r, _, _ = procEstablishContext.Call(
			uintptr(scardScopeSystem),
			0,
			0,
			uintptr(unsafe.Pointer(&hCtx)),
		)
	}
	if uint32(r) != scardSuccess {
		return 0, fmt.Errorf("SCardEstablishContext failed: 0x%X", uint32(r))
	}
	return hCtx, nil
}

// ListPCSCReaders enumerates all PC/SC smart card readers currently attached to Windows.
func ListPCSCReaders() ([]PCSCReaderInfo, error) {
	if !PCSCAvailable() {
		return []PCSCReaderInfo{}, nil
	}
	hCtx, err := establishWinSCardContext()
	if err != nil {
		// Smart Card service (SCardSvr) may be stopped when no reader has ever been plugged in
		return []PCSCReaderInfo{}, nil
	}
	defer procReleaseContext.Call(hCtx)

	var bufChars uint32
	r, _, _ := procListReadersW.Call(hCtx, 0, 0, uintptr(unsafe.Pointer(&bufChars)))
	code := uint32(r)
	if code == scardENoReadersAvailable || code == scardENoService || code == scardEServiceStopped || bufChars == 0 {
		return []PCSCReaderInfo{}, nil
	}
	if code != scardSuccess {
		return nil, fmt.Errorf("SCardListReadersW(len) failed: 0x%X", code)
	}

	buf := make([]uint16, bufChars)
	r, _, _ = procListReadersW.Call(hCtx, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufChars)))
	if uint32(r) != scardSuccess {
		return nil, fmt.Errorf("SCardListReadersW failed: 0x%X", uint32(r))
	}

	var names []string
	start := 0
	for i := 0; i < int(bufChars); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			names = append(names, string(utf16.Decode(buf[start:i])))
			start = i + 1
		}
	}

	out := make([]PCSCReaderInfo, 0, len(names))
	for _, name := range names {
		nameW, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			continue
		}
		state := scardReaderStateW{
			szReader:       nameW,
			dwCurrentState: scardStateUnaware,
		}
		rv, _, _ := procGetStatusChangeW.Call(hCtx, 0, uintptr(unsafe.Pointer(&state)), 1)
		present := uint32(rv) == scardSuccess && (state.dwEventState&scardStatePresent) != 0
		out = append(out, PCSCReaderInfo{Name: name, CardPresent: present})
	}
	return out, nil
}

// PCSCTransport communicates directly with a SIM card in a Windows PC/SC USB reader via winscard.dll.
type PCSCTransport struct {
	mu          sync.Mutex
	hCtx        uintptr
	hCard       uintptr
	activeProto uint32
	readerName  string
	closed      bool
}

// OpenPCSCReader connects to the SIM card inserted in the named Windows PC/SC reader.
func OpenPCSCReader(readerName string) (*PCSCTransport, error) {
	if !PCSCAvailable() {
		return nil, errors.New("winscard.dll not available")
	}
	hCtx, err := establishWinSCardContext()
	if err != nil {
		return nil, err
	}
	nameW, err := syscall.UTF16PtrFromString(readerName)
	if err != nil {
		procReleaseContext.Call(hCtx)
		return nil, err
	}

	var hCard uintptr
	var proto uint32
	r, _, _ := procConnectW.Call(
		hCtx,
		uintptr(unsafe.Pointer(nameW)),
		uintptr(scardShareShared),
		uintptr(scardProtocolT0|scardProtocolT1),
		uintptr(unsafe.Pointer(&hCard)),
		uintptr(unsafe.Pointer(&proto)),
	)
	if uint32(r) != scardSuccess {
		procReleaseContext.Call(hCtx)
		return nil, fmt.Errorf("SCardConnectW(%s): 0x%X", readerName, uint32(r))
	}
	return &PCSCTransport{
		hCtx:        hCtx,
		hCard:       hCard,
		activeProto: proto,
		readerName:  readerName,
	}, nil
}

func (p *PCSCTransport) Transmit(_ context.Context, _ byte, apdu []byte) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("pcsc reader closed")
	}
	if len(apdu) == 0 {
		return nil, errors.New("empty apdu")
	}
	proto := p.activeProto
	if proto != scardProtocolT1 {
		proto = scardProtocolT0
	}
	sendPCI := scardIORequest{
		dwProtocol:  proto,
		cbPciLength: uint32(unsafe.Sizeof(scardIORequest{})),
	}
	recv := make([]byte, 512)
	recvLen := uint32(len(recv))
	r, _, _ := procTransmit.Call(
		p.hCard,
		uintptr(unsafe.Pointer(&sendPCI)),
		uintptr(unsafe.Pointer(&apdu[0])),
		uintptr(len(apdu)),
		0,
		uintptr(unsafe.Pointer(&recv[0])),
		uintptr(unsafe.Pointer(&recvLen)),
	)
	if uint32(r) != scardSuccess {
		return nil, fmt.Errorf("SCardTransmit: 0x%X", uint32(r))
	}
	return append([]byte(nil), recv[:recvLen]...), nil
}

func (p *PCSCTransport) OpenLogicalChannel(ctx context.Context, aid []byte) (byte, error) {
	resp, err := p.Transmit(ctx, 0, []byte{0x00, 0x70, 0x00, 0x00, 0x01})
	if err != nil {
		return 0, err
	}
	if len(resp) < 3 || resp[len(resp)-2] != 0x90 || resp[len(resp)-1] != 0x00 {
		sel := append([]byte{0x00, 0xA4, 0x04, 0x04, byte(len(aid))}, aid...)
		sel = append(sel, 0x00)
		sresp, serr := p.Transmit(ctx, 0, sel)
		if serr != nil || len(sresp) < 2 || (sresp[len(sresp)-2] != 0x90 && sresp[len(sresp)-2] != 0x61) {
			return 0, fmt.Errorf("open logical channel failed: %X", resp)
		}
		return 0, nil
	}
	ch := resp[0]
	cla := ch
	if ch >= 4 {
		cla = 0x40 | (ch - 4)
	}
	sel := append([]byte{cla, 0xA4, 0x04, 0x04, byte(len(aid))}, aid...)
	sel = append(sel, 0x00)
	sresp, err := p.Transmit(ctx, ch, sel)
	if err != nil {
		_ = p.CloseLogicalChannel(ctx, ch)
		return 0, err
	}
	if len(sresp) < 2 || (sresp[len(sresp)-2] != 0x90 && sresp[len(sresp)-2] != 0x61 && sresp[len(sresp)-2] != 0x91) {
		_ = p.CloseLogicalChannel(ctx, ch)
		return 0, fmt.Errorf("SELECT AID failed on channel %d: %X", ch, sresp)
	}
	return ch, nil
}

func (p *PCSCTransport) CloseLogicalChannel(ctx context.Context, channel byte) error {
	if channel == 0 {
		return nil
	}
	_, err := p.Transmit(ctx, 0, []byte{0x00, 0x70, 0x80, channel, 0x00})
	return err
}

func (p *PCSCTransport) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	procDisconnect.Call(p.hCard, uintptr(scardLeaveCard))
	procReleaseContext.Call(p.hCtx)
	return nil
}
