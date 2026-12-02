//go:build darwin && !ios

package audio

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Core Audio's AudioStreamBasicDescription and the leading fields of
// AudioQueueBuffer. The actual buffers and sample memory belong to AudioQueue.
type streamDescription struct {
	Rate                                                                           float64
	Format, Flags, PacketBytes, PacketFrames, FrameBytes, Channels, Bits, Reserved uint32
}
type queueBuffer struct {
	Capacity uint32
	Samples  unsafe.Pointer
	Used     uint32
}
type queueAPI struct {
	create   func(*streamDescription, uintptr, uintptr, uintptr, uintptr, uint32, *uintptr) int32
	allocate func(uintptr, uint32, **queueBuffer) int32
	enqueue  func(uintptr, *queueBuffer, uint32, uintptr) int32
	start    func(uintptr, uintptr) int32
	dispose  func(uintptr, bool) int32
	callback uintptr
}
type queueDevice struct {
	api       *queueAPI
	queue, id uintptr
	available chan *queueBuffer
	started   bool
}

var devices sync.Map
var nextDevice atomic.Uintptr
var loadQueue = sync.OnceValues(func() (*queueAPI, error) {
	h, e := purego.Dlopen("/System/Library/Frameworks/AudioToolbox.framework/AudioToolbox", purego.RTLD_LAZY)
	if e != nil {
		return nil, e
	}
	api := new(queueAPI)
	purego.RegisterLibFunc(&api.create, h, "AudioQueueNewOutput")
	purego.RegisterLibFunc(&api.allocate, h, "AudioQueueAllocateBuffer")
	purego.RegisterLibFunc(&api.enqueue, h, "AudioQueueEnqueueBuffer")
	purego.RegisterLibFunc(&api.start, h, "AudioQueueStart")
	purego.RegisterLibFunc(&api.dispose, h, "AudioQueueDispose")
	api.callback = purego.NewCallback(func(id, queue uintptr, b *queueBuffer) uintptr {
		if item, ok := devices.Load(id); ok {
			dev := item.(*queueDevice)
			select {
			case dev.available <- b:
			default:
			}
		}
		return 0
	})
	return api, nil
})

func platformDevice(f Format) (device, error) {
	api, e := loadQueue()
	if e != nil {
		return nil, e
	}
	frame := uint32(f.Channels * 2)
	desc := streamDescription{Rate: float64(f.SampleRate), Format: 0x6c70636d, Flags: 12, PacketBytes: frame, PacketFrames: 1, FrameBytes: frame, Channels: uint32(f.Channels), Bits: 16}
	d := &queueDevice{api: api, id: nextDevice.Add(1), available: make(chan *queueBuffer, 3)}
	if e := api.create(&desc, api.callback, d.id, 0, 0, 0, &d.queue); e != 0 {
		return nil, fmt.Errorf("AudioQueueNewOutput: %d", e)
	}
	devices.Store(d.id, d)
	for range cap(d.available) {
		var b *queueBuffer
		if e := api.allocate(d.queue, uint32(f.SampleRate/50)*frame, &b); e != 0 {
			d.close()
			return nil, fmt.Errorf("AudioQueueAllocateBuffer: %d", e)
		}
		d.available <- b
	}
	return d, nil
}
func (d *queueDevice) write(p []byte, stop <-chan struct{}) (int, error) {
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	var b *queueBuffer
	select {
	case <-stop:
		return 0, ErrClosed
	case <-timer.C:
		return 0, errors.New("AudioQueue device timed out")
	case b = <-d.available:
	}
	n := copy(unsafe.Slice((*byte)(b.Samples), int(b.Capacity)), p)
	b.Used = uint32(n)
	if e := d.api.enqueue(d.queue, b, 0, 0); e != 0 {
		return 0, fmt.Errorf("AudioQueueEnqueueBuffer: %d", e)
	}
	if !d.started {
		if e := d.api.start(d.queue, 0); e != 0 {
			return 0, fmt.Errorf("AudioQueueStart: %d", e)
		}
		d.started = true
	}
	return n, nil
}
func (d *queueDevice) close() { d.api.dispose(d.queue, true); devices.Delete(d.id) }
