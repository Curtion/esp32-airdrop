package serial

import (
	"errors"
	"io"
	"io/fs"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	portsClass   = windows.GUID{Data1: 0x4d36e978, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 8, 0, 0x2b, 0xe1, 3, 0x18}}
	comInterface = windows.GUID{Data1: 0x86e0d1e0, Data2: 0x8089, Data3: 0x11d0, Data4: [8]byte{0x9c, 0xe4, 8, 0, 0x3e, 0x30, 0x1f, 0x73}}
	parentKey    = windows.DEVPROPKEY{FmtID: windows.DEVPROPGUID{Data1: 0x4340a6c5, Data2: 0x93fa, Data3: 0x4706, Data4: [8]byte{0x97, 0x2c, 0x7b, 0x64, 0x80, 8, 0xa5, 0xa7}}, PID: 8}
	procSetupComm = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetupComm")
)

func isBridgeInstance(id string) bool {
	parts := strings.Split(strings.ToUpper(id), "\\")
	if len(parts) != 3 || parts[0] != "USB" || parts[2] == "" {
		return false
	}
	const bridge = "VID_303A&PID_1001"
	return parts[1] == bridge || strings.HasPrefix(parts[1], bridge+"&")
}

type endpoint struct {
	port Port
	path string
}

func endpoints() ([]endpoint, error) {
	devices, err := windows.SetupDiGetClassDevsEx(&portsClass, "USB", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return nil, err
	}
	defer devices.Close()
	var found []endpoint
	for i := 0; ; i++ {
		device, err := devices.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return found, nil
		}
		if err != nil {
			return nil, err
		}
		id, err := devices.DeviceInstanceID(device)
		if err != nil || !isBridgeInstance(id) {
			continue
		}
		physicalID := id
		if strings.Contains(strings.ToUpper(id), "&MI_") {
			parent, err := windows.SetupDiGetDeviceProperty(devices, device, &parentKey)
			physicalID, _ = parent.(string)
			if err != nil || !isBridgeInstance(physicalID) {
				continue
			}
		}
		key, err := devices.OpenDevRegKey(device, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		name, _, err := registry.Key(key).GetStringValue("PortName")
		registry.Key(key).Close()
		if err != nil || name == "" {
			continue
		}
		paths, err := windows.CM_Get_Device_Interface_List(id, &comInterface, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
		if err != nil || len(paths) != 1 {
			continue
		}
		serial := physicalID[strings.LastIndex(physicalID, "\\")+1:]
		found = append(found, endpoint{port: Port{Name: name, Serial: serial}, path: paths[0]})
	}
}

func (System) List() ([]Port, error) {
	found, err := endpoints()
	if err != nil {
		return nil, err
	}
	ports := make([]Port, 0, len(found))
	for _, item := range found {
		ports = append(ports, item.port)
	}
	return ports, nil
}

func (System) Open(port Port) (io.ReadWriteCloser, error) {
	found, err := endpoints()
	if err != nil {
		return nil, err
	}
	for _, item := range found {
		if item.port == port {
			// Open the verified PnP interface, so reassignment of a COM alias
			// during hotplug cannot direct this open to another peripheral.
			return openInterface(item.path)
		}
	}
	return nil, fs.ErrNotExist
}

func openInterface(path string) (io.ReadWriteCloser, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, fs.ErrPermission
		}
		return nil, err
	}
	if err := configure(handle); err != nil {
		windows.CloseHandle(handle)
		return nil, err
	}
	readEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(handle)
		return nil, err
	}
	writeEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(readEvent)
		windows.CloseHandle(handle)
		return nil, err
	}
	return &stream{handle: handle, readEvent: readEvent, writeEvent: writeEvent}, nil
}

func configure(h windows.Handle) error {
	// Ask usbser.sys for 64 KiB kernel RX/TX buffers to absorb Full-Speed USB bursts.
	_, _, _ = procSetupComm.Call(uintptr(h), 65536, 65536)
	var dcb windows.DCB
	dcb.DCBlength = uint32(unsafe.Sizeof(dcb))
	if err := windows.GetCommState(h, &dcb); err != nil {
		return err
	}
	dcb.BaudRate, dcb.ByteSize, dcb.Parity, dcb.StopBits = 115200, 8, 0, 0
	dcb.Flags = 1 // fBinary only; DTR_CONTROL_DISABLE and RTS_CONTROL_DISABLE.
	if err := windows.SetCommState(h, &dcb); err != nil {
		return err
	}
	// Return queued bytes immediately, otherwise wait for the first byte.
	return windows.SetCommTimeouts(h, &windows.CommTimeouts{
		ReadIntervalTimeout: ^uint32(0), ReadTotalTimeoutMultiplier: ^uint32(0),
		ReadTotalTimeoutConstant: 800, WriteTotalTimeoutConstant: 800,
	})
}

// Reads and writes must proceed independently while a read is pending.
// Closing prevents new submissions and cancels outstanding overlapped I/O.
type stream struct {
	handle     windows.Handle
	readEvent  windows.Handle
	writeEvent windows.Handle
	readMu     sync.Mutex
	writeMu    sync.Mutex
	mu         sync.Mutex
	pending    sync.WaitGroup
	closed     bool
	closeOnce  sync.Once
	closeErr   error
}

func (s *stream) Read(buf []byte) (int, error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()
	return s.transfer(buf, false, s.readEvent)
}

func (s *stream) Write(buf []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.transfer(buf, true, s.writeEvent)
}

func (s *stream) transfer(buf []byte, write bool, event windows.Handle) (int, error) {
	if err := windows.ResetEvent(event); err != nil {
		return 0, err
	}
	op := windows.Overlapped{HEvent: event}
	var n uint32
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, fs.ErrClosed
	}
	s.pending.Add(1)
	defer s.pending.Done()
	var err error
	if write {
		err = windows.WriteFile(s.handle, buf, &n, &op)
	} else {
		err = windows.ReadFile(s.handle, buf, &n, &op)
	}
	s.mu.Unlock()
	if errors.Is(err, windows.ERROR_IO_PENDING) {
		err = windows.GetOverlappedResult(s.handle, &op, &n, true)
	}
	runtime.KeepAlive(buf)
	if write && err == nil && int(n) != len(buf) {
		err = io.ErrShortWrite
	}
	return int(n), err
}

func (s *stream) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		windows.CancelIoEx(s.handle, nil)
		s.mu.Unlock()
		s.pending.Wait()
		s.closeErr = windows.CloseHandle(s.handle)
		_ = windows.CloseHandle(s.readEvent)
		_ = windows.CloseHandle(s.writeEvent)
	})
	return s.closeErr
}
