package archive

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPublishExclusivelyFlattensAndNumbersCollisions(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"照片.jpg", ".hidden", strings.Repeat("字", 83) + ".txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "照片 (1).jpg"), 0700); err != nil {
		t.Fatal(err)
	}
	raw := bytes.Join([][]byte{regular("./相册/照片.jpg", "one"), regular("other/照片.jpg", "two"), regular(".hidden", "three"), regular(strings.Repeat("字", 83)+".txt", "four"), trailer}, nil)
	got, err := Publish(context.Background(), bytes.NewReader(dv(raw, false)), true, dir, func(paths []string, _ uint64) error {
		n := len(paths)
		if n != 4 {
			return errors.New("wrong file count")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"照片 (2).jpg", "照片 (3).jpg", ".hidden (1)", strings.Repeat("字", 82) + " (1).txt"}
	for i := range want {
		want[i] = filepath.Join(dir, want[i])
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("got %q want %q", got, want)
	}
	for i, name := range got {
		p, err := os.ReadFile(name)
		if err != nil || string(p) != []string{"one", "two", "three", "four"}[i] {
			t.Fatalf("%q %q %v", name, p, err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "照片.jpg"))
	if err != nil || string(b) != "original" {
		t.Fatal("original changed", err)
	}
}
