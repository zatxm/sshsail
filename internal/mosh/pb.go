package mosh

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
)

// SSP v2 uses only scalar and length-delimited fields. The numeric keys below
// are the protobuf field number shifted by three, followed by its wire type.
var errWire = errors.New("invalid Mosh message")

type field struct {
	key, number uint64
	data        []byte
}

func fields(p []byte, visit func(field) error) error {
	for len(p) > 0 {
		key, n := binary.Uvarint(p)
		if n <= 0 || key>>3 == 0 || key>>3 >= (1<<29) {
			return errWire
		}
		p = p[n:]
		f := field{key: key}
		var size uint64
		switch key & 7 {
		case 0:
			f.number, n = binary.Uvarint(p)
			if n <= 0 {
				return errWire
			}
			p = p[n:]
		case 1:
			size = 8
		case 2:
			size, n = binary.Uvarint(p)
			if n <= 0 {
				return errWire
			}
			p = p[n:]
		case 5:
			size = 4
		default:
			return errWire
		}
		if size > uint64(len(p)) {
			return errWire
		}
		f.data = p[:size]
		p = p[size:]
		if e := visit(f); e != nil {
			return e
		}
	}
	return nil
}

type message []byte

func (m message) integer(id byte, v uint64) message { return binary.AppendUvarint(append(m, id<<3), v) }
func (m message) blob(id byte, b []byte) message {
	return append(binary.AppendUvarint(append(m, id<<3|2), uint64(len(b))), b...)
}

type TransportInstruction struct {
	ProtocolVersion                      uint32
	OldNum, NewNum, AckNum, ThrowawayNum uint64
	Diff, Chaff, LatchCaps               []byte
}

func (t TransportInstruction) Marshal() []byte {
	var m message
	if t.ProtocolVersion != 0 {
		m = m.integer(1, uint64(t.ProtocolVersion))
	}
	for i, v := range [...]uint64{t.OldNum, t.NewNum, t.AckNum, t.ThrowawayNum} {
		m = m.integer(byte(2+i), v)
	}
	for i, v := range [...][]byte{t.Diff, t.Chaff, t.LatchCaps} {
		if len(v) > 0 {
			m = m.blob(byte(6+i), v)
		}
	}
	return m
}
func (t *TransportInstruction) Unmarshal(p []byte) error {
	var next TransportInstruction
	err := fields(p, func(f field) error {
		switch f.key {
		case 8:
			next.ProtocolVersion = uint32(f.number)
		case 16:
			next.OldNum = f.number
		case 24:
			next.NewNum = f.number
		case 32:
			next.AckNum = f.number
		case 40:
			next.ThrowawayNum = f.number
		case 50:
			next.Diff = bytes.Clone(f.data)
		case 58:
			next.Chaff = bytes.Clone(f.data)
		case 66:
			next.LatchCaps = bytes.Clone(f.data)
		}
		return nil
	})
	if err == nil {
		*t = next
	}
	return err
}

type LatchControl struct {
	Type    uint32
	Payload []byte
}
type HostInstruction struct {
	Hoststring    []byte
	Width, Height int32
	EchoAckNum    int64
	Control       *LatchControl
}
type UserInstruction struct {
	Keys          []byte
	Width, Height int32
	Control       *LatchControl
}

func encodeAction(text []byte, width, height int32, ack int64, control *LatchControl) message {
	var m, part message
	if len(text) > 0 {
		m = m.blob(2, part.blob(4, text))
	}
	if width > 0 || height > 0 {
		m = m.blob(3, part.integer(5, uint64(width)).integer(6, uint64(height)))
	}
	if ack >= 0 {
		m = m.blob(7, part.integer(8, uint64(ack)))
	}
	if control != nil {
		part = part.integer(10, uint64(control.Type))
		if len(control.Payload) > 0 {
			part = part.blob(11, control.Payload)
		}
		m = m.blob(9, part)
	}
	return m
}
func MarshalHostMessage(actions []HostInstruction) []byte {
	var m message
	for _, a := range actions {
		m = m.blob(1, encodeAction(a.Hoststring, a.Width, a.Height, a.EchoAckNum, a.Control))
	}
	return m
}
func MarshalUserMessage(actions []UserInstruction) []byte {
	var m message
	for _, a := range actions {
		m = m.blob(1, encodeAction(a.Keys, a.Width, a.Height, -1, a.Control))
	}
	return m
}
func decodeActions(p []byte, emit func(HostInstruction)) error {
	return fields(p, func(wrapper field) error {
		if wrapper.key != 10 {
			return nil
		}
		a := HostInstruction{EchoAckNum: -1}
		err := fields(wrapper.data, func(ext field) error {
			switch ext.key {
			case 18, 26, 58, 74:
			default:
				return nil
			}
			if ext.key == 74 {
				a.Control = new(LatchControl)
			}
			return fields(ext.data, func(v field) error {
				switch {
				case ext.key == 18 && v.key == 34:
					a.Hoststring = bytes.Clone(v.data)
				case ext.key == 26 && v.key == 40:
					a.Width = int32(v.number)
				case ext.key == 26 && v.key == 48:
					a.Height = int32(v.number)
				case ext.key == 58 && v.key == 64:
					if v.number > math.MaxInt64 {
						return errWire
					}
					a.EchoAckNum = int64(v.number)
				case ext.key == 74 && v.key == 80:
					a.Control.Type = uint32(v.number)
				case ext.key == 74 && v.key == 90:
					a.Control.Payload = bytes.Clone(v.data)
				}
				return nil
			})
		})
		if err == nil {
			emit(a)
		}
		return err
	})
}
func UnmarshalHostMessage(p []byte) ([]HostInstruction, error) {
	var out []HostInstruction
	err := decodeActions(p, func(a HostInstruction) { out = append(out, a) })
	if err != nil {
		return nil, err
	}
	return out, nil
}
func unmarshalUserMessage(p []byte) ([]UserInstruction, error) {
	var out []UserInstruction
	err := decodeActions(p, func(a HostInstruction) {
		out = append(out, UserInstruction{a.Hoststring, a.Width, a.Height, a.Control})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
