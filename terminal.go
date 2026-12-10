package main

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type terminalLink interface {
	send([]byte) bool
	resize(int, int)
	close()
}

// Local shells and SSH use a controlling PTY. A serial device uses
// the same nonblocking file I/O directly, with the requested line settings.
type lineLink struct {
	localState    func() (string, []string)
	passwordReady func() bool
	file          io.ReadWriteCloser
	setSize       func(int, int)
	once          sync.Once
	drainOnce     sync.Once
	resizeMu      sync.Mutex
	windowsPTY    bool
	input         chan []byte
	queued        atomic.Int64
	ctx           context.Context
	cancel        context.CancelFunc
	wait          chan error
}

func openLine(ctx context.Context, p *Profile, cols, rows int) (*lineLink, error) {
	ctx, cancel := context.WithCancel(ctx)
	l := &lineLink{ctx: ctx, cancel: cancel, input: make(chan []byte, 128)}
	var err error
	if p != nil {
		err = p.validate()
	}
	if err == nil {
		if p != nil && p.Protocol == "串口" {
			var port io.ReadWriteCloser
			port, err = openSerial(*p)
			if err == nil {
				l.file = port
				if p.KeepAlive > 0 {
					go l.watchSerial(time.Duration(p.KeepAlive) * time.Second)
				}
			}
		} else {
			err = l.startPTY(p, cols, rows)
		}
	}
	if err != nil {
		l.close()
		return nil, err
	}
	go l.writeLoop()
	return l, nil
}

func (l *lineLink) watchSerial(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			// Check the open port without injecting a device-specific command.
			if serialStatus(l.file) != nil {
				l.close()
				return
			}
		}
	}
}

func (l *lineLink) send(data []byte) bool {
	n := int64(len(data))
	if l.ctx.Err() != nil {
		return false
	}
	if l.queued.Add(n) <= 4<<20 {
		select {
		case l.input <- append([]byte(nil), data...):
			return true
		default:
		}
	}
	l.queued.Add(-n)
	return false
}
func (l *lineLink) writeLoop() {
	for {
		select {
		case <-l.ctx.Done():
			return
		case data := <-l.input:
			_, err := l.file.Write(data)
			l.queued.Add(-int64(len(data)))
			if err != nil {
				l.close()
				return
			}
		}
	}
}
func (l *lineLink) close() {
	l.cancel()
	if l.file == nil {
		return
	}
	if l.windowsPTY {
		// On cancellation the UI stops consuming output. Drain even if the
		// shell's exit already started closing the pseudoconsole.
		l.drainOnce.Do(func() { go io.Copy(io.Discard, l.file) })
	}
	l.closeFile()
}

func (l *lineLink) closeFile() {
	l.once.Do(func() {
		if !l.windowsPTY {
			_ = l.file.Close()
			return
		}
		// ConPTY may wait for the pipe to drain. Never hold the resize lock
		// or a caller's UI thread while waiting for Close to return.
		go func() {
			l.resizeMu.Lock()
			l.setSize = nil
			l.resizeMu.Unlock()
			_ = l.file.Close()
		}()
	})
}
func (l *lineLink) read(output func([]byte) bool) error {
	buf := make([]byte, 32<<10)
	for {
		n, err := l.file.Read(buf)
		if n > 0 && !output(buf[:n]) {
			return context.Canceled
		}
		if err != nil {
			if l.wait != nil && (errors.Is(err, syscall.EIO) || errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) || runtime.GOOS == "windows") {
				select {
				case err = <-l.wait:
					return err
				case <-l.ctx.Done():
					return l.ctx.Err()
				}
			}
			return err
		}
	}
}

func (l *lineLink) resize(c, r int) {
	if l.windowsPTY {
		l.resizeMu.Lock()
		defer l.resizeMu.Unlock()
	}
	if l.setSize != nil {
		l.setSize(c, r)
	}
}
