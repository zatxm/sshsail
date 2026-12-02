package orders

import (
	"encoding/binary"
	"fmt"
)

// DecodeOrders consumes one graphics update. The transmitted field mask omits
// unchanged values, so the primary order state belongs to the connection.
func DecodeOrders(state *DecoderState, data []byte, count int, emit OrderCallback) {
	wire := orderInput{data: data}
	var order Order
	for i := 0; i < count; i++ {
		ctl := wire.byte()
		switch ctl & 3 {
		case 1:
			order = Order{HasBounds: ctl&4 != 0}
			if ctl&8 != 0 {
				state.LastOrderType = wire.byte()
			}
			kind := state.LastOrderType
			size := uint8(0)
			if int(kind) < len(primaryMaskBytes) {
				size = primaryMaskBytes[kind]
			}
			if size == 0 {
				state.DebugBailReason = fmt.Sprintf("unsupported primary order 0x%02x", kind)
				return
			}
			for n := range max(0, int(size)-int(ctl>>6)) {
				order.FieldFlags |= uint32(wire.byte()) << (8 * n)
			}
			if order.HasBounds && ctl&32 == 0 {
				wire.bounds(&state.Bounds)
			}
			order.Type = kind
			fields := primaryInput{wire: &wire, flags: order.FieldFlags, delta: ctl&16 != 0}
			fields.primary(kind, state)
		case 3:
			header := wire.take(5)
			if header != nil {
				n := int(int16(binary.LittleEndian.Uint16(header))) + 7
				order = Order{IsSecondary: true, SecondaryType: header[4],
					ExtraFlags: binary.LittleEndian.Uint16(header[2:]), SecData: wire.take(n)}
			}
		case 2:
			switch ctl >> 2 {
			case 0: // screen surface, when offscreen caching was not advertised
				if wire.u16() != 0xffff {
					state.DebugBailReason = "unexpected offscreen drawing surface"
					return
				}
			case 13: // legacy FrameMarker; the client does not advertise frame-marker support
				wire.take(4)
			default:
				state.DebugBailReason = fmt.Sprintf("unsupported alternate secondary order 0x%02x", ctl>>2)
				return
			}
			if !wire.failed {
				continue
			}
		default:
			wire.failed = true
		}
		if wire.failed {
			state.DebugBailReason = fmt.Sprintf("incomplete drawing order %d", i+1)
			return
		}
		emit(state, &order)
	}
}

type orderInput struct {
	data   []byte
	failed bool
}

func (w *orderInput) take(n int) []byte {
	if n < 0 || n > len(w.data) || w.failed {
		w.failed = true
		return nil
	}
	next := w.data[:n:n]
	w.data = w.data[n:]
	return next
}

