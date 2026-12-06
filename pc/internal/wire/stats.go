package wire

import "encoding/binary"

type Statistics struct {
	UptimeMS         uint32
	FreeInternalHeap uint32
	MinInternalHeap  uint32
	FreePSRAM        uint32
	DieTempCX10      int16
	Channel          byte
	Synced           bool
	PeerCount        byte
	ActiveTransfer   byte
	UcastOK          uint32
	UcastFail        uint32
	LogDropped       uint32
	USBCRCErrors     uint32
}

func ParseStats(p []byte) (Statistics, error) {
	if len(p) != 40 || p[22] != 0 || p[23] != 0 {
		return Statistics{}, errPayload
	}
	le := binary.LittleEndian
	return Statistics{
		UptimeMS:         le.Uint32(p[0:4]),
		FreeInternalHeap: le.Uint32(p[4:8]),
		MinInternalHeap:  le.Uint32(p[8:12]),
		FreePSRAM:        le.Uint32(p[12:16]),
		DieTempCX10:      int16(le.Uint16(p[16:18])),
		Channel:          p[18],
		Synced:           p[19] != 0,
		PeerCount:        p[20],
		ActiveTransfer:   p[21],
		UcastOK:          le.Uint32(p[24:28]),
		UcastFail:        le.Uint32(p[28:32]),
		LogDropped:       le.Uint32(p[32:36]),
		USBCRCErrors:     le.Uint32(p[36:40]),
	}, nil
}
