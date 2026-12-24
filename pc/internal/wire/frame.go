// Package wire encodes and decodes the v3 USB protocol in docs/protocol.md.
package wire

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
)

const (
	magic      = "\x00AD\xff"
	headerSize = 16
	MaxPayload = 4096
)

const (
	Ready         = 0x01
	Hello         = 0x02
	HelloAck      = 0x03
	Goodbye       = 0x04
	Ping          = 0x05
	Pong          = 0x06
	CmdAck        = 0x07
	SetLogLevel   = 0x08
	Log           = 0x09
	GetStats      = 0x0a
	Stats         = 0x0b
	RefreshPeers  = 0x10
	PeerList      = 0x11
	RecvBegin     = 0x20
	RecvData      = 0x21
	RecvEnd       = 0x23
	RecvAck       = 0x24
	RecvAsk       = 0x25
	RecvAskReply  = 0x26
	RecvCredit    = 0x27
	SendStart     = 0x30
	SendState     = 0x31
	SendCredit    = 0x32
	SendData      = 0x33
	SendEnd       = 0x34
	TransferAbort = 0x40
)

type Frame struct {
	Type    byte
	ID      uint32
	Payload []byte
}

var errLength = errors.New("USB frame payload exceeds protocol limit")

func checksum(prefix, payload []byte) uint32 {
	return crc32.Update(crc32.ChecksumIEEE(prefix), crc32.IEEETable, payload)
}

func AppendEncode(dst []byte, f Frame) ([]byte, error) {
	if len(f.Payload) > MaxPayload {
		return dst, errLength
	}
	start := len(dst)
	need := headerSize + len(f.Payload)
	if cap(dst)-start < need {
		grown := make([]byte, start+need)
		copy(grown, dst)
		dst = grown
	} else {
		dst = dst[:start+need]
	}
	b := dst[start:]
	copy(b, magic)
	b[4] = f.Type
	b[5] = 0
	binary.LittleEndian.PutUint16(b[6:8], uint16(len(f.Payload)))
	binary.LittleEndian.PutUint32(b[8:12], f.ID)
	binary.LittleEndian.PutUint32(b[12:16], checksum(b[:12], f.Payload))
	copy(b[headerSize:], f.Payload)
	return dst, nil
}

func Encode(f Frame) ([]byte, error) {
	return AppendEncode(nil, f)
}