func (w *orderInput) byte() byte {
	if b := w.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (w *orderInput) u16() uint16 {
	if b := w.take(2); b != nil {
		return binary.LittleEndian.Uint16(b)
	}
	return 0
}

func (w *orderInput) bounds(r *Bounds) {
	flags := w.byte()
	for i, dst := range [4]*int16{&r.Left, &r.Top, &r.Right, &r.Bottom} {
		if flags&(1<<i) != 0 {
			*dst = int16(w.u16())
		} else if flags&(0x10<<i) != 0 {
			*dst += int16(int8(w.byte()))
		}
	}
}

type primaryInput struct {
	wire  *orderInput
	flags uint32
	delta bool
}

func (p *primaryInput) next() bool {
	b := p.flags & 1
	p.flags >>= 1
	return b != 0 && !p.wire.failed
}

func (p *primaryInput) coord(dst ...*int16) {
	for _, ptr := range dst {
		if !p.next() {
			continue
		}
		if p.delta {
			*ptr += int16(int8(p.wire.byte()))
		} else {
			*ptr = int16(p.wire.u16())
		}
	}
}

func (p *primaryInput) byte(dst ...*uint8) {
	for _, ptr := range dst {
		if p.next() {
			*ptr = p.wire.byte()
		}
	}
}

func (p *primaryInput) word(dst *uint16) {
	if p.next() {
		*dst = p.wire.u16()
	}
}

func (p *primaryInput) color(dst ...*uint32) {
	for _, ptr := range dst {
		if p.next() {
			if rgb := p.wire.take(3); rgb != nil {
				*ptr = uint32(rgb[0]) | uint32(rgb[1])<<8 | uint32(rgb[2])<<16
			}
		}
	}
}

func (p *primaryInput) brush(x, y, style, hatch *uint8, extra *[7]byte) {
	p.byte(x, y, style, hatch)
	if p.next() {
		copy(extra[:], p.wire.take(len(extra)))
	}
}

func (p *primaryInput) variable(dst *[256]byte, length *uint8) {
	if p.next() {
		size := p.wire.byte()
		if data := p.wire.take(int(size)); data != nil {
			copy(dst[:], data)
			*length = size
		}
	}
}

func (p *primaryInput) primary(kind byte, d *DecoderState) {
	switch kind {
	case OrderDstBlt:
		v := &d.DstBlt
		p.coord(&v.Left, &v.Top, &v.Width, &v.Height)
		p.byte(&v.Rop)
	case OrderPatBlt:
		v := &d.PatBlt
		p.coord(&v.Left, &v.Top, &v.Width, &v.Height)
		p.byte(&v.Rop)
		p.color(&v.BackColor, &v.ForeColor)
		p.brush(&v.BrushOrgX, &v.BrushOrgY, &v.BrushStyle, &v.BrushHatch, &v.BrushExtra)
	case OrderScrBlt:
		v := &d.ScrBlt
		p.coord(&v.Left, &v.Top, &v.Width, &v.Height)
		p.byte(&v.Rop)
		p.coord(&v.SrcLeft, &v.SrcTop)
	case OrderMemBlt:
		v := &d.MemBlt
		p.word(&v.CacheID)
		p.coord(&v.Left, &v.Top, &v.Width, &v.Height)
		p.byte(&v.Rop)
		p.coord(&v.SrcLeft, &v.SrcTop)
		p.word(&v.CacheIndex)
	case OrderMem3Blt:
		v := &d.Mem3Blt
		p.word(&v.CacheID)
		p.coord(&v.Left, &v.Top, &v.Width, &v.Height)
		p.byte(&v.Rop)
		p.coord(&v.SrcLeft, &v.SrcTop)
		p.color(&v.BackColor, &v.ForeColor)
		p.brush(&v.BrushOrgX, &v.BrushOrgY, &v.BrushStyle, &v.BrushHatch, &v.BrushExtra)
		p.word(&v.CacheIndex)
		p.word(&v.Unknown)
	case OrderOpaqueRect:
		v := &d.OpaqueRect
		p.coord(&v.Left, &v.Top, &v.Width, &v.Height)
		p.byte(&v.ColorR, &v.ColorG, &v.ColorB)
	case OrderLineTo:
		v := &d.LineTo
		p.word(&v.BackMode)
		p.coord(&v.StartX, &v.StartY, &v.EndX, &v.EndY)
		p.color(&v.BackColor)
		p.byte(&v.Rop2, &v.PenStyle, &v.PenWidth)
		p.color(&v.PenColor)
	case OrderPolyline:
		v := &d.Polyline
		p.coord(&v.StartX, &v.StartY)
		p.byte(&v.Rop2)
		p.word(&v.BrushCacheEntry)
		p.color(&v.PenColor)
		p.byte(&v.NumDeltaEntries)
		p.variable(&v.VarBytes, &v.VarLen)
	case OrderPolygonSC:
		v := &d.PolygonSC
		p.coord(&v.X, &v.Y)
		p.byte(&v.Rop2, &v.FillMode)
		p.color(&v.Color)
		p.byte(&v.NumDeltaEntries)
		p.variable(&v.VarBytes, &v.VarLen)
	case OrderPolygonCB:
		v := &d.PolygonCB
		p.coord(&v.X, &v.Y)
		p.byte(&v.Rop2, &v.FillMode)
		p.color(&v.BackColor, &v.ForeColor)
		p.brush(&v.BrushOrgX, &v.BrushOrgY, &v.BrushStyle, &v.BrushHatch, &v.BrushExtra)
		p.byte(&v.NumDeltaEntries)
		p.variable(&v.VarBytes, &v.VarLen)
	case OrderEllipseSC:
		v := &d.EllipseSC
		p.coord(&v.Left, &v.Top, &v.Right, &v.Bottom)
		p.byte(&v.Rop2, &v.FillMode)
		p.color(&v.Color)
	case OrderEllipseCB:
		v := &d.EllipseCB
		p.coord(&v.Left, &v.Top, &v.Right, &v.Bottom)
		p.byte(&v.Rop2, &v.FillMode)
		p.color(&v.BackColor, &v.ForeColor)
		p.brush(&v.BrushOrgX, &v.BrushOrgY, &v.BrushStyle, &v.BrushHatch, &v.BrushExtra)
	case OrderSaveBitmap:
		v := &d.SaveBitmap
		if p.next() {
			if b := p.wire.take(4); b != nil {
				v.Offset = binary.LittleEndian.Uint32(b)
			}
		}
		p.coord(&v.Left, &v.Top, &v.Right, &v.Bottom)
		p.byte(&v.Action)
	case OrderGlyphIndex:
		v := &d.GlyphIndex
		p.byte(&v.CacheID, &v.FlAccel, &v.UlCharInc, &v.FOpRedundant)
		p.color(&v.BackColor, &v.ForeColor)
		p.coord(&v.BkLeft, &v.BkTop, &v.BkRight, &v.BkBottom, &v.OpLeft, &v.OpTop, &v.OpRight, &v.OpBottom)
		p.brush(&v.BrushOrgX, &v.BrushOrgY, &v.BrushStyle, &v.BrushHatch, &v.BrushExtra)
		p.coord(&v.X, &v.Y)
		p.variable(&v.VarBytes, &v.VarLen)
	case OrderFastIndex, OrderFastGlyph:
		v := &d.FastIndex
		if kind == OrderFastGlyph {
			v = &d.FastGlyph
		}
		p.byte(&v.CacheID)
		p.word(&v.FDrawing)
		p.color(&v.BackColor, &v.ForeColor)
		p.coord(&v.BkLeft, &v.BkTop, &v.BkRight, &v.BkBottom, &v.OpLeft, &v.OpTop, &v.OpRight, &v.OpBottom, &v.X, &v.Y)
		p.variable(&v.VarBytes, &v.VarLen)
	}
}

// ColourToRGBA expands the server's negotiated depth into individual RGB
// channels. Generic Color stores bytes in R, G, B order at full depth.
func ColourToRGBA(color uint32, depth int, palette *[256][3]byte) (byte, byte, byte) {
	expand5 := func(v uint32) byte {
		v &= 31
		return byte(v<<3 | v>>2)
	}
	switch depth {
	case 8:
		i := byte(color)
		if palette != nil {
			rgb := palette[i]
			return rgb[0], rgb[1], rgb[2]
		}
		return i, i, i
	case 15:
		return expand5(color >> 10), expand5(color >> 5), expand5(color)
	case 16:
		green := (color >> 5) & 63
		return expand5(color >> 11), byte(green<<2 | green>>4), expand5(color)
	default:
		return byte(color), byte(color >> 8), byte(color >> 16)
	}
}
