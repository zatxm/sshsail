// Package pdu handles RDP Share Control and slow-path Share Data messages.
package pdu

import (
	"encoding/binary"
	"errors"
	"math"
)

const (
	TypeDemandActive  uint16 = 0x11
	TypeConfirmActive uint16 = 0x13
	TypeDeactivateAll uint16 = 0x16
	TypeData          uint16 = 0x17

	PDUType2Update              uint8 = 2
	PDUType2Control             uint8 = 20
	PDUType2Pointer             uint8 = 27
	PDUType2Input               uint8 = 28
	PDUType2Synchronize         uint8 = 31
	PDUType2RefreshRect         uint8 = 33
	PDUType2SuppressOutput      uint8 = 35
	PDUType2SaveSessionInfo     uint8 = 38
	PDUType2FontList            uint8 = 39
	PDUType2FontMap             uint8 = 40
	PDUType2SetErrorInfo        uint8 = 47
	PDUType2AutoReconnectStatus uint8 = 50
	PDUType2FrameAcknowledge    uint8 = 56

	UpdateOrders           uint16 = 0
	UpdateBitmap           uint16 = 1
	UpdatePalette          uint16 = 2
	BitmapCompression      uint16 = 1
	NoBitmapCompressionHdr uint16 = 0x0400

	ControlRequestControl uint16 = 1
	ControlCooperate      uint16 = 4

	shareControlSize  = 6
	ShareDataOverhead = shareControlSize + 12
)

var errSharePacket = errors.New("RDP: invalid share PDU length")

type ShareControlHeader struct {
	TotalLength        int
	PDUType, PDUSource uint16
}

// DecodeShareControlHeader returns the PDU body bounded by totalLength.
// Legacy servers can send a Deactivate All PDU without a source field.
func DecodeShareControlHeader(wire []byte) (ShareControlHeader, []byte, error) {
	if len(wire) < 4 {
		return ShareControlHeader{}, nil, errSharePacket
	}
	u16 := binary.LittleEndian.Uint16
	n, kind := int(u16(wire)), u16(wire[2:])
	if n > len(wire) || (n < shareControlSize && !(n == 4 && kind&15 == TypeDeactivateAll&15)) {
		return ShareControlHeader{}, nil, errSharePacket
	}
	h := ShareControlHeader{TotalLength: n, PDUType: kind}
	if n == 4 {
		return h, nil, nil
	}
	h.PDUSource = u16(wire[4:])
	return h, wire[shareControlSize:n:n], nil
}

type DemandActive struct {
	ShareID            uint32
	NumberCapabilities uint16
	CapabilitySets     []byte
}

// DecodeDemandActive reads the declared capability set area, excluding padding
// and the optional session identifier (MS-RDPBCGR 2.2.1.13.1.1).
func DecodeDemandActive(body []byte) (DemandActive, error) {
	if len(body) < 12 {
		return DemandActive{}, errSharePacket
	}
	u16 := binary.LittleEndian.Uint16
	start := 8 + int(u16(body[4:]))
	size := int(u16(body[6:]))
	if size < 4 || start+size > len(body) {
		return DemandActive{}, errSharePacket
	}
	end := start + size
	return DemandActive{
		ShareID:            binary.LittleEndian.Uint32(body),
		NumberCapabilities: u16(body[start:]),
		CapabilitySets:     body[start+4 : end : end],
	}, nil
}

// EncodeConfirmActive writes the client capability reply and its Share Control header.
func EncodeConfirmActive(source uint16, share uint32, descriptor string, count uint16, caps []byte) ([]byte, error) {
	const descriptorOffset = 16
	n := descriptorOffset + len(descriptor) + 4 + len(caps)
	if n > math.MaxUint16 {
		return nil, errSharePacket
	}
	wire := make([]byte, n)
	putShareControl(wire, TypeConfirmActive, source)
	binary.LittleEndian.PutUint32(wire[6:], share)
	put := binary.LittleEndian.PutUint16
	put(wire[10:], 0x03ea) // server channel ID
	put(wire[12:], uint16(len(descriptor)))
	put(wire[14:], uint16(4+len(caps)))
	off := descriptorOffset + copy(wire[descriptorOffset:], descriptor)
	put(wire[off:], count)
	copy(wire[off+4:], caps)
	return wire, nil
}

