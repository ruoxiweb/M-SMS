//go:build (!darwin || !cgo) && !windows

package simauth

import "errors"

type PCSCReaderInfo struct {
	Name        string `json:"name"`
	CardPresent bool   `json:"card_present"`
}

func PCSCAvailable() bool { return false }

func ListPCSCReaders() ([]PCSCReaderInfo, error) {
	return []PCSCReaderInfo{}, nil
}

func OpenPCSCReader(readerName string) (CardTransport, error) {
	return nil, errors.New("PC/SC reader support requires macOS PCSC.framework (CGO enabled)")
}
