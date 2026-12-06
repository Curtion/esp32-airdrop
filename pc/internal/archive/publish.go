package archive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrRollback accompanies the specific paths that could not be removed.
var ErrRollback = errors.New("无法清理未确认的接收文件")

func numbered(name string, number int) string {
	if number == 0 {
		return name
	}
	suffix := fmt.Sprintf(" (%d)", number)
	stem, ext := name, ""
	if i := strings.LastIndexByte(name, '.'); i >= 0 && strings.Trim(name[:i], ".") != "" {
		stem, ext = name[:i], name[i:]
	}
	_, first := utf8.DecodeRuneInString(stem)
	if first+len(ext)+len(suffix) > 255 {
		stem, ext = name, ""
	}
	cap := 255 - len(ext) - len(suffix)
	if len(stem) > cap {
		stem = stem[:cap]
		for !utf8.ValidString(stem) {
			stem = stem[:len(stem)-1]
		}
	}
	return stem + suffix + ext
}

func Publish(ctx context.Context, wire, dir string, confirm func([]string, uint64) error) (_ []string, resultErr error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(dir, ".airdrop-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	var names []string
	var totalSize uint64
	var identities []os.FileInfo
	_, err = walk(ctx, wire, func(name string, size int64, r io.Reader) error {
		source := filepath.Join(stage, strconv.Itoa(len(names)+1))
		f, err := os.OpenFile(source, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = io.CopyN(f, r, size)
		if err == nil {
			err = f.Sync()
		}
		var info os.FileInfo
		if err == nil {
			info, err = f.Stat()
		}
		err = errors.Join(err, f.Close())
		if err != nil {
			return err
		}
		totalSize += uint64(size)
		names = append(names, name)
		identities = append(identities, info)
		return nil
	})
	if err != nil {
		return nil, err
	}
	numbers := map[string]int{}
	var paths []string
	var finishMembers []func(bool) error
	committed := false
	defer func() {
		for i := len(paths) - 1; i >= 0; i-- {
			if err := finishMembers[i](committed); err != nil && !errors.Is(err, os.ErrNotExist) {
				resultErr = errors.Join(resultErr, ErrRollback, &os.PathError{Op: "回滚接收文件", Path: paths[i], Err: err})
			}
		}
	}()
	for i, name := range names {
		src := filepath.Join(stage, strconv.Itoa(i+1))
		for number := numbers[name]; ; number++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			target := filepath.Join(dir, numbered(name, number))
			finish, err := exclusive(src, target, identities[i])
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			paths = append(paths, target)
			finishMembers = append(finishMembers, finish)
			numbers[name] = number + 1
			break
		}
	}
	if err := os.RemoveAll(stage); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if confirm != nil {
		if err := confirm(paths, totalSize); err != nil {
			return nil, err
		}
	}
	committed = true
	return paths, nil
}
