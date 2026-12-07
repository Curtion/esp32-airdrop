package archive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"
)

func TestGzipEnvelopeMatchesReferenceForHeaderFlagsAndLongOptionalFields(t *testing.T) {
	wire := gz(append(regular("x", "payload"), trailer...))
	header := bytes.Clone(wire[:10])
	header[3] = 31
	header = append(header, 3, 0, 1, 2, 3)
	header = append(header, bytes.Repeat([]byte("x"), 2048)...)
	header = append(header, 0)
	header = append(header, bytes.Repeat([]byte("y"), 1023)...)
	header = append(header, 0)
	withCRC := binary.LittleEndian.AppendUint16(header, uint16(crc32.ChecksumIEEE(header)))
	good := append(withCRC, wire[10:]...)
	broken := bytes.Clone(good)
	broken[15] ^= 1
	reserved := bytes.Clone(wire)
	reserved[3] = 32
	for _, tc := range []struct {
		wire []byte
		want error
	}{{good, nil}, {broken, ErrIntegrity}, {reserved, ErrIntegrity}, {reserved[:4], ErrIntegrity}, {good[:1024], ErrInvalid}} {
		n, err := validate(context.Background(), bytes.NewReader(tc.wire), true)
		if !errors.Is(err, tc.want) || tc.want == nil && n != 1 {
			t.Fatalf("flags %x length %d: count %d, got %v want %v", tc.wire[3], len(tc.wire), n, err, tc.want)
		}
	}
}
