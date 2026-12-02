package keyidentity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestOpenSSHHandoff(t *testing.T) {
	for _, pass := range [][]byte{nil, []byte("temporary-test-passphrase")} {
		g, err := Generate("test session", pass)
		if err != nil {
			t.Fatal(err)
		}
		data, err := Normalize("  " + strings.ReplaceAll(string(g.Private), "\n", "\r\n  "))
		if err != nil || !bytes.Equal(data, g.Private) {
			t.Fatal("paste changed the generated key", err)
		}
		file := filepath.Join(t.TempDir(), "id")
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		meta, err := Inspect(file)
		if err != nil || meta.Encrypted != (pass != nil) || meta.Fingerprint == "" || !strings.HasPrefix(g.Public, meta.PublicKey+" ") {
			t.Fatal("public metadata mismatch", err)
		}
		signer, err := Load(file, pass)
		if err != nil {
			t.Fatal(err)
		}
		pub, err := PublicKey(file)
		if err != nil || !bytes.Equal(pub.Marshal(), signer.PublicKey().Marshal()) {
			t.Fatal("signer and displayed key differ", err)
		}
	}
}

func TestPKCS8Interop(t *testing.T) {
	openssl, err := exec.LookPath("openssl")
	if err != nil {
		t.Skip("requires openssl for independent encrypted fixtures")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []struct{ cbc, hash string }{{"aes-128-cbc", "hmacWithSHA1"}, {"aes-192-cbc", "hmacWithSHA224"}, {"aes-256-cbc", "hmacWithSHA256"}, {"des3", "hmacWithSHA384"}, {"aes-256-cbc", "hmacWithSHA512"}} {
		t.Run(mode.cbc+"_"+mode.hash, func(t *testing.T) {
			cmd := exec.Command(openssl, "pkcs8", "-topk8", "-v2", mode.cbc, "-v2prf", mode.hash, "-iter", "1000", "-passout", "pass:test-key")
			cmd.Stdin = bytes.NewReader(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))
			locked, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			info, err := InspectData("vault", locked)
			if err != nil || !info.Encrypted || info.Fingerprint != "" {
				t.Fatal("unexpected metadata", err)
			}
			var needsPass *ssh.PassphraseMissingError
			if _, err := Parse(locked, nil); !errors.As(err, &needsPass) {
				t.Fatal("missing passphrase", err)
			}
			if _, err := Parse(locked, []byte("other-key")); !errors.Is(err, x509.IncorrectPasswordError) {
				t.Fatal("wrong passphrase", err)
			}
			signer, err := Parse(locked, []byte("test-key"))
			if err != nil {
				t.Fatal(err)
			}
			msg := []byte("session authentication test")
			sig, err := signer.Sign(rand.Reader, msg)
			if err != nil || !ed25519.Verify(pub, msg, sig.Blob) {
				t.Fatal("signature verification failed", err)
			}
		})
	}
}

func TestOpenSSHDeviceKey(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wire := ssh.Marshal(struct {
		Algorithm string
		Bytes     []byte
		App       string
	}{ssh.KeyAlgoSKED25519, pub, "ssh:"})
	for _, cipher := range []string{"none", "aes256-ctr"} {
		block := ssh.Marshal(struct {
			Cipher, KDF     string
			Options         []byte
			N               uint32
			Public, Private []byte
		}{cipher, "none", nil, 1, wire, nil})
		data := pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: append([]byte("openssh-key-v1\x00"), block...)})
		meta, err := InspectData("device", data)
		if err != nil || !meta.SecurityKey || meta.Encrypted != (cipher != "none") || meta.Fingerprint == "" {
			t.Fatal("device key metadata", err)
		}
		if _, err := Parse(data, nil); !errors.Is(err, ErrSecurityKeyNeedsAgent) {
			t.Fatal("hardware key must use ssh-agent", err)
		}
	}
}

func TestOpenSSHFileFingerprint(t *testing.T) {
	tool, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("requires OpenSSH key generation")
	}
	file := filepath.Join(t.TempDir(), "locked")
	if out, err := exec.Command(tool, "-q", "-t", "ed25519", "-a", "4", "-N", "fixture-only", "-f", file).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	want, err := exec.Command(tool, "-l", "-E", "sha256", "-f", file+".pub").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file + ".pub"); err != nil {
		t.Fatal(err)
	}
	info, err := Inspect(file)
	parts := strings.Fields(string(want))
	if err != nil || !info.Encrypted || len(parts) < 2 || info.Fingerprint != parts[1] {
		t.Fatalf("embedded fingerprint mismatch: %v", err)
	}
}
