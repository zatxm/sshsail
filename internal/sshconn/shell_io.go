package sshconn

import (
	"bytes"
	"io"
	"sync"

	"github.com/zatxm/sshsail/internal/termsize"
)

const (
	maxPendingOutput = 1 << 20
	maxPendingInput  = 4 << 20
	maxInputRequests = 8192
)

type shellOutput struct {
	mu      sync.Mutex
	changed *sync.Cond
	data    []byte
	ended   bool
	wake    func()
}

func (out *shellOutput) Write(data []byte) (int, error) {
	written := 0
	for len(data) != 0 {
		out.mu.Lock()
		for len(out.data) >= maxPendingOutput && !out.ended {
			out.changed.Wait()
		}
		if out.ended {
			out.mu.Unlock()
			return written, io.ErrClosedPipe
		}
		notify := len(out.data) == 0
		n := min(len(data), maxPendingOutput-len(out.data))
		out.data = append(out.data, data[:n]...)
		out.mu.Unlock()
		if notify {
			out.wake()
		}
		written += n
		data = data[n:]
	}
	return written, nil
}

func (out *shellOutput) drain(dst []byte) []byte {
	out.mu.Lock()
	dst = append(dst, out.data...)
	out.data = out.data[:0]
	if out.ended {
		out.data = nil
	}
	out.changed.Broadcast()
	out.mu.Unlock()
	return dst
}

func (out *shellOutput) finish() {
	out.mu.Lock()
	out.ended = true
	if len(out.data) == 0 {
		out.data = nil
	}
	out.changed.Broadcast()
	out.mu.Unlock()
}

type shellWrite struct {
	data []byte
	size termsize.Size
}

type shellInput struct {
	mu      sync.Mutex
	queue   []shellWrite
	bytes   int
	ready   chan struct{}
	closed  chan struct{}
	stopped bool
}

func (in *shellInput) enqueue(data []byte, size termsize.Size) bool {
	if len(data) == 0 && size.Cols == 0 {
		return true
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.stopped || len(data) > maxPendingInput-in.bytes {
		return false
	}
	last := len(in.queue) - 1
	if len(data) == 0 && last >= 0 && in.queue[last].data == nil {
		in.queue[last].size = size
		return true
	}
	if len(in.queue) >= maxInputRequests {
		return false
	}
	in.queue = append(in.queue, shellWrite{data: bytes.Clone(data), size: size})
	in.bytes += len(data)
	select {
	case in.ready <- struct{}{}:
	default:
	}
	return true
}

func (in *shellInput) next() (shellWrite, bool) {
	for {
		in.mu.Lock()
		if len(in.queue) != 0 {
			item := in.queue[0]
			in.queue[0] = shellWrite{}
			in.queue = in.queue[1:]
			if len(in.queue) == 0 {
				in.queue = nil
			}
			in.mu.Unlock()
			return item, true
		}
		in.mu.Unlock()
		select {
		case <-in.closed:
			return shellWrite{}, false
		case <-in.ready:
		}
	}
}

func (in *shellInput) sent(n int) {
	in.mu.Lock()
	in.bytes -= n
	in.mu.Unlock()
}

func (in *shellInput) stop() {
	in.mu.Lock()
	if !in.stopped {
		in.stopped = true
		in.queue = nil
		close(in.closed)
	}
	in.mu.Unlock()
}
