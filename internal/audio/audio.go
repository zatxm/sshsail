// Package audio delivers signed 16-bit interleaved PCM from RDPSND to the OS.
package audio

import (
	"errors"
	"fmt"
	"sync"
)

var (
	ErrClosed      = errors.New("PCM stream closed")
	ErrFormat      = errors.New("invalid PCM format")
	ErrFrame       = errors.New("incomplete PCM frame")
	ErrUnsupported = errors.New("PCM playback unavailable")
)

type Format struct{ SampleRate, Channels int }

type device interface {
	write([]byte, <-chan struct{}) (int, error)
	close()
}

// RDPSND already owns a bounded playback queue and its worker. Write applies
// device backpressure directly, so idle streams need no additional goroutine.
type Output struct {
	format  Format
	device  device
	stop    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	failure error
}

func Open(f Format) (*Output, error) {
	if f.SampleRate < 8000 || f.SampleRate > 192000 || (f.Channels != 1 && f.Channels != 2) {
		return nil, ErrFormat
	}
	d, err := platformDevice(f)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnsupported, err)
	}
	return &Output{format: f, device: d, stop: make(chan struct{})}, nil
}
func (o *Output) Format() Format { return o.format }
func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	select {
	case <-o.stop:
		return 0, ErrClosed
	default:
	}
	frame := 2 * o.format.Channels
	if len(p)%frame != 0 {
		return 0, ErrFrame
	}
	if o.failure != nil {
		return 0, o.failure
	}
	part := max(1, o.format.SampleRate/50) * frame
	total := 0
	for total < len(p) {
		select {
		case <-o.stop:
			return total, ErrClosed
		default:
		}
		chunk := p[total:min(len(p), total+part)]
		n, err := o.device.write(chunk, o.stop)
		if err != nil {
			o.failure = err
			return total + n, err
		}
		if n <= 0 || n > len(chunk) || n%frame != 0 {
			o.failure = errors.New("invalid audio device write count")
			return total, o.failure
		}
		total += n
	}
	return total, nil
}
func (o *Output) Close() error {
	o.once.Do(func() { close(o.stop); o.mu.Lock(); defer o.mu.Unlock(); o.device.close() })
	return nil
}
