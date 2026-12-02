package mosh

import (
	"bytes"
	"encoding/binary"
	"io"
)

const (
	fragmentHeaderSize = 10
	maxFragmentPayload = 500
	maxReassembledSize = 1 << 20
)

type Fragment struct {
	ID          uint64
	FragmentNum uint16
	Final       bool
	Payload     []byte
}

func (f Fragment) appendTo(out []byte) []byte {
	seq := f.FragmentNum
	if f.Final {
		seq |= 1 << 15
	}
	out = binary.BigEndian.AppendUint64(out, f.ID)
	out = binary.BigEndian.AppendUint16(out, seq)
	return append(out, f.Payload...)
}
func UnmarshalFragment(b []byte) (Fragment, error) {
	if len(b) < fragmentHeaderSize {
		return Fragment{}, io.ErrUnexpectedEOF
	}
	seq := binary.BigEndian.Uint16(b[8:10])
	return Fragment{binary.BigEndian.Uint64(b), seq & 0x7fff, seq>>15 == 1, b[10:]}, nil
}
func Fragmentize(id uint64, data []byte) []Fragment {
	count := max(1, (len(data)+maxFragmentPayload-1)/maxFragmentPayload)
	if count > 1<<15 {
		return nil
	}
	out := make([]Fragment, count)
	for i := range out {
		n := min(maxFragmentPayload, len(data))
		out[i] = Fragment{id, uint16(i), i+1 == count, data[:n]}
		data = data[n:]
	}
	return out
}

type FragmentAssembler struct {
	id              uint64
	done            bool
	pieces          map[uint16][]byte
	total, expected int
}

func (a *FragmentAssembler) Add(f Fragment) []byte {
	if f.ID < a.id {
		return nil
	}
	if f.ID > a.id {
		*a = FragmentAssembler{id: f.ID}
	}
	if a.done {
		return nil
	}
	if len(f.Payload) > maxReassembledSize-a.total { // Account for duplicates below.
		if _, duplicate := a.pieces[f.FragmentNum]; !duplicate {
			a.done = true
			a.pieces = nil
			return nil
		}
	}
	if f.Final {
		count := int(f.FragmentNum) + 1
		if a.expected != 0 && count != a.expected {
			return nil
		}
		a.expected = count
	}
	if a.expected != 0 && int(f.FragmentNum) >= a.expected {
		return nil
	}
	if a.pieces == nil && f.Final && f.FragmentNum == 0 {
		a.done = true
		return append([]byte{}, f.Payload...)
	}
	if a.pieces == nil {
		a.pieces = make(map[uint16][]byte)
	}
	if _, exists := a.pieces[f.FragmentNum]; !exists {
		a.pieces[f.FragmentNum] = bytes.Clone(f.Payload)
		a.total += len(f.Payload)
	}
	if a.expected == 0 || len(a.pieces) != a.expected {
		return nil
	}
	out := make([]byte, 0, a.total)
	for i := range a.expected {
		data, ok := a.pieces[uint16(i)]
		if !ok {
			return nil
		}
		out = append(out, data...)
	}
	a.done = true
	a.pieces = nil
	return out
}
