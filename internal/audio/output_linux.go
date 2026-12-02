//go:build linux && !android && (amd64 || arm64)

package audio

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// snd_pcm_set_params requests interleaved little-endian PCM and permits the
// default ALSA device to convert to its native sample rate.
type pcmOutput struct {
	library, stream uintptr
	frameBytes      int
	openPCM         func(*uintptr, string, int32, int32) int32
	configure       func(uintptr, int32, int32, uint32, uint32, int32, uint32) int32
	sendFrames      func(uintptr, *byte, uintptr) int
	waitReady       func(uintptr, int32) int32
	prepare         func(uintptr) int32
	drop, closePCM  func(uintptr) int32
}

func platformDevice(f Format) (device, error) {
	lib, err := purego.Dlopen("libasound.so.2", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, err
	}
	p := &pcmOutput{library: lib, frameBytes: 2 * f.Channels}
	for name, binding := range map[string]any{
		"snd_pcm_open": &p.openPCM, "snd_pcm_set_params": &p.configure,
		"snd_pcm_writei": &p.sendFrames, "snd_pcm_wait": &p.waitReady,
		"snd_pcm_prepare": &p.prepare, "snd_pcm_drop": &p.drop, "snd_pcm_close": &p.closePCM,
	} {
		sym, err := purego.Dlsym(lib, name)
		if err != nil {
			_ = purego.Dlclose(lib)
			return nil, err
		}
		purego.RegisterFunc(binding, sym)
	}
	const playback, nonblock, signed16LE, interleaved = 0, 1, 2, 3
	if rc := p.openPCM(&p.stream, "default", playback, nonblock); rc < 0 {
		_ = purego.Dlclose(lib)
		return nil, fmt.Errorf("snd_pcm_open: %w", syscall.Errno(-rc))
	}
	if rc := p.configure(p.stream, signed16LE, interleaved, uint32(f.Channels), uint32(f.SampleRate), 1, 60000); rc < 0 {
		p.close()
		return nil, fmt.Errorf("snd_pcm_set_params: %w", syscall.Errno(-rc))
	}
	return p, nil
}
func (p *pcmOutput) write(data []byte, stop <-chan struct{}) (int, error) {
	start := time.Now()
	for {
		select {
		case <-stop:
			return 0, ErrClosed
		default:
		}
		n := p.sendFrames(p.stream, unsafe.SliceData(data), uintptr(len(data)/p.frameBytes))
		if n > 0 {
			return n * p.frameBytes, nil
		}
		if time.Since(start) > 2*time.Second {
			return 0, errors.New("ALSA device timed out")
		}
		if n == 0 || n == -int(syscall.EAGAIN) {
			n = int(p.waitReady(p.stream, 40))
			if n >= 0 {
				continue
			}
		}
		switch syscall.Errno(-n) {
		case syscall.EINTR:
			continue
		case syscall.EPIPE, syscall.ESTRPIPE:
			if rc := p.prepare(p.stream); rc >= 0 {
				continue
			} else {
				return 0, syscall.Errno(-rc)
			}
		default:
			return 0, syscall.Errno(-n)
		}
	}
}
func (p *pcmOutput) close() {
	p.drop(p.stream)
	p.closePCM(p.stream)
	_ = purego.Dlclose(p.library)
}
