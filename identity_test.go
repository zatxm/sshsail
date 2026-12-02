package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
)

func TestManagedIdentityRoundTrip(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(name, root)
	}
	keyring.MockInit()
	pass := []byte("local fixture passphrase")
	generated, err := keyidentity.Generate("fixture", pass)
	if err != nil {
		t.Fatal(err)
	}
	id, err := storeIdentity("fixture", generated.Private, pass, "")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := identityDirectory()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, id.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{pass, generated.Private, []byte(base64.StdEncoding.EncodeToString(generated.Private))} {
		if bytes.Contains(data, secret) {
			t.Fatal("private material in metadata")
		}
	}
	_, signer, err := unlockIdentity(id.ID)
	if err != nil {
		t.Fatal(err)
	}
	message := []byte("sign via the managed key")
	signature, err := signer.Sign(rand.Reader, message)
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(id.Public))
	if err != nil {
		t.Fatal(err)
	}
	if err = pub.Verify(message, signature); err != nil {
		t.Fatal(err)
	}
	if validateCert(pub, id.Public) == nil {
		t.Fatal("accepted a raw public key as a certificate")
	}
	if err = keyring.Delete(credentialsService, "key-"+id.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := unlockIdentity(id.ID); err == nil {
		t.Fatal("decrypted without the system credential")
	}
}

func TestFileKeyListMetadata(t *testing.T) {
	private, err := keyidentity.Generate("list fixture", []byte("local test password"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, private.Private, 0600); err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(private.Public))
	if err != nil {
		t.Fatal(err)
	}
	got := inspectFileKey(path)
	if got.algorithm != pub.Type() || got.fingerprint != ssh.FingerprintSHA256(pub) {
		t.Fatalf("display metadata = %+v", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := inspectFileKey(path); got.fingerprint != "不可用" {
		t.Fatalf("missing file: %+v", got)
	}
}

func TestLockedFileFingerprintComesFromPrivateKey(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(name, dir)
	}
	keyring.MockInit()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pass := []byte("synthetic fixture passphrase")
	lock, err := x509.EncryptPEMBlock(rand.Reader, "EC PRIVATE KEY", der, pass, x509.PEMCipherAES256)
	if err != nil {
		t.Fatal(err)
	}
	data := pem.EncodeToMemory(lock)
	file := filepath.Join(dir, "identity")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	other, err := keyidentity.Generate("different key", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file+".pub", []byte(other.Public), 0600); err != nil {
		t.Fatal(err)
	}
	locked := inspectFileKey(file)
	if locked.fingerprint != "需解锁" || locked.public != "" {
		t.Fatal("the locked file picked up unrelated public metadata")
	}
	record, err := storeIdentity("imported", data, pass, "")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if record.Public != displayKey(pub).public {
		t.Fatal("import used the wrong public key")
	}
	_, signer, err := unlockIdentity(record.ID)
	if err != nil || ssh.FingerprintSHA256(signer.PublicKey()) != ssh.FingerprintSHA256(pub) {
		t.Fatal("incorrect fingerprint after unlocking", err)
	}
}
