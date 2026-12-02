package egfx

import (
	"encoding/binary"
	"image"
)

func surfaceBounds(surface *Surface) image.Rectangle {
	return image.Rect(0, 0, int(surface.Width), int(surface.Height))
}

func readPoint(wire []byte) image.Point {
	return image.Pt(int(binary.LittleEndian.Uint16(wire)), int(binary.LittleEndian.Uint16(wire[2:])))
}

func readRect(wire []byte) image.Rectangle {
	return image.Rectangle{Min: readPoint(wire), Max: readPoint(wire[4:])}
}

func (h *Handler) handleCreateSurface(p []byte) {
	if len(p) < 7 {
		return
	}
	id := binary.LittleEndian.Uint16(p)
	width := binary.LittleEndian.Uint16(p[2:])
	height := binary.LittleEndian.Uint16(p[4:])
	size := int64(width) * int64(height) * 4
	old := h.surfaces[id]
	used := h.surfaceBytes
	if old != nil {
		used -= len(old.Data)
	}
	if size == 0 || size > int64(maxSurfaceBytes-used) || old == nil && len(h.surfaces) >= 256 {
		h.log.Warn("RDP graphics surface exceeds its bounds or budget", "surface", id, "width", width, "height", height)
		return
	}
	var pixels []byte
	if old != nil && int(size) == len(old.Data) {
		pixels = old.Data
	} else {
		pixels = make([]byte, int(size))
	}
	fillPixels(pixels, 0xffffffff)
	h.surfaceBytes = used + len(pixels)
	h.surfaces[id] = &Surface{ID: id, Width: width, Height: height, Data: pixels}
}

func (h *Handler) handleDeleteSurface(p []byte) {
	if len(p) < 2 {
		return
	}
	id := binary.LittleEndian.Uint16(p)
	if old := h.surfaces[id]; old != nil {
		h.surfaceBytes -= len(old.Data)
		delete(h.surfaces, id)
	}
	delete(h.outputMap, id)
	delete(h.frameProgressiveTiles, id)
	h.progressive.ClearContext(uint32(id))
}

func fillPixels(dst []byte, rgba uint32) {
	binary.LittleEndian.PutUint32(dst, rgba)
	for n := 4; n < len(dst); {
		n += copy(dst[n:], dst[:n])
	}
}

func (h *Handler) handleSolidFill(p []byte) {
	if len(p) < 8 {
		return
	}
	id := binary.LittleEndian.Uint16(p)
	surface := h.surfaces[id]
	count := int(binary.LittleEndian.Uint16(p[6:]))
	if surface == nil || len(p[8:])/8 < count {
		return
	}
	color := uint32(p[4]) | uint32(p[3])<<8 | uint32(p[2])<<16 | 0xff000000
	bounds := surfaceBounds(surface)
	stride := bounds.Dx() * 4
	for i := range count {
		rect := readRect(p[8+i*8:]).Intersect(bounds)
		if rect.Empty() {
			continue
		}
		start := rect.Min.Y*stride + rect.Min.X*4
		width := rect.Dx() * 4
		line := surface.Data[start:][:width]
		fillPixels(line, color)
		for y := 1; y < rect.Dy(); y++ {
			copy(surface.Data[start+y*stride:][:width], line)
		}
		h.notifyBitmap(id, rect.Min.X, rect.Min.Y, rect.Dx(), rect.Dy())
	}
}

// copyRows copies matching rectangles in two RGBA planes. When the planes
// alias, a downward move must copy the bottom row first.
func copyRows(dst []byte, dstStride, to int, src []byte, srcStride, from int, width, height int, backwards bool) {
	if width == dstStride && width == srcStride {
		copy(dst[to:][:width*height], src[from:][:width*height])
		return
	}
	if backwards {
		to += (height - 1) * dstStride
		from += (height - 1) * srcStride
		dstStride = -dstStride
		srcStride = -srcStride
	}
	for range height {
		copy(dst[to:][:width], src[from:][:width])
		to += dstStride
		from += srcStride
	}
}

