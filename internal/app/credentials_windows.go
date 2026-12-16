package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/zalando/go-keyring"
	"golang.org/x/sys/windows"
)

// DPAPI protects these files with the current Windows user's credentials.
// The reference is bound to the encrypted data and never used as a path.
type portableCredentials struct{ dir string }

func (s portableCredentials) file(ref string) (string, [sha256.Size]byte) {
	id := sha256.Sum256([]byte("SshSail portable credential\x00" + ref))
	return filepath.Join(s.dir, hex.EncodeToString(id[:])+".bin"), id
}

func (s portableCredentials) Get(ref string) (string, error) {
	name, id := s.file(ref)
	data, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return "", keyring.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	input, entropy, output := dataBlob(data), dataBlob(id[:]), windows.DataBlob{}
	if err := windows.CryptUnprotectData(&input, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(output.Data))))
	value := unsafe.Slice(output.Data, output.Size)
	defer clear(value)
	return string(value), nil
}

func (s portableCredentials) Set(ref, value string) error {
	name, id := s.file(ref)
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	cleartext := []byte(value)
	defer clear(cleartext)
	input, entropy, output := dataBlob(cleartext), dataBlob(id[:]), windows.DataBlob{}
	if err := windows.CryptProtectData(&input, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output); err != nil {
		return err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(output.Data))))
	return writeAtomic(name, bytes.NewReader(unsafe.Slice(output.Data, output.Size)))
}

func (s portableCredentials) Delete(ref string) error {
	name, _ := s.file(ref)
	err := os.Remove(name)
	if errors.Is(err, os.ErrNotExist) {
		return keyring.ErrNotFound
	}
	return err
}

func dataBlob(data []byte) windows.DataBlob {
	return windows.DataBlob{Size: uint32(len(data)), Data: unsafe.SliceData(data)}
}
