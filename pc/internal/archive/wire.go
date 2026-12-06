package archive

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const maxArchive = int64(1 << 30)

type activeReader struct {
	ctx context.Context
	src io.Reader
}

func (r activeReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

func decode(ctx context.Context, src *bufio.Reader, remaining int64, gzipped bool, dst io.Writer) error {
	if gzipped {
		return oneGzip(ctx, src, dst)
	}
	total := remaining
	var head [4]byte
	for remaining != 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(src, head[:]); err != nil {
			return shortWire(err)
		}
		h := binary.BigEndian.Uint32(head[:])
		length := int64(h & 0x7fffffff)
		if length == 0 || length > maxArchive-(total-remaining+4) {
			return ErrInvalid
		}
		if length > remaining-4 {
			return ErrIncomplete
		}
		remaining -= 4 + length
		block := bufio.NewReader(io.LimitReader(src, length))
		if h&0x80000000 != 0 {
			if _, err := io.CopyN(dst, activeReader{ctx, block}, length); err != nil {
				return err
			}
			continue
		}
		if flags, e := block.Peek(6); e == nil && flags[1]&0x20 != 0 {
			return ErrIntegrity
		}
		r, err := zlib.NewReader(block)
		if err != nil {
			return compressionError(err, false)
		}
		_, err = io.Copy(dst, activeReader{ctx, r})
		closeErr := r.Close()
		if err != nil {
			return compressionError(err, false)
		}
		if closeErr != nil {
			return compressionError(closeErr, false)
		}
		if err := requireEOF(block); err != nil {
			return err
		}
	}
	return requireEOF(src)
}
func requireEOF(r *bufio.Reader) error {
	_, err := r.Peek(1)
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return ErrInvalid
	}
	return err
}
func shortWire(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return ErrIncomplete
	}
	return err
}
func compressionError(err error, gzipped bool) error {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		if gzipped {
			return ErrIncomplete
		}
		return ErrInvalid
	}
	var corrupt flate.CorruptInputError
	if errors.Is(err, zlib.ErrHeader) || errors.Is(err, zlib.ErrChecksum) || errors.Is(err, zlib.ErrDictionary) || errors.As(err, &corrupt) {
		return fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	return err
}
func parse(ctx context.Context, src io.Reader, size int64, sink memberSink) (int, error) {
	if size > maxArchive {
		return 0, ErrInvalid
	}
	input := bufio.NewReader(activeReader{ctx, src})
	magic, _ := input.Peek(2)
	gzipped := bytes.Equal(magic, []byte{0x1f, 0x8b})
	plain, out := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := decode(ctx, input, size, gzipped, &boundedWriter{dst: out, remaining: maxArchive})
		_ = out.CloseWithError(err)
	}()
	count, err := members(ctx, plain, sink)
	_ = plain.Close()
	<-done
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		if gzipped {
			return 0, ErrInvalid
		}
		return 0, ErrIncomplete
	}
	return count, err
}

type boundedWriter struct {
	dst       io.Writer
	remaining int64
}

func (b *boundedWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > b.remaining {
		return 0, ErrInvalid
	}
	n, err := b.dst.Write(data)
	b.remaining -= int64(n)
	return n, err
}
