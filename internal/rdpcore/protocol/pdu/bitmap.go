package pdu

import (
	"encoding/binary"
	"errors"
)

type BitmapData struct {
	DestLeft, DestTop, DestRight, DestBottom uint16
	Width, Height, BitsPerPixel, Flags       uint16
	Data                                     []byte
}

// DecodeBitmapUpdate reads the bitmap data common to fast and slow path
// updates (MS-RDPBCGR 2.2.9.1.1.3.1.2). Pixel bytes alias the input packet.
func DecodeBitmapUpdate(dst []BitmapData, packet []byte) ([]BitmapData, error) {
	const rectHeader = 18
	u16 := binary.LittleEndian.Uint16
	if len(packet) < 4 || u16(packet) != UpdateBitmap {
		return nil, errBitmapUpdate
	}
	count := int(u16(packet[2:]))
	data := packet[4:]
	if count > len(data)/rectHeader {
		return nil, errBitmapUpdate
	}
	if count > cap(dst) {
		dst = make([]BitmapData, count)
	} else {
		dst = dst[:count]
	}
	for i := range dst {
		if len(data) < rectHeader {
			return nil, errBitmapUpdate
		}
		size := int(u16(data[16:]))
		if size > len(data)-rectHeader {
			return nil, errBitmapUpdate
		}
		end := rectHeader + size
		dst[i] = BitmapData{
			DestLeft: u16(data), DestTop: u16(data[2:]),
			DestRight: u16(data[4:]), DestBottom: u16(data[6:]),
			Width: u16(data[8:]), Height: u16(data[10:]),
			BitsPerPixel: u16(data[12:]), Flags: u16(data[14:]),
			Data: data[rectHeader:end:end],
		}
		data = data[end:]
	}
	return dst, nil
}

var errBitmapUpdate = errors.New("invalid bitmap update data")
