package pdu

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestShareControlBoundsCapabilitySets(t *testing.T) {
	wire := []byte{
		27, 0, 0x11, 0, 0xea, 3,
		0x56, 0x34, 0x12, 0, 3, 0, 6, 0, 'R', 'D', 0,
		1, 0, 0x20, 0, 0xfe, 0xef,
		0xa1, 0xa2, 0xa3, 0xa4,
		4, 0, 0x16, 0, // coalesced short Deactivate All
	}
	header, body, err := DecodeShareControlHeader(wire)
	if err != nil || header.PDUType != TypeDemandActive || header.TotalLength != 27 || cap(body) != len(body) {
		t.Fatalf("share control %+v: %v", header, err)
	}
	active, err := DecodeDemandActive(body)
	if err != nil || active.ShareID != 0x123456 || active.NumberCapabilities != 1 ||
		!bytes.Equal(active.CapabilitySets, []byte{0xfe, 0xef}) {
		t.Fatalf("capabilities %+v: %v", active, err)
	}
	next, body, err := DecodeShareControlHeader(wire[header.TotalLength:])
	if err != nil || next.PDUType != TypeDeactivateAll || body != nil {
		t.Fatalf("short deactivate %+v: %v", next, err)
	}
	for i := range 27 {
		if _, _, err := DecodeShareControlHeader(wire[:i]); err == nil {
			t.Fatalf("accepted packet of %d bytes", i)
		}
	}
	bad := bytes.Clone(wire[6:27])
	binary.LittleEndian.PutUint16(bad[6:], 65535)
	if _, err := DecodeDemandActive(bad); err == nil {
		t.Fatal("accepted an invalid capability set length")
	}
}

func TestShareDataAndSingleInputWire(t *testing.T) {
	var event [SingleInputSize]byte
	WriteInputEvent(&event, InputMouse, PtrFlagsDown|PtrFlagsButton1, 291, 564)
	want := []byte{1, 0, 0, 0, 0, 0, 0, 0, 1, 0x80, 0, 0x90, 0x23, 1, 0x34, 2}
	if !bytes.Equal(event[:], want) {
		t.Fatalf("input event %x", event)
	}
	wire := append(bytes.Repeat([]byte{0x99}, ShareDataOverhead), event[:]...)
	PutShareDataHeader(wire, PDUType2Input, 1004, 0x10002)
	header, body, err := DecodeShareControlHeader(wire)
	if err != nil || header.PDUType != TypeData || header.PDUSource != 1004 || binary.LittleEndian.Uint32(body) != 0x10002 ||
		binary.LittleEndian.Uint16(body[6:]) != SingleInputSize {
		t.Fatalf("packet header %+v: %v", header, err)
	}
	data, payload, err := DecodeShareDataHeader(body)
	if err != nil || data.PDUType2 != PDUType2Input || data.CompressedType != 0 ||
		binary.LittleEndian.Uint16(body[10:]) != 0 || !bytes.Equal(payload, want) {
		t.Fatalf("share data header %+v, payload %x: %v", data, payload, err)
	}
}
