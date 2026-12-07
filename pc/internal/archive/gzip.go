package archive

import (
	"bufio"
	"compress/flate"
	"context"
	"encoding/binary"
	"hash/crc32"
	"io"
)

type gzipStream struct {
	ctx      context.Context
	br       *bufio.Reader
	inflater io.ReadCloser
	digest   interface {
		io.Writer
		Sum32() uint32
	}
	decoded int64
	eof     bool
}

func openGzip(ctx context.Context, src io.Reader) (*gzipStream, error) {
	br := bufio.NewReader(src)
	var header [10]byte
	if _, err := io.ReadFull(br, header[:4]); err != nil {
		return nil, streamEOF(err)
	}
	if header[2] != 8 || header[3]&0xe0 != 0 {
		return nil, ErrIntegrity
	}
	if _, err := io.ReadFull(br, header[4:]); err != nil {
		return nil, streamEOF(err)
	}
	flags := header[3]
	digest := crc32.NewIEEE()
	digest.Write(header[:])
	if flags&4 != 0 {
		var n [2]byte
		if _, err := io.ReadFull(br, n[:]); err != nil {
			return nil, streamEOF(err)
		}
		digest.Write(n[:])
		if _, err := io.CopyN(digest, br, int64(binary.LittleEndian.Uint16(n[:]))); err != nil {
			return nil, streamEOF(err)
		}
	}
	for _, bit := range []byte{8, 16} {
		if flags&bit == 0 {
			continue
		}
		for {
			slice, err := br.ReadSlice(0)
			digest.Write(slice)
			if err == nil {
				break
			}
			if err != bufio.ErrBufferFull {
				return nil, streamEOF(err)
			}
		}
	}
	if flags&2 != 0 {
		var hcrc [2]byte
		if _, err := io.ReadFull(br, hcrc[:]); err != nil {
			return nil, streamEOF(err)
		}
		if binary.LittleEndian.Uint16(hcrc[:]) != uint16(digest.Sum32()) {
			return nil, ErrIntegrity
		}
	}
	digest.Reset()
	return &gzipStream{
		ctx:      ctx,
		br:       br,
		inflater: flate.NewReader(br),
		digest:   digest,
	}, nil
}

func (g *gzipStream) Read(p []byte) (int, error) {
	if err := g.ctx.Err(); err != nil {
		return 0, err
	}
	if g.eof {
		return 0, io.EOF
	}
	n, err := g.inflater.Read(p)
	if n > 0 {
		g.decoded += int64(n)
		if g.decoded > maxArchive {
			return 0, ErrInvalid
		}
		_, _ = g.digest.Write(p[:n])
	}
	if err == io.EOF {
		if cerr := g.verifyFooter(); cerr != nil {
			return 0, cerr
		}
		return n, io.EOF
	}
	if err != nil {
		return 0, compressionError(err)
	}
	return n, nil
}

func (g *gzipStream) verifyFooter() error {
	g.eof = true
	if err := g.inflater.Close(); err != nil {
		return compressionError(err)
	}
	var tail [8]byte
	if _, err := io.ReadFull(g.br, tail[:]); err != nil {
		return streamEOF(err)
	}
	if binary.LittleEndian.Uint32(tail[:4]) != g.digest.Sum32() || binary.LittleEndian.Uint32(tail[4:]) != uint32(g.decoded) {
		return ErrIntegrity
	}
	return nil
}

func (g *gzipStream) finishTrailer(exact bool) error {
	var pad [32 << 10]byte
	for !g.eof {
		n, err := g.Read(pad[:])
		for _, c := range pad[:n] {
			if c != 0 {
				return ErrInvalid
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if exact {
		return requireEOF(g.br)
	}
	if g.br.Buffered() > 0 {
		return ErrInvalid
	}
	return nil
}
