package rdp

import (
	"bytes"
	"image"
	"testing"
)

func TestRepeatedBitmapWithStride(t *testing.T) {
	fb := NewFramebuffer(4, 3)
	rows := []byte{1, 2, 3, 255, 2, 2, 3, 255, 0, 0, 0, 0, 3, 2, 3, 255, 4, 2, 3, 255}
	if fb.sameRect32(1, 0, 2, 2, 3, rows) {
		t.Fatal("missed first frame")
	}
	fb.WriteRectBpp(1, 0, 2, 2, 32, 3, rows)
	if !fb.sameRect32(1, 0, 2, 2, 3, rows) {
		t.Fatal("expected identical rows")
	}
	rows[8] = 255 // source padding
	if !fb.sameRect32(1, 0, 2, 2, 3, rows) {
		t.Fatal("compared padding")
	}
	rows[14]++
	if fb.sameRect32(1, 0, 2, 2, 3, rows) || fb.sameRect32(1, 2, 2, 2, 3, rows) {
		t.Fatal("missed damage")
	}
}

func TestClippingAndOverlappingFramebufferCopy(t *testing.T) {
	fb := NewFramebuffer(3, 3)
	fb.WriteRectTopDown(-1, -1, 2, 2, []byte{
		1, 0, 0, 255, 2, 0, 0, 255,
		3, 0, 0, 255, 4, 0, 0, 255,
	})
	if got := fb.scanline(0, 0, 1); !bytes.Equal(got, []byte{4, 0, 0, 255}) {
		t.Fatalf("top-left clipping sampled the wrong pixel: %v", got)
	}
	fb.WriteRectTopDown(0, 1, 1, 1, []byte{9, 0, 0, 255})
	rect := fb.copyRect(0, 1, 0, 0, 1, 2)
	if rect != image.Rect(0, 1, 1, 3) || fb.scanline(0, 1, 1)[0] != 4 || fb.scanline(0, 2, 1)[0] != 9 {
		t.Fatalf("overlapping copy did not preserve the source: %v, %v", rect, fb.Pixels)
	}
	rect = fb.copyRect(1, 0, -1, 0, 2, 1)
	if rect != image.Rect(2, 0, 3, 1) || fb.scanline(2, 0, 1)[0] != 4 || fb.scanline(1, 0, 1)[0] != 0 {
		t.Fatalf("source clipping moved the destination incorrectly: %v, %v", rect, fb.Pixels)
	}
}
