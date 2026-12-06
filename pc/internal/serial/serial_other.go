//go:build !windows

package serial

import (
	"errors"
	"io"
)

var errUnsupported = errors.New("串口连接目前仅支持 Windows")

func (System) List() ([]Port, error)                 { return nil, errUnsupported }
func (System) Open(Port) (io.ReadWriteCloser, error) { return nil, errUnsupported }
