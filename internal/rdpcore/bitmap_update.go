package rdp

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"time"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pdu"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rle"
)

var errBitmapPayload = errors.New("rdp: invalid bitmap payload")

func (c *Client) handleBitmapUpdate(packet []byte, log *slog.Logger) {
	var scratch [8]pdu.BitmapData
	rectangles, err := pdu.DecodeBitmapUpdate(scratch[:0], packet)
	if err != nil {
		log.LogAttrs(context.Background(), slog.LevelError, "bitmap update decode failed", slog.Any("err", err))
		return
	}
	c.processBitmapRects(rectangles)
}

func (c *Client) processBitmapRects(rectangles []pdu.BitmapData) {
	display, damage := c.loadOnBitmap(), c.loadOnDamage()
	if display == nil && damage == nil {
		return
	}
	c.beginPaint()
	defer c.endPaint()
	ctx := context.Background()
	tracing := c.logFp.Enabled(ctx, LevelTrace)
	var started time.Time
	var decoded, skipped int
	if tracing {
		started = time.Now()
	}
	var update BitmapUpdate
	for _, source := range rectangles {
		x, y := int(source.DestLeft), int(source.DestTop)
		width, height, depth := int(source.Width), int(source.Height), int(source.BitsPerPixel)
		w := min(width, int(source.DestRight)+1-x)
		h := min(height, int(source.DestBottom)+1-y)
		bpp := bppToBytes(depth)
		if w < 1 || h < 1 || width > MaxDesktopSize || height > MaxDesktopSize || bpp == 0 {
			continue
		}

		compressed := source.Flags&pdu.BitmapCompression != 0
		var tile *bitmapTile
		var pixels []byte
		var err error
		if compressed && depth == 32 && c.framebuf != nil {
			tile = c.bitmapTiles.find(width, height, source.Data)
			if tile != nil {
				pixels = tile.decoded
			}
		}
		if pixels == nil {
			pixels, err = c.decodeBitmap(source, width, height, depth, bpp)
			if err != nil {
				c.logFp.LogAttrs(ctx, slog.LevelError, "bitmap decompression failed", slog.Any("err", err))
				continue
			}
			decoded++
		}
		stride := width * bpp
		visible := pixels[(height-h)*stride:]
		if fb := c.framebuf; fb != nil {
			if depth == 32 && fb.sameRect32(x, y, w, h, width, visible) {
				if compressed && tile == nil {
					c.bitmapTiles.store(width, height, source.Data, pixels)
				}
				skipped++
				continue
			}
			fb.WriteRectBpp(x, y, w, h, depth, width, visible)
			if damage != nil {
				damage(x, y, w, h)
			}
			if depth == 8 && display != nil {
				c.publishLegacyPixels(display, x, y, w, h)
				continue
			}
		}
		if display == nil {
			continue
		}
		if w != width {
			rowSize := w * bpp
			compact := visible[:rowSize*h]
			if tile != nil || !compressed && depth != 32 {
				c.bitmapScratch = resizeBitmapBuffer(c.bitmapScratch, rowSize*h)
				compact = c.bitmapScratch
			}
			for row := range h {
				copy(compact[row*rowSize:(row+1)*rowSize], visible[row*stride:row*stride+rowSize])
			}
			visible = compact
		}
		update = BitmapUpdate{X: x, Y: y, Width: w, Height: h, BitsPerPixel: depth, Data: visible}
		display(&update)
	}
	if tracing {
		c.logFp.LogAttrs(ctx, LevelTrace, "bitmap batch",
			slog.Int("rects", len(rectangles)), slog.Int("decoded", decoded),
			slog.Int("unchanged", skipped), slog.Duration("total", time.Since(started)))
	}
}

// decodeBitmap returns tightly packed bottom-up pixels. The 32-bit decoder and
// framebuffer use RGBA; the other depths retain their wire pixel format.
func (c *Client) decodeBitmap(r pdu.BitmapData, width, height, depth, bytesPerPixel int) ([]byte, error) {
	source := r.Data
	if r.Flags&pdu.BitmapCompression != 0 {
		if r.Flags&pdu.NoBitmapCompressionHdr == 0 {
			// MS-RDPBCGR TS_CD_HEADER. Some Planar peers omit it with the bit clear.
			if depth != 32 {
				if len(source) < 8 {
					return nil, errBitmapPayload
				}
				size := int(binary.LittleEndian.Uint16(source[2:]))
				source = source[8:]
				if size != 0 && size < len(source) {
					source = source[:size]
				}
			} else if len(source) > 8 && binary.LittleEndian.Uint16(source) == 0 &&
				int(binary.LittleEndian.Uint16(source[2:])) == len(source)-8 {
				source = source[8:]
			}
		}
		var pixels []byte
		var err error
		if depth == 32 {
			pixels, err = rle.DecompressPlanar(c.decompBuf, width, height, source)
		} else {
			pixels, err = rle.DecompressInto(c.decompBuf, width, height, depth, source)
		}
		if err != nil {
			return nil, err
		}
		if len(pixels) != width*height*bytesPerPixel {
			return nil, errBitmapPayload
		}
		c.decompBuf = pixels
		return pixels, nil
	}

	rowBytes := width * bytesPerPixel
	stride := (rowBytes + 3) &^ 3
	switch {
	case len(source) >= stride*height:
	case len(source) == rowBytes*height:
		stride = rowBytes
	default:
		return nil, errBitmapPayload
	}
	if depth != 32 && stride == rowBytes {
		return source[:rowBytes*height], nil
	}
	c.decompBuf = resizeBitmapBuffer(c.decompBuf, rowBytes*height)
	for row := range height {
		dst := c.decompBuf[row*rowBytes : (row+1)*rowBytes]
		src := source[row*stride : row*stride+rowBytes]
		if depth == 32 {
			for col := 0; col < rowBytes; col += 4 {
				dst[col], dst[col+1], dst[col+2], dst[col+3] = src[col+2], src[col+1], src[col], 255
			}
		} else {
			copy(dst, src)
		}
	}
	return c.decompBuf, nil
}

func resizeBitmapBuffer(dst []byte, size int) []byte {
	if size > cap(dst) {
		return make([]byte, size)
	}
	return dst[:size]
}
