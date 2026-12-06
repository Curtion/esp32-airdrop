//go:build !windows

package archive

import "os"

func exclusive(src, dst string, expected os.FileInfo) (func(bool) error, error) {
	if err := os.Link(src, dst); err != nil {
		return nil, err
	}
	return func(committed bool) error {
		if committed {
			return nil
		}
		return removeOwned(dst, expected)
	}, nil
}

func removeOwned(path string, expected os.FileInfo) error {
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(current, expected) {
		return err
	}
	return os.Remove(path)
}
