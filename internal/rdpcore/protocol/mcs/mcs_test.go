package mcs

import (
	"bytes"
	"testing"
)

func TestMCSPayloadPERLengthLimits(t *testing.T) {
	for _, size := range []int{0, 127, 128, 16383} {
		payload := bytes.Repeat([]byte{0x43}, size)
		request, err := EncodeSendDataRequest(1012, 1003, payload)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{0x64, 0, 11, 3, 235, 0x70}
		if !bytes.Equal(request[:6], want) {
			t.Fatalf("request header %x", request[:6])
		}
		request[0] = 0x68
		channel, data, err := DecodeSendDataIndication(nil, request)
		if err != nil || channel != 1003 || !bytes.Equal(data, payload) {
			t.Fatalf("length %d: got %d on %d, %v", size, len(data), channel, err)
		}
	}
	if _, err := EncodeSendDataRequest(1012, 1003, make([]byte, maxPERSize+1)); err == nil {
		t.Fatal("out-of-range MCS payload accepted")
	}
}

func TestGCCConferenceLengthAndStructuredServerKey(t *testing.T) {
	for _, size := range []int{60, 140} {
		request, err := EncodeGCCConferenceCreateRequest(make([]byte, size))
		if err != nil {
			t.Fatal(err)
		}
		body, err := perPayload(request[len(gccIdentifier):])
		if err != nil || !bytes.HasPrefix(body, []byte(gccRequestFields)) {
			t.Fatalf("GCC request: %v", err)
		}
		data, err := perPayload(body[len(gccRequestFields):])
		if err != nil || len(data) != size || len(body) != len(gccRequestFields)+1+size+size/128 {
			t.Fatalf("request size %d, body %d, err %v", size, len(body), err)
		}
	}
	// A four-byte tag happens to contain McDn before the actual H.221 field.
	packet := append([]byte(gccIdentifier), []byte("\x2a\x14\x00\x01\x04McDn\x00\x01\xc0\x00McDn\x03XYZ")...)
	got, err := DecodeGCCConferenceCreateResponse(packet)
	if err != nil || string(got) != "XYZ" {
		t.Fatalf("GCC response %q: %v", got, err)
	}
}

func TestMCSChannelConfirmIDs(t *testing.T) {
	const user = 1010
	if got, err := DecodeAttachUserConfirm(nil, []byte{0x2e, 0, 0, 9}); err != nil || got != user {
		t.Fatalf("user %d: %v", got, err)
	}
	if request := EncodeChannelJoinRequest(user, 1012); !bytes.Equal(request, []byte{0x38, 0, 9, 3, 244}) {
		t.Fatalf("join request %x", request)
	}
	if got, err := DecodeChannelJoinConfirm(nil, []byte{0x3e, 0, 0, 9, 3, 244, 3, 244}); err != nil || got != 1012 {
		t.Fatalf("channel %d: %v", got, err)
	}
}
