package audio

import (
	"errors"
	"fmt"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var waveDLL = windows.NewLazySystemDLL("winmm.dll")
var (
	waveOpen      = waveDLL.NewProc("waveOutOpen")
	wavePrepare   = waveDLL.NewProc("waveOutPrepareHeader")
	waveWrite     = waveDLL.NewProc("waveOutWrite")
	waveReset     = waveDLL.NewProc("waveOutReset")
	waveUnprepare = waveDLL.NewProc("waveOutUnprepareHeader")
	waveClose     = waveDLL.NewProc("waveOutClose")
)

type pcmFormat struct {
	tag, channels          uint16
	rate, bytesPerSecond   uint32
	alignment, bits, extra uint16
}
type waveHeader struct {
	data             *byte
	length, recorded uint32
	user             uintptr
	flags, loops     uint32
	next, reserved   uintptr
}
type waveBlock struct {
	header  waveHeader
	samples []byte
	pin     runtime.Pinner
	queued  bool
}
type waveDevice struct {
	out            uintptr
	event          windows.Handle
	blocks         [3]waveBlock
	prepared, next int
}

func waveCall(fn *windows.LazyProc, args ...uintptr) error {
	result, _, _ := fn.Call(args...)
	if result != 0 {
		return fmt.Errorf("%s: multimedia error %d", fn.Name, result)
	}
	return nil
}
func platformDevice(f Format) (device, error) {
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return nil, err
	}
	d := &waveDevice{event: event}
	size := 2 * f.Channels
	format := pcmFormat{tag: 1, channels: uint16(f.Channels), rate: uint32(f.SampleRate), bytesPerSecond: uint32(f.SampleRate * size), alignment: uint16(size), bits: 16}
	const mapper, callbackEvent = 0xffffffff, 0x50000
	err = waveCall(waveOpen, uintptr(unsafe.Pointer(&d.out)), mapper, uintptr(unsafe.Pointer(&format)), uintptr(event), 0, callbackEvent)
	runtime.KeepAlive(&format)
	if err != nil {
		_ = windows.CloseHandle(event)
		return nil, err
	}
	for i := range d.blocks {
		b := &d.blocks[i]
		b.samples = make([]byte, (f.SampleRate/50)*size)
		b.header.data = unsafe.SliceData(b.samples)
		b.pin.Pin(b.header.data)
		b.pin.Pin(&b.header)
		b.header.length = uint32(len(b.samples))
		if err := waveCall(wavePrepare, d.out, uintptr(unsafe.Pointer(&b.header)), unsafe.Sizeof(b.header)); err != nil {
			b.pin.Unpin()
			d.close()
			return nil, err
		}
		d.prepared++
	}
	return d, nil
}
func (d *waveDevice) write(p []byte, stop <-chan struct{}) (int, error) {
	b := &d.blocks[d.next]
	deadline := time.Now().Add(2 * time.Second)
	const done = 1 // WHDR_DONE
	for b.queued && atomic.LoadUint32(&b.header.flags)&done == 0 {
		select {
		case <-stop:
			return 0, ErrClosed
		default:
		}
		if time.Now().After(deadline) {
			return 0, errors.New("waveOut device timed out")
		}
		if _, err := windows.WaitForSingleObject(d.event, 40); err != nil {
			return 0, err
		}
	}
	n := copy(b.samples, p)
	b.header.length = uint32(n)
	if err := waveCall(waveWrite, d.out, uintptr(unsafe.Pointer(&b.header)), unsafe.Sizeof(b.header)); err != nil {
		return 0, err
	}
	b.queued = true
	d.next = (d.next + 1) % len(d.blocks)
	return n, nil
}
func (d *waveDevice) close() {
	_ = waveCall(waveReset, d.out)
	for i := range d.prepared {
		b := &d.blocks[i]
		// Even if a driver declines reset, its WAVEHDR and samples must
		// stay pinned until it actually releases that block.
		for {
			const stillPlaying = 33
			rc, _, _ := waveUnprepare.Call(d.out, uintptr(unsafe.Pointer(&b.header)), unsafe.Sizeof(b.header))
			if rc != stillPlaying {
				break
			}
			_, _ = windows.WaitForSingleObject(d.event, 40)
		}
		b.pin.Unpin()
	}
	_ = waveCall(waveClose, d.out)
	_ = windows.CloseHandle(d.event)
}
