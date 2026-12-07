package archive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestFailedCommitCannotLeakFileToNonDeleteSharingReader(t *testing.T) {
	dir := t.TempDir()
	lostAck := errors.New("ACK disconnected")
	_, err := Publish(context.Background(), bytes.NewReader(gz(append(regular("busy.txt", "data"), trailer...))), true, dir, func(paths []string, _ uint64) error {
		locked, err := os.Open(paths[0]) // Such a handle would prevent rollback.
		if err == nil {
			locked.Close()
			t.Error("a reader blocked delete sharing during commit")
		} else if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			t.Errorf("opening published member: %v", err)
		}
		path, err := windows.UTF16PtrFromString(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		f := os.NewFile(uintptr(h), paths[0])
		t.Cleanup(func() { f.Close() })
		data, err := io.ReadAll(f)
		if err != nil || string(data) != "data" {
			t.Fatalf("read at ACK %q, %v", data, err)
		}
		return lostAck
	})
	if !errors.Is(err, lostAck) {
		t.Fatalf("confirmation error %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "busy.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unconfirmed member survived rollback: %v", err)
	}
}
