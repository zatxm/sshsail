package nla

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"testing"
)

func TestNTLMv2ResponseKey(t *testing.T) {
	got := responseKey("User", "Domain", "Password")
	if hex.EncodeToString(got[:]) != "0c868a403bfd7a93a3001ef22ef02e3f" {
		t.Fatalf("MS-NLMP example response key = %x", got)
	}
}

func TestNTLMWithoutKeyExchange(t *testing.T) {
	negotiate := ntlmNegotiate()
	challenge := ntlmMessage(2, 48)
	binary.LittleEndian.PutUint32(challenge[20:], ntRequired|nt128)
	copy(challenge[24:], "12345678")
	auth, key, flags, err := buildNTLMAuth(negotiate, challenge, "TERMSRV/test", "Domain", "User", "Password", [16]byte{})
	if err != nil {
		t.Fatal(err)
	}
	if flags&ntKeyExchange != 0 || binary.LittleEndian.Uint16(auth[52:]) != 0 {
		t.Fatal("client advertised a session-key exchange the server did not negotiate")
	}
	start := int(binary.LittleEndian.Uint32(auth[24:]))
	hash := responseKey("User", "Domain", "Password")
	expect := hmac.New(md5.New, hash[:])
	expect.Write(auth[start : start+16])
	if !hmac.Equal(key[:], expect.Sum(nil)) {
		t.Fatal("missing NTLM session base key")
	}

	mic := bytes.Clone(auth[72:88])
	clear(auth[72:88])
	verify := hmac.New(md5.New, key[:])
	verify.Write(negotiate)
	verify.Write(challenge)
	verify.Write(auth)
	if !hmac.Equal(mic, verify.Sum(nil)) {
		t.Fatal("authentication MIC does not cover the handshake transcript")
	}
}

func TestCredSSPFramingAndRefusal(t *testing.T) {
	var stream bytes.Buffer
	token := bytes.Repeat([]byte{42}, 320)
	if err := sendTSRequest(&stream, tsRequest{Version: 6, NegoTokens: []negoToken{{token}}}); err != nil {
		t.Fatal(err)
	}
	if err := sendTSRequest(&stream, tsRequest{Version: 6, ErrorCode: 0xc000006a}); err != nil {
		t.Fatal(err)
	}
	req, err := receiveTSRequest(&stream, false)
	if err != nil || len(req.NegoTokens) != 1 || !bytes.Equal(req.NegoTokens[0].Data, token) {
		t.Fatalf("long DER request did not round-trip: %v", err)
	}
	if _, err := receiveTSRequest(&stream, true); !errors.Is(err, ErrCredentialsFatal) {
		t.Fatalf("password refusal must stop retries, got %v", err)
	}
	if _, err := receiveTSRequest(&stream, true); !errors.Is(err, ErrClosedAfterCredentials) {
		t.Fatalf("early close misclassified: %v", err)
	}
	for _, header := range [][]byte{{0x30, 0x80}, {0x30, 0x83, 0x20, 0, 0}, {0x30, 0x81, 1}} {
		if _, err := readTSRequest(bytes.NewReader(header)); err == nil {
			t.Errorf("accepted invalid DER length %x", header)
		}
	}
}

func TestMechanismResponseRoundTrip(t *testing.T) {
	token, mac := []byte("test-token"), []byte("test-mic")
	wire, err := mechanismResponse(token, mac)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := parseMechanismReply(wire)
	if err != nil || reply.state != -1 || !bytes.Equal(reply.token, token) || !bytes.Equal(reply.mic, mac) {
		t.Fatalf("SPNEGO response = %+v, %v", reply, err)
	}
	if _, err := parseMechanismReply(append(wire, 0)); err == nil {
		t.Fatal("accepted trailing bytes after SPNEGO response")
	}
}
