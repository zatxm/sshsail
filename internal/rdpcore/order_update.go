package rdp

import (
	"encoding/binary"
	"image"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
)

// OnDamage reports changed screen coordinates. Callers that draw from the
// framebuffer can avoid a separate tightly packed copy of every bitmap.
func (c *Client) OnDamage(fn func(x, y, width, height int)) {
	c.cbMu.Lock()
	c.onDamage = fn
	c.cbMu.Unlock()
}

func (c *Client) loadOnDamage() func(int, int, int, int) {
	c.cbMu.RLock()
	defer c.cbMu.RUnlock()
	return c.onDamage
}

func (c *Client) handleOrders(packet []byte, fast bool) {
	header, countOffset := 8, 4
	if fast {
		header, countOffset = 2, 0
	}
	if len(packet) < header {
		return
	}
	count := int(binary.LittleEndian.Uint16(packet[countOffset:]))
	c.beginPaint()
	defer c.endPaint()
	c.orderState.DebugBailReason = ""
	orders.DecodeOrders(&c.orderState, packet[header:], count, c.executeOrder)
	if why := c.orderState.DebugBailReason; why != "" {
		c.logPdu.Warn("RDP drawing order decode", "reason", why, "count", count)
	}
}

func (c *Client) executeOrder(state *orders.DecoderState, order *orders.Order) {
	if order.IsSecondary {
		c.storeDrawingOrder(order)
		return
	}
	if c.framebuf == nil {
		return
	}
	c.clipActive = order.HasBounds
	if order.HasBounds {
		c.clipLeft, c.clipTop = int(state.Bounds.Left), int(state.Bounds.Top)
		c.clipRight, c.clipBottom = int(state.Bounds.Right), int(state.Bounds.Bottom)
	}
	switch order.Type {
	case orders.OrderDstBlt:
		s := &state.DstBlt
		c.paintBlt(orderRect(s.Left, s.Top, s.Width, s.Height), s.Rop, nil, image.Point{}, whiteBrush(), false)
	case orders.OrderPatBlt:
		s := &state.PatBlt
		if s.BrushStyle == 1 && s.Rop != 0 && s.Rop != 255 {
			return
		}
		b := c.makeBltBrush(s.BrushOrgX, s.BrushOrgY, s.BrushStyle, s.BrushHatch, s.BrushExtra, s.ForeColor, s.BackColor)
		c.paintBlt(orderRect(s.Left, s.Top, s.Width, s.Height), s.Rop, nil, image.Point{}, b, false)
	case orders.OrderScrBlt:
		s := &state.ScrBlt
		rect := orderRect(s.Left, s.Top, s.Width, s.Height)
		src := image.Pt(int(s.SrcLeft), int(s.SrcTop))
		frame := sourceRaster{c.framebuf.Pixels, c.framebuf.bounds().Size()}
		c.paintBlt(rect, s.Rop, &frame, src, whiteBrush(), true)
	case orders.OrderMemBlt:
		s := &state.MemBlt
		c.paintCached(s.CacheID, s.CacheIndex, orderRect(s.Left, s.Top, s.Width, s.Height),
			image.Pt(int(s.SrcLeft), int(s.SrcTop)), s.Rop, whiteBrush())
	case orders.OrderMem3Blt:
		s := &state.Mem3Blt
		b := c.makeBltBrush(s.BrushOrgX, s.BrushOrgY, s.BrushStyle, s.BrushHatch, s.BrushExtra, s.ForeColor, s.BackColor)
		c.paintCached(s.CacheID, s.CacheIndex, orderRect(s.Left, s.Top, s.Width, s.Height),
			image.Pt(int(s.SrcLeft), int(s.SrcTop)), s.Rop, b)
	case orders.OrderOpaqueRect:
		s := &state.OpaqueRect
		color := uint32(s.ColorR) | uint32(s.ColorG)<<8 | uint32(s.ColorB)<<16
		b := bltBrush{solid: true, color: c.orderColor(color)}
		c.paintBlt(orderRect(s.Left, s.Top, s.Width, s.Height), 0xf0, nil, image.Point{}, b, false)
	case orders.OrderGlyphIndex, orders.OrderFastIndex, orders.OrderFastGlyph:
		c.paintGlyph(state, order.Type)
	case orders.OrderLineTo, orders.OrderPolyline, orders.OrderPolygonSC, orders.OrderPolygonCB, orders.OrderEllipseSC, orders.OrderEllipseCB:
		c.paintShape(state, order.Type)
	case orders.OrderSaveBitmap:
		c.executeSaveBitmap(&state.SaveBitmap)
	}
}

func (c *Client) storeDrawingOrder(order *orders.Order) {
	flags, bytes := order.ExtraFlags, order.SecData
	switch order.SecondaryType {
	case orders.SecondaryCacheGlyph:
		orders.DecodeCacheGlyph(&c.glyphCache, bytes)
	case orders.SecondaryBitmapUncompressed, orders.SecondaryCacheBitmap:
		c.decompBuf = orders.DecodeCacheBitmapV1(&c.bitmapCache, flags, bytes, order.SecondaryType == orders.SecondaryCacheBitmap, c.decompBuf, c.palette())
	case orders.SecondaryBitmapUncompV2, orders.SecondaryBitmapCompV2:
		c.decompBuf = orders.DecodeCacheBitmapV2(&c.bitmapCache, flags, bytes, order.SecondaryType == orders.SecondaryBitmapCompV2, c.decompBuf, c.palette())
	case orders.SecondaryCacheBrush:
		orders.DecodeCacheBrush(&c.brushCache, bytes, c.serverBpp, c.palette())
	}
}

func (c *Client) emitDirtyRect(x, y, w, h int) {
	if c.framebuf == nil {
		return
	}
	x, y, w, h = c.framebuf.clipRect(x, y, w, h)
	if w == 0 || h == 0 {
		return
	}
	if fn := c.loadOnDamage(); fn != nil {
		fn(x, y, w, h)
	}
	if fn := c.loadOnBitmap(); fn != nil {
		c.publishLegacyPixels(fn, x, y, w, h)
	}
}

func (c *Client) publishLegacyPixels(fn func(*BitmapUpdate), x, y, width, height int) {
	if c.framebuf == nil || width <= 0 || height <= 0 {
		return
	}
	c.scrBltBuf = resizeBitmapBuffer(c.scrBltBuf, width*height*4)
	if c.framebuf.ReadRect(c.scrBltBuf, x, y, width, height) == width*height*4 {
		fn(&BitmapUpdate{X: x, Y: y, Width: width, Height: height, BitsPerPixel: 32, Data: c.scrBltBuf})
	}
}
