package rdp

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pdu"
)

func TestRawBitmapBottomUpWithPaddingAndClipping(t *testing.T) {
	c := &Client{logFp: slog.New(slog.DiscardHandler), framebuf: NewFramebuffer(3, 2)}
	var updates [][]byte
	c.OnBitmap(func(update *BitmapUpdate) {
		updates = append(updates, bytes.Clone(update.Data))
	})
	raw := []byte{
		1, 2, 3, 4, 5, 6, 0xee, 0xee,
		7, 8, 9, 10, 11, 12, 0xee, 0xee,
	}
	original := bytes.Clone(raw)
	source := pdu.BitmapData{Width: 2, Height: 2, BitsPerPixel: 24, DestBottom: 1, Data: raw}
	c.processBitmapRects([]pdu.BitmapData{source})
	if len(updates) != 1 || !bytes.Equal(updates[0], []byte{1, 2, 3, 7, 8, 9}) {
		t.Fatalf("cropped output: %v", updates)
	}
	if !bytes.Equal(c.framebuf.Pixels[:4], []byte{3, 2, 1, 255}) ||
		!bytes.Equal(c.framebuf.Pixels[c.framebuf.Stride:c.framebuf.Stride+4], []byte{9, 8, 7, 255}) {
		t.Fatalf("rows out of order: %v", c.framebuf.Pixels)
	}
	if !bytes.Equal(raw, original) {
		t.Fatal("wire payload was changed during cropping")
	}
}
