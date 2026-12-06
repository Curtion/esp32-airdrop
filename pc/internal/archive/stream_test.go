package archive

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestProbeSeparatesAppendableDVZipAndGzipFromTerminalDamage(t *testing.T) {
	raw := bytes.Join([][]byte{regular("./相册/照片.txt", "abc"), trailer, make([]byte, 12)}, nil)
	mixed := bytes.Join([][]byte{dv(raw[:3], true), dv(raw[3:80], false), dv(raw[80:91], true), dv(raw[91:], false)}, nil)
	validGzip := gz(raw)
	badGzip := bytes.Clone(validGzip)
	badGzip[len(badGzip)-8] ^= 1
	badZlib := dv(raw, false)
	badZlib[len(badZlib)-1] ^= 1
	tests := []struct {
		name string
		wire []byte
		want error
	}{
		{"cross-block", mixed, nil},
		{"trailing gzip member", append(bytes.Clone(validGzip), validGzip...), ErrInvalid},
		{"trailing gzip byte", append(bytes.Clone(validGzip), 0), ErrInvalid},
		{"gzip missing checksum", validGzip[:len(validGzip)-3], ErrIncomplete},
		{"gzip bad checksum", badGzip, ErrIntegrity},
		{"gzip missing odc trailer", gz(regular("a", "file")), ErrInvalid},
		{"dvzip missing odc trailer", dv(regular("a", "file"), false), ErrIncomplete},
		{"partial dvzip header", append(bytes.Clone(mixed), 0), ErrIncomplete},
		{"partial dvzip body", mixed[:len(mixed)-1], ErrIncomplete},
		{"zero block length", append(bytes.Clone(mixed), 0, 0, 0, 0), ErrInvalid},
		{"declared complete compressed block with missing checksum", shortBlock(raw), ErrInvalid},
		{"extra bytes within compressed block", extraInBlock(raw), ErrInvalid},
		{"damaged zlib checksum", badZlib, ErrIntegrity},
		{"partial gzip magic", []byte{0x1f}, ErrIncomplete},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n, err := Probe(context.Background(), wireFile(t, tc.wire))
			if !errors.Is(err, tc.want) || tc.want == nil && n != 1 {
				t.Fatalf("count=%d err=%v want=%v", n, err, tc.want)
			}
		})
	}
}
func shortBlock(raw []byte) []byte   { b := dv(raw, false); b = b[:len(b)-1]; b[3]--; return b }
func extraInBlock(raw []byte) []byte { b := dv(raw, false); b[3]++; return append(b, 42) }
