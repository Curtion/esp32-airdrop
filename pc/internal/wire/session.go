package wire

import (
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

const Version byte = 2

var (
	ErrUnsupportedVersion = errors.New("unsupported USB protocol version")
	errPayload            = errors.New("malformed USB payload")
)

func HelloPayload(open bool) []byte {
	if open {
		return []byte{Version, 1, 2, 0} // OPEN with WARN logging
	}
	return []byte{Version, 0, 0, 0}
}

type Capabilities struct {
	Version     byte
	Active      bool
	MaxPayload  uint16
	MaxFileSize uint64
	MAC         [6]byte
	Firmware    string
	Name        string
}

// readText decodes a byte-length-prefixed UTF-8 field and returns the remaining payload.
func readText(b []byte, limit int) (string, []byte, error) {
	if len(b) == 0 {
		return "", nil, errPayload
	}
	n := int(b[0])
	if n > limit || n >= len(b) || !utf8.Valid(b[1:1+n]) {
		return "", nil, errPayload
	}
	return string(b[1 : 1+n]), b[1+n:], nil
}

func ParseHelloAck(p []byte) (Capabilities, error) {
	if len(p) < 20 {
		return Capabilities{}, errPayload
	}
	if p[0] != Version {
		return Capabilities{}, ErrUnsupportedVersion
	}
	firmware, tail, err := readText(p[18:], 32)
	if err != nil {
		return Capabilities{}, err
	}
	name, tail, err := readText(tail, 64)
	if err != nil || len(tail) != 0 {
		return Capabilities{}, errPayload
	}
	return Capabilities{
		Version: p[0], Active: p[1]&1 != 0,
		MaxPayload: binary.LittleEndian.Uint16(p[2:4]), MaxFileSize: binary.LittleEndian.Uint64(p[4:12]),
		MAC: [6]byte(p[12:18]), Firmware: firmware, Name: name,
	}, nil
}

const (
	StatusOK                 = 0
	StatusUnknownType        = 1
	StatusUnsupportedVersion = 2
	StatusInvalidArg         = 3
	StatusNoSession          = 4
	StatusBusy               = 5
	StatusTimeout            = 6
	StatusCRCError           = 7
	StatusStorageError       = 9
	StatusPeerUnreachable    = 10
	StatusPeerRejected       = 11
	StatusAborted            = 12
	StatusInternal           = 13
)

func ParseAck(p []byte) (status byte, detail string, err error) {
	if len(p) < 2 {
		return 0, "", errPayload
	}
	detail, tail, err := readText(p[1:], 128)
	if err != nil || len(tail) != 0 {
		return 0, "", errPayload
	}
	return p[0], detail, nil
}

func PingPayload(token uint32) []byte {
	return binary.LittleEndian.AppendUint32(nil, token)
}

func ParsePong(p []byte) (uint32, error) {
	if len(p) != 4 {
		return 0, errPayload
	}
	return binary.LittleEndian.Uint32(p), nil
}

func ParseReady(p []byte) (byte, error) {
	if len(p) != 2 {
		return 0, errPayload
	}
	if p[0] != Version {
		return 0, ErrUnsupportedVersion
	}
	return p[1], nil
}
