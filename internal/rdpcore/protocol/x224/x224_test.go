package x224

import (
	"bytes"
	"strings"
	"testing"
)

func TestConnectionNegotiationChecksDeclaredLengths(t *testing.T) {
	offer := ConnectionRequest{Cookie: strings.Repeat("s", 300), RequestedProtos: ProtocolHybrid | ProtocolSSL}
	encoded := offer.Encode()
	if len(encoded) != 256 || int(encoded[0])+1 != len(encoded) || encoded[len(encoded)-4] != 3 {
		t.Fatalf("offer was not encoded within the length indicator: %d", len(encoded))
	}
	offer.Cookie = "user\r\nextra"
	if bytes.Contains(offer.Encode(), []byte("extra")) {
		t.Fatal("embedded cookie line break escaped its routing record")
	}
	frame := []byte{14, 0xd0, 0, 0, 0x12, 0x34, 0, 2, 0, 8, 0, 1, 0, 0, 0}
	confirm, err := DecodeConnectionConfirm(frame)
	if err != nil || confirm.SelectedProto != ProtocolSSL || confirm.SrcRef != 0x1234 {
		t.Fatalf("confirm: %+v, %v", confirm, err)
	}
	if _, err := DecodeConnectionConfirm(frame[:8]); err == nil {
		t.Fatal("partial negotiation was interpreted as classic security")
	}
	legacy := []byte{6, 0xd0, 0, 0, 0, 0, 0}
	if got, err := DecodeConnectionConfirm(legacy); err != nil || got.SelectedProto != ProtocolRDP {
		t.Fatalf("classic confirmation: %+v, %v", got, err)
	}
}
