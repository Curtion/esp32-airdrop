package archive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"testing"
)

func TestArchiveLimitIncludesDecodedPaddingAndDVZipBlockHeaderOffset(t *testing.T) {
	raw := append(regular("a", "ok"), trailer...)
	pad := dv(make([]byte, 1<<20), false)
	var expanded bytes.Buffer
	expanded.Write(dv(raw, false))
	for range 1024 {
		expanded.Write(pad)
	}
	n, err := Probe(context.Background(), wireFile(t, expanded.Bytes()))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("decoded 1GiB+ accepted, count=%d err=%v", n, err)
	}
	next := binary.BigEndian.AppendUint32(nil, uint32(1<<30-4))
	_, err = Probe(context.Background(), wireFile(t, append(dv(raw, true), next...)))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("impossible next block classified %v", err)
	}
	wire := wireFile(t, nil)
	if err := os.Truncate(wire, 1<<30+1); err != nil {
		t.Fatal(err)
	}
	_, err = Probe(context.Background(), wire)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversize wire classified %v", err)
	}
}
