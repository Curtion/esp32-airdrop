package wire

import "encoding/binary"

const (
	SendWaking byte = 1 + iota
	SendConnecting
	SendWaitingAccept
	SendTransferring
	SendDone
	SendFailed
)

func SendStartPayload(mac [6]byte, size uint64, basename string) []byte {
	p := binary.LittleEndian.AppendUint16(mac[:], 0)
	p = binary.LittleEndian.AppendUint64(p, size)
	p = binary.LittleEndian.AppendUint16(p, uint16(len(basename)))
	return append(p, basename...)
}

func SendEndPayload(size uint64, sum uint32) []byte {
	return binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint64(nil, size), sum)
}

func ParseSendCredit(p []byte) (allow, consumed uint64, err error) {
	if len(p) != 16 {
		return 0, 0, errPayload
	}
	return binary.LittleEndian.Uint64(p), binary.LittleEndian.Uint64(p[8:]), nil
}

func ParseSendState(p []byte) (stage, reason byte, err error) {
	if len(p) != 2 || p[0] < SendWaking || p[0] > SendFailed || (p[0] == SendFailed) != (p[1] != StatusOK) {
		return 0, 0, errPayload
	}
	return p[0], p[1], nil
}
