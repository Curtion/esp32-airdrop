// Package serial exposes the byte stream of a USB bridge.
package serial

import "io"

type Port struct {
	Name   string
	Serial string
}

type Transport interface {
	List() ([]Port, error)
	Open(Port) (io.ReadWriteCloser, error)
}

type System struct{}
