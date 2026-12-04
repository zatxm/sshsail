package desktop

import (
	"image"
	"testing"
)

type capturedFrame struct {
	*image.RGBA
	changes []image.Rectangle
}

func (c *capturedFrame) Resize(w, h int) { c.RGBA = image.NewRGBA(image.Rect(0, 0, w, h)) }
func (c *capturedFrame) Update(x, y, w, h int, b []byte, pitch int) {
	c.changes = append(c.changes, image.Rect(x, y, x+w, y+h))
	for row := range h {
		copy(c.Pix[c.PixOffset(x, y+row):], b[pitch*row:][:4*w])
	}
}

func TestFirstPixelsAndPartialPresentation(t *testing.T) {
	f := NewFrame(nil)
	var screen capturedFrame
	f.Resize(3, 3)
	if f.Present(&screen) {
		t.Fatal("display appeared before first update")
	}
	f.Fill(0, 0, 3, 3, 13, 0, 0)
	if !f.Present(&screen) {
		t.Fatal("missing first frame")
	}
	// Three pixels occupy 12 bytes but the wire rows start 16 bytes apart. The
	// first column of each row falls outside the desktop.
	f.Update(-1, 1, 3, 2, []byte{1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 4, 0, 0, 0, 5, 0, 0, 0, 6, 0, 0, 0}, 16)
	if !f.Present(&screen) || screen.changes[1] != image.Rect(0, 1, 2, 3) {
		t.Fatal(screen.changes)
	}
	f.Copy(0, 0, 3, 2, 0, 1)
	f.Present(&screen)
	for i, want := range []byte{2, 3, 13, 5, 6, 13, 5, 6, 13} {
		if got := screen.Pix[4*i]; got != want {
			t.Errorf("pixel %d = %d, want %d", i, got, want)
		}
	}
	if f.Present(&screen) {
		t.Fatal("idle frame repainted")
	}
	f.Resize(0, 0)
	if !f.Present(&screen) || !screen.Bounds().Empty() {
		t.Fatal("empty display retained the old image")
	}
	f.Resize(3, 3)
	f.Fill(0, 0, 3, 3, 13, 0, 0)
	f.Release()
	if w, h := f.Size(); w != 0 || h != 0 || f.pixels != nil || f.Present(&screen) {
		t.Fatal("release kept a framebuffer or queued damage")
	}
}
