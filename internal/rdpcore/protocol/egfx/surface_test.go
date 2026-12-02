package egfx

import (
	"bytes"
	"encoding/binary"
	"image"
	"log/slog"
	"testing"
	"time"
)

func TestMultipleSurfaceTargetsKeepOriginalAndClipAtEdge(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	s := &Surface{ID: 1, Width: 4, Height: 2, Data: make([]byte, 4*2*4)}
	for i := range 8 {
		binary.LittleEndian.PutUint32(s.Data[4*i:], uint32(i+1))
	}
	h.surfaces[1] = s
	var updates []image.Rectangle
	h.OnStridedBitmap(func(_ uint16, x, y, w, height int, _ []byte, stride int) {
		if stride != 16 {
			t.Fatalf("stride %d", stride)
		}
		updates = append(updates, image.Rect(x, y, x+w, y+height))
	})
	// Copy [0,0)-(3,1) to [1,0) and [3,1). The first write overlaps the source.
	wire := []byte{1, 0, 1, 0, 0, 0, 0, 0, 3, 0, 1, 0, 2, 0, 1, 0, 0, 0, 3, 0, 1, 0}
	h.handleSurfaceToSurface(wire)
	want := []uint32{1, 1, 2, 3, 5, 6, 7, 1}
	for i, n := range want {
		if got := binary.LittleEndian.Uint32(s.Data[i*4:]); got != n {
			t.Fatalf("pixel %d = %d, want %d", i, got, n)
		}
	}
	if len(updates) != 2 || updates[0] != image.Rect(1, 0, 4, 1) || updates[1] != image.Rect(3, 1, 4, 2) {
		t.Fatalf("updates %v", updates)
	}
}

func TestUncompressedBitmapHasNoDecodeScratch(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	h.handleCreateSurface([]byte{1, 0, 3, 0, 2, 0, PixelFormatXRGB8888})
	p := []byte{1, 0, 0, 0, PixelFormatXRGB8888, 1, 0, 0, 0, 3, 0, 1, 0, 8, 0, 0, 0, 0x14, 0x23, 0x41, 0, 0x42, 0x20, 0x12, 0}
	h.handleWireToSurface1(p)
	if got := h.surfaces[1].Data[4:12]; !bytes.Equal(got, []byte{0x41, 0x23, 0x14, 0xff, 0x12, 0x20, 0x42, 0xff}) || h.codecBuf != nil {
		t.Fatalf("pixels %x, scratch %d", got, len(h.codecBuf))
	}
}

func TestFrameAcknowledgementsKeepFrameOrder(t *testing.T) {
	sent := make(chan []byte, 4)
	h := NewHandler(func(data []byte) error { sent <- bytes.Clone(data); return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	h.negotiatedCapVersion = CapVersion81
	h.handleStartFrame(make([]byte, 8))
	h.handleEndFrame([]byte{3, 0, 0, 0})
	h.negotiatedCapVersion = CapVersion107
	h.handleStartFrame(make([]byte, 8))
	h.handleEndFrame([]byte{4, 0, 0, 0})
	for i, kind := range []uint16{CmdFrameAcknowledge, CmdFrameAcknowledge, CmdQoEFrameAcknowledge} {
		select {
		case p := <-sent:
			if len(p) != 20 || binary.LittleEndian.Uint16(p) != kind {
				t.Fatalf("ack %d: %x", i, p)
			}
			if kind == CmdFrameAcknowledge && (p[12] != byte(3+i) || p[16] != byte(1+i)) {
				t.Fatalf("wrong frame or decoded count: %x", p)
			}
		case <-time.After(time.Second):
			t.Fatal("missing acknowledgement")
		}
	}
}
