package ppk

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func verifyPair(t *testing.T, data, pass []byte) {
	t.Helper()
	pub, _, locked, err := ParsePublic(data)
	if err != nil || locked != (len(pass) > 0) {
		t.Fatal("public key metadata", err)
	}
	if locked {
		var missing *ssh.PassphraseMissingError
		if _, err := Parse(data, nil); !errors.As(err, &missing) || !bytes.Equal(missing.PublicKey.Marshal(), pub.Marshal()) {
			t.Fatal("locked fingerprint", err)
		}
		if _, err := Parse(data, []byte("incorrect")); !errors.Is(err, ErrWrongPassphrase) {
			t.Fatal("incorrect passphrase", err)
		}
	}
	s, err := Parse(data, pass)
	if err != nil {
		t.Fatal(err)
	}
	challenge := []byte("sshsail-key-import")
	sig, err := s.Sign(rand.Reader, challenge)
	if err != nil || pub.Verify(challenge, sig) != nil {
		t.Fatal("public key failed to verify signature", err)
	}
}

func TestEd25519PrivateEncoding(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(seed)
	pub, err := ssh.NewPublicKey(key.Public())
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{ssh.Marshal(struct{ Seed []byte }{seed}), seed} {
		wire := pub.Marshal()
		mac := hmac.New(sha256.New, nil)
		mac.Write(ssh.Marshal(struct {
			Alg, Enc, Comment string
			Pub, Priv         []byte
		}{pub.Type(), "none", "fixture", wire, raw}))
		file := fmt.Sprintf("PuTTY-User-Key-File-3: %s\nEncryption: none\nComment: fixture\nPublic-Lines: 1\n%s\nPrivate-Lines: 1\n%s\nPrivate-MAC: %s\n", pub.Type(), base64.StdEncoding.EncodeToString(wire), base64.StdEncoding.EncodeToString(raw), hex.EncodeToString(mac.Sum(nil)))
		if len(raw) == ed25519.SeedSize {
			if _, err := Parse([]byte(file), nil); !errors.Is(err, errFormat) {
				t.Fatal("accepted an unframed Ed25519 seed")
			}
			continue
		}
		verifyPair(t, []byte(file), nil)
		if _, err := Parse([]byte(strings.Replace(file, "Comment: fixture", "Comment: edited", 1)), nil); err == nil {
			t.Fatal("changed metadata accepted")
		}
	}
}

func TestPuTTYgenExchange(t *testing.T) {
	tool, err := exec.LookPath("puttygen")
	if err != nil {
		t.Skip("puttygen required to generate independent PPK samples")
	}
	for _, size := range []struct{ alg, bits string }{{"ed25519", ""}, {"rsa", "2048"}, {"ecdsa", "256"}, {"ecdsa", "384"}, {"ecdsa", "521"}} {
		for _, version := range []int{2, 3} {
			for _, pw := range []string{"", "fixture-key"} {
				t.Run(fmt.Sprintf("%s%s-v%d-locked%t", size.alg, size.bits, version, pw != ""), func(t *testing.T) {
					dir := t.TempDir()
					passfile, keyfile := filepath.Join(dir, "password"), filepath.Join(dir, "test.ppk")
					if err := os.WriteFile(passfile, []byte(pw+"\n"), 0600); err != nil {
						t.Fatal(err)
					}
					args := []string{"-q", "-t", size.alg, "--new-passphrase", passfile, "--ppk-param", fmt.Sprintf("version=%d,passes=1,memory=256", version), "-o", keyfile}
					if size.bits != "" {
						args = append(args, "-b", size.bits)
					}
					if log, err := exec.Command(tool, args...).CombinedOutput(); err != nil {
						t.Fatalf("%v: %s", err, log)
					}
					data, err := os.ReadFile(keyfile)
					if err != nil {
						t.Fatal(err)
					}
					verifyPair(t, data, []byte(pw))
				})
			}
		}
	}
}

func TestPuTTYgenEd25519SeedBytes(t *testing.T) {
	tool, err := exec.LookPath("puttygen")
	if err != nil {
		t.Skip("requires puttygen for OpenSSH conversion")
	}
	for _, edges := range [][2]byte{{0, 0}, {0xff, 0}, {0, 0xff}, {0xff, 0xff}} {
		seed := bytes.Repeat([]byte{0x5a}, ed25519.SeedSize)
		seed[0], seed[len(seed)-1] = edges[0], edges[1]
		der, err := ssh.MarshalPrivateKey(ed25519.NewKeyFromSeed(seed), "test public encoding")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		src, dst := filepath.Join(dir, "id"), filepath.Join(dir, "id.ppk")
		if err := os.WriteFile(src, pem.EncodeToMemory(der), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(tool, src, "-O", "private", "-o", dst).CombinedOutput(); err != nil {
			t.Fatalf("conversion %v: %s", err, out)
		}
		data, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		verifyPair(t, data, nil)
	}
}
