package app

import (
	"encoding/binary"
	"image"
	"image/color"
	"sort"

	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// Segoe UI Emoji stores colored outlines in COLR with BGRA colors in CPAL.
// Use the default palette and v0 layer records when present. Fonts with
// only v1 paint graphs use the bundled bitmap fallback.
func (font *notebookEmojiFile) layeredGlyph(glyph sfnt.GlyphIndex) image.Image {
	u16, u32 := binary.BigEndian.Uint16, binary.BigEndian.Uint32
	c, p := font.colr, font.cpal
	n, bases, layers := int(u16(c[2:])), int(u32(c[4:])), int(u32(c[8:]))
	if bases < 0 || layers < 0 || bases+6*n > len(c) || layers+4*int(u16(c[12:])) > len(c) {
		return nil
	}
	i := sort.Search(n, func(i int) bool { return u16(c[bases+6*i:]) >= uint16(glyph) })
	if i == n || u16(c[bases+6*i:]) != uint16(glyph) {
		return nil
	}
	record := c[bases+6*i:]
	first, count := int(u16(record[2:])), int(u16(record[4:]))
	palette := int(u32(p[8:])) + 4*int(u16(p[12:]))
	if count == 0 || count > 256 || first+count > int(u16(c[12:])) ||
		palette < 0 || palette+4*int(u16(p[2:])) > len(p) {
		return nil
	}

	// All layers share the same baseline. Fit their union, including any
	// accents extending beyond the base glyph, into the thumbnail.
	type layer struct {
		path sfnt.Segments
		ink  color.NRGBA
	}
	var bounds fixed.Rectangle26_6
	parts := make([]layer, 0, count)
	for j := range count {
		entry := c[layers+4*(first+j):]
		path, err := font.font.LoadGlyph(nil, sfnt.GlyphIndex(u16(entry)), fixed.I(44), nil)
		if err != nil {
			return nil
		}
		ink := color.NRGBA{A: 255}
		if index := u16(entry[2:]); index != 0xffff {
			if index >= u16(p[2:]) {
				return nil
			}
			bgra := p[palette+4*int(index):]
			ink = color.NRGBA{R: bgra[2], G: bgra[1], B: bgra[0], A: bgra[3]}
		}
		bounds = bounds.Union(path.Bounds())
		parts = append(parts, layer{path, ink})
	}
	if bounds.Empty() {
		return nil
	}
	size := bounds.Max.Sub(bounds.Min)
	scale := float32(44) / float32(max(size.X, size.Y))
	img := image.NewRGBA(image.Rect(0, 0, max(1, int(float32(size.X)*scale+.5)), max(1, int(float32(size.Y)*scale+.5))))
	var raster vector.Rasterizer
	for _, part := range parts {
		raster.Reset(img.Rect.Dx(), img.Rect.Dy())
		for _, seg := range part.path {
			var x, y [3]float32
			for k, pt := range seg.Args {
				x[k] = float32(pt.X-bounds.Min.X) * scale
				y[k] = float32(pt.Y-bounds.Min.Y) * scale
			}
			switch seg.Op {
			case sfnt.SegmentOpMoveTo:
				raster.MoveTo(x[0], y[0])
			case sfnt.SegmentOpLineTo:
				raster.LineTo(x[0], y[0])
			case sfnt.SegmentOpQuadTo:
				raster.QuadTo(x[0], y[0], x[1], y[1])
			case sfnt.SegmentOpCubeTo:
				raster.CubeTo(x[0], y[0], x[1], y[1], x[2], y[2])
			}
		}
		raster.Draw(img, img.Rect, image.NewUniform(part.ink), image.Point{})
	}
	return img
}
