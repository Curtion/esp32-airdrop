package archive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestValidateSeparatesValidArchivesFromDamage(t *testing.T) {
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
		{"gzip missing checksum", validGzip[:len(validGzip)-3], ErrInvalid},
		{"gzip bad checksum", badGzip, ErrIntegrity},
		{"gzip missing odc trailer", gz(regular("a", "file")), ErrInvalid},
		{"dvzip missing odc trailer", dv(regular("a", "file"), false), ErrInvalid},
		{"partial dvzip header", append(bytes.Clone(mixed), 0), ErrInvalid},
		{"partial dvzip body", mixed[:len(mixed)-1], ErrInvalid},
		{"zero block length", append(bytes.Clone(mixed), 0, 0, 0, 0), ErrInvalid},
		{"declared complete compressed block with missing checksum", shortBlock(raw), ErrInvalid},
		{"extra bytes within compressed block", extraInBlock(raw), ErrInvalid},
		{"damaged zlib checksum", badZlib, ErrIntegrity},
		{"partial gzip magic", []byte{0x1f}, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n, err := validate(context.Background(), bytes.NewReader(tc.wire), true)
			if !errors.Is(err, tc.want) || tc.want == nil && n != 1 {
				t.Fatalf("count=%d err=%v want=%v", n, err, tc.want)
			}
		})
	}
}

func TestStreamingPublishCommitsImmediatelyWithoutEOFOnPipe(t *testing.T) {
	raw := bytes.Join([][]byte{regular("./相册/照片.txt", "abc"), trailer, make([]byte, 12)}, nil)
	mixed := bytes.Join([][]byte{dv(raw[:3], true), dv(raw[3:80], false), dv(raw[80:91], true), dv(raw[91:], false)}, nil)
	for _, tc := range []struct {
		name string
		wire []byte
	}{
		{"dvzip-mixed", mixed},
		{"dvzip-compressed", dv(raw, false)},
		{"dvzip-stored", dv(raw, true)},
		{"gzip", gz(raw)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr, pw := io.Pipe()
			defer pw.Close()
			go func() {
				// Write full archive and intentionally keep the pipe open
				// (no EOF), mirroring iPhone omitting HTTP chunked 0\r\n\r\n.
				_, _ = pw.Write(tc.wire)
			}()
			dir := t.TempDir()
			paths, err := Publish(context.Background(), pr, false, dir, nil)
			if err != nil || len(paths) != 1 {
				t.Fatalf("paths=%v err=%v", paths, err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "照片.txt"))
			if err != nil || string(got) != "abc" {
				t.Fatalf("saved=%q err=%v", got, err)
			}
		})
	}
}

func shortBlock(raw []byte) []byte   { b := dv(raw, false); b = b[:len(b)-1]; b[3]--; return b }
func extraInBlock(raw []byte) []byte { b := dv(raw, false); b[3]++; return append(b, 42) }
