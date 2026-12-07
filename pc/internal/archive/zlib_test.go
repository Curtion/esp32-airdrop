package archive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"testing"
)

func TestCompressedDVZipBlockRequiringExternalDictionaryIsTerminal(t *testing.T) {
	block := dv(append(regular("one", "payload"), trailer...), false)
	compressed := append([]byte{0x78, 0x20, 0, 0, 0, 1}, block[6:]...)
	wire := binary.BigEndian.AppendUint32(nil, uint32(len(compressed)))
	wire = append(wire, compressed...)
	_, err := validate(context.Background(), bytes.NewReader(wire), true)
	if !errors.Is(err, ErrIntegrity) {
		t.Fatalf("got %v", err)
	}
}
