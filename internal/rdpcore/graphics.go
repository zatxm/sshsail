package rdp

import (
	"bytes"
	"encoding/binary"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/fastpath"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/mppc"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/nscodec"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pdu"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/pointer"
	"github.com/zatxm/sshsail/internal/rdpcore/protocol/sec"
)

func (c *Client) expandBulk(data []byte, flags byte) ([]byte, bool) {
	if flags&(mppc.FlagCompressed|mppc.FlagReset|mppc.FlagFlush) == 0 {
		return data, true
	}
	if flags&15 > mppc.TypeRDP5 {
		c.logFp.Debug("unnegotiated RDP bulk compression", "flags", flags)
		return nil, false
	}
	decoded, err := c.mppcDecomp.Decompress(data, flags)
	if err != nil {
		c.logFp.Debug("RDP bulk decode failed", "error", err)
	}
	return decoded, err == nil
}

func (c *Client) handleFastPathPDU(action byte, data []byte) error {
	if action&0x80 != 0 && c.crypto != nil {
		flags := sec.Encrypt
		if action&0x40 != 0 {
			flags |= sec.SecureChecksum
		}
		var err error
		if data, err = c.crypto.Decrypt(data, flags); err != nil {
			c.logFp.Debug("RDP fast-path signature or ciphertext refused", "error", err)
			return nil
		}
	}
	if err := c.autodetect.received(len(data)); err != nil {
		return err
	}
	batch, err := fastpath.DecodeUpdates(c.fastUpdates, data)
	c.fastUpdates = batch[:0]
	defer clear(batch)
	if err != nil {
		c.logFp.Debug("RDP fast-path update refused", "error", err)
		return nil
	}
	c.beginPaint()
	defer c.endPaint()
	for _, update := range batch {
		decoded, ok := c.expandBulk(update.Data, update.CompressionFlags)
		if !ok {
			continue
		}
		if part, finished := c.fragments.Accept(update.Code, update.Frag, decoded); finished {
			c.fastOutput(update.Code, part)
		}
	}
	return nil
}

func (c *Client) fastOutput(code byte, data []byte) {
	switch code {
	case fastpath.UpdateOrders:
		c.handleOrders(data, true)
	case fastpath.UpdateBitmap:
		c.handleBitmapUpdate(data, c.logFp)
	case fastpath.UpdatePalette:
		if len(data) >= 2 {
			c.handlePaletteUpdate(data[2:])
		}
	case fastpath.UpdateSurfCmds:
		c.readSurfaceCommands(data)
	case fastpath.UpdatePtrNull:
		c.pointerOutput(pointer.MsgPtrSystem, []byte{0, 0, 0, 0})
	case fastpath.UpdatePtrDefault:
		c.pointerOutput(pointer.MsgPtrSystem, []byte{0, 127, 0, 0})
	case fastpath.UpdatePtrColor:
		c.pointerOutput(pointer.MsgPtrColor, data)
	case fastpath.UpdatePtrNew:
		c.pointerOutput(pointer.MsgPtrNew, data)
	case fastpath.UpdatePtrLarge:
		c.pointerOutput(pointer.MsgPtrLarge, data)
	case fastpath.UpdatePtrCached:
		c.pointerOutput(pointer.MsgPtrCached, data)
	}
}

func (c *Client) handleUpdatePDU(data []byte) {
	if len(data) < 2 {
		return
	}
	switch binary.LittleEndian.Uint16(data) {
	case pdu.UpdateBitmap:
		c.handleBitmapUpdate(data, c.logPdu)
	case pdu.UpdateOrders:
		c.handleOrders(data, false)
	case pdu.UpdatePalette:
		c.handlePaletteUpdate(data[2:])
	}
}

func (c *Client) readSurfaceCommands(data []byte) {
	le := binary.LittleEndian
	for len(data) >= 2 {
		cmd := le.Uint16(data)
		data = data[2:]
		switch cmd {
		case 4: // Frame Marker
			if len(data) < 6 {
				return
			}
			if le.Uint16(data) == 1 {
				_ = c.sendDataPDU(pdu.PDUType2FrameAcknowledge, data[2:6])
			}
			data = data[6:]
		case 1, 6: // Set or Stream Surface Bits
			if len(data) < 20 {
				return
			}
			offset := 20
			if data[9]&1 != 0 {
				offset += 24 // TS_COMPRESSED_BITMAP_HEADER_EX
			}
			size := uint64(le.Uint32(data[16:]))
			if offset > len(data) || size > uint64(len(data)-offset) {
				return
			}
			end := offset + int(size)
			c.surfacePixels(int(le.Uint16(data)), int(le.Uint16(data[2:])), data[8], data[11],
				int(le.Uint16(data[12:])), int(le.Uint16(data[14:])), data[offset:end])
			data = data[end:]
		default:
			return
		}
	}
}

