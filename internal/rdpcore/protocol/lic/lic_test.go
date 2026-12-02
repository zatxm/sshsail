package lic

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestLicenseChallengeKnownAnswer(t *testing.T) {
	randoms := make([]byte, 112)
	for i := range randoms {
		randoms[i] = byte(i)
	}
	keys, err := DeriveLicenseKeys(randoms[64:], randoms[:32], randoms[32:64])
	if err != nil {
		t.Fatal(err)
	}
	wire, err := hex.DecodeString("00000000f7000a005338864e8652301db68c58a4012b8bbe4dddbd3357e7073acc50")
	if err != nil {
		t.Fatal(err)
	}
	reply, err := keys.ChallengeReply(wire)
	const want = "15034200090012000739c3b1d6526e1de28ccc007025dda5578309001400063cc34ad552641db68c8900232589a5578372fc04406a881ed577639c9917c56e0d4070"
	if err != nil || hex.EncodeToString(reply) != want {
		t.Fatalf("challenge response %x: %v", reply, err)
	}
	wire[len(wire)-1] ^= 1
	if reply, err := keys.ChallengeReply(wire); err == nil || reply != nil {
		t.Fatal("answered a challenge with an invalid MAC")
	}
}

func TestLicenseWireLengthsAndBlobTypes(t *testing.T) {
	req, err := EncodeNewLicenseRequest(make([]byte, 32), []byte{1, 2, 3}, "user", "client")
	if err != nil {
		t.Fatal(err)
	}
	_, data, err := DecodePreamble(req)
	if err != nil || len(data) < 40 {
		t.Fatalf("bad preamble %x: %v", req, err)
	}
	fields := data[40:]
	for _, field := range []struct {
		id    uint16
		value []byte
	}{{2, []byte{1, 2, 3}}, {15, []byte("user\x00")}, {16, []byte("client\x00")}} {
		id, value, rest, err := readBlob(fields)
		if err != nil || id != field.id || !bytes.Equal(value, field.value) {
			t.Fatalf("blob %d: %x, %v", id, value, err)
		}
		fields = rest
	}
	if len(fields) != 0 {
		t.Fatalf("unused tail %x", fields)
	}
	for i := range len(req) {
		if _, _, err := DecodePreamble(req[:i]); err == nil {
			t.Fatalf("accepted packet trimmed to %d bytes", i)
		}
	}

	body := make([]byte, 44)
	body = append(body, 13, 0, 4, 0, 1, 0, 0, 0, 3, 0, 1, 0, 0x44, 1, 0, 0, 0, 14, 0, 0, 0)
	decoded, err := DecodeLicenseRequest(body)
	if err != nil || decoded.ScopeCount != 1 || !bytes.Equal(decoded.ServerCert, []byte{0x44}) {
		t.Fatalf("server license request %+v: %v", decoded, err)
	}
	binary.LittleEndian.PutUint32(body[len(body)-8:], 0xffffffff)
	if _, err := DecodeLicenseRequest(body); err == nil {
		t.Fatal("accepted scope count exceeding the packet size")
	}
}