func putShareControl(wire []byte, kind, source uint16) {
	put := binary.LittleEndian.PutUint16
	put(wire, uint16(len(wire)))
	put(wire[2:], kind)
	put(wire[4:], source)
}

// PutShareDataHeader writes an uncompressed Share Data header in a packet
// already sized for its payload.
func PutShareDataHeader(wire []byte, kind uint8, source uint16, share uint32) {
	putShareControl(wire, TypeData, source)
	binary.LittleEndian.PutUint32(wire[6:], share)
	wire[10], wire[11] = 0, 1 // pad, low-priority stream
	binary.LittleEndian.PutUint16(wire[12:], uint16(len(wire)-ShareDataOverhead))
	wire[14], wire[15] = kind, 0
	clear(wire[16:18])
}

type ShareDataHeader struct {
	PDUType2, CompressedType uint8
}

func DecodeShareDataHeader(body []byte) (ShareDataHeader, []byte, error) {
	if len(body) < 12 {
		return ShareDataHeader{}, nil, errSharePacket
	}
	return ShareDataHeader{PDUType2: body[8], CompressedType: body[9]}, body[12:], nil
}

func EncodeSynchronize(user uint16) []byte {
	return binary.LittleEndian.AppendUint16([]byte{1, 0}, user)
}

func EncodeControl(action uint16) []byte {
	body := make([]byte, 8)
	binary.LittleEndian.PutUint16(body, action)
	return body
}

func EncodeFontList() []byte {
	return []byte{0, 0, 0, 0, 3, 0, 0x32, 0}
}

func EncodeRefreshRect(left, top, right, bottom uint16) []byte {
	return appendRectangle([]byte{1, 0, 0, 0}, left, top, right, bottom)
}

func EncodeSuppressOutput(allow bool, left, top, right, bottom uint16) []byte {
	if !allow {
		return []byte{0, 0, 0, 0}
	}
	return appendRectangle([]byte{1, 0, 0, 0}, left, top, right, bottom)
}

func appendRectangle(dst []byte, left, top, right, bottom uint16) []byte {
	for _, value := range [...]uint16{left, top, right, bottom} {
		dst = binary.LittleEndian.AppendUint16(dst, value)
	}
	return dst
}

var errorInfoNames = map[uint32]string{
	0x0000: "ERRINFO_NONE",
	0x0001: "ERRINFO_RPC_INITIATED_DISCONNECT",
	0x0002: "ERRINFO_RPC_INITIATED_LOGOFF",
	0x0003: "ERRINFO_IDLE_TIMEOUT",
	0x0004: "ERRINFO_LOGON_TIMER_EXPIRED",
	0x0005: "ERRINFO_DISCONNECTED_BY_OTHER_CONNECTION",
	0x0006: "ERRINFO_OUT_OF_MEMORY",
	0x0007: "ERRINFO_SERVER_DENIED_CONNECTION",
	0x0009: "ERRINFO_SERVER_INSUFFICIENT_PRIVILEGES",
	0x000a: "ERRINFO_SERVER_FRESH_CREDENTIALS_REQUIRED",
	0x000b: "ERRINFO_RPC_INITIATED_DISCONNECT_BY_USER",
	0x000c: "ERRINFO_LOGOFF_BY_USER",
	0x000f: "ERRINFO_CLOSE_STACK_ON_DRIVER_NOT_READY",
	0x0010: "ERRINFO_SERVER_DWM_CRASH",
	0x0011: "ERRINFO_CLOSE_STACK_ON_DRIVER_FAILURE",
	0x0012: "ERRINFO_CLOSE_STACK_ON_DRIVER_IFACE_FAILURE",
	0x10c9: "ERRINFO_UNKNOWNPDUTYPE2",
	0x10ca: "ERRINFO_UNKNOWNPDUTYPE",
	0x10cb: "ERRINFO_DATAPDUSEQUENCE",
	0x10e5: "ERRINFO_CONFIRMACTIVEPDUTOOSHORT",
	0x112c: "ERRINFO_BAD_FRAME_ACK_DATA",
	0x1133: "ERRINFO_VCDECODINGERROR",
	0x1191: "ERRINFO_UPDATESESSIONKEYFAILED",
	0x1192: "ERRINFO_DECRYPTFAILED",
	0x1193: "ERRINFO_ENCRYPTFAILED",
}

func ErrorInfoName(code uint32) string {
	if name, ok := errorInfoNames[code]; ok {
		return name
	}
	return "ERRINFO_UNKNOWN"
}