func (c *Client) surfacePixels(x, y int, bpp, codec byte, width, height int, pixels []byte) {
	frame := c.framebuf
	if frame == nil || width < 1 || height < 1 || width > MaxDesktopSize || height > MaxDesktopSize {
		return
	}
	depth := int(bpp)
	switch codec {
	case 1: // negotiated NSCodec
		var err error
		c.decompBuf, c.nscodecBuf, err = nscodec.Decompress(c.decompBuf, c.nscodecBuf, width, height, pixels, c.logFp)
		if err != nil {
			return
		}
		pixels, depth = c.decompBuf, 32
		for alpha := 3; alpha < len(pixels); alpha += 4 {
			pixels[alpha] = 255
		}
	case 0:
	default:
		return
	}
	step := bppToBytes(depth)
	if step == 0 || width*height > len(pixels)/step {
		return
	}
	frame.WriteRectBpp(x, y, width, height, depth, width, pixels)
	c.emitDirtyRect(x, y, width, height)
}

func (c *Client) executeSaveBitmap(s *orders.SaveBitmapState) {
	f := c.framebuf
	l, t, r, b := int(s.Left), int(s.Top), int(s.Right), int(s.Bottom)
	switch s.Action {
	case 0:
		c.desktopSaveBuf.Save(s.Offset, l, t, r, b, f.Pixels, f.Width, f.Height)
	case 1:
		x, y, w, h := c.desktopSaveBuf.Restore(s.Offset, l, t, r, b, f.Pixels, f.Width, f.Height)
		c.emitDirtyRect(x, y, w, h)
	}
}

func (c *Client) handlePaletteUpdate(data []byte) {
	if c.framebuf == nil || len(data) < 6 {
		return
	}
	n := int(min(binary.LittleEndian.Uint32(data[2:]), uint32(len(c.framebuf.Palette)), uint32((len(data)-6)/3)))
	for i := range n {
		copy(c.framebuf.Palette[i][:], data[6+3*i:][:3])
	}
}

func (c *Client) handleSlowPathPointer(data []byte) {
	if len(data) >= 4 {
		c.pointerOutput(binary.LittleEndian.Uint16(data), data[4:])
	}
}

func (c *Client) pointerOutput(kind uint16, data []byte) {
	publish := c.loadOnPointer()
	if publish == nil && kind != pointer.MsgPtrColor && kind != pointer.MsgPtrNew && kind != pointer.MsgPtrLarge {
		return
	}
	var decoder func() (pointer.PointerUpdate, []byte, error)
	switch kind {
	case pointer.MsgPtrSystem:
		system, err := pointer.DecodeSystem(data)
		if err == nil {
			update := PointerUpdate{Type: PointerDefault}
			if system == pointer.SystemPtrNull {
				update.Type = PointerNull
			}
			publish(&update)
		}
		return
	case pointer.MsgPtrCached:
		index, err := pointer.DecodeCached(data)
		if err == nil {
			var update *PointerUpdate
			if int(index) < len(c.pointerCache) {
				update = c.pointerCache[index]
			}
			if update == nil {
				update = &PointerUpdate{Type: PointerCached, CacheIndex: index}
			}
			publish(update)
		}
		return
	case pointer.MsgPtrColor:
		decoder = func() (pointer.PointerUpdate, []byte, error) {
			return pointer.DecodeColorPointer(c.logPtr, c.pointerBuf, data)
		}
	case pointer.MsgPtrNew:
		decoder = func() (pointer.PointerUpdate, []byte, error) {
			return pointer.DecodeNewPointer(c.logPtr, c.pointerBuf, data)
		}
	case pointer.MsgPtrLarge:
		decoder = func() (pointer.PointerUpdate, []byte, error) {
			return pointer.DecodeLargePointer(c.logPtr, c.pointerBuf, data)
		}
	default:
		return
	}
	shape, work, err := decoder()
	if err != nil {
		return
	}
	c.pointerBuf = work
	update := &PointerUpdate{Type: PointerShape, CacheIndex: shape.CacheIndex,
		HotSpotX: shape.HotSpotX, HotSpotY: shape.HotSpotY, Width: shape.Width, Height: shape.Height,
		Data: bytes.Clone(shape.Data)}
	if int(update.CacheIndex) < len(c.pointerCache) {
		c.pointerCache[update.CacheIndex] = update
	}
	if publish != nil {
		publish(update)
	}
}
