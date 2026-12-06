package archive

import (
	"bufio"
	"compress/flate"
	"context"
	"encoding/binary"
	"hash/crc32"
	"io"
)

func oneGzip(ctx context.Context, src *bufio.Reader, dst io.Writer) error {
	var header [10]byte
	if _, err := io.ReadFull(src, header[:4]); err != nil {
		return shortWire(err)
	}
	if header[2] != 8 || header[3]&0xe0 != 0 {
		return ErrIntegrity
	}
	if _, err := io.ReadFull(src, header[4:]); err != nil {
		return shortWire(err)
	}
	flags := header[3]
	digest := crc32.NewIEEE()
	digest.Write(header[:])
	if flags&4 != 0 {
		var n [2]byte
		if _, err := io.ReadFull(src, n[:]); err != nil {
			return shortWire(err)
		}
		digest.Write(n[:])
		if _, err := io.CopyN(digest, src, int64(binary.LittleEndian.Uint16(n[:]))); err != nil {
			return shortWire(err)
		}
	}
	for _, bit := range []byte{8, 16} {
		if flags&bit == 0 {
			continue
		}
		for {
			slice, err := src.ReadSlice(0)
			digest.Write(slice)
			if err == nil {
				break
			}
			if err != bufio.ErrBufferFull {
				return shortWire(err)
			}
		}
	}
	if flags&2 != 0 {
		var hcrc [2]byte
		if _, err := io.ReadFull(src, hcrc[:]); err != nil {
			return shortWire(err)
		}
		if binary.LittleEndian.Uint16(hcrc[:]) != uint16(digest.Sum32()) {
			return ErrIntegrity
		}
	}
	digest.Reset()
	inflater := flate.NewReader(src)
	n, err := io.Copy(io.MultiWriter(dst, digest), activeReader{ctx, inflater})
	closeErr := inflater.Close()
	if err != nil {
		return compressionError(err, true)
	}
	if closeErr != nil {
		return compressionError(closeErr, true)
	}
	var tail [8]byte
	if _, err := io.ReadFull(src, tail[:]); err != nil {
		return shortWire(err)
	}
	if binary.LittleEndian.Uint32(tail[:4]) != digest.Sum32() || binary.LittleEndian.Uint32(tail[4:]) != uint32(n) {
		return ErrIntegrity
	}
	return requireEOF(src)
}
