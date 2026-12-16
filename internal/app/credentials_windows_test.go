package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestPortableCredentialsRemainEncryptedAfterMove(t *testing.T) {
	dir := t.TempDir()
	store := portableCredentials{dir: filepath.Join(dir, "original")}
	const ref = "password-test"
	const password = "portable fixture password"
	if err := store.Set(ref, password); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ref, password+" changed"); err != nil {
		t.Fatal(err)
	}
	file, _ := store.file(ref)
	encrypted, err := os.ReadFile(file)
	if err != nil || bytes.Contains(encrypted, []byte(password)) {
		t.Fatal("credential file was missing or contained clear text")
	}
	moved := filepath.Join(dir, "moved")
	if err := os.Rename(store.dir, moved); err != nil {
		t.Fatal(err)
	}
	store.dir = moved
	if value, err := store.Get(ref); err != nil || value != password+" changed" {
		t.Fatalf("credential did not follow its directory: %v", err)
	}
	other, _ := store.file("password-other")
	if err := os.WriteFile(other, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get("password-other"); err == nil {
		t.Fatal("credential accepted under the wrong reference")
	}
	if err := store.Delete(ref); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ref); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("deleted credential remained accessible: %v", err)
	}
}
