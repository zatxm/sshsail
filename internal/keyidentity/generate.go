package keyidentity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"strings"

	"github.com/zatxm/sshsail/internal/ppk"
	"golang.org/x/crypto/ssh"
)

type Generated struct {
	Private []byte
	Public  string
}

func Generate(comment string, passphrase []byte) (Generated, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Generated{}, err
	}
	defer clear(priv)
	public, err := ssh.NewPublicKey(pub)
	if err != nil {
		return Generated{}, err
	}
	comment = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, comment)
	var encoded *pem.Block
	if len(passphrase) > 0 {
		encoded, err = ssh.MarshalPrivateKeyWithPassphrase(priv, comment, passphrase)
	} else {
		encoded, err = ssh.MarshalPrivateKey(priv, comment)
	}
	if err != nil {
		return Generated{}, err
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public)))
	if comment != "" {
		line += " " + comment
	}
	return Generated{Private: pem.EncodeToMemory(encoded), Public: line}, nil
}

func Normalize(text string) ([]byte, error) {
	normalized := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimSpace(text))
	var out bytes.Buffer
	for line := range strings.SplitSeq(normalized, "\n") {
		part := strings.TrimSpace(line)
		if out.Len()+len(part)+1 > keyLimit {
			return nil, ErrTooLarge
		}
		out.WriteString(part)
		out.WriteByte('\n')
	}
	key := out.Bytes()
	if !ppk.LooksLikePPK(key) {
		header, _ := pem.Decode(key)
		if header == nil || !strings.HasSuffix(header.Type, "PRIVATE KEY") {
			return nil, errors.New("expected a PEM or PuTTY private key")
		}
	}
	return key, nil
}
