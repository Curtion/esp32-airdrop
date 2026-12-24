package wire

import (
	"encoding/binary"
	"unicode/utf8"
)

type ReceiveAsk struct {
	MAC          [6]byte
	FileCount    uint16
	Total        uint64
	Sender, Name string
}

func (a ReceiveAsk) Payload() ([]byte, error) {
	if len(a.Sender) > 80 || len(a.Name) > 255 || !utf8.ValidString(a.Sender) || !utf8.ValidString(a.Name) {
		return nil, errPayload
	}
	p := make([]byte, 16, 18+len(a.Sender)+len(a.Name))
	copy(p, a.MAC[:])
	binary.LittleEndian.PutUint16(p[6:8], a.FileCount)
	binary.LittleEndian.PutUint64(p[8:], a.Total)
	p = append(p, byte(len(a.Sender)))
	p = append(p, a.Sender...)
	p = append(p, byte(len(a.Name)))
	return append(p, a.Name...), nil
}

func ParseReceiveAsk(p []byte) (ReceiveAsk, error) {
	if len(p) < 18 {
		return ReceiveAsk{}, errPayload
	}
	sender, tail, err := readText(p[16:], 80)
	if err != nil {
		return ReceiveAsk{}, err
	}
	name, tail, err := readText(tail, 255)
	if err != nil || len(tail) != 0 {
		return ReceiveAsk{}, errPayload
	}
	return ReceiveAsk{MAC: [6]byte(p[:6]), FileCount: binary.LittleEndian.Uint16(p[6:8]), Total: binary.LittleEndian.Uint64(p[8:16]), Sender: sender, Name: name}, nil
}

func ReceiveDecisionPayload(accept bool) []byte {
	if accept {
		return []byte{1}
	}
	return []byte{0}
}

func ParseReceiveDecision(p []byte) (bool, error) {
	if len(p) != 1 || p[0] > 1 {
		return false, errPayload
	}
	return p[0] == 1, nil
}

// Keep half the window in flight while cumulative credit travels over USB.
const (
	ReceiveWindowFrames = 4
	ReceiveCreditEvery  = ReceiveWindowFrames / 2
)

func ReceiveCreditPayload(received uint32) []byte {
	return binary.LittleEndian.AppendUint32(nil, received)
}
