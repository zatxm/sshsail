package rdp

import (
	"encoding/binary"
	"image"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
)

func orderRect(x, y, w, h int16) image.Rectangle {
	point := image.Pt(int(x), int(y))
	return image.Rectangle{Min: point, Max: point.Add(image.Pt(int(w), int(h)))}
}

func (c *Client) drawingBounds() image.Rectangle {
	bounds := c.framebuf.bounds()
	if c.clipActive {
		bounds = bounds.Intersect(image.Rectangle{
			Min: image.Pt(c.clipLeft, c.clipTop), Max: image.Pt(c.clipRight+1, c.clipBottom+1),
		})
	}
	return bounds
}

type sourceRaster struct {
	bytes []byte
	size  image.Point
}

func (r *sourceRaster) row(x, y, width int) []byte {
	start := ((r.size.Y-1-y)*r.size.X + x) * 4
	return r.bytes[start:][:width*4]
}

func (c *Client) paintCached(cache, index uint16, rect image.Rectangle, from image.Point, rop byte, brush bltBrush) {
	entry := c.bitmapCache.Get(int(cache&255), int(index))
	if entry == nil || entry.Width < 1 || entry.Height < 1 || len(entry.Data)/4/entry.Width < entry.Height {
		return
	}
	src := sourceRaster{entry.Data, image.Pt(entry.Width, entry.Height)}
	c.paintBlt(rect, rop, &src, from, brush, false)
}

type bltBrush struct {
	solid  bool
	color  uint32
	tile   [64]uint32
	origin image.Point
}

func (b *bltBrush) at(x, y int) uint32 {
	if b.solid {
		return b.color
	}
	return b.tile[((y-b.origin.Y)&7)*8+((x-b.origin.X)&7)]
}

func whiteBrush() bltBrush { return bltBrush{solid: true, color: 0xffffffff} }

func (c *Client) orderColor(color uint32) uint32 {
	r, g, b := orders.ColourToRGBA(color, c.serverBpp, c.palette())
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16 | 0xff000000
}

func (c *Client) makeBltBrush(x, y, style, hatch byte, extra [7]byte, fore, back uint32) bltBrush {
	foreground := c.orderColor(fore)
	if style <= 1 {
		return bltBrush{solid: true, color: foreground}
	}
	b := bltBrush{origin: image.Pt(int(x), int(y))}
	background := c.orderColor(back)
	var mono [8]byte
	var color []byte
	if style&0x80 != 0 {
		if entry := c.brushCache.Get(hatch); entry != nil {
			if entry.Mono {
				mono = entry.MonoData
			} else {
				color = entry.Data[:]
			}
		}
	} else if style == 3 {
		mono[7] = hatch
		for i, row := range extra {
			mono[6-i] = row
		}
	} else if style == 2 && int(hatch) < len(orders.HatchPatterns) {
		mono = orders.HatchPatterns[hatch]
	} else {
		for i := range mono {
			mono[i] = 255
		}
	}
	for i := range b.tile {
		switch {
		case len(color) != 0:
			b.tile[i] = binary.LittleEndian.Uint32(color[i*4:])
		case mono[i/8]&(0x80>>uint(i%8)) != 0:
			b.tile[i] = background
		default:
			b.tile[i] = foreground
		}
	}
	return b
}

// MS-RDPEGDI indexes a ROP3 table by pattern, source and destination.
// Evaluate the table on all three color channels of a pixel in parallel.
type rop3 [8]uint32

func compileROP(code byte) (logic rop3) {
	for i := range logic {
		logic[i] = 0 - uint32(code>>i&1)
	}
	return logic
}

func selectBits(mask, off, on uint32) uint32 {
	return off ^ (mask & (off ^ on))
}

func (f *rop3) apply(pattern, source, dest uint32) uint32 {
	low := selectBits(source, selectBits(dest, f[0], f[1]), selectBits(dest, f[2], f[3]))
	high := selectBits(source, selectBits(dest, f[4], f[5]), selectBits(dest, f[6], f[7]))
	return selectBits(pattern, low, high) | 0xff000000
}

func (c *Client) paintBlt(target image.Rectangle, rop byte, source *sourceRaster, from image.Point, brush bltBrush, sameBuffer bool) {
	f := c.framebuf
	visible := target.Intersect(c.drawingBounds())
	if source != nil {
		sourceAt := target.Min.Sub(from)
		visible = visible.Intersect(image.Rectangle{Min: sourceAt, Max: sourceAt.Add(source.size)})
		from = from.Add(visible.Min.Sub(target.Min))
	}
	if visible.Empty() || rop == 0xaa {
		return
	}
	width, height := visible.Dx(), visible.Dy()
	left, top := visible.Min.X, visible.Min.Y

	switch {
	case rop == 0 || rop == 255 || rop == 0xf0 && brush.solid:
		value := brush.color
		if rop == 0 {
			value = 0xff000000
		} else if rop == 255 {
			value = 0xffffffff
		}
		f.fillRect(visible, value)
	case rop == 0xcc && sameBuffer:
		f.copyRect(left, top, from.X, from.Y, width, height)
	case rop == 0xcc && source != nil:
		for y := range height {
			copy(f.scanline(left, top+y, width), source.row(from.X, from.Y+y, width))
		}
	default:
		logic := compileROP(rop)
		reverseRows := sameBuffer && top > from.Y
		reversePixels := sameBuffer && top == from.Y && left > from.X
		for step := range height {
			row := step
			if reverseRows {
				row = height - 1 - step
			}
			y := top + row
			dst := f.scanline(left, y, width)
			var src []byte
			if source != nil {
				src = source.row(from.X, from.Y+row, width)
			}
			brushRow := brush.tile[((y-brush.origin.Y)&7)*8:][:8]
			for col := range width {
				x := col
				if reversePixels {
					x = width - 1 - col
				}
				op := brush.color
				if !brush.solid {
					op = brushRow[(left+x-brush.origin.X)&7]
				}
				in := uint32(0xffffffff)
				if src != nil {
					in = binary.LittleEndian.Uint32(src[x*4:])
				}
				d := dst[x*4:][:4]
				out := logic.apply(op, in, binary.LittleEndian.Uint32(d))
				binary.LittleEndian.PutUint32(d, out)
			}
		}
	}
	c.emitDirtyRect(left, top, width, height)
}
