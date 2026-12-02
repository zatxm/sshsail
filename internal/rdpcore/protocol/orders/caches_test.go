package orders

import "testing"

func TestGlyphCacheKeepsIndicesAndFullFragments(t *testing.T) {
	cache := new(GlyphCache)
	data := []byte{2, 2,
		5, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0x11, 0, 0, 0,
		5, 0, 0, 0, 0, 0, 7, 0, 1, 0, 0x75, 0, 0, 0,
	}
	DecodeCacheGlyph(cache, data)
	data[len(data)-4] = 0xff
	if got := cache.Get(2, 5); got == nil || got.CX != 7 || got.Data[0] != 0x75 {
		t.Fatalf("glyph data or ownership lost: %+v", got)
	}
	DecodeCacheGlyph(cache, []byte{2, 1, 5, 1, 0, 0, 0, 0, 1, 0, 1, 0, 2, 0, 0, 0})
	if got := cache.Get(2, 5); got.Data[0] != 0x75 {
		t.Fatal("an out-of-range cache index overwrote another glyph")
	}
	cache.SetFragment(9, make([]byte, 256))
	if len(cache.GetFragment(9)) != 256 || cache.glyphs[0] != nil {
		t.Fatal("wrong fragment length or an unused glyph cache is allocated")
	}
}

func TestDesktopSaveClipsBottomUpRows(t *testing.T) {
	var cache DesktopSaveCache
	fb := []byte{0, 0, 19, 255, 0, 0, 20, 255, 0, 0, 11, 255, 0, 0, 12, 255}
	cache.Save(7, -1, 0, 1, 1, fb, 2, 2)
	if got := len(cache.pixels); got != (7+3*2)*4 {
		t.Fatalf("unused pixels allocated: %d", got)
	}
	clear(fb)
	if x, y, w, h := cache.Restore(7, -1, 0, 1, 1, fb, 2, 2); x != 0 || y != 0 || w != 2 || h != 2 ||
		fb[2] != 19 || fb[6] != 20 || fb[10] != 11 || fb[14] != 12 {
		t.Fatalf("bad restore [%d,%d %dx%d]: %x", x, y, w, h, fb)
	}
	if _, _, w, h := cache.Restore(0xffffffff, 0, 0, 1, 1, fb, 2, 2); w != 0 || h != 0 {
		t.Fatal("out-of-range save position was read")
	}
}

func TestBrushCacheUsesPaletteAndPreservesValidEntry(t *testing.T) {
	var cache BrushCache
	var palette [256][3]byte
	palette[17] = [3]byte{13, 37, 59}
	palette[42] = [3]byte{71, 93, 115}
	palette[55] = [3]byte{6, 3, 1}
	palette[91] = [3]byte{2, 4, 8}
	wire := []byte{5, 3, 8, 8, 0, 20, 0x1b}
	wire = append(wire, make([]byte, 15)...)
	wire = append(wire, 17, 42, 55, 91)
	DecodeCacheBrush(&cache, wire, 8, &palette)
	cached := cache.Get(5)
	if cached == nil || [4]byte(cached.Data[:4]) != [4]byte{13, 37, 59, 255} ||
		[4]byte(cached.Data[4:8]) != [4]byte{71, 93, 115, 255} ||
		[4]byte(cached.Data[12:16]) != [4]byte{2, 4, 8, 255} {
		t.Fatalf("bad palette brush: %+v", cached)
	}
	DecodeCacheBrush(&cache, []byte{5, 1, 8, 8, 0, 8, 1, 2, 3}, 8, &palette)
	if cache.Get(5) != cached || cached.Mono {
		t.Fatal("truncated brush replaced valid data")
	}
	cache.Reset()
	if cache.Get(5) != nil {
		t.Fatal("reset did not release the cache entry")
	}
}