func (h *Handler) handleSurfaceToSurface(p []byte) {
	if len(p) < 14 {
		return
	}
	from, to := binary.LittleEndian.Uint16(p), binary.LittleEndian.Uint16(p[2:])
	src, dst := h.surfaces[from], h.surfaces[to]
	rect := readRect(p[4:12])
	destinations := int(binary.LittleEndian.Uint16(p[12:]))
	points := p[14:]
	if src == nil || dst == nil || rect.Empty() || !rect.In(surfaceBounds(src)) || destinations > len(points)/4 {
		return
	}

	stride := int(src.Width) * 4
	srcOffset := rect.Min.Y*stride + rect.Min.X*4
	pixels := src.Data
	aliased := src == dst
	if aliased && destinations > 1 {
		// Preserve the original source only when an early write changes it.
		for i := range destinations - 1 {
			pt := readPoint(points[i*4:])
			covered := image.Rectangle{Min: pt, Max: pt.Add(rect.Size())}.Intersect(surfaceBounds(dst))
			if pt != rect.Min && covered.Overlaps(rect) {
				width := rect.Dx() * 4
				pixels = make([]byte, width*rect.Dy())
				copyRows(pixels, width, 0, src.Data, stride, srcOffset, width, rect.Dy(), false)
				srcOffset, stride, aliased = 0, width, false
				break
			}
		}
	}
	for i := range destinations {
		pt := readPoint(points[i*4:])
		bottomUp := aliased && pt.Y > rect.Min.Y
		h.pasteSurface(dst, pt, pixels, stride, srcOffset, rect.Size(), bottomUp)
	}
}

func (h *Handler) pasteSurface(dst *Surface, position image.Point, data []byte, stride, offset int, size image.Point, bottomUp bool) {
	target := image.Rectangle{Min: position, Max: position.Add(size)}
	visible := target.Intersect(surfaceBounds(dst))
	if visible.Empty() {
		return
	}
	clipped := visible.Min.Sub(position)
	start := offset + clipped.Y*stride + clipped.X*4
	dstStride := int(dst.Width) * 4
	end := visible.Min.Y*dstStride + visible.Min.X*4
	copyRows(dst.Data, dstStride, end, data, stride, start, visible.Dx()*4, visible.Dy(), bottomUp)
	h.notifyBitmap(dst.ID, visible.Min.X, visible.Min.Y, visible.Dx(), visible.Dy())
}

func (h *Handler) handleSurfaceToCache(p []byte) {
	if len(p) < 20 {
		return
	}
	surface := h.surfaces[binary.LittleEndian.Uint16(p)]
	slot := binary.LittleEndian.Uint16(p[10:])
	rect := readRect(p[12:])
	if surface == nil || rect.Empty() || !rect.In(surfaceBounds(surface)) {
		return
	}
	width := rect.Dx() * 4
	bytes := width * rect.Dy()
	if bytes > maxCacheBytes {
		return
	}

	entry := h.cache[slot]
	h.evictCache(slot)
	for len(h.cache) >= maxCacheEntries || bytes > maxCacheBytes-h.cacheBytes {
		for victim := range h.cache {
			h.evictCache(victim)
			break
		}
	}

	if entry == nil {
		entry = new(cacheEntry)
	}
	if len(entry.data) != bytes {
		entry.data = make([]byte, bytes)
	}
	entry.width, entry.height = rect.Dx(), rect.Dy()
	stride := int(surface.Width) * 4
	offset := rect.Min.Y*stride + rect.Min.X*4
	copyRows(entry.data, width, 0, surface.Data, stride, offset, width, rect.Dy(), false)
	h.cache[slot] = entry
	h.cacheBytes += bytes
}

func (h *Handler) handleCacheToSurface(p []byte) {
	if len(p) < 6 {
		return
	}
	entry := h.cache[binary.LittleEndian.Uint16(p)]
	dst := h.surfaces[binary.LittleEndian.Uint16(p[2:])]
	n := int(binary.LittleEndian.Uint16(p[4:]))
	if entry == nil || dst == nil || n > len(p[6:])/4 {
		return
	}
	size := image.Pt(entry.width, entry.height)
	for i := range n {
		h.pasteSurface(dst, readPoint(p[6+i*4:]), entry.data, entry.width*4, 0, size, false)
	}
}

func (h *Handler) handleEvictCacheEntry(p []byte) {
	if len(p) >= 2 {
		h.evictCache(binary.LittleEndian.Uint16(p))
	}
}

func (h *Handler) evictCache(slot uint16) {
	if entry := h.cache[slot]; entry != nil {
		h.cacheBytes -= len(entry.data)
		delete(h.cache, slot)
	}
}
