package rdp

import (
	"cmp"
	"encoding/binary"
	"image"
	"math"
	"slices"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
)

type shapePainter struct {
	frame        *Framebuffer
	clip, damage image.Rectangle
	brush        bltBrush
	rop          byte
	logic        rop3
}

func (c *Client) shape(rop2 byte, brush bltBrush) shapePainter {
	// ROP2 is a four-bit truth table indexed by (pen, destination).
	table := (rop2 & 31) - 1
	if table > 15 {
		table = 12
	}
	low, high := table&3, table>>2
	return shapePainter{frame: c.framebuf, clip: c.drawingBounds(), brush: brush,
		rop: table, logic: compileROP(low | low<<2 | high<<4 | high<<6)}
}

func (p *shapePainter) span(y, start, end int) {
	start, end = max(start, p.clip.Min.X), min(end, p.clip.Max.X)
	if y < p.clip.Min.Y || y >= p.clip.Max.Y || start >= end || p.rop == 10 {
		return
	}
	dst := p.frame.scanline(start, y, end-start)
	switch {
	case p.rop == 12 && p.brush.solid:
		fillPixels(dst, p.brush.color)
	case p.rop == 0 || p.rop == 15:
		fillPixels(dst, p.logic.apply(0, 0, 0))
	default:
		for i := 0; i < len(dst); i += 4 {
			color := p.brush.at(start+i/4, y)
			if color>>24 != 0 {
				row := dst[i : i+4]
				binary.LittleEndian.PutUint32(row, p.logic.apply(color, 0, binary.LittleEndian.Uint32(row)))
			}
		}
	}
	p.damage = p.damage.Union(image.Rect(start, y, end, y+1))
}

func (p *shapePainter) line(from, to image.Point, last bool) {
	delta := to.Sub(from)
	w, h := max(delta.X, -delta.X), max(delta.Y, -delta.Y)
	step := func(v int) int {
		if v < 0 {
			return -1
		}
		return 1
	}
	dirX, dirY := step(delta.X), step(delta.Y)
	if w == 0 && h == 0 {
		if last {
			p.span(from.Y, from.X, from.X+1)
		}
		return
	}
	// Clip along the major axis before iterating pixels. The original line
	// endpoints still determine the fractional error at the clipped start.
	vertical := h > w
	major, minor := w, h
	start, end, origin, direction := p.clip.Min.X, p.clip.Max.X-1, from.X, dirX
	if vertical {
		major, minor = h, w
		start, end, origin, direction = p.clip.Min.Y, p.clip.Max.Y-1, from.Y, dirY
	}
	if direction > 0 {
		start, end = start-origin, end-origin
	} else {
		start, end = origin-end, origin-start
	}
	if !last {
		end = min(end, major-1)
	}
	for i := max(start, 0); i <= min(end, major); i++ {
		j := int((int64(i)*int64(minor) + int64(major/2)) / int64(major))
		x, y := from.X+i*dirX, from.Y+j*dirY
		if vertical {
			x, y = from.X+j*dirX, from.Y+i*dirY
		}
		p.span(y, x, x+1)
	}
}

func (p *shapePainter) ellipse(box image.Rectangle, fill bool) {
	if box.Empty() {
		return
	}
	width, height := float64(box.Dx()), float64(box.Dy())
	interval := func(y int) (int, int) {
		if y < box.Min.Y || y >= box.Max.Y {
			return box.Max.X, box.Min.X
		}
		q := (2*float64(y-box.Min.Y) + 1 - height) / height
		chord := width * math.Sqrt(1-q*q)
		left := box.Min.X + int(math.Ceil((width-chord-1)/2))
		right := box.Min.X + int(math.Floor((width+chord-1)/2)) + 1
		return left, right
	}
	minY, maxY := max(box.Min.Y, p.clip.Min.Y), min(box.Max.Y, p.clip.Max.Y)
	prevL, prevR := interval(minY - 1)
	left, right := interval(minY)
	for y := minY; y < maxY; y++ {
		nextL, nextR := interval(y + 1)
		if fill {
			p.span(y, left, right)
		} else {
			insideL, insideR := max(left+1, prevL, nextL), min(right-1, prevR, nextR)
			if insideR <= insideL {
				p.span(y, left, right)
			} else {
				p.span(y, left, insideL)
				p.span(y, insideR, right)
			}
		}
		prevL, prevR, left, right = left, right, nextL, nextR
	}
}

type shapeEdge struct {
	first, last image.Point
	winding     int8
}

type shapeCrossing struct {
	x       int
	winding int8
}

