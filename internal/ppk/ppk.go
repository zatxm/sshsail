// Package ppk loads PuTTY private-key files into SSH signers.
package ppk

import (
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/ssh"
)

const Header = "PuTTY-User-Key-File-"

var (
	ErrNotPPK          = errors.New("not a PuTTY private key")
	ErrWrongPassphrase = errors.New("PuTTY key passphrase or integrity check failed")
	errFormat          = errors.New("invalid PuTTY key file")
)

func LooksLikePPK(data []byte) bool { return bytes.HasPrefix(data, []byte(Header)) }

type document struct {
	v3, locked              bool
	meta                    map[string]string
	wire, private, checksum []byte
	public                  ssh.PublicKey
}

func readBlob(input *bufio.Scanner, lines string) ([]byte, error) {
	n, err := strconv.Atoi(lines)
	if err != nil || n < 1 || n > 10240 {
		return nil, errFormat
	}
	var encoded bytes.Buffer
	for range n {
		if !input.Scan() || encoded.Len()+len(input.Bytes()) > base64.StdEncoding.EncodedLen(64<<10) {
			return nil, errFormat
		}
		encoded.Write(input.Bytes())
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded.String())
	if err != nil || len(decoded) == 0 || len(decoded) > 64<<10 {
		return nil, errFormat
	}
	return decoded, nil
}

