package rdp

import (
	"bytes"
	"encoding/binary"
	"image"
)

const MaxDesktopSize = 7680

// Framebuffer stores RGBA scanlines bottom first. Its callers use desktop
// coordinates, with Y increasing from the top edge.
type Framebuffer struct {
	Width, Height, Stride int
	Pixels                []byte
	Palette               [256][3]byte
}

func NewFramebuffer(width, height int) *Framebuffer {
	frame := new(Framebuffer)
	frame.Resize(width, height)
	return frame
}

func (frame *Framebuffer) Resize(width, height int) {
	frame.Width, frame.Height = min(max(0, width), MaxDesktopSize), min(max(0, height), MaxDesktopSize)
	frame.Stride = frame.Width * 4
	frame.Pixels = resizeBitmapBuffer(frame.Pixels, frame.Stride*frame.Height)
	for pixel := 0; pixel < len(frame.Pixels); pixel += 4 {
		binary.LittleEndian.PutUint32(frame.Pixels[pixel:pixel+4], 0xff000000)
	}
}

func (frame *Framebuffer) bounds() image.Rectangle {
	return image.Rect(0, 0, frame.Width, frame.Height)
}

func (frame *Framebuffer) clipRect(x, y, width, height int) (int, int, int, int) {
	if width <= 0 || height <= 0 {
		return 0, 0, 0, 0
	}
	region := image.Rect(x, y, x+width, y+height).Intersect(frame.bounds())
	return region.Min.X, region.Min.Y, region.Dx(), region.Dy()
}

func (frame *Framebuffer) scanline(x, y, width int) []byte {
	start := (frame.Height-1-y)*frame.Stride + x*4
	return frame.Pixels[start : start+width*4]
}

func (frame *Framebuffer) fillRect(rect image.Rectangle, value uint32) {
	first := frame.scanline(rect.Min.X, rect.Min.Y, rect.Dx())
	fillPixels(first, value)
	for y := rect.Min.Y + 1; y < rect.Max.Y; y++ {
		copy(frame.scanline(rect.Min.X, y, rect.Dx()), first)
	}
}

func fillPixels(row []byte, value uint32) {
	binary.LittleEndian.PutUint32(row, value)
	for filled := 4; filled < len(row); {
		filled += copy(row[filled:], row[:filled])
	}
}

func (frame *Framebuffer) sameRect32(x, y, width, height, sourceWidth int, pixels []byte) bool {
	if width <= 0 || height <= 0 || sourceWidth < width || sourceWidth > MaxDesktopSize ||
		x < 0 || y < 0 || width > frame.Width-x || height > frame.Height-y {
		return false
	}
	stride, rowBytes := sourceWidth*4, width*4
	if len(pixels) < (height-1)*stride+rowBytes {
		return false
	}
	base := (frame.Height-y-height)*frame.Stride + x*4
	if stride == rowBytes && frame.Stride == rowBytes {
		size := height * rowBytes
		return bytes.Equal(frame.Pixels[base:base+size], pixels[:size])
	}
	for i := range height {
		at := base + i*frame.Stride
		start := i * stride
		if !bytes.Equal(frame.Pixels[at:at+rowBytes], pixels[start:start+rowBytes]) {
			return false
		}
	}
	return true
}

func (frame *Framebuffer) WriteRect(x, y, w, h int, pixels []byte) {
	frame.blit(x, y, w, h, 32, w*4, pixels, false, false)
}

func (frame *Framebuffer) BlendRect(x, y, w, h int, pixels []byte) {
	frame.blit(x, y, w, h, 32, w*4, pixels, false, true)
}

func (frame *Framebuffer) WriteRectBpp(x, y, w, h, depth, sourceWidth int, pixels []byte) {
	frame.blit(x, y, w, h, depth, max(sourceWidth, w)*bppToBytes(depth), pixels, false, false)
}

func (frame *Framebuffer) WriteRectTopDown(x, y, w, h int, pixels []byte) {
	frame.blit(x, y, w, h, 32, w*4, pixels, true, false)
}

func (frame *Framebuffer) WriteRectStridedTopDown(x, y, w, h int, pixels []byte, stride int) {
	frame.blit(x, y, w, h, 32, stride, pixels, true, false)
}

