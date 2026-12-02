package rdpsnd

import (
	"io"
	"log/slog"
	"sync"
	"time"
)

type sample struct {
	data    []byte
	stamp   uint16
	block   byte
	arrived time.Time
	send    func([]byte) error
}

const queueSlots = 64

type playback struct {
	device       io.WriteCloser
	confirm      func(sample)
	log          *slog.Logger
	align, limit int
	done         chan struct{}
	closeDevice  sync.Once

	mu                  sync.Mutex
	wake                *sync.Cond
	closed, failed      bool
	ring                [queueSlots]sample
	head, count, queued int
	spare               []byte
}

func newPlayback(device io.WriteCloser, f pcm, confirm func(sample), log *slog.Logger) *playback {
	p := &playback{
		device: device, confirm: confirm, log: log, done: make(chan struct{}),
		align: f.frameBytes(), limit: f.bytesPerSecond() / 2,
	}
	p.wake = sync.NewCond(&p.mu)
	go p.run()
	return p
}

func (p *playback) take() sample {
	v := p.ring[p.head]
	p.ring[p.head] = sample{}
	p.head = (p.head + 1) % queueSlots
	p.count--
	p.queued -= len(v.data)
	return v
}

func (p *playback) queue(input sample) bool {
	p.mu.Lock()
	if p.closed || p.failed || len(input.data) > p.limit {
		p.mu.Unlock()
		return false
	}
	var dropped []sample
	for p.count == queueSlots || p.queued+len(input.data) > p.limit {
		old := p.take()
		p.recycle(old.data)
		old.data = nil
		dropped = append(dropped, old)
	}
	var dst []byte
	if cap(p.spare) >= len(input.data) {
		dst, p.spare = p.spare[:len(input.data)], nil
	} else {
		dst = make([]byte, len(input.data))
	}
	copy(dst, input.data)
	input.data = dst
	p.ring[(p.head+p.count)%queueSlots] = input
	p.count++
	p.queued += len(dst)
	p.wake.Signal()
	p.mu.Unlock()
	for _, drop := range dropped {
		p.confirm(drop)
	}
	return true
}

func (p *playback) recycle(buffer []byte) {
	if cap(buffer) > cap(p.spare) {
		p.spare = buffer[:0]
	}
}

func (p *playback) run() {
	defer close(p.done)
	for {
		p.mu.Lock()
		for p.count == 0 && !p.closed {
			p.wake.Wait()
		}
		if p.closed {
			p.mu.Unlock()
			return
		}
		v := p.take()
		p.mu.Unlock()

		n, err := p.device.Write(v.data)
		if err == nil && n != len(v.data) {
			err = io.ErrShortWrite
		}
		p.mu.Lock()
		closed := p.closed
		p.recycle(v.data)
		p.mu.Unlock()
		if closed {
			return
		}
		p.confirm(v)
		if err != nil {
			p.fail(err)
			return
		}
	}
}

func (p *playback) fail(err error) {
	p.mu.Lock()
	p.failed = true
	var pending []sample
	for p.count > 0 {
		pending = append(pending, p.take())
	}
	p.mu.Unlock()
	p.log.Debug("rdpsnd: audio output stopped", "error", err)
	p.closeDevice.Do(func() { p.device.Close() })
	for _, v := range pending {
		p.confirm(v)
	}
}

func (p *playback) stop() {
	p.mu.Lock()
	p.closed = true
	clear(p.ring[:])
	p.head, p.count, p.queued, p.spare = 0, 0, 0, nil
	p.wake.Broadcast()
	p.mu.Unlock()
	p.closeDevice.Do(func() { p.device.Close() })
	<-p.done
}
