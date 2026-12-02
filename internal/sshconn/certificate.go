package sshconn

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
)

const maxCertificateSize = 1 << 20

// CertificateFor accepts an OpenSSH user certificate and verifies its key
// against the identity when supplied.
func CertificateFor(data []byte, expected ssh.PublicKey) (*ssh.Certificate, error) {
	if len(data) > maxCertificateSize {
		return nil, errors.New("the certificate exceeds 1 MiB")
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey(data)
	if err != nil {
		return nil, fmt.Errorf("read OpenSSH certificate: %w", err)
	}
	cert, ok := key.(*ssh.Certificate)
	if !ok || cert.CertType != ssh.UserCert {
		return nil, errors.New("an OpenSSH user certificate is required")
	}
	if expected != nil && !samePublicKey(cert.Key, expected) {
		return nil, errors.New("the certificate belongs to a different key")
	}
	return cert, nil
}

func ReadCertificate(path string, public ssh.PublicKey) (*ssh.Certificate, error) {
	data, err := keyidentity.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return CertificateFor(data, public)
}

func CertificateLine(certificate *ssh.Certificate) string {
	return strings.TrimRight(string(ssh.MarshalAuthorizedKey(certificate)), "\r\n")
}

func CertificateBeside(path string) bool {
	entry, err := os.Stat(certificatePath(path))
	return err == nil && entry.Mode().IsRegular()
}

func certificatePath(privatePath string) string { return privatePath + "-cert.pub" }

func (c *Conn) attachUserCertificate(identity string, signer ssh.Signer) (ssh.Signer, error) {
	var data []byte
	var err error
	if IsStoredKey(identity) {
		if c.config.StoredCertificate == nil {
			return signer, nil
		}
		data, err = c.config.StoredCertificate(identity)
		if err == nil && len(data) == 0 {
			return signer, nil
		}
	} else {
		name := certificatePath(identity)
		data, err = keyidentity.ReadFile(name)
		if errors.Is(err, os.ErrNotExist) {
			return signer, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("read user certificate: %w", err)
	}
	cert, err := CertificateFor(data, signer.PublicKey())
	if err != nil {
		return nil, err
	}
	return ssh.NewCertSigner(cert, signer)
}
