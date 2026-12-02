package rdp

import (
	"encoding/binary"
	"image"
	"math/bits"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
)

const (
	glyphVertical     = 0x04
	glyphReverse      = 0x08
	glyphBitmapPitch  = 0x20
	glyphUseFragment  = 0xfe
	glyphSaveFragment = 0xff
)

type glyphRun struct {
	frame        *Framebuffer
	cache        *orders.GlyphCache
	clip, damage image.Rectangle
	origin, axis image.Point
	color        uint32
	slot, pitch  uint8
	flags        uint8
}

func (c *Client) paintGlyph(state *orders.DecoderState, kind uint8) {
	run := glyphRun{frame: c.framebuf, cache: &c.glyphCache, clip: c.drawingBounds()}
	var background, opaque image.Rectangle
	var ink, paper uint32
	var data []byte
	if kind == orders.OrderGlyphIndex {
		s := &state.GlyphIndex
		run.slot, run.pitch, run.flags = s.CacheID, s.UlCharInc, s.FlAccel
		run.origin = image.Pt(int(s.X), int(s.Y))
		background = orderBox(s.BkLeft, s.BkTop, s.BkRight, s.BkBottom)
		if s.FOpRedundant == 0 {
			opaque = orderBox(s.OpLeft, s.OpTop, s.OpRight, s.OpBottom)
		}
		ink, paper, data = s.BackColor, s.ForeColor, s.VarBytes[:s.VarLen]
	} else {
		s := &state.FastIndex
		if kind == orders.OrderFastGlyph {
			s = &state.FastGlyph
		}
		run.slot, run.pitch, run.flags = s.CacheID, uint8(s.FDrawing), uint8(s.FDrawing>>8)
		run.origin = image.Pt(int(s.X), int(s.Y))
		background = orderBox(s.BkLeft, s.BkTop, s.BkRight, s.BkBottom)
		opaque = fastGlyphOpaqueRect(s, background)
		ink, paper, data = s.BackColor, s.ForeColor, s.VarBytes[:s.VarLen]
	}
	if run.origin.X == -32768 {
		run.origin.X = background.Min.X
	}
	if run.origin.Y == -32768 {
		run.origin.Y = background.Min.Y
	}

	// The background box limits glyphs, while the opaque box can extend beyond it.
	textClip := run.clip
	if !background.Empty() {
		textClip = textClip.Intersect(background)
	}
	if area := opaque.Intersect(run.clip); !area.Empty() {
		run.frame.fillRect(area, c.orderColor(paper))
		run.damage = area
	}
	run.clip, run.color = textClip, c.orderColor(ink)
	run.axis = image.Pt(1, 0)
	if run.flags&glyphVertical != 0 {
		run.axis = image.Pt(0, 1)
	}
	if run.flags&glyphReverse != 0 {
		run.axis = run.axis.Mul(-1)
	}
	if kind == orders.OrderFastGlyph {
		if len(data) > 1 {
			if glyph, ok := orders.DecodeInlineGlyph(data[1:]); ok {
				run.cache.Set(run.slot, data[0], &glyph)
			}
		}
		if len(data) > 0 {
			run.draw(run.cache.Get(run.slot, data[0]))
		}
	} else {
		run.text(data, false)
	}
	if area := run.damage; !area.Empty() {
		c.emitDirtyRect(area.Min.X, area.Min.Y, area.Dx(), area.Dy())
	}
}

func orderBox(left, top, right, bottom int16) image.Rectangle {
	return image.Rectangle{Min: image.Pt(int(left), int(top)), Max: image.Pt(int(right), int(bottom))}
}

func fastGlyphOpaqueRect(s *orders.FastIndexState, background image.Rectangle) image.Rectangle {
	if s.OpBottom == -32768 {
		switch s.OpTop {
		case 0x0f:
			return background
		case 0x0d:
			background.Max.X = int(s.OpRight)
			return background
		default:
			return image.Rectangle{}
		}
	}
	opaque := orderBox(s.OpLeft, s.OpTop, s.OpRight, s.OpBottom)
	if opaque == (image.Rectangle{}) {
		return opaque
	}
	if s.OpLeft == 0 {
		opaque.Min.X = background.Min.X
	}
	if s.OpRight == 0 {
		opaque.Max.X = background.Max.X
	}
	return opaque
}

// MS-RDPEGDI stores fragment instructions alongside cache indices. Cached
// fragments hold glyphs only. Keep the cursor and cache state across orders.
func (r *glyphRun) text(data []byte, cached bool) {
	variable := r.pitch == 0 && r.flags&glyphBitmapPitch == 0
	start := 0
	for i := 0; i < len(data); {
		index := data[i]
		end := i
		i++
		if index == glyphSaveFragment {
			if cached || len(data)-i < 2 {
				return
			}
			size := int(data[i+1])
			if size > 0 && size <= end-start {
				r.cache.SetFragment(data[i], data[end-size:end])
			}
			i += 2
			start = i
			continue
		}
		fragment := index == glyphUseFragment
		if fragment {
			if cached || i == len(data) {
				return
			}
			index = data[i]
			i++
		}
		if variable {
			delta, size := glyphDistance(data[i:])
			if size == 0 {
				return
			}
			i += size
			r.origin = r.origin.Add(r.axis.Mul(delta))
		}
		if fragment {
			r.text(r.cache.GetFragment(index), true)
			start = i
			continue
		}
		glyph := r.cache.Get(r.slot, index)
		r.draw(glyph)
		step := int(r.pitch)
		if step == 0 && !variable && glyph != nil {
			step = int(glyph.CX)
		}
		r.origin = r.origin.Add(r.axis.Mul(step))
	}
}

func glyphDistance(data []byte) (advance, size int) {
	if len(data) > 0 && data[0] < 0x80 {
		return int(data[0]), 1
	}
	if len(data) >= 3 && data[0] == 0x80 {
		return int(binary.LittleEndian.Uint16(data[1:])), 3
	}
	return 0, 0
}

func (r *glyphRun) draw(g *orders.CachedGlyph) {
	if g == nil {
		return
	}
	first := r.origin.Add(image.Pt(int(g.X), int(g.Y)))
	visible := (image.Rectangle{Min: first, Max: first.Add(image.Pt(int(g.CX), int(g.CY)))}).Intersect(r.clip)
	if visible.Empty() {
		return
	}
	stride := (int(g.CX) + 7) / 8
	left, right := visible.Min.X-first.X, visible.Max.X-first.X
	head, tail := left/8, (right-1)/8
	firstMask, lastMask := byte(0xff>>(left&7)), byte(0xff<<((-right)&7))
	rowWidth := visible.Dx()
	for y := visible.Min.Y; y < visible.Max.Y; y++ {
		at := (y-first.Y)*stride + head
		dst := r.frame.scanline(visible.Min.X, y, rowWidth)
		for i, mask := range g.Data[at : at+tail-head+1] {
			if i == 0 {
				mask &= firstMask
			}
			if i == tail-head {
				mask &= lastMask
			}
			offset := (head+i)*8 - left
			for mask != 0 {
				bit := bits.LeadingZeros8(mask)
				binary.LittleEndian.PutUint32(dst[(offset+bit)*4:], r.color)
				mask &^= 0x80 >> bit
			}
		}
	}
	r.damage = r.damage.Union(visible)
}
