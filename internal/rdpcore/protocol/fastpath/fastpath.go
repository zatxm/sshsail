package fastpath

import (
	"encoding/binary"
	"errors"
)

const (
	UpdateOrders      = 0
	UpdateBitmap      = 1
	UpdatePalette     = 2
	UpdateSynchronize = 3
	UpdateSurfCmds    = 4
	UpdatePtrNull     = 5
	UpdatePtrDefault  = 6
	UpdatePtrPosition = 8
	UpdatePtrColor    = 9
	UpdatePtrCached   = 10
	UpdatePtrNew      = 11
	UpdatePtrLarge    = 12
)

const (
	FragSingle = iota
	FragLast
	FragFirst
	FragNext
)

type Update struct {
	Data                         []byte
	Code, Frag, CompressionFlags byte
}

var errShortUpdate = errors.New("truncated RDP fast-path update")

// DecodeUpdates validates the entire TS_FP_UPDATE array before publishing
// any entries. Decoded payloads borrow the network packet storage.
func DecodeUpdates(dst []Update, input []byte) ([]Update, error) {
	dst = dst[:0]
	for len(input) > 0 {
		header := input[0]
		flagsAt, sizeAt := 0, 1
		if header&0x80 != 0 {
			flagsAt, sizeAt = 1, 2
		}
		body := sizeAt + 2
		if len(input) < body {
			clear(dst)
			return dst[:0], errShortUpdate
		}
		end := body + int(binary.LittleEndian.Uint16(input[sizeAt:body]))
		if end > len(input) {
			clear(dst)
			return dst[:0], errShortUpdate
		}
		update := Update{Code: header & 15, Frag: header >> 4 & 3, Data: input[body:end:end]}
		if flagsAt != 0 {
			update.CompressionFlags = input[flagsAt]
		}
		dst = append(dst, update)
		input = input[end:]
	}
	return dst, nil
}

const maxFragmentBytes = 64 << 20

// Fragments retains an incomplete update across packet boundaries.
type Fragments struct {
	active bool
	code   byte
	data   []byte
}

func (f *Fragments) Accept(code, part byte, payload []byte) ([]byte, bool) {
	switch part {
	case FragSingle:
		return payload, true
	case FragFirst:
		f.reset()
		f.active, f.code = true, code
	case FragNext, FragLast:
		if !f.active || f.code != code {
			f.reset()
			return nil, false
		}
	default:
		return nil, false
	}
	if len(payload) > maxFragmentBytes-len(f.data) {
		f.data, f.active = nil, false
		return nil, false
	}
	f.data = append(f.data, payload...)
	if part == FragLast {
		assembled := f.data
		f.reset()
		return assembled, true
	}
	return nil, false
}

func (f *Fragments) reset() {
	f.active = false
	if cap(f.data) > 4<<20 {
		f.data = nil
	} else {
		f.data = f.data[:0]
	}
}