func readDocument(data []byte) (*document, error) {
	if !LooksLikePPK(data) {
		return nil, ErrNotPPK
	}
	if len(data) > 1<<20 {
		return nil, errFormat
	}
	if !bytes.Contains(data, []byte{'\n'}) {
		data = bytes.ReplaceAll(data, []byte{'\r'}, []byte{'\n'})
	}
	rows := bufio.NewScanner(bytes.NewReader(data))
	if !rows.Scan() {
		return nil, errFormat
	}
	version, algo, ok := strings.Cut(rows.Text(), ": ")
	if !ok || (version != Header+"2" && version != Header+"3") {
		return nil, errFormat
	}
	doc := &document{v3: version == Header+"3", meta: map[string]string{}}
	for rows.Scan() {
		name, value, ok := strings.Cut(rows.Text(), ": ")
		if !ok {
			return nil, errFormat
		}
		if _, exists := doc.meta[name]; exists {
			return nil, errFormat
		}
		doc.meta[name] = value
		var err error
		switch name {
		case "Public-Lines":
			doc.wire, err = readBlob(rows, value)
		case "Private-Lines":
			doc.private, err = readBlob(rows, value)
		case "Private-MAC":
			doc.checksum, err = hex.DecodeString(value)
		case "Comment", "Encryption", "Key-Derivation", "Argon2-Memory", "Argon2-Passes", "Argon2-Parallelism", "Argon2-Salt":
		default:
			return nil, fmt.Errorf("unrecognized PPK header %q", name)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	wantMAC := sha1.Size
	if doc.v3 {
		wantMAC = sha256.Size
	}
	if len(doc.checksum) != wantMAC || len(doc.private) == 0 {
		return nil, errFormat
	}
	switch doc.meta["Encryption"] {
	case "aes256-cbc":
		doc.locked = true
		if len(doc.private)%aes.BlockSize != 0 {
			return nil, errFormat
		}
	case "none":
	default:
		return nil, fmt.Errorf("unsupported PPK cipher %q", doc.meta["Encryption"])
	}
	pub, err := ssh.ParsePublicKey(doc.wire)
	if err != nil || pub.Type() != algo {
		return nil, errFormat
	}
	doc.public = pub
	return doc, nil
}

func ParsePublic(data []byte) (ssh.PublicKey, string, bool, error) {
	doc, err := readDocument(data)
	if err != nil {
		return nil, "", false, err
	}
	return doc.public, doc.meta["Comment"], doc.locked, nil
}

func (d *document) v3Material(pass []byte) ([]byte, error) {
	parse := func(name string, limit uint32) uint32 {
		n, err := strconv.ParseUint(d.meta[name], 10, 32)
		if err != nil || n > uint64(limit) {
			return 0
		}
		return uint32(n)
	}
	mem := parse("Argon2-Memory", 512<<10)
	rounds := parse("Argon2-Passes", 4096)
	lanes := parse("Argon2-Parallelism", 64)
	salt, err := hex.DecodeString(d.meta["Argon2-Salt"])
	if err != nil || len(salt) == 0 || mem == 0 || lanes == 0 || rounds == 0 {
		return nil, errFormat
	}
	switch d.meta["Key-Derivation"] {
	case "Argon2id":
		return argon2.IDKey(pass, salt, rounds, mem, uint8(lanes), 80), nil
	case "Argon2i":
		return argon2.Key(pass, salt, rounds, mem, uint8(lanes), 80), nil
	default:
		return nil, fmt.Errorf("unsupported PPK derivation %q", d.meta["Key-Derivation"])
	}
}

// The first 32 bytes are the AES key, the next 16 the IV, and the tail
// authenticates all five fields of the file, including any private padding.
func (d *document) unlock(pass []byte) error {
	var material [80]byte
	defer clear(material[:])
	var hashFunc func() hash.Hash
	var macKey []byte
	if !d.v3 {
		hashFunc = sha1.New
		h := sha1.New()
		h.Write([]byte("putty-private-key-file-mac-key"))
		if d.locked {
			h.Write(pass)
			for i := range 2 {
				k := sha1.New()
				k.Write([]byte{0, 0, 0, byte(i)})
				k.Write(pass)
				sum := k.Sum(nil)
				copy(material[i*sha1.Size:32], sum)
				clear(sum)
			}
		}
		macKey = h.Sum(material[48:48])
	} else {
		hashFunc = sha256.New
		if d.locked {
			k, err := d.v3Material(pass)
			if err != nil {
				return err
			}
			copy(material[:], k)
			clear(k)
			macKey = material[48:]
		}
	}
	if d.locked {
		block, err := aes.NewCipher(material[:32])
		if err != nil {
			return err
		}
		cipher.NewCBCDecrypter(block, material[32:48]).CryptBlocks(d.private, d.private)
	}
	mac := hmac.New(hashFunc, macKey)
	for _, field := range [][]byte{[]byte(d.public.Type()), []byte(d.meta["Encryption"]), []byte(d.meta["Comment"]), d.wire, d.private} {
		var length [4]byte
		binary.BigEndian.PutUint32(length[:], uint32(len(field)))
		mac.Write(length[:])
		mac.Write(field)
	}
	if !hmac.Equal(mac.Sum(nil), d.checksum) {
		if d.locked {
			return ErrWrongPassphrase
		}
		return errors.New("PuTTY key integrity check failed")
	}
	return nil
}

func Parse(data, passphrase []byte) (ssh.Signer, error) {
	doc, err := readDocument(data)
	if err != nil {
		return nil, err
	}
	defer clear(doc.private)
	if doc.locked && passphrase == nil {
		return nil, &ssh.PassphraseMissingError{PublicKey: doc.public}
	}
	if err := doc.unlock(passphrase); err != nil {
		return nil, err
	}

	key, err := doc.signingKey()
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(signer.PublicKey().Marshal(), doc.wire) {
		return nil, errors.New("PuTTY private and public keys differ")
	}
	return signer, nil
}

type keyFields []byte

func (f *keyFields) take() []byte {
	data := *f
	if len(data) < 4 {
		return nil
	}
	n := uint64(binary.BigEndian.Uint32(data))
	if n > uint64(len(data)-4) {
		return nil
	}
	end := 4 + int(n)
	*f = data[end:]
	return data[4:end]
}

func (doc *document) signingKey() (any, error) {
	pub, ok := doc.public.(ssh.CryptoPublicKey)
	if !ok {
		return nil, errFormat
	}
	r := keyFields(doc.private)
	switch key := pub.CryptoPublicKey().(type) {
	case *rsa.PublicKey:
		values := [4]*big.Int{}
		for i := range values {
			field := r.take()
			if len(field) == 0 || field[0]&128 != 0 {
				return nil, errFormat
			}
			values[i] = new(big.Int).SetBytes(field)
		}
		priv := &rsa.PrivateKey{PublicKey: *key, D: values[0], Primes: values[1:3]}
		if err := priv.Validate(); err != nil {
			return nil, err
		}
		priv.Precompute()
		if values[3].Cmp(priv.Precomputed.Qinv) != 0 {
			return nil, errFormat
		}
		return priv, nil
	case *ecdsa.PublicKey:
		field := r.take()
		if len(field) == 0 || field[0]&128 != 0 {
			return nil, errFormat
		}
		n := (key.Curve.Params().BitSize + 7) / 8
		if len(field) == n+1 && field[0] == 0 {
			field = field[1:]
		}
		if len(field) > n {
			return nil, errFormat
		}
		padded := make([]byte, n)
		defer clear(padded)
		copy(padded[n-len(field):], field)
		return ecdsa.ParseRawPrivateKey(key.Curve, padded)
	case ed25519.PublicKey:
		field := r.take()
		if len(field) != ed25519.SeedSize {
			return nil, errFormat
		}
		return ed25519.NewKeyFromSeed(field), nil
	default:
		return nil, fmt.Errorf("unsupported PuTTY key algorithm %q", doc.public.Type())
	}
}
