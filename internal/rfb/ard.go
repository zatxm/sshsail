package rfb

import (
	"crypto/aes"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"strings"
	"unicode/utf8"
)

const ardFieldBytes = 64
const ardCredentials = 2 * ardFieldBytes

// Apple Remote Desktop authenticates a system account using an ephemeral DH
// exchange. Only the login payload is encrypted.
func (c *Client) appleLogin(cfg Config) error {
	var h [4]byte
	if _, err := io.ReadFull(c.r, h[:]); err != nil {
		return err
	}
	width := int(binary.BigEndian.Uint16(h[2:]))
	if width < 64 || width > 512 {
		return fmt.Errorf("%w: ARD modulus length %d", ErrProtocol, width)
	}
	parameters := make([]byte, 2*width)
	if _, err := io.ReadFull(c.r, parameters); err != nil {
		return err
	}
	p := new(big.Int).SetBytes(parameters[:width])
	other := new(big.Int).SetBytes(parameters[width:])
	generator := big.NewInt(int64(binary.BigEndian.Uint16(h[:2])))
	if p.Cmp(big.NewInt(3)) <= 0 || p.Bit(0) == 0 || generator.Cmp(big.NewInt(2)) < 0 ||
		generator.Cmp(p) >= 0 || other.Cmp(big.NewInt(2)) < 0 || other.Cmp(p) >= 0 {
		return fmt.Errorf("%w: invalid ARD key exchange", ErrProtocol)
	}
	user, pass, err := c.credentials(cfg, true)
	if err != nil {
		return err
	}
	if user == "" {
		return ErrAuthRequired
	}
	for _, s := range []string{user, pass} {
		if len(s) >= ardFieldBytes || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return fmt.Errorf("%w: invalid ARD credential field", ErrProtocol)
		}
	}
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return err
	}
	secret := new(big.Int).SetBytes(entropy[:])
	clear(entropy[:])
	secret.SetBit(secret, 255, 1)
	message := make([]byte, ardCredentials+width)
	fields := message[:ardCredentials]
	defer clear(fields)
	if _, err := rand.Read(fields); err != nil {
		return err
	}
	copy(fields, user)
	copy(fields[ardFieldBytes:], pass)
	fields[len(user)], fields[ardFieldBytes+len(pass)] = 0, 0
	shared := new(big.Int).Exp(other, secret, p).FillBytes(parameters[:width])
	key := md5.Sum(shared)
	clear(shared)
	block, err := aes.NewCipher(key[:])
	clear(key[:])
	if err != nil {
		return err
	}
	for i := 0; i < len(fields); i += aes.BlockSize {
		block.Encrypt(fields[i:i+aes.BlockSize], fields[i:i+aes.BlockSize])
	}
	new(big.Int).Exp(generator, secret, p).FillBytes(message[ardCredentials:])
	return c.write(message)
}
