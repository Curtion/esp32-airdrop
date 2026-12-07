package archive

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedConfirmationRemovesOnlyStillOwnedMembers(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "received")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	original := filepath.Join(dir, "keep")
	if err := os.WriteFile(original, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	raw := bytes.Join([][]byte{regular("keep", "candidate"), regular("second", "mine"), trailer}, nil)
	replacement := filepath.Join(base, "file")
	if err := os.WriteFile(replacement, []byte("other process"), 0600); err != nil {
		t.Fatal(err)
	}
	lostAck := errors.New("failed to send final ACK")
	_, err = Publish(context.Background(), bytes.NewReader(gz(raw)), true, dir, func(paths []string, _ uint64) error {
		n := len(paths)
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 3 || n != 2 {
			t.Fatalf("files at ACK = %v, %d, %v", entries, n, err)
		}
		if err := root.Rename("file", filepath.Join("received", "second")); err != nil {
			t.Fatal(err)
		}
		return lostAck
	})
	if !errors.Is(err, lostAck) {
		t.Fatalf("err %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("left %v %v", entries, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "second"))
	if string(b) != "other process" || err != nil {
		t.Fatalf("replacement %q %v", b, err)
	}
	b, err = os.ReadFile(original)
	if string(b) != "original" || err != nil {
		t.Fatalf("original %q %v", b, err)
	}
}
