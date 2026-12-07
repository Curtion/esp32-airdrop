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

type plainStream interface {
	io.Reader
	finishTrailer(exact bool) error
}

type wireReader struct {
	ctx       context.Context
	src       io.Reader
	remaining int64
}

func (w *wireReader) Read(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.remaining == 0 {
		var extra [1]byte
		n, err := w.src.Read(extra[:])
		if n > 0 {
			return 0, ErrInvalid
		}
		return 0, err
	}
	if int64(len(p)) > w.remaining {
		p = p[:w.remaining]
	}
	n, err := w.src.Read(p)
	w.remaining -= int64(n)
	return n, err
}

func openStream(ctx context.Context, src io.Reader) (plainStream, error) {
	wire := &wireReader{ctx: ctx, src: src, remaining: maxArchive}
	var magic [2]byte
	if _, err := io.ReadFull(wire, magic[:]); err != nil {
		return nil, streamEOF(err)
	}
	combined := io.MultiReader(bytes.NewReader(magic[:]), wire)
	if bytes.Equal(magic[:], []byte{0x1f, 0x8b}) {
		return openGzip(ctx, combined)
	}
	return &dvzipStream{ctx: ctx, src: combined, wire: wire}, nil
}

type dvzipStream struct {
	ctx       context.Context
	src       io.Reader
	wire      *wireReader
	cur       io.Reader
	curCloser io.Closer
	curBuf    *bufio.Reader
	curLimit  *io.LimitedReader
	decoded   int64
}

func (d *dvzipStream) openRecord() error {
	var head [4]byte
	if _, err := io.ReadFull(d.src, head[:]); err != nil {
		return err
	}
	h := binary.BigEndian.Uint32(head[:])
	length := int64(h & 0x7fffffff)
	if length == 0 || length > d.wire.remaining {
		return ErrInvalid
	}
	limit := &io.LimitedReader{R: d.src, N: length}
	if h&0x80000000 != 0 {
		d.cur, d.curCloser, d.curBuf, d.curLimit = limit, nil, nil, limit
		return nil
	}
	br := bufio.NewReader(limit)
	if flags, err := br.Peek(2); err == nil && flags[1]&0x20 != 0 {
		return ErrIntegrity
	}
	zr, err := zlib.NewReader(br)
	if err != nil {
		return compressionError(err)
	}
	d.cur, d.curCloser, d.curBuf, d.curLimit = zr, zr, br, limit
	return nil
}

func (d *dvzipStream) closeRecord() error {
	closer, br, limit := d.curCloser, d.curBuf, d.curLimit
	d.cur, d.curCloser, d.curBuf, d.curLimit = nil, nil, nil, nil
	if closer != nil {
		if err := closer.Close(); err != nil {
			return compressionError(err)
		}
		if err := requireEOF(br); err != nil {
			return err
		}
	}
	if limit != nil && limit.N != 0 {
		return ErrInvalid
	}
	return nil
}

func (d *dvzipStream) Read(p []byte) (int, error) {
	for {
		if err := d.ctx.Err(); err != nil {
			return 0, err
		}
		if d.cur == nil {
			if err := d.openRecord(); err != nil {
				return 0, err
			}
		}
		n, err := d.cur.Read(p)
		if n > 0 {
			d.decoded += int64(n)
			if d.decoded > maxArchive {
				return 0, ErrInvalid
			}
		}
		if err == io.EOF {
			if cerr := d.closeRecord(); cerr != nil {
				return 0, cerr
			}
			if n > 0 {
				return n, nil
			}
			continue
		}
		if err != nil {
			if d.curCloser != nil {
				return 0, compressionError(err)
			}
			return 0, err
		}
		return n, nil
	}
}

func (d *dvzipStream) finishTrailer(exact bool) error {
	var pad [32 << 10]byte
	for d.cur != nil {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		n, err := d.cur.Read(pad[:])
		if n > 0 {
			d.decoded += int64(n)
			if d.decoded > maxArchive {
				return ErrInvalid
			}
			for _, c := range pad[:n] {
				if c != 0 {
					return ErrInvalid
				}
			}
		}
		if err == io.EOF {
			if cerr := d.closeRecord(); cerr != nil {
				return cerr
			}
			break
		}
		if err != nil {
			if d.curCloser != nil {
				return compressionError(err)
			}
			return streamEOF(err)
		}
	}
	if !exact {
		return nil
	}
	for {
		n, err := d.Read(pad[:])
		for _, c := range pad[:n] {
			if c != 0 {
				return ErrInvalid
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return streamEOF(err)
		}
	}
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

func streamEOF(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrInvalid
	}
	return err
}

func compressionError(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return ErrInvalid
	}
	var corrupt flate.CorruptInputError
	if errors.Is(err, zlib.ErrHeader) || errors.Is(err, zlib.ErrChecksum) || errors.Is(err, zlib.ErrDictionary) || errors.As(err, &corrupt) {
		return fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	return err
}
