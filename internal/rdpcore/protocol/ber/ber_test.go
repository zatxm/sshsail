package ber

import (
	"bytes"
	"encoding/asn1"
	"math"
	"testing"
)

func TestDomainParametersMatchesASN1IntegerEncoding(t *testing.T) {
	want := DomainParameters{
		MaxChannelIDs: 127, MaxUserIDs: 128, MaxTokenIDs: 255, NumPriorities: 256,
		MinThroughput: -128, MaxHeight: -129, MaxMCSPDUSize: math.MaxInt, ProtocolVersion: math.MinInt,
	}
	standard, err := asn1.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := WriteDomainParameters(&wire, want); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(wire.Bytes(), standard) {
		t.Fatalf("BER %x, ASN.1 %x", wire.Bytes(), standard)
	}
	got, err := ReadDomainParameters(&wire)
	if err != nil || got != want || wire.Len() != 0 {
		t.Fatalf("decoded %+v, bytes left %d, err %v", got, wire.Len(), err)
	}
}

func TestMCSTagAndNonMinimalDefiniteLength(t *testing.T) {
	var encoded bytes.Buffer
	if err := WriteTag(&encoded, ClassApplication, Constructed, 102); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(encoded.Bytes(), []byte{0x7f, 0x66}) {
		t.Fatalf("tag: %x", encoded.Bytes())
	}
	encoded.Write([]byte{0x82, 0, 7})
	class, compound, tag, err := ReadTag(&encoded)
	if err != nil || class != ClassApplication || !compound || tag != 102 {
		t.Fatalf("tag decode: %x, %t, %d, %v", class, compound, tag, err)
	}
	if n, err := ReadLength(&encoded); err != nil || n != 7 {
		t.Fatalf("length: %d, %v", n, err)
	}
}

func TestDomainParametersDoNotReadOutsideSequence(t *testing.T) {
	var encoded bytes.Buffer
	if err := WriteDomainParameters(&encoded, DomainParameters{}); err != nil {
		t.Fatal(err)
	}
	body := encoded.Bytes()
	body[1]--
	if _, err := ReadDomainParameters(bytes.NewReader(body)); err == nil {
		t.Fatal("short sequence was accepted")
	}
	if _, err := ReadInteger(bytes.NewReader([]byte{2, 0})); err == nil {
		t.Fatal("empty signed integer was accepted")
	}
}
