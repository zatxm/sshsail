package mosh

import (
	"bytes"
	"encoding/hex"
	"math"
	"reflect"
	"testing"
)

func TestSSPWireMessages(t *testing.T) {
	envelope := TransportInstruction{ProtocolVersion: 2, OldNum: 1, NewNum: 2, AckNum: 3, Diff: []byte("z")}
	wire, err := hex.DecodeString("0802100118022003280032017a")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(envelope.Marshal(), wire) {
		t.Fatal("wire field map")
	}
	var got TransportInstruction
	if err := got.Unmarshal(append(wire, 0x7d, 1, 2, 3, 4)); err != nil || !reflect.DeepEqual(envelope, got) {
		t.Fatal(got, err)
	}
	want := []HostInstruction{{Hoststring: []byte("xyz"), Width: 90, Height: 25, EchoAckNum: 123, Control: &LatchControl{Type: 4, Payload: []byte("desktop")}}}
	in, err := UnmarshalHostMessage(MarshalHostMessage(want))
	if err != nil || !reflect.DeepEqual(in, want) {
		t.Fatal(in, err)
	}
	user := []UserInstruction{{Keys: []byte{0xff, 0}, Control: &LatchControl{Type: 1}}, {Width: 80, Height: 24}}
	decoded, err := unmarshalUserMessage(MarshalUserMessage(user))
	if err != nil || !reflect.DeepEqual(user, decoded) {
		t.Fatal(decoded, err)
	}
	malformed := [][]byte{{0}, {0x32, 9}, {0x08, 0x80}, message(nil).blob(1, message(nil).blob(7, message(nil).integer(8, math.MaxUint64)))}
	for _, b := range malformed {
		if _, err := UnmarshalHostMessage(b); err == nil {
			t.Fatalf("accepted %x", b)
		}
	}
}
