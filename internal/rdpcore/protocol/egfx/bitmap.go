package egfx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/rle"
)

// WireToSurface1 carries a bitmap and its destination rectangle (MS-RDPEGFX
// 2.2.2.1). Tile coordinates from a RemoteFX stream are relative to that rect.
func (h *Handler) handleWireToSurface1(p []byte) {
	const header = 17
	if len(p) < header {
		return
	}
	id := binary.LittleEndian.Uint16(p)
	s := h.surfaces[id]
	target := readRect(p[5:13])
	payloadSize := binary.LittleEndian.Uint32(p[13:])
	if s == nil || target.Empty() || !target.In(surfaceBounds(s)) || uint64(payloadSize) > uint64(len(p)-header) {
		return
	}
	wire := p[header : header+payloadSize]
	codec := binary.LittleEndian.Uint16(p[2:])
	size := target.Size()
	stride := int(s.Width) * 4
	offset := target.Min.Y*stride + target.Min.X*4

	switch codec {
	case CodecUncompressed:
		rowBytes := size.X * 4
		if len(wire)/rowBytes < size.Y {
			return
		}
		for y := range size.Y {
			dst := s.Data[offset+y*stride:][:rowBytes]
			bg := wire[y*rowBytes:][:rowBytes]
			opaqueRGBA(dst, bg)
		}
		h.notifyBitmap(id, target.Min.X, target.Min.Y, size.X, size.Y)
	case CodecRemoteFX:
		err := h.remotefx.Decode(wire, func(x, y, w, height int, data []byte, srcStride int) {
			pos := target.Min.Add(image.Pt(x, y))
			pixels := (image.Rectangle{Min: pos, Max: pos.Add(image.Pt(w, height))}).Intersect(target)
			if pixels.Empty() {
				return
			}
			from := pixels.Min.Sub(pos)
			src := from.Y*srcStride + from.X*4
			dst := pixels.Min.Y*stride + pixels.Min.X*4
			copyRows(s.Data, stride, dst, data, srcStride, src, pixels.Dx()*4, pixels.Dy(), false)
			h.notifyBitmap(id, pixels.Min.X, pixels.Min.Y, pixels.Dx(), pixels.Dy())
		})
		if err != nil {
			h.log.Warn("RemoteFX surface bitmap", "error", err)
		}
	case CodecAVC420, CodecAVC444, CodecAVC444v2:
		h.decodeAVC(s.ID, target, codec, wire)
	case CodecPlanar, CodecClearCodec:
		var err error
		if codec == CodecPlanar {
			h.codecBuf, err = rle.DecompressPlanar(h.codecBuf[:0], size.X, size.Y, wire)
		} else if h.clearcodec != nil {
			h.codecBuf, err = h.clearcodec.Decompress(h.codecBuf[:0], size.X, size.Y, wire)
		} else {
			return
		}
		if err != nil {
			h.log.Warn("RDP surface bitmap", "codec", codec, "error", err)
			return
		}
		if len(h.codecBuf) >= size.X*size.Y*4 {
			h.pasteSurface(s, target.Min, h.codecBuf, size.X*4, 0, size, false)
		}
	default:
		h.log.Debug("unsupported RDP surface codec", "codec", codec)
	}
}

func opaqueRGBA(dst, src []byte) {
	for i := 0; i < len(dst); i += 4 {
		input, output := src[i:][:4], dst[i:][:4]
		output[0], output[1], output[2], output[3] = input[2], input[1], input[0], 255
	}
}

// An AVC420 stream encodes a count, an array of rectangles, an array of
// quantizer pairs, and the bitstream (MS-RDPEGFX 2.2.4.4).
func avcStream(body []byte) ([]H264Region, []byte, error) {
	if len(body) < 4 {
		return nil, nil, errors.New("missing AVC region count")
	}
	count := binary.LittleEndian.Uint32(body)
	content := body[4:]
	if uint64(count) > uint64(len(content)/10) {
		return nil, nil, errors.New("truncated AVC region metadata")
	}
	regions := make([]H264Region, int(count))
	rects, tail := content[:8*int(count)], content[8*int(count):]
	for i := range regions {
		shape := rects[i*8:][:8]
		regions[i] = H264Region{
			Left: binary.LittleEndian.Uint16(shape), Top: binary.LittleEndian.Uint16(shape[2:]),
			Right: binary.LittleEndian.Uint16(shape[4:]), Bottom: binary.LittleEndian.Uint16(shape[6:]),
			QPVal: tail[i*2], QualityVal: tail[i*2+1],
		}
	}
	return regions, tail[2*int(count):], nil
}

func (h *Handler) decodeAVC(id uint16, rect image.Rectangle, codec uint16, wire []byte) {
	if h.onH264Frame == nil {
		return
	}
	streams := [2][]byte{wire, nil}
	modes := [2]byte{0, 0}
	streamCount := 1
	if codec != CodecAVC420 {
		if len(wire) < 4 {
			return
		}
		control := binary.LittleEndian.Uint32(wire)
		content := wire[4:]
		switch mode := byte(control >> 30); mode {
		case 0:
			first := int(control & 0x3fffffff)
			if first < 4 || first > len(content) {
				return
			}
			streams = [2][]byte{content[:first], content[first:]}
			modes, streamCount = [2]byte{1, 2}, 2
		case 1, 2:
			streams[0], modes[0] = content, mode
		default:
			return
		}
	}

	// Assemble both layers before publishing either one.
	var frames [2]*H264Frame
	origin := h.outputMap[id]
	for i := range streamCount {
		regions, nal, err := avcStream(streams[i])
		if err != nil {
			h.log.Warn("RDP AVC surface bitmap", "error", err)
			return
		}
		frames[i] = &H264Frame{
			SurfaceID: id, CodecMode: modes[i], AVC444v2: codec == CodecAVC444v2,
			Left: rect.Min.X, Top: rect.Min.Y, Right: rect.Max.X, Bottom: rect.Max.Y,
			OutputOriginX: origin[0], OutputOriginY: origin[1], Regions: regions,
			NALData: bytes.Clone(nal),
		}
	}
	if h.inFrame {
		h.frameH264 = append(h.frameH264, frames[:streamCount]...)
	} else {
		for _, frame := range frames[:streamCount] {
			h.onH264Frame(frame)
		}
	}
}
