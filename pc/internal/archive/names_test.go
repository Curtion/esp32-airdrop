package archive

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestValidateRejectsUnsafeComponentsEvenInUnpublishedDirectories(t *testing.T) {
	for _, name := range []string{"../note", "/abs", "././x", "a//b", "C:stream", "a\\b", "con.csv", "a/COM¹.log", "AUX .jpg", "CONIN$.log", "LPT³", "a.txt ", "x\x7f", "?", "\xff", strings.Repeat("文", 86)} {
		for _, mode := range []int{0100644, 0040755} {
			raw := bytes.Join([][]byte{regular("first", "one"), member(name, nil, mode), trailer}, nil)
			if _, err := validate(context.Background(), bytes.NewReader(gz(raw)), true); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%q %#o got %v", name, mode, err)
			}
		}
	}
}
