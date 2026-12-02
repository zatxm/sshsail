package egfx

import (
	"encoding/binary"
	"image"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rfx"
)

const progressiveTileSize = 64

// The WireToSurface2 header carries the codec context and payload length
// (MS-RDPEGFX 2.2.2.2). The surface holds the persistent differential state.
func (h *Handler) handleWireToSurface2(packet []byte) {
	if len(packet) < 13 {
		return
	}
	id := binary.LittleEndian.Uint16(packet)
	surface := h.surfaces[id]
	if surface == nil || binary.LittleEndian.Uint16(packet[2:]) != CodecProgressive {
		return
	}
	size := binary.LittleEndian.Uint32(packet[9:])
	if uint64(size) > uint64(len(packet)-13) {
		h.log.Warn("truncated progressive surface update", "surface", id)
		return
	}
	regions, err := h.progressive.Decode(packet[13:13+size], uint32(id))
	if err != nil {
		h.log.Warn("progressive surface decode", "surface", id, "error", err)
		return
	}

	// Tiles decoded within this frame can fill another part of the same
	// update. Tiles from older frames must not paint over newer commands.
	if !h.inFrame {
		h.forgetFrameTiles()
	}
	seen := h.frameProgressiveTiles[id]
	if seen == nil {
		seen = make(map[image.Point]uint64)
		h.frameProgressiveTiles[id] = seen
	}
	surfaceBounds := image.Rect(0, 0, int(surface.Width), int(surface.Height))
	stride := int(surface.Width) * 4
	for _, region := range regions {
		h.progressiveRegion++
		tag := h.progressiveRegion
		written := 0
		for i := range region.Tiles {
			tile := &region.Tiles[i]
			key := image.Pt(tile.X, tile.Y)
			if seen[key] != tag {
				seen[key] = tag
				written++
			}
			h.copyProgressiveTile(id, surface, surfaceBounds, stride, region.Rects, *tile)
			tile.Release()
		}
		if written == len(seen) {
			continue
		}
		var bounds image.Rectangle
		for _, rect := range region.Rects {
			bounds = bounds.Union(progressiveRect(rect).Intersect(surfaceBounds))
		}
		h.progressive.CachedTiles(uint32(id), bounds.Min.X, bounds.Min.Y, bounds.Max.X, bounds.Max.Y, func(tile rfx.DecodedTile) {
			if last, ok := seen[image.Pt(tile.X, tile.Y)]; ok && last != tag {
				h.copyProgressiveTile(id, surface, surfaceBounds, stride, region.Rects, tile)
			}
		})
	}
}

func progressiveRect(rect [4]uint16) image.Rectangle {
	return image.Rectangle{Min: image.Pt(int(rect[0]), int(rect[1])), Max: image.Pt(int(rect[2]), int(rect[3]))}
}

func (h *Handler) copyProgressiveTile(id uint16, surface *Surface, surfaceBounds image.Rectangle, stride int, rects [][4]uint16, tile rfx.DecodedTile) {
	tileBounds := image.Rect(tile.X, tile.Y, tile.X+progressiveTileSize, tile.Y+progressiveTileSize).Intersect(surfaceBounds)
	for _, rect := range rects {
		part := tileBounds.Intersect(progressiveRect(rect))
		if part.Empty() {
			continue
		}
		start := ((part.Min.Y-tile.Y)*progressiveTileSize + part.Min.X - tile.X) * 4
		offset := part.Min.Y*stride + part.Min.X*4
		width := part.Dx() * 4
		for range part.Dy() {
			copy(surface.Data[offset:offset+width], tile.Data[start:start+width])
			offset += stride
			start += progressiveTileSize * 4
		}

		h.notifyBitmap(id, part.Min.X, part.Min.Y, part.Dx(), part.Dy())
	}
}
