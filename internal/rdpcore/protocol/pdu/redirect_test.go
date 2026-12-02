package pdu

import (
	"bytes"
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func redirectPacket(session, flags uint32, fields ...[]byte) []byte {
	out := []byte{0, 4, 0, 0}
	out = binary.LittleEndian.AppendUint32(out, session)
	out = binary.LittleEndian.AppendUint32(out, flags)
	for _, field := range fields {
		out = binary.LittleEndian.AppendUint32(out, uint32(len(field)))
		out = append(out, field...)
	}
	binary.LittleEndian.PutUint16(out[2:], uint16(len(out)))
	return out
}

func redirectUTF16(value string) []byte {
	var b []byte
	for _, unit := range utf16.Encode([]rune(value)) {
		b = binary.LittleEndian.AppendUint16(b, unit)
	}
	return append(b, 0, 0)
}

func TestStandardAndEnhancedRedirectPreserveFields(t *testing.T) {
	password := []byte{0x19, 0x11, 0x96}
	token := []byte("broker-path")
	base := redirectPacket(451, LBTargetNetAddress|LBLoadBalanceInfo|LBUsername|LBDomain|LBPassword|LBTargetFQDN,
		redirectUTF16("2001:db8::19"), token, redirectUTF16("甲板🧪"), redirectUTF16("WORK"), password, redirectUTF16("desk.example"))
	for _, enhanced := range []bool{false, true} {
		data := bytes.Clone(base)
		if enhanced {
			data = append(append([]byte{0xaf, 0}, data...), 0)
		}
		got, err := DecodeRedirectPDU(data, enhanced)
		if err != nil || got.SessionID != 451 || got.Server != "desk.example" || got.Username != "甲板🧪" ||
			got.Domain != "WORK" || !bytes.Equal(got.Password, password) || !bytes.Equal(got.LoadBalanceInfo, token) {
			t.Fatalf("enhanced %t: %+v, %v", enhanced, got, err)
		}
		clear(data)
		if !bytes.Equal(got.Password, password) || !bytes.Equal(got.LoadBalanceInfo, token) {
			t.Fatal("redirection data aliases the receive buffer")
		}
	}
}

func TestInformationalRedirectAndDeclaredLength(t *testing.T) {
	packet := redirectPacket(3, LBTargetNetBIOS|LBNoRedirect, redirectUTF16("LANBOX"))
	result, err := DecodeRedirectPDU(packet, false)
	if err != nil || result.Server != "" {
		t.Fatalf("informational packet: %+v, %v", result, err)
	}
	binary.LittleEndian.PutUint16(packet[2:], 12)
	if _, err := DecodeRedirectPDU(packet, false); err == nil {
		t.Fatal("redirect used bytes past the declared length")
	}
}
