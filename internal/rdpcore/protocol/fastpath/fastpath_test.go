package fastpath

import (
	"bytes"
	"testing"
)

func TestFastPathUpdatesAndFragments(t *testing.T) {
	raw := []byte{0xa1, 0x21, 2, 0, 11, 22, 0x11, 1, 0, 33}
	updates, err := DecodeUpdates(nil, raw)
	if err != nil || len(updates) != 2 || updates[0].CompressionFlags != 0x21 {
		t.Fatalf("updates: %+v, %v", updates, err)
	}
	var frame Fragments
	for i, update := range updates {
		body, complete := frame.Accept(update.Code, update.Frag, update.Data)
		if complete != (i == 1) || complete && !bytes.Equal(body, []byte{11, 22, 33}) {
			t.Fatalf("part %d: %v, %v", i, body, complete)
		}
	}
	frame.Accept(UpdateBitmap, FragFirst, nil)
	if _, complete := frame.Accept(UpdateOrders, FragLast, []byte{1}); complete {
		t.Fatal("mixed fragment types assembled")
	}
	if _, complete := frame.Accept(UpdateBitmap, FragLast, nil); complete {
		t.Fatal("orphaned last fragment assembled")
	}
	if partial, err := DecodeUpdates(updates, raw[:len(raw)-1]); err == nil || len(partial) != 0 {
		t.Fatalf("truncated array published a partial result: %+v, %v", partial, err)
	}
}