func (p *shapePainter) polygon(points []image.Point, winding bool) {
	if len(points) < 3 {
		return
	}
	var edges [256]shapeEdge
	n := 0
	top, bottom := p.clip.Max.Y, p.clip.Min.Y
	from := points[len(points)-1]
	for _, to := range points {
		a, b := from, to
		from = to
		direction := int8(1)
		if a.Y > b.Y {
			a, b = b, a
			direction = -1
		}
		if a.Y != b.Y && a.Y < p.clip.Max.Y && b.Y > p.clip.Min.Y {
			edges[n] = shapeEdge{a, b, direction}
			n++
			top, bottom = min(top, a.Y), max(bottom, b.Y)
		}
	}
	var hits [256]shapeCrossing
	for y := max(top, p.clip.Min.Y); y < min(bottom, p.clip.Max.Y); y++ {
		count := 0
		for _, e := range edges[:n] {
			if y < e.first.Y || y >= e.last.Y {
				continue
			}
			dy := int64(e.last.Y - e.first.Y)
			// Intersect the edge at the pixel center, then select the first pixel
			// whose center lies on or beyond that intersection.
			num := (2*int64(y-e.first.Y)+1)*int64(e.last.X-e.first.X) - dy
			x, rem := num/(2*dy), num%(2*dy)
			if rem > 0 {
				x++
			}
			hits[count] = shapeCrossing{e.first.X + int(x), e.winding}
			count++
		}
		row := hits[:count]
		slices.SortFunc(row, func(a, b shapeCrossing) int { return cmp.Compare(a.x, b.x) })
		inside, start := 0, 0
		for _, h := range row {
			if inside == 0 {
				start = h.x
			}
			if winding {
				inside += int(h.winding)
			} else {
				inside ^= 1
			}
			if inside == 0 {
				p.span(y, start, h.x)
			}
		}
	}
}

func shapePoints(points []image.Point, data []byte) bool {
	n := len(points) - 1
	flags := (n + 3) / 4
	if n < 1 || len(data) < flags {
		return false
	}
	deltas := data[flags:]
	for i := range n {
		mask := data[i/4] << (2 * (i % 4))
		delta := [2]int{}
		for axis := range delta {
			if mask&(0x80>>axis) != 0 {
				continue
			}
			if len(deltas) == 0 {
				return false
			}
			first := deltas[0]
			deltas = deltas[1:]
			v := int(int8(first<<1) >> 1)
			if first&0x80 != 0 {
				if len(deltas) == 0 {
					return false
				}
				v = v<<8 | int(deltas[0])
				deltas = deltas[1:]
			}
			delta[axis] = v
		}
		points[i+1] = points[i].Add(image.Pt(delta[0], delta[1]))
	}
	return true
}

func (c *Client) paintShape(state *orders.DecoderState, kind uint8) {
	solid := func(color uint32) bltBrush { return bltBrush{solid: true, color: c.orderColor(color)} }
	var p shapePainter
	switch kind {
	case orders.OrderLineTo:
		s := &state.LineTo
		p = c.shape(s.Rop2, solid(s.PenColor))
		p.line(image.Pt(int(s.StartX), int(s.StartY)), image.Pt(int(s.EndX), int(s.EndY)), true)
	case orders.OrderPolyline:
		s := &state.Polyline
		var points [256]image.Point
		points[0] = image.Pt(int(s.StartX), int(s.StartY))
		n := int(s.NumDeltaEntries)
		if !shapePoints(points[:n+1], s.VarBytes[:s.VarLen]) {
			return
		}
		p = c.shape(s.Rop2, solid(s.PenColor))
		for i := range n {
			p.line(points[i], points[i+1], i == n-1)
		}
	case orders.OrderEllipseSC:
		s := &state.EllipseSC
		p = c.shape(s.Rop2, solid(s.Color))
		p.ellipse(orderBox(s.Left, s.Top, s.Right, s.Bottom), s.FillMode != 0)
	case orders.OrderEllipseCB:
		s := &state.EllipseCB
		if s.BrushStyle == 1 {
			return
		}
		b := solid(s.ForeColor)
		if s.FillMode != 0 {
			b = c.makeBltBrush(s.BrushOrgX, s.BrushOrgY, s.BrushStyle, s.BrushHatch, s.BrushExtra, s.ForeColor, s.BackColor)
		}
		p = c.shape(s.Rop2, b)
		p.ellipse(orderBox(s.Left, s.Top, s.Right, s.Bottom), s.FillMode != 0)
	case orders.OrderPolygonSC, orders.OrderPolygonCB:
		var points [256]image.Point
		var n, mode byte
		var data []byte
		if kind == orders.OrderPolygonSC {
			s := &state.PolygonSC
			p = c.shape(s.Rop2, solid(s.Color))
			points[0] = image.Pt(int(s.X), int(s.Y))
			n, mode, data = s.NumDeltaEntries, s.FillMode, s.VarBytes[:s.VarLen]
		} else {
			s := &state.PolygonCB
			if s.BrushStyle == 1 {
				return
			}
			b := c.makeBltBrush(s.BrushOrgX, s.BrushOrgY, s.BrushStyle, s.BrushHatch, s.BrushExtra, s.ForeColor, s.BackColor)
			p = c.shape(s.Rop2, b)
			points[0] = image.Pt(int(s.X), int(s.Y))
			n, mode, data = s.NumDeltaEntries, s.FillMode, s.VarBytes[:s.VarLen]
		}
		if shapePoints(points[:int(n)+1], data) {
			p.polygon(points[:int(n)+1], mode == 2)
		}
	}
	if area := p.damage; !area.Empty() {
		c.emitDirtyRect(area.Min.X, area.Min.Y, area.Dx(), area.Dy())
	}
}
