package rdp

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pdu"
)

func TestRepeatedPlanarTileAfterOverlappingWrite(t *testing.T) {
	c := &Client{logFp: slog.New(slog.DiscardHandler), framebuf: NewFramebuffer(3, 1)}
	count := 0
	c.OnBitmap(func(update *BitmapUpdate) { count++ })
	// Three pixels per plane with a two-pixel destination.
	rect := pdu.BitmapData{Width: 3, Height: 1, DestRight: 1, BitsPerPixel: 32, Flags: pdu.BitmapCompression, Data: []byte{0x30, 0x30, 1, 2, 3, 0x30, 4, 5, 6, 0x30, 7, 8, 9}}
	apply := func() { c.processBitmapRects([]pdu.BitmapData{rect}) }
	apply()
	apply()
	apply()
	if count != 1 {
		t.Fatalf("unchanged tile caused %d notifications", count)
	}
	if c.bitmapTiles.find(3, 1, rect.Data) == nil {
		t.Fatal("missing cached tile")
	}
	c.framebuf.WriteRect(1, 0, 1, 1, []byte{0, 0, 0, 255})
	apply()
	want := []byte{1, 4, 7, 255, 2, 5, 8, 255, 0, 0, 0, 255}
	if count != 2 || !bytes.Equal(c.framebuf.Pixels, want) {
		t.Fatalf("overlap: callbacks %d, pixels %v", count, c.framebuf.Pixels)
	}
	rect.Data[2] = 77
	apply()
	if c.framebuf.Pixels[0] != 77 {
		t.Fatal("changed compressed input skipped")
	}
}
