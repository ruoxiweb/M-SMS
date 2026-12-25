//go:build darwin && cgo

package simauth

/*
#cgo LDFLAGS: -framework PCSC
#include <PCSC/winscard.h>
#include <PCSC/wintypes.h>
#include <stdlib.h>
#include <string.h>

static LONG pcsc_transmit(SCARDHANDLE hCard, DWORD activeProto,
                          const unsigned char* sendBuf, DWORD sendLen,
                          unsigned char* recvBuf, DWORD* recvLen) {
    const SCARD_IO_REQUEST* pio = (activeProto == SCARD_PROTOCOL_T1) ? SCARD_PCI_T1 : SCARD_PCI_T0;
    return SCardTransmit(hCard, pio, sendBuf, sendLen, NULL, recvBuf, recvLen);
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"unsafe"
)

// PCSCReaderInfo describes a discovered USB PC/SC CCID smart card reader.
type PCSCReaderInfo struct {
	Name        string `json:"name"`
	CardPresent bool   `json:"card_present"`
}

// PCSCAvailable reports whether native PC/SC smart card support is compiled in.
func PCSCAvailable() bool { return true }

// ListPCSCReaders enumerates all PC/SC smart card readers currently attached to macOS.
func ListPCSCReaders() ([]PCSCReaderInfo, error) {
	var hCtx C.SCARDCONTEXT
	rv := C.SCardEstablishContext(C.SCARD_SCOPE_SYSTEM, nil, nil, &hCtx)
	if rv != C.SCARD_S_SUCCESS {
		return nil, fmt.Errorf("SCardEstablishContext failed: 0x%X", uint32(rv))
	}
	defer C.SCardReleaseContext(hCtx)

	var bufLen C.DWORD
	rv = C.SCardListReaders(hCtx, nil, nil, &bufLen)
	if uint32(rv) == 0x8010002E || bufLen == 0 { // SCARD_E_NO_READERS_AVAILABLE
		return []PCSCReaderInfo{}, nil
	}
	if rv != C.SCARD_S_SUCCESS {
		return nil, fmt.Errorf("SCardListReaders(len) failed: 0x%X", uint32(rv))
	}

	buf := make([]byte, bufLen)
	rv = C.SCardListReaders(hCtx, nil, (*C.char)(unsafe.Pointer(&buf[0])), &bufLen)
	if rv != C.SCARD_S_SUCCESS {
		return nil, fmt.Errorf("SCardListReaders failed: 0x%X", uint32(rv))
	}

	var names []string
	start := 0
	for i := 0; i < int(bufLen); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			names = append(names, string(buf[start:i]))
			start = i + 1
		}
	}

	out := make([]PCSCReaderInfo, 0, len(names))
	for _, name := range names {
		cname := C.CString(name)
		var state C.SCARD_READERSTATE
		state.szReader = cname
		state.dwCurrentState = C.SCARD_STATE_UNAWARE
		rv = C.SCardGetStatusChange(hCtx, 0, &state, 1)
		C.free(unsafe.Pointer(cname))
		present := rv == C.SCARD_S_SUCCESS && (state.dwEventState&C.SCARD_STATE_PRESENT) != 0
		out = append(out, PCSCReaderInfo{Name: name, CardPresent: present})
	}
	return out, nil
}

// PCSCTransport communicates directly with a SIM card in a macOS PC/SC USB reader.
type PCSCTransport struct {
	mu          sync.Mutex
	hCtx        C.SCARDCONTEXT
	hCard       C.SCARDHANDLE
	activeProto C.DWORD
	readerName  string
	closed      bool
}

// OpenPCSCReader connects to the SIM card inserted in the named PC/SC reader.
func OpenPCSCReader(readerName string) (*PCSCTransport, error) {
	var hCtx C.SCARDCONTEXT
	rv := C.SCardEstablishContext(C.SCARD_SCOPE_SYSTEM, nil, nil, &hCtx)
	if rv != C.SCARD_S_SUCCESS {
		return nil, fmt.Errorf("SCardEstablishContext: 0x%X", uint32(rv))
	}
	cname := C.CString(readerName)
	defer C.free(unsafe.Pointer(cname))

	var hCard C.SCARDHANDLE
	var proto C.DWORD
	rv = C.SCardConnect(hCtx, cname, C.SCARD_SHARE_SHARED, C.SCARD_PROTOCOL_T0|C.SCARD_PROTOCOL_T1, &hCard, &proto)
	if rv != C.SCARD_S_SUCCESS {
		C.SCardReleaseContext(hCtx)
		return nil, fmt.Errorf("SCardConnect(%s): 0x%X", readerName, uint32(rv))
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
	recv := make([]byte, 512)
	recvLen := C.DWORD(len(recv))
	rv := C.pcsc_transmit(
		p.hCard,
		p.activeProto,
		(*C.uchar)(unsafe.Pointer(&apdu[0])),
		C.DWORD(len(apdu)),
		(*C.uchar)(unsafe.Pointer(&recv[0])),
		&recvLen,
	)
	if rv != C.SCARD_S_SUCCESS {
		return nil, fmt.Errorf("SCardTransmit: 0x%X", uint32(rv))
	}
	return append([]byte(nil), recv[:recvLen]...), nil
}

func (p *PCSCTransport) OpenLogicalChannel(ctx context.Context, aid []byte) (byte, error) {
	// ISO 7816-4 MANAGE CHANNEL OPEN (00 70 00 00 01)
	resp, err := p.Transmit(ctx, 0, []byte{0x00, 0x70, 0x00, 0x00, 0x01})
	if err != nil {
		return 0, err
	}
	if len(resp) < 3 || resp[len(resp)-2] != 0x90 || resp[len(resp)-1] != 0x00 {
		// Fallback to basic channel 0 SELECT by AID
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
	C.SCardDisconnect(p.hCard, C.SCARD_LEAVE_CARD)
	C.SCardReleaseContext(p.hCtx)
	return nil
}
