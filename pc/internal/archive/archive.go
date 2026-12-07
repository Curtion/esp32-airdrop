package archive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
)

var ErrInvalid = errors.New("invalid AirDrop archive")
var ErrIntegrity = errors.New("compression integrity check failed")

type memberSink func(name string, size int64, data io.Reader) error

func octal(data []byte) int64 { n, _ := strconv.ParseInt(string(data), 8, 64); return n }

func members(ctx context.Context, r plainStream, exact bool, sink memberSink) (int, error) {
	var header [76]byte
	count := 0
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return 0, streamEOF(err)
		}
		if string(header[:6]) != "070707" {
			return 0, ErrInvalid
		}
		for _, c := range header[6:] {
			if c < '0' || c > '7' {
				return 0, ErrInvalid
			}
		}
		nameBytes := make([]byte, octal(header[59:65]))
		if _, err := io.ReadFull(r, nameBytes); err != nil {
			return 0, streamEOF(err)
		}
		if len(nameBytes) < 2 || nameBytes[len(nameBytes)-1] != 0 || bytes.IndexByte(nameBytes[:len(nameBytes)-1], 0) >= 0 {
			return 0, ErrInvalid
		}
		name := string(nameBytes[:len(nameBytes)-1])
		size := octal(header[65:])
		kind := octal(header[18:24]) & 0170000
		if name == "TRAILER!!!" {
			if count == 0 || size != 0 {
				return 0, ErrInvalid
			}
			if err := r.finishTrailer(exact); err != nil {
				return 0, err
			}
			return count, nil
		}
		dir := kind == 0040000 && size == 0
		name, err := baseName(name, dir)
		if err != nil {
			return 0, err
		}
		if dir {
			continue
		}
		if kind != 0100000 || octal(header[36:42]) != 1 || count == 65535 || size > maxArchive {
			return 0, ErrInvalid
		}
		if err := sink(name, size, r); err != nil {
			return 0, streamEOF(err)
		}
		count++
	}
}
