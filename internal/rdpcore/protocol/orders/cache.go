package orders

import "encoding/binary"

const (
	numGlyphCaches = 10
	glyphSlots     = 254
	fragmentSize   = 256
)

// CachedGlyph stores byte-aligned rows of monochrome glyph pixels.
type CachedGlyph struct {
	X, Y   int16
	CX, CY uint16
	Data   []byte
}

type GlyphCache struct {
	glyphs    [numGlyphCaches][]CachedGlyph
	fragments [256][]byte
}

func (g *GlyphCache) Set(cacheID, index uint8, glyph *CachedGlyph) {
	if cacheID >= numGlyphCaches || index >= glyphSlots {
		return
	}
	n := glyphBytes(glyph.CX, glyph.CY)
	// The largest advertised glyph cell is 2048 bytes.
	if n > 2048 || n > len(glyph.Data) {
		return
	}
	cache := g.glyphs[cacheID]
	if cache == nil {
		cache = make([]CachedGlyph, glyphSlots)
		g.glyphs[cacheID] = cache
	}
	old := &cache[index]
	contents := append(old.Data[:0], glyph.Data[:n]...)
	if contents == nil {
		contents = []byte{} // a valid empty glyph, such as a space
	}
	*old = CachedGlyph{X: glyph.X, Y: glyph.Y, CX: glyph.CX, CY: glyph.CY, Data: contents}
}

func (g *GlyphCache) Get(cacheID, index uint8) *CachedGlyph {
	if cacheID >= numGlyphCaches || int(index) >= len(g.glyphs[cacheID]) {
		return nil
	}
	glyph := &g.glyphs[cacheID][index]
	if glyph.Data == nil {
		return nil
	}
	return glyph
}

func (g *GlyphCache) SetFragment(index uint8, data []byte) {
	g.fragments[index] = append(g.fragments[index][:0], data[:min(len(data), fragmentSize)]...)
}

func (g *GlyphCache) GetFragment(index uint8) []byte { return g.fragments[index] }

func glyphBytes(w, h uint16) int {
	return ((int(w) + 7) / 8) * int(h)
}

// DecodeCacheGlyph reads a Revision 1 Cache Glyph order (MS-RDPEGDI).
func DecodeCacheGlyph(cache *GlyphCache, wire []byte) {
	if len(wire) < 2 || wire[0] >= numGlyphCaches {
		return
	}
	cacheID, count := wire[0], int(wire[1])
	wire = wire[2:]
	u16 := binary.LittleEndian.Uint16
	for range count {
		if len(wire) < 10 {
			return
		}
		id := u16(wire)
		glyph := CachedGlyph{X: int16(u16(wire[2:])), Y: int16(u16(wire[4:])), CX: u16(wire[6:]), CY: u16(wire[8:])}
		wire = wire[10:]
		size := glyphBytes(glyph.CX, glyph.CY)
		padded := (size + 3) &^ 3
		if padded > len(wire) {
			return
		}
		if id < glyphSlots {
			glyph.Data = wire[:size:size]
			cache.Set(cacheID, uint8(id), &glyph)
		}
		wire = wire[padded:]
	}
}

// DecodeInlineGlyph reads the compact Revision 2 glyph carried by FastGlyph.
// The cache index is passed separately by the enclosing order.
func DecodeInlineGlyph(wire []byte) (CachedGlyph, bool) {
	var fields [4]int
	for i := range fields {
		if len(wire) == 0 {
			return CachedGlyph{}, false
		}
		first := wire[0]
		wire = wire[1:]
		signed := i < 2
		mask := byte(0x7f)
		if signed {
			mask = 0x3f
		}
		value := int(first & mask)
		if first&0x80 != 0 {
			if len(wire) == 0 {
				return CachedGlyph{}, false
			}
			value = (value << 8) | int(wire[0])
			wire = wire[1:]
		}
		if signed && first&0x40 != 0 {
			value = -value
		}
		fields[i] = value
	}
	g := CachedGlyph{X: int16(fields[0]), Y: int16(fields[1]), CX: uint16(fields[2]), CY: uint16(fields[3])}
	n := glyphBytes(g.CX, g.CY)
	if n > 2048 || (n+3)&^3 > len(wire) {
		return CachedGlyph{}, false
	}
	g.Data = wire[:n]
	return g, true
}
