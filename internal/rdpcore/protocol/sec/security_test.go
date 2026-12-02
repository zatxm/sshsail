package sec

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStandardSecurityPacketVectors(t *testing.T) {
	vectors := []struct {
		method                                         uint32
		txFirst, txLast, txRotated, rxFirst, rxRotated string
	}{
		{Method128Bit, "fd4e815a41c1fbb23f11983d431a19ed6349cc0f", "6601fae6f7be149f5f26f403d879e01ba3eae596", "c5833865c03d54a9ee99d7f730ed436b84bc6ceb", "fd4e815a41c1fbb206efeaf3f2455e8f9d111f2f", "c5833865c03d54a9971c0838341118384d556be1"},
		{Method56Bit, "65126e6a42f29b01369c557c7e0ef1f1ed0556f6", "5b4d2347edff7cb89f6f3f7a3d6680847f867e0d", "bb5594137a5fd216d89254bbc4f9a778f41f0b52", "65126e6a42f29b01fad2d11915f90de9b5588b03", "bb5594137a5fd2165b003b411065ca5bb2f88565"},
		{Method40Bit, "c8baf500fadcd111d73ca88e846ddb3db8ec340d", "00c3250712adbee4b749b28d5962ca1868ee92ad", "61fb5a0681c5b2a770b2ec73128012bff00b3be6", "c8baf500fadcd1118cdf68aa15674325cef5760b", "61fb5a0681c5b2a7f4f3dce534b54d3a7a6480dc"},
	}
	randoms := make([]byte, 64)
	for i := range randoms {
		randoms[i] = byte(i)
	}
	plain := []byte("RDP fixture!")
	for _, vector := range vectors {
		client, err := NewRDPCrypto(randoms[:32], randoms[32:], vector.method)
		if err != nil {
			t.Fatal(err)
		}
		server := &RDPCrypto{method: vector.method, mac: client.mac}
		if err := server.tx.start(client.rx.initial); err != nil {
			t.Fatal(err)
		}
		tx := make([]byte, 12+len(plain))
		for seq := range 4097 {
			copy(tx[12:], plain)
			client.EncryptInPlace(tx, SecureChecksum)
			rx := server.Encrypt(plain, SecureChecksum)
			switch seq {
			case 0:
				checkHex(t, tx, "08080000"+vector.txFirst)
				checkHex(t, rx, "08080000"+vector.rxFirst)
			case 4095:
				checkHex(t, tx[4:], vector.txLast)
			case 4096:
				checkHex(t, tx[4:], vector.txRotated)
				checkHex(t, rx[4:], vector.rxRotated)
			}
			got, err := client.Decrypt(rx[4:], SecureChecksum)
			if err != nil || !bytes.Equal(got, plain) {
				t.Fatalf("method %d packet %d: %q, %v", vector.method, seq, got, err)
			}
		}
		tampered := server.Encrypt(plain, 0)
		tampered[4] ^= 1
		if _, err := client.Decrypt(tampered[4:], 0); !errors.Is(err, ErrPacketSignature) ||
			!bytes.Equal(tampered[12:], make([]byte, len(plain))) {
			t.Fatalf("method %d accepted invalid signature: %v", vector.method, err)
		}
	}
	if _, err := NewRDPCrypto(randoms[:31], randoms[32:], Method128Bit); err == nil {
		t.Fatal("accepted a short random")
	}
	if _, err := NewRDPCrypto(randoms[:32], randoms[32:], 0x10); err == nil {
		t.Fatal("accepted an unimplemented encryption method")
	}
}

func TestStandardSecurityCertificateAndExchange(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	keySize := private.Size()
	little := binary.LittleEndian
	prop := make([]byte, 16+20+keySize+8)
	for i, word := range [...]uint32{0x80000001, 1, 1} {
		little.PutUint32(prop[4*i:], word)
	}
	little.PutUint16(prop[12:], 6)
	little.PutUint16(prop[14:], uint16(len(prop)-16))
	copy(prop[16:], "RSA1")
	for i, word := range [...]uint32{uint32(keySize + 8), uint32(keySize * 8), uint32(keySize - 1), uint32(private.E)} {
		little.PutUint32(prop[20+4*i:], word)
	}
	modulus := private.N.FillBytes(prop[36 : 36+keySize])
	slices.Reverse(modulus)

	now := time.Unix(1777777777, 0)
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now, NotAfter: now.Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}
	chain := []byte{2, 0, 0, 0, 1, 0, 0, 0}
	chain = append(little.AppendUint32(chain, uint32(len(der))), der...)
	for _, cert := range [][]byte{prop, chain} {
		raw := make([]byte, 40, 40+len(cert))
		little.PutUint32(raw, 32)
		little.PutUint32(raw[4:], uint32(len(cert)))
		blob, err := DecodeServerSecurityBlob(append(raw, cert...))
		if err != nil || blob.PublicKey.N.Cmp(private.N) != 0 || len(blob.ServerRandom) != 32 {
			t.Fatalf("decoded key %+v: %v", blob.PublicKey, err)
		}
		plain := make([]byte, 32)
		plain[2], plain[31] = 7, 91
		wireKey, err := EncryptRandom(blob.PublicKey, plain)
		if err != nil {
			t.Fatal(err)
		}
		packet := EncodeSecurityExchange(wireKey)
		if len(packet) != 8+keySize+8 || little.Uint32(packet[4:]) != uint32(len(wireKey)) ||
			!bytes.Equal(packet[len(packet)-8:], make([]byte, 8)) {
			t.Fatalf("invalid exchange: %x", packet)
		}
		recovered := littleInteger(packet[8 : 8+keySize])
		recovered.Exp(recovered, private.D, private.N)
		b := recovered.FillBytes(make([]byte, 32))
		slices.Reverse(b)
		if !bytes.Equal(b, plain) {
			t.Fatalf("random changed: %x", b)
		}
	}
	for _, wire := range [][]byte{prop[:32], chain[:10], {3, 0, 0, 0}} {
		if _, err := DecodeServerCertificate(wire); err == nil {
			t.Fatalf("accepted invalid certificate %x", wire)
		}
	}
}

func TestClientInfoUnicodeAndReconnect(t *testing.T) {
	arc := AutoReconnectCookie{LogonID: 0x76543210}
	for i := range arc.ServerRandom {
		arc.ServerRandom[i] = byte(i)
	}
	for i := range arc.ClientRandom {
		arc.ClientRandom[i] = byte(i)
	}
	info := ClientInfo{Domain: "LAB", Username: "波🌊", Password: "pw", PerfFlags: 0x128,
		NoAudioPlayback: true, AutoReconnectCookie: &arc}
	got, err := EncodeClientInfo(&info)
	if err != nil {
		t.Fatal(err)
	}
	checkHex(t, got[:18], "000000007b01080006000600040000000000")
	checkHex(t, got[18:44], "4c00410042000000e26c3cd80adf000070007700000000000000")
	checkHex(t, got[len(got)-34:], "280100001c001c00000001000000103254761a34701b44025a9ce315c023be81d171")
	for _, bad := range []string{strings.Repeat("界", 256), strings.Repeat("🌊", 128), "x\x00y"} {
		if _, err := EncodeClientInfo(&ClientInfo{Username: bad}); err == nil {
			t.Fatal("accepted a malformed or oversized logon field")
		}
	}
}

func checkHex(t *testing.T, got []byte, want string) {
	t.Helper()
	if value := hex.EncodeToString(got); value != want {
		t.Fatalf("got %s, want %s", value, want)
	}
}
