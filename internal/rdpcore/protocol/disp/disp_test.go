package disp

import (
	"encoding/binary"
	"testing"
)

func TestDisplayLayoutRespectsCapabilities(t *testing.T) {
	var latest []byte
	control := NewHandler(func(p []byte) error { latest = p; return nil }, nil)
	caps := make([]byte, 0, 20)
	for _, v := range []uint32{5, 20, 2, 1920, 1080} {
		caps = binary.LittleEndian.AppendUint32(caps, v)
	}
	callbacks := 0
	control.OnReady(func() {
		callbacks++
		if err := control.ResizeWithDPI(1281, 720, 125, 140); err != nil {
			t.Fatalf("resize from ready callback: %v", err)
		}
	})
	control.ProcessPDU(caps[:16])
	if callbacks != 0 || control.Ready() {
		t.Fatal("truncated CAPS opened the channel")
	}
	control.ProcessPDU(caps)
	control.ProcessPDU(caps)
	if callbacks != 1 || control.Caps().MaxMonitorAreaSize != 4147200 || len(latest) != 56 {
		t.Fatalf("caps/callback/layout: %v/%d/%x", control.Caps(), callbacks, latest)
	}
	for offset, want := range map[int]uint32{0: 2, 4: 56, 8: 40, 12: 1, 28: 1280, 32: 720, 48: 125, 52: 140} {
		if got := binary.LittleEndian.Uint32(latest[offset:]); got != want {
			t.Fatalf("layout field at %d: %d, want %d", offset, got, want)
		}
	}
	if err := control.Resize(3840, 2160); err == nil {
		t.Fatal("oversized layout crossed the server's pixel limit")
	}
	proposal := []MonitorLayout{{Flags: MonitorLayoutPrimary, Width: 1001, Height: 640}}
	if err := control.ResizeMulti(proposal); err != nil || proposal[0].Width != 1001 || proposal[0].PhysicalHeight != 0 {
		t.Fatalf("sending a layout changed its caller: %+v, %v", proposal[0], err)
	}
}
