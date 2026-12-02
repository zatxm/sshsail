package pdu

import "encoding/binary"

const (
	InputSynchronize uint16 = 0
	InputScancode    uint16 = 4
	InputUnicode     uint16 = 5
	InputMouse       uint16 = 0x8001

	KbdFlagsExtended uint16 = 0x0100
	KbdFlagsDown     uint16 = 0x4000
	KbdFlagsRelease  uint16 = 0x8000

	PtrFlagsWheelNegative uint16 = 0x0100
	PtrFlagsWheel         uint16 = 0x0200
	PtrFlagsHWheel        uint16 = 0x0400
	PtrFlagsMove          uint16 = 0x0800
	PtrFlagsButton1       uint16 = 0x1000
	PtrFlagsButton2       uint16 = 0x2000
	PtrFlagsButton3       uint16 = 0x4000
	PtrFlagsDown          uint16 = 0x8000

	SingleInputSize = 16
)

// WriteInputEvent writes one slow-path input event in the supplied packet.
func WriteInputEvent(wire *[SingleInputSize]byte, kind, flags, value, extra uint16) {
	put := binary.LittleEndian.PutUint16
	clear(wire[:8]) // input header padding and eventTime
	wire[0] = 1
	put(wire[8:], kind)
	put(wire[10:], flags)
	put(wire[12:], value)
	put(wire[14:], extra)
}
