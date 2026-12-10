package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openSerial(p Profile) (io.ReadWriteCloser, error) {
	name := p.Address
	if !strings.HasPrefix(name, "\\\\.\\") {
		name = "\\\\.\\" + name
	}
	device, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(device, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, err
	}
	if err := configureCOM(h, p); err != nil {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("配置串口 %s：%w", p.Address, err)
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return &windowsSerialPort{device: h, stop: stop}, nil
}

func configureCOM(h windows.Handle, p Profile) error {
	var cfg windows.DCB
	cfg.DCBlength = uint32(unsafe.Sizeof(cfg))
	if err := windows.GetCommState(h, &cfg); err != nil {
		return err
	}
	cfg.ByteSize = p.DataBits[0] - '0'
	cfg.BaudRate = uint32(p.Baud)
	cfg.Parity = map[string]uint8{"e": windows.EVENPARITY, "o": windows.ODDPARITY}[p.Parity]
	cfg.StopBits = windows.ONESTOPBIT
	if p.StopBits == "2" {
		cfg.StopBits = windows.TWOSTOPBITS
	}
	const binaryMode, checkParity, ctsFlow, xonOut, xonIn = 1, 2, 4, 1 << 8, 1 << 9
	cfg.Flags = binaryMode | windows.DTR_CONTROL_ENABLE
	if cfg.Parity != windows.NOPARITY {
		cfg.Flags |= checkParity
	}
	if p.Flow == "h" {
		cfg.Flags |= ctsFlow | windows.RTS_CONTROL_HANDSHAKE
	} else {
		cfg.Flags |= windows.RTS_CONTROL_ENABLE
		if p.Flow == "x" {
			cfg.Flags |= xonOut | xonIn
			cfg.XonChar, cfg.XoffChar = 17, 19
			cfg.XonLim, cfg.XoffLim = 2048, 512
		}
	}
	if err := windows.SetCommState(h, &cfg); err != nil {
		return err
	}
	if err := windows.SetCommTimeouts(h, &windows.CommTimeouts{ReadIntervalTimeout: 1}); err != nil {
		return err
	}
	return windows.PurgeComm(h, windows.PURGE_RXCLEAR|windows.PURGE_TXCLEAR)
}

// Some USB drivers do not implement completion ports. Explicit overlapped
// events allow an idle read and a flow-controlled write to be cancelled.
type windowsSerialPort struct {
	device, stop windows.Handle
	active       sync.RWMutex
	once         sync.Once
}

func serialStatus(port io.ReadWriteCloser) error {
	s := port.(*windowsSerialPort)
	s.active.RLock()
	defer s.active.RUnlock()
	var cfg windows.DCB
	cfg.DCBlength = uint32(unsafe.Sizeof(cfg))
	return windows.GetCommState(s.device, &cfg)
}

func (c *windowsSerialPort) perform(buf []byte, write bool) (int, error) {
	c.active.RLock()
	defer c.active.RUnlock()
	if c.device == windows.InvalidHandle {
		return 0, os.ErrClosed
	}
	if len(buf) == 0 {
		return 0, nil
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(event)
	op := windows.Overlapped{HEvent: event}
	var used uint32
	if write {
		err = windows.WriteFile(c.device, buf, &used, &op)
	} else {
		err = windows.ReadFile(c.device, buf, &used, &op)
	}
	if err == windows.ERROR_IO_PENDING {
		index, waitErr := windows.WaitForMultipleObjects([]windows.Handle{c.stop, event}, false, windows.INFINITE)
		if waitErr != nil || index == windows.WAIT_OBJECT_0 {
			_ = windows.CancelIoEx(c.device, &op)
		}
		err = errors.Join(waitErr, windows.GetOverlappedResult(c.device, &op, &used, true))
	}
	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
		return int(used), os.ErrClosed
	}
	if write && err == nil && int(used) != len(buf) {
		err = io.ErrShortWrite
	}
	return int(used), err
}

func (c *windowsSerialPort) Read(b []byte) (int, error)  { return c.perform(b, false) }
func (c *windowsSerialPort) Write(b []byte) (int, error) { return c.perform(b, true) }
func (c *windowsSerialPort) Close() error {
	var err error
	c.once.Do(func() {
		err = windows.SetEvent(c.stop)
		c.active.Lock()
		defer c.active.Unlock()
		err = errors.Join(err, windows.CloseHandle(c.device), windows.CloseHandle(c.stop))
		c.device = windows.InvalidHandle
	})
	return err
}
