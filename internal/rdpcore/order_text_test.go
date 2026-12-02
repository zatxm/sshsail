package rdp

import (
	"encoding/binary"
	"image"
	"testing"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
)

func TestGlyphOrdersDrawMaskIntoClippedFramebuffer(t *testing.T) {
	c := &Client{framebuf: NewFramebuffer(32, 20), serverBpp: 32}
	c.glyphCache.Set(0, 1, &orders.CachedGlyph{X: -2, Y: -1, CX: 11, CY: 2, Data: []byte{0x9f, 0xe0, 0x9f, 0xe0}})
	var damage image.Rectangle
	c.OnDamage(func(x, y, w, h int) { damage = image.Rect(x, y, x+w, y+h) })
	s := orders.DecoderState{}
	s.Bounds.Left, s.Bounds.Top, s.Bounds.Right, s.Bounds.Bottom = 4, 2, 10, 3
	s.GlyphIndex = orders.GlyphIndexState{
		UlCharInc: 12, FOpRedundant: 1, BackColor: 0x332211, X: 4, Y: 3,
		BkRight: 32, BkBottom: 20, VarBytes: [256]byte{1, 1}, VarLen: 2,
	}
	c.executeOrder(&s, &orders.Order{Type: orders.OrderGlyphIndex, HasBounds: true})
	if want := image.Rect(4, 2, 11, 4); damage != want {
		t.Fatalf("damage %v, want %v", damage, want)
	}
	for y := range 20 {
		for x := range 32 {
			want := uint32(0xff000000)
			if y >= 2 && y < 4 && x >= 5 && x <= 10 {
				want = 0xff332211
			}
			if got := binary.LittleEndian.Uint32(c.framebuf.scanline(x, y, 1)); got != want {
				t.Fatalf("pixel (%d,%d) = %08x, want %08x", x, y, got, want)
			}
		}
	}
	if c.scrBltBuf != nil {
		t.Fatal("coordinate callback allocated a copy of the pixels")
	}
}

func TestFastGlyphCachesInlineMaskAndPaintsCompactOpaqueRect(t *testing.T) {
	c := &Client{framebuf: NewFramebuffer(16, 12), serverBpp: 32}
	s := &orders.DecoderState{FastGlyph: orders.FastIndexState{
		X: -32768, Y: -32768, BkLeft: 3, BkTop: 2, BkRight: 8, BkBottom: 6,
		OpTop: 0xf, OpBottom: -32768, BackColor: 0x112244, ForeColor: 0x336699,
		VarBytes: [256]byte{5, 1, 1, 3, 2, 0xa0, 0x40, 0, 0, 0, 0}, VarLen: 11,
	}}
	o := &orders.Order{Type: orders.OrderFastGlyph}
	c.executeOrder(s, o)
	if g := c.glyphCache.Get(0, 5); g == nil || g.X != 1 || g.CX != 3 || len(g.Data) != 2 {
		t.Fatalf("inline glyph was not cached: %+v", g)
	}
	if got := binary.LittleEndian.Uint32(c.framebuf.scanline(4, 3, 1)); got != 0xff112244 {
		t.Fatalf("glyph pixel %08x", got)
	}
	if got := binary.LittleEndian.Uint32(c.framebuf.scanline(5, 3, 1)); got != 0xff336699 {
		t.Fatalf("opaque pixel %08x", got)
	}
	s.FastGlyph.VarLen, s.FastGlyph.BackColor = 1, 0x665533
	c.executeOrder(s, o)
	if got := binary.LittleEndian.Uint32(c.framebuf.scanline(5, 4, 1)); got != 0xff665533 {
		t.Fatalf("cached glyph pixel %08x", got)
	}
}

func TestGlyphFragmentsAndVariableVerticalOffsets(t *testing.T) {
	c := &Client{framebuf: NewFramebuffer(32, 192), serverBpp: 32}
	c.glyphCache.Set(0, 1, &orders.CachedGlyph{CX: 1, CY: 1, Data: []byte{0x80}})
	s := &orders.DecoderState{GlyphIndex: orders.GlyphIndexState{
		X: 7, Y: 186, FlAccel: glyphVertical | glyphReverse, BkRight: 32, BkBottom: 192,
		BackColor: 0xffffff, VarBytes: [256]byte{1, 0, 1, 3, 0xff, 2, 4, 0xfe, 2, 0x80, 130, 0}, VarLen: 12,
	}}
	c.executeOrder(s, &orders.Order{Type: orders.OrderGlyphIndex})
	for y := range 192 {
		want := uint32(0xff000000)
		switch y {
		case 186, 183, 53, 50:
			want = 0xffffffff
		}
		if got := binary.LittleEndian.Uint32(c.framebuf.scanline(7, y, 1)); got != want {
			t.Fatalf("pixel %d = %08x, want %08x", y, got, want)
		}
	}
}
