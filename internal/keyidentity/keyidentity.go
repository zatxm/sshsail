// Package keyidentity reads SSH identities for the keychain and the SSH agent.
package keyidentity

import (
	"bytes"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/ppk"
	"golang.org/x/crypto/ssh"
)

const keyLimit = 1 << 20

var (
	ErrTooLarge              = errors.New("SSH key is larger than 1 MiB")
	ErrSecurityKeyNeedsAgent = errors.New("the SSH agent must sign with this hardware key")
)

type SecurityKeyError struct{ PublicKey ssh.PublicKey }

func (e *SecurityKeyError) Unwrap() error { return ErrSecurityKeyNeedsAgent }
func (e *SecurityKeyError) Error() string {
	return fmt.Sprintf("%s (%s): %v", e.PublicKey.Type(), ssh.FingerprintSHA256(e.PublicKey), ErrSecurityKeyNeedsAgent)
}

type Info struct {
	Path, Name, Algorithm, Fingerprint, PublicKey string
	Encrypted, SecurityKey                        bool
	Size                                          int64
	Modified                                      time.Time
}

func readKey(path string) ([]byte, os.FileInfo, error) {
	// Reject pipes before opening them. Stat the open descriptor as well.
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s: expected a regular key file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s: expected a regular key file", path)
	}
	if info.Size() > keyLimit {
		return nil, nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, keyLimit+1))
	if len(data) > keyLimit {
		return nil, nil, ErrTooLarge
	}
	return data, info, err
}

func ReadFile(path string) ([]byte, error) {
	data, _, err := readKey(path)
	return data, err
}

func Load(path string, passphrase []byte) (ssh.Signer, error) {
	data, err := ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data, passphrase)
}

func Inspect(path string) (Info, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Info{}, err
	}
	data, file, err := readKey(abs)
	if err != nil {
		return Info{}, err
	}
	info, err := InspectData(abs, data)
	if err != nil {
		return Info{}, err
	}
	info.Modified = file.ModTime()
	return info, nil
}

func PublicKey(path string) (ssh.PublicKey, error) {
	for _, name := range []string{path + ".pub", path} {
		data, err := ReadFile(name)
		if err != nil {
			continue
		}
		if pub, _, _, _, err := ssh.ParseAuthorizedKey(data); err == nil {
			return pub, nil
		}
		if name == path {
			pub, _, err := publicPart(data)
			if err == nil && pub != nil {
				return pub, nil
			}
		}
	}
	return nil, fmt.Errorf("cannot read the public key for %s", path)
}

func IsSecurityKey(pub ssh.PublicKey) bool {
	if cert, ok := pub.(*ssh.Certificate); ok {
		pub = cert.Key
	}
	return pub != nil && (pub.Type() == ssh.KeyAlgoSKED25519 || pub.Type() == ssh.KeyAlgoSKECDSA256)
}

// Hardware identities store an SSH public key next to the device credential.
// Only the agent has access to the operations needed to produce a signature.
func hardwareIdentity(block *pem.Block) (ssh.PublicKey, bool) {
	if block == nil || block.Type != "OPENSSH PRIVATE KEY" {
		return nil, false
	}
	body, ok := bytes.CutPrefix(block.Bytes, []byte("openssh-key-v1\x00"))
	if !ok {
		return nil, false
	}
	var head struct {
		Cipher, KDF     string
		Options         []byte
		Count           uint32
		Public, Private []byte
	}
	if ssh.Unmarshal(body, &head) != nil || head.Count != 1 {
		return nil, false
	}
	pub, err := ssh.ParsePublicKey(head.Public)
	if err != nil || !IsSecurityKey(pub) {
		return nil, false
	}
	return pub, head.Cipher != "none"
}

func publicPart(data []byte) (ssh.PublicKey, bool, error) {
	if len(data) > keyLimit {
		return nil, false, ErrTooLarge
	}
	if ppk.LooksLikePPK(data) {
		pub, _, locked, err := ppk.ParsePublic(data)
		if err == nil && pub == nil {
			return nil, false, errors.New("unreadable PuTTY public key")
		}
		return pub, locked, err
	}
	block, _ := pem.Decode(data)
	if block != nil && block.Type == "ENCRYPTED PRIVATE KEY" {
		_, err := readEnvelope(block.Bytes)
		return nil, true, err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err == nil {
		return signer.PublicKey(), false, nil
	}
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		return missing.PublicKey, true, nil
	}
	if pub, locked := hardwareIdentity(block); pub != nil {
		return pub, locked, nil
	}
	return nil, false, err
}

func InspectData(name string, data []byte) (Info, error) {
	pub, locked, err := publicPart(data)
	if err != nil {
		return Info{}, err
	}
	i := Info{Name: filepath.Base(name), Path: name, Size: int64(len(data)), Encrypted: locked}
	if pub != nil {
		i.Algorithm = pub.Type()
		i.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
		i.Fingerprint = ssh.FingerprintSHA256(pub)
		i.SecurityKey = IsSecurityKey(pub)
	}
	return i, nil
}

func Parse(data, passphrase []byte) (ssh.Signer, error) {
	if len(data) > keyLimit {
		return nil, ErrTooLarge
	}
	if ppk.LooksLikePPK(data) {
		return ppk.Parse(data, passphrase)
	}
	block, _ := pem.Decode(data)
	if block != nil && block.Type == "ENCRYPTED PRIVATE KEY" {
		config, err := readEnvelope(block.Bytes)
		if err != nil {
			return nil, err
		}
		if passphrase == nil {
			return nil, &ssh.PassphraseMissingError{}
		}
		return config.open(passphrase)
	}
	if pub, _ := hardwareIdentity(block); pub != nil {
		return nil, &SecurityKeyError{PublicKey: pub}
	}
	if passphrase != nil {
		return ssh.ParsePrivateKeyWithPassphrase(data, passphrase)
	}
	return ssh.ParsePrivateKey(data)
}
