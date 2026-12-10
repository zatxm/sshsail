package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// USB serial drivers on Darwin support select. Closing the write end of
// the pipe wakes both directions without periodic read timeouts.
type macSerial struct {
	file, interrupt, signal *os.File
	deviceFD, interruptFD   int
	active                  sync.RWMutex
	once                    sync.Once
}

func serialStatus(port io.ReadWriteCloser) error {
	s := port.(*macSerial)
	s.active.RLock()
	defer s.active.RUnlock()
	_, err := unix.IoctlGetTermios(s.deviceFD, unix.TIOCGETA)
	return err
}

func openSerial(p Profile) (io.ReadWriteCloser, error) {
	fd, err := unix.Open(p.Address, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), p.Address)
	if err = configureMacSerial(fd, p); err != nil {
		file.Close()
		return nil, fmt.Errorf("配置串口 %s：%w", p.Address, err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		file.Close()
		return nil, err
	}
	input := int(r.Fd())
	if max(fd, input) >= unix.FD_SETSIZE {
		file.Close()
		r.Close()
		w.Close()
		return nil, errors.New("serial: file descriptor exceeds select limit")
	}
	return &macSerial{file: file, interrupt: r, signal: w, deviceFD: fd, interruptFD: input}, nil
}

func configureMacSerial(fd int, p Profile) error {
	t, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return err
	}
	t.Iflag, t.Oflag, t.Lflag = 0, 0, 0
	t.Cflag = unix.CREAD | unix.CLOCAL | map[string]uint64{
		"5": unix.CS5, "6": unix.CS6, "7": unix.CS7, "8": unix.CS8,
	}[p.DataBits]
	if p.StopBits == "2" {
		t.Cflag |= unix.CSTOPB
	}
	if p.Parity != "n" {
		t.Cflag |= unix.PARENB
		if p.Parity == "o" {
			t.Cflag |= unix.PARODD
		}
	}
	switch p.Flow {
	case "h":
		t.Cflag |= unix.CRTSCTS
	case "x":
		t.Iflag |= unix.IXON | unix.IXOFF
		t.Cc[unix.VSTART], t.Cc[unix.VSTOP] = 17, 19
	}
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
	t.Ispeed, t.Ospeed = uint64(p.Baud), uint64(p.Baud)
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, t); err != nil {
		return err
	}
	_ = unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, 3)
	return nil
}

func (s *macSerial) transfer(data []byte, writing bool) (int, error) {
	s.active.RLock()
	defer s.active.RUnlock()
	if s.deviceFD < 0 {
		return 0, os.ErrClosed
	}
	total := 0
	for total < len(data) {
		var r, w unix.FdSet
		r.Set(s.interruptFD)
		if writing {
			w.Set(s.deviceFD)
		} else {
			r.Set(s.deviceFD)
		}
		_, err := unix.Select(max(s.deviceFD, s.interruptFD)+1, &r, &w, nil, nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return total, err
		}
		if r.IsSet(s.interruptFD) {
			return total, os.ErrClosed
		}
		var n int
		if writing {
			n, err = unix.Write(s.deviceFD, data[total:])
		} else {
			n, err = unix.Read(s.deviceFD, data)
		}
		total += max(n, 0)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		if err == nil && n == 0 {
			err = io.ErrUnexpectedEOF
		}
		if err != nil || !writing {
			return total, err
		}
	}
	return total, nil
}
func (s *macSerial) Read(b []byte) (int, error)  { return s.transfer(b, false) }
func (s *macSerial) Write(b []byte) (int, error) { return s.transfer(b, true) }
func (s *macSerial) Close() error {
	var err error
	s.once.Do(func() {
		err = s.signal.Close()
		s.active.Lock()
		defer s.active.Unlock()
		s.deviceFD = -1
		err = errors.Join(err, s.file.Close(), s.interrupt.Close())
	})
	return err
}
