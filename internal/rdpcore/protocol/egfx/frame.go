package egfx

import (
	"encoding/binary"
	"time"
)

type frameAck struct {
	id, total, timestamp uint32
	decode, paint        uint16
	qoe                  bool
}

func (h *Handler) writeAcks() {
	defer close(h.writerDone)
	var buffer [20]byte
	for {
		select {
		case <-h.closed:
			return
		case ack := <-h.acks:
			if ack.qoe {
				header(buffer[:], CmdQoEFrameAcknowledge)
				binary.LittleEndian.PutUint32(buffer[8:], ack.id)
				binary.LittleEndian.PutUint32(buffer[12:], ack.timestamp)
				binary.LittleEndian.PutUint16(buffer[16:], ack.decode)
				binary.LittleEndian.PutUint16(buffer[18:], ack.paint)
			} else {
				header(buffer[:], CmdFrameAcknowledge)
				binary.LittleEndian.PutUint32(buffer[8:], 0)
				binary.LittleEndian.PutUint32(buffer[12:], ack.id)
				binary.LittleEndian.PutUint32(buffer[16:], ack.total)
			}
			if err := h.sendFn(buffer[:]); err != nil {
				h.log.Warn("RDP graphics acknowledgement", "error", err)
				return
			}
		}
	}
}

func (h *Handler) queueAck(ack frameAck) {
	select {
	case h.acks <- ack:
	case <-h.closed:
	case <-h.writerDone:
	}
}

func (h *Handler) handleStartFrame(p []byte) {
	if len(p) < 8 {
		return
	}
	h.frameStart = time.Now()
	h.inFrame = true
	h.clearFrameUpdates()
	h.forgetFrameTiles()
}

func (h *Handler) clearFrameUpdates() {
	h.frameDirtyRects = h.frameDirtyRects[:0]
	clear(h.frameH264)
	h.frameH264 = h.frameH264[:0]
}

func (h *Handler) forgetFrameTiles() {
	for _, tiles := range h.frameProgressiveTiles {
		clear(tiles)
	}
}

// Acknowledgements use a bounded FIFO so a busy writer cannot send a later
// frame ahead of one it has not written yet.
func (h *Handler) handleEndFrame(p []byte) {
	if len(p) < 4 {
		return
	}
	frame := binary.LittleEndian.Uint32(p)
	h.inFrame = false
	h.framesDecoded++
	paintStart := time.Now()
	h.queueAck(frameAck{id: frame, total: h.framesDecoded})
	if h.onBeginPaint != nil {
		h.onBeginPaint()
	}
	for _, rect := range h.frameDirtyRects {
		h.emitBitmapRect(rect)
	}
	if h.onH264Frame != nil {
		for _, packet := range h.frameH264 {
			h.onH264Frame(packet)
		}
	}
	if h.onEndPaint != nil {
		h.onEndPaint()
	}
	h.clearFrameUpdates()

	if h.negotiatedCapVersion >= CapVersion10 && !h.frameStart.IsZero() {
		h.queueAck(frameAck{
			id: frame, qoe: true, timestamp: uint32(h.frameStart.UnixMilli()),
			decode: frameTiming(paintStart.Sub(h.frameStart)), paint: frameTiming(time.Since(paintStart)),
		})
	}
	h.frameStart = time.Time{}
}

func frameTiming(diff time.Duration) uint16 {
	if diff < 0 || diff > 65*time.Second {
		return 0
	}
	return uint16(diff.Milliseconds())
}

func (h *Handler) notifyBitmap(id uint16, x, y, width, height int) {
	if h.onBitmap == nil && h.onStridedBitmap == nil || width <= 0 || height <= 0 {
		return
	}
	region := dirtyRect{surfID: id, left: x, top: y, right: x + width, bottom: y + height}
	if !h.inFrame {
		h.emitBitmapRect(region)
		return
	}
	// The union may only cover the same pixels that would be sent separately.
	if n := len(h.frameDirtyRects); n != 0 {
		last := &h.frameDirtyRects[n-1]
		if last.surfID == id {
			if last.top == y && last.bottom == region.bottom && last.left <= region.right && x <= last.right {
				last.left, last.right = min(x, last.left), max(region.right, last.right)
				return
			}
			if last.left == x && last.right == region.right && last.top <= region.bottom && y <= last.bottom {
				last.top, last.bottom = min(y, last.top), max(region.bottom, last.bottom)
				return
			}
		}
	}
	h.frameDirtyRects = append(h.frameDirtyRects, region)
}

func (h *Handler) emitBitmapRect(region dirtyRect) {
	s := h.surfaces[region.surfID]
	if s == nil {
		return
	}
	left, top := max(0, region.left), max(0, region.top)
	width := min(region.right, int(s.Width)) - left
	height := min(region.bottom, int(s.Height)) - top
	if width <= 0 || height <= 0 {
		return
	}
	stride := int(s.Width) * 4
	offset := top*stride + left*4
	origin := h.outputMap[region.surfID]
	x, y := left+origin[0], top+origin[1]
	if h.onStridedBitmap != nil {
		h.onStridedBitmap(s.ID, x, y, width, height, s.Data[offset:], stride)
	}
	if h.onBitmap != nil {
		size := width * height * 4
		if cap(h.callbackBuf) < size {
			h.callbackBuf = make([]byte, size)
		}
		h.callbackBuf = h.callbackBuf[:size]
		copyRows(h.callbackBuf, width*4, 0, s.Data, stride, offset, width*4, height, false)
		h.onBitmap(s.ID, x, y, width, height, h.callbackBuf)
	}
}
