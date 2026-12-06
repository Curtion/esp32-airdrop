package archive

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func member(name string, data []byte, mode int) []byte {
	header := fmt.Sprintf("070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o", 0, 1, mode, 501, 20, 1, 0, 0, len(name)+1, len(data))
	return append([]byte(header+name+"\x00"), data...)
}
func regular(name, stringData string) []byte { return member(name, []byte(stringData), 0100644) }

var trailer = member("TRAILER!!!", nil, 0)

func gz(raw []byte) []byte {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write(raw)
	_ = w.Close()
	return b.Bytes()
}
func dv(raw []byte, stored bool) []byte {
	var buf bytes.Buffer
	var flag uint32
	if stored {
		flag = 1 << 31
		buf.Write(raw)
	} else {
		w := zlib.NewWriter(&buf)
		_, _ = w.Write(raw)
		_ = w.Close()
	}
	head := binary.BigEndian.AppendUint32(nil, flag|uint32(buf.Len()))
	return append(head, buf.Bytes()...)
}
func wireFile(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "received.archive")
	if err := os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProbeCountsRegularMembersWithoutCreatingFiles(t *testing.T) {
	raw := bytes.Join([][]byte{member(".", nil, 0040755), regular("./旅行/照片.jpg", "photo"), regular("empty", ""), trailer, make([]byte, 16)}, nil)
	wire := wireFile(t, gz(raw))
	n, err := Probe(context.Background(), wire)
	if err != nil || n != 2 {
		t.Fatalf("count=%d err=%v", n, err)
	}
	entries, err := os.ReadDir(filepath.Dir(wire))
	if err != nil || len(entries) != 1 {
		t.Fatalf("probe left unexpected entries: %v, %v", entries, err)
	}
}