// Both the source origin and the destination change when clipping from the
// left or top. The initial length check covers the entire span read below.
func (frame *Framebuffer) blit(x, y, w, h, depth, stride int, pixels []byte, topDown, transparent bool) {
	bytesPerPixel := bppToBytes(depth)
	if w < 1 || w > MaxDesktopSize || h < 1 || h > MaxDesktopSize || bytesPerPixel == 0 {
		return
	}
	needed := w * bytesPerPixel
	if stride < needed || len(pixels) < needed || h > 1 && stride > (len(pixels)-needed)/(h-1) {
		return
	}
	outX, outY, width, height := frame.clipRect(x, y, w, h)
	if width == 0 || height == 0 {
		return
	}
	first := (outX - x) * bytesPerPixel
	sourceRow := outY - y
	step := stride
	if !topDown {
		sourceRow = h - 1 - sourceRow
		step = -stride
	}
	from, rowBytes := sourceRow*stride+first, width*bytesPerPixel
	for row := range height {
		dst := frame.scanline(outX, outY+row, width)
		src := pixels[from : from+rowBytes]
		if transparent {
			for col := 0; col < len(dst); col += 4 {
				if src[col+3] != 0 {
					copy(dst[col:col+4], src[col:col+4])
				}
			}
		} else {
			frame.expandRow(dst, src, depth)
		}
		from += step
	}
}

func (frame *Framebuffer) expandRow(dst, src []byte, depth int) {
	switch depth {
	case 32:
		copy(dst, src)
	case 24:
		for i := range len(src) / 3 {
			j, k := i*4, i*3
			dst[j], dst[j+1], dst[j+2], dst[j+3] = src[k+2], src[k+1], src[k], 255
		}
	case 15, 16:
		redShift, greenMask := 10, uint16(31)
		if depth == 16 {
			redShift, greenMask = 11, 63
		}
		for i := range len(src) / 2 {
			word := binary.LittleEndian.Uint16(src[2*i:])
			green := uint8(word >> 5 & greenMask)
			if depth == 16 {
				green = green<<2 | green>>4
			} else {
				green = expand5(green)
			}
			j := i * 4
			dst[j] = expand5(uint8(word >> redShift & 31))
			dst[j+1] = green
			dst[j+2] = expand5(uint8(word & 31))
			dst[j+3] = 255
		}
	case 8:
		for i, code := range src {
			color := frame.Palette[code]
			j := 4 * i
			dst[j], dst[j+1], dst[j+2], dst[j+3] = color[0], color[1], color[2], 255
		}
	}
}

func expand5(channel uint8) uint8 {
	return channel<<3 | channel>>2
}

func (frame *Framebuffer) SetPalette(entries [][3]byte) {
	copy(frame.Palette[:], entries)
}

func (frame *Framebuffer) ReadRect(dst []byte, x, y, w, h int) int {
	left, top, width, height := frame.clipRect(x, y, w, h)
	bytesPerRow := width * 4
	length := height * bytesPerRow
	if length > len(dst) || length == 0 {
		return 0
	}
	for i := range height {
		row := frame.scanline(left, top+height-1-i, width)
		copy(dst[i*bytesPerRow:(i+1)*bytesPerRow], row)
	}
	return length
}

// copyRect moves only pixels that exist at both source and destination. The
// scanline order preserves the source when the two rectangles overlap.
func (frame *Framebuffer) copyRect(dx, dy, sx, sy, w, h int) image.Rectangle {
	left, top := max(0, -sx, -dx), max(0, -sy, -dy)
	right := min(w, frame.Width-sx, frame.Width-dx)
	bottom := min(h, frame.Height-sy, frame.Height-dy)
	if right <= left || bottom <= top {
		return image.Rectangle{}
	}
	width := right - left
	for i := top; i < bottom; i++ {
		row := i
		if dy > sy {
			row = bottom - 1 - (i - top)
		}
		copy(frame.scanline(dx+left, dy+row, width), frame.scanline(sx+left, sy+row, width))
	}
	return image.Rect(dx+left, dy+top, dx+right, dy+bottom)
}

func bppToBytes(depth int) int {
	switch depth {
	case 8:
		return 1
	case 15, 16:
		return 2
	case 24:
		return 3
	case 32:
		return 4
	default:
		return 0
	}
}
