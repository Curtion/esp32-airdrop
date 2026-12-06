package archive

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func movePath(path string) (*uint16, error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(full, `\\?\`) {
		return syscall.UTF16PtrFromString(full)
	}
	if strings.HasPrefix(full, `\\`) {
		full = `\\?\UNC\` + full[2:]
	} else {
		full = `\\?\` + full
	}
	return syscall.UTF16PtrFromString(full)
}

// Reserve deletion rights before the name is visible. Readers must allow
// FILE_SHARE_DELETE until the final ACK, so none can strand a published file.
// Rollback acts on the original handle, including when the name was replaced.
func exclusive(src, dst string, expected os.FileInfo) (func(bool) error, error) {
	from, err := movePath(src)
	if err != nil {
		return nil, err
	}
	to, err := movePath(dst)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(from, windows.DELETE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), src)
	info, err := f.Stat()
	if err != nil || !os.SameFile(expected, info) {
		f.Close()
		if err == nil {
			err = os.ErrInvalid
		}
		return nil, err
	}
	if err := syscall.MoveFile(from, to); err != nil {
		f.Close()
		return nil, err
	}
	return func(committed bool) error {
		defer f.Close()
		if committed {
			return nil
		}
		// Unlink the visible name even while a delete-sharing reader is open.
		flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
		err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx, (*byte)(unsafe.Pointer(&flags)), 4)
		if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) && !errors.Is(err, windows.ERROR_NOT_SUPPORTED) && !errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			return err
		}
		// Older filesystems remove a delete-pending name when its last reader closes.
		remove := byte(1)
		return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1)
	}, nil
}
