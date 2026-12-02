package mosh

import (
	"bytes"
	"slices"
	"testing"
)

func TestFragmentSequenceAndLimits(t *testing.T) {
	payload := bytes.Repeat([]byte("SshSail"), 215)
	split := Fragmentize(503, payload)
	if len(split) != 4 {
		t.Fatal("incorrect packet count")
	}
	var a FragmentAssembler
	for _, i := range []int{3, 1, 1, 0, 2} {
		wire := split[i].appendTo(nil)
		p, err := UnmarshalFragment(wire)
		if err != nil || p.ID != 503 || int(p.FragmentNum) != i || p.Final != (i == 3) {
			t.Fatal("fragment header mismatch")
		}
		result := a.Add(p)
		if i == 2 {
			if !bytes.Equal(result, payload) {
				t.Fatal("assembly mismatch")
			}
		} else if result != nil {
			t.Fatal("completed before all data")
		}
	}
	if a.Add(split[0]) != nil {
		t.Fatal("completed twice")
	}
	if a.Add(Fragment{ID: 502, Final: true}) != nil {
		t.Fatal("stale group")
	}
	if a.Add(Fragment{ID: 504, Payload: make([]byte, maxReassembledSize+1), Final: true}) != nil {
		t.Fatal("over limit")
	}
	if !slices.Equal(a.Add(Fragment{ID: 505, Final: true, Payload: []byte("ok")}), []byte("ok")) {
		t.Fatal("invalid group blocked the next group")
	}
}
