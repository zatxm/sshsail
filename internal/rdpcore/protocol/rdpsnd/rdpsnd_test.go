package rdpsnd

import (
	"bytes"
	"encoding/binary"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

type testDevice struct {
	started, written chan []byte
	release          chan struct{}
	closed           chan struct{}
	closes           atomic.Int32
}

func newTestDevice() *testDevice {
	return &testDevice{started: make(chan []byte, 8), written: make(chan []byte, 8),
		release: make(chan struct{}, 8), closed: make(chan struct{})}
}

func (d *testDevice) Write(data []byte) (int, error) {
	d.started <- bytes.Clone(data)
	select {
	case <-d.closed:
		return 0, io.ErrClosedPipe
	case <-d.release:
	}
	d.written <- bytes.Clone(data)
	return len(data), nil
}

func (d *testDevice) Close() error {
	if d.closes.Add(1) == 1 {
		close(d.closed)
	}
	return nil
}

func fixturePDU(kind byte, body []byte) []byte {
	return append(binary.LittleEndian.AppendUint16([]byte{kind, 0}, uint16(len(body))), body...)
}

func fixtureFormats(version uint16) []byte {
	body := make([]byte, 20+18*3)
	put := binary.LittleEndian.PutUint16
	put(body[14:], 3)
	put(body[17:], version)
	for i, f := range [...]struct {
		kind, channels uint16
		rate           uint32
	}{
		{6, 2, 48000}, {1, 1, 44100}, {1, 2, 48000},
	} {
		entry := body[20+18*i:]
		put(entry, f.kind)
		put(entry[2:], f.channels)
		binary.LittleEndian.PutUint32(entry[4:], f.rate)
		put(entry[14:], 16)
	}
	return fixturePDU(7, body)
}

func packetFrom(t *testing.T, stream <-chan []byte) []byte {
	t.Helper()
	select {
	case packet := <-stream:
		return packet
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for audio fixture packet")
		return nil
	}
}

func TestPlaybackReassemblesWaveFormatsAndConfirmsOnce(t *testing.T) {
	for _, version := range []uint16{5, 8} {
		device := newTestDevice()
		sent := make(chan []byte, 8)
		h := NewHandler(func(packet []byte) error { sent <- bytes.Clone(packet); return nil },
			func(rate uint32, channels uint16) (io.WriteCloser, error) {
				if rate != 48000 || channels != 2 {
					t.Fatalf("chose %d-Hz %d-channel audio", rate, channels)
				}
				return device, nil
			}, nil)
		h.ProcessPDU(fixtureFormats(version))
		formats := packetFrom(t, sent)
		if len(formats) != 42 || formats[0] != 7 || binary.LittleEndian.Uint16(formats[18:]) != 1 ||
			binary.LittleEndian.Uint16(formats[21:]) != version {
			t.Fatalf("client formats: %x", formats)
		}
		if version == 8 && !bytes.Equal(packetFrom(t, sent), []byte{12, 0, 4, 0, 2, 0, 0, 0}) {
			t.Fatal("expected high-quality mode")
		}
		h.ProcessPDU([]byte{6, 0, 4, 0, 0x12, 0x34, 0x20, 0})
		if got := packetFrom(t, sent); !bytes.Equal(got, []byte{6, 0, 4, 0, 0x12, 0x34, 0x20, 0}) {
			t.Fatalf("training response %x", got)
		}
		samples := []byte{1, 2, 3, 4, 5, 6, 7, 8}
		if version == 5 {
			h.ProcessPDU([]byte{2, 0, 16, 0, 0x48, 0x00, 0, 0, 9, 0, 0, 0, 1, 2, 3, 4})
			h.ProcessPDU([]byte{0, 0, 0, 0, 5, 6, 7, 8})
		} else {
			body := append([]byte{0x48, 0x00, 0, 0, 9, 0, 0, 0, 0, 0, 0, 0}, samples...)
			h.ProcessPDU(fixturePDU(13, body))
		}
		if got := packetFrom(t, device.started); !bytes.Equal(got, samples) {
			t.Fatalf("PCM was changed: %x", got)
		}
		select {
		case confirm := <-sent:
			t.Fatalf("confirmed a blocked output early: %x", confirm)
		default:
		}
		device.release <- struct{}{}
		packetFrom(t, device.written)
		confirm := packetFrom(t, sent)
		if len(confirm) != 8 || confirm[0] != 5 || confirm[6] != 9 {
			t.Fatalf("audio confirmation %x", confirm)
		}
		h.Reset()
		h.Close()
		if device.closes.Load() != 1 || len(sent) != 0 {
			t.Fatal("duplicate acknowledgement or device close")
		}
	}
}

func TestPlaybackDropsOldestWhileDeviceIsBlocked(t *testing.T) {
	device := newTestDevice()
	done := make(chan sample, 3)
	p := newPlayback(device, pcm{rate: 8000, channels: 1}, func(v sample) { done <- v }, NewHandler(nil, nil, nil).log)
	t.Cleanup(p.stop)
	submit := func(id byte, size int) {
		if !p.queue(sample{data: bytes.Repeat([]byte{id}, size), block: id}) {
			t.Fatal("rejected a valid sample")
		}
	}
	submit(1, 8)
	packetFrom(t, device.started)
	// 500 ms at 8 kHz mono 16-bit admits 8000 bytes. Keep the newer wave.
	submit(2, 6000)
	submit(3, 6000)
	select {
	case v := <-done:
		if v.block != 2 {
			t.Fatalf("dropped block %d", v.block)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("discarded audio was not acknowledged")
	}
	device.release <- struct{}{}
	packetFrom(t, device.written)
	v := packetFrom(t, device.started)
	if len(v) != 6000 || v[0] != 3 {
		t.Fatal("played stale queued audio")
	}
	p.stop()
	if device.closes.Load() != 1 {
		t.Fatal("blocked player did not close exactly once")
	}
}
