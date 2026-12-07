package archive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestArchiveLimitIncludesDecodedPaddingAndDVZipBlockHeaderOffset(t *testing.T) {
	raw := append(regular("a", "ok"), trailer...)
	pad := dv(make([]byte, 1<<20), false)
	var expanded bytes.Buffer
	expanded.Write(dv(raw, false))
	for range 1024 {
		expanded.Write(pad)
	}
	n, err := validate(context.Background(), bytes.NewReader(expanded.Bytes()), true)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("decoded 1GiB+ accepted, count=%d err=%v", n, err)
	}
	next := binary.BigEndian.AppendUint32(nil, uint32(1<<30-4))
	_, err = validate(context.Background(), bytes.NewReader(append(dv(raw, true), next...)), true)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("impossible next block classified %v", err)
	}
	oversize := io.MultiReader(bytes.NewReader(dv(raw, true)), io.LimitReader(zeroReader{}, 1<<30))
	_, err = validate(context.Background(), oversize, true)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize wire classified %v", err)
	}
}
