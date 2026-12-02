package cliprdr

import (
	"bytes"
	"encoding/binary"
	"errors"
)

const (
	pduHeaderSize               = 8
	shortFormatEntrySize        = 36
	asciiFormatNames     uint16 = 4
)

type FormatListEntry struct {
	FormatID   uint32
	FormatName string
}

var errWire = errors.New("RDP clipboard: inconsistent message length")

func wirePDU(kind, flags uint16, size int) []byte {
	out := make([]byte, pduHeaderSize+size)
	binary.LittleEndian.PutUint16(out, kind)
	binary.LittleEndian.PutUint16(out[2:], flags)
	binary.LittleEndian.PutUint32(out[4:], uint32(size))
	return out
}

func encodePDU(kind, flags uint16, body []byte) []byte {
	wire := wirePDU(kind, flags, len(body))
	copy(wire[pduHeaderSize:], body)
	return wire
}

func decodePDU(wire []byte) (kind, flags uint16, payload []byte, err error) {
	if len(wire) < pduHeaderSize {
		return 0, 0, nil, errWire
	}
	size := uint64(binary.LittleEndian.Uint32(wire[4:]))
	if size > uint64(len(wire)-pduHeaderSize) {
		return 0, 0, nil, errWire
	}
	end := pduHeaderSize + int(size)
	return binary.LittleEndian.Uint16(wire), binary.LittleEndian.Uint16(wire[2:]), wire[pduHeaderSize:end:end], nil
}

func encodeCapsPDU(version, flags uint32) []byte {
	wire := wirePDU(CBClipCaps, 0, 16)
	body := wire[pduHeaderSize:]
	binary.LittleEndian.PutUint16(body, 1)
	binary.LittleEndian.PutUint16(body[4:], CBCapsGeneral)
	binary.LittleEndian.PutUint16(body[6:], 12)
	binary.LittleEndian.PutUint32(body[8:], version)
	binary.LittleEndian.PutUint32(body[12:], flags)
	return wire
}

func decodeCapsPDU(body []byte) (version, flags uint32, err error) {
	if len(body) < 4 {
		return 0, 0, errWire
	}
	u16 := binary.LittleEndian.Uint16
	count := u16(body)
	body = body[4:]
	for range count {
		if len(body) < 4 {
			return 0, 0, errWire
		}
		n := int(u16(body[2:]))
		if n < 4 || n > len(body) {
			return 0, 0, errWire
		}
		if u16(body) == CBCapsGeneral {
			if n < 12 || version != 0 {
				return 0, 0, errWire
			}
			version = binary.LittleEndian.Uint32(body[4:])
			flags = binary.LittleEndian.Uint32(body[8:])
		}
		body = body[n:]
	}
	return version, flags, nil
}

func encodeFormatList(formats []FormatListEntry, longNames bool) []byte {
	if !longNames {
		wire := wirePDU(CBFormatList, asciiFormatNames, shortFormatEntrySize*len(formats))
		for i, entry := range formats {
			body := wire[pduHeaderSize+shortFormatEntrySize*i:]
			binary.LittleEndian.PutUint32(body, entry.FormatID)
			copy(body[4:shortFormatEntrySize-1], entry.FormatName)
		}
		return wire
	}
	wire := make([]byte, pduHeaderSize, pduHeaderSize+len(formats)*16)
	binary.LittleEndian.PutUint16(wire, CBFormatList)
	for _, entry := range formats {
		wire = binary.LittleEndian.AppendUint32(wire, entry.FormatID)
		for _, r := range entry.FormatName {
			wire = appendUTF16(wire, r)
		}
		wire = append(wire, 0, 0)
	}
	binary.LittleEndian.PutUint32(wire[4:], uint32(len(wire)-pduHeaderSize))
	return wire
}

func decodeFormatList(body []byte, longNames bool, flags uint16) ([]FormatListEntry, error) {
	var formats []FormatListEntry
	if longNames {
		// Windows may send a single zero byte for an empty clipboard.
		if len(body) == 1 && body[0] == 0 {
			return nil, nil
		}
		for len(body) > 0 {
			if len(body) < 6 {
				return nil, errWire
			}
			nameEnd := findUTF16End(body[4:])
			if nameEnd < 0 {
				return nil, errWire
			}
			end := 4 + nameEnd
			formats = append(formats, FormatListEntry{
				FormatID:   binary.LittleEndian.Uint32(body),
				FormatName: utf16String(body[4:end]),
			})
			body = body[end+2:]
		}
		return formats, nil
	}
	if len(body)%shortFormatEntrySize != 0 {
		return nil, errWire
	}
	for len(body) != 0 {
		name := body[4:shortFormatEntrySize]
		var label string
		if flags&asciiFormatNames != 0 {
			if n := bytes.IndexByte(name, 0); n >= 0 {
				name = name[:n]
			}
			label = string(name)
		} else {
			if n := findUTF16End(name); n >= 0 {
				name = name[:n]
			}
			label = utf16String(name)
		}
		formats = append(formats, FormatListEntry{FormatID: binary.LittleEndian.Uint32(body), FormatName: label})
		body = body[shortFormatEntrySize:]
	}
	return formats, nil
}

func encodeFormatDataRequest(id uint32) []byte {
	wire := wirePDU(CBFormatDataRequest, 0, 4)
	binary.LittleEndian.PutUint32(wire[pduHeaderSize:], id)
	return wire
}

func encodeFormatDataResponse(ok bool, data []byte) []byte {
	if !ok {
		return wirePDU(CBFormatDataResponse, CBResponseFail, 0)
	}
	return encodePDU(CBFormatDataResponse, CBResponseOK, data)
}
